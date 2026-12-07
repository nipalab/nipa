package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// trackedRepo writes files into a real local repository and saves them as
// its snapshot with the hashes the working files have.
func trackedRepo(t *testing.T, files map[string]string) (*localrepo.LocalRepo, string) {
	t.Helper()
	lr, root := newDirectRepo(t)
	tree := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1}}
	dirs := map[string]*serverDomain.TreeNode{"": tree}
	var dirOf func(p string) *serverDomain.TreeNode
	dirOf = func(p string) *serverDomain.TreeNode {
		if n, ok := dirs[p]; ok {
			return n
		}
		n := &serverDomain.TreeNode{Name: filepath.Base(p), Hash: serverDomain.Hash{2}}
		parent := dirOf(parentDir(p))
		parent.TreeChildren = append(parent.TreeChildren, n)
		dirs[p] = n
		return n
	}
	for p, content := range files {
		fp := filepath.Join(root, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(fp), 0o755))
		require.NoError(t, os.WriteFile(fp, []byte(content), 0o644))
		hash, chunks, _, encoding := testEncodedFile(t, p, content)
		d := dirOf(parentDir(p))
		d.FileChildren = append(d.FileChildren, &serverDomain.File{Name: filepath.Base(p), Hash: hash, Mode: 2, SizeBytes: int64(len(content)), Encoding: encoding, Chunks: chunks})
	}
	require.NoError(t, lr.SaveTree(tree))
	require.NoError(t, lr.SaveConfig(domain.Config{Branch: "main"}))
	return lr, root
}

func TestWorkingCopy_Status_PagedIndexAndLazyIgnores(t *testing.T) {
	files := map[string]string{
		"keep.txt":         "keep",
		"build/tracked.o":  "tracked object",
		"build/deep/a.bin": "deep",
		"src/main.go":      "package main",
		"gone.txt":         "gone",
	}
	lr, root := trackedRepo(t, files)
	write := func(p, content string) {
		fp := filepath.Join(root, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(fp), 0o755))
		require.NoError(t, os.WriteFile(fp, []byte(content), 0o644))
	}
	write(".nipaignore", "build/\n*.log\nlogs/\n")
	write("build/untracked.o", "ignored")
	write("build/deep/a.bin", "changed")
	write("debug.log", "ignored")
	write("logs/kept.log", "staged in an ignored folder")
	write("new.txt", "untracked")
	require.NoError(t, os.Remove(filepath.Join(root, "gone.txt")))
	require.NoError(t, lr.StageAdd("logs/kept.log"))

	wc, err := NewWorkingCopy(lr, root)
	require.NoError(t, err)
	for _, noCache := range []bool{false, true, false} {
		st, err := wc.Status(context.Background(), StatusOptions{NoCache: noCache})
		require.NoError(t, err)
		require.Equal(t, []string{"build/deep/a.bin"}, st.Modified, "a tracked file in an ignored folder is still compared")
		require.Equal(t, []string{".nipaignore", "new.txt"}, st.Untracked, "ignored untracked files are hidden, the rest sorted")
		require.Equal(t, []string{"gone.txt"}, st.Missing)
		require.Equal(t, []string{"logs/kept.log"}, st.Staged)
		require.Equal(t, []string{"logs/kept.log"}, st.Added)
	}
}

func TestWorkingCopy_Status_SavesFingerprintsInBatches(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < statusFlushEntries+50; i++ {
		files[fmt.Sprintf("d%02d/f%05d.txt", i%7, i)] = fmt.Sprintf("content %d", i)
	}
	lr, root := trackedRepo(t, files)
	saves := &countingStatRepo{LocalRepo: lr}
	wc, err := NewWorkingCopy(saves, root)
	require.NoError(t, err)
	st, err := wc.Status(context.Background())
	require.NoError(t, err)
	require.Empty(t, st.Modified)
	require.Empty(t, st.Missing)
	require.Equal(t, 2, saves.calls, "a full batch, then the rest")
	cache, err := lr.LoadStatCache()
	require.NoError(t, err)
	require.Len(t, cache, len(files))

	// A save that fails stops the status with its error.
	saves.calls, saves.err = 0, errors.New("disk full")
	_, err = wc.Status(context.Background(), StatusOptions{NoCache: true})
	require.ErrorContains(t, err, "disk full")
}

type countingStatRepo struct {
	*localrepo.LocalRepo
	calls int
	err   error
}

func (c *countingStatRepo) SaveStatEntries(entries map[string]domain.StatEntry) error {
	c.calls++
	if c.err != nil {
		return c.err
	}
	return c.LocalRepo.SaveStatEntries(entries)
}

func TestSortedHoldsBelow(t *testing.T) {
	paths := []string{"a-b", "a.b", "a/b", "ab/c"}
	at := func(i int) string { return paths[i] }
	require.True(t, sortedHoldsBelow(len(paths), at, "a"))
	require.True(t, sortedHoldsBelow(len(paths), at, "ab"))
	require.False(t, sortedHoldsBelow(len(paths), at, "a-b"), "a file is not a folder")
	require.False(t, sortedHoldsBelow(len(paths), at, "b"))
	require.False(t, sortedHoldsBelow(0, at, "a"))
}
