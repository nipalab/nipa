package treeconvert

import (
	"context"
	"database/sql"

	"github.com/nipalab/nipa/ee/repository/postgres"
	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	shared "github.com/nipalab/nipa/internal/treeconvert"
)

// VerifyReport is what Verify compared.
type VerifyReport = shared.VerifyReport

// Verify compares every converted commit of the given projects (all converted
// projects when none is given) with the frozen old tables (see
// internal/treeconvert.Verify).
func Verify(ctx context.Context, db *sql.DB, projectIDs ...int64) (VerifyReport, error) {
	return shared.Verify(ctx, oldTrees{db: db, q: sqlcPostgres.New(db)}, postgres.NewBranchRepository(db), projectIDs...)
}

// oldTrees runs the old postgres tree readers over the frozen tables.
type oldTrees struct {
	db *sql.DB
	q  *sqlcPostgres.Queries
}

func (o oldTrees) ConvertedProjects(ctx context.Context) ([]int64, error) {
	rows, err := o.db.QueryContext(ctx, `SELECT project_id FROM tree_conversion_projects ORDER BY project_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (o oldTrees) ConvertedCommits(ctx context.Context, projectID int64) ([]shared.ConvertedCommit, error) {
	rows, err := o.q.TreeConversionCommits(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]shared.ConvertedCommit, len(rows))
	for i, row := range rows {
		out[i] = shared.ConvertedCommit{ID: row.ID, TreeID: row.TreeID, OldTreeID: row.OldTreeID}
	}
	return out, nil
}

func (o oldTrees) OldRootHash(ctx context.Context, id int64) ([]byte, error) {
	row, err := o.q.TreeNodeGet(ctx, id)
	if err != nil {
		return nil, err
	}
	return row.Hash, nil
}

func (o oldTrees) ReadOld(ctx context.Context, refs []int64) (shared.OldLevel, error) {
	out := shared.OldLevel{
		Files:    map[int64][]shared.OldFile{},
		Children: map[int64][]shared.OldDir{},
		Chunks:   map[int64][]shared.OldChunk{},
	}
	files, err := o.q.FileListByTrees(ctx, refs)
	if err != nil {
		return out, err
	}
	contentSeen := map[int64]bool{}
	var contentIDs []int64
	for _, f := range files {
		out.Files[f.RefID] = append(out.Files[f.RefID], shared.OldFile{ID: f.ID, Name: f.Name, Mode: f.Mode, Hash: f.Hash,
			SizeBytes: f.SizeBytes, IsBinary: f.IsBinary, Encoding: f.Encoding})
		if !contentSeen[f.TreeID.Int64] {
			contentSeen[f.TreeID.Int64] = true
			contentIDs = append(contentIDs, f.TreeID.Int64)
		}
	}
	children, err := o.q.TreeNodeListChildrenByTrees(ctx, refs)
	if err != nil {
		return out, err
	}
	for _, c := range children {
		out.Children[c.RefID] = append(out.Children[c.RefID], shared.OldDir{ID: c.ID, Name: c.Name, Mode: c.Mode, Hash: c.Hash})
	}
	if len(contentIDs) > 0 {
		chunks, err := o.q.ChunkListByContentTrees(ctx, contentIDs)
		if err != nil {
			return out, err
		}
		for _, c := range chunks {
			out.Chunks[c.FileID] = append(out.Chunks[c.FileID], shared.OldChunk{Hash: c.Hash, SizeBytes: c.SizeBytes})
		}
	}
	return out, nil
}
