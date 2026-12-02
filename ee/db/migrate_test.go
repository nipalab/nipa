package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/nipalab/nipa/ee/treeconvert"
)

var testDSN string

func TestMain(m *testing.M) {
	if dsn := os.Getenv("NIPA_TEST_POSTGRES_DSN"); dsn != "" {
		testDSN = dsn
		os.Exit(m.Run())
	}

	ctx := context.Background()
	container, err := tcpostgres.Run(ctx, "postgres:17",
		tcpostgres.WithDatabase("nipa"),
		tcpostgres.WithUsername("nipa"),
		tcpostgres.WithPassword("nipa"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start postgres test container:", err)
		os.Exit(1)
	}
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintln(os.Stderr, "postgres connection string:", err)
		_ = testcontainers.TerminateContainer(container)
		os.Exit(1)
	}
	testDSN = dsn

	code := m.Run()
	if err := testcontainers.TerminateContainer(container); err != nil {
		fmt.Fprintln(os.Stderr, "terminate postgres test container:", err)
	}
	os.Exit(code)
}

type MigrateSuite struct {
	suite.Suite
	conn *sql.DB
}

func TestMigrateSuite(t *testing.T) {
	suite.Run(t, new(MigrateSuite))
}

func (s *MigrateSuite) SetupTest() {
	conn, err := Open(testDSN, PoolConfig{})
	s.Require().NoError(err)
	s.conn = conn
}

func (s *MigrateSuite) TearDownTest() {
	s.Require().NoError(s.conn.Close())
}

func (s *MigrateSuite) TestUpDown() {
	ctx := context.Background()

	s.Require().NoError(MigrateDown(s.conn))
	s.Require().NoError(MigrateUp(s.conn))

	var count int
	s.Require().NoError(s.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE email = 'nipa'").Scan(&count))
	s.Equal(1, count)

	var exists bool
	s.Require().NoError(s.conn.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = 'merge_request_reviews')").Scan(&exists))
	s.True(exists)

	s.Require().NoError(MigrateDown(s.conn))
	s.Require().NoError(s.conn.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = 'users')").Scan(&exists))
	s.False(exists)
}

func (s *MigrateSuite) TestQueryPerformanceIndexes() {
	ctx := context.Background()
	s.Require().NoError(MigrateUp(s.conn))

	rows, err := s.conn.QueryContext(ctx, "SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = current_schema()")
	s.Require().NoError(err)
	defer func() { _ = rows.Close() }()
	indexes := map[string]string{}
	for rows.Next() {
		var name, def string
		s.Require().NoError(rows.Scan(&name, &def))
		indexes[name] = def
	}
	s.Require().NoError(rows.Err())

	for _, name := range []string{
		"idx_organizations_created_by",
		"idx_pbac_rules_org_wide",
		"idx_pbac_rules_org_users",
		"idx_refresh_tokens_user",
		"idx_merge_requests_source_status",
		"idx_merge_requests_target_status",
		"idx_email_deliveries_thread",
		"idx_email_deliveries_sweep",
		"idx_audit_log_action",
		"idx_branches_project_updated_id",
	} {
		s.Contains(indexes, name)
	}
	for _, name := range []string{
		"idx_tree_nodes_hash_id",
		"idx_tree_nodes_hash",
		"idx_tree_nodes_parent",
		"idx_files_tree_id",
		"idx_merge_requests_project",
		"idx_merge_request_review_requests_mr",
		"idx_merge_request_checks_mr",
		"idx_audit_log_id",
	} {
		s.NotContains(indexes, name)
	}
	s.Contains(indexes["idx_audit_log_action"], `COLLATE "C"`)
	s.Contains(indexes["idx_organizations_created_by"], "WHERE (deleted = false)")
	s.Contains(indexes["idx_pbac_rules_org_wide"], "WHERE (project_id IS NULL)")
	s.Contains(indexes["idx_pbac_rules_org_users"], "WHERE (user_id IS NOT NULL)")
	s.Contains(indexes["idx_branches_project_updated_id"], "WHERE (deleted = false)")
}

const refreshDropPlaintextVersion uint = 6

func (s *MigrateSuite) TestRefreshTokenDropPlaintext() {
	ctx := context.Background()
	s.Require().NoError(MigrateDown(s.conn))
	m, err := newMigrator(s.conn)
	s.Require().NoError(err)
	s.Require().NoError(m.Migrate(refreshDropPlaintextVersion - 1))

	var userID int64
	s.Require().NoError(s.conn.QueryRowContext(ctx, "SELECT id FROM users LIMIT 1").Scan(&userID))
	_, err = s.conn.ExecContext(ctx,
		"INSERT INTO refresh_tokens (user_id, token, expires_at) VALUES ($1, 'plaintext-legacy', now())", userID)
	s.Require().NoError(err)
	var sessionID int64
	s.Require().NoError(s.conn.QueryRowContext(ctx,
		"INSERT INTO refresh_tokens (user_id, token, token_hash, expires_at) VALUES ($1, 'hash-1', 'hash-1', now()) RETURNING id",
		userID).Scan(&sessionID))

	s.Require().NoError(m.Migrate(refreshDropPlaintextVersion))

	var count int
	s.Require().NoError(s.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM refresh_tokens").Scan(&count))
	s.Equal(1, count, "legacy plaintext rows are dropped")
	var hash string
	s.Require().NoError(s.conn.QueryRowContext(ctx, "SELECT token_hash FROM refresh_tokens WHERE id = $1", sessionID).Scan(&hash))
	s.Equal("hash-1", hash)
	_, err = s.conn.ExecContext(ctx, "SELECT token FROM refresh_tokens")
	s.Error(err)
	_, err = s.conn.ExecContext(ctx,
		"INSERT INTO refresh_tokens (user_id, token_hash, expires_at) VALUES ($1, 'hash-1', now())", userID)
	s.Error(err, "token_hash is unique")
	_, err = s.conn.ExecContext(ctx, "INSERT INTO refresh_tokens (user_id, expires_at) VALUES ($1, now())", userID)
	s.Error(err, "token_hash is required")

	s.Require().NoError(m.Migrate(refreshDropPlaintextVersion - 1))
	var token string
	s.Require().NoError(s.conn.QueryRowContext(ctx, "SELECT token FROM refresh_tokens WHERE id = $1", sessionID).Scan(&token))
	s.Equal("hash-1", token)

	s.Require().NoError(MigrateUp(s.conn))
}

const commitOriginVersion uint = 12

func (s *MigrateSuite) commitColumns() map[string]string {
	rows, err := s.conn.QueryContext(context.Background(),
		"SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'commits'")
	s.Require().NoError(err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var name, typ string
		s.Require().NoError(rows.Scan(&name, &typ))
		out[name] = typ
	}
	s.Require().NoError(rows.Err())
	return out
}

func (s *MigrateSuite) TestCommitOrigin() {
	ctx := context.Background()
	s.Require().NoError(MigrateDown(s.conn))
	m, err := newMigrator(s.conn)
	s.Require().NoError(err)
	s.Require().NoError(m.Migrate(commitOriginVersion))

	cols := s.commitColumns()
	s.Equal("text", cols["author_name"])
	s.Equal("text", cols["author_email"])
	s.Equal("text", cols["origin"])
	var def string
	s.Require().NoError(s.conn.QueryRowContext(ctx,
		"SELECT indexdef FROM pg_indexes WHERE schemaname = current_schema() AND indexname = 'commits_project_origin'").Scan(&def))
	s.Contains(def, "WHERE (origin IS NOT NULL)")

	s.Require().NoError(m.Migrate(commitOriginVersion - 1))
	cols = s.commitColumns()
	for _, name := range []string{"author_name", "author_email", "origin"} {
		s.NotContains(cols, name)
	}

	s.Require().NoError(MigrateUp(s.conn))
}

// catalog describes the current schema: every column, constraint and index,
// and the storage of every column whose storage differs from its type's.
func (s *MigrateSuite) catalog() map[string]string {
	out := map[string]string{}
	for _, q := range []string{
		`SELECT 'column ' || table_name || '.' || column_name, concat_ws(' ', ordinal_position, data_type, column_default, is_nullable, is_identity, identity_generation)
		 FROM information_schema.columns WHERE table_schema = current_schema()`,
		`SELECT 'constraint ' || conrelid::regclass || ' ' || conname, pg_get_constraintdef(oid)
		 FROM pg_constraint WHERE connamespace = current_schema()::regnamespace`,
		`SELECT 'index ' || indexname, indexdef FROM pg_indexes WHERE schemaname = current_schema()`,
		`SELECT 'storage ' || c.relname || '.' || a.attname, a.attstorage::text
		 FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_type t ON t.oid = a.atttypid
		 WHERE c.relnamespace = current_schema()::regnamespace AND c.relkind = 'r' AND a.attnum > 0 AND a.attstorage <> t.typstorage`,
	} {
		rows, err := s.conn.Query(q)
		s.Require().NoError(err)
		for rows.Next() {
			var key, value string
			s.Require().NoError(rows.Scan(&key, &value))
			out[key] = value
		}
		s.Require().NoError(rows.Err())
		s.Require().NoError(rows.Close())
	}
	return out
}

// TestDropOldTreeTables: the drop migration removes the old tree tables and
// the conversion state and nothing else; its down migration (on a database
// without commits) brings back exactly the schema 000024 left, and refuses
// once commits exist.
func (s *MigrateSuite) TestDropOldTreeTables() {
	s.Require().NoError(MigrateDown(s.conn))
	m, err := newMigrator(s.conn)
	s.Require().NoError(err)
	s.Require().NoError(m.Migrate(TreeListingsVersion))
	listings := s.catalog()

	s.Require().NoError(m.Migrate(DropOldTreeTablesVersion))
	dropped := s.catalog()
	for key := range listings {
		gone := false
		for _, table := range treeconvert.DroppedTreeTables {
			if strings.Contains(key, " "+table+".") || strings.Contains(key, " "+table+" ") || strings.HasPrefix(key, "index idx_"+table) ||
				strings.HasPrefix(key, "index "+table+"_") {
				gone = true
			}
		}
		if gone {
			s.NotContains(dropped, key)
		} else {
			s.Equal(listings[key], dropped[key], key)
		}
	}
	s.Len(dropped, len(listings)-s.countDropped(listings), "nothing was added")
	n, err := treeconvert.CountTables(context.Background(), s.conn, treeconvert.DroppedTreeTables)
	s.Require().NoError(err)
	s.Zero(n)

	s.Require().NoError(m.Migrate(TreeListingsVersion))
	s.Equal(listings, s.catalog(), "down restores the tree listings schema")

	s.Require().NoError(MigrateUp(s.conn))
	_, err = s.conn.Exec(`INSERT INTO trees (id, project_id, hash, entries) VALUES (1, 1, '\x01', '\x0100')`)
	s.Require().NoError(err)
	_, err = s.conn.Exec(`INSERT INTO commits (id, hash, project_id, tree_id, user_id, message) VALUES (1, '\x01', 1, 1, 1, 'm')`)
	s.Require().NoError(err)
	err = m.Migrate(TreeListingsVersion)
	s.Require().ErrorContains(err, "restore the backup taken before the upgrade")
	s.Require().NoError(m.Force(int(DropOldTreeTablesVersion)))
	n, err = treeconvert.CountTables(context.Background(), s.conn, treeconvert.DroppedTreeTables)
	s.Require().NoError(err)
	s.Zero(n, "the refusal changed nothing")
	_, err = s.conn.Exec(`DELETE FROM commits`)
	s.Require().NoError(err)
	s.Require().NoError(MigrateDown(s.conn))
	s.Require().NoError(MigrateUp(s.conn))
}

func (s *MigrateSuite) countDropped(listings map[string]string) int {
	n := 0
	for key := range listings {
		for _, table := range treeconvert.DroppedTreeTables {
			if strings.Contains(key, " "+table+".") || strings.Contains(key, " "+table+" ") || strings.HasPrefix(key, "index idx_"+table) ||
				strings.HasPrefix(key, "index "+table+"_") {
				n++
				break
			}
		}
	}
	return n
}

// TestSchemaVersion reads the version without migrating.
func (s *MigrateSuite) TestSchemaVersion() {
	s.Require().NoError(MigrateUp(s.conn))
	version, dirty, err := SchemaVersion(s.conn)
	s.Require().NoError(err)
	s.False(dirty)
	s.GreaterOrEqual(version, DropOldTreeTablesVersion)
	state, err := ConvertTrees(context.Background(), s.conn, treeconvert.Options{})
	s.Require().NoError(err)
	s.True(state.Dropped)
}
