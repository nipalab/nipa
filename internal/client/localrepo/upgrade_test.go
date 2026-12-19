package localrepo

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// v0Hash is a chunk hash for the version 0 fixtures.
func v0Hash(a, b byte) serverDomain.Hash { return serverDomain.Hash{a, b, 0xc0} }

// writeV0Database creates the .nipa folder of target with a database in the
// pre-versioning schema (upgrades/v0.sql, a verbatim copy of what every nipa
// before versioning created) holding files rows of every shape plus rows in
// every other table, and returns the dump of its content.
func writeV0Database(t *testing.T, target string, extraFiles int) map[string][]string {
	t.Helper()
	dir := filepath.Join(target, ConfigDir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ObjectsDir), 0o755))
	db, err := sql.Open("sqlite", filepath.Join(dir, DBFile)+"?_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	_, err = db.Exec(schemaV0SQL)
	require.NoError(t, err)

	tx, err := db.Begin()
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		_, err := tx.Exec(q, args...)
		require.NoError(t, err, q)
	}
	for _, n := range [][2]string{{"", ""}, {"/a", ""}, {"/a/b", "/a"}, {"/big", ""}} {
		exec(`INSERT INTO tree_nodes (path, parent_path, hash, mode) VALUES (?, ?, ?, 0)`, n[0], n[1], []byte("h"+n[0]))
	}
	file := func(path, tree string, hashes ...serverDomain.Hash) {
		exec(`INSERT INTO files (path, tree_path, hash, size_bytes, mode, is_binary, encoding, chunks) VALUES (?, ?, ?, ?, 1, 0, 'zstd', ?)`,
			path, tree, []byte("f"+path), int64(len(hashes)*10), encodeChunkHashes(hashes))
	}
	file("/top.txt", "", v0Hash(1, 1), v0Hash(1, 2))
	file("/a/same.txt", "/a", v0Hash(1, 1), v0Hash(1, 2))
	file("/a/twice.txt", "/a", v0Hash(2, 1), v0Hash(2, 1), v0Hash(2, 2))
	file("/a/empty.txt", "/a")
	file("/a/b/deep.bin", "/a/b", v0Hash(3, 1))
	for i := 0; i < extraFiles; i++ {
		file(fmt.Sprintf("/big/f%06d.dat", i), "/big", v0Hash(byte(i), byte(i>>8)), v0Hash(4, byte(i%7)))
	}
	exec(`INSERT INTO meta (key, value) VALUES ('tree_hash', 'abc'), ('commit_id', 'c1')`)
	exec(`INSERT INTO stat_cache (path, size_bytes, mtime_ns, mode, hash, cached_at) VALUES ('top.txt', 20, 5, 420, X'01', 9)`)
	exec(`INSERT INTO staged_files (path, staged_at) VALUES ('top.txt', '2026-01-01 00:00:00')`)
	exec(`INSERT INTO pinned_paths (path, pinned_at) VALUES ('a', 7)`)
	require.NoError(t, tx.Commit())
	return dumpTables(t, db)
}

// dumpTables is every row of the tables both versions have, as text, the
// files rows without their id.
func dumpTables(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	queries := map[string]string{
		"tree_nodes":   `SELECT path || '|' || parent_path || '|' || hex(hash) || '|' || mode FROM tree_nodes ORDER BY path`,
		"files":        `SELECT path || '|' || tree_path || '|' || hex(hash) || '|' || size_bytes || '|' || mode || '|' || is_binary || '|' || encoding || '|' || hex(chunks) FROM files ORDER BY path`,
		"meta":         `SELECT key || '=' || value FROM meta ORDER BY key`,
		"stat_cache":   `SELECT path || '|' || size_bytes || '|' || mtime_ns || '|' || mode || '|' || hex(hash) || '|' || cached_at FROM stat_cache ORDER BY path`,
		"staged_files": `SELECT path || '|' || staged_at FROM staged_files ORDER BY path`,
		"pinned_paths": `SELECT path || '|' || pinned_at FROM pinned_paths ORDER BY path`,
	}
	out := map[string][]string{}
	for table, q := range queries {
		rows, err := db.Query(q)
		require.NoError(t, err, q)
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			out[table] = append(out[table], line)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
	return out
}

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	require.NoError(t, db.QueryRow("PRAGMA user_version").Scan(&v))
	return v
}

// schemaObjects is the schema of the database as sqlite_master holds it.
func schemaObjects(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master ORDER BY type, name`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var typ, name, table, text string
		require.NoError(t, rows.Scan(&typ, &name, &table, &text))
		out = append(out, strings.Join([]string{typ, name, table, text}, "\x00"))
	}
	require.NoError(t, rows.Err())
	return out
}

// captureNotices records the upgrade notices until the test ends.
func captureNotices(t *testing.T) func() []string {
	t.Helper()
	var (
		mu  sync.Mutex
		got []string
	)
	SetUpgradeNotice(func(message string) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, message)
	})
	t.Cleanup(func() { SetUpgradeNotice(nil) })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

func countUpgrades(notices []string) int {
	n := 0
	for _, m := range notices {
		if strings.HasPrefix(m, "Upgrading local repository format") {
			n++
		}
	}
	return n
}

func TestUpgrade_V0DatabaseIsUpgradedInPlace(t *testing.T) {
	notices := captureNotices(t)
	target := t.TempDir()
	before := writeV0Database(t, target, 50)

	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.Equal(t, schemaVersion, userVersion(t, lr.db))
	require.Equal(t, before, dumpTables(t, lr.db), "every row survives")
	requireChunkIndexConsistent(t, lr)
	require.Equal(t, []string{
		"Upgrading local repository format to version 1 (chunk-to-file index)...",
		"Upgrading local repository format to version 2 (working root)...",
	}, notices())

	// The data reads as before through the usual API.
	users, err := lr.FilesWithChunk(v0Hash(1, 2))
	require.NoError(t, err)
	require.Len(t, users, 2)
	require.Equal(t, "a/same.txt", users[0].Path)
	require.Equal(t, "top.txt", users[1].Path)
	users, err = lr.FilesWithChunk(v0Hash(2, 1))
	require.NoError(t, err)
	require.Len(t, users, 1, "a file listing a chunk twice appears once")
	pins, err := lr.ListPins()
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, pins)

	// Re-opening is a no-op.
	require.NoError(t, lr.Close())
	require.NoError(t, lr.Init(target))
	require.Equal(t, schemaVersion, userVersion(t, lr.db))
	require.Equal(t, before, dumpTables(t, lr.db))
	requireChunkIndexConsistent(t, lr)
	require.Len(t, notices(), len(upgradeSteps), "nothing to upgrade on the second open")

	// Writes after the upgrade keep the index.
	require.NoError(t, lr.SaveTree(manifestTree(map[string]pushSpec{"x.txt": spec(5), "y/z.txt": spec(6)})))
	requireChunkIndexConsistent(t, lr)
}

func TestUpgrade_FreshSchemaEqualsUpgradedSchema(t *testing.T) {
	captureNotices(t)
	fresh := NewLocalRepo()
	require.NoError(t, fresh.Init(t.TempDir()))
	t.Cleanup(func() { _ = fresh.Close() })
	require.Equal(t, schemaVersion, userVersion(t, fresh.db))

	target := t.TempDir()
	writeV0Database(t, target, 0)
	upgraded := NewLocalRepo()
	require.NoError(t, upgraded.Init(target))
	t.Cleanup(func() { _ = upgraded.Close() })

	require.Equal(t, schemaObjects(t, fresh.db), schemaObjects(t, upgraded.db))
	require.Len(t, upgradeSteps, schemaVersion, "one step per version")
}

func TestUpgrade_RefusesANewerDatabase(t *testing.T) {
	target := t.TempDir()
	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	_, err := lr.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion+1))
	require.NoError(t, err)
	require.NoError(t, lr.Close())

	err = lr.Init(target)
	var userErr *domain.Error
	require.ErrorAs(t, err, &userErr)
	require.Equal(t, 400, userErr.Code)
	require.Contains(t, userErr.Message, fmt.Sprintf("format version %d", schemaVersion+1))
	require.Contains(t, userErr.Action, "upgrade nipa")
	require.Nil(t, lr.db, "a database it does not understand is never opened")

	// The runner refuses it too when it finds the newer version only inside
	// its transaction.
	db, err := openDB(filepath.Join(target, ConfigDir, DBFile))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	require.ErrorAs(t, advanceSchema(context.Background(), db), &userErr)
}

func TestUpgrade_EmptyDatabaseAtTheCurrentVersionIsCreated(t *testing.T) {
	target := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(target, ConfigDir), 0o755))
	db, err := openDB(filepath.Join(target, ConfigDir, DBFile))
	require.NoError(t, err)
	_, err = db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
	require.NoError(t, err)
	require.NoError(t, db.Close())

	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.NoError(t, lr.SaveTree(manifestTree(map[string]pushSpec{"x.txt": spec(5)})))
	requireChunkIndexConsistent(t, lr)
}

func TestUpgrade_FailedStepLeavesTheOldVersion(t *testing.T) {
	notices := captureNotices(t)
	target := t.TempDir()
	before := writeV0Database(t, target, 10)
	real := upgradeSteps[0].run
	upgradeSteps[0].run = func(ctx context.Context, conn *sql.Conn) error {
		require.NoError(t, real(ctx, conn))
		return errors.New("disk on fire")
	}
	lr := NewLocalRepo()
	err := lr.Init(target)
	upgradeSteps[0].run = real
	require.ErrorContains(t, err, "disk on fire")
	require.ErrorContains(t, err, "upgrade local repository to version 1")
	require.Nil(t, lr.db)

	db, err := openDB(filepath.Join(target, ConfigDir, DBFile))
	require.NoError(t, err)
	require.Equal(t, 0, userVersion(t, db))
	require.Equal(t, before, dumpTables(t, db))
	var indexTables int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('file_chunks', 'files_v0')`).Scan(&indexTables))
	require.Zero(t, indexTables, "the half-done step was rolled back")
	require.NoError(t, db.Close())

	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.Equal(t, schemaVersion, userVersion(t, lr.db))
	require.Equal(t, before, dumpTables(t, lr.db))
	requireChunkIndexConsistent(t, lr)
	require.Equal(t, 1+len(upgradeSteps), countUpgrades(notices()), "the failed step, then every step")
}

// Several handles of one process open the same old database at once: every
// open succeeds and exactly one of them upgrades.
func TestUpgrade_ConcurrentOpensUpgradeOnce(t *testing.T) {
	notices := captureNotices(t)
	target := t.TempDir()
	before := writeV0Database(t, target, 2000)

	const opens = 8
	var (
		wg    sync.WaitGroup
		ready sync.WaitGroup
		start = make(chan struct{})
		errs  = make([]error, opens)
		repos = make([]*LocalRepo, opens)
	)
	ready.Add(opens)
	for i := 0; i < opens; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			repos[i] = NewLocalRepo()
			ready.Done()
			<-start
			errs[i] = repos[i].Init(target)
		}(i)
	}
	ready.Wait()
	close(start)
	wg.Wait()
	for i := range repos {
		require.NoError(t, errs[i])
		require.Equal(t, schemaVersion, userVersion(t, repos[i].db))
		t.Cleanup(func() { _ = repos[i].Close() })
	}
	require.Equal(t, len(upgradeSteps), countUpgrades(notices()), "each step once")
	require.Equal(t, before, dumpTables(t, repos[0].db))
	requireChunkIndexConsistent(t, repos[0])
}

// A process waiting for the write lock past the busy timeout says so once,
// keeps waiting and then finds the upgrade done.
func TestUpgrade_WaitsForAnotherWriter(t *testing.T) {
	notices := captureNotices(t)
	prev := busyTimeoutMS
	busyTimeoutMS = 20
	t.Cleanup(func() { busyTimeoutMS = prev })
	target := t.TempDir()
	writeV0Database(t, target, 0)

	holder, err := openDB(filepath.Join(target, ConfigDir, DBFile))
	require.NoError(t, err)
	defer func() { _ = holder.Close() }()
	conn, err := holder.Conn(context.Background())
	require.NoError(t, err)
	_, err = conn.ExecContext(context.Background(), "BEGIN IMMEDIATE")
	require.NoError(t, err)
	var released atomic.Bool
	go func() {
		time.Sleep(300 * time.Millisecond)
		released.Store(true)
		_, _ = conn.ExecContext(context.Background(), "COMMIT")
		_ = conn.Close()
	}()

	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.True(t, released.Load())
	require.Equal(t, schemaVersion, userVersion(t, lr.db))
	got := notices()
	require.Equal(t, "Waiting for another nipa process to finish upgrading the local repository...", got[0])
	require.Equal(t, len(upgradeSteps), countUpgrades(got))
}

func TestUpgrade_NoticeDefaultsToTheLog(t *testing.T) {
	SetUpgradeNotice(nil)
	notify("logged, not printed") // must not panic without a hook
	var got string
	SetUpgradeNotice(func(m string) { got = m })
	notify("hello")
	SetUpgradeNotice(nil)
	require.Equal(t, "hello", got)
}

func TestUpgrade_ReportsUnreadableState(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	require.Error(t, ensureSchema(context.Background(), db))
	require.Error(t, advanceSchema(context.Background(), db))
	require.False(t, isBusy(errors.New("plain")))
}

// The helper process of TestUpgrade_SeparateProcesses: it opens the clone
// named by NIPA_UPGRADE_HELPER and prints the notices it got.
func TestUpgradeHelperProcess(t *testing.T) {
	target := os.Getenv("NIPA_UPGRADE_HELPER")
	if target == "" {
		t.Skip("helper process only")
	}
	SetUpgradeNotice(func(m string) { fmt.Println("notice:", m) })
	if os.Getenv("NIPA_UPGRADE_CRASH") != "" {
		real := upgradeSteps[0].run
		upgradeSteps[0].run = func(ctx context.Context, conn *sql.Conn) error {
			if err := real(ctx, conn); err != nil {
				return err
			}
			fmt.Println("crashing mid-upgrade")
			os.Exit(3)
			return nil
		}
	}
	lr := NewLocalRepo()
	if err := lr.Init(target); err != nil {
		fmt.Println("error:", err)
		os.Exit(2)
	}
	fmt.Println("opened version", userVersion(t, lr.db))
	_ = lr.Close()
}

func helperProcess(t *testing.T, target string, env ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestUpgradeHelperProcess$", "-test.count=1")
	cmd.Env = append(append(os.Environ(), "NIPA_UPGRADE_HELPER="+target), env...)
	return cmd
}

// Separate processes (a CLI command, the daemon, an editor plugin) opening
// the same old clone at once: all of them open it, one upgrades.
func TestUpgrade_SeparateProcesses(t *testing.T) {
	target := t.TempDir()
	before := writeV0Database(t, target, 20000)

	const procs = 4
	outs := make([]bytes.Buffer, procs)
	cmds := make([]*exec.Cmd, procs)
	for i := range cmds {
		cmds[i] = helperProcess(t, target)
		cmds[i].Stdout = &outs[i]
		cmds[i].Stderr = &outs[i]
	}
	for _, c := range cmds {
		require.NoError(t, c.Start())
	}
	upgrades := 0
	for i, c := range cmds {
		require.NoError(t, c.Wait(), outs[i].String())
		require.Contains(t, outs[i].String(), fmt.Sprintf("opened version %d", schemaVersion))
		upgrades += strings.Count(outs[i].String(), "notice: Upgrading local repository format")
	}
	require.Equal(t, len(upgradeSteps), upgrades, "each step once, by whichever process got there first")

	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.Equal(t, before, dumpTables(t, lr.db))
	requireChunkIndexConsistent(t, lr)
}

// A process killed in the middle of the upgrade transaction leaves the old
// version; the next open upgrades.
func TestUpgrade_CrashMidUpgradeKeepsTheOldVersion(t *testing.T) {
	target := t.TempDir()
	before := writeV0Database(t, target, 500)

	var out bytes.Buffer
	cmd := helperProcess(t, target, "NIPA_UPGRADE_CRASH=1")
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr, out.String())
	require.Equal(t, 3, exitErr.ExitCode(), out.String())
	require.Contains(t, out.String(), "crashing mid-upgrade")

	db, err := openDB(filepath.Join(target, ConfigDir, DBFile))
	require.NoError(t, err)
	require.Equal(t, 0, userVersion(t, db))
	require.Equal(t, before, dumpTables(t, db))
	require.NoError(t, db.Close())

	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.Equal(t, schemaVersion, userVersion(t, lr.db))
	require.Equal(t, before, dumpTables(t, lr.db))
	requireChunkIndexConsistent(t, lr)
}

// The bulk fill of the upgrade and the triggers index the same rows: delete
// every files row (the delete trigger empties the index) and insert them back
// with their ids (the insert trigger rebuilds it).
func TestUpgrade_BulkFillEqualsTheTriggers(t *testing.T) {
	captureNotices(t)
	target := t.TempDir()
	writeV0Database(t, target, 300)
	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	keys := func() []string {
		rows, err := lr.db.Query(`SELECT hex(chunk_key) || ':' || file_id || ':' || chunk_pos FROM file_chunks ORDER BY 1`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			out = append(out, s)
		}
		return out
	}
	filled := keys()
	require.NotEmpty(t, filled)
	ctx := context.Background()
	conn, err := lr.db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	for _, q := range []string{
		`CREATE TEMP TABLE saved AS SELECT * FROM files`,
		`DELETE FROM files WHERE id > 0`,
	} {
		_, err := conn.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	require.Empty(t, keys())
	_, err = conn.ExecContext(ctx, `INSERT INTO files SELECT * FROM saved`)
	require.NoError(t, err)
	require.Equal(t, filled, keys())
}
