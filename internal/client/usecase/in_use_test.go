package usecase

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
)

func TestRetryInUse_OtherErrorsAreNotRetried(t *testing.T) {
	calls := 0
	err := retryInUse(func() error { calls++; return fs.ErrNotExist })
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.Equal(t, 1, calls)
	require.NoError(t, retryInUse(func() error { return nil }))
}

func TestInUseErrors_LeaveOtherErrorsAlone(t *testing.T) {
	root := t.TempDir()
	other := errors.New("disk full")
	require.Equal(t, other, writeError(root, "replace", "a", other))
	require.Equal(t, other, readError(root, "a", other))
	require.EqualError(t, removeError(root, "a", other), "remove a: disk full")
	require.NoError(t, writeError(root, "replace", "a", nil))
	require.NoError(t, readError(root, "a", nil))
	require.NoError(t, checkReplaceable(context.Background(), root, []string{"missing"}, true))
}

func TestStatusFile_UnreadWarning(t *testing.T) {
	require.Empty(t, unreadWarning(nil))
	require.Contains(t, unreadWarning([]string{"b.bin", "a.bin"}), "could not read a.bin, b.bin:")
	require.Contains(t, unreadWarning(make([]string, maxListedLocalChanges+3)), " and 3 more")
}

// A staged file that cannot be read stops the push: guessing its kind would
// send a binary as text once it is readable again.
func TestClassifyStaged_UnreadableFileIsAnError(t *testing.T) {
	root := t.TempDir()
	writeRepoFile(t, root, "a.bin", "bin\x00")
	if os.Geteuid() == 0 || filesCanBeHeld {
		t.Skip("needs a permission that keeps the file from being read")
	}
	require.NoError(t, os.Chmod(filepath.Join(root, "a.bin"), 0))
	_, _, err := classifyStaged(root, []string{"a.bin"}, map[string]domain.SnapshotFile{})
	require.ErrorIs(t, err, fs.ErrPermission)
}
