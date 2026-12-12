package output

import (
	"testing"

	"github.com/stretchr/testify/require"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
)

func TestNewLock_UsesGrantedScope(t *testing.T) {
	require.Equal(t, Lock{}, NewLock(nil))
	require.Equal(t, "global", NewLock(&clientDomain.FileLock{Path: "a", Global: true, LockScope: "global"}).Scope)
	require.Equal(t, "mainline", NewLock(&clientDomain.FileLock{Path: "a", Global: true, LockScope: "branch"}).Scope)
	require.Equal(t, "branch", NewLock(&clientDomain.FileLock{Path: "a", Branch: "f", LockScope: "branch"}).Scope)
}
