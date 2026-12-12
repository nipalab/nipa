package treeconvert_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	database "github.com/nipalab/nipa/db"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treeconvert"
	"github.com/nipalab/nipa/internal/usecase"
)

// The upgrade across the tree redesign on sqlite (sqlite.MigrateUp, which
// nipad and cmd/migrate run): every starting point and every interruption
// ends in the same final schema, and the old tables are dropped only after a
// clean verifier pass.

func quietOptions() treeconvert.Options {
	return treeconvert.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func migrateUp(t *testing.T, d *oldLayoutDB, opts treeconvert.Options) error {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = quietOptions().Logger
	}
	return sqlite.MigrateUp(context.Background(), d.db, opts)
}

func schemaVersion(t *testing.T, d *oldLayoutDB) (uint, bool) {
	t.Helper()
	v, dirty, err := database.SchemaVersion(d.db)
	require.NoError(t, err)
	return v, dirty
}

// oldTablesLeft counts the dropped tables still present.
func oldTablesLeft(t *testing.T, d *oldLayoutDB) int {
	t.Helper()
	n := 0
	for _, name := range database.DroppedTreeTables {
		n += d.count(t, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name)
	}
	return n
}

// requireFinalSchema checks the database is at the newest version, clean,
// without any dropped table, with commits.tree_id referencing trees.
func requireFinalSchema(t *testing.T, d *oldLayoutDB) {
	t.Helper()
	m, err := database.NewMigrator(d.db)
	require.NoError(t, err)
	require.ErrorContains(t, m.Up(), "no change", "nothing is pending")
	v, dirty := schemaVersion(t, d)
	require.False(t, dirty)
	require.GreaterOrEqual(t, v, database.DropOldTreeTablesVersion)
	require.Zero(t, oldTablesLeft(t, d))
	require.Equal(t, 1, d.count(t, `SELECT count(*) FROM pragma_foreign_key_list('commits') WHERE "from" = 'tree_id' AND "table" = 'trees'`))
	require.Zero(t, d.count(t, `SELECT count(*) FROM commits c WHERE NOT EXISTS (SELECT 1 FROM trees t WHERE t.id = c.tree_id)`))
	require.Zero(t, d.count(t, `SELECT count(*) FROM pragma_foreign_key_check('commits')`))
}

// treeSnapshot reads every commit's whole tree through the repository:
// path -> what a reader sees.
func treeSnapshot(t *testing.T, d *oldLayoutDB) map[string]string {
	t.Helper()
	ctx := context.Background()
	repo := sqlite.NewBranchRepository(d.db)
	out := map[string]string{}
	rows, err := d.db.Query(`SELECT id, tree_id FROM commits ORDER BY id`)
	require.NoError(t, err)
	type root struct{ commit, tree int64 }
	var roots []root
	for rows.Next() {
		var r root
		require.NoError(t, rows.Scan(&r.commit, &r.tree))
		roots = append(roots, r)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	var walk func(prefix string, tree int64)
	walk = func(prefix string, tree int64) {
		files, err := repo.ListFilesByTree(ctx, tree)
		require.NoError(t, err)
		for _, f := range files {
			var chunks []string
			for _, c := range f.Chunks {
				chunks = append(chunks, fmt.Sprintf("%s:%d", c.Hash, c.SizeBytes))
			}
			out[prefix+f.Name] = fmt.Sprintf("%o %s %d %v %s %v", f.Mode, f.Hash, f.SizeBytes, f.IsBinary, f.Encoding, chunks)
		}
		dirs, err := repo.ListTreeChildren(ctx, tree)
		require.NoError(t, err)
		for _, c := range dirs {
			out[prefix+c.Name+"/"] = fmt.Sprintf("%o %s", c.Mode, c.Hash)
			walk(prefix+c.Name+"/", c.ID)
		}
	}
	// Keyed by commit position: the two histories compared get other
	// snowflake ids.
	for i, r := range roots {
		node, err := repo.GetTreeNode(ctx, r.tree)
		require.NoError(t, err)
		prefix := fmt.Sprintf("commit %d:", i)
		out[prefix] = node.Hash.String()
		walk(prefix+"/", r.tree)
	}
	return out
}

// TestMigrateUp_FromTheOldLayout: an old-layout database goes straight to the
// newest schema (stop at the tree listings version, convert, verify, drop),
// every commit reads exactly what the converted tables held before the drop,
// and pushes and reads work on the final schema.
func TestMigrateUp_FromTheOldLayout(t *testing.T) {
	reference := newOldLayoutDB(t)
	seedOldHistory(t, reference)
	reference.upgrade(t)
	require.NoError(t, convert(t, reference, treeconvert.Options{}))
	want := treeSnapshot(t, reference)

	d := newOldLayoutDB(t)
	a, _ := seedOldHistory(t, d)
	require.NoError(t, migrateUp(t, d, treeconvert.Options{}))
	requireFinalSchema(t, d)
	require.Equal(t, want, treeSnapshot(t, d), "the drop changes no tree")

	// The flows on the final schema: a push onto the converted trees, then
	// the manifest, path history and log reads.
	h := newHistory(t, d, false)
	head := d.count(t, `SELECT commit_id FROM branches WHERE id = ?`, a.Int64())
	h.heads[a.Base36()] = snow.ID(head).Base36()
	h.commit(a, map[string]file{"tools/more.sh": {chunks: []string{"more"}, mode: 0o755}})
	h.commit(a, map[string]file{"assets/new.png": {chunks: []string{"png"}, binary: true}}, "tools/tool")
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: 1, IsSuperAdmin: true})
	node, err := snow.NewNode(nodeCounter.Add(1) % 256)
	require.NoError(t, err)
	branch := usecase.NewBranch(allowAll{}, sqlite.NewBranchRepository(d.db), node)
	commit, manifest, err := branch.GetCommit(ctx, a, snow.ID(head))
	require.NoError(t, err)
	require.NotNil(t, manifest)
	_, err = branch.GetCommitTreeManifest(ctx, a, commit.ID, nil, true)
	require.NoError(t, err)
	_, err = branch.GetTreeManifest(ctx, a, "main", []string{"assets"}, "", true)
	require.NoError(t, err)
	log, err := branch.PathCommitLog(ctx, a, "main", "tools", nil, 20)
	require.NoError(t, err)
	require.NotEmpty(t, log)

	// Up again is a no-op.
	require.NoError(t, migrateUp(t, d, treeconvert.Options{}))
	requireFinalSchema(t, d)
}

// TestMigrateUp_EveryStartingPoint: a database without commits, a new one, an
// already converted one, one whose conversion was interrupted, and one that
// stopped between the conversion and the drop all end in the same schema.
func TestMigrateUp_EveryStartingPoint(t *testing.T) {
	crash := errors.New("simulated crash")
	for name, setup := range map[string]func(t *testing.T) *oldLayoutDB{
		"no commits": func(t *testing.T) *oldLayoutDB { return newOldLayoutDB(t) },
		"new database": func(t *testing.T) *oldLayoutDB {
			db, path := dbtestEmpty(t)
			m, err := database.NewMigrator(db)
			require.NoError(t, err)
			return &oldLayoutDB{db: db, path: path, migrate: m}
		},
		"converted, not dropped (crash between convert and drop)": func(t *testing.T) *oldLayoutDB {
			d := newOldLayoutDB(t)
			seedOldHistory(t, d)
			d.upgrade(t)
			require.NoError(t, convert(t, d, treeconvert.Options{}))
			return d
		},
		"crash in the middle of the conversion": func(t *testing.T) *oldLayoutDB {
			d := newOldLayoutDB(t)
			seedOldHistory(t, d)
			err := migrateUp(t, d, treeconvert.Options{DirBatch: 2, AfterBatch: func(_ int64, batch int) error {
				if batch == 3 {
					return crash
				}
				return nil
			}})
			require.ErrorIs(t, err, crash)
			v, dirty := schemaVersion(t, d)
			require.Equal(t, database.TreeListingsVersion, v, "stopped at the tree listings version")
			require.False(t, dirty)
			require.Equal(t, len(database.DroppedTreeTables), oldTablesLeft(t, d))
			require.False(t, done(t, d))
			return d
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := setup(t)
			require.NoError(t, migrateUp(t, d, treeconvert.Options{}))
			requireFinalSchema(t, d)
		})
	}
}

// TestMigrateUp_VerifierGatesTheDrop: a verifier mismatch keeps the old
// tables and the schema at the tree listings version.
func TestMigrateUp_VerifierGatesTheDrop(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	d.upgrade(t)
	require.NoError(t, convert(t, d, treeconvert.Options{}))
	d.exec(t, `UPDATE files SET size_bytes = size_bytes + 1 WHERE name = 'util.go'`)
	err := migrateUp(t, d, treeconvert.Options{})
	require.ErrorContains(t, err, "the old tree tables are kept")
	require.ErrorContains(t, err, "mismatches")
	v, dirty := schemaVersion(t, d)
	require.Equal(t, database.TreeListingsVersion, v)
	require.False(t, dirty)
	require.Equal(t, len(database.DroppedTreeTables), oldTablesLeft(t, d))
}

// TestDropMigration_RefusesBeforeTheConversion: applied by hand (golang-migrate
// alone), the drop refuses on an unconverted database and leaves every table;
// the version is left dirty, and the server's migration settles it, converts,
// verifies and drops.
func TestDropMigration_RefusesBeforeTheConversion(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	err := d.migrate.Up()
	require.ErrorContains(t, err, "the_tree_conversion_is_not_done")
	v, dirty := schemaVersion(t, d)
	require.Equal(t, database.DropOldTreeTablesVersion, v)
	require.True(t, dirty)
	require.Equal(t, len(database.DroppedTreeTables), oldTablesLeft(t, d), "the refusal rolled the whole migration back")
	require.Positive(t, d.count(t, `SELECT count(*) FROM tree_nodes`))

	require.NoError(t, migrateUp(t, d, treeconvert.Options{}))
	requireFinalSchema(t, d)
}

// TestMigrateUp_DirtyDropAfterItApplied: a crash after the drop committed but
// before golang-migrate marked the version clean.
func TestMigrateUp_DirtyDropAfterItApplied(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	require.NoError(t, migrateUp(t, d, treeconvert.Options{}))
	// Later migrations may follow the drop: step back onto the drop itself and
	// mark it dirty.
	require.NoError(t, d.migrate.Migrate(database.DropOldTreeTablesVersion))
	d.exec(t, `UPDATE schema_migrations SET dirty = 1`)
	require.NoError(t, migrateUp(t, d, treeconvert.Options{}))
	requireFinalSchema(t, d)
}

// TestDropMigration_RefusesWithForeignKeysOn: with foreign keys enforced the
// rebuild of commits would delete every commit; the migration refuses.
func TestDropMigration_RefusesWithForeignKeysOn(t *testing.T) {
	d := newOldLayoutDB(t)
	d.upgrade(t)
	conn, err := d.db.Conn(context.Background())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	d.db.SetMaxOpenConns(1)
	_, err = conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	err = d.migrate.Migrate(database.DropOldTreeTablesVersion)
	require.ErrorContains(t, err, "foreign_keys_must_be_off")
	require.Equal(t, len(database.DroppedTreeTables), oldTablesLeft(t, d))
}

// TestPlainMigrateUp_RefusesCommits: db.MigrateUp (no conversion) takes a
// database without commits all the way but stops at the tree listings
// version on one with commits.
func TestPlainMigrateUp_RefusesCommits(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	err := database.MigrateUp(d.db, "sqlite3")
	require.ErrorIs(t, err, database.ErrUnconvertedCommits)
	v, dirty := schemaVersion(t, d)
	require.Equal(t, database.TreeListingsVersion, v)
	require.False(t, dirty)
	require.Equal(t, len(database.DroppedTreeTables), oldTablesLeft(t, d))
}

// TestDownMigration_AfterTheDrop: the old rows cannot come back, so the down
// migration refuses on a database with commits and recreates the empty old
// tables on one without.
func TestDownMigration_AfterTheDrop(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	require.NoError(t, migrateUp(t, d, treeconvert.Options{}))
	err := d.migrate.Migrate(database.TreeListingsVersion)
	require.ErrorContains(t, err, "restore_the_backup_taken_before_the_upgrade")
	require.Zero(t, oldTablesLeft(t, d), "the refusal changed nothing")

	empty := newOldLayoutDB(t)
	require.NoError(t, migrateUp(t, empty, treeconvert.Options{}))
	require.NoError(t, empty.migrate.Migrate(database.TreeListingsVersion))
	require.Equal(t, len(database.DroppedTreeTables), oldTablesLeft(t, empty))
	require.True(t, done(t, empty), "without commits the conversion is done")
	require.NoError(t, empty.migrate.Migrate(oldLayoutVersion), "and the tree listings down migration runs")
	require.NoError(t, migrateUp(t, empty, treeconvert.Options{}))
	requireFinalSchema(t, empty)
}

// dbtestEmpty is a new, empty database file (no migration applied).
func dbtestEmpty(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nipa.db")
	db, err := database.OpenSQLite(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, path
}
