package treeconvert

import (
	"context"
	"database/sql"

	"github.com/lib/pq"

	shared "github.com/nipalab/nipa/internal/treeconvert"
	"github.com/nipalab/nipa/internal/treeupgrade"
)

const (
	// TreeListingsVersion is the postgres migration that created the
	// immutable tree tables (000024_tree_listings) and still keeps the old
	// ones.
	TreeListingsVersion uint = 24
	// DropOldTreeTablesVersion is the postgres migration that drops the old
	// tree tables (000025_drop_old_tree_tables), irreversibly.
	DropOldTreeTablesVersion uint = 25
)

// DroppedTreeTables are the tables DropOldTreeTablesVersion drops.
var DroppedTreeTables = []string{
	"tree_nodes", "files", "file_chunks",
	"tree_hash_backfill", "tree_hash_legacy", "tree_hash_rewrites",
	"tree_conversion", "tree_conversion_projects", "tree_conversion_commits",
}

// plan is the postgres upgrade around the conversion.
func plan(db *sql.DB, gate func(context.Context) error) treeupgrade.Plan {
	return treeupgrade.Plan{
		ListingsVersion: TreeListingsVersion,
		DropVersion:     DropOldTreeTablesVersion,
		DroppedTables: func(ctx context.Context) (int, int, error) {
			n, err := CountTables(ctx, db, DroppedTreeTables)
			return n, len(DroppedTreeTables), err
		},
		Gate: gate,
	}
}

// CountTables counts how many of the tables exist in the search path.
func CountTables(ctx context.Context, db *sql.DB, tables []string) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM unnest($1::text[]) AS t(name) WHERE to_regclass(t.name) IS NOT NULL`,
		pq.Array(tables)).Scan(&n)
	return n, err
}

// Upgrade migrates the database to the newest schema with the conversion in
// between (internal/treeupgrade): up to the tree listings version, the
// conversion, the verifier, and only when it passes the migration that drops
// the old tables and the rest. It holds the conversion lock throughout and
// opens the migrator under it, so instances starting together upgrade once.
func Upgrade(ctx context.Context, db *sql.DB, open func() (treeupgrade.Migrator, error), opts Options) error {
	release, err := Lock(ctx, db, opts.Logger)
	if err != nil {
		return err
	}
	defer release()
	m, err := open()
	if err != nil {
		return err
	}
	return treeupgrade.Up(ctx, m, plan(db, func(ctx context.Context) error {
		return shared.Gate(ctx, opts.Logger,
			func(ctx context.Context) error { return ConvertLocked(ctx, db, opts) },
			func(ctx context.Context) (VerifyReport, error) { return Verify(ctx, db) })
	}))
}

// ConvertTrees migrates a database below the tree listings version up to it
// (never further) and converts there, under the conversion lock, without
// dropping anything. Its state says whether the old tables are already
// dropped (then there is nothing to convert).
func ConvertTrees(ctx context.Context, db *sql.DB, open func() (treeupgrade.Migrator, error), opts Options) (treeupgrade.State, error) {
	release, err := Lock(ctx, db, opts.Logger)
	if err != nil {
		return treeupgrade.State{}, err
	}
	defer release()
	m, err := open()
	if err != nil {
		return treeupgrade.State{}, err
	}
	state, err := treeupgrade.Prepare(ctx, m, plan(db, nil))
	if err != nil || state.Dropped {
		return state, err
	}
	return state, ConvertLocked(ctx, db, opts)
}
