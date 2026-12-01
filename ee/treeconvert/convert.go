// Package treeconvert moves an enterprise database from the old tree layout
// (tree_nodes / files / file_chunks, where a push rewrote every file row of
// each changed directory and resolved unchanged ones by hash) onto the
// immutable per-project tree tables (trees / file_contents / content_chunks,
// internal/repository/treestore). It runs once, after the schema migration
// and before the server serves (ee/db.MigrateUp), and Verify checks the
// result against the old tables.
//
// What every project gets is exactly what the old readers returned for it:
// every tree_nodes row is resolved the way they resolved it, to the lowest
// tree_nodes id with the same hash that owns files or child rows, in any
// project (the old resolution had no project filter); a hash without such a
// node read as an empty directory and becomes the project's empty tree. The
// file rows of the resolved node give names, raw modes, sizes, binary flags
// and encodings; their chunk lists are mapped by hash onto the chunk rows of
// the project being converted (chunks belong to one project), and a chunk the
// project does not hold fails the conversion with the project and hash named.
//
// Tree hashes are recomputed from the converted listings (treehash, the
// current format). A stored hash that differs (a legacy-format hash the tree
// hash backfill had not rewritten, or a node whose stored hash no longer
// matched its rows) is counted as rehashed and logged; parents hash their
// children's recomputed hashes, so every stored tree is consistent. Commit
// hashes are identities and are never recomputed.
//
// Cost and memory: per project, every distinct directory (resolved content
// node) is read and written once, and every file row of those nodes once; no
// work is repeated per commit. Memory holds the project's directory graph
// (one entry per distinct directory and sub-directory link) plus one batch of
// file rows.
//
// Safety: a session advisory lock makes concurrent instances wait while one
// converts. Every batch of directories is written in its own transaction
// (content rows always with their chunk lists) and re-running finds the rows
// already written by (project_id, hash), so a crash loses nothing but time. A
// project's commits are rewritten to their trees ids, and the project marked
// converted, in one final transaction: a project is converted entirely or not
// at all. When every project is converted, commits.tree_id gets its foreign
// key to trees and tree_conversion.done_at is set; later runs return at once.
//
// Enterprise Edition: see ee/LICENSE.
package treeconvert

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/nipalab/nipa/ee/repository/postgres"
	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treelisting"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/treehash"
)

// lockKey is the session advisory lock held while converting ("NIPTREE").
const lockKey int64 = 0x4e495054524545

const (
	// idBatch bounds the ids or hashes of one lookup statement.
	idBatch = 1000
	// defaultDirBatch is the number of directories written per transaction.
	defaultDirBatch = 500
	// rowBatch bounds the rows of one write statement.
	rowBatch = 5000
	// progressEvery is how often a long project logs its progress.
	progressEvery = 10 * time.Second
)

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
type Stats struct {
	ProjectID int64
	Commits   int
	// Dirs counts the distinct directories converted; Trees the trees rows
	// inserted (distinct listings).
	Dirs     int
	Trees    int
	Contents int
	Links    int
	// Rehashed counts the directories whose stored hash differs from the
	// recomputed one.
	Rehashed int
}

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
	// Another instance may have finished while this one waited.
	if done, err := Done(ctx, db); err != nil || done {
		return err
	}

	q := sqlcPostgres.New(db)
	projects, err := q.TreeConversionPendingProjects(ctx)
	if err != nil {
		return fmt.Errorf("treeconvert: list projects: %w", err)
	}
	log.Info("tree conversion: started", "projects", len(projects))
	started := time.Now()
	c := &converter{db: db, log: log, dirBatch: opts.DirBatch, afterBatch: opts.afterBatch}
	if c.dirBatch <= 0 {
		c.dirBatch = defaultDirBatch
	}
	for i, projectID := range projects {
		stats, err := c.project(ctx, projectID)
		if err != nil {
			return fmt.Errorf("treeconvert: project %d: %w", projectID, err)
		}
		log.Info("tree conversion: project converted", "project", projectID,
			"done", i+1, "of", len(projects), "commits", stats.Commits, "dirs", stats.Dirs,
			"trees", stats.Trees, "contents", stats.Contents, "chunk_links", stats.Links,
			"rehashed", stats.Rehashed)
	}
	if err := finish(ctx, db); err != nil {
		return err
	}
	log.Info("tree conversion: finished", "projects", len(projects), "duration", time.Since(started).Round(time.Millisecond))
	return nil
}

// finish adds the commits.tree_id foreign key to trees and marks the
// conversion done, once no commit belongs to an unconverted project.
func finish(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("treeconvert: finish: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcPostgres.New(tx)
	left, err := q.TreeConversionUnconvertedCommits(ctx)
	if err != nil {
		return fmt.Errorf("treeconvert: finish: %w", err)
	}
	if left > 0 {
		return fmt.Errorf("treeconvert: finish: %d commits belong to projects that are not converted (was a project created during the conversion?)", left)
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'commits_tree_id_fkey' AND conrelid = 'commits'::regclass)`).Scan(&exists); err != nil {
		return fmt.Errorf("treeconvert: finish: %w", err)
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE commits ADD CONSTRAINT commits_tree_id_fkey FOREIGN KEY (tree_id) REFERENCES trees(id)`); err != nil {
			return fmt.Errorf("treeconvert: finish: commits foreign key: %w", err)
		}
	}
	if err := q.TreeConversionFinish(ctx); err != nil {
		return fmt.Errorf("treeconvert: finish: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("treeconvert: finish: %w", err)
	}
	return nil
}

type converter struct {
	db         *sql.DB
	log        *slog.Logger
	dirBatch   int
	afterBatch func(projectID int64, batch int) error
}

// dir is one distinct directory of the project: a resolved content node.
type dir struct {
	oldID    int64
	stored   domain.Hash
	children []child
	height   int
	newID    int64
	newHash  domain.Hash
	written  bool
}

// child is a sub-directory link of a dir; content 0 is an empty directory.
type child struct {
	name    string
	mode    int
	content int64
}

// projectRun is the state of one project's conversion.
type projectRun struct {
	*converter
	projectID int64
	stats     Stats
	// resolved maps a tree_nodes hash to its content node (0: none).
	resolved map[domain.Hash]int64
	dirs     map[int64]*dir
	// empty is the project's empty tree, once written.
	empty int64
}

func (c *converter) project(ctx context.Context, projectID int64) (Stats, error) {
	run := &projectRun{
		converter: c,
		projectID: projectID,
		stats:     Stats{ProjectID: projectID},
		resolved:  map[domain.Hash]int64{},
		dirs:      map[int64]*dir{},
	}
	q := sqlcPostgres.New(c.db)
	commits, err := q.TreeConversionProjectCommits(ctx, projectID)
	if err != nil {
		return run.stats, err
	}
	run.stats.Commits = len(commits)
	rootHash := map[int64]domain.Hash{}
	if len(commits) > 0 {
		if rootHash, err = run.rootHashes(ctx, commits); err != nil {
			return run.stats, err
		}
		if err := run.discover(ctx, rootHash); err != nil {
			return run.stats, err
		}
		if err := run.write(ctx); err != nil {
			return run.stats, err
		}
	}
	return run.stats, run.rewriteCommits(ctx, commits, rootHash)
}

// rootHashes reads the stored hash of every commit's root node.
func (r *projectRun) rootHashes(ctx context.Context, commits []sqlcPostgres.TreeConversionProjectCommitsRow) (map[int64]domain.Hash, error) {
	ids := make([]int64, 0, len(commits))
	seen := map[int64]bool{}
	for _, c := range commits {
		if !seen[c.TreeID] {
			seen[c.TreeID] = true
			ids = append(ids, c.TreeID)
		}
	}
	q := sqlcPostgres.New(r.db)
	out := make(map[int64]domain.Hash, len(ids))
	for start := 0; start < len(ids); start += idBatch {
		rows, err := q.TreeConversionNodeHashes(ctx, ids[start:min(start+idBatch, len(ids))])
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			h, err := domain.HashFromBytes(row.Hash)
			if err != nil {
				return nil, fmt.Errorf("tree node %d: %w", row.ID, err)
			}
			out[row.ID] = h
		}
	}
	for _, c := range commits {
		if _, ok := out[c.TreeID]; !ok {
			return nil, fmt.Errorf("commit %d: root tree node %d does not exist", c.ID, c.TreeID)
		}
	}
	return out, nil
}

// resolve resolves the hashes not resolved yet, the way the old readers did.
func (r *projectRun) resolve(ctx context.Context, hashes []domain.Hash) error {
	var pending [][]byte
	queued := map[domain.Hash]bool{}
	for _, h := range hashes {
		if _, ok := r.resolved[h]; ok || queued[h] {
			continue
		}
		queued[h] = true
		pending = append(pending, h.Bytes())
	}
	q := sqlcPostgres.New(r.db)
	for start := 0; start < len(pending); start += idBatch {
		batch := pending[start:min(start+idBatch, len(pending))]
		rows, err := q.TreeConversionResolveHashes(ctx, batch)
		if err != nil {
			return err
		}
		for _, raw := range batch {
			r.resolved[domain.Hash(raw)] = 0
		}
		for _, row := range rows {
			h, err := domain.HashFromBytes(row.Hash)
			if err != nil {
				return err
			}
			r.resolved[h] = row.ID
		}
	}
	return nil
}

// discover reads the directory graph reachable from the roots: every
// distinct content node with its sub-directory links, level by level.
func (r *projectRun) discover(ctx context.Context, roots map[int64]domain.Hash) error {
	hashes := make([]domain.Hash, 0, len(roots))
	for _, h := range roots {
		hashes = append(hashes, h)
	}
	if err := r.resolve(ctx, hashes); err != nil {
		return err
	}
	var frontier []int64
	add := func(content int64, h domain.Hash) {
		if content == 0 {
			return
		}
		if _, ok := r.dirs[content]; ok {
			return
		}
		r.dirs[content] = &dir{oldID: content, stored: h}
		frontier = append(frontier, content)
	}
	for _, h := range hashes {
		add(r.resolved[h], h)
	}
	q := sqlcPostgres.New(r.db)
	for len(frontier) > 0 {
		level := frontier
		frontier = nil
		for start := 0; start < len(level); start += idBatch {
			batch := level[start:min(start+idBatch, len(level))]
			rows, err := q.TreeConversionChildren(ctx, batch)
			if err != nil {
				return err
			}
			childHashes := make([]domain.Hash, 0, len(rows))
			for _, row := range rows {
				h, err := domain.HashFromBytes(row.Hash)
				if err != nil {
					return fmt.Errorf("tree node %d child %q: %w", row.ParentID, row.Name, err)
				}
				childHashes = append(childHashes, h)
			}
			if err := r.resolve(ctx, childHashes); err != nil {
				return err
			}
			for i, row := range rows {
				h := childHashes[i]
				content := r.resolved[h]
				parent := r.dirs[row.ParentID]
				parent.children = append(parent.children, child{name: row.Name, mode: int(row.Mode), content: content})
				add(content, h)
			}
		}
	}
	r.stats.Dirs = len(r.dirs)
	return r.heights()
}

// heights gives every dir its height (1 + its highest sub-directory; 0 for a
// directory without sub-directories), so dirs can be written children first.
func (r *projectRun) heights() error {
	const (
		unvisited = iota
		visiting
		visited
	)
	state := make(map[int64]int, len(r.dirs))
	for id := range r.dirs {
		if state[id] == visited {
			continue
		}
		stack := []int64{id}
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			d := r.dirs[cur]
			if state[cur] == unvisited {
				state[cur] = visiting
				for _, c := range d.children {
					if c.content == 0 {
						continue
					}
					switch state[c.content] {
					case unvisited:
						stack = append(stack, c.content)
					case visiting:
						return fmt.Errorf("tree node %d contains itself through %q", c.content, c.name)
					}
				}
				continue
			}
			stack = stack[:len(stack)-1]
			if state[cur] == visited {
				continue
			}
			for _, c := range d.children {
				if c.content != 0 {
					d.height = max(d.height, r.dirs[c.content].height+1)
				}
			}
			state[cur] = visited
		}
	}
	return nil
}

// write converts the dirs children first, one transaction per batch of dirs
// of one height.
func (r *projectRun) write(ctx context.Context) error {
	byHeight := map[int][]*dir{}
	maxHeight := 0
	for _, d := range r.dirs {
		byHeight[d.height] = append(byHeight[d.height], d)
		maxHeight = max(maxHeight, d.height)
	}
	batch := 0
	written := 0
	lastLog := time.Now()
	for height := 0; height <= maxHeight; height++ {
		level := byHeight[height]
		// Old ids ascending: of two directories that end up with one hash,
		// the older one's attributes are stored.
		slices.SortFunc(level, func(a, b *dir) int { return cmp.Compare(a.oldID, b.oldID) })
		for start := 0; start < len(level); start += r.dirBatch {
			dirs := level[start:min(start+r.dirBatch, len(level))]
			if err := r.writeBatch(ctx, dirs); err != nil {
				return err
			}
			batch++
			written += len(dirs)
			if r.afterBatch != nil {
				if err := r.afterBatch(r.projectID, batch); err != nil {
					return err
				}
			}
			if time.Since(lastLog) >= progressEvery {
				lastLog = time.Now()
				r.log.Info("tree conversion: project in progress", "project", r.projectID,
					"dirs_written", written, "of", len(r.dirs))
			}
		}
	}
	return nil
}

// fileRow is a file of a dir with its chunk hashes.
type fileRow struct {
	sqlcPostgres.TreeConversionFilesRow
	hash   domain.Hash
	chunks []domain.Hash
}

func (r *projectRun) writeBatch(ctx context.Context, dirs []*dir) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcPostgres.New(tx)
	store := postgres.NewTreeStore(q, r.projectID)

	ids := make([]int64, len(dirs))
	for i, d := range dirs {
		ids[i] = d.oldID
	}
	files, err := r.readFiles(ctx, q, ids)
	if err != nil {
		return err
	}
	contents, err := r.writeContents(ctx, store, files)
	if err != nil {
		return err
	}
	if err := r.ensureEmpty(ctx, store, dirs); err != nil {
		return err
	}

	type built struct {
		d       *dir
		hash    domain.Hash
		entries []byte
	}
	out := make([]built, 0, len(dirs))
	var hashes [][]byte
	queued := map[domain.Hash]bool{}
	for _, d := range dirs {
		h, entries, err := r.listing(d, files[d.oldID], contents)
		if err != nil {
			return err
		}
		if h != d.stored {
			r.stats.Rehashed++
		}
		out = append(out, built{d: d, hash: h, entries: entries})
		if !queued[h] {
			queued[h] = true
			hashes = append(hashes, h.Bytes())
		}
	}
	refs, err := store.ResolveTrees(ctx, hashes)
	if err != nil {
		return err
	}
	var rows []treestore.Tree
	inserting := map[domain.Hash]bool{}
	for _, b := range out {
		ref := refs[b.hash]
		if !ref.Stored && !inserting[b.hash] {
			inserting[b.hash] = true
			rows = append(rows, treestore.Tree{ID: ref.ID, Hash: b.hash, Entries: b.entries})
		}
	}
	slices.SortFunc(rows, func(a, b treestore.Tree) int { return bytes.Compare(a.Hash[:], b.Hash[:]) })
	for start := 0; start < len(rows); start += rowBatch {
		batch := rows[start:min(start+rowBatch, len(rows))]
		n, err := store.InsertTrees(ctx, batch)
		if err != nil {
			return err
		}
		if n != len(batch) {
			return errors.New("trees were stored concurrently; is another conversion running without the lock?")
		}
		r.stats.Trees += n
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, b := range out {
		b.d.newID = refs[b.hash].ID
		b.d.newHash = b.hash
		b.d.written = true
	}
	return nil
}

// readFiles reads the file rows of the dirs with their chunk hashes.
func (r *projectRun) readFiles(ctx context.Context, q *sqlcPostgres.Queries, ids []int64) (map[int64][]*fileRow, error) {
	rows, err := q.TreeConversionFiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*fileRow, len(rows))
	out := map[int64][]*fileRow{}
	for _, row := range rows {
		h, err := domain.HashFromBytes(row.Hash)
		if err != nil {
			return nil, fmt.Errorf("file %d: %w", row.ID, err)
		}
		f := &fileRow{TreeConversionFilesRow: row, hash: h}
		byID[row.ID] = f
		out[row.TreeID] = append(out[row.TreeID], f)
	}
	if len(rows) == 0 {
		return out, nil
	}
	chunks, err := q.TreeConversionFileChunks(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, row := range chunks {
		f := byID[row.FileID]
		if f == nil {
			continue
		}
		if row.ChunkHash == nil {
			return nil, fmt.Errorf("file %d (%q) links chunk %d that has no chunk row", row.FileID, f.Name, row.ChunkIndex)
		}
		if int64(len(f.chunks)) != row.ChunkIndex {
			return nil, fmt.Errorf("file %d (%q) has a gap in its chunk list at index %d", row.FileID, f.Name, row.ChunkIndex)
		}
		h, err := domain.HashFromBytes(row.ChunkHash)
		if err != nil {
			return nil, fmt.Errorf("file %d chunk %d: %w", row.FileID, row.ChunkIndex, err)
		}
		f.chunks = append(f.chunks, h)
	}
	return out, nil
}

// writeContents stores the distinct contents of the files under the project
// and the chunk lists of the new ones, with the project's own chunk rows.
func (r *projectRun) writeContents(ctx context.Context, store postgres.TreeStore, files map[int64][]*fileRow) (map[domain.Hash]treestore.StoredContent, error) {
	first := map[domain.Hash]*fileRow{}
	var distinct []treestore.Content
	chunkSeen := map[domain.Hash]bool{}
	var chunkHashes [][]byte
	for _, list := range files {
		for _, f := range list {
			if _, ok := first[f.hash]; ok {
				continue
			}
			first[f.hash] = f
			distinct = append(distinct, treestore.Content{Hash: f.hash, Size: f.SizeBytes})
			for _, h := range f.chunks {
				if !chunkSeen[h] {
					chunkSeen[h] = true
					chunkHashes = append(chunkHashes, h.Bytes())
				}
			}
		}
	}
	slices.SortFunc(distinct, func(a, b treestore.Content) int { return bytes.Compare(a.Hash[:], b.Hash[:]) })
	chunkIDs := make(map[domain.Hash]int64, len(chunkHashes))
	for start := 0; start < len(chunkHashes); start += rowBatch {
		got, err := store.ChunkIDs(ctx, chunkHashes[start:min(start+rowBatch, len(chunkHashes))])
		if err != nil {
			return nil, err
		}
		for h, id := range got {
			chunkIDs[h] = id
		}
	}
	for h := range chunkSeen {
		if _, ok := chunkIDs[h]; !ok {
			return nil, fmt.Errorf("a file of the project lists chunk %s, which the project holds no chunk row for", h)
		}
	}

	stored := make(map[domain.Hash]treestore.StoredContent, len(distinct))
	for start := 0; start < len(distinct); start += rowBatch {
		batch := distinct[start:min(start+rowBatch, len(distinct))]
		got, err := store.UpsertContents(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, c := range batch {
			row, ok := got[c.Hash]
			if !ok {
				return nil, fmt.Errorf("file content %s was not stored", c.Hash)
			}
			stored[c.Hash] = row
		}
	}
	var links []treestore.ContentChunk
	flush := func() error {
		if len(links) == 0 {
			return nil
		}
		err := store.InsertContentChunks(ctx, links)
		r.stats.Links += len(links)
		links = links[:0]
		return err
	}
	for _, c := range distinct {
		row := stored[c.Hash]
		if !row.Created {
			continue
		}
		r.stats.Contents++
		for i, h := range first[c.Hash].chunks {
			links = append(links, treestore.ContentChunk{ContentID: row.ID, Index: int64(i), ChunkID: chunkIDs[h]})
			if len(links) >= rowBatch {
				if err := flush(); err != nil {
					return nil, err
				}
			}
		}
	}
	return stored, flush()
}

// ensureEmpty stores the project's empty tree when the batch (or a commit
// root) needs it and it is not known yet.
func (r *projectRun) ensureEmpty(ctx context.Context, store postgres.TreeStore, dirs []*dir) error {
	if r.empty != 0 {
		return nil
	}
	needed := false
	for _, d := range dirs {
		for _, c := range d.children {
			if c.content == 0 {
				needed = true
			}
		}
	}
	if !needed {
		return nil
	}
	id, err := writeEmpty(ctx, store)
	if err != nil {
		return err
	}
	r.empty = id
	return nil
}

func writeEmpty(ctx context.Context, store postgres.TreeStore) (int64, error) {
	refs, err := store.ResolveTrees(ctx, [][]byte{treestore.EmptyTreeHash.Bytes()})
	if err != nil {
		return 0, err
	}
	ref := refs[treestore.EmptyTreeHash]
	if !ref.Stored {
		if _, err := store.InsertTrees(ctx, []treestore.Tree{{ID: ref.ID, Hash: treestore.EmptyTreeHash, Entries: treestore.EmptyListing}}); err != nil {
			return 0, err
		}
	}
	return ref.ID, nil
}

// listing builds a dir's listing and its recomputed hash.
func (r *projectRun) listing(d *dir, files []*fileRow, contents map[domain.Hash]treestore.StoredContent) (domain.Hash, []byte, error) {
	entries := make([]treelisting.Entry, 0, len(files)+len(d.children))
	fileEntries := make([]treehash.FileEntry, 0, len(files))
	treeEntries := make([]treehash.TreeEntry, 0, len(d.children))
	for _, f := range files {
		entries = append(entries, treelisting.Entry{
			Name:     f.Name,
			Kind:     treelisting.KindFile,
			Mode:     int(f.Mode),
			ID:       contents[f.hash].ID,
			Hash:     f.hash,
			Size:     f.SizeBytes,
			IsBinary: f.IsBinary,
			Encoding: f.Encoding,
		})
		fileEntries = append(fileEntries, treehash.FileEntry{Name: f.Name, Mode: int(f.Mode), Hash: f.hash})
	}
	for _, c := range d.children {
		id, h := r.empty, treestore.EmptyTreeHash
		if c.content != 0 {
			sub := r.dirs[c.content]
			if !sub.written {
				return domain.Hash{}, nil, fmt.Errorf("tree node %d: sub-directory %q is not written yet", d.oldID, c.name)
			}
			id, h = sub.newID, sub.newHash
		}
		entries = append(entries, treelisting.Entry{Name: c.name, Kind: treelisting.KindDir, Mode: c.mode, ID: id, Hash: h})
		treeEntries = append(treeEntries, treehash.TreeEntry{Name: c.name, Hash: h})
	}
	treelisting.SortEntries(entries)
	encoded, err := treelisting.Encode(entries)
	if err != nil {
		return domain.Hash{}, nil, fmt.Errorf("tree node %d cannot be stored as a listing: %w", d.oldID, err)
	}
	return treehash.TreeHash(fileEntries, treeEntries), encoded, nil
}

// rewriteCommits points the project's commits at their trees and marks the
// project converted, in one transaction.
func (r *projectRun) rewriteCommits(ctx context.Context, commits []sqlcPostgres.TreeConversionProjectCommitsRow, rootHash map[int64]domain.Hash) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcPostgres.New(tx)
	for start := 0; start < len(commits); start += rowBatch {
		batch := commits[start:min(start+rowBatch, len(commits))]
		commitIDs := make([]int64, len(batch))
		oldIDs := make([]int64, len(batch))
		newIDs := make([]int64, len(batch))
		for i, c := range batch {
			commitIDs[i] = c.ID
			oldIDs[i] = c.TreeID
			content := r.resolved[rootHash[c.TreeID]]
			if content == 0 {
				if r.empty == 0 {
					if r.empty, err = writeEmpty(ctx, postgres.NewTreeStore(q, r.projectID)); err != nil {
						return err
					}
				}
				newIDs[i] = r.empty
				continue
			}
			newIDs[i] = r.dirs[content].newID
		}
		if err := q.TreeConversionSaveCommits(ctx, sqlcPostgres.TreeConversionSaveCommitsParams{CommitIds: commitIDs, OldTreeIds: oldIDs}); err != nil {
			return err
		}
		n, err := q.TreeConversionRewriteCommits(ctx, sqlcPostgres.TreeConversionRewriteCommitsParams{CommitIds: commitIDs, TreeIds: newIDs, ProjectID: r.projectID})
		if err != nil {
			return err
		}
		if n != int64(len(batch)) {
			return fmt.Errorf("rewrote %d of %d commits", n, len(batch))
		}
	}
	if err := q.TreeConversionMarkProject(ctx, sqlcPostgres.TreeConversionMarkProjectParams{
		ProjectID: r.projectID,
		Commits:   int64(r.stats.Commits),
		Trees:     int64(r.stats.Trees),
		Contents:  int64(r.stats.Contents),
		Rehashed:  int64(r.stats.Rehashed),
	}); err != nil {
		return err
	}
	return tx.Commit()
}
