// Package treestore writes and reads the immutable tree tables (trees,
// file_contents, content_chunks) the same way on every dialect. A dialect
// provides only the statements (Store, and the rows it reads); the order of
// writes, the batching, the listings and their mapping to domain values live
// here so both repositories behave alike.
//
// The tables, per project:
//
//   - trees(id, project_id, hash, entries): one row per distinct directory
//     content; entries is a treelisting v1 listing whose sub-directory entries
//     carry the child tree id and hash and whose file entries carry the
//     content id, hash, size, binary flag, encoding and raw mode.
//   - file_contents(id, project_id, hash, size_bytes): one row per distinct
//     file content.
//   - content_chunks(content_id, chunk_index, chunk_id): a content's chunks.
//
// Rows are never updated. A write inserts what is new and reuses what is
// stored by (project_id, hash), so the first stored row of a hash wins for
// everything the hash does not cover (a content's size; a listing's sizes,
// binary flags, encodings and raw modes).
package treestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/pushbatch"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/repository/treelisting"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

var (
	// contentBatch bounds the contents of one upsert.
	contentBatch = 10000
	// linkBatch bounds the rows of one content_chunks insert.
	linkBatch = 20000
	// resolveBatch bounds the hashes of one tree resolve.
	resolveBatch = 5000
	// treeBatch bounds the listings of one tree insert.
	treeBatch = 1000
	// baseBatch bounds the ids of one base listing read.
	baseBatch = 500
)

// EmptyTreeHash is the hash of a directory without entries. Its listing is
// EmptyListing; it is stored like any other tree (a commit that removes every
// file has it as its root).
var EmptyTreeHash = treehash.TreeHash(nil, nil)

// EmptyListing is the encoded listing of the empty tree.
var EmptyListing = mustEncode(nil)

func mustEncode(entries []treelisting.Entry) []byte {
	b, err := treelisting.Encode(entries)
	if err != nil {
		panic(err)
	}
	return b
}

// ErrConcurrentTree reports that a concurrent transaction stored a tree this
// write had allocated an id for. Nothing the write did is usable: the caller
// rolls its transaction back and runs it again, which then reuses that tree.
var ErrConcurrentTree = errors.New("treestore: a concurrent write stored the same tree; retry the transaction")

// Content is a file content to store.
type Content struct {
	Hash domain.Hash
	Size int64
}

// StoredContent is a content row: Created is set when this write inserted it
// (and so must insert its chunk list).
type StoredContent struct {
	ID      int64
	Size    int64
	Created bool
}

// ContentChunk is one content_chunks row.
type ContentChunk struct {
	ContentID int64
	Index     int64
	ChunkID   int64
}

// TreeRef is a resolved tree hash: the stored row's id, or (Stored false) an
// id allocated for a row the write is about to insert.
type TreeRef struct {
	ID     int64
	Stored bool
}

// Tree is a trees row to insert.
type Tree struct {
	ID      int64
	Hash    domain.Hash
	Entries []byte
}

// Store runs one dialect's statements inside the write transaction. Every
// method takes one batch; the callers here bound the batch sizes and sort
// keys by hash, so concurrent writers lock unique keys in the same order.
type Store interface {
	pushbatch.ChunkLookup
	// UpsertContents inserts the contents without a row (in the given hash
	// order) and returns the row of every input content, existing ones as
	// stored. A content stored by a transaction that committed while the
	// statement ran must be returned too (the postgres store looks those up
	// again).
	UpsertContents(ctx context.Context, contents []Content) (map[domain.Hash]StoredContent, error)
	// InsertContentChunks inserts content_chunks rows.
	InsertContentChunks(ctx context.Context, rows []ContentChunk) error
	// ResolveTrees returns a TreeRef for every hash.
	ResolveTrees(ctx context.Context, hashes [][]byte) (map[domain.Hash]TreeRef, error)
	// ReadTrees returns the project's stored trees among ids (listings
	// included); ids the project does not store are absent.
	ReadTrees(ctx context.Context, ids []int64) ([]Row, error)
	// InsertTrees inserts the rows in the given (hash) order, skipping hashes
	// already stored, and returns how many rows it inserted.
	InsertTrees(ctx context.Context, rows []Tree) (int, error)
}

// WriteResult is what WritePushes stored.
type WriteResult struct {
	// RootIDs holds the root tree id of every request, in request order.
	RootIDs []int64
	// Trees and Contents count the rows inserted; Links the content_chunks
	// rows; Bases the base listings read.
	Trees    int
	Contents int
	Links    int
	Bases    int
	// Cacheable holds, when the write was given a cache, the decoded
	// listings of the trees it inserted (up to a quarter of the cache's
	// budget, the roots always) and of the base listings it read from the
	// table. They are committed rows only once the transaction commits: the
	// caller puts them in the cache after the commit
	// (treecache.Cache.PutTrees) and drops them when it rolls back.
	Cacheable      []*treecache.Tree
	cacheableBytes int64
}

// dir is one rebuilt directory of a request with its rebuilt sub-directories.
type dir struct {
	row      *usecase.PushDir
	children []*dir
}

// WritePushes stores the trees of the requests and returns their root tree
// ids. Each request names only the directories it rebuilds, each as a change
// against its base listing (usecase.PushDir); every entry the change does not
// name is carried over from the stored base listing as it is, so nothing is
// looked up, upserted or resolved per unchanged file or sub-directory.
// Requests are written together (a rebase replays several commits in one
// transaction), and the first directory of a hash in request order is the
// one stored.
//
// The statements do not depend on the tree's width or depth: one chunk
// lookup and one content upsert per batch of written files, one
// content_chunks insert per batch of new contents, one tree resolve (which
// also allocates ids for new trees), one read of the base listings of the
// directories that are not stored yet and one tree insert per batch. Each new
// listing is the base listing merged with the change
// (treelisting.MergeEntries) and is stored only when it hashes to the hash
// the request carries.
func WritePushes(ctx context.Context, store Store, reqs []usecase.ApplyPushRequest) (WriteResult, error) {
	return WritePushesCached(ctx, store, nil, reqs)
}

// WritePushesCached is WritePushes reading the base listings from cache
// when it holds them (a listing is immutable, so one read before the
// transaction is as good as one read inside it; a cached listing of another
// project is not taken, the read stays scoped to the project). With a cache,
// the result lists the listings the caller caches once the transaction
// commits (WriteResult.Cacheable); the write itself never fills the cache.
func WritePushesCached(ctx context.Context, store Store, cache *treecache.Cache, reqs []usecase.ApplyPushRequest) (WriteResult, error) {
	var result WriteResult
	roots := make([]*dir, len(reqs))
	var ordered []*dir
	var written []*usecase.PushFileRow
	for i := range reqs {
		dirs, err := buildDirs(&reqs[i])
		if err != nil {
			return result, err
		}
		roots[i] = dirs[0]
		ordered = append(ordered, dirs...)
		for _, d := range dirs {
			for j := range d.row.Files {
				written = append(written, &d.row.Files[j])
			}
		}
	}

	contents, err := writeContents(ctx, store, written, &result)
	if err != nil {
		return result, err
	}

	// The first directory of a hash in request order is the one stored,
	// should two disagree on what the hash does not cover.
	byHash := map[domain.Hash]*dir{}
	hashes := make([]domain.Hash, 0, len(ordered))
	for _, d := range ordered {
		if _, ok := byHash[d.row.Hash]; !ok {
			byHash[d.row.Hash] = d
			hashes = append(hashes, d.row.Hash)
		}
	}
	refs, err := resolveTrees(ctx, store, hashes)
	if err != nil {
		return result, err
	}
	var pending []*dir
	for _, h := range hashes {
		if !refs[h].Stored {
			pending = append(pending, byHash[h])
		}
	}
	projectID := reqs[0].ProjectID.Int64()
	bases, read, err := readBases(ctx, store, cache, projectID, pending)
	if err != nil {
		return result, err
	}
	result.Bases = len(read)
	if cache != nil {
		result.Cacheable = append(result.Cacheable, read...)
	}

	isRoot := make(map[*dir]bool, len(roots))
	for _, root := range roots {
		isRoot[root] = true
	}
	inserted, err := insertListings(ctx, store, pending, func(d *dir) (Tree, []treelisting.Entry, error) {
		entries, err := listingOf(d, bases, refs, contents)
		if err != nil {
			return Tree{}, nil, err
		}
		encoded, err := treelisting.Encode(entries)
		if err != nil {
			return Tree{}, nil, domain.NewErrorInternalServer(fmt.Sprintf("directory %q: %v", d.row.Name, err))
		}
		return Tree{ID: refs[d.row.Hash].ID, Hash: d.row.Hash, Entries: encoded}, entries, nil
	}, func(d *dir, row Tree, entries []treelisting.Entry) {
		if cache == nil {
			return
		}
		// A first push of a big tree writes more listings than the cache
		// keeps: past a quarter of its budget only the roots are kept for
		// it, instead of holding every listing until the commit.
		t := treecache.NewTree(row.ID, projectID, row.Hash, treecache.Compact(entries))
		if !isRoot[d] && result.cacheableBytes+t.Size() > cache.Budget()/cacheableShare {
			return
		}
		result.cacheableBytes += t.Size()
		result.Cacheable = append(result.Cacheable, t)
	})
	result.Trees = inserted
	if err != nil {
		return result, err
	}
	for _, root := range roots {
		result.RootIDs = append(result.RootIDs, refs[root.row.Hash].ID)
	}
	return result, nil
}

// cacheableShare is the share of the cache budget (1/cacheableShare) a
// write collects new listings for (WriteResult.Cacheable).
const cacheableShare = 4

// buildDirs links the request's directories and checks the shape the
// usecase produces: the first directory is the root, every parent is a
// directory of the request listed before its children, names are unique per
// directory and a removed name is neither written nor rebuilt.
func buildDirs(req *usecase.ApplyPushRequest) ([]*dir, error) {
	if len(req.Dirs) == 0 {
		return nil, domain.NewErrorDatabase("push produced no tree nodes")
	}
	if req.Dirs[0].ParentID != nil {
		return nil, domain.NewErrorInternalServer("the first push directory is not the root")
	}
	byID := make(map[int64]*dir, len(req.Dirs))
	ordered := make([]*dir, 0, len(req.Dirs))
	for i := range req.Dirs {
		row := &req.Dirs[i]
		if _, dup := byID[row.ID]; dup {
			return nil, domain.NewErrorInternalServer(fmt.Sprintf("push has two directories with id %d", row.ID))
		}
		d := &dir{row: row}
		if i > 0 {
			if row.ParentID == nil {
				return nil, domain.NewErrorInternalServer("push has more than one root directory")
			}
			parent, ok := byID[*row.ParentID]
			if !ok {
				return nil, domain.NewErrorInternalServer("push directories reference a parent that is not listed before them")
			}
			parent.children = append(parent.children, d)
		}
		byID[row.ID] = d
		ordered = append(ordered, d)
	}
	for _, d := range ordered {
		names := make(map[string]bool, len(d.row.Files)+len(d.children))
		claim := func(name string) error {
			if names[name] {
				return domain.NewErrorInternalServer(fmt.Sprintf("push directory %q names %q twice", d.row.Name, name))
			}
			names[name] = true
			return nil
		}
		for _, f := range d.row.Files {
			if err := claim(f.Name); err != nil {
				return nil, err
			}
		}
		for _, c := range d.children {
			if err := claim(c.row.Name); err != nil {
				return nil, err
			}
		}
		for _, name := range d.row.Removed {
			if err := claim(name); err != nil {
				return nil, err
			}
		}
	}
	return ordered, nil
}

// contentRow is a distinct written content: the first file (in request
// order) that writes it and the row the upsert returned.
type contentRow struct {
	hash   domain.Hash
	file   *usecase.PushFileRow
	stored StoredContent
}

// contentSet holds the written contents sorted by hash: two arrays' worth of
// memory per content instead of maps, which a first push of a million files
// would hold twice.
type contentSet []contentRow

// get returns the stored row of a written content.
func (c contentSet) get(hash domain.Hash) StoredContent {
	i, ok := slices.BinarySearchFunc(c, hash, func(r contentRow, h domain.Hash) int { return bytes.Compare(r.hash[:], h[:]) })
	if !ok {
		return StoredContent{}
	}
	return c[i].stored
}

// writeContents upserts every distinct written content (sorted by hash, so
// concurrent writers lock in the same order) and inserts the chunk lists of
// the ones this write created. It works through the contents in batches of
// contentBatch: the batch's chunks are resolved (pushbatch.ResolveChunks over
// the chunk lists of its contents), then its contents upserted and the chunk
// lists of the new ones inserted, so no more than one batch's chunk ids are
// held. A chunk the project has no row for fails the write with the first
// such hash in file order, as a lookup of the whole push would (only that
// failure resolves every chunk of the push at once); the caller's transaction
// then rolls back what earlier batches wrote.
func writeContents(ctx context.Context, store Store, files []*usecase.PushFileRow, result *WriteResult) (contentSet, error) {
	rows := make(contentSet, 0, len(files))
	for _, f := range files {
		rows = append(rows, contentRow{hash: f.Hash, file: f})
	}
	// Stable, so the first file of a hash (whose size is stored) stays first.
	slices.SortStableFunc(rows, func(a, b contentRow) int { return bytes.Compare(a.hash[:], b.hash[:]) })
	rows = slices.Clip(slices.CompactFunc(rows, func(a, b contentRow) bool { return a.hash == b.hash }))

	links := make([]ContentChunk, 0, min(linkBatch, len(rows)))
	flush := func() error {
		if len(links) == 0 {
			return nil
		}
		err := store.InsertContentChunks(ctx, links)
		result.Links += len(links)
		links = links[:0]
		return err
	}
	for start := 0; start < len(rows); start += contentBatch {
		batch := rows[start:min(start+contentBatch, len(rows))]
		// Files of one hash list the same chunks (the usecase checks every
		// file hash against its chunk list), so the first file's list
		// stands for all of them.
		lists := make([][]domain.Hash, len(batch))
		for i := range batch {
			lists[i] = batch[i].file.ChunkHashes
		}
		chunkIDs, err := pushbatch.ResolveChunks(ctx, store, lists)
		if err != nil {
			if !domain.IsServerError(err) { // a missing chunk
				return nil, firstMissingChunk(ctx, store, files, err)
			}
			return nil, err
		}
		contents := make([]Content, 0, len(batch))
		for _, r := range batch {
			contents = append(contents, Content{Hash: r.hash, Size: r.file.SizeBytes})
		}
		got, err := store.UpsertContents(ctx, contents)
		if err != nil {
			return nil, err
		}
		for i := range batch {
			row, ok := got[batch[i].hash]
			if !ok {
				return nil, domain.NewErrorDatabase(fmt.Sprintf("file content %s was not stored", batch[i].hash))
			}
			batch[i].stored = row
		}
		for i := range batch {
			row := &batch[i]
			if !row.stored.Created {
				continue
			}
			result.Contents++
			for index, hash := range row.file.ChunkHashes {
				id, _ := chunkIDs.Get(hash)
				links = append(links, ContentChunk{ContentID: row.stored.ID, Index: int64(index), ChunkID: id})
				if len(links) >= linkBatch {
					if err := flush(); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return rows, nil
}

// firstMissingChunk turns a batch's missing chunk into the error a lookup of
// the whole push gives: the first missing hash in file order.
func firstMissingChunk(ctx context.Context, store Store, files []*usecase.PushFileRow, batchErr error) error {
	lists := make([][]domain.Hash, len(files))
	for i, f := range files {
		lists[i] = f.ChunkHashes
	}
	if _, err := pushbatch.ResolveChunks(ctx, store, lists); err != nil {
		return err
	}
	return batchErr
}

func resolveTrees(ctx context.Context, store Store, hashes []domain.Hash) (map[domain.Hash]TreeRef, error) {
	refs := make(map[domain.Hash]TreeRef, len(hashes))
	for start := 0; start < len(hashes); start += resolveBatch {
		batch := hashes[start:min(start+resolveBatch, len(hashes))]
		raw := make([][]byte, len(batch))
		for i, h := range batch {
			raw[i] = h.Bytes()
		}
		got, err := store.ResolveTrees(ctx, raw)
		if err != nil {
			return nil, err
		}
		for _, h := range batch {
			ref, ok := got[h]
			if !ok {
				return nil, domain.NewErrorDatabase(fmt.Sprintf("tree %s was not resolved", h))
			}
			refs[h] = ref
		}
	}
	return refs, nil
}

// readBases returns the decoded base listings of the directories: the
// project's listings the cache holds, the others read from the table (one
// statement per baseBatch distinct ids), and the ones it read. A base the
// project does not store is an internal error: the usecase read it from the
// project's tree.
func readBases(ctx context.Context, store Store, cache *treecache.Cache, projectID int64, dirs []*dir) (map[int64]*treecache.Tree, []*treecache.Tree, error) {
	var ids []int64
	bases := map[int64]*treecache.Tree{}
	for _, d := range dirs {
		id := d.row.BaseTreeID
		if _, seen := bases[id]; id == 0 || seen {
			continue
		}
		bases[id] = nil
		if t, ok := cache.Tree(id); ok && t.ProjectID() == projectID {
			bases[id] = t
			continue
		}
		ids = append(ids, id)
	}
	var read []*treecache.Tree
	for start := 0; start < len(ids); start += baseBatch {
		batch := ids[start:min(start+baseBatch, len(ids))]
		rows, err := store.ReadTrees(ctx, batch)
		if err != nil {
			return nil, nil, err
		}
		for _, row := range rows {
			row.ProjectID = projectID // ReadTrees is scoped to the project
			t, err := decodeTree(row)
			if err != nil {
				return nil, nil, err
			}
			bases[row.ID] = t
			read = append(read, t)
		}
	}
	for id, t := range bases {
		if t == nil {
			return nil, nil, domain.NewErrorInternalServer(fmt.Sprintf("base tree %d of a rebuilt directory is not stored in the project", id))
		}
	}
	return bases, read, nil
}

// listingOf builds a rebuilt directory's entries: its base listing merged
// with the written files (content ids and first-stored sizes from contents),
// the rebuilt sub-directories (resolved or allocated ids) and the removed
// names. It checks that the merged entries hash to the hash the request
// carries, so a listing is stored only under the hash of what it lists.
func listingOf(d *dir, bases map[int64]*treecache.Tree, refs map[domain.Hash]TreeRef, contents contentSet) ([]treelisting.Entry, error) {
	puts := make([]treelisting.Entry, 0, len(d.row.Files)+len(d.children))
	for _, f := range d.row.Files {
		c := contents.get(f.Hash)
		puts = append(puts, treelisting.Entry{
			Name:     f.Name,
			Kind:     treelisting.KindFile,
			Mode:     f.Mode,
			ID:       c.ID,
			Hash:     f.Hash,
			Size:     c.Size,
			IsBinary: f.IsBinary,
			Encoding: f.Encoding,
		})
	}
	for _, c := range d.children {
		puts = append(puts, treelisting.Entry{
			Name: c.row.Name,
			Kind: treelisting.KindDir,
			Mode: c.row.Mode,
			ID:   refs[c.row.Hash].ID,
			Hash: c.row.Hash,
		})
	}
	entries, err := bases[d.row.BaseTreeID].Merge(puts, d.row.Removed)
	if err != nil {
		return nil, domain.NewErrorInternalServer(fmt.Sprintf("directory %q: %v", d.row.Name, err))
	}
	if got := HashEntries(entries); got != d.row.Hash {
		return nil, domain.NewErrorInternalServer(fmt.Sprintf("directory %q hashes to %s, not %s", d.row.Name, got, d.row.Hash))
	}
	return entries, nil
}

// HashEntries is the tree hash (treehash.TreeHash) of a listing's entries.
func HashEntries(entries []treelisting.Entry) domain.Hash {
	nfiles := 0
	for i := range entries {
		if !entries[i].IsDir() {
			nfiles++
		}
	}
	files := make([]treehash.FileEntry, 0, nfiles)
	trees := make([]treehash.TreeEntry, 0, len(entries)-nfiles)
	for i := range entries {
		e := &entries[i]
		if e.IsDir() {
			trees = append(trees, treehash.TreeEntry{Name: e.Name, Hash: e.Hash})
		} else {
			files = append(files, treehash.FileEntry{Name: e.Name, Mode: e.Mode, Hash: e.Hash})
		}
	}
	return treehash.TreeHash(files, trees)
}

// insertListings builds and inserts the listings of the directories sorted
// by hash, so concurrent writers take the unique-index locks in the same
// order, one batch of treeBatch at a time (only one batch of encoded
// listings is held), and hands every built row to keep. It fails with
// ErrConcurrentTree when a row was skipped: another transaction stored that
// hash after the resolve, and the ids this write allocated (and listed in
// parents) are not the stored ones.
func insertListings(ctx context.Context, store Store, dirs []*dir, build func(*dir) (Tree, []treelisting.Entry, error), keep func(*dir, Tree, []treelisting.Entry)) (int, error) {
	slices.SortFunc(dirs, func(a, b *dir) int { return bytes.Compare(a.row.Hash[:], b.row.Hash[:]) })
	inserted := 0
	for start := 0; start < len(dirs); start += treeBatch {
		batch := dirs[start:min(start+treeBatch, len(dirs))]
		rows := make([]Tree, 0, len(batch))
		for _, d := range batch {
			row, entries, err := build(d)
			if err != nil {
				return inserted, err
			}
			keep(d, row, entries)
			rows = append(rows, row)
		}
		n, err := store.InsertTrees(ctx, rows)
		if err != nil {
			return inserted, err
		}
		inserted += n
		if n != len(rows) {
			return inserted, ErrConcurrentTree
		}
	}
	return inserted, nil
}
