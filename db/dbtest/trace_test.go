package dbtest

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParameterCount(t *testing.T) {
	for stmt, want := range map[string]int{
		`SELECT 1`:          0,
		`SELECT ? , ?`:      2,
		`SELECT ?1, ?3, ?2`: 3,
		`SELECT * FROM t WHERE a = ?1 AND b IN (?,?)`: 3,
		`SELECT '?' || ?`: 1,
		`SELECT ?12`:      12,
	} {
		require.Equal(t, want, parameterCount(stmt), stmt)
	}
}

// TestTracer records what a traced database runs, through every path
// database/sql takes (exec, query, prepared statements, transactions), and
// TablesTouched maps the statements to the tables they open.
func TestTracer(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nipa.db")
	require.NoError(t, WriteMigrated(path))
	tracer := NewTracer()
	db := tracer.Open(path)
	t.Cleanup(func() { _ = db.Close() })

	require.NoError(t, db.PingContext(ctx))
	_, err := db.ExecContext(ctx, `UPDATE projects SET name = ? WHERE id = ?`, "renamed", 1)
	require.NoError(t, err)
	var name string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT name FROM projects WHERE id = ?1`, 1).Scan(&name))
	require.Equal(t, "renamed", name)
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, `SELECT COUNT(*) FROM trees WHERE project_id = ?`)
	require.NoError(t, err)
	var n int
	require.NoError(t, stmt.QueryRowContext(ctx, 1).Scan(&n))
	require.NoError(t, stmt.Close())
	require.NoError(t, tx.Rollback())

	statements := tracer.Statements()
	require.Len(t, statements, 3)
	touched, failed, err := TablesTouched(ctx, db, statements)
	require.NoError(t, err)
	require.Empty(t, failed)
	require.Len(t, touched["projects"], 2, "the update and the select")
	require.Len(t, touched["trees"], 1, "an index-only count still opens a b-tree of trees")
	require.NotContains(t, touched, "tree_nodes")

	tracer.Reset()
	require.Empty(t, tracer.Statements())
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	require.NoError(t, conn.Raw(func(any) error { return nil }))
	require.NoError(t, conn.Close())
}
