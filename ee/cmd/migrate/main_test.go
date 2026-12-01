package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestRun_UnknownAction(t *testing.T) {
	require.ErrorContains(t, run(context.Background(), nil, "sideways", &bytes.Buffer{}), "unknown action")
}

// TestRun_Actions runs every action against a real database: up migrates and
// converts, convert-trees and verify-trees are no-ops on a new database, down
// reverts.
func TestRun_Actions(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("NIPA_TEST_POSTGRES_DSN")
	if dsn == "" {
		container, err := tcpostgres.Run(ctx, "postgres:17",
			tcpostgres.WithDatabase("nipa"),
			tcpostgres.WithUsername("nipa"),
			tcpostgres.WithPassword("nipa"),
			tcpostgres.BasicWaitStrategies(),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = testcontainers.TerminateContainer(container) })
		dsn, err = container.ConnectionString(ctx, "sslmode=disable")
		require.NoError(t, err)
	} else {
		t.Skip("needs a database of its own (it migrates the public schema down)")
	}
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var out bytes.Buffer
	require.NoError(t, run(ctx, db, "up", &out))
	require.NoError(t, run(ctx, db, "convert-trees", &out))
	require.NoError(t, run(ctx, db, "verify-trees", &out))
	require.Contains(t, out.String(), "verified 0 projects")
	require.NoError(t, run(ctx, db, "down", &out))
	var tables int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_tables WHERE schemaname = current_schema() AND tablename = 'trees'`).Scan(&tables))
	require.Zero(t, tables)
}
