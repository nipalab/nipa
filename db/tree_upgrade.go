package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"

	"github.com/nipalab/nipa/internal/treeupgrade"
)

const (
	// TreeListingsVersion is the migration that created the immutable tree
	// tables (000033_tree_listings) and still keeps the old ones.
	TreeListingsVersion uint = 33
	// DropOldTreeTablesVersion is the migration that drops the old tree
	// tables (000034_drop_old_tree_tables), irreversibly.
	DropOldTreeTablesVersion uint = 34
)

// DroppedTreeTables are the tables DropOldTreeTablesVersion drops.
var DroppedTreeTables = []string{
	"tree_nodes", "files", "file_chunks",
	"tree_hash_backfill", "tree_hash_legacy", "tree_hash_rewrites",
	"tree_conversion", "tree_conversion_projects", "tree_conversion_commits",
}

// ErrUnconvertedCommits is MigrateUp's refusal to take a database holding
// commits past the tree listings version: only the gated migration (which
// converts and verifies) may drop the old tables under commits.
var ErrUnconvertedCommits = errors.New("the database holds commits and must be migrated with the tree conversion " +
	"(start nipad, or run cmd/migrate -action up)")

// NewMigrator returns the sqlite migrator over the embedded migrations. It
// keeps no connection of its own.
func NewMigrator(conn *sql.DB) (*migrate.Migrate, error) {
	return newMigrator(conn, "sqlite3")
}

func treePlan(conn *sql.DB, gate func(context.Context) error) treeupgrade.Plan {
	return treeupgrade.Plan{
		ListingsVersion: TreeListingsVersion,
		DropVersion:     DropOldTreeTablesVersion,
		DroppedTables: func(ctx context.Context) (int, int, error) {
			n, err := countTables(ctx, conn, DroppedTreeTables)
			return n, len(DroppedTreeTables), err
		},
		Gate: gate,
	}
}

// countTables counts how many of the tables exist.
func countTables(ctx context.Context, conn *sql.DB, tables []string) (int, error) {
	n := 0
	for _, name := range tables {
		var found int
		err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&found)
		if err != nil {
			return 0, err
		}
		n += found
	}
	return n, nil
}

// MigrateUpGated migrates the database to the newest schema, stopping at the
// tree listings version to run gate (the conversion and its verifier) before
// the old tree tables are dropped; see internal/treeupgrade.
func MigrateUpGated(ctx context.Context, conn *sql.DB, gate func(context.Context) error) error {
	m, err := NewMigrator(conn)
	if err != nil {
		return err
	}
	return treeupgrade.Up(ctx, m, treePlan(conn, gate))
}

// MigrateToTreeListings migrates a database below the tree listings version
// up to it, never further (and settles a dirty drop version). Its state says
// whether the old tables are already dropped.
func MigrateToTreeListings(ctx context.Context, conn *sql.DB) (treeupgrade.State, error) {
	m, err := NewMigrator(conn)
	if err != nil {
		return treeupgrade.State{}, err
	}
	return treeupgrade.Prepare(ctx, m, treePlan(conn, nil))
}

// SchemaVersion reads the applied schema version without migrating; 0 when
// nothing is applied.
func SchemaVersion(conn *sql.DB) (version uint, dirty bool, err error) {
	m, err := NewMigrator(conn)
	if err != nil {
		return 0, false, err
	}
	version, dirty, err = m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		return 0, false, nil
	}
	return version, dirty, err
}

// refuseCommits is MigrateUp's gate: without commits there is nothing to
// convert (000033 marks such a database converted), with commits the
// conversion and the verifier have to run, which this package cannot.
func refuseCommits(conn *sql.DB) func(context.Context) error {
	return func(ctx context.Context) error {
		var commits bool
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM commits)`).Scan(&commits); err != nil {
			return fmt.Errorf("count commits: %w", err)
		}
		if commits {
			return ErrUnconvertedCommits
		}
		return nil
	}
}
