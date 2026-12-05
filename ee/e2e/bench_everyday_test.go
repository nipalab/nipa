package e2e

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	eedb "github.com/nipalab/nipa/ee/db"
	"github.com/nipalab/nipa/internal/chunker"
	clientdomain "github.com/nipalab/nipa/internal/client/domain"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treehash"
)

// The everyday mix: what one client of the load test loops over, with no
// think time, all on one big project.
var everydayOps = []string{"branches", "log", "manifest", "update-noop", "switch", "lock", "push", "unlock", "clone"}

// everydayWorker is one closed-loop client: its own connection and login, a
// sparse working copy of one leaf directory on its own branch, a binary it
// locks and a text file it pushes.
type everydayWorker struct {
	id     int
	host   string
	c      *clientgrpc.Client
	auth   *clientusecase.Auth
	work   string
	tmp    string
	branch string
	dir    string
	bin    string
	txt    string
	step   int
	// logLimit is `nipa log -n`; 0 is the full history (`nipa log --all`).
	logLimit int
}

func newEverydayClient(t *testing.T, ctx context.Context, host string) (*clientgrpc.Client, *clientusecase.Auth) {
	t.Helper()
	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	session := clientusecase.NewSession(store, transport, failPrompt{})
	c := clientgrpc.NewClient(transport, session)
	require.NoError(t, c.Connect(ctx, host))
	login, err := c.LoginWithUsernamePassword(ctx, host, e2eSuperAdmin, e2eSuperPass)
	require.NoError(t, err)
	require.NoError(t, store.SaveToken(login))
	return c, clientusecase.NewAuth(c, store, failPrompt{})
}

func (w *everydayWorker) url() string {
	return "http://" + w.host + "/" + e2eOrgSlug + "/" + e2eProjectSlug
}

func (w *everydayWorker) run(ctx context.Context, op string) error {
	switch op {
	case "branches":
		_, err := w.c.ListBranches(ctx, e2eOrgSlug, e2eProjectSlug)
		return err
	case "log", "log -n 50":
		var opts []clientusecase.CommitLogOption
		if w.logLimit > 0 {
			opts = append(opts, clientusecase.WithCommitLogMax(w.logLimit))
		}
		if op == "log -n 50" {
			opts = []clientusecase.CommitLogOption{clientusecase.WithCommitLogMax(50)}
		}
		_, err := clientusecase.NewRepo(w.auth, w.c, localrepo.NewLocalRepo()).Log(ctx, w.host, e2eOrgSlug, e2eProjectSlug, w.branch, opts...)
		return err
	case "manifest":
		_, err := w.c.GetTreeNodeManifest(ctx, e2eOrgSlug, e2eProjectSlug, w.branch, []string{w.dir})
		return err
	case "update-noop":
		lr := localrepo.NewLocalRepo()
		defer func() { _ = lr.Close() }()
		return clientusecase.NewUpdate(w.auth, w.c, lr).Run(ctx, w.work)
	case "switch":
		target := "main"
		if w.step%2 == 1 {
			target = w.branch
		}
		lr := localrepo.NewLocalRepo()
		defer func() { _ = lr.Close() }()
		return clientusecase.NewUpdate(w.auth, w.c, lr).Switch(ctx, w.work, target)
	case "lock":
		lr := localrepo.NewLocalRepo()
		defer func() { _ = lr.Close() }()
		_, err := clientusecase.NewFileLock(w.auth, w.c, lr).Lock(ctx, w.work, w.bin, clientusecase.LockOptions{})
		return err
	case "push":
		if err := os.WriteFile(filepath.Join(w.work, filepath.FromSlash(w.txt)), []byte(fmt.Sprintf("worker %d step %d\n", w.id, w.step)), 0o644); err != nil {
			return err
		}
		lr := localrepo.NewLocalRepo()
		if err := lr.Init(w.work); err != nil {
			return err
		}
		if err := lr.StageAdd(w.txt); err != nil {
			_ = lr.Close()
			return err
		}
		_ = lr.Close()
		lr = localrepo.NewLocalRepo()
		defer func() { _ = lr.Close() }()
		return clientusecase.NewPush(w.auth, w.c, lr).Run(ctx, w.work, fmt.Sprintf("worker %d step %d", w.id, w.step))
	case "unlock":
		lr := localrepo.NewLocalRepo()
		defer func() { _ = lr.Close() }()
		return clientusecase.NewFileLock(w.auth, w.c, lr).Unlock(ctx, w.work, w.bin, "")
	case "clone":
		target := filepath.Join(w.tmp, fmt.Sprintf("clone-%d", w.step))
		defer func() { _ = os.RemoveAll(target) }()
		lr := localrepo.NewLocalRepo()
		defer func() { _ = lr.Close() }()
		return clientusecase.NewRepo(w.auth, w.c, lr).Clone(ctx, w.url(), w.host, e2eOrgSlug, e2eProjectSlug, "", []string{w.dir}, target)
	}
	return fmt.Errorf("unknown op %q", op)
}

// iteration runs one loop of the mix. The working copy leaves its branch only
// inside the switch pair, so lock, push and unlock always act on it.
func (w *everydayWorker) iteration(ctx context.Context, record func(op string, d time.Duration, err error)) {
	for _, op := range everydayOps {
		if op == "switch" {
			for k := 0; k < 2; k++ {
				start := time.Now()
				err := w.run(ctx, op)
				record(op, time.Since(start), err)
				w.step++
			}
			continue
		}
		start := time.Now()
		err := w.run(ctx, op)
		record(op, time.Since(start), err)
		w.step++
	}
}

type pgStatement struct {
	query      string
	calls      int64
	totalMS    float64
	planMS     float64
	plans      int64
	rows       int64
	blksHit    int64
	blksRead   int64
	meanMS     float64
	normalized string
}

func pgStatsAvailable(ctx context.Context, db *sql.DB) bool {
	_, err := db.ExecContext(ctx, "SELECT pg_stat_statements_reset()")
	return err == nil
}

func pgStatsReset(ctx context.Context, db *sql.DB) {
	_, _ = db.ExecContext(ctx, "SELECT pg_stat_statements_reset()")
}

// pgStatsTop returns the statements of this database, most total execution
// time first, and the total over all of them.
func pgStatsTop(ctx context.Context, db *sql.DB) ([]pgStatement, float64, int64) {
	rows, err := db.QueryContext(ctx, `SELECT query, calls, total_exec_time + total_plan_time, total_plan_time, plans, rows, shared_blks_hit, shared_blks_read
		FROM pg_stat_statements WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
		ORDER BY total_exec_time + total_plan_time DESC`)
	if err != nil {
		return nil, 0, 0
	}
	defer func() { _ = rows.Close() }()
	var out []pgStatement
	var total float64
	var calls int64
	for rows.Next() {
		var s pgStatement
		if err := rows.Scan(&s.query, &s.calls, &s.totalMS, &s.planMS, &s.plans, &s.rows, &s.blksHit, &s.blksRead); err != nil {
			return out, total, calls
		}
		if strings.Contains(s.query, "pg_stat_statements") {
			continue
		}
		total += s.totalMS
		calls += s.calls
		if s.calls > 0 {
			s.meanMS = s.totalMS / float64(s.calls)
		}
		s.normalized = strings.Join(strings.Fields(s.query), " ")
		out = append(out, s)
	}
	return out, total, calls
}

// pgCPU reads the postgres container's CPU time from its cgroup cpu.stat
// (NIPA_BENCH_PG_CPUSTAT), zero when unset.
func pgCPU() time.Duration {
	path := os.Getenv("NIPA_BENCH_PG_CPUSTAT")
	if path == "" {
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return time.Duration(n) * time.Microsecond
		}
	}
	return 0
}

func processCPU() time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

func shortQuery(q string, n int) string {
	if len(q) <= n {
		return q
	}
	return q[:n] + "..."
}

// benchCLILogLimit mirrors `nipa log`'s default (defaultLogLimit in
// internal/client/cli/log.go): the latest 100 commits.
const benchCLILogLimit = 100

// benchLogLimit parses NIPA_BENCH_LOG_LIMIT: empty is the CLI default, "all"
// (or 0) the full history, a positive number that many commits.
func benchLogLimit(v string) int {
	v = strings.TrimSpace(v)
	if strings.EqualFold(v, "all") {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return n
	}
	return benchCLILogLimit
}

// TestEnterpriseEverydayMixScale drives the load test's everyday mix
// (branches, log, manifest, update-noop, switch, lock, push, unlock, sparse
// clone) against one project of NIPA_BENCH_FILES files on postgres + S3:
//
//   - the project is seeded once and grown to NIPA_BENCH_HISTORY one-file
//     commits on main; with NIPA_TEST_POSTGRES_DSN pointing at a kept database
//     a later run reuses it and only grows the history, so one seed serves
//     several depths;
//   - NIPA_BENCH_ISO_RUNS (default 10) runs of each operation alone give the
//     database time, statements and wall time per operation (needs the
//     pg_stat_statements extension);
//   - then NIPA_BENCH_WORKERS (default "8,32") closed-loop workers run the mix
//     for NIPA_BENCH_SECONDS (default 30) each: throughput, latency, CPU per
//     operation and the top statements by total time.
//
// NIPA_BENCH_LOG_LIMIT is the log's -n (default 100, the CLI's default of the
// latest 100 commits; "all" or 0 reads the full history like `nipa log --all`).
// NIPA_BENCH_PROFILE=<dir> writes a CPU profile of each concurrent
// run; NIPA_BENCH_PG_CPUSTAT=<cgroup cpu.stat> reports postgres CPU.
func TestEnterpriseEverydayMixScale(t *testing.T) {
	if testing.Short() {
		t.Skip("everyday mix harness skipped in short mode")
	}
	total, err := strconv.Atoi(os.Getenv("NIPA_BENCH_FILES"))
	if err != nil || total <= 0 {
		t.Skip("set NIPA_BENCH_FILES=<count> to run the everyday mix harness")
	}
	history := eeEnvInt("NIPA_BENCH_HISTORY", 3000)
	isoRuns := eeEnvInt("NIPA_BENCH_ISO_RUNS", 10)
	seconds := eeEnvInt("NIPA_BENCH_SECONDS", 30)
	logLimit := benchLogLimit(os.Getenv("NIPA_BENCH_LOG_LIMIT"))
	t.Logf("log op: -n %d (0 = full history)", logLimit)
	var workerCounts []int
	for _, f := range strings.Split(envOr("NIPA_BENCH_WORKERS", "8,32"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil && n > 0 {
			workerCounts = append(workerCounts, n)
		}
	}

	ctx := context.Background()
	dbConn, err := eedb.Open(testPGDSN, eedb.PoolConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbConn.Close() })
	require.NoError(t, eedb.MigrateUp(dbConn))
	host, _ := startEnterpriseServerWithUsecases(t, dbConn, newS3ChunkStore(t), mustSnowNode(t, 0), nil)
	treeCache := lastTreeCache
	logTreeCache := func(when string) {
		if treeCache == nil {
			t.Logf("tree cache (%s): disabled", when)
			return
		}
		st := treeCache.Stats()
		line := fmt.Sprintf("tree cache (%s): %d entries, %.1f MiB of %.0f MiB", when, st.Entries, float64(st.Bytes)/(1<<20), float64(st.Budget)/(1<<20))
		for _, k := range st.Kinds {
			line += fmt.Sprintf("; %s: hits %d, misses %d, evictions %d, rejected %d", k.Kind, k.Hits, k.Misses, k.Evictions, k.Rejected)
		}
		t.Log(line)
	}
	c, _ := newEverydayClient(t, ctx, host)

	paths := make([]string, total)
	for i := range paths {
		paths[i] = eeMRPath(i)
	}
	main, err := c.GetBranchByName(ctx, e2eOrgSlug, e2eProjectSlug, "main")
	require.NoError(t, err)
	head := ""
	if main.CommitID != nil {
		head = main.CommitID.Base36()
	} else {
		seed := make(map[string]string, total)
		for i := range paths {
			seed[paths[i]] = fmt.Sprintf("wide tree bench record, unique id=%06d\n", i)
		}
		start := time.Now()
		head = eeMRPush(t, ctx, c, "main", "", "seed", seed, nil)
		t.Logf("initial push of %d files: %s", total, time.Since(start).Round(time.Millisecond))
	}
	countCommits := func() int {
		var n int
		require.NoError(t, dbConn.QueryRowContext(ctx, "SELECT COUNT(*) FROM commits").Scan(&n))
		return n
	}
	have := countCommits()
	if have < history {
		start := time.Now()
		for i := have; i < history; i++ {
			p := paths[(i*104729+1)%total]
			head = eeMRPush(t, ctx, c, "main", head, fmt.Sprintf("history %d", i), map[string]string{p: fmt.Sprintf("history %d\n", i)}, nil)
		}
		t.Logf("history: %d one-file commits on main in %s", history-have, time.Since(start).Round(time.Millisecond))
	}
	tableRows := func() string {
		var commits, trees, contents, changes, locks int64
		_ = dbConn.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM commits), (SELECT COUNT(*) FROM trees), (SELECT COUNT(*) FROM file_contents), (SELECT COUNT(*) FROM commit_path_changes), (SELECT COUNT(*) FROM file_locks)").Scan(&commits, &trees, &contents, &changes, &locks)
		return fmt.Sprintf("commits %d, trees %d, file_contents %d, commit_path_changes %d, file_locks %d", commits, trees, contents, changes, locks)
	}
	t.Logf("%d files; %s", total, tableRows())
	_, _ = dbConn.ExecContext(ctx, "ANALYZE")

	maxWorkers := 0
	for _, n := range workerCounts {
		maxWorkers = max(maxWorkers, n)
	}
	maxWorkers = max(maxWorkers, 1)
	workers := make([]*everydayWorker, maxWorkers)
	var setup sync.WaitGroup
	setupErr := make(chan error, maxWorkers)
	for i := range workers {
		leaf := (i * 37) % (25 * 66)
		w := &everydayWorker{
			id: i, host: host, tmp: t.TempDir(), logLimit: logLimit,
			// One set of branches per history depth, so each starts from
			// the main of that depth.
			branch: fmt.Sprintf("w%02d-h%d", i, history),
			dir:    fmt.Sprintf("d%02d/s%02d", leaf/66, leaf%66),
		}
		w.bin = fmt.Sprintf("%s/w%02d-h%d.psd", w.dir, i, history)
		w.txt = fmt.Sprintf("%s/w%02d-h%d.txt", w.dir, i, history)
		w.c, w.auth = newEverydayClient(t, ctx, host)
		workers[i] = w
		setup.Add(1)
		go func() {
			defer setup.Done()
			setupErr <- w.prepare(ctx, head)
		}()
	}
	setup.Wait()
	close(setupErr)
	for err := range setupErr {
		require.NoError(t, err)
	}

	statsOn := pgStatsAvailable(ctx, dbConn)
	if !statsOn {
		t.Logf("pg_stat_statements is not available: no statement figures")
	}

	// Each operation alone, one worker, to attribute statements to it.
	if isoRuns > 0 {
		w := workers[0]
		t.Logf("--- each operation alone, %d runs ---", isoRuns)
		t.Logf("%-12s %10s %10s %10s %10s", "op", "wall/op", "db ms/op", "stmts/op", "pg cpu/op")
		type iso struct {
			op    string
			top   []pgStatement
			total float64
		}
		var isos []iso
		for _, op := range append(append([]string(nil), everydayOps...), "log -n 50") {
			if op == "unlock" {
				// unlock alone: lock first each time, below.
				continue
			}
			pgStatsReset(ctx, dbConn)
			cpu0 := pgCPU()
			start := time.Now()
			for k := 0; k < isoRuns; k++ {
				if op == "switch" {
					require.NoError(t, w.run(ctx, op))
					w.step++
				}
				require.NoError(t, w.run(ctx, op), op)
				w.step++
			}
			if op == "lock" {
				// Leave it unlocked for the next lock run.
				require.NoError(t, w.run(ctx, "unlock"))
			}
			wall := time.Since(start)
			cpu := pgCPU() - cpu0
			top, totalMS, calls := pgStatsTop(ctx, dbConn)
			n := float64(isoRuns)
			if op == "switch" {
				n *= 2
			}
			t.Logf("%-12s %10s %10.2f %10.1f %10s", op, (wall / time.Duration(n)).Round(10*time.Microsecond), totalMS/n, float64(calls)/n, (cpu / time.Duration(n)).Round(10*time.Microsecond))
			isos = append(isos, iso{op: op, top: top, total: totalMS})
		}
		// unlock with a lock before each run, measured on its own.
		pgStatsReset(ctx, dbConn)
		var unlockWall time.Duration
		for k := 0; k < isoRuns; k++ {
			require.NoError(t, w.run(ctx, "lock"))
			start := time.Now()
			require.NoError(t, w.run(ctx, "unlock"))
			unlockWall += time.Since(start)
		}
		t.Logf("%-12s %10s (lock+unlock db figures below)", "unlock", (unlockWall / time.Duration(isoRuns)).Round(10*time.Microsecond))
		top, totalMS, _ := pgStatsTop(ctx, dbConn)
		isos = append(isos, iso{op: "lock+unlock", top: top, total: totalMS})
		for _, it := range isos {
			n := float64(isoRuns)
			if it.op == "switch" {
				n *= 2
			}
			t.Logf("  %s: top statements (calls/op, ms/op, plan ms/op, rows/op, blks hit/op)", it.op)
			for i, s := range it.top {
				if i >= 8 {
					break
				}
				t.Logf("    %6.1f %8.3f %8.3f %8.1f %9.0f  %s", float64(s.calls)/n, s.totalMS/n, s.planMS/n, float64(s.rows)/n, float64(s.blksHit)/n, shortQuery(s.normalized, 150))
			}
		}
	}

	logTreeCache("after the operations alone")
	for _, n := range workerCounts {
		t.Logf("--- %d workers, %ds, history %d commits; %s ---", n, seconds, countCommits(), tableRows())
		type opStat struct {
			mu    sync.Mutex
			lat   []time.Duration
			errs  int
			first error
		}
		stats := map[string]*opStat{}
		for _, op := range everydayOps {
			stats[op] = &opStat{}
		}
		record := func(op string, d time.Duration, err error) {
			s := stats[op]
			s.mu.Lock()
			defer s.mu.Unlock()
			if err != nil {
				s.errs++
				if s.first == nil {
					s.first = err
				}
				return
			}
			s.lat = append(s.lat, d)
		}
		pgStatsReset(ctx, dbConn)
		var stopProfile func()
		if dir := os.Getenv("NIPA_BENCH_PROFILE"); dir != "" {
			f, err := os.Create(filepath.Join(dir, fmt.Sprintf("everyday_%dw.pprof", n)))
			require.NoError(t, err)
			require.NoError(t, pprof.StartCPUProfile(f))
			stopProfile = func() { pprof.StopCPUProfile(); _ = f.Close() }
		}
		cpu0, pg0 := processCPU(), pgCPU()
		deadline := time.Now().Add(time.Duration(seconds) * time.Second)
		var iterations atomic.Int64
		var wg sync.WaitGroup
		begin := time.Now()
		for _, w := range workers[:n] {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for time.Now().Before(deadline) {
					w.iteration(ctx, record)
					iterations.Add(1)
				}
			}()
		}
		wg.Wait()
		elapsed := time.Since(begin)
		cpu, pgc := processCPU()-cpu0, pgCPU()-pg0
		if stopProfile != nil {
			stopProfile()
		}
		top, totalMS, calls := pgStatsTop(ctx, dbConn)
		pushes := float64(len(stats["push"].lat))
		t.Logf("%d iterations in %s; process CPU (server + client) %.2f cores, postgres CPU %.2f cores; db exec %.0f ms (%.2f cores), %d statements",
			iterations.Load(), elapsed.Round(time.Millisecond), cpu.Seconds()/elapsed.Seconds(), pgc.Seconds()/elapsed.Seconds(), totalMS, totalMS/1000/elapsed.Seconds(), calls)
		if pushes > 0 {
			t.Logf("per push-iteration: db exec %.1f ms, postgres CPU %s, process CPU %s", totalMS/pushes, (pgc / time.Duration(pushes)).Round(10*time.Microsecond), (cpu / time.Duration(pushes)).Round(10*time.Microsecond))
		}
		t.Logf("%-12s %8s %8s %10s %10s %10s %6s", "op", "count", "ops/s", "p50", "p95", "p99", "errs")
		for _, op := range everydayOps {
			s := stats[op]
			sort.Slice(s.lat, func(i, j int) bool { return s.lat[i] < s.lat[j] })
			pct := func(p float64) time.Duration {
				if len(s.lat) == 0 {
					return 0
				}
				return s.lat[min(len(s.lat)-1, int(float64(len(s.lat))*p))].Round(100 * time.Microsecond)
			}
			t.Logf("%-12s %8d %8.1f %10s %10s %10s %6d", op, len(s.lat), float64(len(s.lat))/elapsed.Seconds(), pct(0.5), pct(0.95), pct(0.99), s.errs)
			if s.first != nil {
				t.Logf("  first %s error: %v", op, s.first)
			}
		}
		var planMS float64
		for _, s := range top {
			planMS += s.planMS
		}
		logTreeCache(fmt.Sprintf("after %d workers", n))
		t.Logf("top statements by exec + plan time (share, calls, ms/call, plan ms/call, rows/call, blks hit/call); planning is %.1f%% of the total", 100*planMS/max(totalMS, 1e-9))
		for i, s := range top {
			if i >= 25 {
				break
			}
			t.Logf("  %5.1f%% %8d %8.3f %8.3f %8.1f %8.0f  %s", 100*s.totalMS/totalMS, s.calls, s.meanMS, s.planMS/float64(max(s.calls, 1)), float64(s.rows)/float64(max(s.calls, 1)), float64(s.blksHit)/float64(max(s.calls, 1)), shortQuery(s.normalized, 160))
		}
	}
}

// prepare gives the worker its branch (from main), a binary to lock and a
// text file to push in its directory, and a sparse working copy of the
// directory on the branch.
func (w *everydayWorker) prepare(ctx context.Context, mainHead string) error {
	branch, err := w.c.GetBranchByName(ctx, e2eOrgSlug, e2eProjectSlug, w.branch)
	if err != nil || branch == nil || branch.CommitID == nil {
		if _, err := w.c.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, w.branch, "", mainHead, ""); err != nil {
			return fmt.Errorf("create %s: %w", w.branch, err)
		}
		blob := make([]byte, 4096)
		_, _ = rand.Read(blob)
		if err := pushFilesTo(ctx, w.c, w.branch, mainHead, map[string]string{w.bin: string(blob), w.txt: "start\n"}); err != nil {
			return fmt.Errorf("seed %s: %w", w.branch, err)
		}
	}
	// A previous run may have left the lock behind.
	_ = w.c.UnlockFile(ctx, e2eOrgSlug, e2eProjectSlug, w.bin, "")
	w.work = filepath.Join(w.tmp, "work")
	lr := localrepo.NewLocalRepo()
	defer func() { _ = lr.Close() }()
	if err := clientusecase.NewRepo(w.auth, w.c, lr).Clone(ctx, w.url(), w.host, e2eOrgSlug, e2eProjectSlug, w.branch, []string{w.dir}, w.work); err != nil {
		return fmt.Errorf("clone %s: %w", w.branch, err)
	}
	return nil
}

func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// pushFilesTo is eeMRPush for worker goroutines: it returns the error.
func pushFilesTo(ctx context.Context, c *clientgrpc.Client, branch, base string, files map[string]string) error {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	push := make([]*serverDomain.PushFile, 0, len(paths))
	var chunks []*serverDomain.ChunkData
	for _, path := range paths {
		encoding, encoded, err := chunker.EncodeBytes([]byte(files[path]), path, chunker.IsLockablePath(path), "")
		if err != nil {
			return err
		}
		hashes := make([]serverDomain.Hash, 0, len(encoded))
		for _, e := range encoded {
			hashes = append(hashes, e.Hash)
			chunks = append(chunks, &serverDomain.ChunkData{Hash: e.Hash, Data: e.Data, RawSize: e.RawSize})
		}
		push = append(push, &serverDomain.PushFile{
			Path: path, Mode: 0o644, SizeBytes: int64(len(files[path])), Encoding: encoding,
			FileHash: treehash.FileHash(hashes), ChunkHashes: hashes, IsBinary: chunker.IsLockablePath(path),
		})
	}
	if _, _, err := c.UploadChunks(ctx, clientdomain.ChunkScope{Org: e2eOrgSlug, Project: e2eProjectSlug}, chunks); err != nil {
		return err
	}
	_, err := c.Push(ctx, e2eOrgSlug, e2eProjectSlug, branch, "", "seed "+branch, push, nil, "", base)
	return err
}
