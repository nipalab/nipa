package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProjectSettings(t *testing.T) {
	require.Equal(t, LockScopeGlobal, ProjectSettings{}.EffectiveLockScope())
	require.Equal(t, LockScopeBranch, ProjectSettings{LockScope: LockScopeBranch}.EffectiveLockScope())

	require.NoError(t, ProjectSettings{}.Validate())
	require.NoError(t, ProjectSettings{LockScope: LockScopeGlobal}.Validate())
	require.NoError(t, ProjectSettings{LockScope: LockScopeBranch}.Validate())
	require.Error(t, ProjectSettings{LockScope: "galaxy"}.Validate())
}

func TestParseProjectSettings(t *testing.T) {
	s, err := ParseProjectSettings(nil)
	require.NoError(t, err)
	require.Equal(t, ProjectSettings{}, s)

	s, err = ParseProjectSettings([]byte(`{"lock_scope":"branch","future":{"x":1}}`))
	require.NoError(t, err)
	require.Equal(t, LockScopeBranch, s.LockScope, "unknown keys are ignored")

	_, err = ParseProjectSettings([]byte(`{`))
	require.Error(t, err)

	_, ok := ProjectSettingKeys[ProjectSettingLockScope]
	require.True(t, ok)
}
