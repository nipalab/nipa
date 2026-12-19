package localrepo

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
)

func TestExternalsState_RoundTrip(t *testing.T) {
	lr := newTestLocalRepo(t)

	got, err := lr.LoadExternalsState()
	require.NoError(t, err)
	require.NotNil(t, got.Entries)
	require.Empty(t, got.Entries)

	state := &domain.ExternalsState{Entries: map[string]domain.ExternalState{
		"third_party/engine": {URL: "http://h/acme/engine", Commit: "4fz1k9q2ab", Branch: "main", CheckedOut: "4fz1k9q2ab", AppliedAt: 17},
		"art/shared":         {URL: "http://h/acme/art", Float: true, Branch: "main", Sparse: []string{"a", "b"}, Optional: true, Root: "src", Error: "no permission"},
	}}
	require.NoError(t, lr.SaveExternalsState(state))
	got, err = lr.LoadExternalsState()
	require.NoError(t, err)
	require.Equal(t, state, got)

	require.NoError(t, lr.SaveExternalsState(&domain.ExternalsState{}))
	got, err = lr.LoadExternalsState()
	require.NoError(t, err)
	require.Empty(t, got.Entries)
	require.NoError(t, lr.SaveExternalsState(nil))
}

func TestExternalsState_EmptyEntriesInJSON(t *testing.T) {
	lr := newTestLocalRepo(t)
	require.NoError(t, lr.SaveExternalsState(&domain.ExternalsState{Entries: map[string]domain.ExternalState{"a": {}}}))
	_, err := lr.db.Exec(`UPDATE meta SET value = '{}' WHERE key = 'externals_state'`)
	require.NoError(t, err)
	got, err := lr.LoadExternalsState()
	require.NoError(t, err)
	require.NotNil(t, got.Entries)

	_, err = lr.db.Exec(`UPDATE meta SET value = 'nope' WHERE key = 'externals_state'`)
	require.NoError(t, err)
	_, err = lr.LoadExternalsState()
	require.Error(t, err)
}

func TestExternalsState_NotInitialized(t *testing.T) {
	lr := NewLocalRepo()
	_, err := lr.LoadExternalsState()
	require.Error(t, err)
	require.Error(t, lr.SaveExternalsState(&domain.ExternalsState{}))
}
