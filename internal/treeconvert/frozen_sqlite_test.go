package treeconvert_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/db/dbtest"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treeconvert"
	"github.com/nipalab/nipa/internal/usecase"
)

// frozenTables are the old tree tables: after the conversion no server path
// may read or write them.
var frozenTables = []string{"tree_nodes", "files", "file_chunks"}

// touchedTables compiles every statement the tracer recorded against db and
// returns the statements per table they open; a statement that does not
// compile fails the test (it could hide a table).
func touchedTables(t *testing.T, db *sql.DB, tracer *dbtest.Tracer) map[string][]string {
	t.Helper()
	statements := tracer.Statements()
	require.NotEmpty(t, statements, "the tracer recorded nothing")
	touched, failed, err := dbtest.TablesTouched(context.Background(), db, statements)
	require.NoError(t, err)
	require.Empty(t, failed, "statements EXPLAIN could not compile")
	return touched
}

// TestConverted_FrozenTablesUntouched converts a database, then pushes onto
// and reads (manifests, logs, path history, files) the converted trees
// through the usecases on a traced connection, and proves from the compiled
// programs of every statement sent that nothing opened tree_nodes, files or
// file_chunks (or their indexes) after the conversion. The same check flags
// the old readers, so it cannot pass by recording nothing useful.
func TestConverted_FrozenTablesUntouched(t *testing.T) {
	d := newOldLayoutDB(t)
	a, _ := seedOldHistory(t, d)
	d.upgrade(t)
	require.NoError(t, convert(t, d, treeconvert.Options{}))
	require.NoError(t, d.db.Close())

	tracer := dbtest.NewTracer()
	db := tracer.Open(d.path)
	t.Cleanup(func() { _ = db.Close() })
	flows := &oldLayoutDB{db: db, path: d.path}
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: 1, IsSuperAdmin: true})
	node, err := snow.NewNode(nodeCounter.Add(1) % 256)
	require.NoError(t, err)
	repo := sqlite.NewBranchRepository(db)
	branch := usecase.NewBranch(allowAll{}, repo, node)

	h := newHistory(t, flows, false)
	var head int64
	require.NoError(t, db.QueryRow(`SELECT commit_id FROM branches WHERE id = ?`, a.Int64()).Scan(&head))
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

	touched := touchedTables(t, db, tracer)
	for _, table := range frozenTables {
		require.Empty(t, touched[table], "%s was used after the conversion", table)
	}
	for _, table := range []string{"trees", "file_contents", "content_chunks", "commits"} {
		require.NotEmpty(t, touched[table], "the trace must show the flows on %s", table)
	}

	// The check is not vacuous: the old readers, traced the same way, open
	// every frozen table.
	tracer.Reset()
	legacy := newLegacyBranchRepository(db)
	files, err := legacy.ListFilesByTree(ctx, int64(flows.count(t, `SELECT tree_id FROM files WHERE name = 'README.md' LIMIT 1`)))
	require.NoError(t, err)
	require.NotNil(t, files)
	touched = touchedTables(t, db, tracer)
	for _, table := range frozenTables {
		require.NotEmpty(t, touched[table], "the old readers must show on %s", table)
	}
}

// TestTablesTouched_Errors: a statement that does not compile is reported,
// not dropped.
func TestTablesTouched_Errors(t *testing.T) {
	d := newOldLayoutDB(t)
	touched, failed, err := dbtest.TablesTouched(context.Background(), d.db, []string{"SELECT * FROM no_such_table", "DELETE FROM file_chunks WHERE file_id = 1"})
	require.NoError(t, err)
	require.Len(t, failed, 1)
	for stmt := range failed {
		require.True(t, strings.Contains(stmt, "no_such_table"))
	}
	require.Len(t, touched["file_chunks"], 1, "a write opens the table")
}
