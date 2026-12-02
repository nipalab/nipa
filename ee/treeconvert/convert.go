// Package treeconvert moves an enterprise database from the old tree layout
// (tree_nodes / files / file_chunks) onto the immutable per-project tree
// tables (trees / file_contents / content_chunks). The conversion itself, its
// guarantees and its verifier are dialect-neutral and live in
// internal/treeconvert; this package runs them on postgres: it provides the
// postgres statements, the session advisory lock that serializes instances
// starting together, and finishes the schema (commits.tree_id gets its
// foreign key to trees). ee/db.MigrateUp runs it between the tree listings
// migration and the one that drops the old tables, under that lock.
//
// Enterprise Edition: see ee/LICENSE.
package treeconvert

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/lib/pq"

	"github.com/nipalab/nipa/ee/repository/postgres"
	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treestore"
	shared "github.com/nipalab/nipa/internal/treeconvert"
)

// lockKey is the session advisory lock held while converting or upgrading
// ("NIPTREE").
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

func (o Options) logger() *slog.Logger {
	if o.Logger == nil {
		return slog.Default()
	}
	return o.Logger
}

// Stats is what one project's conversion did.
type Stats = shared.Stats

// Done reports whether the database is fully converted. It needs the schema
// at the tree listings version (the drop removes the state).
func Done(ctx context.Context, db *sql.DB) (bool, error) {
	done, err := dialect{db: db}.Done(ctx)
	if err != nil {
		return false, fmt.Errorf("treeconvert: read state: %w", err)
	}
	return done, nil
}

// Lock takes the conversion's session advisory lock on a connection of its
// own and returns its release. Instances starting together wait here for the
// one converting or upgrading.
func Lock(ctx context.Context, db *sql.DB, log *slog.Logger) (release func(), err error) {
	if log == nil {
		log = slog.Default()
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("treeconvert: connection: %w", err)
	}
	var locked bool
	err = conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&locked)
	if err == nil && !locked {
		log.Info("tree conversion: waiting for the conversion lock (another instance is converting or upgrading)")
		_, err = conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, lockKey)
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("treeconvert: lock: %w", err)
	}
	return func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockKey)
		_ = conn.Close()
	}, nil
}

// Convert converts every project that is not converted yet and finishes the
// conversion, on a database at the tree listings version. It returns at once
// on a converted database; while another instance converts, it waits for it.
func Convert(ctx context.Context, db *sql.DB, opts Options) error {
	if done, err := Done(ctx, db); err != nil || done {
		return err
	}
	release, err := Lock(ctx, db, opts.logger())
	if err != nil {
		return err
	}
	defer release()
	return ConvertLocked(ctx, db, opts)
}

// ConvertLocked is Convert for a caller that holds Lock. Another instance
// may have finished while this one waited: the shared conversion checks
// again before it starts.
func ConvertLocked(ctx context.Context, db *sql.DB, opts Options) error {
	return shared.Convert(ctx, dialect{db: db}, shared.Options{Logger: opts.logger(), DirBatch: opts.DirBatch, AfterBatch: opts.afterBatch})
}

// The conversion's and the verifier's statements. They read the old tables
// (and the conversion state), which the schema of the sqlc inputs no longer
// has, so they are written by hand and kept in step with the sqlite ones
// (internal/repository/sqlite/tree_conversion.go): the same names, rows and
// order. Id and hash lists are arrays.
const (
	convDone = `SELECT done_at IS NOT NULL FROM tree_conversion WHERE id = 1`

	convPendingProjects = `SELECT p.id
FROM projects p
WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_projects t WHERE t.project_id = p.id)
ORDER BY p.id`

	convProjectCommits = `SELECT id, tree_id FROM commits WHERE project_id = $1 ORDER BY id`

	convNodeHashes = `SELECT id, hash FROM tree_nodes WHERE id = ANY($1::bigint[])`

	// convResolveHashes resolves hashes the way the old readers did: the
	// lowest tree_nodes id with the hash that owns files or child rows, in
	// any project. A hash without such a node read as an empty directory and
	// has no row here.
	convResolveHashes = `SELECT h.hash, x.id
FROM unnest($1::bytea[]) AS h(hash)
CROSS JOIN LATERAL (
    SELECT content.id
    FROM tree_nodes content
    WHERE content.hash = h.hash
      AND (
          EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
          OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
      )
    ORDER BY content.id
    LIMIT 1
) x`

	convChildren = `SELECT parent_tree_id, name, hash, mode
FROM tree_nodes
WHERE parent_tree_id = ANY($1::bigint[])
ORDER BY parent_tree_id, name`

	convFiles = `SELECT tree_id, id, name, mode, hash, size_bytes, is_binary, encoding
FROM files
WHERE tree_id = ANY($1::bigint[])
ORDER BY tree_id, name`

	// convFileChunks left joins the chunk row: a link to a row that is gone
	// comes back with a NULL hash and fails the conversion instead of
	// shortening a file.
	convFileChunks = `SELECT fc.file_id, fc.chunk_index, c.hash
FROM files f
JOIN file_chunks fc ON fc.file_id = f.id
LEFT JOIN chunks c ON c.id = fc.chunk_id
WHERE f.tree_id = ANY($1::bigint[])
ORDER BY fc.file_id, fc.chunk_index`

	convSaveCommits = `INSERT INTO tree_conversion_commits (commit_id, old_tree_id)
SELECT i.commit_id, i.old_tree_id
FROM unnest($1::bigint[], $2::bigint[]) AS i(commit_id, old_tree_id)
ON CONFLICT (commit_id) DO NOTHING`

	convRewriteCommits = `UPDATE commits c
SET tree_id = i.tree_id
FROM unnest($1::bigint[], $2::bigint[]) AS i(commit_id, tree_id)
WHERE c.id = i.commit_id AND c.project_id = $3`

	convMarkProject = `INSERT INTO tree_conversion_projects (project_id, commits, trees, contents, rehashed)
VALUES ($1, $2, $3, $4, $5)`

	convUnconvertedCommits = `SELECT COUNT(*)
FROM commits c
WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_projects t WHERE t.project_id = c.project_id)`

	convFinish = `UPDATE tree_conversion SET done_at = now() WHERE id = 1`

	convConvertedProjects = `SELECT project_id FROM tree_conversion_projects ORDER BY project_id`

	convConvertedCommits = `SELECT c.id, c.tree_id, l.old_tree_id
FROM commits c
JOIN tree_conversion_commits l ON l.commit_id = c.id
WHERE c.project_id = $1
ORDER BY c.id`

	// The old batched readers, for the verifier: each requested tree_nodes
	// id is a "ref", resolved to its content node (the lowest id sharing the
	// hash that owns files or children, in any project) exactly as the
	// readers before the conversion did; rows carry the ref.
	oldChildrenByTrees = `SELECT ref.id, t.id, t.name, t.mode, t.hash
FROM tree_nodes ref
CROSS JOIN LATERAL (
    SELECT content.id
    FROM tree_nodes content
    WHERE content.hash = ref.hash
      AND (
          EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
          OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
      )
    ORDER BY content.id
    LIMIT 1
) x
JOIN tree_nodes t ON t.parent_tree_id = x.id
WHERE ref.id = ANY($1::bigint[])
ORDER BY ref.id, t.name`

	oldFilesByTrees = `SELECT ref.id, f.tree_id, f.id, f.name, f.mode, f.hash, f.size_bytes, f.is_binary, f.encoding
FROM tree_nodes ref
CROSS JOIN LATERAL (
    SELECT content.id
    FROM tree_nodes content
    WHERE content.hash = ref.hash
      AND (
          EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
          OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
      )
    ORDER BY content.id
    LIMIT 1
) x
JOIN files f ON f.tree_id = x.id
WHERE ref.id = ANY($1::bigint[])
ORDER BY ref.id, f.name`

	// oldChunksByContentTrees takes the content node ids oldFilesByTrees
	// returned as files.tree_id, so the refs are not resolved twice.
	oldChunksByContentTrees = `SELECT file_chunks.file_id, chunks.hash, chunks.size_bytes
FROM files f
JOIN file_chunks ON file_chunks.file_id = f.id
JOIN chunks ON chunks.id = file_chunks.chunk_id
WHERE f.tree_id = ANY($1::bigint[])
ORDER BY f.tree_id, f.name, file_chunks.chunk_index`
)

// queryer is a database or a transaction.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// scanRows runs a query and scans every row.
func scanRows(ctx context.Context, q queryer, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func int64List(ctx context.Context, q queryer, query string, args ...any) ([]int64, error) {
	var out []int64
	err := scanRows(ctx, q, func(rows *sql.Rows) error {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		out = append(out, id)
		return nil
	}, query, args...)
	return out, err
}

// dialect runs the conversion's statements on postgres.
type dialect struct {
	db *sql.DB
}

var _ shared.Dialect = dialect{}

func (d dialect) Done(ctx context.Context) (bool, error) {
	var done bool
	err := d.db.QueryRowContext(ctx, convDone).Scan(&done)
	return done, err
}

func (d dialect) PendingProjects(ctx context.Context) ([]int64, error) {
	return int64List(ctx, d.db, convPendingProjects)
}

func (d dialect) ProjectCommits(ctx context.Context, projectID int64) ([]shared.Commit, error) {
	var out []shared.Commit
	err := scanRows(ctx, d.db, func(rows *sql.Rows) error {
		var c shared.Commit
		if err := rows.Scan(&c.ID, &c.TreeID); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, convProjectCommits, projectID)
	return out, err
}

func (d dialect) NodeHashes(ctx context.Context, ids []int64) ([]shared.NodeHash, error) {
	var out []shared.NodeHash
	err := scanRows(ctx, d.db, func(rows *sql.Rows) error {
		var n shared.NodeHash
		if err := rows.Scan(&n.ID, &n.Hash); err != nil {
			return err
		}
		out = append(out, n)
		return nil
	}, convNodeHashes, pq.Array(ids))
	return out, err
}

func (d dialect) ResolveHashes(ctx context.Context, hashes [][]byte) ([]shared.Resolved, error) {
	var out []shared.Resolved
	err := scanRows(ctx, d.db, func(rows *sql.Rows) error {
		var r shared.Resolved
		if err := rows.Scan(&r.Hash, &r.ID); err != nil {
			return err
		}
		out = append(out, r)
		return nil
	}, convResolveHashes, pq.Array(hashes))
	return out, err
}

func (d dialect) Children(ctx context.Context, parentIDs []int64) ([]shared.Child, error) {
	var out []shared.Child
	err := scanRows(ctx, d.db, func(rows *sql.Rows) error {
		var c shared.Child
		if err := rows.Scan(&c.ParentID, &c.Name, &c.Hash, &c.Mode); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, convChildren, pq.Array(parentIDs))
	return out, err
}

func (d dialect) Begin(ctx context.Context, projectID int64) (shared.Tx, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &dialectTx{Tx: tx, store: postgres.NewTreeStore(sqlcPostgres.New(tx), projectID)}, nil
}

// Finish adds the commits.tree_id foreign key to trees and marks the
// conversion done, once no commit belongs to an unconverted project.
func (d dialect) Finish(ctx context.Context) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var left int64
	if err := tx.QueryRowContext(ctx, convUnconvertedCommits).Scan(&left); err != nil {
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
	if _, err := tx.ExecContext(ctx, convFinish); err != nil {
		return err
	}
	return tx.Commit()
}

// dialectTx is one write transaction of the postgres conversion.
type dialectTx struct {
	*sql.Tx
	store postgres.TreeStore
}

func (t *dialectTx) Store() treestore.Store { return t.store }

func (t *dialectTx) Files(ctx context.Context, treeIDs []int64) ([]shared.File, error) {
	var out []shared.File
	err := scanRows(ctx, t.Tx, func(rows *sql.Rows) error {
		var f shared.File
		if err := rows.Scan(&f.TreeID, &f.ID, &f.Name, &f.Mode, &f.Hash, &f.SizeBytes, &f.IsBinary, &f.Encoding); err != nil {
			return err
		}
		out = append(out, f)
		return nil
	}, convFiles, pq.Array(treeIDs))
	return out, err
}

func (t *dialectTx) FileChunks(ctx context.Context, treeIDs []int64) ([]shared.FileChunk, error) {
	var out []shared.FileChunk
	err := scanRows(ctx, t.Tx, func(rows *sql.Rows) error {
		var c shared.FileChunk
		if err := rows.Scan(&c.FileID, &c.ChunkIndex, &c.ChunkHash); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, convFileChunks, pq.Array(treeIDs))
	return out, err
}

func (t *dialectTx) RewriteCommits(ctx context.Context, projectID int64, rows []shared.CommitTree) (int64, error) {
	commitIDs := make([]int64, len(rows))
	oldIDs := make([]int64, len(rows))
	newIDs := make([]int64, len(rows))
	for i, r := range rows {
		commitIDs[i], oldIDs[i], newIDs[i] = r.CommitID, r.OldTreeID, r.NewTreeID
	}
	if _, err := t.ExecContext(ctx, convSaveCommits, pq.Array(commitIDs), pq.Array(oldIDs)); err != nil {
		return 0, err
	}
	res, err := t.ExecContext(ctx, convRewriteCommits, pq.Array(commitIDs), pq.Array(newIDs), projectID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (t *dialectTx) MarkProject(ctx context.Context, stats shared.Stats) error {
	_, err := t.ExecContext(ctx, convMarkProject, stats.ProjectID, int64(stats.Commits), int64(stats.Trees),
		int64(stats.Contents), int64(stats.Rehashed))
	return err
}

// hashOf copies a stored hash; a malformed one compares unequal instead of
// panicking.
func hashOf(b []byte) domain.Hash {
	var h domain.Hash
	copy(h[:], b)
	return h
}
