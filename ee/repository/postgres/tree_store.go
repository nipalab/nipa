package postgres

import (
	"context"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treestore"
)

// TreeStore runs the treestore statements of one project on postgres, inside
// whatever transaction q runs on.
type TreeStore struct {
	q         *sqlcPostgres.Queries
	projectID int64
}

var _ treestore.Store = TreeStore{}

// NewTreeStore returns the tree store of a project over q. The push
// repository and the tree conversion (ee/treeconvert) write through it.
func NewTreeStore(q *sqlcPostgres.Queries, projectID int64) TreeStore {
	return TreeStore{q: q, projectID: projectID}
}

func hashFromRow(b []byte) (domain.Hash, error) {
	h, err := domain.HashFromBytes(b)
	if err != nil {
		return domain.Hash{}, domain.NewErrorDatabase(err.Error())
	}
	return h, nil
}

func (s TreeStore) ChunkIDs(ctx context.Context, hashes [][]byte) (map[domain.Hash]int64, error) {
	return pushBatchStore(s).ChunkIDs(ctx, hashes)
}

func (s TreeStore) UpsertContents(ctx context.Context, contents []treestore.Content) (map[domain.Hash]treestore.StoredContent, error) {
	hashes := make([][]byte, len(contents))
	sizes := make([]int64, len(contents))
	for i, c := range contents {
		hashes[i] = c.Hash.Bytes()
		sizes[i] = c.Size
	}
	rows, err := s.q.FileContentUpsertMany(ctx, sqlcPostgres.FileContentUpsertManyParams{
		Hashes:    hashes,
		Sizes:     sizes,
		ProjectID: s.projectID,
	})
	if err != nil {
		return nil, handleError(err)
	}
	out := make(map[domain.Hash]treestore.StoredContent, len(contents))
	for _, row := range rows {
		h, err := hashFromRow(row.Hash)
		if err != nil {
			return nil, err
		}
		out[h] = treestore.StoredContent{ID: row.ID, Size: row.SizeBytes, Created: row.Created}
	}
	if len(out) == len(contents) {
		return out, nil
	}
	// A content a concurrent transaction committed while the upsert waited
	// on it is in neither half of the upsert's result (its snapshot predates
	// the commit); a new statement sees it.
	var missing [][]byte
	for _, c := range contents {
		if _, ok := out[c.Hash]; !ok {
			missing = append(missing, c.Hash.Bytes())
		}
	}
	again, err := s.q.FileContentsByHashes(ctx, sqlcPostgres.FileContentsByHashesParams{
		ProjectID: s.projectID,
		Hashes:    missing,
	})
	if err != nil {
		return nil, handleError(err)
	}
	for _, row := range again {
		h, err := hashFromRow(row.Hash)
		if err != nil {
			return nil, err
		}
		out[h] = treestore.StoredContent{ID: row.ID, Size: row.SizeBytes}
	}
	return out, nil
}

func (s TreeStore) InsertContentChunks(ctx context.Context, rows []treestore.ContentChunk) error {
	params := sqlcPostgres.ContentChunkInsertManyParams{
		ContentIds:   make([]int64, len(rows)),
		ChunkIndexes: make([]int64, len(rows)),
		ChunkIds:     make([]int64, len(rows)),
	}
	for i, r := range rows {
		params.ContentIds[i] = r.ContentID
		params.ChunkIndexes[i] = r.Index
		params.ChunkIds[i] = r.ChunkID
	}
	return handleError(s.q.ContentChunkInsertMany(ctx, params))
}

func (s TreeStore) ResolveTrees(ctx context.Context, hashes [][]byte) (map[domain.Hash]treestore.TreeRef, error) {
	rows, err := s.q.TreeResolveOrAllocate(ctx, sqlcPostgres.TreeResolveOrAllocateParams{
		Hashes:    hashes,
		ProjectID: s.projectID,
	})
	if err != nil {
		return nil, handleError(err)
	}
	out := make(map[domain.Hash]treestore.TreeRef, len(rows))
	for _, row := range rows {
		h, err := hashFromRow(row.Hash)
		if err != nil {
			return nil, err
		}
		out[h] = treestore.TreeRef{ID: row.ID, Stored: row.Stored}
	}
	return out, nil
}

func (s TreeStore) ReadTrees(ctx context.Context, ids []int64) ([]treestore.Row, error) {
	rows, err := s.q.TreeListingsForProject(ctx, sqlcPostgres.TreeListingsForProjectParams{
		ProjectID: s.projectID,
		Ids:       ids,
	})
	if err != nil {
		return nil, handleError(err)
	}
	out := make([]treestore.Row, len(rows))
	for i, row := range rows {
		out[i] = treestore.Row{ID: row.ID, Hash: row.Hash, Entries: row.Entries}
	}
	return out, nil
}

func (s TreeStore) InsertTrees(ctx context.Context, rows []treestore.Tree) (int, error) {
	params := sqlcPostgres.TreeInsertManyParams{
		ProjectID: s.projectID,
		Ids:       make([]int64, len(rows)),
		Hashes:    make([][]byte, len(rows)),
		Entries:   make([][]byte, len(rows)),
	}
	for i, r := range rows {
		params.Ids[i] = r.ID
		params.Hashes[i] = r.Hash.Bytes()
		params.Entries[i] = r.Entries
	}
	ids, err := s.q.TreeInsertMany(ctx, params)
	if err != nil {
		return 0, handleError(err)
	}
	return len(ids), nil
}
