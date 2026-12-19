package boundary

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/externals"
)

func walkRel(t *testing.T, s *Set, root, start string, fn func(rel string, d fs.DirEntry) error) ([]string, error) {
	t.Helper()
	var seen []string
	err := s.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(root, p)
		require.NoError(t, rerr)
		rel = filepath.ToSlash(rel)
		seen = append(seen, rel)
		if fn != nil {
			return fn(rel, d)
		}
		return nil
	})
	return seen, err
}

func walkFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, externals.FileName, "ext ../e commit=4fz1k9q2ab\n")
	write(t, root, "a.txt", "")
	write(t, root, "ext/e.c", "")
	write(t, root, "nested/.nipa/config", "{}")
	write(t, root, "nested/n.txt", "")
	write(t, root, "half/.nipa/tmp", "")
	write(t, root, "half/h.txt", "")
	write(t, root, "odd/.nipa", "a file named .nipa does not make a working copy")
	write(t, root, "sub/b.txt", "")
	write(t, root, "sub/c.txt", "")
	return root
}

func TestWalkDir_SkipsBoundaries(t *testing.T) {
	root := walkFixture(t)
	seen, err := walkRel(t, Load(root), root, root, func(rel string, d fs.DirEntry) error {
		if d.IsDir() && d.Name() == metaDir {
			return filepath.SkipDir
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{".", externals.FileName, "a.txt", "half", "half/.nipa", "half/h.txt", "odd", "odd/.nipa", "sub", "sub/b.txt", "sub/c.txt"}, seen)

	// A nil Set walks everything.
	seen, err = walkRel(t, nil, root, filepath.Join(root, "nested"), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"nested", "nested/.nipa", "nested/.nipa/config", "nested/n.txt"}, seen)

	// Starting at a boundary walks nothing; starting at a file visits it.
	seen, err = walkRel(t, Load(root), root, filepath.Join(root, "nested"), nil)
	require.NoError(t, err)
	require.Empty(t, seen)
	seen, err = walkRel(t, Load(root), root, filepath.Join(root, "a.txt"), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"a.txt"}, seen)

	// A start outside the root is never a boundary itself.
	other := t.TempDir()
	write(t, other, ".nipa/config", "{}")
	seen, err = walkRel(t, Load(root), other, other, func(string, fs.DirEntry) error { return nil })
	require.NoError(t, err)
	require.Contains(t, seen, ".nipa/config")
}

func TestWalkDir_SkipSemantics(t *testing.T) {
	root := walkFixture(t)
	s := Load(root)

	// SkipDir from a file skips the rest of its folder.
	seen, err := walkRel(t, s, root, filepath.Join(root, "sub"), func(rel string, _ fs.DirEntry) error {
		if rel == "sub/b.txt" {
			return filepath.SkipDir
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"sub", "sub/b.txt"}, seen)

	// SkipDir from a folder skips it; SkipAll stops the walk.
	seen, err = walkRel(t, s, root, root, func(rel string, d fs.DirEntry) error {
		if rel == "half" || (d.IsDir() && d.Name() == metaDir) {
			return filepath.SkipDir
		}
		if rel == "sub/b.txt" {
			return filepath.SkipAll
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{".", externals.FileName, "a.txt", "half", "odd", "odd/.nipa", "sub", "sub/b.txt"}, seen)

	// SkipDir from the start folder ends the walk cleanly.
	seen, err = walkRel(t, s, root, root, func(string, fs.DirEntry) error { return filepath.SkipDir })
	require.NoError(t, err)
	require.Equal(t, []string{"."}, seen)

	// Other errors stop the walk and are returned.
	boom := errors.New("boom")
	_, err = walkRel(t, s, root, root, func(rel string, _ fs.DirEntry) error {
		if rel == "sub/c.txt" {
			return boom
		}
		return nil
	})
	require.ErrorIs(t, err, boom)
	_, err = walkRel(t, s, root, root, func(rel string, _ fs.DirEntry) error {
		if rel == "sub" {
			return boom
		}
		return nil
	})
	require.ErrorIs(t, err, boom)
}

func TestWalkDir_Errors(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing")
	var got error
	err := Load(root).WalkDir(missing, func(p string, d fs.DirEntry, err error) error {
		require.Equal(t, missing, p)
		require.Nil(t, d)
		got = err
		return nil
	})
	require.NoError(t, err)
	require.ErrorIs(t, got, fs.ErrNotExist)

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs an unreadable folder")
	}
	locked := filepath.Join(root, "locked")
	require.NoError(t, os.Mkdir(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	calls := 0
	err = Load(root).WalkDir(locked, func(_ string, _ fs.DirEntry, err error) error {
		calls++
		if calls == 1 {
			require.NoError(t, err, "the folder is reported first")
			return nil
		}
		require.Error(t, err, "then its read error")
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, calls)

	boom := errors.New("stop")
	err = Load(root).WalkDir(locked, func(_ string, _ fs.DirEntry, err error) error {
		if err != nil {
			return boom
		}
		return nil
	})
	require.ErrorIs(t, err, boom)
	err = Load(root).WalkDir(locked, func(_ string, _ fs.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipDir
		}
		return nil
	})
	require.NoError(t, err)
}
