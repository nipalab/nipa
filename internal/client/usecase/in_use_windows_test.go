//go:build windows

package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/nipalab/nipa/internal/client/domain"
)

// hold opens a file the way another program does, sharing only share.
func hold(t *testing.T, path string, share uint32) (release func()) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, 0, 0)
	require.NoError(t, err)
	if share == shareNone {
		// Sharing nothing did not stop reads on GitHub's Windows runners; a
		// lock on the content does. Closing the handle releases it.
		require.NoError(t, windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1<<20, 0, &windows.Overlapped{}))
	}
	open := true
	release = func() {
		if open {
			open = false
			_ = windows.CloseHandle(h)
		}
	}
	t.Cleanup(release)
	return release
}

func shortBackoff(t *testing.T) {
	t.Helper()
	old := inUseBackoff
	inUseBackoff = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { inUseBackoff = old })
}

const (
	shareNone      = 0
	shareReadWrite = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
)

func TestHeldOpen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.bin")
	require.False(t, heldOpen(p), "missing")
	require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))
	require.False(t, heldOpen(p))
	require.False(t, heldOpen(filepath.Dir(p)), "a folder")
	for _, share := range []uint32{shareNone, windows.FILE_SHARE_READ, shareReadWrite} {
		release := hold(t, p, share)
		require.True(t, heldOpen(p), "share %d", share)
		release()
	}
	release := hold(t, p, shareAll)
	require.False(t, heldOpen(p), "a holder that shares deletion does not mind")
	release()
}

// A running program can be opened for deletion, but not replaced.
func TestHeldOpen_RunningProgram(t *testing.T) {
	self, err := os.Executable()
	require.NoError(t, err)
	data, err := os.ReadFile(self)
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "tool.exe")
	require.NoError(t, os.WriteFile(p, data, 0o755))
	require.False(t, heldOpen(p))
	cmd := exec.Command(p, "-test.run=^TestHelperSleep$")
	cmd.Env = append(os.Environ(), "NIPA_TEST_SLEEP=1")
	require.NoError(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	require.Eventually(t, func() bool { return heldOpen(p) }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, os.Chmod(p, 0o444))
	require.True(t, heldOpen(p), "read-only")
	info, err := os.Stat(p)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o200, "it stays read-only")
}

func TestHelperSleep(t *testing.T) {
	if os.Getenv("NIPA_TEST_SLEEP") == "" {
		t.Skip("helper process of TestHeldOpen_RunningProgram")
	}
	time.Sleep(time.Minute)
}

// A file held for a moment, as a scanner does, is replaced once released.
func TestReplaceIn_WaitsForABriefLock(t *testing.T) {
	for _, perm := range []os.FileMode{0o644, 0o444} {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
		require.NoError(t, os.WriteFile(src, []byte("new"), 0o644))
		require.NoError(t, os.WriteFile(dst, []byte("old"), perm))
		release := hold(t, dst, shareReadWrite)
		time.AfterFunc(150*time.Millisecond, release)
		require.NoError(t, replaceFile(src, dst))
		data, err := os.ReadFile(dst)
		require.NoError(t, err)
		require.Equal(t, "new", string(data))
	}
}

func TestMaterializeFile_NamesAFileInUse(t *testing.T) {
	shortBackoff(t)
	lr, root := newDirectRepo(t)
	f := threeWaySide(t, lr, map[string]string{"a.txt": "new\n"})["a.txt"]
	writeRepoFile(t, root, "a.txt", "old\n")
	release := hold(t, filepath.Join(root, "a.txt"), shareReadWrite)
	err := materializeFile(root, toMaterialized(f), 2, lr.OpenChunk)
	var user *domain.Error
	require.ErrorAs(t, err, &user)
	require.Equal(t, `cannot replace "a.txt": another program has it open; close the program using it, then run the command again`, user.Message)
	require.True(t, mayBeInUse(errors.Unwrap(user)), "the cause is kept")
	release()
	require.NoError(t, materializeFile(root, toMaterialized(f), 2, lr.OpenChunk))
}

var heldFrom = map[string]string{"a.txt": "a\n", "big.bin": "bin\x00one", "gone.txt": "g\n", "z.txt": "z\n"}
var heldTo = map[string]string{"a.txt": "a2\n", "big.bin": "bin\x00two", "z.txt": "z2\n"}

// A held file stops an update or switch before it writes anything, whatever
// the holder shares, forced or not; released, the same command goes through.
func TestSync_FileInUseChangesNothing(t *testing.T) {
	shortBackoff(t)
	for _, held := range []string{"big.bin", "a.txt", "gone.txt"} {
		for _, share := range []uint32{shareNone, shareReadWrite} {
			for _, kind := range []string{"update", "switch"} {
				for _, force := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/share=%d/%s/force=%v", held, share, kind, force), func(t *testing.T) {
						server := newDeltaServer(t)
						c, base := newSwapClone(t, server, heldFrom)
						target := server.commit(heldTo)
						release := hold(t, c.path(held), share)
						err := c.move(kind, force, false, target)
						require.ErrorContains(t, err, "1 file(s) to replace or delete are open in another program:\n  "+held)
						require.ErrorContains(t, err, "nothing was changed; close the programs using them, then run the command again")
						release()
						c.requireBase(base, heldFrom)
						require.NoError(t, c.move(kind, force, false, target))
						c.requireAt(target)
					})
				}
			}
		}
	}
}

func TestSync_FileInUseThatSharesDeletionIsReplaced(t *testing.T) {
	server := newDeltaServer(t)
	c, _ := newSwapClone(t, server, heldFrom)
	target := server.commit(heldTo)
	release := hold(t, c.path("big.bin"), shareAll)
	defer release()
	require.NoError(t, c.move("update", false, false, target))
	c.requireAt(target)
}

// A folder renamed by case cannot be while something in it is open.
func TestSync_CaseRenamedFolderInUse(t *testing.T) {
	shortBackoff(t)
	server := newDeltaServer(t)
	from := map[string]string{"src/a.txt": "a\n", "z.txt": "z\n"}
	c, _ := newSwapClone(t, server, from)
	needCaseless(t, c.root)
	writeRepoFile(t, c.root, "src/mine.log", "log\n")
	target := server.commit(map[string]string{"Src/a.txt": "a2\n", "z.txt": "z2\n"})
	release := hold(t, c.path("src/mine.log"), shareAll)
	require.ErrorContains(t, c.move("update", false, false, target), `cannot rename the folder "src" to "Src"`)
	require.Equal(t, map[string]string{"src/a.txt": "a\n", "src/mine.log": "log\n", "z.txt": "z\n"}, c.working(), "no file was written")
	release()
	require.NoError(t, c.move("update", false, false, target))
	require.Equal(t, map[string]string{"Src/a.txt": "a2\n", "Src/mine.log": "log\n", "z.txt": "z2\n"}, c.working())
}

// The old and the new name of a file renamed by case are one file on disk: it
// is reported once.
func TestSync_CaseRenamedFileInUse(t *testing.T) {
	shortBackoff(t)
	from := map[string]string{"eol.txt": "a\n"}
	to := map[string]string{"EOL.txt": "a2\n"}
	const want = "1 file(s) to replace or delete are open in another program:\n  EOL.txt\nnothing was changed"

	server := newDeltaServer(t)
	c, base := newSwapClone(t, server, from)
	needCaseless(t, c.root)
	target := server.commit(to)
	release := hold(t, c.path("eol.txt"), shareReadWrite)
	require.ErrorContains(t, c.move("update", false, false, target), want)
	release()
	c.requireBase(base, from)
	require.NoError(t, c.move("update", false, false, target))
	c.requireAt(target)

	_, root, err := applySwapThreeWay(t, from, from, to, func(root string) {
		release = hold(t, filepath.Join(root, "eol.txt"), shareReadWrite)
	})
	release()
	require.ErrorContains(t, err, want)
	require.Equal(t, from, (&deltaClone{t: t, root: root}).working())
}

// A file opened after the first check is named once when its removal fails.
func TestRemoveLeftFiles_NamesAFileInUse(t *testing.T) {
	shortBackoff(t)
	lr, root := newDirectRepo(t)
	f := threeWaySide(t, lr, map[string]string{"a.txt": "a\n"})["a.txt"]
	writeRepoFile(t, root, "a.txt", "a\n")
	removals := []domain.SnapshotFile{{Path: "a.txt", Hash: f.Hash, Mode: f.Mode, Encoding: f.Encoding}}
	release := hold(t, filepath.Join(root, "a.txt"), shareReadWrite)
	require.EqualError(t, removeLeftFiles(context.Background(), root, struct{}{}, removals),
		`cannot remove "a.txt": another program has it open; close the program using it, then run the command again`)
	release()
	require.NoError(t, removeLeftFiles(context.Background(), root, struct{}{}, removals))
	require.NoFileExists(t, filepath.Join(root, "a.txt"))
}

// Status rereads a file whose time is not older than its fingerprint; locked,
// it cannot be told unchanged.
func TestStatus_LockedFileWithAnUntrustedFingerprint(t *testing.T) {
	ctx := context.Background()
	fx := newShelfFixture(t, heldFrom)
	_, err := fx.wc.Status(ctx)
	require.NoError(t, err)
	entries, err := fx.lr.StatEntries([]string{"big.bin"})
	require.NoError(t, err)
	e := entries["big.bin"]
	e.CachedAt = e.MtimeNS
	require.NoError(t, fx.lr.SaveStatEntries(map[string]domain.StatEntry{"big.bin": e}))
	release := hold(t, filepath.Join(fx.root, "big.bin"), shareNone)
	st, err := fx.wc.Status(ctx)
	require.NoError(t, err)
	require.Contains(t, st.Modified, "big.bin")
	require.Len(t, st.Warnings, 1)
	release()
	st, err = fx.wc.Status(ctx)
	require.NoError(t, err)
	require.Empty(t, st.Modified)
}

func TestRestore_FileInUseChangesNothing(t *testing.T) {
	shortBackoff(t)
	ctx := context.Background()
	fx := newShelfFixture(t, heldFrom)
	c := &deltaClone{t: t, root: fx.root}
	writeRepoFile(t, fx.root, "a.txt", "mine\n")
	writeRepoFile(t, fx.root, "z.txt", "mine\n")
	edited := c.working()
	release := hold(t, c.path("z.txt"), shareReadWrite)
	require.ErrorContains(t, fx.wc.Restore(ctx, []string{"a.txt", "z.txt"}), "open in another program:\n  z.txt")
	require.Equal(t, edited, c.working())
	release()
	require.NoError(t, fx.wc.Restore(ctx, []string{"a.txt", "z.txt"}))
	require.Equal(t, heldFrom, c.working())
}

// Status lists everything next to a file it may not read, names it, and
// keeps no fingerprint for it; the push refuses it by name.
func TestStatus_LockedFile(t *testing.T) {
	ctx := context.Background()
	fx := newShelfFixture(t, heldFrom)
	_, err := fx.wc.Status(ctx)
	require.NoError(t, err)
	writeRepoFile(t, fx.root, "a.txt", "mine\n")
	writeRepoFile(t, fx.root, "big.bin", "bin\x00changed")
	writeRepoFile(t, fx.root, "new.txt", "n\n")
	before, err := fx.lr.StatEntries([]string{"big.bin"})
	require.NoError(t, err)
	release := hold(t, filepath.Join(fx.root, "big.bin"), shareNone)

	for range 2 {
		st, err := fx.wc.Status(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"a.txt", "big.bin"}, st.Modified)
		require.Equal(t, []string{"new.txt"}, st.Untracked)
		require.Empty(t, st.Missing)
		require.Len(t, st.Warnings, 1)
		require.Contains(t, st.Warnings[0], "could not read big.bin:")
	}
	require.NoError(t, fx.wc.RefreshStatEntries([]string{"big.bin", "a.txt"}))
	after, err := fx.lr.StatEntries([]string{"big.bin"})
	require.NoError(t, err)
	require.Equal(t, before, after, "no fingerprint for a file that was not read")

	require.NoError(t, fx.wc.Add(ctx, []string{"big.bin"}))
	require.Equal(t, []string{"big.bin"}, stagedOf(t, fx), "add stages it without reading it")
	snap, err := fx.lr.Snapshot()
	require.NoError(t, err)
	base := map[string]domain.SnapshotFile{}
	for _, f := range snap.Files {
		base[f.Path] = f
	}
	_, _, err = classifyStaged(fx.root, []string{"big.bin"}, base)
	require.ErrorContains(t, err, `cannot read "big.bin": another program has it open and locked`)
	release()
	toRead, _, err := classifyStaged(fx.root, []string{"big.bin"}, base)
	require.NoError(t, err)
	require.True(t, toRead[0].isBinary)
}
