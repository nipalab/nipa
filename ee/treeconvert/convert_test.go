package treeconvert

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	pgxmigrate "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	postgresmigrations "github.com/nipalab/nipa/ee/db/migrations/postgres"
	"github.com/nipalab/nipa/ee/repository/postgres"
	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// oldLayoutVersion is the last migration before the tree tables.
const oldLayoutVersion = TreeListingsVersion - 1

var (
	testDSN     string
	nodeCounter atomic.Int64
)

func TestMain(m *testing.M) {
	if dsn := os.Getenv("NIPA_TEST_POSTGRES_DSN"); dsn != "" {
		testDSN = dsn
		os.Exit(m.Run())
	}
	ctx := context.Background()
	container, err := tcpostgres.Run(ctx, "postgres:17",
		tcpostgres.WithDatabase("nipa"),
		tcpostgres.WithUsername("nipa"),
		tcpostgres.WithPassword("nipa"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start postgres test container:", err)
		os.Exit(1)
	}
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintln(os.Stderr, "postgres connection string:", err)
		_ = testcontainers.TerminateContainer(container)
		os.Exit(1)
	}
	testDSN = dsn
	code := m.Run()
	_ = testcontainers.TerminateContainer(container)
	os.Exit(code)
}

// testDB is a schema of its own at the old tree layout.
type testDB struct {
	db      *sql.DB
	dsn     string
	schema  string
	migrate *migrate.Migrate
}

func withSearchPath(dsn, schema string) string {
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "search_path=" + schema
}

func newOldLayoutDB(t *testing.T) *testDB {
	t.Helper()
	var suffix [4]byte
	_, _ = rand.Read(suffix[:])
	schema := fmt.Sprintf("treeconv_%d_%s", time.Now().UnixNano(), hex.EncodeToString(suffix[:]))
	admin, err := sql.Open("pgx", testDSN)
	require.NoError(t, err)
	_, err = admin.Exec("CREATE SCHEMA " + schema)
	require.NoError(t, err)
	dsn := withSearchPath(testDSN, schema)
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(6)
	driver, err := pgxmigrate.WithInstance(db, &pgxmigrate.Config{SchemaName: schema})
	require.NoError(t, err)
	source, err := iofs.New(postgresmigrations.FS, ".")
	require.NoError(t, err)
	m, err := migrate.NewWithInstance("iofs", source, "postgres", driver)
	require.NoError(t, err)
	require.NoError(t, m.Migrate(oldLayoutVersion))
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		_ = admin.Close()
	})
	return &testDB{db: db, dsn: dsn, schema: schema, migrate: m}
}

// upgrade applies the tree listings migration (schema only).
func (d *testDB) upgrade(t *testing.T) {
	t.Helper()
	require.NoError(t, d.migrate.Migrate(TreeListingsVersion))
}

func (d *testDB) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, d.db.QueryRow(query, args...).Scan(&n))
	return n
}

func (d *testDB) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := d.db.Exec(query, args...)
	require.NoError(t, err)
}

type allowAll struct{}

func (allowAll) HasProjectAccess(context.Context, snow.ID, domain.Permission) bool { return true }
func (allowAll) HasPathAccess(context.Context, snow.ID, string, domain.Permission) bool {
	return true
}
func (allowAll) CompileFilter(context.Context, snow.ID, domain.Permission) (*usecase.PathFilter, error) {
	return usecase.AllowAllFilter(), nil
}
func (allowAll) AdminHasProject(context.Context, snow.ID) bool { return true }

// file is a pushed file: its chunk contents and attributes.
type file struct {
	chunks   []string
	mode     int
	binary   bool
	encoding string
}

func txt(content string) file { return file{chunks: []string{content}} }

// history pushes commits through the push usecase onto a given layout.
type history struct {
	t     *testing.T
	d     *testDB
	push  *usecase.Push
	heads map[string]string
}

func newHistory(t *testing.T, d *testDB, legacy bool) *history {
	node, err := snow.NewNode(nodeCounter.Add(1) % 256)
	require.NoError(t, err)
	var push *usecase.Push
	if legacy {
		push = usecase.NewPush(allowAll{}, newLegacyBranchRepository(d.db), legacyPushRepository{db: d.db}, node)
	} else {
		push = usecase.NewPush(allowAll{}, postgres.NewBranchRepository(d.db), postgres.NewPushRepository(d.db), node)
	}
	return &history{t: t, d: d, push: push, heads: map[string]string{}}
}

// project creates a project with a main branch.
func (h *history) project(id int64, slug string) snow.ID {
	h.d.exec(h.t, `INSERT INTO projects (id, org_id, slug, name) VALUES ($1, 1, $2, $2)`, id, slug)
	h.d.exec(h.t, `INSERT INTO branches (id, project_id, name, key, is_default) VALUES ($1, $1, 'main', 'main', TRUE)`, id)
	return snow.ID(id)
}

func (h *history) commit(project snow.ID, files map[string]file, removed ...string) {
	h.t.Helper()
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: 1, IsSuperAdmin: true})
	var pushed []*domain.PushFile
	for path, f := range files {
		var hashes []domain.Hash
		var size int64
		for _, c := range f.chunks {
			sum := chunker.Sum([]byte(c))
			hashes = append(hashes, sum)
			size += int64(len(c))
			_, err := h.d.db.ExecContext(ctx, `INSERT INTO chunks (project_id, hash, size_bytes) VALUES ($1, $2, $3) ON CONFLICT (project_id, hash) DO NOTHING`,
				project.Int64(), sum.Bytes(), len(c))
			require.NoError(h.t, err)
		}
		mode := f.mode
		if mode == 0 {
			mode = 0o644
		}
		pushed = append(pushed, &domain.PushFile{Path: path, Mode: mode, SizeBytes: size, IsBinary: f.binary,
			Encoding: f.encoding, FileHash: treehash.FileHash(hashes), ChunkHashes: hashes})
	}
	key := project.Base36()
	res, err := h.push.Push(ctx, project, "main", "", fmt.Sprintf("change %d", nodeCounter.Add(1)), pushed, removed, "", h.heads[key])
	require.NoError(h.t, err)
	h.heads[key] = res.CommitID.Base36()
}

// seedOldHistory builds, on the old layout, two projects with history:
// nested and deep directories, kept siblings, modes, binary and encoding
// attributes, one content under two names, an emptied tree, a directory
// whose content project B shares with project A (B's kept rows resolve to
// A's older rows, which differ from B's in what the hash does not cover), a
// dangling reference and a legacy-format (mode-less) tree hash.
func seedOldHistory(t *testing.T, d *testDB) (a, b snow.ID) {
	t.Helper()
	h := newHistory(t, d, true)
	a = h.project(101, "game-a")
	b = h.project(102, "game-b")

	h.commit(a, map[string]file{
		"README.md":                 txt("readme"),
		"bin/run.sh":                {chunks: []string{"#!/bin/sh"}, mode: 0o755},
		"assets/tex/hero.png":       {chunks: []string{"hero 0", "hero 1", "hero 0"}, binary: true},
		"assets/tex/hero-copy.png":  {chunks: []string{"hero 0", "hero 1", "hero 0"}, binary: true},
		"assets/data/level.json":    {chunks: []string{"level"}, encoding: "zstd"},
		"shared/lib/util.go":        txt("util"),
		"deep/a/b/c/d/e/f/g/h/i.go": txt("deep"),
		"empty.txt":                 {},
	})
	h.commit(a, map[string]file{"assets/data/level.json": {chunks: []string{"level 2"}, encoding: "zstd"}})
	h.commit(a, map[string]file{"src/main.go": txt("main")}, "README.md")
	h.commit(a, map[string]file{"deep/a/b/c/d/e/f/g/h/j.go": txt("deep 2")})

	// B holds a shared/ identical to A's (same names, modes and file hashes)
	// but stores other uncovered attributes: B's reads resolve to A's rows.
	h.commit(b, map[string]file{
		"shared/lib/util.go": {chunks: []string{"util"}, mode: 0, binary: true, encoding: "zstd"},
		"other.txt":          txt("b only"),
	})
	h.commit(b, map[string]file{"other.txt": txt("b changed")})
	// Then B removes everything: an empty root.
	h.commit(b, nil, "shared/lib/util.go", "other.txt")
	h.commit(b, map[string]file{"back.txt": txt("back")})

	// A commit of A whose root keeps a directory whose hash no content node
	// carries (a dangling reference read as an empty directory) and a
	// directory holding an executable whose stored hash is legacy (mode-less):
	// raw rows, as an older server could have left them.
	ctx := context.Background()
	exe := chunker.Sum([]byte("tool"))
	_, err := d.db.ExecContext(ctx, `INSERT INTO chunks (project_id, hash, size_bytes) VALUES ($1, $2, 4) ON CONFLICT DO NOTHING`, a.Int64(), exe.Bytes())
	require.NoError(t, err)
	fileHash := treehash.FileHash([]domain.Hash{exe})
	legacyHash := treehash.TreeHash([]treehash.FileEntry{{Name: "tool", Mode: 0o644, Hash: fileHash}}, nil)
	require.NotEqual(t, legacyHash, treehash.TreeHash([]treehash.FileEntry{{Name: "tool", Mode: 0o755, Hash: fileHash}}, nil))
	var root, tools, fileID, commitParent int64
	require.NoError(t, d.db.QueryRow(`INSERT INTO tree_nodes (hash, name, mode) VALUES ($1, 'root', 292) RETURNING id`, domain.Hash{0xaa}.Bytes()).Scan(&root))
	require.NoError(t, d.db.QueryRow(`INSERT INTO tree_nodes (hash, name, mode, parent_tree_id) VALUES ($1, 'tools', 292, $2) RETURNING id`, legacyHash.Bytes(), root).Scan(&tools))
	require.NoError(t, d.db.QueryRow(`INSERT INTO files (name, mode, tree_id, hash, size_bytes) VALUES ('tool', 493, $1, $2, 4) RETURNING id`, tools, fileHash.Bytes()).Scan(&fileID))
	_, err = d.db.Exec(`INSERT INTO file_chunks (file_id, chunk_id, chunk_index) SELECT $1, id, 0 FROM chunks WHERE project_id = $2 AND hash = $3`, fileID, a.Int64(), exe.Bytes())
	require.NoError(t, err)
	_, err = d.db.Exec(`INSERT INTO tree_nodes (hash, name, mode, parent_tree_id) VALUES ($1, 'ghost', 292, $2)`, domain.Hash{0xbb}.Bytes(), root)
	require.NoError(t, err)
	require.NoError(t, d.db.QueryRow(`SELECT commit_id FROM branches WHERE id = $1`, a.Int64()).Scan(&commitParent))
	_, err = d.db.Exec(`INSERT INTO commits (id, hash, project_id, tree_id, parent_1_id, user_id, message) VALUES (999001, $1, $2, $3, $4, 1, 'raw')`,
		domain.Hash{0xcc}.Bytes(), a.Int64(), root, commitParent)
	require.NoError(t, err)
	_, err = d.db.Exec(`UPDATE branches SET commit_id = 999001 WHERE id = $1`, a.Int64())
	require.NoError(t, err)
	return a, b
}

func convert(t *testing.T, d *testDB, opts Options) error {
	t.Helper()
	return Convert(context.Background(), d.db, opts)
}

func requireVerified(t *testing.T, d *testDB) VerifyReport {
	t.Helper()
	report, err := Verify(context.Background(), d.db)
	require.NoError(t, err)
	require.True(t, report.OK(), "mismatches: %v", report.Details)
	return report
}

// treeState is what the conversion stored, to compare runs.
func treeState(t *testing.T, d *testDB) [4]int {
	return [4]int{
		d.count(t, `SELECT count(*) FROM trees`),
		d.count(t, `SELECT count(*) FROM file_contents`),
		d.count(t, `SELECT count(*) FROM content_chunks`),
		d.count(t, `SELECT count(*) FROM tree_conversion_projects`),
	}
}

func TestConvert_ReproducesTheOldReads(t *testing.T) {
	d := newOldLayoutDB(t)
	a, b := seedOldHistory(t, d)
	oldNodes := d.count(t, `SELECT count(*) FROM tree_nodes`)
	d.upgrade(t)
	done, err := Done(context.Background(), d.db)
	require.NoError(t, err)
	require.False(t, done, "a database with commits waits for the conversion")

	require.NoError(t, convert(t, d, Options{}))
	done, err = Done(context.Background(), d.db)
	require.NoError(t, err)
	require.True(t, done)

	report := requireVerified(t, d)
	require.Equal(t, 3, report.Projects, "the default project and both games")
	require.Equal(t, 9, report.Commits)
	require.Positive(t, report.Files)
	// The raw root (a made-up hash), its legacy-format tools/ and its
	// dangling ghost/ (now the empty tree).
	require.Equal(t, 3, report.Rehashed)
	require.Equal(t, oldNodes, d.count(t, `SELECT count(*) FROM tree_nodes`), "the conversion leaves the old tables as they were")

	// Every commit points at a tree of its own project, under the foreign key.
	require.Zero(t, d.count(t, `SELECT count(*) FROM commits c JOIN trees t ON t.id = c.tree_id WHERE t.project_id <> c.project_id`))
	require.Zero(t, d.count(t, `SELECT count(*) FROM commits c WHERE NOT EXISTS (SELECT 1 FROM trees t WHERE t.id = c.tree_id)`))
	_, err = d.db.Exec(`UPDATE commits SET tree_id = -1 WHERE id = 999001`)
	require.ErrorContains(t, err, "commits_tree_id_fkey")
	// Every content lists chunk rows of its own project.
	require.Zero(t, d.count(t, `SELECT count(*) FROM content_chunks cc JOIN file_contents f ON f.id = cc.content_id
		JOIN chunks c ON c.id = cc.chunk_id WHERE c.project_id <> f.project_id`))

	ctx := context.Background()
	repo := postgres.NewBranchRepository(d.db)
	commitTree := func(project snow.ID) int64 {
		var tree int64
		require.NoError(t, d.db.QueryRow(`SELECT c.tree_id FROM branches br JOIN commits c ON c.id = br.commit_id WHERE br.id = $1`, project.Int64()).Scan(&tree))
		return tree
	}
	// B's shared/ reads A's attributes, as before, but is B's own row.
	var bShared int64
	require.NoError(t, d.db.QueryRow(`SELECT c.tree_id FROM commits c WHERE c.project_id = $1 ORDER BY c.id LIMIT 1`, b.Int64()).Scan(&bShared))
	shared, err := repo.GetTreeChildByName(ctx, bShared, "shared")
	require.NoError(t, err)
	lib, err := repo.GetTreeChildByName(ctx, shared.ID, "lib")
	require.NoError(t, err)
	files, err := repo.ListFilesByTree(ctx, lib.ID)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.False(t, files[0].IsBinary, "A's attributes, as the old reads returned them")
	require.Equal(t, "raw", files[0].Encoding)
	require.Equal(t, b.Int64(), int64(d.count(t, `SELECT project_id FROM trees WHERE id = $1`, lib.ID)))

	// B's emptied commit has the project's empty tree as its root.
	require.Equal(t, 1, d.count(t, `SELECT count(*) FROM trees WHERE project_id = $1 AND hash = $2`, b.Int64(), treestore.EmptyTreeHash.Bytes()))
	// A's raw commit: the dangling ghost/ reads as an empty directory, tools/
	// carries its recomputed hash.
	ghost, err := repo.GetTreeChildByName(ctx, commitTree(a), "ghost")
	require.NoError(t, err)
	require.Equal(t, treestore.EmptyTreeHash, ghost.Hash)
	tools, err := repo.GetTreeChildByName(ctx, commitTree(a), "tools")
	require.NoError(t, err)
	exe := treehash.FileHash([]domain.Hash{chunker.Sum([]byte("tool"))})
	require.Equal(t, treehash.TreeHash([]treehash.FileEntry{{Name: "tool", Mode: 0o755, Hash: exe}}, nil), tools.Hash)

	// A push after the conversion builds on the converted trees.
	h := newHistory(t, d, false)
	head, err := repo.GetCommit(ctx, snow.ID(999001))
	require.NoError(t, err)
	h.heads[a.Base36()] = head.ID.Base36()
	h.commit(a, map[string]file{"deep/a/b/c/d/e/f/g/h/k.go": txt("deep 3")})
	newRoot := commitTree(a)
	deep, err := repo.GetTreeChildByName(ctx, newRoot, "deep")
	require.NoError(t, err)
	require.NotEqual(t, ghost.ID, deep.ID)
	keptTools, err := repo.GetTreeChildByName(ctx, newRoot, "tools")
	require.NoError(t, err)
	require.Equal(t, tools.ID, keptTools.ID, "the kept tools/ is the converted row")
	_, err = repo.GetTreeChildByName(ctx, newRoot, "ghost")
	require.True(t, domain.IsErrorNotFound(err), "a push keeps no empty directory, as before")

	// A second run is a no-op.
	before := treeState(t, d)
	require.NoError(t, convert(t, d, Options{}))
	require.Equal(t, before, treeState(t, d))
	requireVerified(t, d)
}

// TestConvert_ResumesAfterACrash interrupts the conversion after a batch
// (before its project is marked) and again between projects; the next run
// finishes with exactly what an uninterrupted run stores.
func TestConvert_ResumesAfterACrash(t *testing.T) {
	reference := newOldLayoutDB(t)
	seedOldHistory(t, reference)
	reference.upgrade(t)
	require.NoError(t, convert(t, reference, Options{DirBatch: 2}))
	want := treeState(t, reference)

	d := newOldLayoutDB(t)
	_, b := seedOldHistory(t, d)
	d.upgrade(t)
	crash := errors.New("simulated crash")
	err := convert(t, d, Options{DirBatch: 2, afterBatch: func(projectID int64, batch int) error {
		if batch == 3 {
			return crash
		}
		return nil
	}})
	require.ErrorIs(t, err, crash)
	require.Positive(t, d.count(t, `SELECT count(*) FROM trees`), "batches before the crash are stored")
	require.Zero(t, d.count(t, `SELECT count(*) FROM tree_conversion_projects WHERE project_id <> 1`), "no game is marked")
	require.Zero(t, d.count(t, `SELECT count(*) FROM tree_conversion_commits`))
	done, err := Done(context.Background(), d.db)
	require.NoError(t, err)
	require.False(t, done)

	err = convert(t, d, Options{DirBatch: 2, afterBatch: func(projectID int64, batch int) error {
		if projectID == b.Int64() {
			return crash
		}
		return nil
	}})
	require.ErrorIs(t, err, crash)
	require.Equal(t, 2, d.count(t, `SELECT count(*) FROM tree_conversion_projects`), "the default project and A are converted")

	require.NoError(t, convert(t, d, Options{DirBatch: 2}))
	require.Equal(t, want, treeState(t, d))
	requireVerified(t, d)
}

// TestConvert_ConcurrentConverters: instances starting together convert once.
func TestConvert_ConcurrentConverters(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	d.upgrade(t)
	const instances = 3
	var wg sync.WaitGroup
	errs := make([]error, instances)
	for i := 0; i < instances; i++ {
		db, err := sql.Open("pgx", d.dsn)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = Convert(context.Background(), db, Options{DirBatch: 3})
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	requireVerified(t, d)
	require.Equal(t, 3, d.count(t, `SELECT count(*) FROM tree_conversion_projects`))
	require.Equal(t, d.count(t, `SELECT count(*) FROM commits`), d.count(t, `SELECT count(*) FROM tree_conversion_commits`))
}

// TestConvert_RefusesAChunkTheProjectDoesNotHold: a file whose chunk only
// another project holds cannot be stored under its project.
func TestConvert_RefusesAChunkTheProjectDoesNotHold(t *testing.T) {
	d := newOldLayoutDB(t)
	a, _ := seedOldHistory(t, d)
	h := newHistory(t, d, true)
	c := h.project(103, "game-c")
	h.commit(c, map[string]file{"x.txt": txt("c only")})
	d.exec(t, `UPDATE chunks SET project_id = $1 WHERE project_id = $2 AND hash = $3`, a.Int64(), c.Int64(), chunker.Sum([]byte("c only")).Bytes())
	d.upgrade(t)
	err := convert(t, d, Options{})
	require.ErrorContains(t, err, "project 103")
	require.ErrorContains(t, err, chunker.Sum([]byte("c only")).String())
	done, err := Done(context.Background(), d.db)
	require.NoError(t, err)
	require.False(t, done)
}

// TestConvert_NewDatabaseNeedsNothing: without commits the migration itself
// finishes the conversion.
func TestConvert_NewDatabaseNeedsNothing(t *testing.T) {
	d := newOldLayoutDB(t)
	d.upgrade(t)
	done, err := Done(context.Background(), d.db)
	require.NoError(t, err)
	require.True(t, done)
	require.NoError(t, convert(t, d, Options{}))
	require.Zero(t, d.count(t, `SELECT count(*) FROM tree_conversion_projects`))
	_, err = d.db.Exec(`INSERT INTO commits (id, hash, project_id, tree_id, user_id, message) VALUES (1, '\x01', 1, 12345, 1, 'x')`)
	require.ErrorContains(t, err, "commits_tree_id_fkey")
}

// TestMigrateDown_RestoresTheOldRoots: the down migration moves converted
// commits back onto their tree_nodes roots, and refuses once a commit exists
// only on the new tables.
func TestMigrateDown_RestoresTheOldRoots(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	before := d.count(t, `SELECT sum(tree_id) FROM commits`)
	d.upgrade(t)
	require.NoError(t, convert(t, d, Options{}))
	require.NotEqual(t, before, d.count(t, `SELECT sum(tree_id) FROM commits`))
	require.NoError(t, d.migrate.Migrate(oldLayoutVersion))
	require.Equal(t, before, d.count(t, `SELECT sum(tree_id) FROM commits`))
	_, err := d.db.Exec(`UPDATE commits SET tree_id = -1 WHERE id = 999001`)
	require.ErrorContains(t, err, "commits_tree_id_fkey", "the old foreign key is back")

	d.upgrade(t)
	require.NoError(t, convert(t, d, Options{}))
	h := newHistory(t, d, false)
	var head int64
	require.NoError(t, d.db.QueryRow(`SELECT commit_id FROM branches WHERE id = 102`).Scan(&head))
	h.heads[snow.ID(102).Base36()] = snow.ID(head).Base36()
	h.commit(snow.ID(102), map[string]file{"new.txt": txt("new")})
	err = d.migrate.Migrate(oldLayoutVersion)
	require.ErrorContains(t, err, "cannot be moved back")
}

// TestVerify_ReportsDifferences: the verifier notices a listing that does not
// match the old rows.
func TestVerify_ReportsDifferences(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	d.upgrade(t)
	require.NoError(t, convert(t, d, Options{}))
	d.exec(t, `UPDATE files SET size_bytes = size_bytes + 1, encoding = 'other' WHERE name = 'util.go'`)
	d.exec(t, `UPDATE files SET name = 'renamed.go' WHERE name = 'main.go'`)
	d.exec(t, `UPDATE tree_nodes SET mode = 511 WHERE name = 'lib'`)
	report, err := Verify(context.Background(), d.db)
	require.NoError(t, err)
	require.False(t, report.OK())
	joined := strings.Join(report.Details, "\n")
	require.Contains(t, joined, "size")
	require.Contains(t, joined, "renamed.go: file is gone")
	require.Contains(t, joined, "mode 777 before")

	d.exec(t, `UPDATE trees SET hash = '\x00' WHERE id = (SELECT tree_id FROM commits WHERE id = 999001)`)
	report, err = Verify(context.Background(), d.db, 101)
	require.NoError(t, err)
	require.Contains(t, strings.Join(report.Details, "\n"), "lists content hashing to")
}
