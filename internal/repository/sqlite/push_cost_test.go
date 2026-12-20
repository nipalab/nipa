package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// TestApplyPush_StatementCountFollowsDepthNotWidth pins the statements of the
// push transaction. A kept directory costs no row (the rebuilt parent's
// listing names the stored tree), and the rebuilt directories of every depth
// go in one resolve and one insert, so the push transaction sends as many
// statements for 4 as for 40 top-level directories of 6 subdirectories each.
func TestApplyPush_StatementCountFollowsDepthNotWidth(t *testing.T) {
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
		f.pushes.wrapTx = func(inner sqlcSqlite.DBTX) sqlcSqlite.DBTX {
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
	// chunk lookup, content insert, content chunk lists, tree resolve (and
	// id allocation), base listings read, tree insert, commit, path change
	// rows, path index marker, branch head. The old layout also sent 10
	// (three node levels, files, links), but its count grew with the depth
	// and it wrote a row per kept sibling directory.
	require.Equal(t, int64(10), counts[40])
}

// statementLog records the sqlc query names a connection sends and the
// arguments of each, so a test can pin which statements ran and what they
// carried.
type statementLog struct {
	sqlcSqlite.DBTX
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

// jsonLen is the number of elements of a JSON array argument.
func jsonLen(t *testing.T, arg any) int {
	t.Helper()
	var items []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(arg.(string)), &items))
	return len(items)
}

// logPush makes the fixture's next pushes record the statements of the push
// usecase's reads (reads) and of the push transaction (writes).
func (f *pathHistoryFixture) logPush() (reads *statementLog, writes func() *statementLog) {
	reads = &statementLog{DBTX: dbtx.New(f.pushes.db)}
	repo := newBranchRepository(f.pushes.db, sqlcSqlite.New(reads)).WithTreeCache(f.cache)
	f.push = usecase.NewPush(allowAllPermissions{}, repo, f.pushes, newTestNode(f.t))
	var last *statementLog
	f.pushes.wrapTx = func(inner sqlcSqlite.DBTX) sqlcSqlite.DBTX {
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

// TestApplyPush_OneFilePushCost pins a one-file push into a 63-file leaf
// three directories deep: the statements of the push usecase's reads and of
// the push transaction, what they carry, and the rows written. The request
// carries the one written file and the four rebuilt directories (root, a, b,
// leaf), each as a change against its base listing; the 62 unchanged files
// and the kept siblings are carried over from the base listings, so no
// statement reads or writes anything per sibling: one content and its chunk
// list are written, one tree per level, and the base listings are read once
// each (one listing read per level in the usecase, one statement for all of
// them in the transaction).
func TestApplyPush_OneFilePushCost(t *testing.T) {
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
	// The old request rewrote every content of the leaf: a 63-hash chunk
	// lookup and content upsert, and the usecase read the leaf's 63 chunk
	// lists. Now one hash each, and no chunk list is read.
	tx := writes()
	require.Equal(t, []string{
		"ChunkListByHashesForProject", "FileContentUpsertMany", "ContentChunkInsertMany",
		"TreeResolveOrAllocate", "TreeListingsForProject", "TreeInsertMany",
		"CommitInsert", "CommitPathChangeInsertMany", "CommitPathIndexMark", "BranchUpdateCommit",
	}, tx.names)
	require.Len(t, tx.args["ChunkListByHashesForProject"], 2, "project and one chunk hash")
	require.Equal(t, 1, jsonLen(t, tx.args["FileContentUpsertMany"][1]), "one content")
	require.Equal(t, 4, jsonLen(t, tx.args["TreeResolveOrAllocate"][1]), "the four rebuilt directories")
	require.Equal(t, 4, jsonLen(t, tx.args["TreeListingsForProject"][1]), "their four base listings")
	require.Equal(t, 4, jsonLen(t, tx.args["TreeInsertMany"][1]), "four new listings")
	require.NotContains(t, reads.names, "ContentChunkListByContents", "the usecase reads no chunk list")
	require.Equal(t, 4, count(reads.names, "TreeListingGet"), "one listing read per rebuilt directory")

	// Changing the file back to stored content stores no content and no
	// tree (every rebuilt directory is the seed's), and reads no base: the
	// insert finds the content stored and one lookup reads it back.
	f.commit(map[string]string{"a/b/leaf/f07.txt": "seed 7"})
	require.Equal(t, []string{
		"ChunkListByHashesForProject", "FileContentUpsertMany", "FileContentsByHashes", "TreeResolveOrAllocate",
		"CommitInsert", "CommitPathChangeInsertMany", "CommitPathIndexMark", "BranchUpdateCommit",
	}, writes().names)
	require.Equal(t, after, f.rows(), "every tree of the old content is stored: nothing new")
}

// TestApplyPush_OneFilePushIntoAWideDirectory pins a one-file push into a
// flat directory of 10,000 files: the statements and their arguments do not
// grow with the directory. The base listing is read as one row (by the
// usecase and by the transaction) and the new one written as one row; no
// statement looks up, upserts or reads the chunk list of a sibling.
func TestApplyPush_OneFilePushIntoAWideDirectory(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds 10,000 files")
	}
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
	require.Len(t, tx.args["ChunkListByHashesForProject"], 2, "project and one chunk hash")
	require.Equal(t, 1, jsonLen(t, tx.args["FileContentUpsertMany"][1]))
	require.Equal(t, 1, jsonLen(t, tx.args["ContentChunkInsertMany"][0]))
	require.Equal(t, 2, jsonLen(t, tx.args["TreeListingsForProject"][1]))
	require.NotContains(t, reads.names, "ContentChunkListByContents")
	require.Equal(t, []string{"BranchGetByName", "CommitGet", "TreeRootGet", "TreeListingGet", "TreeListingGet"},
		withoutRepeats(reads.names, "TreeRootGet"), "branch, head, root, then one listing read per level")

	// The new listing holds every file, the pushed one changed.
	head := mustCommit(t, f)
	flat := mustChild(t, f, head.TreeID, "flat")
	files, err := f.repo.ListFileMetaByTree(f.ctx, flat.ID)
	require.NoError(t, err)
	require.Len(t, files, width)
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

// withoutRepeats drops the later occurrences of name.
func withoutRepeats(names []string, name string) []string {
	var out []string
	seen := false
	for _, got := range names {
		if got == name {
			if seen {
				continue
			}
			seen = true
		}
		out = append(out, got)
	}
	return out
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

// TestFileReads_FolderOfFoldersCostDoesNotGrowWithPushes pins the cost of
// reading the files of a directory that has none (only subdirectories) and
// that many pushes elsewhere in the tree kept. With immutable trees every
// commit lists the same trees row for it (the old layout wrote one more
// reference row per push, which reads then had to resolve by hash), and a
// read is one primary-key statement for the listings plus one for chunk
// lists, so it costs the same after 150 pushes as after one.
func TestFileReads_FolderOfFoldersCostDoesNotGrowWithPushes(t *testing.T) {
	f := newPathHistoryFixture(t)
	f.commit(map[string]string{"top/a/f.txt": "a", "top/b/g.txt": "b", "other/x.txt": "seed"})
	const later = 150
	for i := 0; i < later; i++ {
		f.commit(map[string]string{"other/x.txt": fmt.Sprintf("change %d", i)})
	}
	db := f.pushes.db
	head := mustCommit(t, f)
	top := mustChild(t, f, head.TreeID, "top")
	leaf := mustChild(t, f, top.ID, "a")
	var trees, topRows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM trees`).Scan(&trees))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM trees WHERE hash = ?`, top.Hash.Bytes()).Scan(&topRows))
	require.Equal(t, 1, topRows, "every push kept top as the same row")
	// The first commit stores root, top, a, b and other; each later push
	// stores a new root and a new other.
	require.Equal(t, 5+2*later, trees)

	f.counter.statements.Store(0)
	byTrees, err := f.repo.ListFilesByTrees(f.ctx, []int64{top.ID, head.TreeID, leaf.ID})
	require.NoError(t, err)
	require.NotContains(t, byTrees, top.ID, "top holds folders only")
	require.NotContains(t, byTrees, head.TreeID, "the root holds folders only")
	require.Len(t, byTrees[leaf.ID], 1)
	require.Len(t, byTrees[leaf.ID][0].Chunks, 1)
	require.Equal(t, int64(2), f.counter.statements.Load(), "listings, then chunk lists")

	f.counter.statements.Store(0)
	files, err := f.repo.ListFilesByTree(f.ctx, top.ID)
	require.NoError(t, err)
	require.Empty(t, files)
	require.Equal(t, int64(1), f.counter.statements.Load(), "no files, no chunk statement")
}

// BenchmarkPush_OneFile times a one-file push through the push usecase and
// the sqlite repository (reads, tree build, request and transaction) into a
// 63-file leaf three levels deep and into a flat directory of 10,000 files.
// Each iteration writes new content. The /cache variants run with a tree
// cache, as the server does (every listing the push reads is the one the
// previous push wrote); the others without one.
func BenchmarkPush_OneFile(b *testing.B) {
	for _, tc := range []struct {
		name  string
		files int
		path  func(int) string
		cache bool
	}{
		{"leaf63", 63, func(i int) string { return fmt.Sprintf("a/b/leaf/f%02d.txt", i) }, false},
		{"flat10000", 10_000, func(i int) string { return fmt.Sprintf("flat/f%05d.txt", i) }, false},
		{"leaf63/cache", 63, func(i int) string { return fmt.Sprintf("a/b/leaf/f%02d.txt", i) }, true},
		{"flat10000/cache", 10_000, func(i int) string { return fmt.Sprintf("flat/f%05d.txt", i) }, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			f := newPathHistoryFixture(b)
			if tc.cache {
				f.withTreeCache(treecache.New(256 << 20))
			}
			seed := make(map[string]string, tc.files)
			for i := 0; i < tc.files; i++ {
				seed[tc.path(i)] = fmt.Sprintf("seed %d", i)
			}
			f.commit(seed)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				f.commit(map[string]string{tc.path(7): fmt.Sprintf("change %d", i)})
			}
		})
	}
}

// The warm-cache variants below pin the same pushes and reads on a server
// with a tree cache (treecache): the listings a push writes are cached once
// it commits, so the next push reads no listing, in the usecase or in the
// transaction, and reading the new head's trees sends no statement. The
// tests above keep the cold numbers (no cache).

func TestApplyPush_StatementCountFollowsDepthNotWidthWarmCache(t *testing.T) {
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
		// Cold: 10, with the base listings read.
		require.Len(t, writes().names, 9, "%d top-level directories", tops)
		require.NotContains(t, writes().names, "TreeListingsForProject")
	}
}

func TestApplyPush_OneFilePushCostWarmCache(t *testing.T) {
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

	// The trees of the new head were cached when the push committed.
	f.counter.statements.Store(0)
	head := mustCommit(t, f)
	f.counter.statements.Store(0)
	leaf := mustChild(t, f, head.TreeID, "a", "b", "leaf")
	files, err := f.repo.ListFileMetaByTree(f.ctx, leaf.ID)
	require.NoError(t, err)
	require.Len(t, files, 63)
	root, err := f.repo.GetTreeNode(f.ctx, head.TreeID)
	require.NoError(t, err)
	require.Equal(t, head.TreeID, root.ID)
	require.Zero(t, f.counter.statements.Load(), "the new head's trees are read from the cache")

	// Back to stored content: no tree to insert and no base to read, as cold.
	f.commit(map[string]string{"a/b/leaf/f07.txt": "seed 7"})
	require.Equal(t, []string{
		"ChunkListByHashesForProject", "FileContentUpsertMany", "FileContentsByHashes", "TreeResolveOrAllocate",
		"CommitInsert", "CommitPathChangeInsertMany", "CommitPathIndexMark", "BranchUpdateCommit",
	}, writes().names)
}

func TestApplyPush_OneFilePushIntoAWideDirectoryWarmCache(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds 10,000 files")
	}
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

func TestFileReads_FolderOfFoldersCostDoesNotGrowWithPushesWarmCache(t *testing.T) {
	f := newPathHistoryFixture(t).withTreeCache(treecache.New(64 << 20))
	f.commit(map[string]string{"top/a/f.txt": "a", "top/b/g.txt": "b", "other/x.txt": "seed"})
	for i := 0; i < 150; i++ {
		f.commit(map[string]string{"other/x.txt": fmt.Sprintf("change %d", i)})
	}
	head := mustCommit(t, f)
	top := mustChild(t, f, head.TreeID, "top")
	leaf := mustChild(t, f, top.ID, "a")

	f.counter.statements.Store(0)
	byTrees, err := f.repo.ListFilesByTrees(f.ctx, []int64{top.ID, head.TreeID, leaf.ID})
	require.NoError(t, err)
	require.Len(t, byTrees[leaf.ID][0].Chunks, 1)
	require.Equal(t, int64(1), f.counter.statements.Load(), "cold: listings, then chunk lists; the listings are cached")

	f.counter.statements.Store(0)
	again, err := f.repo.ListFilesByTrees(f.ctx, []int64{top.ID, head.TreeID, leaf.ID})
	require.NoError(t, err)
	require.Equal(t, byTrees, again)
	files, err := f.repo.ListFilesByTree(f.ctx, top.ID)
	require.NoError(t, err)
	require.Empty(t, files)
	require.Zero(t, f.counter.statements.Load(), "and now the chunk lists too")
}

// fixtureChunks serves the fixture's raw chunks (sha256 of the content) from
// memory, counting reads: what the push reads of a .nipaexternals.
type fixtureChunks struct {
	data map[domain.Hash][]byte
	gets int
}

func (c *fixtureChunks) Get(_ context.Context, _ snow.ID, hash domain.Hash) ([]byte, error) {
	c.gets++
	data, ok := c.data[hash]
	if !ok {
		return nil, domain.NewErrorNotFound("chunk not found")
	}
	return data, nil
}

func (c *fixtureChunks) add(content string) {
	if c.data == nil {
		c.data = map[domain.Hash][]byte{}
	}
	c.data[domain.Hash(sha256.Sum256([]byte(content)))] = []byte(content)
}

// TestApplyPush_ExternalsFileCost pins what the root .nipaexternals check
// adds to a one-file push (docs/EXTERNALS.md 4.9): nothing for a tree
// without the file (TestApplyPush_OneFilePushCost is unchanged); with it in
// the base tree, one chunk list read and one chunk read; when the push
// writes the file, only the chunk read of the pushed content. The push
// transaction is the same either way.
func TestApplyPush_ExternalsFileCost(t *testing.T) {
	f := newPathHistoryFixture(t)
	decl := "vendor/ext  ../engine  commit=4fz1k9q2ab\n"
	chunks := &fixtureChunks{}
	chunks.add(decl)
	f.push.WithContentReader(chunks)
	f.commit(map[string]string{".nipaexternals": decl, "a/b/leaf/f.txt": "seed", "vendor/keep.txt": "keep"})
	reads, writes := f.logPush()
	f.push.WithContentReader(chunks)
	chunks.gets = 0

	f.commit(map[string]string{"a/b/leaf/f.txt": "changed"})
	require.Equal(t, 1, count(reads.names, "ContentChunkListByContents"), "the base file's chunk list")
	require.Equal(t, 4, count(reads.names, "TreeListingGet"), "one listing read per rebuilt directory, as without the file")
	require.Len(t, reads.args["ContentChunkListByContents"], 1)
	require.Equal(t, 1, chunks.gets)
	require.Equal(t, []string{
		"ChunkListByHashesForProject", "FileContentUpsertMany", "ContentChunkInsertMany",
		"TreeResolveOrAllocate", "TreeListingsForProject", "TreeInsertMany",
		"CommitInsert", "CommitPathChangeInsertMany", "CommitPathIndexMark", "BranchUpdateCommit",
	}, writes().names)

	// Writing inside the external is refused before the transaction.
	head := f.head
	ch := domain.Hash(sha256.Sum256([]byte("x")))
	require.NoError(t, f.pushes.InsertChunksIfNotExist(f.ctx, 1, []usecase.ChunkRef{{Hash: ch, SizeBytes: 1}}))
	_, err := f.push.Push(f.ctx, 1, "main", "", "change", []*domain.PushFile{{Path: "vendor/ext/x", Mode: 0o644, SizeBytes: 1,
		FileHash: treehash.FileHash([]domain.Hash{ch}), ChunkHashes: []domain.Hash{ch}}}, nil, "", head)
	require.ErrorContains(t, err, `path "vendor/ext/x" is inside external "vendor/ext" declared in .nipaexternals`)

	// A push of the file itself reads its pushed content, no chunk list.
	reads.names = nil
	next := "vendor/other  ../engine  commit=4fz1k9q2ab\n"
	chunks.add(next)
	before := chunks.gets
	f.commit(map[string]string{".nipaexternals": next})
	require.Zero(t, count(reads.names, "ContentChunkListByContents"))
	require.Equal(t, before+1, chunks.gets)
}
