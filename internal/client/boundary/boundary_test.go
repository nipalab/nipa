package boundary

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/externals"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func TestConstantsMatchLocalrepo(t *testing.T) {
	require.Equal(t, localrepo.ConfigDir, metaDir)
	require.Equal(t, localrepo.ConfigFile, configFile)
}

func TestLoad_DeclaredAndNested(t *testing.T) {
	root := t.TempDir()
	write(t, root, externals.FileName, "# externals\nthird_party/engine ../engine commit=4fz1k9q2ab\nart/lib ../lib tag=v1\n")
	write(t, root, "nested/copy/.nipa/config", "{}")
	write(t, root, "plain/file.txt", "x")

	s := Load(root)
	require.NoError(t, s.Warning())
	require.Equal(t, []string{"art/lib", "third_party/engine"}, s.Declared())

	require.True(t, s.SkipDir("third_party/engine"))
	require.False(t, s.SkipDir("third_party"))
	require.True(t, s.SkipDir("nested/copy"))
	require.False(t, s.SkipDir("nested"))
	require.False(t, s.SkipDir("plain"))
	require.False(t, s.SkipDir(""))
	require.False(t, s.SkipDir("."))

	for rel, want := range map[string]string{
		"third_party/engine":         "third_party/engine",
		"third_party/engine/src/a.c": "third_party/engine",
		"/art/lib/":                  "art/lib",
		"nested/copy":                "nested/copy",
		"nested/copy/deep/file.txt":  "nested/copy",
	} {
		got, ok := s.Covering(rel)
		require.True(t, ok, rel)
		require.Equal(t, want, got, rel)
	}
	for _, rel := range []string{"", ".", "/", "third_party", "third_party/engine2", "nested", "plain/file.txt", "missing/x"} {
		_, ok := s.Covering(rel)
		require.False(t, ok, rel)
	}

	require.NoError(t, s.Check("plain/file.txt"))
	err := s.Check("nested/copy/a.txt")
	require.EqualError(t, err, `path is inside external "nested/copy"; run the command there`)
	var de *domain.Error
	require.True(t, errors.As(err, &de))
	require.Equal(t, 400, de.Code)
	require.Equal(t, "cd nested/copy", de.Action)
}

func TestLoad_BrokenFileFallsBackToNested(t *testing.T) {
	root := t.TempDir()
	write(t, root, externals.FileName, "a ../x\n<<<<<<< ours\n")
	write(t, root, "a/.nipa/config", "{}")
	write(t, root, "b/.keep", "")

	s := Load(root)
	require.ErrorContains(t, s.Warning(), "ignoring the declared externals")
	require.ErrorContains(t, s.Warning(), ".nipaexternals:2")
	require.Empty(t, s.Declared())
	require.True(t, s.SkipDir("a"), "nested copies still count")
	require.False(t, s.SkipDir("b"))
}

func TestLoad_MissingAndUnreadable(t *testing.T) {
	root := t.TempDir()
	s := Load(root)
	require.NoError(t, s.Warning())
	require.Empty(t, s.Declared())

	require.NoError(t, os.Mkdir(filepath.Join(root, externals.FileName), 0o755))
	s = Load(root)
	require.ErrorContains(t, s.Warning(), "cannot read .nipaexternals")
}

func TestNilSet(t *testing.T) {
	var s *Set
	require.NoError(t, s.Warning())
	require.Nil(t, s.Declared())
	require.False(t, s.SkipDir("a"))
	_, ok := s.Covering("a")
	require.False(t, ok)
	require.NoError(t, s.Check("a"))
}

func TestMemoize(t *testing.T) {
	root := t.TempDir()
	s := Load(root).Memoize()
	_, ok := s.Covering("late/file.txt")
	require.False(t, ok)
	write(t, root, "late/.nipa/config", "{}")
	_, ok = s.Covering("late/file.txt")
	require.False(t, ok, "a memoized set answers from its memo")
	_, ok = Load(root).Covering("late/file.txt")
	require.True(t, ok)
}

func TestIsWorkingCopy(t *testing.T) {
	root := t.TempDir()
	require.False(t, IsWorkingCopy(root))
	require.NoError(t, os.Mkdir(filepath.Join(root, ".nipa"), 0o755))
	require.False(t, IsWorkingCopy(root), "a .nipa folder without config is not a working copy yet")
	write(t, root, ".nipa/config", "{}")
	require.True(t, IsWorkingCopy(root))
}

func TestFromFile(t *testing.T) {
	root := t.TempDir()
	// The file on disk is ignored: the content given declares the set.
	write(t, root, externals.FileName, "disk/only ../x commit=4fz1k9q2ab\n")
	write(t, root, "nested/.nipa/config", "{}")

	s := FromFile(root, []byte("vendor/engine ../engine commit=4fz1k9q2ab\nart/lib ../lib tag=v1\n"), true)
	require.NoError(t, s.Warning())
	require.Equal(t, []string{"art/lib", "vendor/engine"}, s.Declared())
	_, ok := s.Covering("disk/only/a.txt")
	require.False(t, ok, "the file on disk declares nothing here")
	b, ok := s.Covering("vendor/engine/file")
	require.True(t, ok)
	require.Equal(t, "vendor/engine", b)
	b, ok = s.Covering("nested/a.txt")
	require.True(t, ok, "nested copies are still found on disk")
	require.Equal(t, "nested", b)

	absent := FromFile(root, []byte("ignored ../x\n"), false)
	require.NoError(t, absent.Warning())
	require.Empty(t, absent.Declared())
	require.True(t, absent.SkipDir("nested"))

	broken := FromFile(root, []byte("a ../x\n<<<<<<< ours\n"), true)
	require.ErrorContains(t, broken.Warning(), "ignoring the declared externals")
	require.Empty(t, broken.Declared())
	require.True(t, broken.SkipDir("nested"))
}

func TestDeclaredCovering(t *testing.T) {
	root := t.TempDir()
	write(t, root, "nested/.nipa/config", "{}")
	s := FromFile(root, []byte("vendor/engine ../engine commit=4fz1k9q2ab\n"), true)
	b, ok := s.DeclaredCovering("/vendor/engine/src/a.c")
	require.True(t, ok)
	require.Equal(t, "vendor/engine", b)
	for _, rel := range []string{"", ".", "vendor", "nested/a.txt"} {
		_, ok := s.DeclaredCovering(rel)
		require.False(t, ok, rel)
	}
	var none *Set
	_, ok = none.DeclaredCovering("a")
	require.False(t, ok)
}

// Declared paths match ignoring case, like the server's push check: on a
// case-insensitive file system Vendor/Engine is the external's folder.
func TestDeclared_IgnoresCase(t *testing.T) {
	root := t.TempDir()
	s := FromFile(root, []byte("vendor/engine ../engine commit=4fz1k9q2ab\n"), true)
	b, ok := s.DeclaredCovering("Vendor/ENGINE/src/a.c")
	require.True(t, ok)
	require.Equal(t, "vendor/engine", b, "the declared spelling is reported")
	require.True(t, s.SkipDir("VENDOR/Engine"))
	require.False(t, s.SkipDir("Vendor/EngineFoo"))
	_, ok = s.DeclaredCovering("Vendor/EngineFoo/a.c")
	require.False(t, ok)
	require.EqualError(t, s.Check("Vendor/Engine/x"), `path is inside external "vendor/engine"; run the command there`)

	empty := FromFile(root, nil, false)
	require.False(t, empty.SkipDir("Vendor"))
	_, ok = empty.DeclaredCovering("Vendor/x")
	require.False(t, ok)
}
