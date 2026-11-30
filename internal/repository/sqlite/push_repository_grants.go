package sqlite

import (
	"context"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	"github.com/nipalab/nipa/internal/repository/pushbatch"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/snow"
)

// GrantChunks grants the user the project's chunk rows of hashes (chunk_grants),
// in one statement per batch; hashes without a row get nothing and existing
// grants are kept. It joins the transaction the context carries, if any.
func (p *PushRepository) GrantChunks(ctx context.Context, projectID, userID snow.ID, hashes []domain.Hash) error {
	q := sqlcSqlite.New(dbtx.New(p.db))
	return pushbatch.InsertHashes(ctx, hashes, func(ctx context.Context, payload []byte) error {
		return handleError(q.ChunkGrantInsertMany(ctx, sqlcSqlite.ChunkGrantInsertManyParams{
			UserID:    userID.Int64(),
			ProjectID: projectID.Int64(),
			Hashes:    string(payload),
		}))
	})
}

// GrantedChunks returns the hashes, among hashes, whose project chunk row is
// granted to the user, in one statement per lookup batch. It joins the
// transaction the context carries, if any.
func (p *PushRepository) GrantedChunks(ctx context.Context, projectID, userID snow.ID, hashes []domain.Hash) (map[domain.Hash]struct{}, error) {
	q := sqlcSqlite.New(dbtx.New(p.db))
	granted := make(map[domain.Hash]struct{})
	err := pushbatch.LookupBatches(hashes, func(batch [][]byte) error {
		rows, err := q.ChunkGrantedHashes(ctx, sqlcSqlite.ChunkGrantedHashesParams{
			ProjectID: projectID.Int64(),
			UserID:    userID.Int64(),
			Hashes:    batch,
		})
		if err != nil {
			return handleError(err)
		}
		for _, raw := range rows {
			hash, err := domain.HashFromBytes(raw)
			if err != nil {
				return domain.NewErrorDatabase(err.Error())
			}
			granted[hash] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return granted, nil
}
