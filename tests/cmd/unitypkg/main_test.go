package main

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	realPackage = "../../../plugins/unity/com.nipalab.nipa"
	manifest    = `{"name": "com.example.pkg", "version": "1.2.3"}`
)

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	file := filepath.Join(dir, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(content), 0o644))
}

func read(t *testing.T, dir, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	require.NoError(t, err)
	return string(data)
}

// newPackage returns a package whose .meta files are complete, next to names
// Unity skips and an empty folder that neither git nor npm would carry.
func newPackage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "package.json", manifest)
	write(t, dir, "CHANGELOG.md", "# Changelog\n\n## [1.2.3] - 2027-01-01\n\n## [1.0.0]\n")
	write(t, dir, "Editor/Core/A.cs", "class A {}")
	write(t, dir, "Editor/Pkg.asmdef", "{}")
	write(t, dir, "Documentation~/index.md", "docs")
	write(t, dir, ".hidden/x.cs", "")
	write(t, dir, "Editor/.DS_Store", "")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Empty"), 0o755))
	msg, err := run([]string{"fix", dir})
	require.NoError(t, err)
	require.Equal(t, "created 6 .meta file(s)", msg)
	return dir
}

func pack(t *testing.T, dir string, skip func(string) bool) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "pkg.tgz")
	f, err := os.Create(file)
	require.NoError(t, err)
	gz := gzip.NewWriter(f)
	w := tar.NewWriter(gz)
	require.NoError(t, w.WriteHeader(&tar.Header{Name: "package/", Typeflag: tar.TypeDir, Mode: 0o755}))
	src, err := loadDir(dir)
	require.NoError(t, err)
	for p, data := range src {
		if skip != nil && skip(p) {
			continue
		}
		require.NoError(t, w.WriteHeader(&tar.Header{Name: "package/" + p, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}))
		_, err := w.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	require.NoError(t, gz.Close())
	require.NoError(t, f.Close())
	return file
}

func TestRealPackage(t *testing.T) {
	_, err := run([]string{"check", realPackage})
	require.NoError(t, err)
}

func TestFixWritesTheImporterOfEachType(t *testing.T) {
	dir := newPackage(t)
	for rel, want := range map[string]string{
		"Editor.meta":            "folderAsset: yes\nDefaultImporter:",
		"Editor/Core.meta":       "folderAsset: yes\nDefaultImporter:",
		"Editor/Core/A.cs.meta":  "MonoImporter:\n  externalObjects: {}\n  serializedVersion: 2\n",
		"Editor/Pkg.asmdef.meta": "AssemblyDefinitionImporter:",
		"package.json.meta":      "PackageManifestImporter:",
		"CHANGELOG.md.meta":      "TextScriptImporter:",
	} {
		meta := read(t, dir, rel)
		require.True(t, strings.HasPrefix(meta, "fileFormatVersion: 2\nguid: "), rel)
		require.Contains(t, meta, want, rel)
	}
	for _, rel := range []string{"Documentation~.meta", "Documentation~/index.md.meta", ".hidden.meta", "Editor/.DS_Store.meta", "Empty.meta"} {
		require.NoFileExists(t, filepath.Join(dir, rel))
	}
	require.NoFileExists(t, dir+".meta")
}

func TestFixKeepsExistingFiles(t *testing.T) {
	dir := newPackage(t)
	before := read(t, dir, "Editor/Core/A.cs.meta")
	write(t, dir, "Editor/B.cs", "class B {}")
	msg, err := run([]string{"fix", dir})
	require.NoError(t, err)
	require.Equal(t, "created 1 .meta file(s)", msg)
	require.Equal(t, before, read(t, dir, "Editor/Core/A.cs.meta"))
	msg, err = run([]string{"fix", dir})
	require.NoError(t, err)
	require.Equal(t, "created 0 .meta file(s)", msg)
}

func TestFixRefusesAMovedAsset(t *testing.T) {
	dir := newPackage(t)
	require.NoError(t, os.Rename(filepath.Join(dir, "Editor/Core/A.cs"), filepath.Join(dir, "Editor/A.cs")))
	_, err := run([]string{"fix", dir})
	require.ErrorContains(t, err, "Editor/Core/A.cs.meta")
	require.NoFileExists(t, filepath.Join(dir, "Editor/A.cs.meta"))
}

func TestFixRefusesUnknownTypesBeforeWriting(t *testing.T) {
	dir := newPackage(t)
	write(t, dir, "Editor/B.cs", "class B {}")
	write(t, dir, "Editor/icon.png", "png")
	_, err := run([]string{"fix", dir})
	require.ErrorContains(t, err, "Editor/icon.png: open the package in Unity")
	require.NoFileExists(t, filepath.Join(dir, "Editor/B.cs.meta"))
}

func TestFixReportsRemainingProblems(t *testing.T) {
	dir := newPackage(t)
	write(t, dir, "Editor.meta", "guid: nope\n")
	_, err := run([]string{"fix", dir})
	require.ErrorContains(t, err, "Editor.meta: no valid guid")
}

func TestWriteNewNeverOverwrites(t *testing.T) {
	dir := newPackage(t)
	require.ErrorIs(t, writeNew(filepath.Join(dir, "Editor.meta"), "x"), os.ErrExist)
}

func TestCheckFailures(t *testing.T) {
	const guid = "0123456789abcdef0123456789abcdef"
	for name, tc := range map[string]struct {
		breakIt func(t *testing.T, dir string)
		want    string
	}{
		"missing file meta": {func(t *testing.T, dir string) {
			require.NoError(t, os.Remove(filepath.Join(dir, "Editor/Core/A.cs.meta")))
		}, "Editor/Core/A.cs: no .meta file"},
		"missing folder meta": {func(t *testing.T, dir string) {
			require.NoError(t, os.Remove(filepath.Join(dir, "Editor/Core.meta")))
		}, "Editor/Core: no .meta file"},
		"orphan": {func(t *testing.T, dir string) {
			write(t, dir, "Editor/Gone.cs.meta", "guid: "+guid+"\n")
		}, "Editor/Gone.cs.meta: its asset does not exist"},
		"meta of an empty folder": {func(t *testing.T, dir string) {
			write(t, dir, "Empty.meta", "guid: "+guid+"\n")
		}, "Empty.meta: its asset does not exist"},
		"no guid":   {func(t *testing.T, dir string) { write(t, dir, "Editor.meta", "") }, "Editor.meta: no valid guid"},
		"short":     {func(t *testing.T, dir string) { write(t, dir, "Editor.meta", "guid: "+guid[1:]+"\n") }, "Editor.meta: no valid guid"},
		"uppercase": {func(t *testing.T, dir string) { write(t, dir, "Editor.meta", "guid: "+strings.ToUpper(guid)+"\n") }, "Editor.meta: no valid guid"},
		"too long":  {func(t *testing.T, dir string) { write(t, dir, "Editor.meta", "guid: "+guid+"0\n") }, "Editor.meta: no valid guid"},
		"duplicate guid": {func(t *testing.T, dir string) {
			write(t, dir, "Editor/Core.meta", read(t, dir, "Editor.meta"))
		}, "is already used by Editor.meta"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := newPackage(t)
			tc.breakIt(t, dir)
			_, err := run([]string{"check", dir})
			require.ErrorContains(t, err, "1 problem(s)")
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestCheckAcceptsCRLF(t *testing.T) {
	dir := newPackage(t)
	write(t, dir, "Editor.meta", strings.ReplaceAll(read(t, dir, "Editor.meta"), "\n", "\r\n"))
	_, err := run([]string{"check", dir})
	require.NoError(t, err)
}

func TestCheckTarball(t *testing.T) {
	dir := newPackage(t)
	check := func(tarball string) error {
		_, err := run([]string{"check", "-tarball", tarball, dir})
		return err
	}
	good := pack(t, dir, nil)
	require.NoError(t, check(good))

	err := check(pack(t, dir, func(p string) bool { return strings.HasSuffix(p, ".meta") }))
	require.ErrorContains(t, err, "Editor/Core/A.cs.meta: not in the tarball")
	require.ErrorContains(t, err, "tarball: Editor/Core/A.cs: no .meta file")

	write(t, dir, "Editor/Core/A.cs", "class A { int x; }")
	require.ErrorContains(t, check(good), "Editor/Core/A.cs: differs from the tarball")

	require.ErrorIs(t, check(filepath.Join(dir, "none.tgz")), os.ErrNotExist)
	require.Error(t, check(filepath.Join(dir, "package.json")))

	truncated := filepath.Join(t.TempDir(), "cut.tgz")
	data, err := os.ReadFile(good)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(truncated, data[:len(data)/2], 0o644))
	require.ErrorContains(t, check(truncated), "cut.tgz")
}

func TestRelease(t *testing.T) {
	for name, tc := range map[string]struct {
		version, packageVersion, changelog, want string
	}{
		"ready":                     {"v1.2.3", "1.2.3", "## [1.2.3]\n", ""},
		"ready, dated":              {"v1.2.3", "1.2.3", "# Log\n\n## 1.2.3 - 2027-01-01\n", ""},
		"package differs":           {"v1.2.4", "1.2.3", "## [1.2.4]\n", "package.json (1.2.3)"},
		"changelog differs":         {"v1.2.3", "1.2.3", "## [1.2.2]\n", "CHANGELOG.md (1.2.2)"},
		"unreleased on top":         {"v1.2.3", "1.2.3", "## [Unreleased]\n\n## [1.2.3]\n", "CHANGELOG.md (Unreleased)"},
		"no changelog":              {"v1.2.3", "1.2.3", "", "CHANGELOG.md ()"},
		"prerelease, unreleased":    {"v1.2.3-rc.1", "1.2.3-rc.1", "## [Unreleased]\n", ""},
		"prerelease, named":         {"v1.2.3-rc.1", "1.2.3-rc.1", "## [1.2.3-rc.1]\n", ""},
		"prerelease, other section": {"v1.2.3-rc.1", "1.2.3-rc.1", "## [1.2.2]\n", "CHANGELOG.md (1.2.2)"},
		"prerelease, package":       {"v1.2.3-rc.1", "1.2.3", "## [Unreleased]\n", "package.json (1.2.3)"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "package.json", `{"version": "`+tc.packageVersion+`"}`)
			write(t, dir, "CHANGELOG.md", tc.changelog)
			_, err := run([]string{"release", tc.version, dir})
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
		})
	}
	dir := t.TempDir()
	write(t, dir, "package.json", "{")
	_, err := run([]string{"release", "v1.2.3", dir})
	require.ErrorContains(t, err, "package.json:")
}

func TestBadArguments(t *testing.T) {
	dir := newPackage(t)
	for _, args := range [][]string{nil, {"check"}, {"fix"}, {"release", dir}, {"nope", dir}, {"fix", "-tarball", "x", dir}} {
		_, err := run(args)
		require.ErrorContains(t, err, "usage:", "%v", args)
	}
	for _, args := range [][]string{{"check", t.TempDir()}, {"fix", t.TempDir()}, {"release", "v1.2.3", t.TempDir()}} {
		_, err := run(args)
		require.ErrorContains(t, err, "has no package.json", "%v", args)
	}
	_, err := run([]string{"check", filepath.Join(dir, "none")})
	require.ErrorIs(t, err, os.ErrNotExist)
}
