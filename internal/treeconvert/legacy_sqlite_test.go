package treeconvert_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/stretchr/testify/require"

	database "github.com/nipalab/nipa/db"
	"github.com/nipalab/nipa/db/dbtest"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/pushbatch"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/treeconvert/oldlayout"
	"github.com/nipalab/nipa/internal/usecase"
)

// The old sqlite tree layout (tree_nodes / files / file_chunks), kept as
// test-only code: the write path of the push repository before the
// conversion (oldlayout with its old statements) and the readers the push
// usecase builds on (oldlayout.Dirs over the verifier's old readers), so tests
// can build an old-layout history through the real push usecase on a
// database stopped before the migration that drops the old tables.

// oldLayoutVersion is the last sqlite migration before the tree tables.
const oldLayoutVersion = database.TreeListingsVersion - 1

// oldLayoutDB is a sqlite database at the old tree layout.
type oldLayoutDB struct {
	db      *sql.DB
	path    string
	migrate *migrate.Migrate
}

func newOldLayoutDB(t *testing.T) *oldLayoutDB {
	t.Helper()
	db, path := dbtest.SQLiteAtVersion(t, oldLayoutVersion)
	m, err := database.NewMigrator(db)
	require.NoError(t, err)
	return &oldLayoutDB{db: db, path: path, migrate: m}
}

// upgrade applies the tree listings migration (schema only).
func (d *oldLayoutDB) upgrade(t *testing.T) {
	t.Helper()
	require.NoError(t, d.migrate.Migrate(database.TreeListingsVersion))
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

func (s legacyStore) InsertNodes(ctx context.Context, payload []byte) (map[oldlayout.NodeKey]int64, error) {
	rows, err := s.tx.QueryContext(ctx, legacyInsertNodes, string(payload))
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
	rows, err := s.tx.QueryContext(ctx, legacyInsertFiles, string(payload))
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
	_, err := s.tx.ExecContext(ctx, legacyInsertLinks, string(payload))
	return err
}

// legacyBranchRepository reads trees from the old tables the way the
// pre-conversion repository did (oldlayout.Dirs over the verifier's old
// readers); everything else is the current repository.
type legacyBranchRepository struct {
	*sqlite.BranchRepository
	old oldlayout.Dirs
}

func newLegacyBranchRepository(db *sql.DB) legacyBranchRepository {
	return legacyBranchRepository{BranchRepository: sqlite.NewBranchRepository(db), old: oldlayout.Dirs{Old: sqlite.NewOldTreeReader(db)}}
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
