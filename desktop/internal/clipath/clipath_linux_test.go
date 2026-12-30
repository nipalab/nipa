package clipath

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckAndInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	exe := app(t)
	bin := filepath.Join(home, ".local", "bin")

	bare := filepath.Join(t.TempDir(), "nipa-desktop")
	require.Equal(t, State{Status: StatusUnavailable}, Check(bare))
	_, err := Install(bare)
	require.Error(t, err)

	require.Equal(t, State{Status: StatusMissing}, Check(exe))
	st, err := Install(exe)
	require.NoError(t, err)
	want := State{Status: StatusRelogin, Path: filepath.Join(bin, "nipa")}
	require.Equal(t, want, st, "the folder is not on this PATH")
	st, err = Install(exe)
	require.NoError(t, err)
	require.Equal(t, want, st)

	t.Setenv("PATH", bin)
	require.Equal(t, State{Status: StatusReady, Path: filepath.Join(bin, "nipa")}, Check(exe))
}

func TestInstall_KeepsAForeignFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".local", "bin", "nipa"), 0o755))
	_, err := Install(app(t))
	require.ErrorContains(t, err, "not a link")

	t.Setenv("HOME", "")
	_, err = Install(app(t))
	require.Error(t, err)
}
