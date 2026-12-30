package clipath

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/desktop/internal/companion"
)

func app(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, companion.Name()), []byte("cli"), 0o755))
	return filepath.Join(dir, "nipa-desktop")
}

func TestLink(t *testing.T) {
	target := filepath.Join(filepath.Dir(app(t)), companion.Name())
	dir := t.TempDir()
	name := filepath.Join(dir, "a", "b", "nipa")
	require.NoError(t, link(target, name))
	got, err := os.Readlink(name)
	require.NoError(t, err)
	require.Equal(t, target, got)

	stale := filepath.Join(dir, "stale")
	require.NoError(t, os.Symlink(filepath.Join(dir, "gone"), stale))
	require.NoError(t, link(target, stale), "a dangling link is replaced")
	require.True(t, isFile(stale))

	real := filepath.Join(dir, "real")
	require.NoError(t, os.WriteFile(real, []byte("mine"), 0o600))
	require.ErrorContains(t, link(target, real), "not a link")
	data, err := os.ReadFile(real)
	require.NoError(t, err)
	require.Equal(t, "mine", string(data))
	require.Error(t, link(target, filepath.Join(real, "nipa")), "a file in the way of the folder")
}

func TestAdminScript(t *testing.T) {
	require.Equal(t,
		`do shell script "/bin/mkdir -p '/usr/local/bin' && /bin/ln -sfn '/Applications/Nipa.app/Contents/MacOS/nipa' '/usr/local/bin/nipa'" with administrator privileges`,
		adminScript("/Applications/Nipa.app/Contents/MacOS/nipa", "/usr/local/bin/nipa"))
	require.Contains(t, adminScript(`/A'b"c\d/nipa`, "/x/nipa"), `'/A'\\''b\"c\\d/nipa'`)
}

func TestTemporary(t *testing.T) {
	require.True(t, temporary("/Volumes/Nipa/Nipa.app/Contents/MacOS/nipa"))
	require.True(t, temporary("/private/var/folders/x/AppTranslocation/1/d/Nipa.app/Contents/MacOS/nipa"))
	require.False(t, temporary("/Applications/Nipa.app/Contents/MacOS/nipa"))
}

func TestAddToList(t *testing.T) {
	for _, tc := range []struct {
		list, dir, want string
		changed         bool
	}{
		{"", `C:\Nipa`, `C:\Nipa`, true},
		{`%USERPROFILE%\bin;`, `C:\Nipa`, `%USERPROFILE%\bin;C:\Nipa`, true},
		{`C:\a;c:\nipa\;C:\b`, `C:\Nipa`, `C:\a;c:\nipa\;C:\b`, false},
		{`"C:\Nipa";C:\b`, `C:\Nipa`, `"C:\Nipa";C:\b`, false},
	} {
		got, changed := addToList(tc.list, tc.dir)
		require.Equal(t, tc.want, got)
		require.Equal(t, tc.changed, changed)
	}
}
