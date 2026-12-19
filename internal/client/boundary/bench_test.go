package boundary

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// benchTree builds 100 folders of 100 folders (10,100 folders) with one file
// each, the shape the boundary cost is measured on.
func benchTree(b *testing.B) string {
	b.Helper()
	root := b.TempDir()
	for i := range 100 {
		for j := range 100 {
			dir := filepath.Join(root, fmt.Sprintf("d%03d", i), fmt.Sprintf("e%03d", j))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}
	return root
}

func walkTree(b *testing.B, root string, s *Set) int {
	files := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == metaDir {
				return filepath.SkipDir
			}
			rel, _ := filepath.Rel(root, p)
			if s.SkipDir(filepath.ToSlash(rel)) {
				return filepath.SkipDir
			}
			return nil
		}
		files++
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	return files
}

// BenchmarkWalk10kFolders compares a filepath.WalkDir walk without the
// boundary (plain), one that Lstats <dir>/.nipa/config per folder (lstat,
// SkipDir) and Set.WalkDir, which finds nested copies in the entries it reads
// anyway (readfirst).
func BenchmarkWalk10kFolders(b *testing.B) {
	root := benchTree(b)
	b.Run("plain", func(b *testing.B) {
		for b.Loop() {
			walkTree(b, root, nil)
		}
	})
	b.Run("lstat", func(b *testing.B) {
		for b.Loop() {
			walkTree(b, root, Load(root))
		}
	})
	b.Run("readfirst", func(b *testing.B) {
		for b.Loop() {
			files := 0
			err := Load(root).WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() {
					files++
				}
				return nil
			})
			if err != nil || files != 10000 {
				b.Fatal(err, files)
			}
		}
	})
}
