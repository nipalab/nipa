// Command migrate applies or reverts the Nipa Enterprise Edition postgres
// schema, and runs or verifies the one-time tree storage conversion of a
// database upgrading from before the tree redesign.
//
// Enterprise Edition: see ee/LICENSE.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	eedb "github.com/nipalab/nipa/ee/db"
	"github.com/nipalab/nipa/ee/treeconvert"
)

func main() {
	dsn := flag.String("dsn", "", "postgres connection string")
	action := flag.String("action", "up", "up (schema, with the tree conversion and its verifier before the old tree tables are dropped), down, convert-trees or verify-trees")
	flag.Parse()

	if *dsn == "" {
		log.Fatal("postgres DSN is required")
	}

	db, err := eedb.Open(*dsn, eedb.AdminPoolConfig())
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Printf("close database: %v", err)
		}
	}()

	if err := run(context.Background(), db, *action, os.Stdout); err != nil {
		log.Fatalf("migrate %s: %v", *action, err)
	}
	log.Printf("migrate %s completed", *action)
}

// run performs one action.
//   - up: the newest schema, with the tree conversion and its verifier
//     before the migration that drops the old tree tables (eedb.MigrateUp,
//     under the conversion lock);
//   - down: reverts every migration (refused past the drop on a database
//     with commits: the old tree rows cannot come back);
//   - convert-trees: migrates up to the tree listings version, never
//     further, and converts (a no-op once converted or dropped);
//   - verify-trees: compares every converted commit's tree with the old
//     tables and fails on any difference (nothing to compare once they are
//     dropped).
func run(ctx context.Context, db *sql.DB, action string, out io.Writer) error {
	switch action {
	case "up":
		return eedb.MigrateUpContext(ctx, db, treeconvert.Options{})
	case "down":
		return eedb.MigrateDown(db)
	case "convert-trees":
		state, err := eedb.ConvertTrees(ctx, db, treeconvert.Options{})
		if err != nil {
			return err
		}
		if state.Dropped {
			_, _ = fmt.Fprintf(out, "the old tree tables are dropped (schema version %d): nothing to convert\n", state.Version)
		}
		return nil
	case "verify-trees":
		version, _, err := eedb.SchemaVersion(db)
		if err != nil {
			return err
		}
		switch {
		case version >= eedb.DropOldTreeTablesVersion:
			_, _ = fmt.Fprintf(out, "the old tree tables are dropped (schema version %d): nothing to verify\n", version)
			return nil
		case version < eedb.TreeListingsVersion:
			return fmt.Errorf("schema version %d has no tree tables yet: run -action convert-trees first", version)
		}
		report, err := treeconvert.Verify(ctx, db)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "verified %d projects, %d commits, %d directories, %d files; %d trees rehashed; %d mismatches\n",
			report.Projects, report.Commits, report.Pairs, report.Files, report.Rehashed, report.Mismatches)
		for _, d := range report.Details {
			_, _ = fmt.Fprintln(out, "  "+d)
		}
		return report.Err()
	default:
		return fmt.Errorf("unknown action %q (expected up, down, convert-trees or verify-trees)", action)
	}
}
