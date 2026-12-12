package db

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

const projectSettingsVersion uint = 35

func TestMigrateProjectSettings_ConvertsBranchLocks(t *testing.T) {
	conn := openMigrateTestDB(t)
	m, err := newMigrator(conn, "sqlite3")
	require.NoError(t, err)
	require.NoError(t, m.Migrate(projectSettingsVersion-1))

	exec := func(query string, args ...any) {
		t.Helper()
		_, err := conn.Exec(query, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO users (id, name, email, password) VALUES (11, 'ann', 'ann@example.com', 'x')`)
	for _, id := range []int{101, 102} {
		exec(`INSERT INTO branches (id, project_id, name, key) VALUES (?, 1, ?, ?)`, id, id, id)
	}
	lock := func(id int64, branch any, path, acquired string) {
		exec(`INSERT INTO file_locks (id, project_id, branch_id, path, held_by, acquired_at) VALUES (?, 1, ?, ?, 11, ?)`,
			id, branch, path, acquired)
	}
	lock(1, nil, "art", "2026-01-01 00:00:00")           // global
	lock(2, 101, "art", "2026-01-02 00:00:00")           // equals the global one: dropped
	lock(3, 101, "art/hero.png", "2026-01-02 00:00:00")  // under the global dir: dropped
	lock(4, 101, "dir", "2026-01-01 00:00:00")           // earliest of the dir clash: kept
	lock(5, 102, "dir/x.png", "2026-01-02 00:00:00")     // later, under dir: dropped
	lock(6, 101, "solo.png", "2026-01-03 00:00:00")      // no clash: kept
	lock(7, 102, "artwork/x.png", "2026-01-03 00:00:00") // "art" is not a path prefix of it: kept
	exec(`INSERT INTO file_lock_requests (id, lock_id, requester_id) VALUES (1, 2, 11)`)
	exec(`INSERT INTO file_lock_requests (id, lock_id, requester_id) VALUES (2, 6, 11)`)

	require.NoError(t, m.Migrate(projectSettingsVersion))

	rows, err := conn.Query(`SELECT id, branch_id FROM file_locks ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var kept []int64
	for rows.Next() {
		var id int64
		var branch sql.NullInt64
		require.NoError(t, rows.Scan(&id, &branch))
		require.False(t, branch.Valid, "lock %d is global after the migration", id)
		kept = append(kept, id)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int64{1, 4, 6, 7}, kept)

	var requests int
	require.NoError(t, conn.QueryRow(`SELECT COUNT(*) FROM file_lock_requests`).Scan(&requests))
	require.Equal(t, 1, requests, "release requests of dropped locks go with them")

	var settings string
	require.NoError(t, conn.QueryRow(`SELECT settings FROM projects WHERE id = 1`).Scan(&settings))
	require.Equal(t, "{}", settings, "a missing key means the default scope")
	_, err = conn.Exec(`UPDATE projects SET settings = 'not json' WHERE id = 1`)
	require.Error(t, err, "the column only holds valid JSON")

	// The down migration drops the column and leaves the locks alone.
	require.NoError(t, m.Migrate(projectSettingsVersion-1))
	_, err = conn.Query(`SELECT settings FROM projects`)
	require.Error(t, err)
	var count int
	require.NoError(t, conn.QueryRow(`SELECT COUNT(*) FROM file_locks`).Scan(&count))
	require.Equal(t, 4, count)
}
