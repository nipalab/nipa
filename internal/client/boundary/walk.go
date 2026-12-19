package boundary

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// WalkDir is filepath.WalkDir that never enters a boundary of s: a folder
// that is declared, or whose entries hold a .nipa folder with a config file,
// is left out entirely (fn is not called for it or anything below it). start
// is the folder (or file) to walk, at or below the root s was loaded for.
//
// Unlike filepath.WalkDir it reads a folder's entries before calling fn for
// the folder, so finding nested working copies costs no system call beyond
// the reads the walk does anyway (one Lstat, only for folders that do hold a
// .nipa entry). The order of the calls, the SkipDir/SkipAll handling and the
// error reporting are filepath.WalkDir's. A nil Set walks everything.
func (s *Set) WalkDir(start string, fn fs.WalkDirFunc) error {
	info, err := os.Lstat(start)
	if err != nil {
		err = fn(start, nil, err)
	} else {
		err = s.walk(start, fs.FileInfoToDirEntry(info), fn)
	}
	if errors.Is(err, filepath.SkipDir) || errors.Is(err, filepath.SkipAll) {
		return nil
	}
	return err
}

func (s *Set) walk(path string, d fs.DirEntry, fn fs.WalkDirFunc) error {
	if !d.IsDir() {
		return fn(path, d, nil)
	}
	rel := s.rel(path)
	if rel != "" && s.isDeclared(rel) {
		return nil
	}
	entries, readErr := os.ReadDir(path)
	if rel != "" && readErr == nil && s.holdsWorkingCopy(path, entries) {
		return nil
	}
	if err := fn(path, d, nil); err != nil {
		if errors.Is(err, filepath.SkipDir) {
			return nil
		}
		return err
	}
	if readErr != nil {
		if err := fn(path, d, readErr); err != nil {
			if errors.Is(err, filepath.SkipDir) {
				return nil
			}
			return err
		}
	}
	for _, e := range entries {
		if err := s.walk(filepath.Join(path, e.Name()), e, fn); err != nil {
			if errors.Is(err, filepath.SkipDir) {
				break
			}
			return err
		}
	}
	return nil
}

// rel is path relative to the root, slash separated; "" for the root itself,
// for a nil Set and for a path outside the root (never a boundary).
func (s *Set) rel(path string) string {
	if s == nil {
		return ""
	}
	rel, err := filepath.Rel(s.root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// holdsWorkingCopy reports whether the folder at dir, whose sorted entries
// are given, is the root of a working copy.
func (s *Set) holdsWorkingCopy(dir string, entries []fs.DirEntry) bool {
	i, found := slices.BinarySearchFunc(entries, metaDir, func(e fs.DirEntry, name string) int {
		return strings.Compare(e.Name(), name)
	})
	if !found || !entries[i].IsDir() {
		return false
	}
	return IsWorkingCopy(dir)
}
