package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExternalState_Compare(t *testing.T) {
	pinned := ExternalState{URL: "u", Commit: "1", Branch: "main", Tag: "v1"}
	require.True(t, pinned.SamePin(ExternalState{Commit: "1", Branch: "dev"}), "branch and tag are informational next to a commit")
	require.False(t, pinned.SamePin(ExternalState{Commit: "2"}))
	require.False(t, pinned.SamePin(ExternalState{Tag: "v1"}))
	require.True(t, ExternalState{Float: true, Branch: "main"}.SamePin(ExternalState{Float: true, Branch: "main"}))
	require.False(t, ExternalState{Float: true, Branch: "main"}.SamePin(ExternalState{Float: true, Branch: "dev"}))
	require.False(t, ExternalState{Float: true, Branch: "main"}.SamePin(ExternalState{Tag: "main"}))
	require.True(t, ExternalState{Tag: "v1"}.SamePin(ExternalState{Tag: "v1"}))
	require.False(t, ExternalState{Tag: "v1"}.SamePin(ExternalState{Tag: "v2"}))

	require.True(t, pinned.SameSource(ExternalState{URL: "u"}))
	require.False(t, pinned.SameSource(ExternalState{URL: "u", Root: "src"}))
	require.True(t, ExternalState{Sparse: []string{"b", "a", "a"}}.SameSparse(ExternalState{Sparse: []string{"a", "b"}}))
	require.False(t, ExternalState{Sparse: []string{"a"}}.SameSparse(ExternalState{}))
}
