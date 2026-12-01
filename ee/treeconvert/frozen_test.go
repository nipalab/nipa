package treeconvert

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/ee/repository/postgres"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/usecase"
)

// settledActivity returns the pg_stat_user_tables counters (scans and row
// writes) of the schema's tree tables once they stop changing: a backend
// reports its counters when its connection closes.
func settledActivity(t *testing.T, schema string) map[string][5]int64 {
	t.Helper()
	db, err := sql.Open("pgx", testDSN)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	read := func() map[string][5]int64 {
		_, err := db.Exec(`SELECT pg_stat_clear_snapshot()`)
		require.NoError(t, err)
		rows, err := db.Query(`SELECT relname, seq_scan, COALESCE(idx_scan, 0), n_tup_ins, n_tup_upd, n_tup_del
FROM pg_stat_user_tables WHERE schemaname = $1 AND relname IN ('tree_nodes', 'files', 'file_chunks', 'trees', 'file_contents')`, schema)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		out := map[string][5]int64{}
		for rows.Next() {
			var name string
			var a [5]int64
			require.NoError(t, rows.Scan(&name, &a[0], &a[1], &a[2], &a[3], &a[4]))
			out[name] = a
		}
		require.NoError(t, rows.Err())
		return out
	}
	last := read()
	for i := 0; i < 30; i++ {
		time.Sleep(700 * time.Millisecond)
		now := read()
		if fmt.Sprint(now) == fmt.Sprint(last) {
			return now
		}
		last = now
	}
	return last
}

// TestConverted_FrozenTablesUntouched converts a database, then pushes onto
// and reads (manifests, logs, path history) the converted trees through the
// usecases, and proves with the table statistics that nothing read or wrote
// tree_nodes, files or file_chunks after the conversion. (The e2e suite
// checks the same for its flows: imports, merges, packs, locks.)
func TestConverted_FrozenTablesUntouched(t *testing.T) {
	d := newOldLayoutDB(t)
	a, _ := seedOldHistory(t, d)
	d.upgrade(t)
	require.NoError(t, convert(t, d, Options{}))
	_, _ = d.migrate.Close()
	require.NoError(t, d.db.Close())
	baseline := settledActivity(t, d.schema)

	db, err := sql.Open("pgx", d.dsn)
	require.NoError(t, err)
	flows := &testDB{db: db, dsn: d.dsn, schema: d.schema}
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: 1, IsSuperAdmin: true})
	node, err := snow.NewNode(nodeCounter.Add(1) % 256)
	require.NoError(t, err)
	repo := postgres.NewBranchRepository(db)
	branch := usecase.NewBranch(allowAll{}, repo, node)

	h := newHistory(t, flows, false)
	var head int64
	require.NoError(t, db.QueryRow(`SELECT commit_id FROM branches WHERE id = $1`, a.Int64()).Scan(&head))
	h.heads[a.Base36()] = snow.ID(head).Base36()
	h.commit(a, map[string]file{"tools/more.sh": {chunks: []string{"more"}, mode: 0o755}})
	h.commit(a, map[string]file{"assets/new.png": {chunks: []string{"png"}, binary: true}}, "tools/tool")

	commit, manifest, err := branch.GetCommit(ctx, a, snow.ID(head))
	require.NoError(t, err)
	require.NotNil(t, manifest)
	_, err = branch.GetCommitTreeManifest(ctx, a, commit.ID, nil, true)
	require.NoError(t, err)
	_, err = branch.GetTreeManifest(ctx, a, "main", []string{"assets"}, "", true)
	require.NoError(t, err)
	log, err := branch.PathCommitLog(ctx, a, "main", "tools", nil, 20)
	require.NoError(t, err)
	require.NotEmpty(t, log)
	_, err = branch.GetCommitLog(ctx, a, "main", nil, 20)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	after := settledActivity(t, d.schema)
	for _, table := range []string{"tree_nodes", "files", "file_chunks"} {
		require.Equal(t, baseline[table], after[table], "%s was used after the conversion", table)
	}
	require.NotEqual(t, baseline["trees"], after["trees"], "the statistics must show the flows")
	require.NotEqual(t, baseline["file_contents"], after["file_contents"])
}
