// Package treeconvert moves an enterprise database from the old tree layout
// (tree_nodes / files / file_chunks) onto the immutable per-project tree
// tables (trees / file_contents / content_chunks). The conversion itself, its
// guarantees and its verifier are dialect-neutral and live in
// internal/treeconvert; this package runs them on postgres: it provides the
// postgres statements, holds a session advisory lock so instances starting
// together convert once, and finishes the schema (commits.tree_id gets its
// foreign key to trees). It runs once, after the schema migration and before
// the server serves (ee/db.MigrateUp).
//
// Enterprise Edition: see ee/LICENSE.
package treeconvert

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/nipalab/nipa/ee/repository/postgres"
	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treestore"
	shared "github.com/nipalab/nipa/internal/treeconvert"
)

// lockKey is the session advisory lock held while converting ("NIPTREE").
const lockKey int64 = 0x4e495054524545

// Options tunes a conversion. The zero value is the production setting.
type Options struct {
	Logger *slog.Logger
	// DirBatch is the number of directories written per transaction; zero
	// uses the default.
	DirBatch int
	// afterBatch, when set (tests), runs after every committed batch; an
	// error aborts the conversion there, as a crash would.
	afterBatch func(projectID int64, batch int) error
}

// Stats is what one project's conversion did.
type Stats = shared.Stats

// Done reports whether the database is fully converted.
func Done(ctx context.Context, db *sql.DB) (bool, error) {
	done, err := sqlcPostgres.New(db).TreeConversionDone(ctx)
	if err != nil {
		return false, fmt.Errorf("treeconvert: read state: %w", err)
	}
	return done, nil
}

// Convert converts every project that is not converted yet and finishes the
// conversion. It returns at once on a converted database; while another
// instance converts, it waits for it.
func Convert(ctx context.Context, db *sql.DB, opts Options) error {
	if done, err := Done(ctx, db); err != nil || done {
		return err
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("treeconvert: connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	log.Info("tree conversion: waiting for the conversion lock")
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		return fmt.Errorf("treeconvert: lock: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockKey)
	}()
	// Another instance may have finished while this one waited (the shared
	// conversion checks again before it starts).
	return shared.Convert(ctx, dialect{db: db}, shared.Options{Logger: log, DirBatch: opts.DirBatch, AfterBatch: opts.afterBatch})
}

// dialect runs the conversion's statements on postgres.
type dialect struct {
	db *sql.DB
}

var _ shared.Dialect = dialect{}

func (d dialect) Done(ctx context.Context) (bool, error) {
	return sqlcPostgres.New(d.db).TreeConversionDone(ctx)
}

func (d dialect) PendingProjects(ctx context.Context) ([]int64, error) {
	return sqlcPostgres.New(d.db).TreeConversionPendingProjects(ctx)
}

func (d dialect) ProjectCommits(ctx context.Context, projectID int64) ([]shared.Commit, error) {
	rows, err := sqlcPostgres.New(d.db).TreeConversionProjectCommits(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]shared.Commit, len(rows))
	for i, row := range rows {
		out[i] = shared.Commit{ID: row.ID, TreeID: row.TreeID}
	}
	return out, nil
}

func (d dialect) NodeHashes(ctx context.Context, ids []int64) ([]shared.NodeHash, error) {
	rows, err := sqlcPostgres.New(d.db).TreeConversionNodeHashes(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]shared.NodeHash, len(rows))
	for i, row := range rows {
		out[i] = shared.NodeHash{ID: row.ID, Hash: row.Hash}
	}
	return out, nil
}

func (d dialect) ResolveHashes(ctx context.Context, hashes [][]byte) ([]shared.Resolved, error) {
	rows, err := sqlcPostgres.New(d.db).TreeConversionResolveHashes(ctx, hashes)
	if err != nil {
		return nil, err
	}
	out := make([]shared.Resolved, len(rows))
	for i, row := range rows {
		out[i] = shared.Resolved{Hash: row.Hash, ID: row.ID}
	}
	return out, nil
}

func (d dialect) Children(ctx context.Context, parentIDs []int64) ([]shared.Child, error) {
	rows, err := sqlcPostgres.New(d.db).TreeConversionChildren(ctx, parentIDs)
	if err != nil {
		return nil, err
	}
	out := make([]shared.Child, len(rows))
	for i, row := range rows {
		out[i] = shared.Child{ParentID: row.ParentID, Name: row.Name, Hash: row.Hash, Mode: row.Mode}
	}
	return out, nil
}

func (d dialect) Begin(ctx context.Context, projectID int64) (shared.Tx, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	q := sqlcPostgres.New(tx)
	return &dialectTx{Tx: tx, q: q, store: postgres.NewTreeStore(q, projectID)}, nil
}

// Finish adds the commits.tree_id foreign key to trees and marks the
// conversion done, once no commit belongs to an unconverted project.
func (d dialect) Finish(ctx context.Context) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcPostgres.New(tx)
	left, err := q.TreeConversionUnconvertedCommits(ctx)
	if err != nil {
		return err
	}
	if left > 0 {
		return fmt.Errorf("%d commits belong to projects that are not converted (was a project created during the conversion?)", left)
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'commits_tree_id_fkey' AND conrelid = 'commits'::regclass)`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE commits ADD CONSTRAINT commits_tree_id_fkey FOREIGN KEY (tree_id) REFERENCES trees(id)`); err != nil {
			return fmt.Errorf("commits foreign key: %w", err)
		}
	}
	if err := q.TreeConversionFinish(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

// dialectTx is one write transaction of the postgres conversion.
type dialectTx struct {
	*sql.Tx
	q     *sqlcPostgres.Queries
	store postgres.TreeStore
}

func (t *dialectTx) Store() treestore.Store { return t.store }

func (t *dialectTx) Files(ctx context.Context, treeIDs []int64) ([]shared.File, error) {
	rows, err := t.q.TreeConversionFiles(ctx, treeIDs)
	if err != nil {
		return nil, err
	}
	out := make([]shared.File, len(rows))
	for i, row := range rows {
		out[i] = shared.File{TreeID: row.TreeID, ID: row.ID, Name: row.Name, Mode: row.Mode, Hash: row.Hash,
			SizeBytes: row.SizeBytes, IsBinary: row.IsBinary, Encoding: row.Encoding}
	}
	return out, nil
}

func (t *dialectTx) FileChunks(ctx context.Context, treeIDs []int64) ([]shared.FileChunk, error) {
	rows, err := t.q.TreeConversionFileChunks(ctx, treeIDs)
	if err != nil {
		return nil, err
	}
	out := make([]shared.FileChunk, len(rows))
	for i, row := range rows {
		out[i] = shared.FileChunk{FileID: row.FileID, ChunkIndex: row.ChunkIndex, ChunkHash: row.ChunkHash}
	}
	return out, nil
}

func (t *dialectTx) RewriteCommits(ctx context.Context, projectID int64, rows []shared.CommitTree) (int64, error) {
	commitIDs := make([]int64, len(rows))
	oldIDs := make([]int64, len(rows))
	newIDs := make([]int64, len(rows))
	for i, r := range rows {
		commitIDs[i], oldIDs[i], newIDs[i] = r.CommitID, r.OldTreeID, r.NewTreeID
	}
	if err := t.q.TreeConversionSaveCommits(ctx, sqlcPostgres.TreeConversionSaveCommitsParams{CommitIds: commitIDs, OldTreeIds: oldIDs}); err != nil {
		return 0, err
	}
	return t.q.TreeConversionRewriteCommits(ctx, sqlcPostgres.TreeConversionRewriteCommitsParams{CommitIds: commitIDs, TreeIds: newIDs, ProjectID: projectID})
}

func (t *dialectTx) MarkProject(ctx context.Context, stats shared.Stats) error {
	return t.q.TreeConversionMarkProject(ctx, sqlcPostgres.TreeConversionMarkProjectParams{
		ProjectID: stats.ProjectID,
		Commits:   int64(stats.Commits),
		Trees:     int64(stats.Trees),
		Contents:  int64(stats.Contents),
		Rehashed:  int64(stats.Rehashed),
	})
}

// hashOf copies a stored hash; a malformed one compares unequal instead of
// panicking.
func hashOf(b []byte) domain.Hash {
	var h domain.Hash
	copy(h[:], b)
	return h
}
