// Package treeupgrade orders the schema migrations around the one-time tree
// conversion, the same way on both dialects. The migration that introduced
// the immutable tree tables (sqlite 000033, postgres 000024: the "listings"
// version) keeps the old tables; the next one (sqlite 000034, postgres
// 000025: the "drop" version) drops them for good. A database that upgrades
// across both in one go must therefore stop at the listings version, convert,
// pass the verifier, and only then take the rest:
//
//	migrate up to the listings version -> gate (convert + verify) -> migrate up
//
// The gate is the caller's (the conversion and the verifier are dialect
// code). Once the drop version is applied the gate never runs again. The drop
// migration itself refuses (and leaves every table) unless the conversion is
// marked done, as a second line of defence for anyone applying the migration
// files by hand.
//
// Crash safety: each migration runs in one transaction on both dialects, so
// a crash leaves a migration applied or not, never half applied. golang-migrate
// marks the version dirty before it runs a migration and clean after, so a
// crash (or the drop refusing) can leave the drop version dirty; Up resolves
// exactly that case by looking at the tables (all of the dropped tables
// present: the drop did not apply; none: it did) and refuses any other dirty
// state, as golang-migrate does.
package treeupgrade

import (
	"context"
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
)

// Migrator is the part of *migrate.Migrate an upgrade drives.
type Migrator interface {
	// Version returns the applied version and whether it is dirty;
	// migrate.ErrNilVersion when nothing is applied.
	Version() (version uint, dirty bool, err error)
	// Migrate moves to exactly the version (up or down); migrate.ErrNoChange
	// when it is the current one.
	Migrate(version uint) error
	// Up applies every pending migration; migrate.ErrNoChange when none is.
	Up() error
	// Force records the version as applied and clean without running it.
	Force(version int) error
}

var _ Migrator = (*migrate.Migrate)(nil)

// Plan is one dialect's upgrade.
type Plan struct {
	// ListingsVersion is the migration that created the tree tables and
	// still keeps the old ones.
	ListingsVersion uint
	// DropVersion is the migration that drops the old tables; it must be
	// ListingsVersion + 1.
	DropVersion uint
	// DroppedTables counts how many of the tables the drop migration drops
	// still exist (all of them before it applied, none after).
	DroppedTables func(ctx context.Context) (present, total int, err error)
	// Gate runs at the listings version before the drop is applied: it
	// converts and verifies, and an error keeps the old tables.
	Gate func(ctx context.Context) error
}

// State is where a database stands after Prepare.
type State struct {
	// Version is the applied schema version.
	Version uint
	// Dropped reports that the drop migration is applied: the old tables are
	// gone and there is nothing left to convert or verify.
	Dropped bool
}

// Prepare brings a database below the drop version up to the listings
// version (never further) and resolves a dirty drop version. A database at
// or past the drop version is left alone and reported as Dropped.
func Prepare(ctx context.Context, m Migrator, plan Plan) (State, error) {
	if plan.DropVersion != plan.ListingsVersion+1 {
		return State{}, fmt.Errorf("treeupgrade: drop version %d does not follow listings version %d", plan.DropVersion, plan.ListingsVersion)
	}
	version, dirty, err := m.Version()
	switch {
	case errors.Is(err, migrate.ErrNilVersion):
		version, dirty = 0, false
	case err != nil:
		return State{}, fmt.Errorf("treeupgrade: read schema version: %w", err)
	}
	if dirty {
		if version != plan.DropVersion {
			return State{}, fmt.Errorf("treeupgrade: schema version %d is dirty (a migration failed or was interrupted); fix it and force the version", version)
		}
		if version, err = resolveDirtyDrop(ctx, m, plan); err != nil {
			return State{}, err
		}
	}
	if version >= plan.DropVersion {
		return State{Version: version, Dropped: true}, nil
	}
	if version < plan.ListingsVersion {
		if err := m.Migrate(plan.ListingsVersion); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return State{}, fmt.Errorf("treeupgrade: migrate to version %d: %w", plan.ListingsVersion, err)
		}
	}
	return State{Version: plan.ListingsVersion}, nil
}

// resolveDirtyDrop settles a drop version left dirty: the migration runs in
// one transaction, so either every dropped table is still there (it refused
// or never committed: back to the listings version) or none is (it committed
// before the version was marked clean).
func resolveDirtyDrop(ctx context.Context, m Migrator, plan Plan) (uint, error) {
	present, total, err := plan.DroppedTables(ctx)
	if err != nil {
		return 0, fmt.Errorf("treeupgrade: inspect the tables of the dirty version %d: %w", plan.DropVersion, err)
	}
	switch present {
	case total:
		if err := m.Force(int(plan.ListingsVersion)); err != nil {
			return 0, fmt.Errorf("treeupgrade: force version %d: %w", plan.ListingsVersion, err)
		}
		return plan.ListingsVersion, nil
	case 0:
		if err := m.Force(int(plan.DropVersion)); err != nil {
			return 0, fmt.Errorf("treeupgrade: force version %d: %w", plan.DropVersion, err)
		}
		return plan.DropVersion, nil
	default:
		return 0, fmt.Errorf("treeupgrade: schema version %d is dirty and %d of the %d tables it drops are left; restore the backup taken before the upgrade", plan.DropVersion, present, total)
	}
}

// Up migrates a database to the newest schema: up to the listings version,
// through the gate, then every remaining migration. On a database already
// past the drop version it is a plain migrate up.
func Up(ctx context.Context, m Migrator, plan Plan) error {
	state, err := Prepare(ctx, m, plan)
	if err != nil {
		return err
	}
	if !state.Dropped {
		if err := plan.Gate(ctx); err != nil {
			return fmt.Errorf("treeupgrade: the old tree tables are kept: %w", err)
		}
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("treeupgrade: migrate up: %w", err)
	}
	return nil
}
