// Command migrate applies or reverts the Nipa Enterprise Edition postgres
// schema, and runs or verifies the one-time tree storage conversion.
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
	action := flag.String("action", "up", "up (schema and tree conversion), down, convert-trees or verify-trees")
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
//   - up: pending migrations, then the tree conversion (eedb.MigrateUp);
//   - down: reverts every migration;
//   - convert-trees: the tree conversion alone (a no-op once done);
//   - verify-trees: compares every converted commit's tree with the frozen
//     old tables and fails on any difference.
func run(ctx context.Context, db *sql.DB, action string, out io.Writer) error {
	switch action {
	case "up":
		return eedb.MigrateUp(db)
	case "down":
		return eedb.MigrateDown(db)
	case "convert-trees":
		return treeconvert.Convert(ctx, db, treeconvert.Options{})
	case "verify-trees":
		report, err := treeconvert.Verify(ctx, db)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "verified %d projects, %d commits, %d directories, %d files; %d trees rehashed; %d mismatches\n",
			report.Projects, report.Commits, report.Pairs, report.Files, report.Rehashed, report.Mismatches)
		for _, d := range report.Details {
			_, _ = fmt.Fprintln(out, "  "+d)
		}
		if !report.OK() {
			return fmt.Errorf("%d mismatches", report.Mismatches)
		}
		return nil
	default:
		return fmt.Errorf("unknown action %q (expected up, down, convert-trees or verify-trees)", action)
	}
}
