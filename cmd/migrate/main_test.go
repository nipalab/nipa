package main

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	database "github.com/nipalab/nipa/db"
)

func TestRun_UnknownAction(t *testing.T) {
	require.ErrorContains(t, run(context.Background(), nil, "sideways", &bytes.Buffer{}), "unknown action")
}

// TestRun_Actions runs every action against a real database: up migrates and
// converts (nothing to convert on a new database), convert-trees and
// verify-trees are no-ops on it, down reverts.
func TestRun_Actions(t *testing.T) {
	ctx := context.Background()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "nipa.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var out bytes.Buffer
	require.NoError(t, run(ctx, db, "up", &out))
	var done bool
	require.NoError(t, db.QueryRow(`SELECT done_at IS NOT NULL FROM tree_conversion WHERE id = 1`).Scan(&done))
	require.True(t, done)
	require.NoError(t, run(ctx, db, "convert-trees", &out))
	require.NoError(t, run(ctx, db, "verify-trees", &out))
	require.Contains(t, out.String(), "verified 0 projects")
	require.NoError(t, run(ctx, db, "down", &out))
	var tables int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'trees'`).Scan(&tables))
	require.Zero(t, tables)
}

// TestRun_VerifyFailsOnMismatch: verify-trees reports a converted commit
// whose tree no longer matches its old rows and fails.
func TestRun_VerifyFailsOnMismatch(t *testing.T) {
	ctx := context.Background()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "nipa.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, run(ctx, db, "up", &bytes.Buffer{}))

	// The migrations seed user, organization and project 1. A converted
	// commit whose old root lists a file its new (empty) tree does not.
	for _, stmt := range []string{
		`INSERT INTO tree_nodes (id, hash, name, mode) VALUES (7, x'aa', 'root', 292)`,
		`INSERT INTO files (name, mode, tree_id, hash, size_bytes) VALUES ('a.txt', 420, 7, x'bb', 1)`,
		`INSERT INTO trees (id, project_id, hash, entries) VALUES (3, 1, x'cc', x'0100')`,
		`INSERT INTO commits (id, hash, project_id, tree_id, user_id, message) VALUES (5, x'01', 1, 3, 1, 'm')`,
		`INSERT INTO tree_conversion_projects (project_id, commits, trees, contents, rehashed) VALUES (1, 1, 1, 0, 1)`,
		`INSERT INTO tree_conversion_commits (commit_id, old_tree_id, new_tree_id) VALUES (5, 7, 3)`,
	} {
		_, err := db.Exec(stmt)
		require.NoError(t, err, stmt)
	}
	var out bytes.Buffer
	err = run(ctx, db, "verify-trees", &out)
	require.ErrorContains(t, err, "mismatches")
	require.Contains(t, out.String(), "1 files before, 0 now")
}

// TestExecute parses the command line, opens the file and runs the action.
func TestExecute(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nipa.db")
	var out bytes.Buffer
	require.NoError(t, execute(ctx, []string{"-dsn", path, "-action", "up"}, &out))
	require.NoError(t, execute(ctx, []string{"-dsn", path, "-action", "verify-trees"}, &out))
	require.Contains(t, out.String(), "verified 0 projects")
	require.ErrorContains(t, execute(ctx, []string{"-dsn", path, "-action", "sideways"}, &out), "migrate sideways")
	require.ErrorContains(t, execute(ctx, []string{"-dialect", "postgres"}, &out), "unsupported dialect")
	require.Error(t, execute(ctx, []string{"-no-such-flag"}, &out))
}
