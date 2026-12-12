package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeLockScope(t *testing.T) {
	require.Equal(t, LockScopeGlobal, NormalizeLockScope("global"))
	require.Equal(t, LockScopeBranch, NormalizeLockScope("branch"))
	require.Equal(t, LockScopeBranch, NormalizeLockScope(""))
	require.Equal(t, LockScopeBranch, NormalizeLockScope("weird"))
}

func TestFileLockList_Scope(t *testing.T) {
	var nilList *FileLockList
	require.False(t, nilList.Global())
	require.Equal(t, LockScopeBranch, nilList.Scope())
	require.True(t, (&FileLockList{LockScope: "global"}).Global())
	require.Equal(t, LockScopeBranch, (&FileLockList{}).Scope())
}

func TestLockApplies(t *testing.T) {
	global := &FileLock{Global: true}
	own := &FileLock{Branch: "dev"}
	require.False(t, LockApplies("global", nil, "main", true))
	require.True(t, LockApplies("global", own, "main", true))
	require.True(t, LockApplies("global", global, "dev", false))
	require.True(t, LockApplies("branch", global, "main", true))
	require.False(t, LockApplies("branch", global, "dev", false))
	require.True(t, LockApplies("branch", own, "dev", false))
	require.False(t, LockApplies("branch", own, "main", true))
}
