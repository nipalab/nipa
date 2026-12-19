package output

import (
	"testing"

	"github.com/stretchr/testify/require"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
)

func TestNewExternals(t *testing.T) {
	require.Equal(t, []External{}, NewExternals(nil))
	out := NewExternals([]clientDomain.ExternalInfo{
		{Path: "a", URL: "../a", Commit: "1", State: clientDomain.ExternalStateOK},
		{Path: "b", URL: "../b", Branch: "main", Float: true, State: clientDomain.ExternalStateModified, Status: &clientDomain.Status{Modified: []string{"x"}}},
	})
	require.Equal(t, "commit 1", out[0].Pin)
	require.Nil(t, out[0].Status)
	require.Equal(t, "branch main (floating)", out[1].Pin)
	require.Equal(t, &ExternalStatus{Staged: []string{}, Deleted: []string{}, Modified: []string{"x"}, Untracked: []string{}, Missing: []string{}, Conflicts: []string{}}, out[1].Status)
}
