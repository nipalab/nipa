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

// MigrateUp migrates the database to the newest schema with the tree
// conversion in between (internal/treeupgrade): up to the tree listings
// migration, then the conversion, then the verifier, and only when it passes
// the migration that drops the old tree tables and anything after it. On a
// database past that migration it is a plain migrate up.
func MigrateUp(ctx context.Context, db *sql.DB, opts treeconvert.Options) error {
	return database.MigrateUpGated(ctx, db, func(ctx context.Context) error {
		return treeconvert.Gate(ctx, opts.Logger,
			func(ctx context.Context) error { return ConvertTrees(ctx, db, opts) },
			func(ctx context.Context) (treeconvert.VerifyReport, error) { return VerifyTrees(ctx, db) })
	})
}

// TreeConversionDone reports whether the conversion is finished. It needs the
// schema at the tree listings version (the drop removes the state).
func TreeConversionDone(ctx context.Context, db *sql.DB) (bool, error) {
	done, err := treeDialect{db: db}.Done(ctx)
	if err != nil {
		return false, fmt.Errorf("treeconvert: read state: %w", err)
	}
	return done, nil
}

// ConvertTrees runs the tree conversion (internal/treeconvert) on a database
// at the tree listings version. It takes no lock: the free server is a single
// instance, its write transactions are immediate, and a second converter
// running anyway fails a batch on the trees the first one stored instead of
// storing them twice.
func ConvertTrees(ctx context.Context, db *sql.DB, opts treeconvert.Options) error {
	return treeconvert.Convert(ctx, treeDialect{db: db}, opts)
}

// VerifyTrees compares every converted commit of the given projects (all
// converted projects when none is given) with the old tables
// (treeconvert.Verify), on a database at the tree listings version.
func VerifyTrees(ctx context.Context, db *sql.DB, projectIDs ...int64) (treeconvert.VerifyReport, error) {
	return treeconvert.Verify(ctx, oldTreeReader{db: db}, NewBranchRepository(db), projectIDs...)
}

// The conversion's and the verifier's statements. They read the old tables
// (and the conversion state), which the schema of the sqlc inputs no longer
// has, so they are written by hand and kept in step with the postgres ones
// (ee/treeconvert): the same names, rows and order. Id and hash lists are
// JSON arrays (json_each).
const (
	convDone = `SELECT done_at IS NOT NULL FROM tree_conversion WHERE id = 1`

	convPendingProjects = `SELECT p.id
FROM projects p
WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_projects t WHERE t.project_id = p.id)
ORDER BY p.id`

	convProjectCommits = `SELECT id, tree_id FROM commits WHERE project_id = ?1 ORDER BY id`

	convNodeHashes = `SELECT id, hash FROM tree_nodes WHERE id IN (SELECT value FROM json_each(?1))`

	// convResolveHashes resolves the hashes of the JSON array of hex strings
	// the way the old readers did: the lowest tree_nodes id with the hash
	// that owns files or child rows, in any project. A hash without such a
	// node read as an empty directory and has no row here.
	convResolveHashes = `SELECT r.hash, r.id
FROM (
    SELECT unhex(h.value) AS hash,
           (SELECT content.id
            FROM tree_nodes content
            WHERE content.hash = unhex(h.value)
              AND (
                  EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
                  OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
              )
            ORDER BY content.id
            LIMIT 1) AS id
    FROM json_each(?1) h
) r
WHERE r.id IS NOT NULL`

	convChildren = `SELECT parent_tree_id, name, hash, mode
FROM tree_nodes
WHERE parent_tree_id IN (SELECT value FROM json_each(?1))
ORDER BY parent_tree_id, name`

	convFiles = `SELECT tree_id, id, name, mode, hash, size_bytes, is_binary, encoding
FROM files
WHERE tree_id IN (SELECT value FROM json_each(?1))
ORDER BY tree_id, name`

	// convFileChunks left joins the chunk row: a link to a row that is gone
	// comes back with a NULL hash and fails the conversion instead of
	// shortening a file.
	convFileChunks = `SELECT fc.file_id, fc.chunk_index, c.hash
FROM files f
JOIN file_chunks fc ON fc.file_id = f.id
LEFT JOIN chunks c ON c.id = fc.chunk_id
WHERE f.tree_id IN (SELECT value FROM json_each(?1))
ORDER BY fc.file_id, fc.chunk_index`

	// convSaveCommits takes a JSON array of [commit_id, old_tree_id,
	// new_tree_id] (SQLite has no UPDATE ... FROM a bound array, so the
	// rewrite reads the new root from here).
	convSaveCommits = `INSERT INTO tree_conversion_commits (commit_id, old_tree_id, new_tree_id)
SELECT json_extract(value, '$[0]'), json_extract(value, '$[1]'), json_extract(value, '$[2]')
FROM json_each(?1)
WHERE true
ON CONFLICT (commit_id) DO UPDATE SET new_tree_id = excluded.new_tree_id`

	convRewriteCommits = `UPDATE commits
SET tree_id = (SELECT l.new_tree_id FROM tree_conversion_commits l WHERE l.commit_id = commits.id)
WHERE project_id = ?1
  AND id IN (SELECT value FROM json_each(?2))`

	convMarkProject = `INSERT INTO tree_conversion_projects (project_id, commits, trees, contents, rehashed)
VALUES (?1, ?2, ?3, ?4, ?5)`

	convUnconvertedCommits = `SELECT COUNT(*)
FROM commits c
WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_projects t WHERE t.project_id = c.project_id)`

	convFinish = `UPDATE tree_conversion SET done_at = CURRENT_TIMESTAMP WHERE id = 1`

	convConvertedProjects = `SELECT project_id FROM tree_conversion_projects ORDER BY project_id`

	convConvertedCommits = `SELECT c.id, c.tree_id, l.old_tree_id
FROM commits c
JOIN tree_conversion_commits l ON l.commit_id = c.id
WHERE c.project_id = ?1
ORDER BY c.id`

	// The old batched readers, for the verifier: each requested tree_nodes
	// id is a "ref", resolved to its content node (the lowest id sharing the
	// hash that owns files or children, in any project) exactly as the
	// readers before the conversion did; rows carry the ref.
	oldChildrenByTrees = `SELECT ref.id, t.id, t.name, t.mode, t.hash
FROM tree_nodes ref
JOIN tree_nodes t ON t.parent_tree_id = (
        SELECT content.id
        FROM tree_nodes content
        WHERE content.hash = ref.hash
          AND (
              EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
              OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
          )
        ORDER BY content.id
        LIMIT 1
    )
WHERE ref.id IN (SELECT value FROM json_each(?1))
ORDER BY ref.id, t.name`

	oldFilesByTrees = `SELECT ref.id, f.tree_id, f.id, f.name, f.mode, f.hash, f.size_bytes, f.is_binary, f.encoding
FROM tree_nodes ref
JOIN files f ON f.tree_id = (
        SELECT content.id
        FROM tree_nodes content
        WHERE content.hash = ref.hash
          AND (
              EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
              OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
          )
        ORDER BY content.id
        LIMIT 1
    )
WHERE ref.id IN (SELECT value FROM json_each(?1))
ORDER BY ref.id, f.name`

	// oldChunksByContentTrees takes the content node ids oldFilesByTrees
	// returned as files.tree_id, so the refs are not resolved twice.
	oldChunksByContentTrees = `SELECT file_chunks.file_id, chunks.hash, chunks.size_bytes
FROM files f
JOIN file_chunks ON file_chunks.file_id = f.id
JOIN chunks ON chunks.id = file_chunks.chunk_id
WHERE f.tree_id IN (SELECT value FROM json_each(?1))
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

// treeDialect runs the conversion's statements on sqlite.
type treeDialect struct {
	db *sql.DB
}

var _ treeconvert.Dialect = treeDialect{}

func (d treeDialect) Done(ctx context.Context) (bool, error) {
	var done bool
	err := d.db.QueryRowContext(ctx, convDone).Scan(&done)
	return done, err
}

func (d treeDialect) PendingProjects(ctx context.Context) ([]int64, error) {
	return int64List(ctx, d.db, convPendingProjects)
}

func (d treeDialect) ProjectCommits(ctx context.Context, projectID int64) ([]treeconvert.Commit, error) {
	var out []treeconvert.Commit
	err := scanRows(ctx, d.db, func(rows *sql.Rows) error {
		var c treeconvert.Commit
		if err := rows.Scan(&c.ID, &c.TreeID); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, convProjectCommits, projectID)
	return out, err
}

func (d treeDialect) NodeHashes(ctx context.Context, ids []int64) ([]treeconvert.NodeHash, error) {
	return nodeHashes(ctx, d.db, ids)
}

func nodeHashes(ctx context.Context, q queryer, ids []int64) ([]treeconvert.NodeHash, error) {
	payload, err := jsonPayload(ids)
	if err != nil {
		return nil, err
	}
	var out []treeconvert.NodeHash
	err = scanRows(ctx, q, func(rows *sql.Rows) error {
		var n treeconvert.NodeHash
		if err := rows.Scan(&n.ID, &n.Hash); err != nil {
			return err
		}
		out = append(out, n)
		return nil
	}, convNodeHashes, payload)
	return out, err
}

func hexArray(values [][]byte) (string, error) {
	hexes := make([]string, len(values))
	for i, v := range values {
		hexes[i] = fmt.Sprintf("%x", v)
	}
	return jsonPayload(hexes)
}

func (d treeDialect) ResolveHashes(ctx context.Context, hashes [][]byte) ([]treeconvert.Resolved, error) {
	payload, err := hexArray(hashes)
	if err != nil {
		return nil, err
	}
	var out []treeconvert.Resolved
	err = scanRows(ctx, d.db, func(rows *sql.Rows) error {
		var r treeconvert.Resolved
		if err := rows.Scan(&r.Hash, &r.ID); err != nil {
			return err
		}
		out = append(out, r)
		return nil
	}, convResolveHashes, payload)
	return out, err
}

func (d treeDialect) Children(ctx context.Context, parentIDs []int64) ([]treeconvert.Child, error) {
	payload, err := jsonPayload(parentIDs)
	if err != nil {
		return nil, err
	}
	var out []treeconvert.Child
	err = scanRows(ctx, d.db, func(rows *sql.Rows) error {
		var c treeconvert.Child
		if err := rows.Scan(&c.ParentID, &c.Name, &c.Hash, &c.Mode); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, convChildren, payload)
	return out, err
}

func (d treeDialect) Begin(ctx context.Context, projectID int64) (treeconvert.Tx, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &treeDialectTx{Tx: tx, store: NewTreeStore(sqlcSqlite.New(tx), projectID)}, nil
}

// Finish marks the conversion done once no commit belongs to an unconverted
// project. commits.tree_id keeps its old (unenforced) declaration until the
// migration that drops the old tables rebuilds commits.
func (d treeDialect) Finish(ctx context.Context) error {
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
	if _, err := tx.ExecContext(ctx, convFinish); err != nil {
		return err
	}
	return tx.Commit()
}

// treeDialectTx is one write transaction of the sqlite conversion.
type treeDialectTx struct {
	*sql.Tx
	store *TreeStore
}

func (t *treeDialectTx) Store() treestore.Store { return t.store }

func (t *treeDialectTx) Files(ctx context.Context, treeIDs []int64) ([]treeconvert.File, error) {
	payload, err := jsonPayload(treeIDs)
	if err != nil {
		return nil, err
	}
	var out []treeconvert.File
	err = scanRows(ctx, t.Tx, func(rows *sql.Rows) error {
		var f treeconvert.File
		if err := rows.Scan(&f.TreeID, &f.ID, &f.Name, &f.Mode, &f.Hash, &f.SizeBytes, &f.IsBinary, &f.Encoding); err != nil {
			return err
		}
		out = append(out, f)
		return nil
	}, convFiles, payload)
	return out, err
}

func (t *treeDialectTx) FileChunks(ctx context.Context, treeIDs []int64) ([]treeconvert.FileChunk, error) {
	payload, err := jsonPayload(treeIDs)
	if err != nil {
		return nil, err
	}
	var out []treeconvert.FileChunk
	err = scanRows(ctx, t.Tx, func(rows *sql.Rows) error {
		var c treeconvert.FileChunk
		if err := rows.Scan(&c.FileID, &c.ChunkIndex, &c.ChunkHash); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, convFileChunks, payload)
	return out, err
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
	if _, err := t.ExecContext(ctx, convSaveCommits, payload); err != nil {
		return 0, err
	}
	idPayload, err := jsonPayload(ids)
	if err != nil {
		return 0, err
	}
	res, err := t.ExecContext(ctx, convRewriteCommits, projectID, idPayload)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (t *treeDialectTx) MarkProject(ctx context.Context, stats treeconvert.Stats) error {
	_, err := t.ExecContext(ctx, convMarkProject, stats.ProjectID, int64(stats.Commits), int64(stats.Trees),
		int64(stats.Contents), int64(stats.Rehashed))
	return err
}

// oldTreeReader runs the old sqlite tree readers over the old tables, for
// the verifier.
type oldTreeReader struct {
	db *sql.DB
}

// NewOldTreeReader reads the old tree tables the way the readers before the
// conversion did (treeconvert.OldTrees), on a database at the tree listings
// version. The verifier uses it, and the conversion tests build their
// old-layout histories over it.
func NewOldTreeReader(db *sql.DB) treeconvert.OldTrees { return oldTreeReader{db: db} }

func (o oldTreeReader) ConvertedProjects(ctx context.Context) ([]int64, error) {
	return int64List(ctx, o.db, convConvertedProjects)
}

func (o oldTreeReader) ConvertedCommits(ctx context.Context, projectID int64) ([]treeconvert.ConvertedCommit, error) {
	var out []treeconvert.ConvertedCommit
	err := scanRows(ctx, o.db, func(rows *sql.Rows) error {
		var c treeconvert.ConvertedCommit
		if err := rows.Scan(&c.ID, &c.TreeID, &c.OldTreeID); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, convConvertedCommits, projectID)
	return out, err
}

func (o oldTreeReader) OldRootHashes(ctx context.Context, ids []int64) (map[int64][]byte, error) {
	rows, err := nodeHashes(ctx, o.db, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]byte, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Hash
	}
	return out, nil
}

func (o oldTreeReader) ReadOld(ctx context.Context, refs []int64) (treeconvert.OldLevel, error) {
	out := treeconvert.OldLevel{
		Files:    map[int64][]treeconvert.OldFile{},
		Children: map[int64][]treeconvert.OldDir{},
		Chunks:   map[int64][]treeconvert.OldChunk{},
	}
	payload, err := jsonPayload(refs)
	if err != nil {
		return out, err
	}
	contentSeen := map[int64]bool{}
	var contentIDs []int64
	err = scanRows(ctx, o.db, func(rows *sql.Rows) error {
		var ref, content int64
		var f treeconvert.OldFile
		if err := rows.Scan(&ref, &content, &f.ID, &f.Name, &f.Mode, &f.Hash, &f.SizeBytes, &f.IsBinary, &f.Encoding); err != nil {
			return err
		}
		out.Files[ref] = append(out.Files[ref], f)
		if !contentSeen[content] {
			contentSeen[content] = true
			contentIDs = append(contentIDs, content)
		}
		return nil
	}, oldFilesByTrees, payload)
	if err != nil {
		return out, err
	}
	err = scanRows(ctx, o.db, func(rows *sql.Rows) error {
		var ref int64
		var d treeconvert.OldDir
		if err := rows.Scan(&ref, &d.ID, &d.Name, &d.Mode, &d.Hash); err != nil {
			return err
		}
		out.Children[ref] = append(out.Children[ref], d)
		return nil
	}, oldChildrenByTrees, payload)
	if err != nil || len(contentIDs) == 0 {
		return out, err
	}
	contents, err := jsonPayload(contentIDs)
	if err != nil {
		return out, err
	}
	err = scanRows(ctx, o.db, func(rows *sql.Rows) error {
		var fileID int64
		var c treeconvert.OldChunk
		if err := rows.Scan(&fileID, &c.Hash, &c.SizeBytes); err != nil {
			return err
		}
		out.Chunks[fileID] = append(out.Chunks[fileID], c)
		return nil
	}, oldChunksByContentTrees, contents)
	return out, err
}
