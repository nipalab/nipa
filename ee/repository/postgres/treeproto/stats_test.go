//go:build treeproto

package treeproto

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// pgSnap sums pg_stat_statements over this database. Only top-level
// statements count towards calls and time (nested foreign-key checks run
// inside them and are already in their time); nested is reported apart.
type pgSnap struct {
	calls, nested int64
	execMS        float64
	planMS        float64
	walBytes      int64
	hit, read     int64
	cpuUsec       int64
}

const statsFilter = `dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
  AND query NOT ILIKE '%pg_stat_statements%' AND query NOT ILIKE '%pg_total_relation_size%'`

func resetStats(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `SELECT pg_stat_statements_reset()`)
	return err
}

func snapStats(ctx context.Context, db *sql.DB, cpuStat string) (pgSnap, error) {
	var s pgSnap
	err := db.QueryRowContext(ctx, `SELECT
  COALESCE(SUM(calls) FILTER (WHERE toplevel), 0)::bigint,
  COALESCE(SUM(calls) FILTER (WHERE NOT toplevel), 0)::bigint,
  COALESCE(SUM(total_exec_time) FILTER (WHERE toplevel), 0),
  COALESCE(SUM(total_plan_time) FILTER (WHERE toplevel), 0),
  COALESCE(SUM(wal_bytes) FILTER (WHERE toplevel), 0)::bigint,
  COALESCE(SUM(shared_blks_hit) FILTER (WHERE toplevel), 0)::bigint,
  COALESCE(SUM(shared_blks_read) FILTER (WHERE toplevel), 0)::bigint
FROM pg_stat_statements WHERE `+statsFilter).Scan(&s.calls, &s.nested, &s.execMS, &s.planMS, &s.walBytes, &s.hit, &s.read)
	if err != nil {
		return s, err
	}
	s.cpuUsec = readCPU(cpuStat)
	return s, nil
}

func readCPU(path string) int64 {
	if path == "" {
		return 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && fields[0] == "usage_usec" {
			v, _ := strconv.ParseInt(fields[1], 10, 64)
			return v
		}
	}
	return 0
}

// topStatements lists the statements with the most total time since the last
// reset: calls, ms/call, plan ms/call, rows/call, buffers/call.
func topStatements(ctx context.Context, db *sql.DB, n int) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT calls, total_exec_time, total_plan_time, rows, shared_blks_hit + shared_blks_read, wal_bytes, regexp_replace(query, '\s+', ' ', 'g')
FROM pg_stat_statements WHERE toplevel AND `+statsFilter+`
ORDER BY total_exec_time + total_plan_time DESC LIMIT $1`, n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var calls, nrows, blks int64
		var exec, plan, wal float64
		var q string
		if err := rows.Scan(&calls, &exec, &plan, &nrows, &blks, &wal, &q); err != nil {
			return nil, err
		}
		if len(q) > 90 {
			q = q[:90]
		}
		c := float64(max(calls, 1))
		out = append(out, fmt.Sprintf("%7d calls %8.3f ms/call plan %6.3f rows %8.1f blks %8.1f wal %8.0f B  %s", calls, exec/c, plan/c, float64(nrows)/c, float64(blks)/c, wal/c, q))
	}
	return out, rows.Err()
}

func relSize(ctx context.Context, db *sql.DB, rels ...string) (int64, error) {
	var total int64
	for _, r := range rels {
		var n int64
		if err := db.QueryRowContext(ctx, `SELECT pg_total_relation_size($1::regclass)`, r).Scan(&n); err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

var todayRels = []string{"tree_nodes", "files", "file_chunks", "commits"}
var proposedRels = []string{"tp.trees", "tp.file_contents", "tp.content_chunks", "tp.commits"}

func mb(b int64) string { return fmt.Sprintf("%.1f MB", float64(b)/(1<<20)) }
