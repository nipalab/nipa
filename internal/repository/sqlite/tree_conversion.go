package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	database "github.com/nipalab/nipa/db"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/treeconvert"
)

// MigrateUp applies every pending sqlite migration and then converts the
// tree storage onto the immutable tree tables (ConvertTrees), so a database
// it returns from is ready to serve. On a converted database (and on a new
// one, which the migration marks converted) the conversion is one read.
func MigrateUp(ctx context.Context, db *sql.DB, opts treeconvert.Options) error {
	if err := database.MigrateUp(db, "sqlite3"); err != nil {
		return err
	}
	return ConvertTrees(ctx, db, opts)
}

// TreeConversionDone reports whether the database is fully converted.
func TreeConversionDone(ctx context.Context, db *sql.DB) (bool, error) {
	done, err := sqlcSqlite.New(db).TreeConversionDone(ctx)
	if err != nil {
		return false, fmt.Errorf("treeconvert: read state: %w", err)
	}
	return done, nil
}

// ConvertTrees runs the tree conversion (internal/treeconvert) on sqlite. It
// takes no lock: the free server is a single instance, its write
// transactions are immediate, and a second converter running anyway fails a
// batch on the trees the first one stored instead of storing them twice.
func ConvertTrees(ctx context.Context, db *sql.DB, opts treeconvert.Options) error {
	return treeconvert.Convert(ctx, treeDialect{db: db}, opts)
}

// VerifyTrees compares every converted commit of the given projects (all
// converted projects when none is given) with the frozen old tables
// (treeconvert.Verify).
func VerifyTrees(ctx context.Context, db *sql.DB, projectIDs ...int64) (treeconvert.VerifyReport, error) {
	return treeconvert.Verify(ctx, oldTreeReader{db: db, q: sqlcSqlite.New(db)}, NewBranchRepository(db), projectIDs...)
}

// treeDialect runs the conversion's statements on sqlite.
type treeDialect struct {
	db *sql.DB
}

var _ treeconvert.Dialect = treeDialect{}

func (d treeDialect) q() *sqlcSqlite.Queries { return sqlcSqlite.New(d.db) }

func (d treeDialect) Done(ctx context.Context) (bool, error) {
	return d.q().TreeConversionDone(ctx)
}

func (d treeDialect) PendingProjects(ctx context.Context) ([]int64, error) {
	return d.q().TreeConversionPendingProjects(ctx)
}

func (d treeDialect) ProjectCommits(ctx context.Context, projectID int64) ([]treeconvert.Commit, error) {
	rows, err := d.q().TreeConversionProjectCommits(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]treeconvert.Commit, len(rows))
	for i, row := range rows {
		out[i] = treeconvert.Commit{ID: row.ID, TreeID: row.TreeID}
	}
	return out, nil
}

func (d treeDialect) NodeHashes(ctx context.Context, ids []int64) ([]treeconvert.NodeHash, error) {
	rows, err := d.q().TreeConversionNodeHashes(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]treeconvert.NodeHash, len(rows))
	for i, row := range rows {
		out[i] = treeconvert.NodeHash{ID: row.ID, Hash: row.Hash}
	}
	return out, nil
}

func hexArray(values [][]byte) (string, error) {
	hexes := make([]string, len(values))
	for i, v := range values {
		hexes[i] = fmt.Sprintf("%x", v)
	}
	return jsonPayload(hexes)
}

func nullIDs(ids []int64) []sql.NullInt64 {
	out := make([]sql.NullInt64, len(ids))
	for i, id := range ids {
		out[i] = sql.NullInt64{Int64: id, Valid: true}
	}
	return out
}

func (d treeDialect) ResolveHashes(ctx context.Context, hashes [][]byte) ([]treeconvert.Resolved, error) {
	payload, err := hexArray(hashes)
	if err != nil {
		return nil, err
	}
	rows, err := d.q().TreeConversionResolveHashes(ctx, payload)
	if err != nil {
		return nil, err
	}
	out := make([]treeconvert.Resolved, len(rows))
	for i, row := range rows {
		out[i] = treeconvert.Resolved{Hash: row.Hash, ID: row.ID}
	}
	return out, nil
}

func (d treeDialect) Children(ctx context.Context, parentIDs []int64) ([]treeconvert.Child, error) {
	rows, err := d.q().TreeConversionChildren(ctx, nullIDs(parentIDs))
	if err != nil {
		return nil, err
	}
	out := make([]treeconvert.Child, len(rows))
	for i, row := range rows {
		out[i] = treeconvert.Child{ParentID: row.ParentID, Name: row.Name, Hash: row.Hash, Mode: row.Mode}
	}
	return out, nil
}

func (d treeDialect) Begin(ctx context.Context, projectID int64) (treeconvert.Tx, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	q := sqlcSqlite.New(tx)
	return &treeDialectTx{Tx: tx, q: q, store: NewTreeStore(q, projectID)}, nil
}

// Finish marks the conversion done once no commit belongs to an unconverted
// project. commits.tree_id keeps its (unenforced) declaration: see migration
// 000033_tree_listings.
func (d treeDialect) Finish(ctx context.Context) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcSqlite.New(tx)
	left, err := q.TreeConversionUnconvertedCommits(ctx)
	if err != nil {
		return err
	}
	if left > 0 {
		return fmt.Errorf("%d commits belong to projects that are not converted (was a project created during the conversion?)", left)
	}
	if err := q.TreeConversionFinish(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

// treeDialectTx is one write transaction of the sqlite conversion.
type treeDialectTx struct {
	*sql.Tx
	q     *sqlcSqlite.Queries
	store *TreeStore
}

func (t *treeDialectTx) Store() treestore.Store { return t.store }

func (t *treeDialectTx) Files(ctx context.Context, treeIDs []int64) ([]treeconvert.File, error) {
	rows, err := t.q.TreeConversionFiles(ctx, nullIDs(treeIDs))
	if err != nil {
		return nil, err
	}
	out := make([]treeconvert.File, len(rows))
	for i, row := range rows {
		out[i] = treeconvert.File{TreeID: row.TreeID, ID: row.ID, Name: row.Name, Mode: row.Mode, Hash: row.Hash,
			SizeBytes: row.SizeBytes, IsBinary: row.IsBinary, Encoding: row.Encoding}
	}
	return out, nil
}

func (t *treeDialectTx) FileChunks(ctx context.Context, treeIDs []int64) ([]treeconvert.FileChunk, error) {
	rows, err := t.q.TreeConversionFileChunks(ctx, nullIDs(treeIDs))
	if err != nil {
		return nil, err
	}
	out := make([]treeconvert.FileChunk, len(rows))
	for i, row := range rows {
		out[i] = treeconvert.FileChunk{FileID: row.FileID, ChunkIndex: row.ChunkIndex, ChunkHash: row.ChunkHash}
	}
	return out, nil
}

func (t *treeDialectTx) RewriteCommits(ctx context.Context, projectID int64, rows []treeconvert.CommitTree) (int64, error) {
	saved := make([][3]int64, len(rows))
	ids := make([]int64, len(rows))
	for i, r := range rows {
		saved[i] = [3]int64{r.CommitID, r.OldTreeID, r.NewTreeID}
		ids[i] = r.CommitID
	}
	payload, err := jsonPayload(saved)
	if err != nil {
		return 0, err
	}
	if err := t.q.TreeConversionSaveCommits(ctx, payload); err != nil {
		return 0, err
	}
	idPayload, err := jsonPayload(ids)
	if err != nil {
		return 0, err
	}
	return t.q.TreeConversionRewriteCommits(ctx, sqlcSqlite.TreeConversionRewriteCommitsParams{ProjectID: projectID, CommitIds: idPayload})
}

func (t *treeDialectTx) MarkProject(ctx context.Context, stats treeconvert.Stats) error {
	return t.q.TreeConversionMarkProject(ctx, sqlcSqlite.TreeConversionMarkProjectParams{
		ProjectID: stats.ProjectID,
		Commits:   int64(stats.Commits),
		Trees:     int64(stats.Trees),
		Contents:  int64(stats.Contents),
		Rehashed:  int64(stats.Rehashed),
	})
}

// oldTreeReader runs the old sqlite tree readers over the frozen tables, for
// the verifier.
type oldTreeReader struct {
	db *sql.DB
	q  *sqlcSqlite.Queries
}

func (o oldTreeReader) ConvertedProjects(ctx context.Context) ([]int64, error) {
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

func (o oldTreeReader) ConvertedCommits(ctx context.Context, projectID int64) ([]treeconvert.ConvertedCommit, error) {
	rows, err := o.q.TreeConversionCommits(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]treeconvert.ConvertedCommit, len(rows))
	for i, row := range rows {
		out[i] = treeconvert.ConvertedCommit{ID: row.ID, TreeID: row.TreeID, OldTreeID: row.OldTreeID}
	}
	return out, nil
}

func (o oldTreeReader) OldRootHash(ctx context.Context, id int64) ([]byte, error) {
	row, err := o.q.TreeNodeGet(ctx, id)
	if err != nil {
		return nil, err
	}
	return row.Hash, nil
}

func (o oldTreeReader) ReadOld(ctx context.Context, refs []int64) (treeconvert.OldLevel, error) {
	out := treeconvert.OldLevel{
		Files:    map[int64][]treeconvert.OldFile{},
		Children: map[int64][]treeconvert.OldDir{},
		Chunks:   map[int64][]treeconvert.OldChunk{},
	}
	files, err := o.q.FileListByTrees(ctx, refs)
	if err != nil {
		return out, err
	}
	contentSeen := map[int64]bool{}
	var contentIDs []sql.NullInt64
	for _, f := range files {
		out.Files[f.RefID] = append(out.Files[f.RefID], treeconvert.OldFile{ID: f.ID, Name: f.Name, Mode: f.Mode, Hash: f.Hash,
			SizeBytes: f.SizeBytes, IsBinary: f.IsBinary, Encoding: f.Encoding})
		if !contentSeen[f.TreeID.Int64] {
			contentSeen[f.TreeID.Int64] = true
			contentIDs = append(contentIDs, f.TreeID)
		}
	}
	children, err := o.q.TreeNodeListChildrenByTrees(ctx, refs)
	if err != nil {
		return out, err
	}
	for _, c := range children {
		out.Children[c.RefID] = append(out.Children[c.RefID], treeconvert.OldDir{ID: c.ID, Name: c.Name, Mode: c.Mode, Hash: c.Hash})
	}
	if len(contentIDs) > 0 {
		chunks, err := o.q.ChunkListByContentTrees(ctx, contentIDs)
		if err != nil {
			return out, err
		}
		for _, c := range chunks {
			out.Chunks[c.FileID] = append(out.Chunks[c.FileID], treeconvert.OldChunk{Hash: c.Hash, SizeBytes: c.SizeBytes})
		}
	}
	return out, nil
}
