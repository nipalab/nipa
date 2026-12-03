package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	sqlitemigrations "github.com/nipalab/nipa/db/migrations/sqlite"
)

func newMigrator(db *sql.DB, dialect string) (*migrate.Migrate, error) {
	var migrationsFS fs.FS

	switch dialect {
	case "sqlite3":
		migrationsFS = sqlitemigrations.FS
	default:
		return nil, fmt.Errorf("unsupported dialect %q", dialect)
	}

	dbDriver, err := sqlite.WithInstance(db, &sqlite.Config{})
	if err != nil {
		return nil, err
	}

	sourceDriver, err := iofs.New(migrationsFS, ".")
	if err != nil {
		return nil, err
	}

	return migrate.NewWithInstance("iofs", sourceDriver, dialect, dbDriver)
}

// MigrateUp migrates the database to the newest schema. It is the server's
// migration without the tree conversion, so it stops at the tree listings
// version on a database that holds commits (ErrUnconvertedCommits) instead of
// dropping the old tree tables under them; the free server and cmd/migrate
// migrate through internal/repository/sqlite.MigrateUp, which converts and
// verifies there. A database without commits (a new one, every test
// database) goes all the way.
func MigrateUp(db *sql.DB, dialect string) error {
	if _, err := newMigrator(db, dialect); err != nil {
		return err
	}
	return MigrateUpGated(context.Background(), db, refuseCommits(db))
}

// MigrateDown reverts every applied migration. Past the drop of the old tree
// tables it refuses on a database holding commits (see
// 000034_drop_old_tree_tables.down.sql).

func MigrateDown(db *sql.DB, dialect string) error {
	m, err := newMigrator(db, dialect)
	if err != nil {
		return err
	}
	if err := m.Down(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}
