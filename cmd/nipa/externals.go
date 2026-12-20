package main

import (
	"context"

	"github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/usecase"
)

// newExternals builds the externals usecase the CLI, `nipa serve` and
// `nipa mcp` share: each external's server gets its own connection (newClient,
// with its own session) and Auth (newAuth: the CLI's prompts, or the
// non-interactive daemon/MCP input), one per host and sync run.
func newExternals(newClient func() *grpc.Client, newAuth func(*grpc.Client) *usecase.Auth) *usecase.Externals {
	return usecase.NewExternals(
		func() usecase.ExternalsLocalRepo { return localrepo.NewLocalRepo() },
		externalsConnector(newClient, newAuth),
	)
}

// externalsConnector dials origin over a fresh client; the connection is
// closed by the externals run that opened it.
func externalsConnector(newClient func() *grpc.Client, newAuth func(*grpc.Client) *usecase.Auth) usecase.ExternalsConnector {
	return func(ctx context.Context, origin string) (*usecase.ExternalsConn, error) {
		c, err := connectClient(ctx, newClient, origin)
		if err != nil {
			return nil, err
		}
		return &usecase.ExternalsConn{Client: c, Auth: newAuth(c), Close: c.Close}, nil
	}
}
