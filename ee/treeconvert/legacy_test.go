package treeconvert

import (
	"context"
	"database/sql"

	"github.com/nipalab/nipa/ee/repository/postgres"
	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/pushbatch"
	"github.com/nipalab/nipa/internal/treeconvert/oldlayout"
	"github.com/nipalab/nipa/internal/usecase"
)

// The old postgres tree layout (tree_nodes / files / file_chunks), kept as
// test-only code: the write path of the push repository before the
// conversion (oldlayout with its old statements) and the readers the push
// usecase builds on (oldlayout.Dirs over the verifier's old readers), so tests
// can build an old-layout history through the real push usecase on a
// database stopped before the migration that drops the old tables.

// legacyPushRepository is the pre-conversion PushRepository.ApplyPush.
type legacyPushRepository struct {
	db *sql.DB
}

func (p legacyPushRepository) ApplyPush(ctx context.Context, req usecase.ApplyPushRequest) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcPostgres.New(tx)
	store := legacyStore{q: q, tx: tx, projectID: req.ProjectID.Int64()}
	// The request carries only the change; the old layout stored every file
	// of each rebuilt directory and a node per kept sub-directory.
	nodes, files, err := oldlayout.Rows(ctx, newLegacyBranchRepository(p.db), req)
	if err != nil {
		return err
	}
	chunkLists := make([][]domain.Hash, len(files))
	for i, f := range files {
		chunkLists[i] = f.ChunkHashes
	}
	chunkIDs, err := pushbatch.ResolveChunks(ctx, store, chunkLists)
	if err != nil {
		return err
	}
	nodeIDs, err := oldlayout.InsertNodes(ctx, store, nodes)
	if err != nil {
		return err
	}
	if err := oldlayout.InsertFiles(ctx, store, files, nodeIDs, chunkIDs); err != nil {
		return err
	}
	if err := q.CommitInsert(ctx, sqlcPostgres.CommitInsertParams{
		ID:        req.CommitID.Int64(),
		Hash:      req.CommitHash.Bytes(),
		ProjectID: req.ProjectID.Int64(),
		TreeID:    nodeIDs[req.Dirs[0].ID],
		Parent1ID: nullID(req.ParentID),
		Parent2ID: nullID(req.ParentID2),
		UserID:    req.UserID.Int64(),
		Message:   req.Message,
	}); err != nil {
		return err
	}
	if req.BranchID != 0 {
		if err := q.BranchUpdateCommit(ctx, sqlcPostgres.BranchUpdateCommitParams{
			CommitID: sql.NullInt64{Int64: req.CommitID.Int64(), Valid: true},
			ID:       req.BranchID.Int64(),
		}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (p legacyPushRepository) ApplyImport(context.Context, usecase.ApplyPushRequest) (*domain.Commit, error) {
	panic("not used")
}

func nullID[T interface{ Int64() int64 }](id *T) sql.NullInt64 {
	if id == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: (*id).Int64(), Valid: true}
}

type legacyStore struct {
	q         *sqlcPostgres.Queries
	tx        *sql.Tx
	projectID int64
}

func (s legacyStore) ChunkIDs(ctx context.Context, hashes [][]byte) (map[domain.Hash]int64, error) {
	rows, err := s.q.ChunkListByHashesForProject(ctx, sqlcPostgres.ChunkListByHashesForProjectParams{ProjectID: s.projectID, Hashes: hashes})
	if err != nil {
		return nil, err
	}
	out := map[domain.Hash]int64{}
	for _, row := range rows {
		out[hashOf(row.Hash)] = row.ID
	}
	return out, nil
}

// The old write statements (TreeNodeInsertMany, FileInsertMany and
// FileChunkInsertMany as the push repository ran them before the
// conversion), kept here since no server path writes the old tables.
const (
	legacyInsertNodes = `INSERT INTO tree_nodes (hash, name, mode, parent_tree_id)
SELECT decode(e.r->>'hash', 'hex'), e.r->>'name', (e.r->>'mode')::bigint, (e.r->>'parent_tree_id')::bigint
FROM jsonb_array_elements($1::jsonb) WITH ORDINALITY AS e(r, ord)
ORDER BY e.ord
RETURNING id, parent_tree_id, name`
	legacyInsertFiles = `INSERT INTO files (name, mode, tree_id, hash, size_bytes, is_binary, encoding)
SELECT r->>'name', (r->>'mode')::bigint, (r->>'tree_id')::bigint, decode(r->>'hash', 'hex'),
       (r->>'size_bytes')::bigint, (r->>'is_binary')::boolean, r->>'encoding'
FROM jsonb_array_elements($1::jsonb) AS r
RETURNING id, tree_id, name`
	legacyInsertLinks = `INSERT INTO file_chunks (file_id, chunk_id, chunk_index)
SELECT (r->>0)::bigint, (r->>1)::bigint, (r->>2)::bigint
FROM jsonb_array_elements($1::jsonb) AS r
ON CONFLICT (file_id, chunk_index) DO UPDATE SET chunk_id = excluded.chunk_id`
)

func (s legacyStore) InsertNodes(ctx context.Context, payload []byte) (map[oldlayout.NodeKey]int64, error) {
	rows, err := s.tx.QueryContext(ctx, legacyInsertNodes, payload)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[oldlayout.NodeKey]int64{}
	for rows.Next() {
		var id int64
		var parent sql.NullInt64
		var name string
		if err := rows.Scan(&id, &parent, &name); err != nil {
			return nil, err
		}
		out[oldlayout.NodeKey{ParentID: parent.Int64, Name: name}] = id
	}
	return out, rows.Err()
}

func (s legacyStore) InsertFiles(ctx context.Context, payload []byte) (map[oldlayout.FileKey]int64, error) {
	rows, err := s.tx.QueryContext(ctx, legacyInsertFiles, payload)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[oldlayout.FileKey]int64{}
	for rows.Next() {
		var id int64
		var tree sql.NullInt64
		var name string
		if err := rows.Scan(&id, &tree, &name); err != nil {
			return nil, err
		}
		out[oldlayout.FileKey{TreeID: tree.Int64, Name: name}] = id
	}
	return out, rows.Err()
}

func (s legacyStore) InsertLinks(ctx context.Context, payload []byte) error {
	_, err := s.tx.ExecContext(ctx, legacyInsertLinks, payload)
	return err
}

// legacyBranchRepository reads trees from the old tables the way the
// pre-conversion repository did (oldlayout.Dirs over the verifier's old
// readers); everything else is the current repository.
type legacyBranchRepository struct {
	*postgres.BranchRepository
	old oldlayout.Dirs
}

func newLegacyBranchRepository(db *sql.DB) legacyBranchRepository {
	return legacyBranchRepository{BranchRepository: postgres.NewBranchRepository(db), old: oldlayout.Dirs{Old: NewOldTreeReader(db)}}
}

func (r legacyBranchRepository) GetTreeNode(ctx context.Context, id int64) (*domain.TreeNode, error) {
	return r.old.GetTreeNode(ctx, id)
}

func (r legacyBranchRepository) GetTreeChildByName(ctx context.Context, parentID int64, name string) (*domain.TreeNode, error) {
	return r.old.GetTreeChildByName(ctx, parentID, name)
}

func (r legacyBranchRepository) ListTreeChildren(ctx context.Context, parentID int64) ([]*domain.TreeNode, error) {
	return r.old.ListTreeChildren(ctx, parentID)
}

func (r legacyBranchRepository) ListFileMetaByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	return r.old.ListFileMetaByTree(ctx, treeID)
}

func (r legacyBranchRepository) ListTreeEntries(ctx context.Context, treeID int64) ([]domain.TreeEntry, error) {
	return r.old.ListTreeEntries(ctx, treeID)
}

func (r legacyBranchRepository) ListFilesByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	return r.old.ListFilesByTree(ctx, treeID)
}
