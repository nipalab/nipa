package sqlite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/usecase"
)

// Grants are per user and per project chunk row: a hash without a row in the
// project is never granted, another user or project sees nothing, granting
// twice is harmless, and a grant goes away with its row.
func TestPushRepositorySQLite_ChunkGrants(t *testing.T) {
	ctx := context.Background()
	repo, _, db, projectID, _ := newPushTestEnv(t)
	other := seedProject(t, sqlcSqlite.New(db), 1, "other-project")
	user, someone := snow.ID(501), snow.ID(502)
	granted, size, _ := chunkRow(t, "granted chunk")
	kept, keptSize, _ := chunkRow(t, "chunk nobody was granted")
	norow, _, _ := chunkRow(t, "chunk without a row")
	require.NoError(t, repo.InsertChunkRows(ctx, projectID, []usecase.ChunkRow{{Hash: granted, SizeBytes: size}, {Hash: kept, SizeBytes: keptSize}}))
	require.NoError(t, repo.InsertChunkRows(ctx, other, []usecase.ChunkRow{{Hash: norow, SizeBytes: 3}}))

	require.NoError(t, repo.GrantChunks(ctx, projectID, user, []domain.Hash{granted, norow, granted}))
	require.NoError(t, repo.GrantChunks(ctx, projectID, user, []domain.Hash{granted}))

	got, err := repo.GrantedChunks(ctx, projectID, user, []domain.Hash{granted, kept, norow})
	require.NoError(t, err)
	require.Equal(t, map[domain.Hash]struct{}{granted: {}}, got)

	got, err = repo.GrantedChunks(ctx, projectID, someone, []domain.Hash{granted})
	require.NoError(t, err)
	require.Empty(t, got, "grants are per user")
	got, err = repo.GrantedChunks(ctx, other, user, []domain.Hash{granted, norow})
	require.NoError(t, err)
	require.Empty(t, got, "grants are per project row")

	got, err = repo.GrantedChunks(ctx, projectID, user, nil)
	require.NoError(t, err)
	require.Empty(t, got)
	require.NoError(t, repo.GrantChunks(ctx, projectID, user, nil))

	// The row goes (garbage collection, purge): chunk ids are never reused,
	// so the grant cannot vouch for a new row of the same content even where
	// no cascade removed it.
	_, err = db.ExecContext(ctx, `DELETE FROM chunks WHERE project_id = ? AND hash = ?`, projectID.Int64(), granted[:])
	require.NoError(t, err)
	require.NoError(t, repo.InsertChunkRows(ctx, projectID, []usecase.ChunkRow{{Hash: granted, SizeBytes: size}}))
	got, err = repo.GrantedChunks(ctx, projectID, user, []domain.Hash{granted})
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestPushRepositorySQLite_ChunkGrantsClosedDB(t *testing.T) {
	ctx := context.Background()
	repo, _, db, projectID, _ := newPushTestEnv(t)
	hash, _, _ := chunkRow(t, "x")
	require.NoError(t, db.Close())
	require.Error(t, repo.GrantChunks(ctx, projectID, 1, []domain.Hash{hash}))
	_, err := repo.GrantedChunks(ctx, projectID, 1, []domain.Hash{hash})
	require.Error(t, err)
}
