package db

const projectSettingsVersion uint = 26

func (s *MigrateSuite) TestProjectSettingsConvertsBranchLocks() {
	s.Require().NoError(MigrateDown(s.conn))
	m, err := newMigrator(s.conn)
	s.Require().NoError(err)
	s.Require().NoError(m.Migrate(projectSettingsVersion - 1))

	s.exec(`INSERT INTO users (id, name, email, password) VALUES (11, 'ann', 'ann@example.com', 'x')`)
	for _, id := range []int{101, 102} {
		s.exec(`INSERT INTO branches (id, project_id, name, key) VALUES ($1, 1, $2, $2)`, id, string(rune('a'+id-101)))
	}
	lock := func(id int64, branch any, path, acquired string) {
		s.exec(`INSERT INTO file_locks (id, project_id, branch_id, path, held_by, acquired_at) VALUES ($1, 1, $2, $3, 11, $4::timestamptz)`,
			id, branch, path, acquired)
	}
	lock(1, nil, "art", "2026-01-01T00:00:00Z")
	lock(2, 101, "art", "2026-01-02T00:00:00Z")
	lock(3, 101, "art/hero.png", "2026-01-02T00:00:00Z")
	lock(4, 101, "dir", "2026-01-01T00:00:00Z")
	lock(5, 102, "dir/x.png", "2026-01-02T00:00:00Z")
	lock(6, 101, "solo.png", "2026-01-03T00:00:00Z")
	lock(7, 102, "artwork/x.png", "2026-01-03T00:00:00Z")
	s.exec(`INSERT INTO file_lock_requests (id, lock_id, requester_id) VALUES (1, 2, 11)`)
	s.exec(`INSERT INTO file_lock_requests (id, lock_id, requester_id) VALUES (2, 6, 11)`)

	s.Require().NoError(m.Migrate(projectSettingsVersion))

	rows, err := s.conn.Query(`SELECT id, branch_id IS NULL FROM file_locks ORDER BY id`)
	s.Require().NoError(err)
	defer func() { _ = rows.Close() }()
	var kept []int64
	for rows.Next() {
		var id int64
		var global bool
		s.Require().NoError(rows.Scan(&id, &global))
		s.True(global, "lock %d is global after the migration", id)
		kept = append(kept, id)
	}
	s.Require().NoError(rows.Err())
	s.Equal([]int64{1, 4, 6, 7}, kept)

	var requests int
	s.Require().NoError(s.conn.QueryRow(`SELECT COUNT(*) FROM file_lock_requests`).Scan(&requests))
	s.Equal(1, requests, "release requests of dropped locks go with them")

	var settings string
	s.Require().NoError(s.conn.QueryRow(`SELECT settings::text FROM projects WHERE id = 1`).Scan(&settings))
	s.Equal("{}", settings)

	s.Require().NoError(m.Migrate(projectSettingsVersion - 1))
	_, err = s.conn.Query(`SELECT settings FROM projects`)
	s.Require().Error(err)
}
