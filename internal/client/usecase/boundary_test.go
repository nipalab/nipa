package usecase

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

// boundaryTree is a working copy holding a declared external, an undeclared
// nested working copy and ordinary files.
func boundaryTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		externals.FileName:               "third_party/engine ../engine commit=4fz1k9q2ab\n",
		"a.txt":                          "a",
		"third_party/readme.md":          "parent file next to the external",
		"third_party/engine/src/e.c":     "external file",
		"third_party/engine/.nipa/x":     "external metadata",
		"tools/clone/.nipa/config":       "{}",
		"tools/clone/.nipa/nipa.db":      "db",
		"tools/clone/lib/l.txt":          "nested working copy file",
		"tools/own.txt":                  "parent file",
		"tools/clonelike/not-a-copy.txt": "parent file",
	})
	return root
}

var boundaryParentFiles = []string{externals.FileName, "a.txt", "third_party/readme.md", "tools/clonelike/not-a-copy.txt", "tools/own.txt"}

func requireBoundaryError(t *testing.T, err error, b string) {
	t.Helper()
	require.EqualError(t, err, `path is inside external "`+b+`"; run the command there`)
	var de *domain.Error
	require.True(t, errors.As(err, &de))
	require.Equal(t, "cd "+b, de.Action)
}

func TestBoundary_StatusSkipsExternalsAndNestedCopies(t *testing.T) {
	root := boundaryTree(t)
	wc := newWorkingCopy(t, &stubLocalRepo{snapshot: &domain.Snapshot{}}, root)

	st, err := wc.Status(context.Background())
	require.NoError(t, err)
	require.Equal(t, boundaryParentFiles, st.Untracked)
	require.Empty(t, st.Warnings)
}

func TestBoundary_StatusWarnsOnBrokenExternalsFile(t *testing.T) {
	root := boundaryTree(t)
	writeTree(t, root, map[string]string{externals.FileName: "third_party/engine ../engine\n=======\n"})
	wc := newWorkingCopy(t, &stubLocalRepo{snapshot: &domain.Snapshot{}}, root)

	st, err := wc.Status(context.Background())
	require.NoError(t, err, "a broken .nipaexternals never fails status")
	require.Len(t, st.Warnings, 1)
	require.Contains(t, st.Warnings[0], ".nipaexternals:2")
	require.Contains(t, st.Untracked, "third_party/engine/src/e.c", "declared paths are ignored when the file does not parse")
	require.NotContains(t, st.Untracked, "tools/clone/lib/l.txt", "nested working copies still count")
}

func TestBoundary_AddSkipsAndRefuses(t *testing.T) {
	root := boundaryTree(t)
	local := &stubLocalRepo{snapshot: &domain.Snapshot{}}
	wc := newWorkingCopy(t, local, root)

	require.NoError(t, wc.Add(context.Background(), []string{""}))
	require.Equal(t, boundaryParentFiles, local.stageAdd)

	local.stageAdd = nil
	require.NoError(t, wc.Add(context.Background(), []string{"tools"}))
	require.Equal(t, []string{"tools/clonelike/not-a-copy.txt", "tools/own.txt"}, local.stageAdd)

	for target, b := range map[string]string{
		"third_party/engine":         "third_party/engine",
		"third_party/engine/src/e.c": "third_party/engine",
		"tools/clone":                "tools/clone",
		"tools/clone/lib/l.txt":      "tools/clone",
		"./tools/clone/lib/":         "tools/clone",
	} {
		local.stageAdd = nil
		requireBoundaryError(t, wc.Add(context.Background(), []string{target}), b)
		require.Empty(t, local.stageAdd)
	}
}

func TestBoundary_RemoveRefusesUnlessStaged(t *testing.T) {
	root := boundaryTree(t)
	local := &stubLocalRepo{staged: []string{"tools/clone/lib/old.txt", "a.txt"}}
	wc := newWorkingCopy(t, local, root)

	requireBoundaryError(t, wc.Remove(context.Background(), []string{"third_party/engine/src/e.c"}), "third_party/engine")
	require.Empty(t, local.stageRemove)

	require.NoError(t, wc.Remove(context.Background(), []string{"tools/clone"}), "a path staged before the boundary existed can be unstaged")
	require.Equal(t, []string{"tools/clone/lib/old.txt"}, local.stageRemove)
}

func TestBoundary_RestoreRefuses(t *testing.T) {
	root := boundaryTree(t)
	wc := newWorkingCopy(t, &stubLocalRepo{snapshot: &domain.Snapshot{}}, root)
	requireBoundaryError(t, wc.Restore(context.Background(), []string{"tools/clone/lib/l.txt"}), "tools/clone")
}

func TestBoundary_LockRefuses(t *testing.T) {
	root := boundaryTree(t)
	client := &stubLockClient{}
	locker := newTestFileLockUsecase(t, &stubLocalRepo{loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main"}}, client)

	_, err := locker.Lock(context.Background(), root, "third_party/engine/src/e.c", LockOptions{})
	requireBoundaryError(t, err, "third_party/engine")
	require.Empty(t, client.connectHost, "refused before any network call")
}

func TestBoundary_PushScanRefusesStagedPathsInside(t *testing.T) {
	root := boundaryTree(t)
	_, _, err := classifyStaged(root, []string{"a.txt", "tools/clone/lib/l.txt"}, nil)
	require.ErrorContains(t, err, `cannot push tools/clone/lib/l.txt: it is inside external "tools/clone"`)

	toRead, removed, err := classifyStaged(root, []string{"a.txt", "tools/own.txt"}, nil)
	require.NoError(t, err)
	require.Len(t, toRead, 2)
	require.Empty(t, removed)
}

func TestBoundary_WalkWorkingFiles(t *testing.T) {
	root := boundaryTree(t)
	files, err := walkWorkingFiles(root, nil)
	require.NoError(t, err)
	require.Equal(t, boundaryParentFiles, files)
}

func TestBoundary_SweepLeavesNestedCopiesAlone(t *testing.T) {
	root := boundaryTree(t)
	parent := leaveTemp(t, root, "tools/.nipa-materialize-1", time.Hour)
	nested := leaveTemp(t, root, "tools/clone/lib/.nipa-materialize-2", time.Hour)
	declared := leaveTemp(t, root, "third_party/engine/.nipa-materialize-3", time.Hour)

	removed, _ := sweepMaterializeTemps(root, time.Now().Add(-time.Minute))
	require.Equal(t, 1, removed)
	require.NoFileExists(t, parent)
	require.FileExists(t, nested, "a nested working copy sweeps its own temp files")
	require.FileExists(t, declared)
}

func TestBoundary_AdoptRefusesRemotePathsInsideNestedCopy(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		data := map[serverDomain.Hash][]byte{}
		tree := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1},
			FileChildren: []*serverDomain.File{adoptText(t, data, "a.txt", "remote")},
			TreeChildren: []*serverDomain.TreeNode{
				{Name: "vendor", Hash: serverDomain.Hash{2}, TreeChildren: []*serverDomain.TreeNode{
					{Name: "lib", Hash: serverDomain.Hash{3}, FileChildren: []*serverDomain.File{adoptText(t, data, "x.txt", "inside the nested copy")}},
				}},
			},
		}
		head := snow.ID(7)
		repo, _, _, _ := adoptRepos(t, streamed, tree, data, &head)
		root := filepath.Join(t.TempDir(), "work")
		writeTree(t, root, map[string]string{"vendor/lib/.nipa/config": "{}", "vendor/lib/mine.txt": "nested"})

		err := repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root)
		require.ErrorContains(t, err, `the project has paths inside the nested working copy "vendor/lib"`)
		require.ErrorContains(t, err, "Nothing was written")
		require.NoFileExists(t, filepath.Join(root, "a.txt"))
		require.NoFileExists(t, filepath.Join(root, "vendor", "lib", "x.txt"))
	})
}

func TestBoundary_AdoptIgnoresNestedCopyTheProjectDoesNotTouch(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		data := map[serverDomain.Hash][]byte{}
		tree := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1},
			FileChildren: []*serverDomain.File{adoptText(t, data, "a.txt", "remote")},
		}
		head := snow.ID(7)
		repo, _, _, lr := adoptRepos(t, streamed, tree, data, &head)
		root := filepath.Join(t.TempDir(), "work")
		writeTree(t, root, map[string]string{"vendor/lib/.nipa/config": "{}", "vendor/lib/mine.txt": "nested"})

		require.NoError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root))
		require.FileExists(t, filepath.Join(root, "a.txt"))
		st := adoptStatus(t, lr, root)
		require.Empty(t, st.Untracked, "the nested working copy is not the parent's")
	})
}

func TestAdoption_RefuseInsideListsBoundaries(t *testing.T) {
	a := newAdoption("work")
	a.inside = map[string]bool{"b": true, "a": true}
	err := a.refuseClashes()
	require.ErrorContains(t, err, `inside the nested working copies "a", "b"`)
}
