package localrepo

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// treeRows delivers a tree the way a streamed manifest does: a directory,
// its files, then its subdirectories.
func treeRows(root *serverDomain.TreeNode) TreeRows {
	return func(dir func(string, serverDomain.Hash) error, file func(string, *serverDomain.File) error) error {
		var walk func(node *serverDomain.TreeNode, path string) error
		walk = func(node *serverDomain.TreeNode, path string) error {
			if err := dir(path, node.Hash); err != nil {
				return err
			}
			prefix := ""
			if path != "" {
				prefix = path + "/"
			}
			for _, f := range node.FileChildren {
				if err := file(prefix+f.Name, f); err != nil {
					return err
				}
			}
			for _, child := range node.TreeChildren {
				if err := walk(child, prefix+child.Name); err != nil {
					return err
				}
			}
			return nil
		}
		if root == nil {
			return nil
		}
		return walk(root, "")
	}
}

func TestSaveSyncedTreeRows_EqualsSaveSyncedTreeView(t *testing.T) {
	tree := testTree(9, map[string]testFile{
		"README.md":          tf(1),
		"src/main.go":        tf(2),
		"src/pkg/util.go":    tf(3),
		"assets/a/b/c/x.png": {hash: 4, chunk: 40, size: 4, mode: 0o755, binary: true, enc: "raw"},
		"assets/top.bin":     tf(5),
	})
	want := newTestLocalRepo(t)
	require.NoError(t, want.SaveSyncedTreeView(tree, "c1", []string{"src", "assets"}, []byte("view")))

	got := newTestLocalRepo(t)
	require.NoError(t, got.SaveStatEntries(map[string]domain.StatEntry{
		"src/main.go": {SizeBytes: 2, Hash: serverDomain.Hash{2}},
		"gone.txt":    {SizeBytes: 1},
	}))
	require.NoError(t, got.SaveSyncedTreeRows("c1", []string{"assets", "src"}, []byte("view"), treeRows(tree)))
	require.Equal(t, readState(t, want), readState(t, got))

	wantRecord, err := want.LoadSyncedTree()
	require.NoError(t, err)
	gotRecord, err := got.LoadSyncedTree()
	require.NoError(t, err)
	require.Equal(t, wantRecord, gotRecord)

	cache, err := got.LoadStatCache()
	require.NoError(t, err)
	require.Contains(t, cache, "src/main.go", "fingerprints of tracked paths stay")
	require.NotContains(t, cache, "gone.txt", "the stat cache is swept to the tracked set")
}

func TestSaveSyncedTreeRows_ReplacesStoredRows(t *testing.T) {
	lr := newTestLocalRepo(t)
	require.NoError(t, lr.SaveSyncedTreeView(testTree(1, map[string]testFile{"old/a.txt": tf(1), "keep.txt": tf(2)}), "c0", nil, nil))

	next := testTree(2, map[string]testFile{"keep.txt": tf(3), "new/b.txt": tf(4)})
	require.NoError(t, lr.SaveSyncedTreeRows("c1", nil, nil, treeRows(next)))
	require.Equal(t, freshState(t, next), readState(t, lr))
	require.Equal(t, []string{"keep.txt", "new/b.txt"}, snapshotPaths(t, lr))
}

func TestSaveSyncedTreeRows_WithoutCommitDropsTheRecord(t *testing.T) {
	lr := newTestLocalRepo(t)
	require.NoError(t, lr.SaveSyncedTreeView(testTree(1, map[string]testFile{"a.txt": tf(1)}), "c0", nil, []byte("v")))
	require.NoError(t, lr.SaveSyncedTreeRows("", nil, nil, treeRows(nil)))
	record, err := lr.LoadSyncedTree()
	require.NoError(t, err)
	require.Nil(t, record)
	st := readState(t, lr)
	require.Empty(t, st.treeHash)
	require.Empty(t, st.nodes)
	require.Empty(t, st.files)
}

func TestSaveSyncedTreeRows_FailureKeepsTheStoredTree(t *testing.T) {
	lr := newTestLocalRepo(t)
	tree := testTree(1, map[string]testFile{"a.txt": tf(1)})
	require.NoError(t, lr.SaveSyncedTreeView(tree, "c0", nil, []byte("v")))
	before := readState(t, lr)

	boom := errors.New("spool unreadable")
	err := lr.SaveSyncedTreeRows("c1", nil, nil, func(dir func(string, serverDomain.Hash) error, _ func(string, *serverDomain.File) error) error {
		if err := dir("", serverDomain.Hash{7}); err != nil {
			return err
		}
		return boom
	})
	require.ErrorIs(t, err, boom)
	require.Equal(t, before, readState(t, lr), "nothing lands when the rows fail part way")
	record, err := lr.LoadSyncedTree()
	require.NoError(t, err)
	require.Equal(t, "c0", record.CommitID)

	// A file under a directory nobody delivered breaks the foreign key.
	err = lr.SaveSyncedTreeRows("c1", nil, nil, func(dir func(string, serverDomain.Hash) error, file func(string, *serverDomain.File) error) error {
		if err := dir("", serverDomain.Hash{7}); err != nil {
			return err
		}
		return file("missing/a.txt", &serverDomain.File{Name: "a.txt"})
	})
	require.Error(t, err)
	require.Equal(t, before, readState(t, lr))

	require.EqualError(t, NewLocalRepo().SaveSyncedTreeRows("c", nil, nil, treeRows(nil)), "local repo not initialized")
}
