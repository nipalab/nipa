package postgres

import (
	"context"
	"database/sql"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/usecase"
)

// Grants are per user and per project chunk row: a hash without a row in the
// project is never granted, another user or project sees nothing, granting
// twice is harmless, and a grant goes with its row and its user (cascades).
func (s *PushRepositorySuite) TestChunkGrants() {
	ctx := context.Background()
	repo, _, projectID, _ := s.newPushTestEnv()
	other := seedProject(s.T(), s.q, 1, "other-project")
	user := seedUser(s.T(), s.q, "writer", "writer@example.com", sql.NullString{})
	someone := seedUser(s.T(), s.q, "someone", "someone@example.com", sql.NullString{})
	granted, size, _ := chunkRow(s.T(), "granted chunk")
	kept, keptSize, _ := chunkRow(s.T(), "chunk nobody was granted")
	norow, _, _ := chunkRow(s.T(), "chunk without a row")
	s.Require().NoError(repo.InsertChunkRows(ctx, projectID, []usecase.ChunkRow{{Hash: granted, SizeBytes: size}, {Hash: kept, SizeBytes: keptSize}}))
	s.Require().NoError(repo.InsertChunkRows(ctx, other, []usecase.ChunkRow{{Hash: norow, SizeBytes: 3}}))

	s.Require().NoError(repo.GrantChunks(ctx, projectID, user, []domain.Hash{granted, norow, granted}))
	s.Require().NoError(repo.GrantChunks(ctx, projectID, user, []domain.Hash{granted}))
	s.Require().NoError(repo.GrantChunks(ctx, projectID, someone, []domain.Hash{kept}))

	got, err := repo.GrantedChunks(ctx, projectID, user, []domain.Hash{granted, kept, norow})
	s.Require().NoError(err)
	s.Require().Equal(map[domain.Hash]struct{}{granted: {}}, got)
	got, err = repo.GrantedChunks(ctx, other, user, []domain.Hash{granted, norow})
	s.Require().NoError(err)
	s.Require().Empty(got, "grants are per project row")
	got, err = repo.GrantedChunks(ctx, projectID, user, nil)
	s.Require().NoError(err)
	s.Require().Empty(got)
	s.Require().NoError(repo.GrantChunks(ctx, projectID, user, nil))

	// The row goes (garbage collection, purge): its grants go with it, and a
	// new row of the same content is not granted.
	_, err = s.db.ExecContext(ctx, `DELETE FROM chunks WHERE project_id = $1 AND hash = $2`, projectID.Int64(), granted[:])
	s.Require().NoError(err)
	s.Require().NoError(repo.InsertChunkRows(ctx, projectID, []usecase.ChunkRow{{Hash: granted, SizeBytes: size}}))
	got, err = repo.GrantedChunks(ctx, projectID, user, []domain.Hash{granted})
	s.Require().NoError(err)
	s.Require().Empty(got)

	// The user goes: so do their grants.
	_, err = s.db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, someone.Int64())
	s.Require().NoError(err)
	var left int
	s.Require().NoError(s.db.QueryRowContext(ctx, `SELECT count(*) FROM chunk_grants WHERE user_id = $1`, someone.Int64()).Scan(&left))
	s.Require().Zero(left)
}
