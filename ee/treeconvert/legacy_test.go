package treeconvert

import (
	"context"
	"database/sql"

	"github.com/nipalab/nipa/ee/repository/postgres"
	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/pushbatch"
	"github.com/nipalab/nipa/internal/usecase"
)

// The old postgres tree layout (tree_nodes / files / file_chunks), kept as
// test-only code: the write path of the push repository before the
// conversion and the single-directory readers the push usecase builds on, so
// tests can build an old-layout history through the real push usecase.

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
	store := legacyStore{q: q, projectID: req.ProjectID.Int64()}
	chunkIDs, err := pushbatch.ResolveChunks(ctx, store, req.Files)
	if err != nil {
		return err
	}
	nodeIDs, err := pushbatch.InsertNodes(ctx, store, req.Nodes)
	if err != nil {
		return err
	}
	if err := pushbatch.InsertFiles(ctx, store, req.Files, nodeIDs, chunkIDs); err != nil {
		return err
	}
	if err := q.CommitInsert(ctx, sqlcPostgres.CommitInsertParams{
		ID:        req.CommitID.Int64(),
		Hash:      req.CommitHash.Bytes(),
		ProjectID: req.ProjectID.Int64(),
		TreeID:    nodeIDs[req.Nodes[0].ID],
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

func (s legacyStore) InsertNodes(ctx context.Context, payload []byte) (map[pushbatch.NodeKey]int64, error) {
	rows, err := s.q.TreeNodeInsertMany(ctx, payload)
	if err != nil {
		return nil, err
	}
	out := map[pushbatch.NodeKey]int64{}
	for _, row := range rows {
		out[pushbatch.NodeKey{ParentID: row.ParentTreeID.Int64, Name: row.Name}] = row.ID
	}
	return out, nil
}

func (s legacyStore) InsertFiles(ctx context.Context, payload []byte) (map[pushbatch.FileKey]int64, error) {
	rows, err := s.q.FileInsertMany(ctx, payload)
	if err != nil {
		return nil, err
	}
	out := map[pushbatch.FileKey]int64{}
	for _, row := range rows {
		out[pushbatch.FileKey{TreeID: row.TreeID.Int64, Name: row.Name}] = row.ID
	}
	return out, nil
}

func (s legacyStore) InsertLinks(ctx context.Context, payload []byte) error {
	return s.q.FileChunkInsertMany(ctx, payload)
}

// legacyBranchRepository reads trees from the old tables the way the
// pre-conversion repository did; everything else is the current repository.
type legacyBranchRepository struct {
	*postgres.BranchRepository
	q *sqlcPostgres.Queries
}

func newLegacyBranchRepository(db *sql.DB) legacyBranchRepository {
	return legacyBranchRepository{BranchRepository: postgres.NewBranchRepository(db), q: sqlcPostgres.New(db)}
}

func legacyNode(t sqlcPostgres.TreeNode) *domain.TreeNode {
	n := &domain.TreeNode{ID: t.ID, Hash: hashOf(t.Hash), Name: t.Name, Mode: int(t.Mode)}
	if t.ParentTreeID.Valid {
		id := t.ParentTreeID.Int64
		n.ParentID = &id
	}
	return n
}

func notFound(err error) error {
	if err == sql.ErrNoRows {
		return domain.NewErrorRecordNotFound()
	}
	return err
}

func (r legacyBranchRepository) GetTreeNode(ctx context.Context, id int64) (*domain.TreeNode, error) {
	row, err := r.q.TreeNodeGet(ctx, id)
	if err != nil {
		return nil, notFound(err)
	}
	return legacyNode(row), nil
}

func (r legacyBranchRepository) GetTreeChildByName(ctx context.Context, parentID int64, name string) (*domain.TreeNode, error) {
	row, err := r.q.TreeNodeGetChildByName(ctx, sqlcPostgres.TreeNodeGetChildByNameParams{ParentTreeID: parentID, Name: name})
	if err != nil {
		return nil, notFound(err)
	}
	return legacyNode(row), nil
}

func (r legacyBranchRepository) ListTreeChildren(ctx context.Context, parentID int64) ([]*domain.TreeNode, error) {
	rows, err := r.q.TreeNodeListChildren(ctx, parentID)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.TreeNode, 0, len(rows))
	for _, row := range rows {
		out = append(out, legacyNode(row))
	}
	return out, nil
}

func (r legacyBranchRepository) ListFileMetaByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	rows, err := r.q.FileListByTree(ctx, treeID)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.File, 0, len(rows))
	for _, f := range rows {
		out = append(out, &domain.File{ID: f.ID, Hash: hashOf(f.Hash), Name: f.Name, Mode: int(f.Mode), TreeID: f.TreeID.Int64,
			SizeBytes: f.SizeBytes, IsBinary: f.IsBinary, Encoding: f.Encoding})
	}
	return out, nil
}

func (r legacyBranchRepository) ListFilesByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	files, err := r.ListFileMetaByTree(ctx, treeID)
	if err != nil || len(files) == 0 {
		return files, err
	}
	chunks, err := r.q.ChunkListByTree(ctx, treeID)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*domain.File{}
	for _, f := range files {
		byID[f.ID] = f
	}
	for _, c := range chunks {
		if f := byID[c.FileID]; f != nil {
			f.Chunks = append(f.Chunks, domain.Chunk{ID: c.ID, Hash: hashOf(c.Hash), SizeBytes: c.SizeBytes})
		}
	}
	return files, nil
}
