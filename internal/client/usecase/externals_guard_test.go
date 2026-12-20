package usecase

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/externals"
)

// moveOutAndLink moves the folder rel of the parent out of the working copy
// and leaves a symlink to it in its place; it returns the moved folder.
func moveOutAndLink(t *testing.T, root, rel string) string {
	t.Helper()
	outside := filepath.Join(t.TempDir(), filepath.Base(rel))
	require.NoError(t, os.Rename(filepath.Join(root, rel), outside))
	symlinkOrSkip(t, outside, filepath.Join(root, rel))
	return outside
}

func TestExternalsDelete_IntermediateSymlinkRefused(t *testing.T) {
	fx := newExtFixture(t, "vendor/one ../one commit=1\n")
	fx.mustSync(ExternalsSyncOptions{})
	outside := moveOutAndLink(t, fx.root, "vendor")
	copyConfig := filepath.Join(outside, "one", ".nipa", "config")
	require.FileExists(t, copyConfig)

	// A removal by the file is refused.
	fx.write("")
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.Equal(t, ExternalFailed, results[0].Action)
	require.ErrorContains(t, results[0].Err, `refusing to remove "vendor/one": "vendor" is a symbolic link`)
	require.FileExists(t, copyConfig, "nothing outside is deleted")

	// Syncing through the linked folder is refused.
	fx.write("vendor/one ../one commit=1\n")
	results, err = fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.ErrorContains(t, results[0].Err, `refusing to sync "vendor/one": "vendor" is a symbolic link`)

	// nipa externals remove refuses before touching anything: the entry
	// stays declared and nothing is staged.
	_, err = fx.x.Remove(context.Background(), fx.root, "vendor/one", false)
	require.ErrorContains(t, err, `refusing to remove "vendor/one": "vendor" is a symbolic link`)
	require.FileExists(t, copyConfig, "nothing outside is deleted")
	require.Equal(t, "vendor/one ../one commit=1\n", fx.file())
	require.Empty(t, fx.staged())

	// nipa externals pin refuses too, and opens nothing through the link.
	results, err = fx.x.Pin(context.Background(), fx.root, nil)
	require.Error(t, err)
	require.ErrorContains(t, results[0].Err, `refusing to pin "vendor/one": "vendor" is a symbolic link`)

	require.ErrorContains(t, deleteNestedCopy(fx.root, "vendor/one"), "is a symbolic link")
	_, err = nestedRemovable(context.Background(), newExtLocal, fx.root, "vendor/one")
	require.ErrorContains(t, err, "is a symbolic link")
	require.FileExists(t, copyConfig)
}

func TestExternalsDelete_LinkedMountPointOnlyUnlinked(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\ntwo ../two commit=2\n")
	fx.mustSync(ExternalsSyncOptions{})
	real1 := moveOutAndLink(t, fx.root, "one")
	real2 := moveOutAndLink(t, fx.root, "two")
	// Local changes behind the links must not keep the links, nor be lost.
	require.NoError(t, os.WriteFile(filepath.Join(real1, "edit.txt"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(real2, "edit.txt"), []byte("x"), 0o644))

	fx.write("two ../two commit=2\n")
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err, "the linked two is not synced through")
	require.Equal(t, ExternalRemoved, actions(results)["one"])
	require.Equal(t, ExternalFailed, actions(results)["two"])
	_, err = os.Lstat(filepath.Join(fx.root, "one"))
	require.True(t, os.IsNotExist(err), "the link is gone")
	require.FileExists(t, filepath.Join(real1, "edit.txt"))
	require.FileExists(t, filepath.Join(real1, ".nipa", "config"))

	r, err := fx.x.Remove(context.Background(), fx.root, "two", false)
	require.NoError(t, err)
	require.Equal(t, ExternalRemoved, r.Action)
	_, err = os.Lstat(filepath.Join(fx.root, "two"))
	require.True(t, os.IsNotExist(err), "the link is gone")
	require.FileExists(t, filepath.Join(real2, "edit.txt"))
	require.FileExists(t, filepath.Join(real2, ".nipa", "config"))
}

func TestExternalsSync_LinkedCopyNotReplacedOnSourceChange(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\n")
	fx.mustSync(ExternalsSyncOptions{})
	real1 := moveOutAndLink(t, fx.root, "one")
	require.NoError(t, os.WriteFile(filepath.Join(real1, "edit.txt"), []byte("x"), 0o644))

	fx.write("one ../other commit=3\n")
	fx.ops.reset()
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.Equal(t, ExternalFailed, results[0].Action)
	require.ErrorContains(t, results[0].Err, `refusing to sync "one": "one" is a symbolic link`)
	require.Empty(t, fx.ops.calls)
	require.FileExists(t, filepath.Join(real1, "edit.txt"), "the linked copy is left alone")
	require.FileExists(t, filepath.Join(real1, ".nipa", "config"))
	info, err := os.Lstat(filepath.Join(fx.root, "one"))
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink, "the link stays")
}

// A mount point linked to a folder of the working copy itself is refused
// too: the sync would write into the parent's own files.
func TestExternalsSync_MountPointLinkedInsideRefused(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\n")
	inside := filepath.Join(fx.root, "src")
	require.NoError(t, os.MkdirAll(inside, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(inside, "keep.txt"), []byte("k"), 0o644))
	symlinkOrSkip(t, "src", filepath.Join(fx.root, "one"))

	results, err := fx.sync(ExternalsSyncOptions{})
	var syncErr *ExternalsSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, ExternalFailed, results[0].Action)
	require.ErrorContains(t, results[0].Err, `refusing to sync "one": "one" is a symbolic link`)
	require.Empty(t, fx.ops.calls)
	require.NoDirExists(t, filepath.Join(inside, ".nipa"), "nothing is cloned through the link")
	entries, err := os.ReadDir(inside)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.NotContains(t, fx.state().Entries, "one")
}

// An optional entry is refused as well: the link is the mount point
// whatever the mode.
func TestExternalsSync_OptionalLinkedMountPointRefused(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1 optional\n")
	symlinkOrSkip(t, t.TempDir(), filepath.Join(fx.root, "one"))
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.ErrorContains(t, results[0].Err, `refusing to sync "one": "one" is a symbolic link`)
}

func TestExternalsAdd_LinkedMountPointRefused(t *testing.T) {
	for name, target := range map[string]func(t *testing.T, root string) string{
		"outside":  func(t *testing.T, _ string) string { return t.TempDir() },
		"inside":   func(t *testing.T, root string) string { return filepath.Join(root, "src") },
		"dangling": func(t *testing.T, _ string) string { return filepath.Join(t.TempDir(), "gone") },
	} {
		t.Run(name, func(t *testing.T) {
			fx := newExtFixture(t, "")
			require.NoError(t, os.MkdirAll(filepath.Join(fx.root, "src"), 0o755))
			dest := target(t, fx.root)
			symlinkOrSkip(t, dest, filepath.Join(fx.root, "Packages", "ui"))
			_, _, err := fx.x.Add(context.Background(), fx.root, ExternalAddRequest{Path: "Packages/ui", URL: "../ui", Commit: "1"}, ExternalsSyncOptions{})
			require.ErrorContains(t, err, `refusing to sync "Packages/ui": "Packages/ui" is a symbolic link`)
			require.NoFileExists(t, filepath.Join(fx.root, externals.FileName), "the line is not written")
			require.Empty(t, fx.staged())
			require.Empty(t, fx.ops.calls)
			require.NoDirExists(t, filepath.Join(dest, ".nipa"))
		})
	}
}

func TestDeleteNestedCopy_FolderWithLinkInside(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "lib", "one", "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "lib", "one", "src", "a.txt"), []byte("a"), 0o644))
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "precious"), []byte("x"), 0o644))
	symlinkOrSkip(t, outside, filepath.Join(root, "lib", "one", "escape"))

	require.NoError(t, deleteNestedCopy(root, "lib/one"))
	require.NoDirExists(t, filepath.Join(root, "lib", "one"))
	require.DirExists(t, filepath.Join(root, "lib"))
	require.FileExists(t, filepath.Join(outside, "precious"), "links inside are unlinked, not followed")
	require.NoError(t, deleteNestedCopy(root, "missing"), "a missing copy is no error")
}

func TestExternalsSync_LinkedMountPointRefused(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\n")
	fx.mustSync(ExternalsSyncOptions{})
	real1 := moveOutAndLink(t, fx.root, "one")
	copyConfig := filepath.Join(real1, ".nipa", "config")

	// The pin changes: the copy behind the link is not switched.
	fx.write("one ../one commit=2\n")
	fx.ops.reset()
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.Equal(t, ExternalFailed, results[0].Action)
	require.ErrorContains(t, results[0].Err, `refusing to sync "one": "one" is a symbolic link`)
	require.Empty(t, fx.ops.calls)
	require.Equal(t, "1", fx.nested("one").commitID())
	require.FileExists(t, copyConfig)

	// A dangling link is not cloned through.
	require.NoError(t, os.RemoveAll(real1))
	results, err = fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.ErrorContains(t, results[0].Err, `refusing to sync "one": "one" is a symbolic link`)
	require.Empty(t, fx.ops.calls)
	require.NoDirExists(t, real1)
}

func TestExternalsPinAndList_LinkedMountPoint(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\n")
	fx.mustSync(ExternalsSyncOptions{})
	real1 := moveOutAndLink(t, fx.root, "one")
	fx.moveNested("one", "2")

	results, err := fx.x.Pin(context.Background(), fx.root, nil)
	require.Error(t, err)
	require.ErrorContains(t, results[0].Err, `refusing to pin "one": "one" is a symbolic link`)
	require.Equal(t, "one ../one commit=1\n", fx.file(), "the outside copy's commit is not pinned")

	infos, _, err := fx.x.List(context.Background(), fx.root, ExternalsListOptions{})
	require.NoError(t, err)
	require.Equal(t, clientDomain.ExternalStateError, infos[0].State)
	require.Contains(t, infos[0].Detail, `refusing to sync "one": "one" is a symbolic link`)
	require.FileExists(t, filepath.Join(real1, ".nipa", "config"))
}

func TestExternalsSync_FailedRemovalIsRetried(t *testing.T) {
	fx := newExtFixture(t, "vendor/one ../one commit=1\n")
	fx.mustSync(ExternalsSyncOptions{})
	outside := moveOutAndLink(t, fx.root, "vendor")

	// A refused removal keeps the state entry: the next sync retries it.
	fx.write("")
	for range 2 {
		results, err := fx.sync(ExternalsSyncOptions{})
		require.Error(t, err)
		require.Equal(t, ExternalFailed, actions(results)["vendor/one"])
		require.Contains(t, fx.state().Entries, "vendor/one")
	}

	// Once the link is gone the removal succeeds and the state forgets it.
	require.NoError(t, os.Remove(filepath.Join(fx.root, "vendor")))
	require.NoError(t, os.Mkdir(filepath.Join(fx.root, "vendor"), 0o755))
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalRemoved, actions(results)["vendor/one"])
	require.NotContains(t, fx.state().Entries, "vendor/one")
	require.FileExists(t, filepath.Join(outside, "one", ".nipa", "config"))
}
