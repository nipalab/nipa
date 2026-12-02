package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/usecase"
)

// TestApplyPush_StatementCountFollowsDepthNotWidth pins the statements of a
// push on the immutable tree tables: a kept directory costs no row at all (its
// parent's listing names the stored tree), and the rebuilt directories of
// every depth go in one resolve and one insert, so the push transaction sends
// as many statements for 4 as for 40 top-level directories of 6
// subdirectories each.
func (s *PushRepositorySuite) TestApplyPush_StatementCountFollowsDepthNotWidth() {
	t := s.T()
	counts := map[int]int64{}
	for _, tops := range []int{4, 40} {
		f := newPathHistoryFixture(t)
		seed := map[string]string{}
		for top := 0; top < tops; top++ {
			for leaf := 0; leaf < 6; leaf++ {
				seed[fmt.Sprintf("t%02d/l%d/f.txt", top, leaf)] = fmt.Sprintf("seed %d %d", top, leaf)
			}
		}
		f.commit(seed)

		var counter *countingDBTX
		f.pushes.wrapTx = func(inner sqlcPostgres.DBTX) sqlcPostgres.DBTX {
			counter = &countingDBTX{inner: inner}
			return counter
		}
		// Two files in two leaves of two top-level directories: the root, two
		// top-level directories (rebuilt) and the other top-level ones (kept),
		// two leaves (rebuilt) and ten (kept).
		f.commit(map[string]string{"t00/l0/f.txt": "changed", "t01/l3/g.txt": "added"})
		require.NotNil(t, counter)
		counts[tops] = counter.statements.Load()

		root, err := f.repo.GetTreeNode(f.ctx, mustCommit(t, f).TreeID)
		require.NoError(t, err)
		children, err := f.repo.ListTreeChildren(f.ctx, root.ID)
		require.NoError(t, err)
		require.Len(t, children, tops, "every top-level directory is still in the tree")
		files, err := f.repo.ListFileMetaByTree(f.ctx, mustChild(t, f, root.ID, "t01", "l3").ID)
		require.NoError(t, err)
		require.Len(t, files, 2)
	}
	require.Equal(t, counts[4], counts[40], "statements must not grow with the kept directories: %v", counts)
	// chunk lookup, content upsert, content chunk lists, tree resolve (and id
	// allocation), base listings read, tree insert, commit, path change rows,
	// path index marker, branch head. The old layout sent 10 (three node
	// levels, files, links) and wrote a row per kept sibling directory; the
	// previous request shape sent 9 but upserted every content of each
	// rebuilt directory.
	require.Equal(t, int64(10), counts[40])
}

// statementLog records the sqlc query names a connection sends and the
// arguments of each.
type statementLog struct {
	sqlcPostgres.DBTX
	names []string
	args  map[string][]any
}

var queryName = regexp.MustCompile(`-- name: (\w+)`)

func (l *statementLog) record(query string, args []any) {
	name := "?"
	if m := queryName.FindStringSubmatch(query); m != nil {
		name = m[1]
	}
	l.names = append(l.names, name)
	if l.args == nil {
		l.args = map[string][]any{}
	}
	l.args[name] = args
}

func (l *statementLog) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	l.record(query, args)
	return l.DBTX.ExecContext(ctx, query, args...)
}

func (l *statementLog) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	l.record(query, args)
	return l.DBTX.QueryContext(ctx, query, args...)
}

func (l *statementLog) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	l.record(query, args)
	return l.DBTX.QueryRowContext(ctx, query, args...)
}

// arrayLen is the length of an array argument (pq.Array wraps slices in
// slice types, or in a GenericArray struct).
func arrayLen(arg any) int {
	v := reflect.Indirect(reflect.ValueOf(arg))
	if v.Kind() == reflect.Struct {
		v = reflect.Indirect(v.Field(0).Elem())
	}
	return v.Len()
}

// logPush makes the fixture's next pushes record the statements of the push
// usecase's reads (reads) and of the push transaction (writes).
func (f *pathHistoryFixture) logPush() (reads *statementLog, writes func() *statementLog) {
	reads = &statementLog{DBTX: dbtx.New(f.pushes.db)}
	repo := newBranchRepository(f.pushes.db, sqlcPostgres.New(reads)).WithTreeCache(f.cache)
	f.push = usecase.NewPush(allowAllPermissions{}, repo, f.pushes, newTestNode(f.t))
	var last *statementLog
	f.pushes.wrapTx = func(inner sqlcPostgres.DBTX) sqlcPostgres.DBTX {
		last = &statementLog{DBTX: inner}
		return last
	}
	return reads, func() *statementLog { return last }
}

func (f *pathHistoryFixture) rows() [3]int {
	f.t.Helper()
	var out [3]int
	for i, table := range []string{"trees", "file_contents", "content_chunks"} {
		require.NoError(f.t, f.pushes.db.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&out[i]))
	}
	return out
}

func count(names []string, name string) int {
	n := 0
	for _, got := range names {
		if got == name {
			n++
		}
	}
	return n
}

// TestApplyPush_OneFilePushCost pins a one-file push into a 63-file leaf
// three directories deep (sqlite has the same pin): the push transaction's
// statements, what they carry and the rows written. The request carries the
// one written file and the four rebuilt directories as changes against their
// base listings, so one content and its chunk list are written, one tree per
// level, and nothing is looked up, upserted or read per sibling.
func (s *PushRepositorySuite) TestApplyPush_OneFilePushCost() {
	t := s.T()
	f := newPathHistoryFixture(t)
	seed := map[string]string{}
	for i := 0; i < 63; i++ {
		seed[fmt.Sprintf("a/b/leaf/f%02d.txt", i)] = fmt.Sprintf("seed %d", i)
	}
	for i := 0; i < 5; i++ {
		seed[fmt.Sprintf("a/side%d/x.txt", i)] = fmt.Sprintf("side %d", i)
	}
	f.commit(seed)
	reads, writes := f.logPush()

	before := f.rows()
	f.commit(map[string]string{"a/b/leaf/f07.txt": "changed"})
	after := f.rows()
	require.Equal(t, [3]int{before[0] + 4, before[1] + 1, before[2] + 1}, after,
		"root, a, b and leaf; one content and its one chunk link")
	tx := writes()
	require.Equal(t, []string{
		"ChunkListByHashesForProject", "FileContentUpsertMany", "ContentChunkInsertMany",
		"TreeResolveOrAllocate", "TreeListingsForProject", "TreeInsertMany",
		"CommitInsert", "CommitPathChangeInsertMany", "CommitPathIndexMark", "BranchUpdateCommit",
	}, tx.names)
	require.Equal(t, 1, arrayLen(tx.args["ChunkListByHashesForProject"][1]), "one chunk hash")
	require.Equal(t, 1, arrayLen(tx.args["FileContentUpsertMany"][0]), "one content")
	require.Equal(t, 4, arrayLen(tx.args["TreeResolveOrAllocate"][0]), "the four rebuilt directories")
	require.Equal(t, 4, arrayLen(tx.args["TreeListingsForProject"][1]), "their four base listings")
	require.Equal(t, 4, arrayLen(tx.args["TreeInsertMany"][1]), "four new listings")
	require.NotContains(t, reads.names, "ContentChunkListByContents", "the usecase reads no chunk list")
	require.Equal(t, 4, count(reads.names, "TreeListingGet"), "one listing read per rebuilt directory")

	// Back to stored content: the upsert finds it, every tree is stored, no
	// base is read.
	f.commit(map[string]string{"a/b/leaf/f07.txt": "seed 7"})
	require.Equal(t, []string{
		"ChunkListByHashesForProject", "FileContentUpsertMany", "TreeResolveOrAllocate",
		"CommitInsert", "CommitPathChangeInsertMany", "CommitPathIndexMark", "BranchUpdateCommit",
	}, writes().names)
	require.Equal(t, after, f.rows())
}

// TestApplyPush_OneFilePushIntoAWideDirectory pins a one-file push into a
// flat directory of 10,000 files: the statements and their arguments do not
// grow with the directory, and the base listing is read and the new one
// written as one row each.
func (s *PushRepositorySuite) TestApplyPush_OneFilePushIntoAWideDirectory() {
	t := s.T()
	const width = 10_000
	f := newPathHistoryFixture(t)
	seed := make(map[string]string, width)
	for i := 0; i < width; i++ {
		seed[fmt.Sprintf("flat/f%05d.txt", i)] = fmt.Sprintf("seed %d", i)
	}
	f.commit(seed)
	reads, writes := f.logPush()

	before := f.rows()
	f.commit(map[string]string{"flat/f04321.txt": "changed"})
	require.Equal(t, [3]int{before[0] + 2, before[1] + 1, before[2] + 1}, f.rows(), "root and flat; one content and its link")
	tx := writes()
	require.Len(t, tx.names, 10)
	require.Equal(t, 1, arrayLen(tx.args["ChunkListByHashesForProject"][1]))
	require.Equal(t, 1, arrayLen(tx.args["FileContentUpsertMany"][0]))
	require.Equal(t, 1, arrayLen(tx.args["ContentChunkInsertMany"][0]))
	require.Equal(t, 2, arrayLen(tx.args["TreeListingsForProject"][1]))
	require.NotContains(t, reads.names, "ContentChunkListByContents")
	require.Equal(t, 2, count(reads.names, "TreeListingGet"), "one listing read per level")

	head := mustCommit(t, f)
	flat := mustChild(t, f, head.TreeID, "flat")
	files, err := f.repo.ListFileMetaByTree(f.ctx, flat.ID)
	require.NoError(t, err)
	require.Len(t, files, width)
}

func mustCommit(t *testing.T, f *pathHistoryFixture) *domain.Commit {
	t.Helper()
	branch, err := f.repo.GetBranchByName(f.ctx, 1, "main")
	require.NoError(t, err)
	require.NotNil(t, branch.CommitID)
	commit, err := f.repo.GetCommit(f.ctx, *branch.CommitID)
	require.NoError(t, err)
	return commit
}

func mustChild(t *testing.T, f *pathHistoryFixture, parent int64, names ...string) *domain.TreeNode {
	t.Helper()
	var node *domain.TreeNode
	for _, name := range names {
		child, err := f.repo.GetTreeChildByName(f.ctx, parent, name)
		require.NoError(t, err)
		node, parent = child, child.ID
	}
	return node
}

// The warm-cache variants below pin the same pushes on a server with a tree
// cache (the sqlite twins have the same pins): the listings a push writes are
// cached once it commits, so the next push reads no listing, in the usecase
// or in the transaction, and reading the new head's trees sends no
// statement. The tests above keep the cold numbers (no cache).

func (s *PushRepositorySuite) TestApplyPush_StatementCountFollowsDepthNotWidthWarmCache() {
	t := s.T()
	for _, tops := range []int{4, 40} {
		f := newPathHistoryFixture(t).withTreeCache(treecache.New(64 << 20))
		seed := map[string]string{}
		for top := 0; top < tops; top++ {
			for leaf := 0; leaf < 6; leaf++ {
				seed[fmt.Sprintf("t%02d/l%d/f.txt", top, leaf)] = fmt.Sprintf("seed %d %d", top, leaf)
			}
		}
		f.commit(seed)
		_, writes := f.logPush()
		f.commit(map[string]string{"t00/l0/f.txt": "changed", "t01/l3/g.txt": "added"})
		require.Len(t, writes().names, 9, "%d top-level directories; cold: 10", tops)
		require.NotContains(t, writes().names, "TreeListingsForProject")
	}
}

func (s *PushRepositorySuite) TestApplyPush_OneFilePushCostWarmCache() {
	t := s.T()
	f := newPathHistoryFixture(t).withTreeCache(treecache.New(64 << 20))
	seed := map[string]string{}
	for i := 0; i < 63; i++ {
		seed[fmt.Sprintf("a/b/leaf/f%02d.txt", i)] = fmt.Sprintf("seed %d", i)
	}
	for i := 0; i < 5; i++ {
		seed[fmt.Sprintf("a/side%d/x.txt", i)] = fmt.Sprintf("side %d", i)
	}
	f.commit(seed)
	reads, writes := f.logPush()

	before := f.rows()
	f.commit(map[string]string{"a/b/leaf/f07.txt": "changed"})
	after := f.rows()
	require.Equal(t, [3]int{before[0] + 4, before[1] + 1, before[2] + 1}, after)
	require.Equal(t, []string{
		"ChunkListByHashesForProject", "FileContentUpsertMany", "ContentChunkInsertMany",
		"TreeResolveOrAllocate", "TreeInsertMany",
		"CommitInsert", "CommitPathChangeInsertMany", "CommitPathIndexMark", "BranchUpdateCommit",
	}, writes().names, "cold: TreeListingsForProject reads the four bases too")
	require.Equal(t, []string{"BranchGetByName", "CommitGet"}, reads.names,
		"cold: TreeRootGet and four TreeListingGet as well")

	head := mustCommit(t, f)
	f.counter.statements.Store(0)
	leaf := mustChild(t, f, head.TreeID, "a", "b", "leaf")
	files, err := f.repo.ListFileMetaByTree(f.ctx, leaf.ID)
	require.NoError(t, err)
	require.Len(t, files, 63)
	require.Zero(t, f.counter.statements.Load(), "the new head's trees are read from the cache")

	f.commit(map[string]string{"a/b/leaf/f07.txt": "seed 7"})
	require.Equal(t, []string{
		"ChunkListByHashesForProject", "FileContentUpsertMany", "TreeResolveOrAllocate",
		"CommitInsert", "CommitPathChangeInsertMany", "CommitPathIndexMark", "BranchUpdateCommit",
	}, writes().names)
}

func (s *PushRepositorySuite) TestApplyPush_OneFilePushIntoAWideDirectoryWarmCache() {
	t := s.T()
	const width = 10_000
	f := newPathHistoryFixture(t).withTreeCache(treecache.New(64 << 20))
	seed := make(map[string]string, width)
	for i := 0; i < width; i++ {
		seed[fmt.Sprintf("flat/f%05d.txt", i)] = fmt.Sprintf("seed %d", i)
	}
	f.commit(seed)
	reads, writes := f.logPush()
	f.commit(map[string]string{"flat/f04321.txt": "changed"})
	tx := writes()
	require.Len(t, tx.names, 9)
	require.NotContains(t, tx.names, "TreeListingsForProject", "the flat base listing comes from the cache")
	require.Equal(t, []string{"BranchGetByName", "CommitGet"}, reads.names, "no listing read")

	head := mustCommit(t, f)
	f.counter.statements.Store(0)
	flat := mustChild(t, f, head.TreeID, "flat")
	files, err := f.repo.ListFileMetaByTree(f.ctx, flat.ID)
	require.NoError(t, err)
	require.Len(t, files, width)
	require.Zero(t, f.counter.statements.Load())
}
