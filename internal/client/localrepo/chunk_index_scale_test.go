package localrepo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sqlite "modernc.org/sqlite"

	serverDomain "github.com/nipalab/nipa/internal/domain"
	sqlcLocalrepo "github.com/nipalab/nipa/internal/repository/sqlc/localrepo"
)

// The scan the chunk index replaced, kept here only to measure "before":
// nipa_lists_any_chunk(chunks, set_id) filtered the files table in one pass
// for a set of hashes, and instr() did it for one.
const scanSetFunc = "nipa_scan_lists_any_chunk_bench"

var (
	scanSets    sync.Map
	scanSetIDs  atomic.Int64
	scanFuncReg sync.Once
)

func registerScanFunc() {
	scanFuncReg.Do(func() {
		sqlite.MustRegisterScalarFunction(scanSetFunc, 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			set, _ := scanSets.Load(args[1].(int64))
			chunks, _ := args[0].([]byte)
			if listsAny(chunks, set.(map[serverDomain.Hash]struct{})) {
				return int64(1), nil
			}
			return int64(0), nil
		})
	})
}

func scanLookup(t testing.TB, db *sql.DB, hashes []serverDomain.Hash) int {
	if len(hashes) == 1 {
		rows, err := db.Query(`SELECT path, chunks FROM files WHERE instr(chunks, CAST(? AS BLOB)) > 0`, hashes[0][:])
		require.NoError(t, err)
		n := 0
		for rows.Next() {
			n++
		}
		require.NoError(t, rows.Close())
		return n
	}
	want := map[serverDomain.Hash]struct{}{}
	for _, h := range hashes {
		want[h] = struct{}{}
	}
	id := scanSetIDs.Add(1)
	scanSets.Store(id, want)
	defer scanSets.Delete(id)
	rows, err := db.Query(`SELECT path, chunks FROM files WHERE `+scanSetFunc+`(chunks, ?) = 1`, id)
	require.NoError(t, err)
	n := 0
	for rows.Next() {
		n++
	}
	require.NoError(t, rows.Close())
	return n
}

// scaleFiles is a synthetic working copy: n files in a game-like layout with
// paths of ~50 bytes; 70% of the files have one chunk, 25% two to five and 5%
// six to 120 (about 3 chunk references per file), and one chunk in 20 is
// shared with another file.
func scaleFiles(n int, rng *rand.Rand) map[string][]serverDomain.Hash {
	files := make(map[string][]serverDomain.Hash, n)
	var pool []serverDomain.Hash
	newHash := func() serverDomain.Hash {
		if len(pool) > 0 && rng.Intn(20) == 0 {
			return pool[rng.Intn(len(pool))]
		}
		var h serverDomain.Hash
		_, _ = rng.Read(h[:])
		if len(pool) < 10000 {
			pool = append(pool, h)
		}
		return h
	}
	for i := 0; i < n; i++ {
		path := fmt.Sprintf("Assets/Area%02d/Group%03d/Item_%06d/asset_%06d.dat", i%50, (i/50)%300, i/100, i)
		var count int
		switch r := rng.Intn(100); {
		case r < 70:
			count = 1
		case r < 95:
			count = 2 + rng.Intn(4)
		default:
			count = 6 + rng.Intn(115)
		}
		hashes := make([]serverDomain.Hash, count)
		for k := range hashes {
			hashes[k] = newHash()
		}
		files[path] = hashes
	}
	return files
}

func scaleTree(files map[string][]serverDomain.Hash) *serverDomain.TreeNode {
	root := &serverDomain.TreeNode{Name: "root"}
	dirs := map[string]*serverDomain.TreeNode{"": root}
	var ensure func(dir string) *serverDomain.TreeNode
	ensure = func(dir string) *serverDomain.TreeNode {
		if node, ok := dirs[dir]; ok {
			return node
		}
		parent, name := filepath.Split(dir)
		parent = filepath.Clean(parent)
		if parent == "." {
			parent = ""
		}
		node := &serverDomain.TreeNode{Name: name}
		dirs[dir] = node
		p := ensure(parent)
		p.TreeChildren = append(p.TreeChildren, node)
		return node
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		dir, name := filepath.Split(p)
		node := ensure(filepath.Clean(dir))
		chunks := make([]serverDomain.Chunk, len(files[p]))
		for i, h := range files[p] {
			chunks[i] = serverDomain.Chunk{Hash: h, SizeBytes: 1 << 20}
		}
		node.FileChildren = append(node.FileChildren, &serverDomain.File{
			Name: name, Hash: files[p][0], Mode: 0o644, SizeBytes: int64(len(chunks)) << 20, IsBinary: true, Encoding: "raw", Chunks: chunks,
		})
	}
	return root
}

func dbFileSize(t testing.TB, db *sql.DB, file string) int64 {
	_, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	require.NoError(t, err)
	st, err := os.Stat(file)
	require.NoError(t, err)
	return st.Size()
}

func copyFile(t testing.TB, from, to string) {
	in, err := os.Open(from)
	require.NoError(t, err)
	defer func() { _ = in.Close() }()
	out, err := os.Create(to)
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())
}

func medianDuration(runs int, f func()) time.Duration {
	d := make([]time.Duration, runs)
	for i := range d {
		start := time.Now()
		f()
		d[i] = time.Since(start)
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	return d[runs/2]
}

// TestChunkIndexScale measures the chunk-to-file index on a synthetic clone
// of NIPA_INDEX_SCALE_FILES files (go test ./internal/client/localrepo -run
// TestChunkIndexScale -v with NIPA_INDEX_SCALE_FILES=300000): database size,
// the bulk write of the tracked set (a clone), a 20-file update, the upgrade
// of a version 0 database and lookups of 1, 16 and 1,000 hashes, before
// (version 0 schema, scans) and after (index).
func TestChunkIndexScale(t *testing.T) {
	n, err := strconv.Atoi(os.Getenv("NIPA_INDEX_SCALE_FILES"))
	if err != nil || n <= 0 {
		t.Skip("set NIPA_INDEX_SCALE_FILES=<count> to measure the chunk index")
	}
	registerScanFunc()
	rng := rand.New(rand.NewSource(1))
	files := scaleFiles(n, rng)
	refs := 0
	for _, h := range files {
		refs += len(h)
	}
	tree := scaleTree(files)
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	t.Logf("%d files, %d chunk references", n, refs)

	// Before: the version 0 schema, written by the same SaveTree.
	beforeDir := t.TempDir()
	beforeFile := filepath.Join(beforeDir, "nipa.db")
	beforeDB, err := openDB(beforeFile)
	require.NoError(t, err)
	_, err = beforeDB.Exec(schemaV0SQL)
	require.NoError(t, err)
	before := &LocalRepo{db: beforeDB, target: beforeDir}
	beforeBulk := time.Now()
	require.NoError(t, before.SaveTree(tree))
	beforeBulkTime := time.Since(beforeBulk)
	beforeSize := dbFileSize(t, beforeDB, beforeFile)

	// The shipped code before this change: version 0 schema, the DSN without
	// the page cache size, and every statement prepared again per row.
	shippedDB, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "nipa.db")+"?_pragma=foreign_keys(ON)&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	require.NoError(t, err)
	_, err = shippedDB.Exec(schemaV0SQL)
	require.NoError(t, err)
	shippedBulk := time.Now()
	{
		tx, err := shippedDB.Begin()
		require.NoError(t, err)
		q := sqlcLocalrepo.New(tx)
		require.NoError(t, q.MetaSet(context.Background(), sqlcLocalrepo.MetaSetParams{Key: "tree_hash", Value: ""}))
		nodes, rows := flattenTree(tree)
		require.NoError(t, (&LocalRepo{}).syncRows(context.Background(), q, nodes, rows))
		require.NoError(t, q.StatCacheSweep(context.Background()))
		require.NoError(t, tx.Commit())
	}
	shippedBulkTime := time.Since(shippedBulk)
	require.NoError(t, shippedDB.Close())

	afterTarget := t.TempDir()
	after := NewLocalRepo()
	require.NoError(t, after.Init(afterTarget))
	afterFile := filepath.Join(afterTarget, ConfigDir, DBFile)
	afterBulk := time.Now()
	require.NoError(t, after.SaveTree(tree))
	afterBulkTime := time.Since(afterBulk)
	afterSize := dbFileSize(t, after.db, afterFile)

	// A small update: 20 files get a new chunk list, written as the delta
	// and push paths write them (an upsert per file in one transaction).
	smallUpdate := func(db *sql.DB, round int) {
		tx, err := db.Begin()
		require.NoError(t, err)
		stmts := newStmtCache(tx)
		defer func() { _ = stmts.Close() }()
		q := sqlcLocalrepo.New(stmts)
		for k := 0; k < 20; k++ {
			p := paths[(k*7919+round*131)%len(paths)]
			stored, err := q.FileGet(context.Background(), "/"+p)
			require.NoError(t, err)
			hashes := []serverDomain.Hash{{byte(round), byte(k), 1}, {byte(round), byte(k), 2}}
			require.NoError(t, q.FileUpsert(context.Background(), sqlcLocalrepo.FileUpsertParams{
				Path: stored.Path, TreePath: filepath.Dir(stored.Path), Hash: stored.Hash, SizeBytes: stored.SizeBytes,
				Mode: stored.Mode, IsBinary: stored.IsBinary, Encoding: stored.Encoding, Chunks: encodeChunkHashes(hashes),
			}))
		}
		require.NoError(t, tx.Commit())
	}
	round := 0
	beforeSmall := medianDuration(9, func() { round++; smallUpdate(beforeDB, round) })
	afterSmall := medianDuration(9, func() { round++; smallUpdate(after.db, round) })

	// Upgrade a copy of the version 0 database.
	upgradeTarget := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(upgradeTarget, ConfigDir), 0o755))
	_, err = beforeDB.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	require.NoError(t, err)
	copyFile(t, beforeFile, filepath.Join(upgradeTarget, ConfigDir, DBFile))
	upgraded := NewLocalRepo()
	upgradeStart := time.Now()
	require.NoError(t, upgraded.Init(upgradeTarget))
	upgradeTime := time.Since(upgradeStart)
	require.NoError(t, upgraded.Close())

	lookup := func(k int) (time.Duration, time.Duration) {
		var hashes []serverDomain.Hash
		for i := 0; len(hashes) < k; i++ {
			p := paths[(i*104729+17)%len(paths)]
			hashes = append(hashes, files[p][0])
		}
		var bn, an int
		b := medianDuration(5, func() { bn = scanLookup(t, beforeDB, hashes) })
		a := medianDuration(5, func() {
			got, err := after.FilesWithAnyChunk(hashes)
			require.NoError(t, err)
			an = len(got)
		})
		require.Positive(t, bn)
		require.Positive(t, an)
		return b, a
	}
	b1, a1 := lookup(1)
	b16, a16 := lookup(16)
	b1000, a1000 := lookup(1000)

	mib := func(b int64) string { return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20)) }
	pct := func(a, b float64) string { return fmt.Sprintf("%+.1f%%", (a/b-1)*100) }
	t.Logf("%-28s %14s %14s %8s", "", "before", "after", "change")
	t.Logf("%-28s %14s %14s %8s", "database size", mib(beforeSize), mib(afterSize), pct(float64(afterSize), float64(beforeSize)))
	t.Logf("%-28s %14s %14s %8s", "bulk write, shipped code", shippedBulkTime.Round(time.Millisecond), afterBulkTime.Round(time.Millisecond), pct(float64(afterBulkTime), float64(shippedBulkTime)))
	t.Logf("%-28s %14s %14s %8s", "bulk write (clone)", beforeBulkTime.Round(time.Millisecond), afterBulkTime.Round(time.Millisecond), pct(float64(afterBulkTime), float64(beforeBulkTime)))
	t.Logf("%-28s %14s %14s %8s", "20-file update", beforeSmall.Round(10*time.Microsecond), afterSmall.Round(10*time.Microsecond), pct(float64(afterSmall), float64(beforeSmall)))
	t.Logf("%-28s %14s %14s", "upgrade v0 -> v1", "", upgradeTime.Round(time.Millisecond))
	t.Logf("%-28s %14s %14s", "lookup 1 hash", b1.Round(10*time.Microsecond), a1.Round(10*time.Microsecond))
	t.Logf("%-28s %14s %14s", "lookup 16 hashes", b16.Round(10*time.Microsecond), a16.Round(10*time.Microsecond))
	t.Logf("%-28s %14s %14s", "lookup 1000 hashes", b1000.Round(10*time.Microsecond), a1000.Round(10*time.Microsecond))
	require.NoError(t, after.Close())
	require.NoError(t, beforeDB.Close())
}
