package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/output"
	"github.com/nipalab/nipa/internal/client/usecase"
)

func TestExternalsTool(t *testing.T) {
	root := setupRepo(t, map[string]string{".nipaexternals": "lib /org/lib commit=6y1 branch=main\n"})
	x := usecase.NewExternals(func() usecase.ExternalsLocalRepo { return localrepo.NewLocalRepo() }, nil)
	session := connect(t, Options{NewUseCases: func() UseCases { return UseCases{Externals: x} }})

	list := decode[output.ExternalsList](t, call(t, session, "nipa_externals", map[string]any{"repo": root}))
	require.Len(t, list.Externals, 1)
	ext := list.Externals[0]
	require.Equal(t, "lib", ext.Path)
	require.Equal(t, "/org/lib", ext.URL)
	require.Equal(t, "commit 6y1", ext.Pin)
	require.Equal(t, "missing", ext.State)

	list = decode[output.ExternalsList](t, call(t, session, "nipa_externals", map[string]any{"repo": root, "status": true}))
	require.Len(t, list.Externals, 1)

	res := call(t, session, "nipa_externals", map[string]any{"repo": t.TempDir()})
	require.True(t, res.IsError)

	broken := setupRepo(t, map[string]string{".nipaexternals": "lib\n"})
	res = call(t, session, "nipa_externals", map[string]any{"repo": broken})
	require.True(t, res.IsError)

	plain := connect(t, Options{NewUseCases: func() UseCases { return UseCases{} }})
	res = call(t, plain, "nipa_externals", map[string]any{"repo": root})
	require.True(t, res.IsError)
	require.Contains(t, toolText(t, res), "externals are not configured")
}
