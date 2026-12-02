package sqlite

import (
	"context"
	"encoding/hex"
	"encoding/json"

	"github.com/nipalab/nipa/internal/domain"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/treestore"
)

// TreeStore runs the treestore statements of one project on sqlite, inside
// the write transaction q runs on. It is built per transaction: it remembers
// the highest tree id it allocated, so a write that resolves its trees in
// several batches never hands out one id twice. The server's transactions
// are immediate (db.OpenSQLite), so no other writer stores or allocates trees
// between a resolve and the insert that follows it.
type TreeStore struct {
	q         *sqlcSqlite.Queries
	projectID int64
	allocated int64
}

var _ treestore.Store = (*TreeStore)(nil)

// NewTreeStore returns the tree store of a project over q (a transaction).
// The push repository and the tree conversion write through it.
func NewTreeStore(q *sqlcSqlite.Queries, projectID int64) *TreeStore {
	return &TreeStore{q: q, projectID: projectID}
}

func hashFromRow(b []byte) (domain.Hash, error) {
	h, err := domain.HashFromBytes(b)
	if err != nil {
		return domain.Hash{}, domain.NewErrorDatabase(err.Error())
	}
	return h, nil
}

func jsonPayload(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", domain.NewErrorInternalServer(err.Error())
	}
	return string(b), nil
}

func (s *TreeStore) ChunkIDs(ctx context.Context, hashes [][]byte) (map[domain.Hash]int64, error) {
	return pushBatchStore{q: s.q, projectID: s.projectID}.ChunkIDs(ctx, hashes)
}

// UpsertContents inserts the contents and reads back only the ones that
// were stored already: a push sends only the files it writes, mostly new
// contents, so a one-file push is one statement here.
func (s *TreeStore) UpsertContents(ctx context.Context, contents []treestore.Content) (map[domain.Hash]treestore.StoredContent, error) {
	rows := make([][2]any, len(contents))
	for i, c := range contents {
		rows[i] = [2]any{hex.EncodeToString(c.Hash[:]), c.Size}
	}
	payload, err := jsonPayload(rows)
	if err != nil {
		return nil, err
	}
	inserted, err := s.q.FileContentUpsertMany(ctx, sqlcSqlite.FileContentUpsertManyParams{
		ProjectID: s.projectID,
		Contents:  payload,
	})
	if err != nil {
		return nil, handleError(err)
	}
	out := make(map[domain.Hash]treestore.StoredContent, len(contents))
	for _, row := range inserted {
		h, err := hashFromRow(row.Hash)
		if err != nil {
			return nil, err
		}
		out[h] = treestore.StoredContent{ID: row.ID, Size: row.SizeBytes, Created: true}
	}
	if len(out) == len(contents) {
		return out, nil
	}
	var stored []string
	for _, c := range contents {
		if _, ok := out[c.Hash]; !ok {
			stored = append(stored, hex.EncodeToString(c.Hash[:]))
		}
	}
	lookup, err := jsonPayload(stored)
	if err != nil {
		return nil, err
	}
	found, err := s.q.FileContentsByHashes(ctx, sqlcSqlite.FileContentsByHashesParams{
		ProjectID: s.projectID,
		Hashes:    lookup,
	})
	if err != nil {
		return nil, handleError(err)
	}
	for _, row := range found {
		h, err := hashFromRow(row.Hash)
		if err != nil {
			return nil, err
		}
		out[h] = treestore.StoredContent{ID: row.ID, Size: row.SizeBytes}
	}
	return out, nil
}

func (s *TreeStore) InsertContentChunks(ctx context.Context, rows []treestore.ContentChunk) error {
	links := make([][3]int64, len(rows))
	for i, r := range rows {
		links[i] = [3]int64{r.ContentID, r.Index, r.ChunkID}
	}
	payload, err := jsonPayload(links)
	if err != nil {
		return err
	}
	return handleError(s.q.ContentChunkInsertMany(ctx, payload))
}

func (s *TreeStore) ResolveTrees(ctx context.Context, hashes [][]byte) (map[domain.Hash]treestore.TreeRef, error) {
	hexes := make([]string, len(hashes))
	for i, h := range hashes {
		hexes[i] = hex.EncodeToString(h)
	}
	payload, err := jsonPayload(hexes)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.TreeResolveOrAllocate(ctx, sqlcSqlite.TreeResolveOrAllocateParams{
		AllocatedAfter: s.allocated,
		Hashes:         payload,
		ProjectID:      s.projectID,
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
		stored := row.AlreadyStored != 0
		if !stored {
			s.allocated = max(s.allocated, row.ID)
		}
		out[h] = treestore.TreeRef{ID: row.ID, Stored: stored}
	}
	return out, nil
}

func (s *TreeStore) ReadTrees(ctx context.Context, ids []int64) ([]treestore.Row, error) {
	payload, err := jsonPayload(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.TreeListingsForProject(ctx, sqlcSqlite.TreeListingsForProjectParams{
		ProjectID: s.projectID,
		Ids:       payload,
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

func (s *TreeStore) InsertTrees(ctx context.Context, rows []treestore.Tree) (int, error) {
	payload := make([][3]any, len(rows))
	for i, r := range rows {
		payload[i] = [3]any{r.ID, hex.EncodeToString(r.Hash[:]), hex.EncodeToString(r.Entries)}
	}
	encoded, err := jsonPayload(payload)
	if err != nil {
		return 0, err
	}
	ids, err := s.q.TreeInsertMany(ctx, sqlcSqlite.TreeInsertManyParams{
		ProjectID: s.projectID,
		TreeRows:  encoded,
	})
	if err != nil {
		return 0, handleError(err)
	}
	return len(ids), nil
}
