// Command migrate applies or reverts the free server's sqlite schema, and runs
// or verifies the one-time tree storage conversion of a database upgrading
// from before the tree redesign.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	database "github.com/nipalab/nipa/db"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/treeconvert"
)

func main() {
	if err := execute(context.Background(), os.Args[1:], os.Stdout); err != nil {
		log.Fatal(err)
	}
}

// execute parses the flags, opens the database and runs the action.
func execute(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	dialect := flags.String("dialect", "sqlite3", "database dialect: sqlite3 (postgres: ee/cmd/migrate)")
	dsn := flags.String("dsn", "nipa.db", "sqlite file path")
	action := flags.String("action", "up", "up (schema, with the tree conversion and its verifier before the old tree tables are dropped), down, convert-trees or verify-trees")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *dialect != "sqlite3" {
		return fmt.Errorf("unsupported dialect %q (the enterprise postgres schema is migrated by ee/cmd/migrate)", *dialect)
	}
	db, err := database.OpenSQLite(*dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Printf("close database: %v", err)
		}
	}()
	if err := run(ctx, db, *action, out); err != nil {
		return fmt.Errorf("migrate %s: %w", *action, err)
	}
	log.Printf("migrate %s completed", *action)
	return nil
}

// run performs one action.
//   - up: the newest schema, with the tree conversion and its verifier
//     before the migration that drops the old tree tables (sqlite.MigrateUp);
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
		return sqlite.MigrateUp(ctx, db, treeconvert.Options{})
	case "down":
		return database.MigrateDown(db, "sqlite3")
	case "convert-trees":
		state, err := database.MigrateToTreeListings(ctx, db)
		if err != nil {
			return err
		}
		if state.Dropped {
			_, _ = fmt.Fprintf(out, "the old tree tables are dropped (schema version %d): nothing to convert\n", state.Version)
			return nil
		}
		return sqlite.ConvertTrees(ctx, db, treeconvert.Options{})
	case "verify-trees":
		version, _, err := database.SchemaVersion(db)
		if err != nil {
			return err
		}
		switch {
		case version >= database.DropOldTreeTablesVersion:
			_, _ = fmt.Fprintf(out, "the old tree tables are dropped (schema version %d): nothing to verify\n", version)
			return nil
		case version < database.TreeListingsVersion:
			return fmt.Errorf("schema version %d has no tree tables yet: run -action convert-trees first", version)
		}
		report, err := sqlite.VerifyTrees(ctx, db)
		if err != nil {
			return err
		}
		return printReport(out, report)
	default:
		return fmt.Errorf("unknown action %q (expected up, down, convert-trees or verify-trees)", action)
	}
}

// printReport prints a verifier report and fails on any mismatch.
func printReport(out io.Writer, report treeconvert.VerifyReport) error {
	_, _ = fmt.Fprintf(out, "verified %d projects, %d commits, %d directories, %d files; %d trees rehashed; %d mismatches\n",
		report.Projects, report.Commits, report.Pairs, report.Files, report.Rehashed, report.Mismatches)
	for _, d := range report.Details {
		_, _ = fmt.Fprintln(out, "  "+d)
	}
	if !report.OK() {
		return fmt.Errorf("%d mismatches", report.Mismatches)
	}
	return nil
}
