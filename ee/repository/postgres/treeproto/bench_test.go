//go:build treeproto

package treeproto

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	eedb "github.com/nipalab/nipa/ee/db"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// TestTreeProtoBench compares today's tree layout with the proposed one on
// the same data. It needs a scratch postgres database with
// pg_stat_statements loaded:
//
//	NIPA_TREEPROTO_DSN=postgres://postgres:postgres@localhost:55433/treeproto \
//	NIPA_TREEPROTO_PG_CPUSTAT=/sys/fs/cgroup/.../container/cpu.stat \
//	go test ./ee/repository/postgres/treeproto -run TestTreeProtoBench -v -timeout 0
//
// Knobs: NIPA_TREEPROTO_FILES (300000), NIPA_TREEPROTO_HISTORY (3000 pushes,
// every tenth a 20-file push), NIPA_TREEPROTO_ISO (20 runs per isolated op),
// NIPA_TREEPROTO_SECONDS (20 per mix run), NIPA_TREEPROTO_WORKERS ("8,32"),
// NIPA_TREEPROTO_PHASES (comma list of seed,history,verify,explain,iso,mix,flat,
// variants; default all but variants), NIPA_TREEPROTO_OUT (directory for EXPLAIN output).
// The seed and history are kept in the database (tp.state) and reused.
func TestTreeProtoBench(t *testing.T) {
	dsn := os.Getenv("NIPA_TREEPROTO_DSN")
	if dsn == "" {
		t.Skip("set NIPA_TREEPROTO_DSN to a scratch postgres database to run the tree storage prototype bench")
	}
	b := &bench{
		t: t, ctx: context.Background(),
		sh:       shape{tops: 75, leavesPerTop: 66, files: envInt("NIPA_TREEPROTO_FILES", 300000)},
		history:  envInt("NIPA_TREEPROTO_HISTORY", 3000),
		iso:      envInt("NIPA_TREEPROTO_ISO", 20),
		seconds:  envInt("NIPA_TREEPROTO_SECONDS", 20),
		cpuStat:  os.Getenv("NIPA_TREEPROTO_PG_CPUSTAT"),
		outDir:   os.Getenv("NIPA_TREEPROTO_OUT"),
		phases:   map[string]bool{},
		snowNode: must(snow.NewNode(7)),
	}
	if b.sh.files < 100000 {
		b.sh.tops = 25
	}
	for _, p := range strings.Split(envOr("NIPA_TREEPROTO_PHASES", "seed,history,verify,explain,iso,mix,flat"), ",") {
		b.phases[strings.TrimSpace(p)] = true
	}
	for _, f := range strings.Split(envOr("NIPA_TREEPROTO_WORKERS", "8,32"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil && n > 0 {
			b.workers = append(b.workers, n)
		}
	}
	db, err := eedb.Open(dsn, eedb.PoolConfig{MaxOpenConns: 64})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	b.db = db
	require.NoError(t, eedb.MigrateUp(db))
	_, err = db.Exec(proposedSchema + `CREATE TABLE IF NOT EXISTS tp.state (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT INTO tp.branches (id) VALUES (1) ON CONFLICT DO NOTHING;`)
	require.NoError(t, err)
	b.today = newCurrentLayout(db, b.snowNode, 1)
	b.prop = &proposedLayout{db: db, node: b.snowNode, project: 1, name: "proposed"}

	if b.phases["seed"] {
		b.seed()
	}
	b.loadHeads()
	if b.phases["history"] {
		b.growHistory()
	}
	b.loadHeads()
	if b.phases["verify"] {
		b.verify()
	}
	if b.phases["explain"] || b.phases["iso"] {
		start := time.Now()
		_, err := db.Exec(altSchema)
		require.NoError(t, err)
		t.Logf("content-pointer side table built for every tree node in %s", time.Since(start).Round(time.Millisecond))
		_, _ = db.Exec("ANALYZE")
	}
	if b.phases["explain"] {
		b.explain()
	}
	if b.phases["iso"] {
		b.isolated()
	}
	if b.phases["mix"] {
		b.mix()
	}
	if b.phases["flat"] {
		b.flat()
	}
	if b.phases["variants"] {
		b.variants()
	}
}

type bench struct {
	t        *testing.T
	ctx      context.Context
	db       *sql.DB
	sh       shape
	history  int
	iso      int
	seconds  int
	workers  []int
	cpuStat  string
	outDir   string
	phases   map[string]bool
	snowNode snow.Node
	today    *currentLayout
	prop     *proposedLayout
	// heads of main per layout and the commit before.
	todayHead, todayPrev commitRef
	propHead, propPrev   commitRef
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return def
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func (b *bench) setState(k, v string) {
	_, err := b.db.Exec(`INSERT INTO tp.state (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, v)
	require.NoError(b.t, err)
}

func (b *bench) state(k string) string {
	var v string
	_ = b.db.QueryRow(`SELECT value FROM tp.state WHERE key = $1`, k).Scan(&v)
	return v
}

func encodeRef(r commitRef) string { return r.ID.Base36() + ":" + hex.EncodeToString(r.Hash[:]) }

func decodeRef(s string) commitRef {
	if s == "" {
		return commitRef{}
	}
	parts := strings.SplitN(s, ":", 2)
	id, _ := snow.ParseBase36(parts[0])
	var h domain.Hash
	raw, _ := hex.DecodeString(parts[1])
	copy(h[:], raw)
	return commitRef{ID: id, Hash: h}
}

func (b *bench) saveHeads() {
	b.setState("today_head", encodeRef(b.todayHead))
	b.setState("today_prev", encodeRef(b.todayPrev))
	b.setState("tp_head", encodeRef(b.propHead))
	b.setState("tp_prev", encodeRef(b.propPrev))
}

func (b *bench) loadHeads() {
	b.todayHead, b.todayPrev = decodeRef(b.state("today_head")), decodeRef(b.state("today_prev"))
	b.propHead, b.propPrev = decodeRef(b.state("tp_head")), decodeRef(b.state("tp_prev"))
}

// measured is one isolated measurement, per operation.
type measured struct {
	name                 string
	n                    int
	stmts, nested        float64
	dbMS, planMS, wallMS float64
	walKB, blks, cpuMS   float64
	rows                 float64
	cacheHit             float64
	hasRows, hasCache    bool
}

func (m measured) String() string {
	s := fmt.Sprintf("%-34s n=%-4d stmts %7.1f (+%6.1f fk) db %8.2f ms (plan %6.2f) wall %8.2f ms pgcpu %8.2f ms blks %9.0f wal %8.1f kB",
		m.name, m.n, m.stmts, m.nested, m.dbMS, m.planMS, m.wallMS, m.cpuMS, m.blks, m.walKB)
	if m.hasRows {
		s += fmt.Sprintf(" rows %7.1f", m.rows)
	}
	if m.hasCache {
		s += fmt.Sprintf(" cache-hit %5.1f%%", m.cacheHit*100)
	}
	return s
}

func (b *bench) measure(name string, n int, rows *int64, cache *listingCache, fn func(i int) error) measured {
	b.t.Helper()
	require.NoError(b.t, resetStats(b.ctx, b.db))
	var h0, m0 int64
	if cache != nil {
		h0, m0 = cache.hits.Load(), cache.misses.Load()
	}
	if rows != nil {
		*rows = 0
	}
	before, err := snapStats(b.ctx, b.db, b.cpuStat)
	require.NoError(b.t, err)
	start := time.Now()
	for i := 0; i < n; i++ {
		require.NoError(b.t, fn(i), name)
	}
	wall := time.Since(start)
	after, err := snapStats(b.ctx, b.db, b.cpuStat)
	require.NoError(b.t, err)
	f := float64(n)
	m := measured{name: name, n: n,
		stmts: float64(after.calls) / f, nested: float64(after.nested) / f,
		dbMS: (after.execMS + after.planMS) / f, planMS: after.planMS / f,
		wallMS: float64(wall.Microseconds()) / 1000 / f, walKB: float64(after.walBytes) / 1024 / f,
		blks: float64(after.hit+after.read) / f, cpuMS: float64(after.cpuUsec-before.cpuUsec) / 1000 / f}
	if rows != nil {
		m.rows, m.hasRows = float64(*rows)/f, true
	}
	if cache != nil {
		h, ms := cache.hits.Load()-h0, cache.misses.Load()-m0
		if h+ms > 0 {
			m.cacheHit = float64(h) / float64(h+ms)
		}
		m.hasCache = true
	}
	b.t.Log(m.String())
	return m
}

func (b *bench) sizes(label string) (int64, int64) {
	today, err := relSize(b.ctx, b.db, todayRels...)
	require.NoError(b.t, err)
	prop, err := relSize(b.ctx, b.db, proposedRels...)
	require.NoError(b.t, err)
	var nodes, files, links, trees, contents, cchunks int64
	require.NoError(b.t, b.db.QueryRow(`SELECT (SELECT COUNT(*) FROM tree_nodes), (SELECT COUNT(*) FROM files), (SELECT COUNT(*) FROM file_chunks),
(SELECT COUNT(*) FROM tp.trees), (SELECT COUNT(*) FROM tp.file_contents), (SELECT COUNT(*) FROM tp.content_chunks)`).Scan(&nodes, &files, &links, &trees, &contents, &cchunks))
	b.t.Logf("[%s] today %s (tree_nodes %d, files %d, file_chunks %d) | proposed %s (trees %d, file_contents %d, content_chunks %d)",
		label, mb(today), nodes, files, links, mb(prop), trees, contents, cchunks)
	for _, r := range append(append([]string{}, todayRels...), proposedRels...) {
		n, _ := relSize(b.ctx, b.db, r)
		b.t.Logf("    %-18s %s", r, mb(n))
	}
	return today, prop
}

func (b *bench) seed() {
	if b.state("seeded") != "" {
		b.t.Logf("seed: reusing the seeded database (%s files)", b.state("seeded"))
		return
	}
	root, chunks := buildSeed(b.sh)
	b.t.Logf("seed: %d files, %d directories, %d chunks", b.sh.files, root.countDirs(), chunks)
	var all []*fileSpec
	var walk func(d *dirSpec)
	walk = func(d *dirSpec) {
		all = append(all, d.Files...)
		for _, c := range d.Dirs {
			walk(c)
		}
	}
	walk(root)
	start := time.Now()
	require.NoError(b.t, insertChunkRows(b.ctx, b.db, 1, all))
	b.t.Logf("seed: chunk rows in %s", time.Since(start).Round(time.Millisecond))
	_, _ = b.db.Exec("ANALYZE chunks")

	require.NoError(b.t, resetStats(b.ctx, b.db))
	start = time.Now()
	head, err := b.today.Seed(b.ctx, 1, root)
	require.NoError(b.t, err)
	s, _ := snapStats(b.ctx, b.db, "")
	b.t.Logf("seed today: %s, %d statements, db %.0f ms, wal %s", time.Since(start).Round(time.Millisecond), s.calls, s.execMS+s.planMS, mb(s.walBytes))
	b.todayHead = head

	require.NoError(b.t, resetStats(b.ctx, b.db))
	start = time.Now()
	ph, err := b.prop.Seed(b.ctx, 1, root)
	require.NoError(b.t, err)
	s, _ = snapStats(b.ctx, b.db, "")
	b.t.Logf("seed proposed: %s, %d statements, db %.0f ms, wal %s", time.Since(start).Round(time.Millisecond), s.calls, s.execMS+s.planMS, mb(s.walBytes))
	b.propHead = ph
	b.saveHeads()
	b.setState("seeded", strconv.Itoa(b.sh.files))
	b.setState("history", "0")
	_, _ = b.db.Exec("VACUUM ANALYZE")
	b.sizes("after seed")
}

// growHistory pushes the same changes on main in both layouts, in blocks of
// 1,000, and reports the cost per push and the growth per block.
func (b *bench) growHistory() {
	have, _ := strconv.Atoi(b.state("history"))
	if have >= b.history {
		b.t.Logf("history: %d pushes already stored", have)
		return
	}
	for have < b.history {
		end := min(have+1000, b.history)
		var changes [][]change
		var files []*fileSpec
		for p := have; p < end; p++ {
			c := historyChanges(b.sh, p, "hist")
			changes = append(changes, c)
			files = append(files, changeFiles(c)...)
		}
		require.NoError(b.t, insertChunkRows(b.ctx, b.db, 1, files))
		t0, p0 := b.sizes(fmt.Sprintf("before pushes %d-%d", have, end))
		var rows int64
		n := end - have
		head := b.todayHead
		b.measure(fmt.Sprintf("history today (%d pushes)", n), n, &rows, nil, func(i int) error {
			next, err := b.today.Push(b.ctx, 1, head, changes[i], &rows)
			if err == nil {
				b.todayPrev, head = head, next
			}
			return err
		})
		b.todayHead = head
		head = b.propHead
		b.measure(fmt.Sprintf("history proposed (%d pushes)", n), n, &rows, nil, func(i int) error {
			next, err := b.prop.Push(b.ctx, 1, head, changes[i], &rows)
			if err == nil {
				b.propPrev, head = head, next
			}
			return err
		})
		b.propHead = head
		have = end
		b.saveHeads()
		b.setState("history", strconv.Itoa(have))
		t1, p1 := b.sizes(fmt.Sprintf("after pushes %d-%d", have-n, have))
		b.t.Logf("growth per 1,000 pushes: today %s, proposed %s", mb((t1-t0)*1000/int64(n)), mb((p1-p0)*1000/int64(n)))
	}
	_, _ = b.db.Exec("VACUUM ANALYZE")
}

// verify checks that both layouts list exactly the same files at main.
func (b *bench) verify() {
	got := map[string]map[string]fileDigest{}
	for _, l := range []layout{b.today, b.prop} {
		head := b.todayHead
		if l == layout(b.prop) {
			head = b.propHead
		}
		root, err := l.Root(b.ctx, head)
		require.NoError(b.t, err)
		m := map[string]fileDigest{}
		c, err := manifest(b.ctx, l, root, "", m)
		require.NoError(b.t, err)
		b.t.Logf("verify %s: %d files, %d chunks, %d dirs, root %s", l.Name(), c.files, c.chunks, c.dirs, root.Hash.String()[:12])
		got[l.Name()] = m
	}
	require.Equal(b.t, len(got["today"]), len(got["proposed"]))
	for p, d := range got["today"] {
		require.Equal(b.t, d, got["proposed"][p], p)
	}
	b.t.Logf("verify: both layouts hold the same %d files (hash, mode, size, binary, encoding, chunk lists)", len(got["today"]))
}

// leafIDs returns the directory ids of main's leaf level in a layout.
func (b *bench) levelIDs(l layout, head commitRef, depth int) []*domain.TreeNode {
	root, err := l.Root(b.ctx, head)
	require.NoError(b.t, err)
	level := []*domain.TreeNode{root}
	for d := 0; d < depth; d++ {
		ids := make([]int64, 0, len(level))
		for _, n := range level {
			ids = append(ids, n.ID)
		}
		_, children, err := l.Level(b.ctx, ids, false)
		require.NoError(b.t, err)
		var next []*domain.TreeNode
		for _, n := range level {
			next = append(next, children[n.ID]...)
		}
		level = next
	}
	return level
}

func idsOf(nodes []*domain.TreeNode) []int64 {
	out := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.ID)
	}
	return out
}

// Today's batched tree reads, verbatim from ee/repository/postgres/queries/tree.sql.
const todayFileListByTreesSQL = `SELECT ref.id AS ref_id, f.*
FROM tree_nodes ref
CROSS JOIN LATERAL (
    SELECT content.id
    FROM tree_nodes content
    WHERE content.hash = ref.hash
      AND (
          EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
          OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
      )
    ORDER BY content.id
    LIMIT 1
) x
JOIN files f ON f.tree_id = x.id
WHERE ref.id = ANY($1::bigint[])
ORDER BY ref.id, f.name`

const todayChildrenByTreesSQL = `SELECT ref.id AS ref_id, t.*
FROM tree_nodes ref
CROSS JOIN LATERAL (
    SELECT content.id
    FROM tree_nodes content
    WHERE content.hash = ref.hash
      AND (
          EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
          OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
      )
    ORDER BY content.id
    LIMIT 1
) x
JOIN tree_nodes t ON t.parent_tree_id = x.id
WHERE ref.id = ANY($1::bigint[])
ORDER BY ref.id, t.name`

// explain runs EXPLAIN (ANALYZE, BUFFERS) on today's batched reads, the
// content-pointer variant and the proposed read for the same directories.
func (b *bench) explain() {
	leavesToday := b.levelIDs(b.today, b.todayHead, 2)
	topsToday := b.levelIDs(b.today, b.todayHead, 1)
	leavesProp := b.levelIDs(b.prop, b.propHead, 2)
	topsProp := b.levelIDs(b.prop, b.propHead, 1)
	todayLeaf := idsOf(leavesToday)[:min(500, len(leavesToday))]
	propLeaf := idsOf(leavesProp)[:min(500, len(leavesProp))]
	var ownRows, refRows int64
	require.NoError(b.t, b.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE EXISTS (SELECT 1 FROM files f WHERE f.tree_id = n.id) OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = n.id)), COUNT(*)
FROM tree_nodes n WHERE n.id = ANY($1::bigint[])`, todayLeaf).Scan(&ownRows, &refRows))
	b.t.Logf("explain: today's main leaf batch of %d ids: %d own their rows, the rest are ref rows", refRows, ownRows)
	var chunkTrees []int64
	require.NoError(b.t, b.db.QueryRow(`SELECT array_agg(DISTINCT content_id) FROM tp_alt.node_content WHERE node_id = ANY($1::bigint[])`, todayLeaf).Scan(newInt64Array(&chunkTrees)))
	cases := []struct {
		name, sql string
		ids       []int64
	}{
		{"today FileListByTrees, 500 leaves", todayFileListByTreesSQL, todayLeaf},
		{"today TreeNodeListChildrenByTrees, 500 leaves", todayChildrenByTreesSQL, todayLeaf},
		{"today FileListByTrees, 75 tops", todayFileListByTreesSQL, idsOf(topsToday)},
		{"today TreeNodeListChildrenByTrees, 75 tops", todayChildrenByTreesSQL, idsOf(topsToday)},
		{"today FileListByTrees, 1 leaf", todayFileListByTreesSQL, todayLeaf[:1]},
		{"today TreeNodeListChildrenByTrees, 1 top", todayChildrenByTreesSQL, idsOf(topsToday)[:1]},
		{"today ChunkListByContentTrees, 500 leaves", todayChunksByContentTreesSQL, chunkTrees},
		{"content-ptr files, 500 leaves", altFilesSQL, todayLeaf},
		{"content-ptr children, 500 leaves", altChildrenSQL, todayLeaf},
		{"content-ptr children, 75 tops", altChildrenSQL, idsOf(topsToday)},
		{"content-ptr files, 1 leaf", altFilesSQL, todayLeaf[:1]},
		{"proposed trees, 500 leaves", `SELECT id, entries FROM tp.trees WHERE id = ANY($1::bigint[])`, propLeaf},
		{"proposed trees, 75 tops", `SELECT id, entries FROM tp.trees WHERE id = ANY($1::bigint[])`, idsOf(topsProp)},
		{"proposed trees, 1 leaf", `SELECT id, entries FROM tp.trees WHERE id = ANY($1::bigint[])`, propLeaf[:1]},
	}
	var out strings.Builder
	for _, c := range cases {
		// Warm once, then explain.
		rows, err := b.db.Query(c.sql, c.ids)
		require.NoError(b.t, err)
		_ = rows.Close()
		rows, err = b.db.Query("EXPLAIN (ANALYZE, BUFFERS) "+c.sql, c.ids)
		require.NoError(b.t, err)
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(b.t, rows.Scan(&line))
			plan = append(plan, line)
		}
		_ = rows.Close()
		fmt.Fprintf(&out, "==== %s (%d ids)\n%s\n\n", c.name, len(c.ids), strings.Join(plan, "\n"))
		var summary []string
		for _, line := range plan {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "Planning Time") || strings.HasPrefix(l, "Execution Time") || (strings.HasPrefix(l, "Buffers") && len(summary) < 1) {
				summary = append(summary, l)
			}
		}
		b.t.Logf("explain %-48s %s", c.name, strings.Join(summary, " | "))
	}
	if b.outDir != "" {
		require.NoError(b.t, os.WriteFile(filepath.Join(b.outDir, "explain.txt"), []byte(out.String()), 0o644))
	}
}

// int64Array scans a postgres bigint[] text form.
type int64Array struct{ dst *[]int64 }

func newInt64Array(dst *[]int64) *int64Array { return &int64Array{dst: dst} }

func (a *int64Array) Scan(src any) error {
	var s string
	switch v := src.(type) {
	case string:
		s = v
	case []byte:
		s = string(v)
	case nil:
		return nil
	}
	s = strings.Trim(s, "{}")
	for _, f := range strings.Split(s, ",") {
		if f == "" {
			continue
		}
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			return err
		}
		*a.dst = append(*a.dst, n)
	}
	return nil
}

// isolated measures every operation alone, n times, per layout.
func (b *bench) isolated() {
	cached := &proposedLayout{db: b.db, node: b.snowNode, project: 1, cache: newListingCache(), name: "proposed+cache"}
	alt := altLayout{b.today}
	type cfg struct {
		l          layout
		head, prev commitRef
		cache      *listingCache
	}
	cfgs := []cfg{
		{b.today, b.todayHead, b.todayPrev, nil},
		{alt, b.todayHead, b.todayPrev, nil},
		{b.prop, b.propHead, b.propPrev, nil},
		{cached, b.propHead, b.propPrev, cached.cache},
	}
	// Warm the cache with one full manifest (a server that has served a few
	// clones); every later read then only misses on new trees.
	root, err := cached.Root(b.ctx, b.propHead)
	require.NoError(b.t, err)
	_, err = manifest(b.ctx, cached, root, "", nil)
	require.NoError(b.t, err)

	for _, c := range cfgs {
		b.t.Logf("--- isolated reads: %s", c.l.Name())
		b.measure(c.l.Name()+" full manifest", 3, nil, c.cache, func(int) error {
			root, err := c.l.Root(b.ctx, c.head)
			if err != nil {
				return err
			}
			_, err = manifest(b.ctx, c.l, root, "", nil)
			return err
		})
		b.measure(c.l.Name()+" sparse top dir", b.iso, nil, c.cache, func(i int) error {
			_, err := sparseManifest(b.ctx, c.l, c.head, fmt.Sprintf("d%02d", (i*7)%b.sh.tops))
			return err
		})
		b.measure(c.l.Name()+" sparse leaf dir", b.iso, nil, c.cache, func(i int) error {
			_, err := sparseManifest(b.ctx, c.l, c.head, b.sh.leafDir((i*37)%b.sh.leaves()))
			return err
		})
		b.measure(c.l.Name()+" compare head~1..head", b.iso, nil, c.cache, func(int) error {
			d, err := compareCommits(b.ctx, c.l, c.prev, c.head)
			if err == nil && len(d) == 0 {
				return fmt.Errorf("no difference")
			}
			return err
		})
		// 100 files of one leaf level read.
		leaves := b.levelIDs(c.l, c.head, 2)
		files, _, err := c.l.Level(b.ctx, idsOf(leaves[:3]), false)
		require.NoError(b.t, err)
		var fileIDs []int64
		for _, list := range files {
			for _, f := range list {
				fileIDs = append(fileIDs, f.ID)
			}
		}
		sort.Slice(fileIDs, func(i, j int) bool { return fileIDs[i] < fileIDs[j] })
		fileIDs = fileIDs[:min(100, len(fileIDs))]
		b.measure(c.l.Name()+" chunk lists of 100 files", b.iso, nil, c.cache, func(int) error {
			_, err := c.l.ChunksByFiles(b.ctx, fileIDs)
			return err
		})
	}

	// Pushes on a side branch from main, both layouts, same changes.
	_, err = b.db.Exec(`INSERT INTO branches (id, project_id, name, key, commit_id) VALUES (900, 1, 'iso', 'iso', $1) ON CONFLICT (id) DO NOTHING`, b.todayHead.ID.Int64())
	require.NoError(b.t, err)
	_, err = b.db.Exec(`INSERT INTO tp.branches (id, commit_id) VALUES (900, $1) ON CONFLICT (id) DO NOTHING`, b.propHead.ID.Int64())
	require.NoError(b.t, err)
	pushes := func(n, files int, label string) [][]change {
		var out [][]change
		var all []*fileSpec
		for p := 0; p < n; p++ {
			var cs []change
			for k := 0; k < files; k++ {
				i := (p*15485863 + k*7919 + 17) % b.sh.files
				path := b.sh.filePath(i)
				cs = append(cs, change{Path: path, File: newContent(path[strings.LastIndex(path, "/")+1:], label, int64(p*1000+k), 1)})
			}
			out = append(out, cs)
			all = append(all, changeFiles(cs)...)
		}
		require.NoError(b.t, insertChunkRows(b.ctx, b.db, 1, all))
		return out
	}
	stamp := time.Now().UnixNano()
	one := pushes(b.iso, 1, fmt.Sprintf("iso1-%d", stamp))
	twenty := pushes(max(b.iso/2, 5), 20, fmt.Sprintf("iso20-%d", stamp))
	var rows int64
	for _, set := range []struct {
		name    string
		changes [][]change
	}{{"1-file push", one}, {"20-file push", twenty}} {
		b.t.Logf("--- isolated %s", set.name)
		head := b.todayHead
		b.measure("today "+set.name, len(set.changes), &rows, nil, func(i int) error {
			next, err := b.today.Push(b.ctx, 900, head, set.changes[i], &rows)
			head = next
			return err
		})
		for _, p := range []*proposedLayout{b.prop, cached} {
			head := b.propHead
			b.measure(p.Name()+" "+set.name, len(set.changes), &rows, p.cache, func(i int) error {
				next, err := p.Push(b.ctx, 900, head, set.changes[i], &rows)
				head = next
				return err
			})
		}
	}
}

// mix runs closed-loop workers: each loops push (one file in its own leaf on
// its own branch), sparse manifest of its leaf, compare previous..new head
// (update) and compare main..head (switch).
func (b *bench) mix() {
	cachedLayout := &proposedLayout{db: b.db, node: b.snowNode, project: 1, cache: newListingCache(), name: "proposed+cache"}
	run := 0
	for _, workers := range b.workers {
		for _, l := range []layout{b.today, b.prop, cachedLayout} {
			run++
			b.mixRun(l, workers, run)
		}
	}
}

func (b *bench) mixRun(l layout, workers, run int) {
	stamp := time.Now().UnixNano()
	main := b.todayHead
	isToday := l == layout(b.today)
	if !isToday {
		main = b.propHead
	}
	type worker struct {
		branch     int64
		head, prev commitRef
		dir, file  string
	}
	ws := make([]*worker, workers)
	for i := range ws {
		branch := int64(10000 + run*100 + i)
		if isToday {
			_, err := b.db.Exec(`INSERT INTO branches (id, project_id, name, key, commit_id) VALUES ($1, 1, $2, $2, $3)`, branch, fmt.Sprintf("mix-%d-%d-%d", stamp, run, i), main.ID.Int64())
			require.NoError(b.t, err)
		} else {
			_, err := b.db.Exec(`INSERT INTO tp.branches (id, commit_id) VALUES ($1, $2) ON CONFLICT (id) DO UPDATE SET commit_id = excluded.commit_id`, branch, main.ID.Int64())
			require.NoError(b.t, err)
		}
		leaf := (i * 37) % b.sh.leaves()
		ws[i] = &worker{branch: branch, head: main, prev: main, dir: b.sh.leafDir(leaf), file: fmt.Sprintf("w%02d.txt", i)}
	}
	// Chunk rows for every push a worker can make (confirm, not measured).
	maxSteps := 4000
	if workers > 8 {
		maxSteps = 2000
	}
	contents := make([][]*fileSpec, workers)
	var all []*fileSpec
	for i := range ws {
		for s := 0; s < maxSteps; s++ {
			f := newContent(ws[i].file, fmt.Sprintf("mix-%d-%d", stamp, i), int64(s), 1)
			contents[i] = append(contents[i], f)
			all = append(all, f)
		}
	}
	require.NoError(b.t, insertChunkRows(b.ctx, b.db, 1, all))
	var cache *listingCache
	if p, ok := l.(*proposedLayout); ok {
		cache = p.cache
	}
	var h0, m0 int64
	if cache != nil {
		h0, m0 = cache.hits.Load(), cache.misses.Load()
	}
	require.NoError(b.t, resetStats(b.ctx, b.db))
	before, err := snapStats(b.ctx, b.db, b.cpuStat)
	require.NoError(b.t, err)
	deadline := time.Now().Add(time.Duration(b.seconds) * time.Second)
	var loops atomic.Int64
	var pushMu sync.Mutex
	var pushLat []time.Duration
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	start := time.Now()
	for i, w := range ws {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for step := 0; time.Now().Before(deadline) && step < maxSteps; step++ {
				ch := []change{{Path: w.dir + "/" + w.file, File: contents[i][step]}}
				t0 := time.Now()
				var next commitRef
				var err error
				if isToday {
					next, err = b.today.Push(b.ctx, snow.ID(w.branch), w.head, ch, nil)
				} else {
					next, err = l.(*proposedLayout).Push(b.ctx, w.branch, w.head, ch, nil)
				}
				if err != nil {
					errs <- fmt.Errorf("push: %w", err)
					return
				}
				d := time.Since(t0)
				pushMu.Lock()
				pushLat = append(pushLat, d)
				pushMu.Unlock()
				w.prev, w.head = w.head, next
				if _, err := sparseManifest(b.ctx, l, w.head, w.dir); err != nil {
					errs <- fmt.Errorf("manifest: %w", err)
					return
				}
				if _, err := compareCommits(b.ctx, l, w.prev, w.head); err != nil {
					errs <- fmt.Errorf("update: %w", err)
					return
				}
				if _, err := compareCommits(b.ctx, l, main, w.head); err != nil {
					errs <- fmt.Errorf("switch: %w", err)
					return
				}
				loops.Add(1)
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	close(errs)
	for err := range errs {
		require.NoError(b.t, err)
	}
	after, err := snapStats(b.ctx, b.db, b.cpuStat)
	require.NoError(b.t, err)
	n := float64(max(loops.Load(), 1))
	sort.Slice(pushLat, func(i, j int) bool { return pushLat[i] < pushLat[j] })
	p50 := pushLat[len(pushLat)/2]
	line := fmt.Sprintf("mix %-15s %2d workers: %6.1f loops/s, push p50 %6.1f ms, per loop: stmts %6.1f db %7.2f ms (plan %5.2f) pgcpu %7.2f ms wal %6.1f kB; pg cpu %.2f cores",
		l.Name(), workers, n/elapsed.Seconds(), float64(p50.Microseconds())/1000,
		float64(after.calls)/n, (after.execMS+after.planMS)/n, after.planMS/n,
		float64(after.cpuUsec-before.cpuUsec)/1000/n, float64(after.walBytes)/1024/n,
		float64(after.cpuUsec-before.cpuUsec)/1e6/elapsed.Seconds())
	if cache != nil {
		h, m := cache.hits.Load()-h0, cache.misses.Load()-m0
		line += fmt.Sprintf(", cache hit %.1f%% (%d entries)", 100*float64(h)/float64(max(h+m, 1)), len(cache.m))
	}
	b.t.Log(line)
	top, err := topStatements(b.ctx, b.db, 8)
	require.NoError(b.t, err)
	for _, s := range top {
		b.t.Log("    " + s)
	}
}

// flat stresses one very wide directory: 10,000 and 100,000 files in one
// folder of a second project.
func (b *bench) flat() {
	const project = 2
	_, err := b.db.Exec(`INSERT INTO projects (id, org_id, slug, name) VALUES (2, 1, 'flat', 'flat') ON CONFLICT DO NOTHING;
INSERT INTO branches (id, project_id, name, key) VALUES (2, 2, 'main', 'main') ON CONFLICT DO NOTHING;
INSERT INTO tp.branches (id) VALUES (2) ON CONFLICT DO NOTHING;`)
	require.NoError(b.t, err)
	today := newCurrentLayout(b.db, b.snowNode, project)
	prop := &proposedLayout{db: b.db, node: b.snowNode, project: project, name: "proposed"}
	todayHead, propHead := decodeRef(b.state("flat_today")), decodeRef(b.state("flat_tp"))
	if todayHead.ID == 0 {
		root := &dirSpec{Name: "root"}
		for _, n := range []int{10_000, 100_000} {
			d := root.child(fmt.Sprintf("flat%dk", n/1000))
			for i := 0; i < n; i++ {
				d.Files = append(d.Files, newContent(fmt.Sprintf("asset_%07d.png", i), fmt.Sprintf("flat%d", n), int64(i), 1))
			}
		}
		root.sortAll()
		root.computeHash()
		var all []*fileSpec
		for _, d := range root.Dirs {
			all = append(all, d.Files...)
		}
		require.NoError(b.t, insertChunkRows(b.ctx, b.db, project, all))
		start := time.Now()
		todayHead, err = today.Seed(b.ctx, 2, root)
		require.NoError(b.t, err)
		b.t.Logf("flat seed today %s", time.Since(start).Round(time.Millisecond))
		start = time.Now()
		propHead, err = prop.Seed(b.ctx, 2, root)
		require.NoError(b.t, err)
		b.t.Logf("flat seed proposed %s", time.Since(start).Round(time.Millisecond))
		b.setState("flat_today", encodeRef(todayHead))
		b.setState("flat_tp", encodeRef(propHead))
		_, _ = b.db.Exec("VACUUM ANALYZE")
	}
	stamp := time.Now().UnixNano()
	for _, n := range []int{10_000, 100_000} {
		dir := fmt.Sprintf("flat%dk", n/1000)
		// Listing size raw and as stored.
		tn, err := resolveDir(b.ctx, prop, propHead, dir)
		require.NoError(b.t, err)
		var raw, stored int64
		var comp sql.NullString
		require.NoError(b.t, b.db.QueryRow(`SELECT length(entries), pg_column_size(entries), pg_column_compression(entries) FROM tp.trees WHERE id = $1`, tn.ID).Scan(&raw, &stored, &comp))
		b.t.Logf("flat %s: listing %d bytes raw, %d stored (compression %q)", dir, raw, stored, comp.String)
		for _, method := range []string{"pglz", "lz4"} {
			_, err := b.db.Exec(fmt.Sprintf(`DROP TABLE IF EXISTS tp.ctest; CREATE TABLE tp.ctest (id BIGINT, entries BYTEA COMPRESSION %s)`, method))
			require.NoError(b.t, err)
			start := time.Now()
			_, err = b.db.Exec(`INSERT INTO tp.ctest SELECT id, entries FROM tp.trees WHERE id = $1`, tn.ID)
			require.NoError(b.t, err)
			ins := time.Since(start)
			var size int64
			var c sql.NullString
			require.NoError(b.t, b.db.QueryRow(`SELECT pg_column_size(entries), pg_column_compression(entries) FROM tp.ctest`).Scan(&size, &c))
			start = time.Now()
			for i := 0; i < 5; i++ {
				var x []byte
				require.NoError(b.t, b.db.QueryRow(`SELECT entries FROM tp.ctest`).Scan(&x))
			}
			b.t.Logf("    %s: stored %d bytes (%q), insert %s, read %.2f ms", method, size, c.String, ins.Round(time.Microsecond), float64(time.Since(start).Microseconds())/5000)
		}
		_, _ = b.db.Exec(`DROP TABLE IF EXISTS tp.ctest`)

		var fs []*fileSpec
		var changes [][]change
		for p := 0; p < 5; p++ {
			path := fmt.Sprintf("%s/asset_%07d.png", dir, (p*7919)%n)
			f := newContent(path[strings.LastIndex(path, "/")+1:], fmt.Sprintf("flatpush-%d", stamp), int64(n+p), 1)
			fs = append(fs, f)
			changes = append(changes, []change{{Path: path, File: f}})
		}
		require.NoError(b.t, insertChunkRows(b.ctx, b.db, project, fs))
		var rows int64
		head := todayHead
		b.measure(fmt.Sprintf("today 1-file push into %s", dir), len(changes), &rows, nil, func(i int) error {
			next, err := today.Push(b.ctx, 2, head, changes[i], &rows)
			head = next
			return err
		})
		ph := propHead
		b.measure(fmt.Sprintf("proposed 1-file push into %s", dir), len(changes), &rows, nil, func(i int) error {
			next, err := prop.Push(b.ctx, 2, ph, changes[i], &rows)
			ph = next
			return err
		})
		for _, l := range []layout{today, prop} {
			h := todayHead
			if l == layout(prop) {
				h = propHead
			}
			node, err := resolveDir(b.ctx, l, h, dir)
			require.NoError(b.t, err)
			b.measure(fmt.Sprintf("%s read %s (meta)", l.Name(), dir), 5, nil, nil, func(int) error {
				_, _, err := l.Level(b.ctx, []int64{node.ID}, false)
				return err
			})
			b.measure(fmt.Sprintf("%s read %s (with chunks)", l.Name(), dir), 5, nil, nil, func(int) error {
				_, _, err := l.Level(b.ctx, []int64{node.ID}, true)
				return err
			})
		}
	}
	tsz, err := relSize(b.ctx, b.db, "tp.trees")
	require.NoError(b.t, err)
	b.t.Logf("flat: tp.trees now %s", mb(tsz))
}

// variants re-runs the proposed pushes with other TOAST settings for the
// listing column: pglz (the default) gives up on listings (32-byte hashes do
// not compress) but still spends the attempt; EXTERNAL skips compression,
// lz4 compresses cheaply. Restores the default at the end.
func (b *bench) variants() {
	flatHead := decodeRef(b.state("flat_tp"))
	prop := &proposedLayout{db: b.db, node: b.snowNode, project: 2, name: "proposed"}
	stamp := time.Now().UnixNano()
	for _, v := range []struct{ name, ddl string }{
		{"pglz (default)", `ALTER TABLE tp.trees ALTER COLUMN entries SET STORAGE EXTENDED, ALTER COLUMN entries SET COMPRESSION pglz`},
		{"external (no compression)", `ALTER TABLE tp.trees ALTER COLUMN entries SET STORAGE EXTERNAL`},
		{"lz4", `ALTER TABLE tp.trees ALTER COLUMN entries SET STORAGE EXTENDED, ALTER COLUMN entries SET COMPRESSION lz4`},
	} {
		_, err := b.db.Exec(v.ddl)
		require.NoError(b.t, err)
		b.t.Logf("--- listing storage: %s", v.name)
		var rows int64
		if flatHead.ID != 0 {
			for _, n := range []int{10_000, 100_000} {
				dir := fmt.Sprintf("flat%dk", n/1000)
				var fs []*fileSpec
				var changes [][]change
				for p := 0; p < 5; p++ {
					path := fmt.Sprintf("%s/asset_%07d.png", dir, (p*104729)%n)
					f := newContent(path[strings.LastIndex(path, "/")+1:], fmt.Sprintf("variant-%d-%s", stamp, v.name), int64(n+p), 1)
					fs = append(fs, f)
					changes = append(changes, []change{{Path: path, File: f}})
				}
				require.NoError(b.t, insertChunkRows(b.ctx, b.db, 2, fs))
				head := flatHead
				b.measure(fmt.Sprintf("proposed push into %s [%s]", dir, v.name), len(changes), &rows, nil, func(i int) error {
					next, err := prop.Push(b.ctx, 2, head, changes[i], &rows)
					head = next
					return err
				})
			}
		}
		var fs []*fileSpec
		var changes [][]change
		for p := 0; p < b.iso; p++ {
			i := (p*15485863 + 99) % b.sh.files
			path := b.sh.filePath(i)
			f := newContent(path[strings.LastIndex(path, "/")+1:], fmt.Sprintf("variant-main-%d-%s", stamp, v.name), int64(p), 1)
			fs = append(fs, f)
			changes = append(changes, []change{{Path: path, File: f}})
		}
		require.NoError(b.t, insertChunkRows(b.ctx, b.db, 1, fs))
		head := b.propHead
		b.measure(fmt.Sprintf("proposed 1-file push main [%s]", v.name), len(changes), &rows, nil, func(i int) error {
			next, err := b.prop.Push(b.ctx, 900, head, changes[i], &rows)
			head = next
			return err
		})
	}
	_, err := b.db.Exec(`ALTER TABLE tp.trees ALTER COLUMN entries SET STORAGE EXTENDED, ALTER COLUMN entries SET COMPRESSION pglz`)
	require.NoError(b.t, err)
}
