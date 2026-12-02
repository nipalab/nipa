package treeconvert_test

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/treeconvert"
)

// TestUpgradeScale times the conversion, the verifier and the drop on an
// old-layout history of NIPA_BENCH_FILES single-chunk files in 25 x 66 leaf
// directories (the layout of the 100,000-file benchmarks in
// docs/PERFORMANCE.md) plus NIPA_BENCH_COMMITS one-file commits on top
// (default 20). Skipped unless NIPA_BENCH_FILES is set; building the history
// is not measured.
func TestUpgradeScale(t *testing.T) {
	total, err := strconv.Atoi(os.Getenv("NIPA_BENCH_FILES"))
	if err != nil || total <= 0 {
		t.Skip("set NIPA_BENCH_FILES=<count> to run the upgrade scale harness")
	}
	commits, err := strconv.Atoi(os.Getenv("NIPA_BENCH_COMMITS"))
	if err != nil || commits <= 0 {
		commits = 20
	}
	d := newOldLayoutDB(t)
	h := newHistory(t, d, true)
	p := h.project(301, "scale")
	files := make(map[string]file, total)
	for i := 0; i < total; i++ {
		leaf := i % (25 * 66)
		files[fmt.Sprintf("top%02d/leaf%02d/f%06d.txt", leaf/66, leaf%66, i)] = txt(fmt.Sprintf("scale file %06d", i))
	}
	start := time.Now()
	h.commit(p, files)
	for i := 0; i < commits; i++ {
		h.commit(p, map[string]file{fmt.Sprintf("top%02d/leaf00/f%06d.txt", i%25, i%25*66): txt(fmt.Sprintf("edit %d", i))})
	}
	t.Logf("old-layout history: %d files, %d commits, %d tree_nodes, %d files rows, built in %s",
		total, commits+1, d.count(t, `SELECT count(*) FROM tree_nodes`), d.count(t, `SELECT count(*) FROM files`),
		time.Since(start).Round(time.Millisecond))

	ctx := context.Background()
	d.upgrade(t)
	start = time.Now()
	require.NoError(t, sqlite.ConvertTrees(ctx, d.db, quietOptions()))
	t.Logf("convert: %s", time.Since(start).Round(time.Millisecond))
	start = time.Now()
	report, err := sqlite.VerifyTrees(ctx, d.db)
	require.NoError(t, err)
	require.True(t, report.OK(), "%v", report.Details)
	t.Logf("verify: %s (%d commits, %d directory pairs, %d files)", time.Since(start).Round(time.Millisecond),
		report.Commits, report.Pairs, report.Files)
	start = time.Now()
	require.NoError(t, migrateUp(t, d, treeconvert.Options{}))
	t.Logf("migrate up (verify again, drop): %s", time.Since(start).Round(time.Millisecond))
	requireFinalSchema(t, d)
}
