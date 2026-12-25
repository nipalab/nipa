package ignore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/pathmatch"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func TestDetectGenerated(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "game", "ProjectSettings"), 0o755))
	writeFile(t, root, "unreal/Shooter.uproject", "{}")

	got := DetectGenerated(root, []string{
		"web/node_modules/a/index.js",
		"web/node_modules/a/node_modules/b/index.js",
		"web/node_modules/c.js",
		"web/.next/cache/x",
		"game/Library/ArtifactDB",
		"game/Assets/Library/notes.txt",
		"Library/books.txt",
		"unreal/Intermediate/Build/x.obj",
		"other/Intermediate/x",
		"src/main.go",
		"node_modules",
	})
	require.Equal(t, []Generated{
		{Dir: "web/node_modules", Files: 3, Pattern: "node_modules/"},
		{Dir: "game/Library", Files: 1, Pattern: "/game/Library/"},
		{Dir: "unreal/Intermediate", Files: 1, Pattern: "/unreal/Intermediate/"},
		{Dir: "web/.next", Files: 1, Pattern: ".next/"},
	}, got)
	require.Empty(t, DetectGenerated(root, nil))
}

func TestDetectGenerated_UnityAtRoot(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "ProjectSettings"), 0o755))
	got := DetectGenerated(root, []string{"Library/a", "Temp/b", "Assets/c.png"})
	require.Equal(t, []Generated{
		{Dir: "Library", Files: 1, Pattern: "/Library/"},
		{Dir: "Temp", Files: 1, Pattern: "/Temp/"},
	}, got)
}

func TestRuleFor(t *testing.T) {
	tests := []struct {
		rel  string
		dir  bool
		want string
	}{
		{"notes.txt", false, "/notes.txt"},
		{"Assets/Mesh/hero.fbx", false, "/Assets/Mesh/hero.fbx"},
		{"Library", true, "/Library/"},
		{"Assets/Mesh", true, "/Assets/Mesh/"},
	}
	for _, tt := range tests {
		got, err := RuleFor(tt.rel, tt.dir)
		require.NoError(t, err)
		require.Equal(t, tt.want, got)
		p := parseRule(t, got)
		require.True(t, p.Matches(tt.rel, tt.dir), "%q should match %q", got, tt.rel)
		if strings.Contains(tt.rel, "/") {
			require.False(t, p.Matches("elsewhere/"+tt.rel, tt.dir), "%q must be anchored", got)
		} else {
			require.False(t, p.Matches("sub/"+tt.rel, tt.dir), "%q must be anchored", got)
		}
	}
}

func TestRuleFor_RejectsUnsupportedPaths(t *testing.T) {
	for _, rel := range []string{"", ".", "/abs", "dir/", "a//b", "../x", "a/../b", "a*", "a?", " a", "a ", "a\nb"} {
		_, err := RuleFor(rel, false)
		require.Error(t, err, "%q", rel)
	}
}

func parseRule(t *testing.T, rule string) *pathmatch.Patterns {
	t.Helper()
	return pathmatch.Compile([]string{rule})
}

func TestAppendLocalRules(t *testing.T) {
	root := t.TempDir()
	n, err := AppendLocalRules(root, []string{"/build/", "/notes.txt"})
	require.NoError(t, err)
	require.Equal(t, 2, n)
	data, err := os.ReadFile(filepath.Join(root, ".nipa", "ignore"))
	require.NoError(t, err)
	require.Equal(t, "/build/\n/notes.txt\n", string(data))
	_, err = os.Stat(filepath.Join(root, FileName))
	require.True(t, os.IsNotExist(err), "local rules never touch .nipaignore")

	n, err = AppendLocalRules(root, []string{"/build/"})
	require.NoError(t, err)
	require.Zero(t, n)

	m, err := New(root)
	require.NoError(t, err)
	require.True(t, m.Ignores("build/a.o", false))
	require.True(t, m.Ignores("notes.txt", false))
}

func TestAppendLocalRules_Errors(t *testing.T) {
	_, err := AppendLocalRules(filepath.Join(t.TempDir(), "missing"), []string{"x"})
	require.Error(t, err)

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, err = AppendLocalRules(file, []string{"x"})
	require.Error(t, err)

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, ".nipa"), []byte("x"), 0o644))
	_, err = AppendLocalRules(root, []string{"x"})
	require.Error(t, err)
}

func TestAppendRules(t *testing.T) {
	root := t.TempDir()
	n, err := AppendRules(root, []string{"node_modules/", " ", "node_modules/"})
	require.NoError(t, err)
	require.Equal(t, 1, n)

	writeFile(t, root, FileName, "*.tmp")
	n, err = AppendRules(root, []string{"*.tmp", ".next/"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	data, _ := os.ReadFile(filepath.Join(root, FileName))
	require.Equal(t, "*.tmp\n.next/\n", string(data))

	n, err = AppendRules(root, []string{"*.tmp"})
	require.NoError(t, err)
	require.Zero(t, n)

	m, err := New(root)
	require.NoError(t, err)
	require.True(t, m.Ignores("app/.next", true))
}

func TestImportGitignore(t *testing.T) {
	root := t.TempDir()
	_, err := ImportGitignore(root)
	require.Error(t, err)
	require.False(t, CanImportGitignore(root))

	writeFile(t, root, GitignoreFile, "# deps\nnode_modules/\n\n*.log\n[Bb]uild/\nfoo\\#\n")
	require.True(t, CanImportGitignore(root))
	res, err := ImportGitignore(root)
	require.NoError(t, err)
	require.Equal(t, 4, res.Added)
	require.Equal(t, []string{"[Bb]uild/", `foo\#`}, res.Unsupported)
	require.False(t, CanImportGitignore(root))

	data, _ := os.ReadFile(filepath.Join(root, FileName))
	require.Equal(t, "# imported from .gitignore\nnode_modules/\n*.log\n[Bb]uild/\nfoo\\#\n", string(data))

	writeFile(t, root, FileName, "keep/\n")
	res, err = ImportGitignore(root)
	require.NoError(t, err)
	require.Equal(t, 4, res.Added)
	data, _ = os.ReadFile(filepath.Join(root, FileName))
	require.Equal(t, "keep/\n\n# imported from .gitignore\nnode_modules/\n*.log\n[Bb]uild/\nfoo\\#\n", string(data))

	res, err = ImportGitignore(root)
	require.NoError(t, err)
	require.Zero(t, res.Added)
}

func TestAppendRules_Errors(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, FileName), 0o755))
	_, err := AppendRules(root, []string{"x"})
	require.Error(t, err)

	ro := t.TempDir()
	require.NoError(t, os.Chmod(ro, 0o500))
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	if os.Geteuid() != 0 {
		_, err = AppendRules(ro, []string{"x"})
		require.Error(t, err)
	}
}

func TestImportGitignore_BOM(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, GitignoreFile, "\xef\xbb\xbfnode_modules/\n*.log\n")
	writeFile(t, root, FileName, "\xef\xbb\xbfnode_modules/\n")
	res, err := ImportGitignore(root)
	require.NoError(t, err)
	require.Equal(t, 1, res.Added)

	root = t.TempDir()
	writeFile(t, root, GitignoreFile, "\xef\xbb\xbfnode_modules/\n")
	_, err = ImportGitignore(root)
	require.NoError(t, err)
	data, _ := os.ReadFile(filepath.Join(root, FileName))
	require.Equal(t, "# imported from .gitignore\nnode_modules/\n", string(data))
}

func TestAppendRules_ReplacesALinkedIgnoreFile(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "shared-ignore")
	require.NoError(t, os.WriteFile(target, []byte("*.tmp\n"), 0o644))
	if err := os.Symlink(target, filepath.Join(root, FileName)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	added, err := AppendRules(root, []string{"*.tmp", "*.log"})
	require.NoError(t, err)
	require.Equal(t, 1, added)
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "*.tmp\n", string(got), "the link target is never written")
	info, err := os.Lstat(filepath.Join(root, FileName))
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular(), "the link is replaced by a real file")
	got, err = os.ReadFile(filepath.Join(root, FileName))
	require.NoError(t, err)
	require.Equal(t, "*.tmp\n*.log\n", string(got), "the rules in effect are kept")
	requireOnly(t, root, FileName)
}

func TestAppendRules_KeepsTheFileMode(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, FileName, "a\n")
	require.NoError(t, os.Chmod(filepath.Join(root, FileName), 0o600))
	_, err := AppendRules(root, []string{"b"})
	require.NoError(t, err)
	info, err := os.Stat(filepath.Join(root, FileName))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	requireOnly(t, root, FileName)
}

func TestAppendRules_LineEndings(t *testing.T) {
	for name, tc := range map[string]struct{ old, want string }{
		"new file":                 {"", "/x\n/y/\n"},
		"LF":                       {"a\nb\n", "a\nb\n/x\n/y/\n"},
		"CRLF":                     {"a\r\nb\r\n", "a\r\nb\r\n/x\r\n/y/\r\n"},
		"CRLF without a final one": {"a\r\nb", "a\r\nb\r\n/x\r\n/y/\r\n"},
		"CRLF with a BOM":          {"\xef\xbb\xbfa\r\n", "\xef\xbb\xbfa\r\n/x\r\n/y/\r\n"},
		"mixed":                    {"a\r\nb\nc\r\n", "a\r\nb\nc\r\n/x\n/y/\n"},
		"no line ending":           {"a", "a\n/x\n/y/\n"},
		"a rule already there":     {"/x\r\n", "/x\r\n/y/\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			local := filepath.Join(root, filepath.FromSlash(localFile))
			require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o755))
			for file, add := range map[string]func(string, []string) (int, error){
				filepath.Join(root, FileName): AppendRules,
				local:                         AppendLocalRules,
			} {
				require.NoError(t, os.WriteFile(file, []byte(tc.old), 0o644))
				_, err := add(root, []string{"/x", "/y/"})
				require.NoError(t, err)
				got, err := os.ReadFile(file)
				require.NoError(t, err)
				require.Equal(t, tc.want, string(got))
			}
		})
	}
}

func TestImportGitignore_LineEndings(t *testing.T) {
	for name, tc := range map[string]struct{ git, old, want string }{
		"into a CRLF file":          {"*.log\ntmp/\n", "keep/\r\n", "keep/\r\n\r\n# imported from .gitignore\r\n*.log\r\ntmp/\r\n"},
		"a CRLF .gitignore into LF": {"*.log\r\ntmp/\r\n", "keep/\n", "keep/\n\n# imported from .gitignore\n*.log\ntmp/\n"},
		"into a file cut short":     {"*.log\n", "a\r\nkeep/", "a\r\nkeep/\r\n\r\n# imported from .gitignore\r\n*.log\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, GitignoreFile, tc.git)
			writeFile(t, root, FileName, tc.old)
			_, err := ImportGitignore(root)
			require.NoError(t, err)
			got, err := os.ReadFile(filepath.Join(root, FileName))
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

func TestAppendRules_ReportsAWriteFailure(t *testing.T) {
	_, err := AppendRules(filepath.Join(t.TempDir(), "missing"), []string{"a"})
	require.ErrorContains(t, err, "write ignore rules")
}

// requireOnly asserts dir holds exactly names: no temp file is left behind.
func requireOnly(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	require.ElementsMatch(t, names, got)
}
