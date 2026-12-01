package e2e

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	eedb "github.com/nipalab/nipa/ee/db"
)

// frozenTreeTables are the old tree tables: after the tree conversion no
// code path may read or write them.
var frozenTreeTables = []string{"tree_nodes", "files", "file_chunks"}

// tableActivity is what pg_stat_user_tables counts for a table: scans and
// row writes.
type tableActivity struct {
	SeqScan, IdxScan, Inserted, Updated, Deleted int64
}

// treeTableActivity reads the counters of the frozen tables and of trees
// (which every flow uses, so a test can tell the statistics are flowing).
func treeTableActivity(ctx context.Context, db *sql.DB) (map[string]tableActivity, error) {
	if _, err := db.ExecContext(ctx, `SELECT pg_stat_clear_snapshot()`); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT relname, seq_scan, COALESCE(idx_scan, 0), n_tup_ins, n_tup_upd, n_tup_del
FROM pg_stat_user_tables
WHERE schemaname = current_schema() AND relname = ANY($1)`, append([]string{"trees"}, frozenTreeTables...))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]tableActivity{}
	for rows.Next() {
		var name string
		var a tableActivity
		if err := rows.Scan(&name, &a.SeqScan, &a.IdxScan, &a.Inserted, &a.Updated, &a.Deleted); err != nil {
			return nil, err
		}
		out[name] = a
	}
	return out, rows.Err()
}

// settledTreeTableActivity ends the database's other sessions, waits until
// their statistics have been flushed (two reads a while apart agree) and
// returns them.
func settledTreeTableActivity(ctx context.Context, dsn string) (map[string]tableActivity, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	// A backend reports its counters when it exits (or after idling a
	// while); the migrator keeps a connection checked out for good, so end
	// every other session of the database first.
	if _, err := db.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid()`); err != nil {
		return nil, err
	}
	var last map[string]tableActivity
	for i := 0; i < 30; i++ {
		time.Sleep(700 * time.Millisecond)
		now, err := treeTableActivity(ctx, db)
		if err != nil {
			return nil, err
		}
		if last != nil && fmt.Sprint(now) == fmt.Sprint(last) {
			return now, nil
		}
		last = now
	}
	return last, nil
}

// frozenTreeTablesBaseline migrates (and so converts) the database, lets its
// connections go and records the frozen tables' counters.
func frozenTreeTablesBaseline(ctx context.Context, dsn string) (map[string]tableActivity, error) {
	db, err := eedb.Open(dsn, eedb.AdminPoolConfig())
	if err != nil {
		return nil, err
	}
	if err := eedb.MigrateUp(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return settledTreeTableActivity(ctx, dsn)
}

// checkFrozenTreeTables fails when any e2e flow read or wrote a frozen table
// after the baseline, and when trees saw no activity at all (statistics off).
func checkFrozenTreeTables(ctx context.Context, dsn string, baseline map[string]tableActivity) error {
	after, err := settledTreeTableActivity(ctx, dsn)
	if err != nil {
		return err
	}
	for _, table := range frozenTreeTables {
		if after[table] != baseline[table] {
			return fmt.Errorf("frozen table %s was used after the tree conversion: %+v before the e2e flows, %+v after", table, baseline[table], after[table])
		}
	}
	if after["trees"] == baseline["trees"] {
		return fmt.Errorf("trees shows no activity (%+v): table statistics are not flowing, the frozen-table check proves nothing", after["trees"])
	}
	return nil
}
