package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/repository/treelisting"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// tryCommit is commit returning the push's error.
func (f *pathHistoryFixture) tryCommit(files map[string]string) error {
	var push []*domain.PushFile
	var refs []usecase.ChunkRef
	for path, content := range files {
		chunk := domain.Hash(sha256.Sum256([]byte(content)))
		refs = append(refs, usecase.ChunkRef{Hash: chunk, SizeBytes: int64(len(content))})
		push = append(push, &domain.PushFile{Path: path, Mode: 0o644, SizeBytes: int64(len(content)),
			FileHash: treehash.FileHash([]domain.Hash{chunk}), ChunkHashes: []domain.Hash{chunk}})
	}
	if err := f.pushes.InsertChunksIfNotExist(f.ctx, 1, refs); err != nil {
		return err
	}
	res, err := f.push.Push(f.ctx, 1, "main", "", "change", push, nil, "", f.head)
	if err != nil {
		return err
	}
	f.head = res.CommitID.Base36()
	return nil
}

// failingDBTX fails the named statement, after which the push rolls back.
type failingDBTX struct {
	sqlcSqlite.DBTX
	name string
}

var errInjected = errors.New("injected failure")

func (f *failingDBTX) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "-- name: "+f.name+" ") {
		return nil, errInjected
	}
	return f.DBTX.ExecContext(ctx, query, args...)
}

// insertedTreeIDs are the ids a logged push transaction sent to
// TreeInsertMany.
func insertedTreeIDs(t *testing.T, log *statementLog) []int64 {
	t.Helper()
	args, ok := log.args["TreeInsertMany"]
	require.True(t, ok, "the push inserted trees")
	var rows [][3]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(args[1].(string)), &rows))
	ids := make([]int64, len(rows))
	for i, r := range rows {
		require.NoError(t, json.Unmarshal(r[0], &ids[i]))
	}
	return ids
}

// requireCacheMatchesTables checks that every tree and chunk list the cache
// holds is the stored one, and that no id above the highest stored tree id
// (one a rolled-back write allocated) is cached.
func requireCacheMatchesTables(t *testing.T, db *sql.DB, cache *treecache.Cache) {
	t.Helper()
	rows, err := db.Query(`SELECT id, project_id, hash, entries FROM trees`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var maxID int64
	cached := 0
	for rows.Next() {
		var id, project int64
		var hash, entries []byte
		require.NoError(t, rows.Scan(&id, &project, &hash, &entries))
		maxID = max(maxID, id)
		tree, ok := cache.Tree(id)
		if !ok {
			continue
		}
		cached++
		decoded, err := treelisting.Decode(entries)
		require.NoError(t, err)
		require.Equal(t, project, tree.ProjectID(), "tree %d", id)
		require.Equal(t, hash, tree.Hash().Bytes(), "tree %d", id)
		require.Equal(t, treecache.NewTree(id, project, tree.Hash(), decoded).TreeEntries(), tree.TreeEntries(), "tree %d", id)
	}
	require.NoError(t, rows.Err())
	require.NotZero(t, cached, "the check saw cached trees")
	for id := maxID + 1; id <= maxID+50; id++ {
		_, ok := cache.Tree(id)
		require.False(t, ok, "tree id %d is not stored but cached", id)
	}

	uncached := NewBranchRepository(db)
	var contents []int64
	crow, err := db.Query(`SELECT id FROM file_contents`)
	require.NoError(t, err)
	defer func() { _ = crow.Close() }()
	for crow.Next() {
		var id int64
		require.NoError(t, crow.Scan(&id))
		contents = append(contents, id)
	}
	require.NoError(t, crow.Err())
	stored, err := uncached.ListChunksByFiles(context.Background(), contents)
	require.NoError(t, err)
	for _, id := range contents {
		if l, ok := cache.ChunkList(id); ok {
			require.Equal(t, stored[id], l.Chunks(), "chunk list of content %d", id)
		}
	}
}

// TestTreeCache_RolledBackPushLeavesNoEntry: a push whose transaction rolls
// back after its trees were inserted leaves nothing in the cache. On sqlite
// the next push allocates the same tree ids again (MAX(id) + n) for other
// listings, so an entry left behind would serve the wrong listing; the reads
// of the next push's trees show it does not.
func TestTreeCache_RolledBackPushLeavesNoEntry(t *testing.T) {
	f := newPathHistoryFixture(t).withTreeCache(treecache.New(64 << 20))
	f.commit(map[string]string{"a/x.txt": "x", "b/y.txt": "y"})
	before := f.rows()

	var failed *statementLog
	f.pushes.wrapTx = func(inner sqlcSqlite.DBTX) sqlcSqlite.DBTX {
		failed = &statementLog{DBTX: &failingDBTX{DBTX: inner, name: "CommitInsert"}}
		return failed
	}
	err := f.tryCommit(map[string]string{"a/x.txt": "rolled back"})
	require.ErrorIs(t, err, errInjected)
	require.Equal(t, before, f.rows(), "nothing of the failed push is stored")
	lost := insertedTreeIDs(t, failed)
	for _, id := range lost {
		_, ok := f.cache.Tree(id)
		require.False(t, ok, "tree %d of the rolled-back push is not cached", id)
	}
	requireCacheMatchesTables(t, f.pushes.db, f.cache)

	var landed *statementLog
	f.pushes.wrapTx = func(inner sqlcSqlite.DBTX) sqlcSqlite.DBTX {
		landed = &statementLog{DBTX: inner}
		return landed
	}
	f.commit(map[string]string{"a/x.txt": "landed", "a/z.txt": "z"})
	reused := insertedTreeIDs(t, landed)
	require.Subset(t, reused, lost, "sqlite allocated the rolled-back ids again")

	head := mustCommit(t, f)
	a := mustChild(t, f, head.TreeID, "a")
	files, err := f.repo.ListFilesByTree(f.ctx, a.ID)
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.Equal(t, "x.txt", files[0].Name)
	require.Equal(t, int64(len("landed")), files[0].SizeBytes, "the landed listing, not the rolled-back one")
	requireCacheMatchesTables(t, f.pushes.db, f.cache)
}

// TestTreeCache_ConcurrentTreeRetryCachesTheCommittedAttempt: a push whose
// first attempt loses the tree race (treestore.ErrConcurrentTree) and rolls
// back caches only what the retry committed.
func TestTreeCache_ConcurrentTreeRetryCachesTheCommittedAttempt(t *testing.T) {
	f := newPathHistoryFixture(t).withTreeCache(treecache.New(64 << 20))
	f.commit(map[string]string{"a/x.txt": "x"})
	attempts := 0
	f.pushes.wrapTx = func(inner sqlcSqlite.DBTX) sqlcSqlite.DBTX {
		attempts++
		if attempts == 1 {
			return &losingDBTX{DBTX: inner}
		}
		return inner
	}
	f.commit(map[string]string{"a/x.txt": "retried", "c/new.txt": "new"})
	require.Equal(t, 2, attempts)
	requireCacheMatchesTables(t, f.pushes.db, f.cache)

	// The new head's trees were cached by the committed attempt.
	head := mustCommit(t, f)
	f.counter.statements.Store(0)
	c := mustChild(t, f, head.TreeID, "c")
	files, err := f.repo.ListFileMetaByTree(f.ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Zero(t, f.counter.statements.Load())
}

// TestTreeCache_ReadsServeWithoutStatements: once warm, every tree read of
// the branch repository is answered from the cache, with the same values an
// uncached repository reads; reads inside a transaction do not fill it.
func TestTreeCache_ReadsServeWithoutStatements(t *testing.T) {
	cache := treecache.New(64 << 20)
	f := newPathHistoryFixture(t).withTreeCache(cache)
	for i := 0; i < 5; i++ {
		f.commit(map[string]string{fmt.Sprintf("d%d/f.txt", i): fmt.Sprint(i), "top/sub/g.txt": fmt.Sprint("g", i)})
	}
	uncached := NewBranchRepository(f.pushes.db)
	head := mustCommit(t, f)
	ctx := f.ctx

	read := func(repo *BranchRepository) []any {
		root, err := repo.GetTreeNode(ctx, head.TreeID)
		require.NoError(t, err)
		top, err := repo.GetTreeChildByName(ctx, root.ID, "top")
		require.NoError(t, err)
		sub, err := repo.GetTreeChildByName(ctx, top.ID, "sub")
		require.NoError(t, err)
		_, err = repo.GetTreeChildByName(ctx, root.ID, "missing")
		require.True(t, domain.IsErrorNotFound(err))
		children, err := repo.ListTreeChildren(ctx, root.ID)
		require.NoError(t, err)
		byTrees, err := repo.ListTreeChildrenByTrees(ctx, []int64{root.ID, top.ID})
		require.NoError(t, err)
		meta, err := repo.ListFileMetaByTree(ctx, sub.ID)
		require.NoError(t, err)
		metas, err := repo.ListFileMetaByTrees(ctx, []int64{sub.ID, root.ID})
		require.NoError(t, err)
		bothFiles, bothDirs, err := repo.ListFileMetaAndChildrenByTrees(ctx, []int64{sub.ID, root.ID, top.ID})
		require.NoError(t, err)
		require.Equal(t, metas[sub.ID], bothFiles[sub.ID], "same files as ListFileMetaByTrees")
		require.Equal(t, metas[root.ID], bothFiles[root.ID])
		require.Equal(t, byTrees[top.ID], bothDirs[top.ID])
		entries, err := repo.ListTreeEntries(ctx, root.ID)
		require.NoError(t, err)
		files, err := repo.ListFilesByTree(ctx, sub.ID)
		require.NoError(t, err)
		filesByTrees, err := repo.ListFilesByTrees(ctx, []int64{sub.ID, top.ID})
		require.NoError(t, err)
		chunks, err := repo.ListChunksByFiles(ctx, []int64{meta[0].ID})
		require.NoError(t, err)
		return []any{root, top, sub, children, byTrees, meta, metas, entries, files, filesByTrees, chunks}
	}
	want := read(uncached)
	require.Equal(t, want, read(f.repo), "first read: the chunk lists go to the table")
	f.counter.statements.Store(0)
	for i := 0; i < 3; i++ {
		got := read(f.repo)
		require.Equal(t, want, got)
		// Changing what was read changes nothing cached.
		got[8].([]*domain.File)[0].Chunks[0].ID = -1
		got[7].([]domain.TreeEntry)[0].Name = "changed"
	}
	require.Zero(t, f.counter.statements.Load(), "a warm cache sends no statement")
	st := cache.Stats()
	require.NotZero(t, st.Kinds[0].Hits)
	require.NotZero(t, st.Kinds[1].Hits)

	// Reads with a transaction in the context use the cache, never fill it.
	fresh := treecache.New(64 << 20)
	repo := NewBranchRepository(f.pushes.db).WithTreeCache(fresh)
	tx, err := f.pushes.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	inTx := dbtx.WithTx(ctx, tx)
	_, err = repo.ListTreeEntries(inTx, head.TreeID)
	require.NoError(t, err)
	_, err = repo.ListFilesByTrees(inTx, []int64{head.TreeID})
	require.NoError(t, err)
	require.Zero(t, fresh.Stats().Entries)
	require.NoError(t, tx.Rollback())
	_, err = repo.ListTreeEntries(ctx, head.TreeID)
	require.NoError(t, err)
	require.Equal(t, int64(1), fresh.Stats().Entries)
}
