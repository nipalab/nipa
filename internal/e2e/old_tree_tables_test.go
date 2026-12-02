package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	database "github.com/nipalab/nipa/db"
	"github.com/nipalab/nipa/db/dbtest"
)

// frozenTreeTables are the old tree tables: after the tree conversion no
// server path may read or write them.
var frozenTreeTables = []string{"tree_nodes", "files", "file_chunks"}

// suiteTracer records every statement the suite's servers send to the
// databases openTestDB hands out.
var suiteTracer *dbtest.Tracer

// TestMain runs the suite with traced databases and then proves that no flow
// read or wrote a frozen tree table: every distinct statement is compiled
// with EXPLAIN on a database of the same schema and none may open a b-tree of
// tree_nodes, files or file_chunks (or of their indexes). The check fails
// when the trace shows no tree reads at all, so it cannot pass vacuously.
func TestMain(m *testing.M) {
	suiteTracer = dbtest.NewTracer()
	code := m.Run()
	if code == 0 {
		if err := checkFrozenTreeTables(suiteTracer); err != nil {
			fmt.Fprintln(os.Stderr, "FAIL:", err)
			code = 1
		} else {
			fmt.Fprintln(os.Stderr, "frozen tree tables untouched by the e2e flows")
		}
	}
	os.Exit(code)
}

func checkFrozenTreeTables(tracer *dbtest.Tracer) error {
	dir, err := os.MkdirTemp("", "nipa-e2e-schema-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "nipa.db")
	if err := dbtest.WriteMigrated(path); err != nil {
		return err
	}
	db, err := database.OpenSQLite(path)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	statements := tracer.Statements()
	touched, failed, err := dbtest.TablesTouched(context.Background(), db, statements)
	if err != nil {
		return err
	}
	if len(failed) > 0 {
		var list []string
		for stmt, err := range failed {
			list = append(list, fmt.Sprintf("%v: %s", err, stmt))
		}
		sort.Strings(list)
		return fmt.Errorf("%d traced statements do not compile on the schema, so their tables are unknown: %v", len(failed), list)
	}
	for _, table := range frozenTreeTables {
		if len(touched[table]) > 0 {
			return fmt.Errorf("frozen table %s was used by the e2e flows: %v", table, touched[table])
		}
	}
	for _, table := range []string{"trees", "file_contents", "content_chunks"} {
		if len(touched[table]) == 0 {
			return fmt.Errorf("no traced statement touched %s (%d statements traced): the frozen-table check proves nothing", table, len(statements))
		}
	}
	return nil
}
