package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/stretchr/testify/require"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// recordingDBTX keeps every query and its arguments, so a test can EXPLAIN
// exactly what a repository sent.
type recordingDBTX struct {
	inner sqlcPostgres.DBTX
	mu    sync.Mutex
	calls []recordedQuery
}

type recordedQuery struct {
	query string
	args  []any
}

func (r *recordingDBTX) record(query string, args []any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, recordedQuery{query: query, args: args})
}

func (r *recordingDBTX) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	r.record(query, args)
	return r.inner.ExecContext(ctx, query, args...)
}

func (r *recordingDBTX) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return r.inner.PrepareContext(ctx, query)
}

func (r *recordingDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.record(query, args)
	return r.inner.QueryContext(ctx, query, args...)
}

func (r *recordingDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	r.record(query, args)
	return r.inner.QueryRowContext(ctx, query, args...)
}

// sharedBlocks runs EXPLAIN (ANALYZE, BUFFERS) on a recorded query and
// returns the shared buffers its execution touched.
func sharedBlocks(t require.TestingT, db *sql.DB, q recordedQuery) int64 {
	var raw []byte
	require.NoError(t, db.QueryRowContext(context.Background(), "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+q.query, q.args...).Scan(&raw))
	var plans []struct {
		Plan struct {
			SharedHit  int64 `json:"Shared Hit Blocks"`
			SharedRead int64 `json:"Shared Read Blocks"`
		} `json:"Plan"`
	}
	require.NoError(t, json.Unmarshal(raw, &plans))
	require.Len(t, plans, 1)
	return plans[0].Plan.SharedHit + plans[0].Plan.SharedRead
}

// TestFileReads_FolderOfFoldersCostDoesNotGrowWithPushes pins the cost of
// reading the files of a directory that has none (only subdirectories) and
// that many pushes elsewhere in the tree kept. With immutable trees every
// commit lists the same trees row for it (the old layout wrote one more
// reference row per push, which reads then had to resolve), and every read
// is a primary-key lookup of listings plus one chunk-list statement, so the
// buffers a read touches do not grow with the pushes.
func (s *BranchRepositorySuite) TestFileReads_FolderOfFoldersCostDoesNotGrowWithPushes() {
	t := s.T()
	db, _ := newTestDB(t)
	node := newTestNode(t)
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: 1, IsSuperAdmin: true})
	pushes := NewPushRepository(db)
	push := usecase.NewPush(allowAllPermissions{}, NewBranchRepository(db), pushes, node)
	head := ""
	commit := func(files map[string]string) {
		var pushed []*domain.PushFile
		var refs []usecase.ChunkRef
		for path, content := range files {
			chunk := domain.Hash(sha256.Sum256([]byte(content)))
			refs = append(refs, usecase.ChunkRef{Hash: chunk, SizeBytes: int64(len(content))})
			pushed = append(pushed, &domain.PushFile{Path: path, Mode: 0o644, SizeBytes: int64(len(content)),
				FileHash: treehash.FileHash([]domain.Hash{chunk}), ChunkHashes: []domain.Hash{chunk}})
		}
		require.NoError(t, pushes.InsertChunksIfNotExist(ctx, 1, refs))
		res, err := push.Push(ctx, 1, "main", "", "change", pushed, nil, "", head)
		require.NoError(t, err)
		head = res.CommitID.Base36()
	}
	commit(map[string]string{"top/a/f.txt": "a", "top/b/g.txt": "b", "other/x.txt": "seed"})
	const later = 150
	for i := 0; i < later; i++ {
		commit(map[string]string{"other/x.txt": fmt.Sprintf("change %d", i)})
	}

	rec := &recordingDBTX{inner: dbtx.New(db)}
	repo := newBranchRepository(db, sqlcPostgres.New(rec))
	plain := NewBranchRepository(db)
	branch, err := plain.GetBranchByName(ctx, 1, "main")
	require.NoError(t, err)
	headCommit, err := plain.GetCommit(ctx, *branch.CommitID)
	require.NoError(t, err)
	top, err := plain.GetTreeChildByName(ctx, headCommit.TreeID, "top")
	require.NoError(t, err)
	var trees, topRows int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM trees").Scan(&trees))
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM trees WHERE hash = $1", top.Hash.Bytes()).Scan(&topRows))
	require.Equal(t, 1, topRows, "every push kept top as the same row")
	// The first commit stores root, top, a, b and other; each later push
	// stores a new root and a new other.
	require.Equal(t, 5+2*later, trees)
	leaf, err := plain.GetTreeChildByName(ctx, top.ID, "a")
	require.NoError(t, err)

	byTrees, err := repo.ListFilesByTrees(ctx, []int64{top.ID, headCommit.TreeID, leaf.ID})
	require.NoError(t, err)
	require.NotContains(t, byTrees, top.ID, "top holds folders only")
	require.NotContains(t, byTrees, headCommit.TreeID, "the root holds folders only")
	require.Len(t, byTrees[leaf.ID], 1)
	require.Equal(t, "f.txt", byTrees[leaf.ID][0].Name)
	require.Len(t, byTrees[leaf.ID][0].Chunks, 1)
	single, err := repo.ListFilesByTree(ctx, top.ID)
	require.NoError(t, err)
	require.Empty(t, single)
	meta, err := repo.ListFileMetaByTree(ctx, top.ID)
	require.NoError(t, err)
	require.Empty(t, meta)
	files, err := repo.ListFilesByTree(ctx, leaf.ID)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Len(t, files[0].Chunks, 1)

	explained := 0
	for _, q := range rec.calls {
		if !strings.Contains(q.query, "FROM trees") && !strings.Contains(q.query, "FROM content_chunks") {
			continue
		}
		explained++
		blocks := sharedBlocks(t, db, q)
		// The old layout's resolution probed the nodes of a hash (177
		// blocks for the batched read here before it stopped at the oldest
		// node, under 60 after); a listing or chunk-list read by primary key
		// touches a handful.
		require.Less(t, blocks, int64(20), "%s touched %d blocks", strings.SplitN(q.query, "\n", 2)[0], blocks)
	}
	require.GreaterOrEqual(t, explained, 4, "the batched, single and metadata listing reads and the chunk read")

	// Warm cache: the same reads through a tree cache send two statements
	// (the listings, the chunk list) the first time and none after.
	warmRec := &recordingDBTX{inner: dbtx.New(db)}
	warm := newBranchRepository(db, sqlcPostgres.New(warmRec)).WithTreeCache(treecache.New(64 << 20))
	for pass := 0; pass < 2; pass++ {
		got, err := warm.ListFilesByTrees(ctx, []int64{top.ID, headCommit.TreeID, leaf.ID})
		require.NoError(t, err)
		require.Equal(t, byTrees, got)
		empty, err := warm.ListFilesByTree(ctx, top.ID)
		require.NoError(t, err)
		require.Empty(t, empty)
		if pass == 0 {
			require.Len(t, warmRec.calls, 2, "cold: listings, then chunk lists")
			warmRec.calls = nil
		}
	}
	require.Empty(t, warmRec.calls, "warm: nothing")
}
