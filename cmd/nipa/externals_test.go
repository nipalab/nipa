package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/usecase"
)

func TestExternalsConnector_DialsPerOrigin(t *testing.T) {
	var authed []*clientgrpc.Client
	connect := externalsConnector(newServeTestClient, func(c *clientgrpc.Client) *usecase.Auth {
		authed = append(authed, c)
		return newTestAuth()
	})
	conn, err := connect(context.Background(), "127.0.0.1:1")
	require.NoError(t, err)
	require.NotNil(t, conn.Client)
	require.NotNil(t, conn.Auth)
	require.Len(t, authed, 1, "every connection gets its own auth")
	require.NoError(t, conn.Close())

	_, err = connect(context.Background(), "ftp://[bad")
	require.Error(t, err)
	require.Len(t, authed, 1)
}

func TestNewExternalsAndServeExternals(t *testing.T) {
	require.NotNil(t, newExternals(newServeTestClient, func(*clientgrpc.Client) *usecase.Auth { return newTestAuth() }))
	x := serveExternals(newServeTestClient, fakeStorage{}, noSigners)
	require.NotNil(t, x)
	infos, _, err := x.List(context.Background(), t.TempDir(), usecase.ExternalsListOptions{})
	require.Error(t, err, "not a working copy")
	require.Empty(t, infos)
}
