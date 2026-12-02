package treeconvert_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migratesqlite "github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/stretchr/testify/require"

	database "github.com/nipalab/nipa/db"
	sqlitemigrations "github.com/nipalab/nipa/db/migrations/sqlite"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/pushbatch"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/usecase"
)

// The old sqlite tree layout (tree_nodes / files / file_chunks), kept as
// test-only code: the write path of the push repository before the
// conversion (pushbatch with its old statements) and the readers the push
// usecase builds on, so tests can build an old-layout history through the
// real push usecase.

// oldLayoutVersion is the last sqlite migration before the tree tables.
const oldLayoutVersion = 32

// oldLayoutDB is a sqlite database at the old tree layout.
type oldLayoutDB struct {
	db      *sql.DB
	path    string
	migrate *migrate.Migrate
}

func newOldLayoutDB(t *testing.T) *oldLayoutDB {
	t.Helper()
	path := t.TempDir() + "/nipa.db"
	db, err := database.OpenSQLite(path)
	require.NoError(t, err)
	driver, err := migratesqlite.WithInstance(db, &migratesqlite.Config{})
	require.NoError(t, err)
	source, err := iofs.New(sqlitemigrations.FS, ".")
	require.NoError(t, err)
	m, err := migrate.NewWithInstance("iofs", source, "sqlite3", driver)
	require.NoError(t, err)
	require.NoError(t, m.Migrate(oldLayoutVersion))
	t.Cleanup(func() { _ = db.Close() })
	return &oldLayoutDB{db: db, path: path, migrate: m}
}

// upgrade applies the tree listings migration (schema only).
func (d *oldLayoutDB) upgrade(t *testing.T) {
	t.Helper()
	require.NoError(t, d.migrate.Migrate(oldLayoutVersion+1))
}

func (d *oldLayoutDB) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, d.db.QueryRow(query, args...).Scan(&n))
	return n
}

func (d *oldLayoutDB) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := d.db.Exec(query, args...)
	require.NoError(t, err)
}

// The old write statements (TreeNodeInsertMany, FileInsertMany and
// FileChunkInsertMany as the push repository ran them before the
// conversion), kept here since no server path writes the old tables.
const (
	legacyInsertNodes = `INSERT INTO tree_nodes (hash, name, mode, parent_tree_id)
SELECT unhex(json_extract(value, '$.hash')), json_extract(value, '$.name'), json_extract(value, '$.mode'),
       json_extract(value, '$.parent_tree_id')
FROM json_each(?1)
WHERE true
ORDER BY key
RETURNING id, parent_tree_id, name`
	legacyInsertFiles = `INSERT INTO files (name, mode, tree_id, hash, size_bytes, is_binary, encoding)
SELECT json_extract(value, '$.name'), json_extract(value, '$.mode'), json_extract(value, '$.tree_id'),
       unhex(json_extract(value, '$.hash')), json_extract(value, '$.size_bytes'),
       json_extract(value, '$.is_binary'), json_extract(value, '$.encoding')
FROM json_each(?1)
WHERE true
RETURNING id, tree_id, name`
	legacyInsertLinks = `INSERT INTO file_chunks (file_id, chunk_id, chunk_index)
SELECT json_extract(value, '$[0]'), json_extract(value, '$[1]'), json_extract(value, '$[2]')
FROM json_each(?1)
WHERE true
ON CONFLICT(file_id, chunk_index) DO UPDATE SET chunk_id = excluded.chunk_id`
)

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
	q := sqlcSqlite.New(tx)
	store := legacyStore{q: q, tx: tx, projectID: req.ProjectID.Int64()}
	// The request carries only the change; the old layout stored every file
	// of each rebuilt directory and a node per kept sub-directory.
	nodes, files, err := pushbatch.LegacyRows(ctx, newLegacyBranchRepository(p.db), req)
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
	nodeIDs, err := pushbatch.InsertNodes(ctx, store, nodes)
	if err != nil {
		return err
	}
	if err := pushbatch.InsertFiles(ctx, store, files, nodeIDs, chunkIDs); err != nil {
		return err
	}
	if err := q.CommitInsert(ctx, sqlcSqlite.CommitInsertParams{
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
		if err := q.BranchUpdateCommit(ctx, sqlcSqlite.BranchUpdateCommitParams{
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
	q         *sqlcSqlite.Queries
	tx        *sql.Tx
	projectID int64
}

func (s legacyStore) ChunkIDs(ctx context.Context, hashes [][]byte) (map[domain.Hash]int64, error) {
	rows, err := s.q.ChunkListByHashesForProject(ctx, sqlcSqlite.ChunkListByHashesForProjectParams{ProjectID: s.projectID, Hashes: hashes})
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
	rows, err := s.tx.QueryContext(ctx, legacyInsertNodes, string(payload))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[pushbatch.NodeKey]int64{}
	for rows.Next() {
		var id int64
		var parent sql.NullInt64
		var name string
		if err := rows.Scan(&id, &parent, &name); err != nil {
			return nil, err
		}
		out[pushbatch.NodeKey{ParentID: parent.Int64, Name: name}] = id
	}
	return out, rows.Err()
}

func (s legacyStore) InsertFiles(ctx context.Context, payload []byte) (map[pushbatch.FileKey]int64, error) {
	rows, err := s.tx.QueryContext(ctx, legacyInsertFiles, string(payload))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[pushbatch.FileKey]int64{}
	for rows.Next() {
		var id int64
		var tree sql.NullInt64
		var name string
		if err := rows.Scan(&id, &tree, &name); err != nil {
			return nil, err
		}
		out[pushbatch.FileKey{TreeID: tree.Int64, Name: name}] = id
	}
	return out, rows.Err()
}

func (s legacyStore) InsertLinks(ctx context.Context, payload []byte) error {
	_, err := s.tx.ExecContext(ctx, legacyInsertLinks, string(payload))
	return err
}

// legacyBranchRepository reads trees from the old tables the way the
// pre-conversion repository did (its single-directory reads resolve exactly
// like the batched old readers the verifier keeps); everything else is the
// current repository.
type legacyBranchRepository struct {
	*sqlite.BranchRepository
	q *sqlcSqlite.Queries
}

func newLegacyBranchRepository(db *sql.DB) legacyBranchRepository {
	return legacyBranchRepository{BranchRepository: sqlite.NewBranchRepository(db), q: sqlcSqlite.New(db)}
}

func legacyNode(id int64, hash []byte, name string, mode int64, parent sql.NullInt64) *domain.TreeNode {
	n := &domain.TreeNode{ID: id, Hash: hashOf(hash), Name: name, Mode: int(mode)}
	if parent.Valid {
		p := parent.Int64
		n.ParentID = &p
	}
	return n
}

func (r legacyBranchRepository) GetTreeNode(ctx context.Context, id int64) (*domain.TreeNode, error) {
	row, err := r.q.TreeNodeGet(ctx, id)
	if err == sql.ErrNoRows {
		return nil, domain.NewErrorRecordNotFound()
	}
	if err != nil {
		return nil, err
	}
	return legacyNode(row.ID, row.Hash, row.Name, row.Mode, row.ParentTreeID), nil
}

func (r legacyBranchRepository) GetTreeChildByName(ctx context.Context, parentID int64, name string) (*domain.TreeNode, error) {
	children, err := r.ListTreeChildren(ctx, parentID)
	if err != nil {
		return nil, err
	}
	for _, c := range children {
		if c.Name == name {
			return c, nil
		}
	}
	return nil, domain.NewErrorRecordNotFound()
}

func (r legacyBranchRepository) ListTreeChildren(ctx context.Context, parentID int64) ([]*domain.TreeNode, error) {
	rows, err := r.q.TreeNodeListChildrenByTrees(ctx, []int64{parentID})
	if err != nil {
		return nil, err
	}
	out := make([]*domain.TreeNode, 0, len(rows))
	for _, row := range rows {
		out = append(out, legacyNode(row.ID, row.Hash, row.Name, row.Mode, row.ParentTreeID))
	}
	return out, nil
}

func (r legacyBranchRepository) ListFileMetaByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	rows, err := r.q.FileListByTrees(ctx, []int64{treeID})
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

// ListTreeEntries reads the old tables too (the embedded repository reads
// the new ones).
func (r legacyBranchRepository) ListTreeEntries(ctx context.Context, treeID int64) ([]domain.TreeEntry, error) {
	return pushbatch.LegacyEntries(ctx, r, treeID)
}

func (r legacyBranchRepository) ListFilesByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	files, err := r.ListFileMetaByTree(ctx, treeID)
	if err != nil || len(files) == 0 {
		return files, err
	}
	chunks, err := r.q.ChunkListByContentTrees(ctx, []sql.NullInt64{{Int64: files[0].TreeID, Valid: true}})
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

func hashOf(b []byte) domain.Hash {
	var h domain.Hash
	copy(h[:], b)
	return h
}

// mustJSON encodes v for a JSON argument.
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}
