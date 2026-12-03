package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	database "github.com/nipalab/nipa/db"
	"github.com/nipalab/nipa/db/dbtest"
)

// TestMain runs the suite only on the final schema: before any test it
// checks that the database every test gets (dbtest's migrated template) has
// none of the tables the tree redesign dropped, so every flow below runs
// without them.
func TestMain(m *testing.M) {
	if err := checkFinalSchema(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func checkFinalSchema() error {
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
	for _, table := range database.DroppedTreeTables {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, table).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("the e2e database still has %s, which the tree redesign dropped", table)
		}
	}
	return nil
}
