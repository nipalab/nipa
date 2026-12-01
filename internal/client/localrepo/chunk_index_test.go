package localrepo

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	sqlcLocalrepo "github.com/nipalab/nipa/internal/repository/sqlc/localrepo"
)

// requireChunkIndexConsistent checks that file_chunks is exactly what the
// files rows imply: one row per whole 32-byte hash of a chunk list (its
// first 8 bytes, the file id, its position), recomputed in Go from
// files.chunks.
func requireChunkIndexConsistent(t *testing.T, lr *LocalRepo) {
	t.Helper()
	want := map[string]bool{}
	rows, err := lr.db.Query(`SELECT id, chunks FROM files`)
	require.NoError(t, err)
	for rows.Next() {
		var (
			id     int64
			chunks []byte
		)
		require.NoError(t, rows.Scan(&id, &chunks))
		for off := 0; off+chunkHashSize <= len(chunks); off += chunkHashSize {
			want[fmt.Sprintf("%s:%d:%d", hex.EncodeToString(chunks[off:off+chunkKeySize]), id, off/chunkHashSize)] = true
		}
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())

	got := map[string]bool{}
	rows, err = lr.db.Query(`SELECT chunk_key, file_id, chunk_pos FROM file_chunks`)
	require.NoError(t, err)
	for rows.Next() {
		var (
			key     []byte
			id, pos int64
		)
		require.NoError(t, rows.Scan(&key, &id, &pos))
		row := fmt.Sprintf("%s:%d:%d", hex.EncodeToString(key), id, pos)
		require.False(t, got[row])
		got[row] = true
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.Equal(t, want, got, "file_chunks differs from a recomputation from files.chunks")
}

func filePaths(files []domain.SnapshotFile) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

// propHash returns one of a small pool of hashes: pairs share their first 8
// bytes (the index key) and differ after it, so a lookup has to re-check the
// full hash.
func propHash(i int) serverDomain.Hash {
	var h serverDomain.Hash
	h[0] = byte(i / 2)
	h[31] = byte(i % 2)
	return h
}

// Every writer of the files table, applied in random order, leaves the index
// equal to a recomputation, and lookups equal the scan they replaced.
func TestChunkIndex_EveryFilesWriterKeepsTheIndex(t *testing.T) {
	lr := newTestLocalRepo(t)
	ctx := context.Background()
	rng := rand.New(rand.NewSource(42))
	dirs := []string{"", "/a", "/a/b", "/c"}
	paths := []string{"/x.txt", "/a/one.bin", "/a/two.txt", "/a/b/three.txt", "/a/b/four.dat", "/c/five.txt", "/c/six"}
	treeOf := func(p string) string { return p[:strings.LastIndex(p, "/")] }
	randomChunks := func() []serverDomain.Hash {
		n := rng.Intn(5)
		out := make([]serverDomain.Hash, n)
		for i := range out {
			out[i] = propHash(rng.Intn(12))
		}
		return out
	}
	ensureDirs := func(q *sqlcLocalrepo.Queries) {
		for _, d := range dirs {
			parent := ""
			if d != "" {
				parent = treeOf(d)
			}
			require.NoError(t, q.TreeNodeUpsert(ctx, sqlcLocalrepo.TreeNodeUpsertParams{Path: d, ParentPath: parent, Hash: []byte(d)}))
		}
	}
	randomTree := func() *serverDomain.TreeNode {
		files := map[string]pushSpec{}
		for _, p := range paths {
			if rng.Intn(3) == 0 {
				continue
			}
			files[p[1:]] = pushSpec{seed: byte(rng.Intn(4)), chunks: rng.Intn(4), perm: 0o644, encoding: "zstd"}
		}
		return manifestTree(files)
	}
	upsert := func(q *sqlcLocalrepo.Queries, p string, chunks []serverDomain.Hash) {
		require.NoError(t, q.FileUpsert(ctx, sqlcLocalrepo.FileUpsertParams{
			Path: p, TreePath: treeOf(p), Hash: []byte(p), SizeBytes: 1, Mode: 1, Encoding: "zstd", Chunks: encodeChunkHashes(chunks),
		}))
	}
	ops := []struct {
		name string
		run  func(q *sqlcLocalrepo.Queries)
	}{
		{"upsert (insert or chunk change)", func(q *sqlcLocalrepo.Queries) {
			ensureDirs(q)
			upsert(q, paths[rng.Intn(len(paths))], randomChunks())
		}},
		{"upsert with the same chunks", func(q *sqlcLocalrepo.Queries) {
			rows, err := q.FileList(ctx)
			require.NoError(t, err)
			if len(rows) == 0 {
				return
			}
			r := rows[rng.Intn(len(rows))]
			if r.Chunks == nil {
				r.Chunks = []byte{}
			}
			require.NoError(t, q.FileUpsert(ctx, sqlcLocalrepo.FileUpsertParams{
				Path: r.Path, TreePath: r.TreePath, Hash: []byte("new"), SizeBytes: 2, Mode: 2, Encoding: r.Encoding, Chunks: r.Chunks,
			}))
		}},
		{"delete", func(q *sqlcLocalrepo.Queries) {
			require.NoError(t, q.FileDelete(ctx, paths[rng.Intn(len(paths))]))
		}},
		{"delete range", func(q *sqlcLocalrepo.Queries) {
			lower, upper := dirRange(dirs[1+rng.Intn(len(dirs)-1)][1:])
			require.NoError(t, q.FileDeleteInRange(ctx, sqlcLocalrepo.FileDeleteInRangeParams{Lower: lower, Upper: upper}))
		}},
		{"tree node delete (cascade)", func(q *sqlcLocalrepo.Queries) {
			require.NoError(t, q.TreeNodeDelete(ctx, dirs[rng.Intn(len(dirs))]))
		}},
		{"tree node range delete (cascade)", func(q *sqlcLocalrepo.Queries) {
			lower, upper := dirRange("a")
			require.NoError(t, q.TreeNodeDeleteInRange(ctx, sqlcLocalrepo.TreeNodeDeleteInRangeParams{Lower: lower, Upper: upper}))
		}},
		{"SaveTree (bulk replace)", nil},
		{"SaveTree(nil)", nil},
		{"rename (path update)", func(q *sqlcLocalrepo.Queries) {
			_, _ = lr.db.Exec(`UPDATE OR IGNORE files SET path = path || '.renamed' WHERE path = ?`, paths[rng.Intn(len(paths))])
		}},
		{"id change", func(q *sqlcLocalrepo.Queries) {
			_, err := lr.db.Exec(`UPDATE files SET id = id + 1000 WHERE path = ?`, paths[rng.Intn(len(paths))])
			require.NoError(t, err)
		}},
		{"rolled back write", func(q *sqlcLocalrepo.Queries) {
			tx, err := lr.db.Begin()
			require.NoError(t, err)
			tq := sqlcLocalrepo.New(tx)
			ensureDirs(tq)
			upsert(tq, paths[rng.Intn(len(paths))], randomChunks())
			require.NoError(t, tq.FileDelete(ctx, paths[rng.Intn(len(paths))]))
			require.NoError(t, tx.Rollback())
		}},
	}
	q := sqlcLocalrepo.New(lr.db)
	for step := 0; step < 400; step++ {
		op := ops[rng.Intn(len(ops))]
		switch op.name {
		case "SaveTree (bulk replace)":
			require.NoError(t, lr.SaveTree(randomTree()))
		case "SaveTree(nil)":
			require.NoError(t, lr.SaveTree(nil))
		default:
			op.run(q)
		}
		requireChunkIndexConsistent(t, lr)
		var set []serverDomain.Hash
		for i := rng.Intn(4); i > 0; i-- {
			set = append(set, propHash(rng.Intn(14)))
		}
		got, err := lr.FilesWithAnyChunk(set)
		require.NoError(t, err, op.name)
		require.Equal(t, filePaths(scanFilesWithAnyChunk(t, lr, set)), filePaths(got), "step %d (%s)", step, op.name)
	}
}

func TestFilesWithAnyChunk_Semantics(t *testing.T) {
	lr := newTestLocalRepo(t)
	a, b, c := serverDomain.Hash{1, 1}, serverDomain.Hash{2, 2}, serverDomain.Hash{3, 3}
	// sameKey shares a's index key and differs after it.
	sameKey := a
	sameKey[20] = 9
	var straddle serverDomain.Hash
	copy(straddle[:], append(append([]byte{}, a[16:]...), b[:16]...))
	require.NoError(t, lr.SaveTree(manifestTreeOfChunks(map[string][]serverDomain.Hash{
		"z.txt":     {a, b},
		"m/dup.txt": {c, c, c},
		"b.txt":     {sameKey},
		"a/x.txt":   {b},
		"none.txt":  nil,
	})))
	cases := []struct {
		name   string
		hashes []serverDomain.Hash
		want   []string
	}{
		{"empty input", nil, nil},
		{"unknown hash", []serverDomain.Hash{{0xee}}, nil},
		{"one hash, sorted output", []serverDomain.Hash{b}, []string{"a/x.txt", "z.txt"}},
		{"duplicates in a chunk list appear once", []serverDomain.Hash{c}, []string{"m/dup.txt"}},
		{"duplicates in the input", []serverDomain.Hash{c, c, b}, []string{"a/x.txt", "m/dup.txt", "z.txt"}},
		{"a shared key is re-checked", []serverDomain.Hash{a}, []string{"z.txt"}},
		{"the other hash of the key", []serverDomain.Hash{sameKey}, []string{"b.txt"}},
		{"bytes straddling two hashes are no hash", []serverDomain.Hash{straddle}, nil},
		{"partial hash prefix only", []serverDomain.Hash{{1, 1, 0, 0, 0, 0, 0, 0, 7}}, nil},
	}
	for _, tc := range cases {
		got, err := lr.FilesWithAnyChunk(tc.hashes)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.want, nilIfEmpty(filePaths(got)), tc.name)
		require.Equal(t, nilIfEmpty(filePaths(scanFilesWithAnyChunk(t, lr, tc.hashes))), nilIfEmpty(filePaths(got)), tc.name)
	}
	one, err := lr.FilesWithChunk(c)
	require.NoError(t, err)
	require.Len(t, one, 1)
	require.Len(t, one[0].Chunks, 3, "the row comes back whole")
}

// More hashes than one query binds are looked up in batches and merged.
func TestFilesWithAnyChunk_ManyHashes(t *testing.T) {
	lr := newTestLocalRepo(t)
	files := map[string][]serverDomain.Hash{}
	var all []serverDomain.Hash
	for i := 0; i < 3*pathBatch; i++ {
		h := serverDomain.Hash{byte(i), byte(i >> 8), 0x5a}
		all = append(all, h)
		// Every file lists two chunks that land in different batches.
		files[fmt.Sprintf("d%d/f%04d.txt", i%3, i)] = []serverDomain.Hash{h, {byte(i / 2), byte(i >> 9), 0x5a}}
	}
	require.NoError(t, lr.SaveTree(manifestTreeOfChunks(files)))
	got, err := lr.FilesWithAnyChunk(all)
	require.NoError(t, err)
	require.Len(t, got, len(files))
	require.True(t, sort.SliceIsSorted(got, func(i, j int) bool { return got[i].Path < got[j].Path }))
	require.Equal(t, filePaths(scanFilesWithAnyChunk(t, lr, all)), filePaths(got))
}

func TestFilesWithAnyChunk_Errors(t *testing.T) {
	_, err := NewLocalRepo().FilesWithAnyChunk([]serverDomain.Hash{{1}})
	require.Error(t, err)
	lr := newTestLocalRepo(t)
	_, err = lr.db.Exec(`DROP TABLE file_chunks`)
	require.NoError(t, err)
	_, err = lr.FilesWithAnyChunk([]serverDomain.Hash{{1}})
	require.Error(t, err)
}

// planRecorder runs the queries sqlc builds through EXPLAIN QUERY PLAN.
type planRecorder struct {
	db    *sql.DB
	plans []string
}

func (p *planRecorder) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return p.db.ExecContext(ctx, q, args...)
}

func (p *planRecorder) PrepareContext(ctx context.Context, q string) (*sql.Stmt, error) {
	return p.db.PrepareContext(ctx, q)
}

func (p *planRecorder) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	rows, err := p.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			return nil, err
		}
		p.plans = append(p.plans, detail)
	}
	_ = rows.Close()
	return p.db.QueryContext(ctx, q, args...)
}

func (p *planRecorder) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return p.db.QueryRowContext(ctx, q, args...)
}

// The by-chunk lookup seeks the file_chunks key and the files rowid: it never
// scans the files table, whatever the number of hashes.
func TestFilesWithAnyChunk_UsesTheIndex(t *testing.T) {
	lr := newTestLocalRepo(t)
	require.NoError(t, lr.SaveTree(manifestTreeOfChunks(map[string][]serverDomain.Hash{"a.txt": {{1}}, "b.txt": {{2}}})))
	for _, n := range []int{1, 16, pathBatch} {
		keys := make([][]byte, n)
		for i := range keys {
			keys[i] = []byte{byte(i), byte(i >> 8), 0, 0, 0, 0, 0, 0}
		}
		rec := &planRecorder{db: lr.db}
		_, err := sqlcLocalrepo.New(rec).FileListByChunkKeys(context.Background(), keys)
		require.NoError(t, err)
		plan := strings.Join(rec.plans, "\n")
		require.Contains(t, plan, "SEARCH file_chunks USING PRIMARY KEY (chunk_key=?)", plan)
		require.Contains(t, plan, "SEARCH files USING INTEGER PRIMARY KEY (rowid=?)", plan)
		require.NotContains(t, plan, "SCAN files", plan)
		require.NotContains(t, plan, "SCAN file_chunks", plan)
	}
}

// manifestTreeOfChunks is a tree whose files list the given chunk hashes.
func manifestTreeOfChunks(files map[string][]serverDomain.Hash) *serverDomain.TreeNode {
	specs := map[string]pushSpec{}
	for p := range files {
		specs[p] = pushSpec{chunks: 0, perm: 0o644, encoding: "zstd"}
	}
	root := manifestTree(specs)
	var walk func(n *serverDomain.TreeNode, dir string)
	walk = func(n *serverDomain.TreeNode, dir string) {
		for _, f := range n.FileChildren {
			p := f.Name
			if dir != "" {
				p = dir + "/" + f.Name
			}
			f.Chunks = nil
			for _, h := range files[p] {
				f.Chunks = append(f.Chunks, serverDomain.Chunk{Hash: h, SizeBytes: 1})
			}
		}
		for _, c := range n.TreeChildren {
			next := c.Name
			if dir != "" {
				next = dir + "/" + c.Name
			}
			walk(c, next)
		}
	}
	walk(root, "")
	return root
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// A chunk list naming a chunk (or an index key) twice is written by every
// path of the upsert: insert, and update of the chunk list, where the
// trigger's OR IGNORE gives way to the upsert's conflict policy.
func TestChunkIndex_RepeatedChunksInEveryUpsertPath(t *testing.T) {
	lr := newTestLocalRepo(t)
	a, b := serverDomain.Hash{1}, serverDomain.Hash{2}
	sameKeyAsA := a
	sameKeyAsA[31] = 1
	for _, chunks := range [][]serverDomain.Hash{{a, a}, {a, sameKeyAsA, a, b}, {b, b, b}, nil, {a, a}} {
		require.NoError(t, lr.SaveTree(manifestTreeOfChunks(map[string][]serverDomain.Hash{"f.bin": chunks, "g.bin": chunks})))
		requireChunkIndexConsistent(t, lr)
	}
	got, err := lr.FilesWithChunk(a)
	require.NoError(t, err)
	require.Equal(t, []string{"f.bin", "g.bin"}, filePaths(got))
}
