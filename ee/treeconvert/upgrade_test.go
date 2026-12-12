package treeconvert

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	pgxmigrate "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/stretchr/testify/require"

	postgresmigrations "github.com/nipalab/nipa/ee/db/migrations/postgres"
	"github.com/nipalab/nipa/ee/repository/postgres"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treeupgrade"
	"github.com/nipalab/nipa/internal/usecase"
)

// The upgrade across the tree redesign on postgres (Upgrade, which
// ee/db.MigrateUp runs at nipad-ee startup and ee/cmd/migrate -action up):
// every starting point and interruption ends in the same final schema, the
// old tables are dropped only after a clean verifier pass, and instances
// starting together upgrade once.

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// newMigrator opens a migrator of the test schema on a connection pool of its
// own (golang-migrate keeps a connection checked out until Close, which
// closes the pool too), closed on cleanup.
func (d *testDB) newMigrator(t *testing.T) *migrate.Migrate {
	t.Helper()
	db, err := sql.Open("pgx", d.dsn)
	require.NoError(t, err)
	driver, err := pgxmigrate.WithInstance(db, &pgxmigrate.Config{SchemaName: d.schema})
	require.NoError(t, err)
	source, err := iofs.New(postgresmigrations.FS, ".")
	require.NoError(t, err)
	m, err := migrate.NewWithInstance("iofs", source, "postgres", driver)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = m.Close() })
	return m
}

// upgradeWith runs Upgrade over db with a migrator of its own, as a server
// instance does.
func (d *testDB) upgradeWith(t *testing.T, db *sql.DB, opts Options) error {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = quiet
	}
	return Upgrade(context.Background(), db, func() (treeupgrade.Migrator, error) {
		return d.newMigrator(t), nil
	}, opts)
}

func upgradeAll(t *testing.T, d *testDB, opts Options) {
	t.Helper()
	require.NoError(t, d.upgradeWith(t, d.db, opts))
	requireFinalSchema(t, d)
}

func (d *testDB) version(t *testing.T) (uint, bool) {
	t.Helper()
	v, dirty, err := d.migrate.Version()
	require.NoError(t, err)
	return v, dirty
}

func oldTablesLeft(t *testing.T, d *testDB) int {
	t.Helper()
	n, err := CountTables(context.Background(), d.db, DroppedTreeTables)
	require.NoError(t, err)
	return n
}

// requireFinalSchema: the newest version, clean, none of the dropped tables,
// commits.tree_id under its foreign key to trees.
func requireFinalSchema(t *testing.T, d *testDB) {
	t.Helper()
	require.ErrorIs(t, d.migrate.Up(), migrate.ErrNoChange, "nothing is pending")
	v, dirty := d.version(t)
	require.False(t, dirty)
	require.GreaterOrEqual(t, v, DropOldTreeTablesVersion)
	require.Zero(t, oldTablesLeft(t, d))
	require.Equal(t, 1, d.count(t, `SELECT count(*) FROM pg_constraint WHERE conname = 'commits_tree_id_fkey'
		AND conrelid = 'commits'::regclass AND confrelid = 'trees'::regclass`))
}

// treeSnapshot reads every commit's whole tree through the repository,
// keyed by project and commit position (two histories compared get other
// snowflake commit ids).
func treeSnapshot(t *testing.T, d *testDB) map[string]string {
	t.Helper()
	ctx := context.Background()
	repo := postgres.NewBranchRepository(d.db)
	rows, err := d.db.Query(`SELECT project_id, tree_id FROM commits ORDER BY project_id, id`)
	require.NoError(t, err)
	type root struct{ project, tree int64 }
	var roots []root
	for rows.Next() {
		var r root
		require.NoError(t, rows.Scan(&r.project, &r.tree))
		roots = append(roots, r)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	out := map[string]string{}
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
	position := map[int64]int{}
	for _, r := range roots {
		node, err := repo.GetTreeNode(ctx, r.tree)
		require.NoError(t, err)
		prefix := fmt.Sprintf("%s %d:", snow.ID(r.project).Base36(), position[r.project])
		position[r.project]++
		out[prefix] = node.Hash.String()
		walk(prefix+"/", r.tree)
	}
	return out
}

// TestUpgrade_FromTheOldLayout: an old-layout database goes straight to the
// newest schema (stop at the tree listings version, convert, verify, drop),
// reads exactly what the converted tables held before the drop, and pushes
// and reads work on the final schema.
func TestUpgrade_FromTheOldLayout(t *testing.T) {
	reference := newOldLayoutDB(t)
	seedOldHistory(t, reference)
	reference.upgrade(t)
	require.NoError(t, convert(t, reference, Options{}))
	want := treeSnapshot(t, reference)

	d := newOldLayoutDB(t)
	a, _ := seedOldHistory(t, d)
	upgradeAll(t, d, Options{})
	require.Equal(t, want, treeSnapshot(t, d), "the drop changes no tree")

	h := newHistory(t, d, false)
	head := d.count(t, `SELECT commit_id FROM branches WHERE id = $1`, a.Int64())
	h.heads[a.Base36()] = snow.ID(head).Base36()
	h.commit(a, map[string]file{"tools/more.sh": {chunks: []string{"more"}, mode: 0o755}})
	h.commit(a, map[string]file{"assets/new.png": {chunks: []string{"png"}, binary: true}}, "tools/tool")
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: 1, IsSuperAdmin: true})
	node, err := snow.NewNode(nodeCounter.Add(1) % 256)
	require.NoError(t, err)
	branch := usecase.NewBranch(allowAll{}, postgres.NewBranchRepository(d.db), node)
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

	upgradeAll(t, d, Options{})
}

// TestUpgrade_EveryStartingPoint: no commits, a new database, a converted one
// (stopped between the conversion and the drop) and an interrupted conversion
// all end in the same schema.
func TestUpgrade_EveryStartingPoint(t *testing.T) {
	crash := errors.New("simulated crash")
	for name, setup := range map[string]func(t *testing.T) *testDB{
		"no commits": newOldLayoutDB,
		"new database": func(t *testing.T) *testDB {
			d := newOldLayoutDB(t)
			require.NoError(t, d.migrate.Down())
			return d
		},
		"converted, not dropped": func(t *testing.T) *testDB {
			d := newOldLayoutDB(t)
			seedOldHistory(t, d)
			d.upgrade(t)
			require.NoError(t, convert(t, d, Options{}))
			return d
		},
		"crash in the middle of the conversion": func(t *testing.T) *testDB {
			d := newOldLayoutDB(t)
			seedOldHistory(t, d)
			err := d.upgradeWith(t, d.db, Options{DirBatch: 2, afterBatch: func(_ int64, batch int) error {
				if batch == 3 {
					return crash
				}
				return nil
			}})
			require.ErrorIs(t, err, crash)
			v, dirty := d.version(t)
			require.Equal(t, TreeListingsVersion, v)
			require.False(t, dirty)
			require.Equal(t, len(DroppedTreeTables), oldTablesLeft(t, d))
			return d
		},
	} {
		t.Run(name, func(t *testing.T) {
			upgradeAll(t, setup(t), Options{})
		})
	}
}

// TestUpgrade_ConcurrentInstances: three instances starting together on an
// old-layout database upgrade it once, under the conversion lock; none fails.
func TestUpgrade_ConcurrentInstances(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	reference := newOldLayoutDB(t)
	seedOldHistory(t, reference)
	reference.upgrade(t)
	require.NoError(t, convert(t, reference, Options{}))
	want := treeSnapshot(t, reference)

	const instances = 3
	var wg sync.WaitGroup
	errs := make([]error, instances)
	for i := 0; i < instances; i++ {
		db, err := sql.Open("pgx", d.dsn)
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		t.Cleanup(func() { _ = db.Close() })
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = d.upgradeWith(t, db, Options{DirBatch: 3})
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	requireFinalSchema(t, d)
	require.Equal(t, want, treeSnapshot(t, d))
}

// TestUpgrade_VerifierGatesTheDrop: a mismatch keeps the old tables and the
// schema at the tree listings version.
func TestUpgrade_VerifierGatesTheDrop(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	d.upgrade(t)
	require.NoError(t, convert(t, d, Options{}))
	d.exec(t, `UPDATE files SET size_bytes = size_bytes + 1 WHERE name = 'util.go'`)
	err := d.upgradeWith(t, d.db, Options{})
	require.ErrorContains(t, err, "the old tree tables are kept")
	require.ErrorContains(t, err, "mismatches")
	v, dirty := d.version(t)
	require.Equal(t, TreeListingsVersion, v)
	require.False(t, dirty)
	require.Equal(t, len(DroppedTreeTables), oldTablesLeft(t, d))
}

// TestDropMigration_RefusesBeforeTheConversion: applied by hand, the drop
// refuses on an unconverted database in one transaction (every table stays);
// golang-migrate leaves the version dirty and Upgrade settles it, converts,
// verifies and drops. A drop that committed before the version was marked
// clean is settled the other way.
func TestDropMigration_RefusesBeforeTheConversion(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	err := d.migrate.Up()
	require.ErrorContains(t, err, "the tree conversion is not done")
	v, dirty := d.version(t)
	require.Equal(t, DropOldTreeTablesVersion, v)
	require.True(t, dirty)
	require.Equal(t, len(DroppedTreeTables), oldTablesLeft(t, d))
	require.Positive(t, d.count(t, `SELECT count(*) FROM tree_nodes`))

	upgradeAll(t, d, Options{})

	// Later migrations may follow the drop: step back onto the drop itself and
	// mark it dirty.
	require.NoError(t, d.migrate.Migrate(DropOldTreeTablesVersion))
	d.exec(t, `UPDATE schema_migrations SET dirty = true`)
	upgradeAll(t, d, Options{})
}

// TestDownMigration_AfterTheDrop: with commits the down migration refuses.
func TestDownMigration_AfterTheDrop(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	upgradeAll(t, d, Options{})
	err := d.migrate.Migrate(TreeListingsVersion)
	require.ErrorContains(t, err, "restore the backup taken before the upgrade")
	require.Zero(t, oldTablesLeft(t, d), "the refusal changed nothing")
}

// TestConvertTrees_StopsAtTheListingsVersion: ConvertTrees (ee/cmd/migrate
// -action convert-trees) converts without dropping; on a dropped database it
// reports there is nothing to do.
func TestConvertTrees_StopsAtTheListingsVersion(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	open := func() (treeupgrade.Migrator, error) { return d.newMigrator(t), nil }
	state, err := ConvertTrees(context.Background(), d.db, open, Options{Logger: quiet})
	require.NoError(t, err)
	require.Equal(t, treeupgrade.State{Version: TreeListingsVersion}, state)
	done, err := Done(context.Background(), d.db)
	require.NoError(t, err)
	require.True(t, done)
	requireVerified(t, d)
	require.Equal(t, len(DroppedTreeTables), oldTablesLeft(t, d))

	upgradeAll(t, d, Options{})
	state, err = ConvertTrees(context.Background(), d.db, open, Options{Logger: quiet})
	require.NoError(t, err)
	require.True(t, state.Dropped)

	failing := func() (treeupgrade.Migrator, error) { return nil, errors.New("no migrator") }
	_, err = ConvertTrees(context.Background(), d.db, failing, Options{Logger: quiet})
	require.ErrorContains(t, err, "no migrator")
	require.ErrorContains(t, Upgrade(context.Background(), d.db, failing, Options{Logger: quiet}), "no migrator")
}
