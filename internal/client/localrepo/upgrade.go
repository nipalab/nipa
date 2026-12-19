package localrepo

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"

	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nipalab/nipa/internal/client/domain"
)

// schemaVersion is the version of schema/schema.sql, kept in the database as
// PRAGMA user_version. A database with tables and user_version 0 has the
// schema every nipa had before versioning (upgrades/v0.sql).
//
// Every schema change is a new entry at the end of upgradeSteps plus the
// matching change of schema/schema.sql, and this constant goes up by one.
// A step that shipped is never edited.
const schemaVersion = 2

// upgradeStep brings a database from version i (its index in upgradeSteps)
// to i+1. It runs inside the immediate transaction that also sets the new
// user_version, so it either completes with the version bump or leaves the
// database as it was.
type upgradeStep struct {
	name string
	run  func(ctx context.Context, conn *sql.Conn) error
}

var upgradeSteps = []upgradeStep{
	{name: "chunk-to-file index", run: upgradeToChunkIndex},
	{name: "working root", run: upgradeToWorkingRoot},
}

//go:embed upgrades/v0.sql
var schemaV0SQL string

var upgradeNotice atomic.Pointer[func(message string)]

// SetUpgradeNotice sets where the one-line notices of a local repository
// upgrade go (the CLI prints them on stderr). Without one they are logged
// with slog.Info. A nil fn restores the default.
func SetUpgradeNotice(fn func(message string)) {
	if fn == nil {
		upgradeNotice.Store(nil)
		return
	}
	upgradeNotice.Store(&fn)
}

func notify(message string) {
	if fn := upgradeNotice.Load(); fn != nil {
		(*fn)(message)
		return
	}
	slog.Info(message)
}

// ensureSchema brings the database to schemaVersion: a database without
// tables is created at it from schema.sql, an older one is upgraded one step
// per transaction, a newer one is refused. Several processes may open the
// same clone at once: every change runs in a BEGIN IMMEDIATE transaction
// that first re-reads the version, so exactly one process applies a step and
// the others wait for the write lock (busy timeout, then retry) and find the
// step done. A crash or error inside a step rolls its transaction back and
// leaves the previous version.
func ensureSchema(ctx context.Context, db *sql.DB) error {
	waited := false
	for {
		version, empty, err := schemaState(ctx, db)
		if err != nil {
			return err
		}
		if version > schemaVersion {
			return newerSchemaError(version)
		}
		if version == schemaVersion && !empty {
			return nil
		}
		err = advanceSchema(ctx, db)
		if isBusy(err) {
			if !waited {
				waited = true
				notify("Waiting for another nipa process to finish upgrading the local repository...")
			}
			continue
		}
		if err != nil {
			return err
		}
	}
}

// advanceSchema runs one change in its own immediate transaction: the fresh
// schema for a database without tables, or the next upgrade step.
func advanceSchema(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	version, empty, err := schemaState(ctx, conn)
	if err != nil {
		return err
	}
	next := version + 1
	switch {
	case version > schemaVersion:
		return newerSchemaError(version)
	case empty:
		if _, err := conn.ExecContext(ctx, schemaSQL); err != nil {
			return err
		}
		next = schemaVersion
	case version == schemaVersion:
		// Another process finished while this one waited.
		return nil
	default:
		step := upgradeSteps[version]
		notify(fmt.Sprintf("Upgrading local repository format to version %d (%s)...", next, step.name))
		if err := step.run(ctx, conn); err != nil {
			return fmt.Errorf("upgrade local repository to version %d (%s): %w", next, step.name, err)
		}
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", next)); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// schemaState returns the recorded schema version and whether the database
// has no tables at all (a new file).
func schemaState(ctx context.Context, q rowQuerier) (version int, empty bool, err error) {
	if err := q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, false, err
	}
	var tables int
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables); err != nil {
		return 0, false, err
	}
	return version, tables == 0, nil
}

func newerSchemaError(version int) error {
	return domain.NewUserError(fmt.Sprintf(
		"the local repository uses format version %d, newer than this nipa supports (%d): upgrade nipa to open it", version, schemaVersion,
	)).WithHint("a newer nipa wrote this clone", "upgrade nipa to open it")
}

func isBusy(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_BUSY
}

// upgradeToChunkIndex (version 0 to 1) adds the chunk-to-file index. The
// files table is rebuilt with an INTEGER PRIMARY KEY id, a key VACUUM cannot
// renumber, which file_chunks refers to; the index is filled in one
// INSERT ... SELECT inside SQLite (nothing is loaded into Go) and kept by
// triggers from then on. The statements below are frozen: they must keep
// producing exactly the version 1 objects of schema.sql.
func upgradeToChunkIndex(ctx context.Context, conn *sql.Conn) error {
	statements := []string{
		// What every pre-versioning nipa ran on each open: tables an older
		// build did not have yet are created here.
		schemaV0SQL,
		`ALTER TABLE files RENAME TO files_v0`,
		`DROP INDEX IF EXISTS idx_files_tree`,
		`CREATE TABLE files (
    id INTEGER PRIMARY KEY,
    path TEXT NOT NULL UNIQUE,
    tree_path TEXT NOT NULL REFERENCES tree_nodes(path) ON DELETE CASCADE,
    hash BLOB NOT NULL,
    size_bytes INTEGER NOT NULL,
    mode INTEGER NOT NULL DEFAULT 444,
    is_binary BOOLEAN NOT NULL DEFAULT FALSE,
    encoding TEXT NOT NULL DEFAULT 'raw',
    chunks BLOB NOT NULL DEFAULT X''
)`,
		`INSERT INTO files (path, tree_path, hash, size_bytes, mode, is_binary, encoding, chunks)
SELECT path, tree_path, hash, size_bytes, mode, is_binary, encoding, chunks
FROM files_v0
ORDER BY path`,
		`DROP TABLE files_v0`,
		`CREATE INDEX idx_files_tree ON files(tree_path)`,
		`CREATE TABLE file_chunks (
    chunk_key BLOB NOT NULL,
    file_id INTEGER NOT NULL,
    chunk_pos INTEGER NOT NULL,
    PRIMARY KEY (chunk_key, file_id, chunk_pos)
) WITHOUT ROWID`,
		`INSERT INTO file_chunks (chunk_key, file_id, chunk_pos)
SELECT substr(CAST(files.chunks AS BLOB), 32 * offsets.key + 1, 8), files.id, offsets.key
FROM files, json_each('[' || substr(replace(hex(zeroblob(length(CAST(files.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']') AS offsets
ORDER BY 1, 2, 3`,
		`CREATE TRIGGER file_chunks_after_insert AFTER INSERT ON files
BEGIN
    INSERT INTO file_chunks (chunk_key, file_id, chunk_pos)
    SELECT substr(CAST(NEW.chunks AS BLOB), 32 * key + 1, 8), NEW.id, key
    FROM json_each('[' || substr(replace(hex(zeroblob(length(CAST(NEW.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']');
END`,
		`CREATE TRIGGER file_chunks_after_update AFTER UPDATE OF id, chunks ON files
WHEN OLD.id IS NOT NEW.id OR OLD.chunks IS NOT NEW.chunks
BEGIN
    DELETE FROM file_chunks
    WHERE file_id = OLD.id AND chunk_key IN (
        SELECT substr(CAST(OLD.chunks AS BLOB), 32 * key + 1, 8)
        FROM json_each('[' || substr(replace(hex(zeroblob(length(CAST(OLD.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']')
    );
    INSERT INTO file_chunks (chunk_key, file_id, chunk_pos)
    SELECT substr(CAST(NEW.chunks AS BLOB), 32 * key + 1, 8), NEW.id, key
    FROM json_each('[' || substr(replace(hex(zeroblob(length(CAST(NEW.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']');
END`,
		`CREATE TRIGGER file_chunks_after_delete AFTER DELETE ON files
BEGIN
    DELETE FROM file_chunks
    WHERE file_id = OLD.id AND chunk_key IN (
        SELECT substr(CAST(OLD.chunks AS BLOB), 32 * key + 1, 8)
        FROM json_each('[' || substr(replace(hex(zeroblob(length(CAST(OLD.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']')
    );
END`,
	}
	for _, stmt := range statements {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// upgradeToWorkingRoot (version 1 to 2) adds the working_root table of
// re-rooted working copies (nipa clone --root, docs/EXTERNALS.md 4.2.1): at
// most one row, the project folder the working copy shows as its root. A
// clone without a root has no row. The step exists as much for its version
// bump as for the table: an older nipa refuses a version 2 database, so it
// never misreads a re-rooted copy (it would see every file as missing). The
// statement is frozen: it must keep producing exactly the version 2 object
// of schema.sql.
func upgradeToWorkingRoot(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, `CREATE TABLE working_root (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    prefix TEXT NOT NULL
)`)
	return err
}
