package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// openAt opens a new database file migrated to exactly the version.
func openAt(t *testing.T, version uint) *sql.DB {
	t.Helper()
	conn, err := OpenSQLite(filepath.Join(t.TempDir(), "nipa.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	m, err := NewMigrator(conn)
	require.NoError(t, err)
	require.NoError(t, m.Migrate(version))
	return conn
}

func migrateTo(t *testing.T, conn *sql.DB, version uint) error {
	t.Helper()
	m, err := NewMigrator(conn)
	require.NoError(t, err)
	return m.Migrate(version)
}

func isDropped(name string) bool {
	for _, d := range DroppedTreeTables {
		if name == d {
			return true
		}
	}
	return false
}

// schemaOf lists every schema object but those of the dropped tables:
// "type name on table: sql".
func schemaOf(t *testing.T, conn *sql.DB) map[string]string {
	t.Helper()
	rows, err := conn.Query(`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var typ, name, table, text string
		require.NoError(t, rows.Scan(&typ, &name, &table, &text))
		if isDropped(table) {
			continue
		}
		out[typ+" "+name+" on "+table] = text
	}
	require.NoError(t, rows.Err())
	return out
}

// pragmaRows renders a pragma's rows.
func pragmaRows(t *testing.T, conn *sql.DB, query string) []string {
	t.Helper()
	rows, err := conn.Query(query)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	require.NoError(t, err)
	var out []string
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		out = append(out, fmt.Sprint(values...))
	}
	require.NoError(t, rows.Err())
	return out
}

// commitsShape is everything SQLite knows about commits: columns (with
// types, defaults, keys), foreign keys, and every index with its columns.
func commitsShape(t *testing.T, conn *sql.DB) map[string][]string {
	t.Helper()
	shape := map[string][]string{
		"columns":      pragmaRows(t, conn, `SELECT * FROM pragma_table_xinfo('commits')`),
		"foreign keys": pragmaRows(t, conn, `SELECT * FROM pragma_foreign_key_list('commits') ORDER BY "from"`),
		"indexes":      pragmaRows(t, conn, `SELECT name, "unique", origin, partial FROM pragma_index_list('commits') ORDER BY name`),
	}
	for _, idx := range pragmaRows(t, conn, `SELECT name FROM pragma_index_list('commits') ORDER BY name`) {
		shape["index "+idx] = pragmaRows(t, conn, fmt.Sprintf(`SELECT * FROM pragma_index_xinfo('%s')`, idx))
	}
	return shape
}

func seedCommits(t *testing.T, conn *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO trees (id, project_id, hash, entries) VALUES (3, 1, x'cc', x'0100')`,
		`INSERT INTO commits (id, hash, project_id, tree_id, user_id, message) VALUES (5, x'01', 1, 3, 1, 'first')`,
		`INSERT INTO commits (id, hash, project_id, tree_id, parent_1_id, parent_2_id, user_id, message, created_at, author_name, author_email, origin)
		 VALUES (6, x'02', 1, 3, 5, 5, 1, 'second', '2024-01-02 03:04:05', 'Ada', 'ada@example.com', 'git:abc')`,
		`INSERT INTO branches (id, project_id, name, key, commit_id) VALUES (77, 1, 'feature', 'feature', 6)`,
		`INSERT INTO tags (id, project_id, name, key, commit_id, user_id) VALUES (88, 1, 'v1', 'v1', 5, 1)`,
	} {
		_, err := conn.Exec(stmt)
		require.NoError(t, err, stmt)
	}
}

// TestDropMigration_RebuildsCommitsIdentically: the drop migration rebuilds
// commits with tree_id REFERENCES trees(id) and changes nothing else: every
// other schema object is untouched, commits keeps every column, default,
// key, constraint and index (sqlite_master text equal but for the reference
// and the quoting ALTER TABLE ... RENAME puts on the table name), its rows
// are copied as they were, and the tables referencing it still resolve.
func TestDropMigration_RebuildsCommitsIdentically(t *testing.T) {
	conn := openAt(t, TreeListingsVersion)
	seedCommits(t, conn)
	schemaBefore := schemaOf(t, conn)
	shapeBefore := commitsShape(t, conn)
	rowsBefore := pragmaRows(t, conn, `SELECT * FROM commits ORDER BY id`)

	require.NoError(t, migrateTo(t, conn, DropOldTreeTablesVersion))

	schemaAfter := schemaOf(t, conn)
	shapeAfter := commitsShape(t, conn)
	const table = "table commits on commits"
	require.Equal(t,
		strings.Replace(schemaBefore[table], "REFERENCES tree_nodes(id)", "REFERENCES trees(id)", 1),
		strings.Replace(schemaAfter[table], `CREATE TABLE "commits"`, "CREATE TABLE commits", 1),
		"commits differs only in the tree_id reference (and the name's quoting)")
	delete(schemaBefore, table)
	delete(schemaAfter, table)
	require.Equal(t, schemaBefore, schemaAfter, "no other schema object changed")

	var treeFK []string
	for i, fk := range shapeBefore["foreign keys"] {
		if strings.Contains(fk, "tree_nodes") {
			treeFK = append(treeFK, fk)
			shapeBefore["foreign keys"][i] = strings.Replace(fk, "tree_nodes", "trees", 1)
		}
	}
	require.Len(t, treeFK, 1, "one reference to tree_nodes before")
	require.Equal(t, shapeBefore, shapeAfter)
	require.Equal(t, rowsBefore, pragmaRows(t, conn, `SELECT * FROM commits ORDER BY id`))
	require.Empty(t, pragmaRows(t, conn, `SELECT * FROM pragma_foreign_key_check`), "every reference to and from commits resolves")
	for _, name := range DroppedTreeTables {
		var n int
		require.NoError(t, conn.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n))
		require.Zero(t, n, name)
	}
}

// TestDropMigration_DownOnAnEmptyDatabase: down from the drop recreates the
// schema 000033 left, object for object (but the quoting of commits' name),
// and refuses once commits exist.
func TestDropMigration_DownOnAnEmptyDatabase(t *testing.T) {
	want := schemaOf(t, openAt(t, TreeListingsVersion))
	wantTables := map[string]string{}
	listings := openAt(t, TreeListingsVersion)
	for _, name := range DroppedTreeTables {
		var text string
		require.NoError(t, listings.QueryRow(`SELECT sql FROM sqlite_master WHERE name = ?`, name).Scan(&text))
		wantTables[name] = text
	}

	conn := openAt(t, DropOldTreeTablesVersion)
	require.NoError(t, migrateTo(t, conn, TreeListingsVersion))
	got := schemaOf(t, conn)
	const table = "table commits on commits"
	require.Equal(t, want[table], strings.Replace(got[table], `CREATE TABLE "commits"`, "CREATE TABLE commits", 1))
	delete(want, table)
	delete(got, table)
	require.Equal(t, want, got)
	for name, text := range wantTables {
		var gotText string
		require.NoError(t, conn.QueryRow(`SELECT sql FROM sqlite_master WHERE name = ?`, name).Scan(&gotText))
		require.Equal(t, text, gotText, name)
	}
	var done bool
	require.NoError(t, conn.QueryRow(`SELECT done_at IS NOT NULL FROM tree_conversion`).Scan(&done))
	require.True(t, done)
	require.NoError(t, migrateTo(t, conn, TreeListingsVersion-1), "the tree listings down migration runs after it")
	require.NoError(t, MigrateUp(conn, "sqlite3"))

	seedCommits(t, conn)
	err := migrateTo(t, conn, TreeListingsVersion)
	require.ErrorContains(t, err, "restore_the_backup_taken_before_the_upgrade")
}

func TestMigrateUp_RefusesCommitsAndReadsVersions(t *testing.T) {
	conn := openAt(t, TreeListingsVersion)
	seedCommits(t, conn)
	require.ErrorIs(t, MigrateUp(conn, "sqlite3"), ErrUnconvertedCommits)
	version, dirty, err := SchemaVersion(conn)
	require.NoError(t, err)
	require.False(t, dirty)
	require.Equal(t, TreeListingsVersion, version)

	state, err := MigrateToTreeListings(context.Background(), conn)
	require.NoError(t, err)
	require.False(t, state.Dropped)

	require.NoError(t, MigrateUpGated(context.Background(), conn, func(context.Context) error { return nil }))
	state, err = MigrateToTreeListings(context.Background(), conn)
	require.NoError(t, err)
	require.True(t, state.Dropped)

	empty, err := OpenSQLite(filepath.Join(t.TempDir(), "empty.db"))
	require.NoError(t, err)
	defer func() { _ = empty.Close() }()
	version, _, err = SchemaVersion(empty)
	require.NoError(t, err)
	require.Zero(t, version)

	n, err := countTables(context.Background(), conn, DroppedTreeTables)
	require.NoError(t, err)
	require.Zero(t, n)
	_ = conn.Close()
	_, err = countTables(context.Background(), conn, DroppedTreeTables)
	require.Error(t, err)
	require.Error(t, refuseCommits(conn)(context.Background()))
}
