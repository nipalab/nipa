package treeconvert

import (
	"context"
	"database/sql"

	"github.com/lib/pq"

	"github.com/nipalab/nipa/ee/repository/postgres"
	shared "github.com/nipalab/nipa/internal/treeconvert"
)

// VerifyReport is what Verify compared.
type VerifyReport = shared.VerifyReport

// Verify compares every converted commit of the given projects (all converted
// projects when none is given) with the old tables (see
// internal/treeconvert.Verify), on a database at the tree listings version.
func Verify(ctx context.Context, db *sql.DB, projectIDs ...int64) (VerifyReport, error) {
	return shared.Verify(ctx, NewOldTreeReader(db), postgres.NewBranchRepository(db), projectIDs...)
}

// oldTrees runs the old postgres tree readers over the old tables.
type oldTrees struct {
	db *sql.DB
}

// NewOldTreeReader reads the old tree tables the way the readers before the
// conversion did (treeconvert.OldTrees), on a database at the tree listings
// version. The verifier uses it, and the conversion tests build their
// old-layout histories over it.
func NewOldTreeReader(db *sql.DB) shared.OldTrees { return oldTrees{db: db} }

func (o oldTrees) ConvertedProjects(ctx context.Context) ([]int64, error) {
	return int64List(ctx, o.db, convConvertedProjects)
}

func (o oldTrees) ConvertedCommits(ctx context.Context, projectID int64) ([]shared.ConvertedCommit, error) {
	var out []shared.ConvertedCommit
	err := scanRows(ctx, o.db, func(rows *sql.Rows) error {
		var c shared.ConvertedCommit
		if err := rows.Scan(&c.ID, &c.TreeID, &c.OldTreeID); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, convConvertedCommits, projectID)
	return out, err
}

func (o oldTrees) OldRootHashes(ctx context.Context, ids []int64) (map[int64][]byte, error) {
	rows, err := dialect{db: o.db}.NodeHashes(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]byte, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Hash
	}
	return out, nil
}

func (o oldTrees) ReadOld(ctx context.Context, refs []int64) (shared.OldLevel, error) {
	out := shared.OldLevel{
		Files:    map[int64][]shared.OldFile{},
		Children: map[int64][]shared.OldDir{},
		Chunks:   map[int64][]shared.OldChunk{},
	}
	contentSeen := map[int64]bool{}
	var contentIDs []int64
	err := scanRows(ctx, o.db, func(rows *sql.Rows) error {
		var ref, content int64
		var f shared.OldFile
		if err := rows.Scan(&ref, &content, &f.ID, &f.Name, &f.Mode, &f.Hash, &f.SizeBytes, &f.IsBinary, &f.Encoding); err != nil {
			return err
		}
		out.Files[ref] = append(out.Files[ref], f)
		if !contentSeen[content] {
			contentSeen[content] = true
			contentIDs = append(contentIDs, content)
		}
		return nil
	}, oldFilesByTrees, pq.Array(refs))
	if err != nil {
		return out, err
	}
	err = scanRows(ctx, o.db, func(rows *sql.Rows) error {
		var ref int64
		var d shared.OldDir
		if err := rows.Scan(&ref, &d.ID, &d.Name, &d.Mode, &d.Hash); err != nil {
			return err
		}
		out.Children[ref] = append(out.Children[ref], d)
		return nil
	}, oldChildrenByTrees, pq.Array(refs))
	if err != nil || len(contentIDs) == 0 {
		return out, err
	}
	err = scanRows(ctx, o.db, func(rows *sql.Rows) error {
		var fileID int64
		var c shared.OldChunk
		if err := rows.Scan(&fileID, &c.Hash, &c.SizeBytes); err != nil {
			return err
		}
		out.Chunks[fileID] = append(out.Chunks[fileID], c)
		return nil
	}, oldChunksByContentTrees, pq.Array(contentIDs))
	return out, err
}
