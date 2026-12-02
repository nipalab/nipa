// Package treeconvert moves a database from the old tree layout (tree_nodes /
// files / file_chunks, where a push rewrote every file row of each changed
// directory and resolved unchanged ones by hash) onto the immutable
// per-project tree tables (trees / file_contents / content_chunks,
// internal/repository/treestore), for a database upgrading from before the
// tree redesign. It runs once, at the tree listings migration (sqlite 000033,
// postgres 000024), and Verify checks the result against the old tables;
// Gate runs both, and only when the verifier passes does the next migration
// drop the old tables (internal/treeupgrade orders the three). The algorithm
// is the same on both dialects; a Dialect only runs the statements (the
// sqlite one lives in internal/repository/sqlite, the postgres one in
// ee/treeconvert, which also holds the conversion lock), written by hand
// because the sqlc schema no longer has the old tables.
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
// matched its rows) is counted as rehashed; parents hash their children's
// recomputed hashes, so every stored tree is consistent. Commit hashes are
// identities and are never recomputed.
//
// Cost and memory: per project, every distinct directory (resolved content
// node) is read and written once, and every file row of those nodes once; no
// work is repeated per commit. Memory holds the project's directory graph
// (one entry per distinct directory and sub-directory link) plus one batch of
// file rows.
//
// Safety: every batch of directories is written in its own transaction
// (content rows always with their chunk lists) and re-running finds the rows
// already written by (project_id, hash), so a crash loses nothing but time. A
// project's commits are rewritten to their trees ids, and the project marked
// converted, in one final transaction: a project is converted entirely or not
// at all. When every project is converted, the dialect finishes (postgres
// adds the commits.tree_id foreign key) and marks the conversion done; later
// runs return at once.
package treeconvert

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treelisting"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/treehash"
)

const (
	// IDBatch bounds the ids or hashes of one lookup statement.
	IDBatch = 1000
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
	// AfterBatch, when set (tests), runs after every committed batch; an
	// error aborts the conversion there, as a crash would.
	AfterBatch func(projectID int64, batch int) error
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

// Commit is a commit and the tree_nodes id of its root.
type Commit struct {
	ID     int64
	TreeID int64
}

// NodeHash is a tree_nodes row's stored hash.
type NodeHash struct {
	ID   int64
	Hash []byte
}

// Resolved is a hash resolved to its content node.
type Resolved struct {
	Hash []byte
	ID   int64
}

// Child is a sub-directory row (tree_nodes) of a content node.
type Child struct {
	ParentID int64
	Name     string
	Hash     []byte
	Mode     int64
}

// File is a files row of a content node.
type File struct {
	TreeID    int64
	ID        int64
	Name      string
	Mode      int64
	Hash      []byte
	SizeBytes int64
	IsBinary  bool
	Encoding  string
}

// FileChunk is a file_chunks row with its chunk's hash; ChunkHash is nil when
// the linked chunk row is gone.
type FileChunk struct {
	FileID     int64
	ChunkIndex int64
	ChunkHash  []byte
}

// CommitTree moves a commit from its tree_nodes root to its trees root.
type CommitTree struct {
	CommitID  int64
	OldTreeID int64
	NewTreeID int64
}

// Dialect runs the conversion's statements on one database. Reads of the
// old tables run outside the write transactions.
type Dialect interface {
	// Done reports whether the conversion is finished.
	Done(ctx context.Context) (bool, error)
	// PendingProjects lists the projects not converted yet, by id.
	PendingProjects(ctx context.Context) ([]int64, error)
	// ProjectCommits lists a project's commits by id.
	ProjectCommits(ctx context.Context, projectID int64) ([]Commit, error)
	// NodeHashes reads the stored hashes of tree_nodes rows.
	NodeHashes(ctx context.Context, ids []int64) ([]NodeHash, error)
	// ResolveHashes resolves hashes the way the old readers did; a hash
	// without a content node has no result.
	ResolveHashes(ctx context.Context, hashes [][]byte) ([]Resolved, error)
	// Children lists the sub-directory rows of content nodes.
	Children(ctx context.Context, parentIDs []int64) ([]Child, error)
	// Begin starts a write transaction for the project.
	Begin(ctx context.Context, projectID int64) (Tx, error)
	// Finish fails when a commit belongs to a project that is not converted,
	// else finishes the schema and marks the conversion done.
	Finish(ctx context.Context) error
}

// Tx is one write transaction of a project's conversion.
type Tx interface {
	// Store writes the tree tables of the project.
	Store() treestore.Store
	// Files lists the file rows of content nodes, by node and name.
	Files(ctx context.Context, treeIDs []int64) ([]File, error)
	// FileChunks lists the chunk links of the files of content nodes, by file
	// and chunk index.
	FileChunks(ctx context.Context, treeIDs []int64) ([]FileChunk, error)
	// RewriteCommits saves the commits' old roots and points them at their
	// trees; it returns how many commits it rewrote.
	RewriteCommits(ctx context.Context, projectID int64, rows []CommitTree) (int64, error)
	// MarkProject records the project as converted.
	MarkProject(ctx context.Context, stats Stats) error
	Commit() error
	Rollback() error
}

// Convert converts every project that is not converted yet and finishes the
// conversion. It returns at once on a converted database. It takes no lock:
// a dialect whose server may run several instances (postgres) serializes the
// callers first.
func Convert(ctx context.Context, d Dialect, opts Options) error {
	if done, err := d.Done(ctx); err != nil || done {
		if err != nil {
			return fmt.Errorf("treeconvert: read state: %w", err)
		}
		return nil
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	projects, err := d.PendingProjects(ctx)
	if err != nil {
		return fmt.Errorf("treeconvert: list projects: %w", err)
	}
	log.Info("tree conversion: started", "projects", len(projects))
	started := time.Now()
	c := &converter{d: d, log: log, dirBatch: opts.DirBatch, afterBatch: opts.AfterBatch}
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
	if err := d.Finish(ctx); err != nil {
		return fmt.Errorf("treeconvert: finish: %w", err)
	}
	log.Info("tree conversion: finished", "projects", len(projects), "duration", time.Since(started).Round(time.Millisecond))
	return nil
}

type converter struct {
	d          Dialect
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
	commits, err := c.d.ProjectCommits(ctx, projectID)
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
func (r *projectRun) rootHashes(ctx context.Context, commits []Commit) (map[int64]domain.Hash, error) {
	ids := make([]int64, 0, len(commits))
	seen := map[int64]bool{}
	for _, c := range commits {
		if !seen[c.TreeID] {
			seen[c.TreeID] = true
			ids = append(ids, c.TreeID)
		}
	}
	out := make(map[int64]domain.Hash, len(ids))
	for start := 0; start < len(ids); start += IDBatch {
		rows, err := r.d.NodeHashes(ctx, ids[start:min(start+IDBatch, len(ids))])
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
	for start := 0; start < len(pending); start += IDBatch {
		batch := pending[start:min(start+IDBatch, len(pending))]
		rows, err := r.d.ResolveHashes(ctx, batch)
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
	for len(frontier) > 0 {
		level := frontier
		frontier = nil
		for start := 0; start < len(level); start += IDBatch {
			batch := level[start:min(start+IDBatch, len(level))]
			rows, err := r.d.Children(ctx, batch)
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
	File
	hash   domain.Hash
	chunks []domain.Hash
}

func (r *projectRun) writeBatch(ctx context.Context, dirs []*dir) error {
	tx, err := r.d.Begin(ctx, r.projectID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	store := tx.Store()

	ids := make([]int64, len(dirs))
	for i, d := range dirs {
		ids[i] = d.oldID
	}
	files, err := r.readFiles(ctx, tx, ids)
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
func (r *projectRun) readFiles(ctx context.Context, tx Tx, ids []int64) (map[int64][]*fileRow, error) {
	rows, err := tx.Files(ctx, ids)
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
		f := &fileRow{File: row, hash: h}
		byID[row.ID] = f
		out[row.TreeID] = append(out[row.TreeID], f)
	}
	if len(rows) == 0 {
		return out, nil
	}
	chunks, err := tx.FileChunks(ctx, ids)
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
func (r *projectRun) writeContents(ctx context.Context, store treestore.Store, files map[int64][]*fileRow) (map[domain.Hash]treestore.StoredContent, error) {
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

// ensureEmpty stores the project's empty tree when the batch needs it and it
// is not known yet.
func (r *projectRun) ensureEmpty(ctx context.Context, store treestore.Store, dirs []*dir) error {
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

func writeEmpty(ctx context.Context, store treestore.Store) (int64, error) {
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
func (r *projectRun) rewriteCommits(ctx context.Context, commits []Commit, rootHash map[int64]domain.Hash) error {
	tx, err := r.d.Begin(ctx, r.projectID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for start := 0; start < len(commits); start += rowBatch {
		batch := commits[start:min(start+rowBatch, len(commits))]
		rows := make([]CommitTree, len(batch))
		for i, c := range batch {
			rows[i] = CommitTree{CommitID: c.ID, OldTreeID: c.TreeID}
			content := r.resolved[rootHash[c.TreeID]]
			if content == 0 {
				if r.empty == 0 {
					if r.empty, err = writeEmpty(ctx, tx.Store()); err != nil {
						return err
					}
				}
				rows[i].NewTreeID = r.empty
				continue
			}
			rows[i].NewTreeID = r.dirs[content].newID
		}
		n, err := tx.RewriteCommits(ctx, r.projectID, rows)
		if err != nil {
			return err
		}
		if n != int64(len(batch)) {
			return fmt.Errorf("rewrote %d of %d commits", n, len(batch))
		}
	}
	if err := tx.MarkProject(ctx, r.stats); err != nil {
		return err
	}
	return tx.Commit()
}
