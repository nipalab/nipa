package localrepo

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStmtCache_PreparesOncePerQuery(t *testing.T) {
	lr := newTestLocalRepo(t)
	ctx := context.Background()
	tx, err := lr.db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	c := newStmtCache(tx)

	for i := 0; i < 3; i++ {
		_, err := c.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, 'v') ON CONFLICT(key) DO NOTHING`, "k")
		require.NoError(t, err)
	}
	s, err := c.PrepareContext(ctx, `SELECT value FROM meta WHERE key = ?`)
	require.NoError(t, err)
	again, err := c.PrepareContext(ctx, `SELECT value FROM meta WHERE key = ?`)
	require.NoError(t, err)
	require.Same(t, s, again)
	require.Len(t, c.stmts, 2)
	var v string
	require.NoError(t, c.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, "k").Scan(&v))
	require.Equal(t, "v", v)

	// A query that does not prepare fails at the call, never panics.
	_, err = c.ExecContext(ctx, `NOT SQL`)
	require.Error(t, err)
	_, err = c.QueryContext(ctx, `NOT SQL`)
	require.Error(t, err)
	require.Error(t, c.QueryRowContext(ctx, `NOT SQL`).Scan(&v))
	_, err = c.PrepareContext(ctx, `NOT SQL`)
	require.Error(t, err)

	require.NoError(t, c.Close())
	require.Empty(t, c.stmts)
}
