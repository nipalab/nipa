package dbtest

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	database "github.com/nipalab/nipa/db"
)

func resetTemplate(t *testing.T, build func() ([]byte, error)) {
	t.Helper()
	reset := func(fn func() ([]byte, error)) {
		templateOnce = sync.Once{}
		templateBytes, templateErr = nil, nil
		buildTemplateFn = fn
	}
	reset(build)
	t.Cleanup(func() { reset(buildTemplate) })
}

func TestSQLiteIsMigrated(t *testing.T) {
	conn := SQLite(t)

	var version int
	var dirty bool
	require.NoError(t, conn.QueryRow("SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty))
	require.Positive(t, version)
	require.False(t, dirty)

	var users int
	require.NoError(t, conn.QueryRow("SELECT COUNT(*) FROM users").Scan(&users))
}

func TestSQLiteDatabasesAreIndependent(t *testing.T) {
	first, firstPath := SQLiteWithPath(t)
	second, secondPath := SQLiteWithPath(t)
	require.NotEqual(t, firstPath, secondPath)
	require.FileExists(t, firstPath)

	_, err := first.Exec(`INSERT INTO users (id, name, email, password) VALUES (987654321, 'a', 'dbtest@example.com', '')`)
	require.NoError(t, err)

	var n int
	require.NoError(t, first.QueryRow("SELECT COUNT(*) FROM users WHERE id = 987654321").Scan(&n))
	require.Equal(t, 1, n)
	require.NoError(t, second.QueryRow("SELECT COUNT(*) FROM users WHERE id = 987654321").Scan(&n))
	require.Zero(t, n)
}

func TestWriteMigratedBuildError(t *testing.T) {
	resetTemplate(t, func() ([]byte, error) { return nil, errors.New("boom") })
	err := WriteMigrated(filepath.Join(t.TempDir(), "x.db"))
	require.ErrorContains(t, err, "boom")
}

func TestMigrateIntoOpenError(t *testing.T) {
	_, err := migrateInto(filepath.Join(t.TempDir(), "missing", "dir", "x.db"))
	require.Error(t, err)
}

func TestWriteMigratedWriteError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	err := WriteMigrated(filepath.Join(dir, "x.db"))
	require.Error(t, err)
	_, statErr := os.Stat(dir)
	require.True(t, os.IsNotExist(statErr))
}

// TestSQLite_FinalSchemaHasNoOldTreeTables: every test database (and so every
// suite built on dbtest) runs on the schema without the old tree tables.
func TestSQLite_FinalSchemaHasNoOldTreeTables(t *testing.T) {
	conn := SQLite(t)
	for _, name := range database.DroppedTreeTables {
		var n int
		require.NoError(t, conn.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n))
		require.Zero(t, n, name)
	}
	version, dirty, err := database.SchemaVersion(conn)
	require.NoError(t, err)
	require.False(t, dirty)
	require.GreaterOrEqual(t, version, database.DropOldTreeTablesVersion)
}

func TestSQLiteAtVersion(t *testing.T) {
	conn, path := SQLiteAtVersion(t, database.TreeListingsVersion)
	require.FileExists(t, path)
	version, dirty, err := database.SchemaVersion(conn)
	require.NoError(t, err)
	require.False(t, dirty)
	require.Equal(t, database.TreeListingsVersion, version)
	var n int
	require.NoError(t, conn.QueryRow(`SELECT count(*) FROM tree_nodes`).Scan(&n), "the old tables are still there")

	// A second database comes from the same template and is independent.
	_, err = conn.Exec(`INSERT INTO tree_nodes (hash, name) VALUES (x'01', 'root')`)
	require.NoError(t, err)
	other, _ := SQLiteAtVersion(t, database.TreeListingsVersion)
	require.NoError(t, other.QueryRow(`SELECT count(*) FROM tree_nodes`).Scan(&n))
	require.Zero(t, n)

	older, _ := SQLiteAtVersion(t, database.TreeListingsVersion-1)
	version, _, err = database.SchemaVersion(older)
	require.NoError(t, err)
	require.Equal(t, database.TreeListingsVersion-1, version)
}

func TestVersionTemplateErrors(t *testing.T) {
	_, err := versionTemplate(99999)
	require.Error(t, err, "no such migration")

	conn, err := database.OpenSQLite(filepath.Join(t.TempDir(), "missing", "x.db"))
	require.NoError(t, err)
	_, err = migrateTo(conn, filepath.Join(t.TempDir(), "missing", "x.db"), 1)
	require.Error(t, err)
}
