package mcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

// nipa_update and nipa_switch run the externals step like the CLI and the
// daemon: mode from the externals argument, failures listed, never a tool
// error.
func TestSyncTools_RunTheExternalsStep(t *testing.T) {
	root := setupRepo(t, nil)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".nipaexternals"),
		[]byte("lib /org/lib commit=6y1\nopt /org/opt commit=6y1 optional\n"), 0o644))
	offline := func(context.Context, string) (*usecase.ExternalsConn, error) {
		return nil, errors.New("host offline")
	}
	withExternals := func() UseCases {
		uc := syncUseCases(fakeSyncClient{})()
		uc.Externals = usecase.NewExternals(func() usecase.ExternalsLocalRepo { return localrepo.NewLocalRepo() }, offline)
		return uc
	}
	session := connect(t, Options{Allow: map[string]bool{CapSync: true}, NewUseCases: withExternals})

	head := decode[headOutput](t, call(t, session, "nipa_update", map[string]any{"repo": root}))
	require.Equal(t, "6y1", head.CommitID)
	require.NotNil(t, head.Externals)
	byPath := map[string]externalResult{}
	for _, r := range head.Externals.Results {
		byPath[r.Path] = r
	}
	require.Equal(t, usecase.ExternalFailed, byPath["lib"].Action)
	require.Contains(t, byPath["lib"].Error, "host offline")
	require.Equal(t, usecase.ExternalSkippedOpt, byPath["opt"].Action)
	require.Empty(t, byPath["opt"].Error)
	require.Equal(t, 1, head.Externals.Failed)
	require.Contains(t, head.Externals.Error, "1 external not synced")

	head = decode[headOutput](t, call(t, session, "nipa_update", map[string]any{"repo": root, "externals": "all"}))
	require.Equal(t, 2, head.Externals.Failed, "optional ones are synced too")

	head = decode[headOutput](t, call(t, session, "nipa_update", map[string]any{"repo": root, "externals": "none"}))
	require.Nil(t, head.Externals)

	head = decode[headOutput](t, call(t, session, "nipa_switch", map[string]any{"repo": root, "branch": "dev", "externals": "all", "force": true}))
	require.Equal(t, "dev", head.Branch)
	require.Equal(t, 2, head.Externals.Failed)

	for tool, args := range map[string]map[string]any{
		"nipa_update": {"repo": root, "externals": "some"},
		"nipa_switch": {"repo": root, "branch": "main", "externals": "some"},
	} {
		res := call(t, session, tool, args)
		require.True(t, res.IsError, tool)
		require.Contains(t, toolText(t, res), "some", tool)
	}

	// Without the usecase (or without externals declared) nothing is reported.
	plain := connect(t, Options{Allow: map[string]bool{CapSync: true}, NewUseCases: syncUseCases(fakeSyncClient{})})
	head = decode[headOutput](t, call(t, plain, "nipa_update", map[string]any{"repo": root}))
	require.Nil(t, head.Externals)
	bare := setupRepo(t, nil)
	head = decode[headOutput](t, call(t, session, "nipa_update", map[string]any{"repo": bare}))
	require.Nil(t, head.Externals)
}

func TestExternalsStep_MalformedFile(t *testing.T) {
	root := setupRepo(t, nil)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".nipaexternals"), []byte("lib\n"), 0o644))
	x := usecase.NewExternals(func() usecase.ExternalsLocalRepo { return localrepo.NewLocalRepo() }, nil)
	out := externalsStep(context.Background(), x, root, usecase.ExternalsDefault, false)
	require.NotNil(t, out)
	require.NotEmpty(t, out.Error)
}
