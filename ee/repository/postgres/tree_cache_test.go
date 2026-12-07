package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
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
	sqlcPostgres.DBTX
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
	v := reflect.Indirect(reflect.ValueOf(args[1]))
	if v.Kind() == reflect.Struct {
		v = reflect.Indirect(v.Field(0).Elem())
	}
	ids := make([]int64, v.Len())
	for i := range ids {
		ids[i] = v.Index(i).Int()
	}
	return ids
}

// requireCacheMatchesTables checks that every tree and chunk list the cache
// holds is the stored one.
func requireCacheMatchesTables(t *testing.T, db *sql.DB, cache *treecache.Cache) {
	t.Helper()
	rows, err := db.Query(`SELECT id, project_id, hash, entries FROM trees`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	cached := 0
	for rows.Next() {
		var id, project int64
		var hash, entries []byte
		require.NoError(t, rows.Scan(&id, &project, &hash, &entries))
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
	stored, err := NewBranchRepository(db).ListChunksByFiles(context.Background(), contents)
	require.NoError(t, err)
	for _, id := range contents {
		if l, ok := cache.ChunkList(id); ok {
			require.Equal(t, stored[id], l.Chunks(), "chunk list of content %d", id)
		}
	}
}

// TestTreeCache_RolledBackPushLeavesNoEntry: a push whose transaction rolls
// back after inserting its trees caches none of them (postgres never hands
// out a sequence value twice, but a cached id without a row would still
// answer a read the table refuses).
func TestTreeCache_RolledBackPushLeavesNoEntry(t *testing.T) {
	f := newPathHistoryFixture(t).withTreeCache(treecache.New(64 << 20))
	f.commit(map[string]string{"a/x.txt": "x", "b/y.txt": "y"})
	before := f.rows()

	var failed *statementLog
	f.pushes.wrapTx = func(inner sqlcPostgres.DBTX) sqlcPostgres.DBTX {
		failed = &statementLog{DBTX: &failingDBTX{DBTX: inner, name: "CommitInsert"}}
		return failed
	}
	err := f.tryCommit(map[string]string{"a/x.txt": "rolled back"})
	require.ErrorIs(t, err, errInjected)
	require.Equal(t, before, f.rows())
	for _, id := range insertedTreeIDs(t, failed) {
		_, ok := f.cache.Tree(id)
		require.False(t, ok, "tree %d of the rolled-back push is not cached", id)
		_, err := f.repo.ListTreeEntries(f.ctx, id)
		require.True(t, domain.IsErrorNotFound(err), "and reads as unknown")
	}
	requireCacheMatchesTables(t, f.pushes.db, f.cache)

	f.pushes.wrapTx = nil
	f.commit(map[string]string{"a/x.txt": "landed"})
	requireCacheMatchesTables(t, f.pushes.db, f.cache)
}

// TestTreeCache_ConcurrentTreeRetryCachesTheCommittedAttempt: a push whose
// first attempt loses the tree race (treestore.ErrConcurrentTree) caches only
// what the retry committed.
func TestTreeCache_ConcurrentTreeRetryCachesTheCommittedAttempt(t *testing.T) {
	f := newPathHistoryFixture(t).withTreeCache(treecache.New(64 << 20))
	f.commit(map[string]string{"a/x.txt": "x"})
	attempts := 0
	var lost *statementLog
	f.pushes.wrapTx = func(inner sqlcPostgres.DBTX) sqlcPostgres.DBTX {
		attempts++
		if attempts == 1 {
			lost = &statementLog{DBTX: &losingDBTX{DBTX: inner}}
			return lost
		}
		return inner
	}
	f.commit(map[string]string{"a/x.txt": "retried", "c/new.txt": "new"})
	require.Equal(t, 2, attempts)
	for _, id := range insertedTreeIDs(t, lost) {
		_, ok := f.cache.Tree(id)
		require.False(t, ok, "tree %d of the lost attempt is not cached", id)
	}
	requireCacheMatchesTables(t, f.pushes.db, f.cache)

	head := mustCommit(t, f)
	f.counter.statements.Store(0)
	c := mustChild(t, f, head.TreeID, "c")
	files, err := f.repo.ListFileMetaByTree(f.ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Zero(t, f.counter.statements.Load(), "the committed attempt's trees are cached")
}

// TestTreeCache_ReadsServeWithoutStatements: once warm, every tree read of
// the branch repository is answered from the cache with what an uncached
// repository reads; reads inside a transaction do not fill it.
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
		children, err := repo.ListTreeChildrenByTrees(ctx, []int64{root.ID, top.ID})
		require.NoError(t, err)
		meta, err := repo.ListFileMetaByTrees(ctx, []int64{sub.ID, root.ID})
		require.NoError(t, err)
		bothFiles, bothDirs, err := repo.ListFileMetaAndChildrenByTrees(ctx, []int64{sub.ID, root.ID, top.ID})
		require.NoError(t, err)
		require.Equal(t, meta[sub.ID], bothFiles[sub.ID], "same files as ListFileMetaByTrees")
		require.Equal(t, meta[root.ID], bothFiles[root.ID])
		require.Equal(t, children[top.ID], bothDirs[top.ID])
		entries, err := repo.ListTreeEntries(ctx, root.ID)
		require.NoError(t, err)
		files, err := repo.ListFilesByTrees(ctx, []int64{sub.ID, top.ID})
		require.NoError(t, err)
		chunks, err := repo.ListChunksByFiles(ctx, []int64{files[sub.ID][0].ID})
		require.NoError(t, err)
		return []any{root, top, sub, children, meta, entries, files, chunks}
	}
	want := read(uncached)
	require.Equal(t, want, read(f.repo))
	f.counter.statements.Store(0)
	for i := 0; i < 3; i++ {
		got := read(f.repo)
		require.Equal(t, want, got)
		got[5].([]domain.TreeEntry)[0].Name = "changed"
	}
	require.Zero(t, f.counter.statements.Load(), "a warm cache sends no statement")

	fresh := treecache.New(64 << 20)
	repo := NewBranchRepository(f.pushes.db).WithTreeCache(fresh)
	tx, err := f.pushes.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = repo.ListFilesByTrees(dbtx.WithTx(ctx, tx), []int64{head.TreeID})
	require.NoError(t, err)
	require.Zero(t, fresh.Stats().Entries, "a read in a transaction does not fill")
}
