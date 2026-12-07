package treestore

import (
	"context"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/repository/treelisting"
)

// ReadBatch bounds the tree ids of one Source.Listings call.
const ReadBatch = 500

// ChunkBatch bounds the content ids of one Source.ChunkLists call: a level of
// ReadBatch leaf directories lists tens of thousands of files.
const ChunkBatch = 50000

// ChunkRow is one row of a content's chunk list, with the project of the
// chunk (which is the content's).
type ChunkRow struct {
	ContentID int64
	ProjectID int64
	Chunk     domain.Chunk
}

// Source reads trees rows of one dialect for Reader. Its statements run
// on whatever the context carries (the database handle, or a transaction).
type Source interface {
	// Root reads the id and hash of a tree without its listing; an unknown
	// id is a not found error.
	Root(ctx context.Context, id int64) (Row, error)
	// Listing reads one tree with its listing and project; an unknown id is
	// a not found error.
	Listing(ctx context.Context, id int64) (Row, error)
	// Listings reads the trees among ids (at most ReadBatch, distinct) with
	// their listings and projects; unknown ids are absent.
	Listings(ctx context.Context, ids []int64) ([]Row, error)
	// ChunkLists reads the chunk lists of the contents among ids (at most
	// ChunkBatch, distinct) and hands every row to add, grouped by content
	// and in chunk-index order; contents without chunks (and unknown ids)
	// have no row.
	ChunkLists(ctx context.Context, ids []int64, add func(ChunkRow)) error
}

// Reader serves the tree reads of a branch repository: from the cache when
// the listing is there, otherwise from the Source, filling the cache with
// what it decoded. A nil cache reads every listing from the Source.
//
// Reads made with a context that carries a transaction use the cache but
// never fill it: such a read may see the transaction's own uncommitted rows
// (no transaction writes trees through the context today, but nothing here
// depends on that), and a rolled-back sqlite tree id is allocated again.
//
// Reads made with a context that carries a domain.BulkRead (a full recursive
// manifest) use the cache but fill it sparingly: listings only until the
// bulk read has admitted budget/BulkListingShare bytes of them, chunk lists
// never. Such a walk reads every listing and chunk list of a commit once,
// which at real repository sizes is far more than the budget, so filling
// would only evict what everyday reads reuse.
type Reader struct {
	src   Source
	cache *treecache.Cache
}

// BulkListingShare is the share of the cache budget (1/BulkListingShare) of
// listings one bulk read may add to the cache: the walk reads a tree level by
// level, so that is its top levels.
const BulkListingShare = 16

// NewReader returns a reader over src and cache (nil: no cache).
func NewReader(src Source, cache *treecache.Cache) Reader {
	return Reader{src: src, cache: cache}
}

// fills reports whether a read with ctx may fill the cache.
func (r Reader) fills(ctx context.Context) bool {
	return r.cache != nil && !dbtx.InTx(ctx)
}

// fillsChunks reports whether a read with ctx may cache the chunk lists it
// misses: not inside a transaction, and not for a bulk read.
func (r Reader) fillsChunks(ctx context.Context) bool {
	return r.fills(ctx) && domain.BulkReadFromContext(ctx) == nil
}

// bulkAdmits reports whether a listing of size bytes, read with ctx (which
// fills the cache), may go into it as far as a bulk read is concerned. A
// listing the cache rejects anyway is not counted (the put records the
// rejection).
func (r Reader) bulkAdmits(ctx context.Context, size int64) bool {
	b := domain.BulkReadFromContext(ctx)
	if b == nil || !r.cache.Admits(size) {
		return true
	}
	return b.AdmitListing(size, r.cache.Budget()/BulkListingShare)
}

// decodeTree decodes a row into a Tree (which owns the decoded entries).
func decodeTree(row Row) (*treecache.Tree, error) {
	entries, err := treelisting.Decode(row.Entries)
	if err != nil {
		return nil, corrupt(row.ID, err)
	}
	return treecache.NewTree(row.ID, row.ProjectID, hashOf(row.Hash), entries), nil
}

// Root returns the node of a commit's root tree: a cached listing gives its
// hash, otherwise one Source.Root read.
func (r Reader) Root(ctx context.Context, id int64) (*domain.TreeNode, error) {
	if t, ok := r.cache.Tree(id); ok {
		return RootNode(id, t.Hash().Bytes()), nil
	}
	row, err := r.src.Root(ctx, id)
	if err != nil {
		return nil, err
	}
	return RootNode(row.ID, row.Hash), nil
}

// tree returns the decoded listing of one tree: cached, or read and cached.
func (r Reader) tree(ctx context.Context, id int64) (*treecache.Tree, error) {
	if t, ok := r.cache.Tree(id); ok {
		return t, nil
	}
	row, err := r.src.Listing(ctx, id)
	if err != nil {
		return nil, err
	}
	t, err := decodeTree(row)
	if err != nil {
		return nil, err
	}
	if r.fills(ctx) && r.bulkAdmits(ctx, t.Size()) {
		r.cache.PutTree(t)
	}
	return t, nil
}

// ChildDir returns the sub-directory name of the tree parentID, or a not
// found error when there is none (or the entry is a file). Without a cache
// entry it reads the listing; it decodes the whole listing only when the
// cache keeps it, otherwise it searches the encoded listing (FindDir, one
// restart group decoded).
func (r Reader) ChildDir(ctx context.Context, parentID int64, name string) (*domain.TreeNode, error) {
	if t, ok := r.cache.Tree(parentID); ok {
		return dirOf(t, name)
	}
	row, err := r.src.Listing(ctx, parentID)
	if err != nil {
		return nil, err
	}
	if r.fills(ctx) {
		l, err := treelisting.Open(row.Entries)
		if err != nil {
			return nil, corrupt(row.ID, err)
		}
		size := treecache.EstimateSize(l.Len(), len(row.Entries))
		if r.cache.Admits(size) && r.bulkAdmits(ctx, size) {
			t, err := decodeTree(row)
			if err != nil {
				return nil, err
			}
			r.cache.PutTree(t)
			return dirOf(t, name)
		}
	}
	return FindDir(row, name)
}

func dirOf(t *treecache.Tree, name string) (*domain.TreeNode, error) {
	e, ok := t.Find(name)
	if !ok || !e.IsDir() {
		return nil, domain.NewErrorRecordNotFound()
	}
	return e.TreeNode(), nil
}

// Entries returns the entries of one tree in name order, without chunk
// lists.
func (r Reader) Entries(ctx context.Context, id int64) ([]domain.TreeEntry, error) {
	t, err := r.tree(ctx, id)
	if err != nil {
		return nil, err
	}
	return t.TreeEntries(), nil
}

// Level returns the decoded content of the trees ids (DecodeLevel): cached
// listings as they are, the others read in batches of ReadBatch and cached.
// Unknown ids are absent. Every file and node is a fresh value.
func (r Reader) Level(ctx context.Context, ids []int64) (Level, error) {
	unique := make([]int64, 0, len(ids))
	trees := make(map[int64]*treecache.Tree, len(ids))
	var misses []int64
	for _, id := range ids {
		if _, seen := trees[id]; seen {
			continue
		}
		t, _ := r.cache.Tree(id)
		trees[id] = t
		unique = append(unique, id)
		if t == nil {
			misses = append(misses, id)
		}
	}
	fill := r.fills(ctx)
	for start := 0; start < len(misses); start += ReadBatch {
		rows, err := r.src.Listings(ctx, misses[start:min(start+ReadBatch, len(misses))])
		if err != nil {
			return Level{}, err
		}
		for _, row := range rows {
			t, err := decodeTree(row)
			if err != nil {
				return Level{}, err
			}
			trees[row.ID] = t
			if fill && r.bulkAdmits(ctx, t.Size()) {
				r.cache.PutTree(t)
			}
		}
	}
	level := Level{Files: map[int64][]*domain.File{}, Dirs: map[int64][]*domain.TreeNode{}}
	seen := map[int64]struct{}{}
	for _, id := range unique {
		t := trees[id]
		if t == nil {
			continue
		}
		files, dirs := t.Domain()
		if len(files) > 0 {
			level.Files[id] = files
		}
		if len(dirs) > 0 {
			level.Dirs[id] = dirs
		}
		for _, f := range files {
			if _, ok := seen[f.ID]; ok {
				continue
			}
			seen[f.ID] = struct{}{}
			level.ContentIDs = append(level.ContentIDs, f.ID)
		}
	}
	return level, nil
}

// chunkLists returns the chunk lists of the contents ids: cached ones, the
// others read in batches of ChunkBatch and cached (not for a bulk read). The slices are the
// cache's (or freshly read): callers copy them before handing them out.
// Contents without chunks are absent (and are read again every time: an
// empty result does not tell an empty content from an unknown id).
func (r Reader) chunkLists(ctx context.Context, ids []int64) (map[int64][]domain.Chunk, error) {
	out := make(map[int64][]domain.Chunk, len(ids))
	var misses []int64
	if r.cache == nil {
		misses = distinct(ids)
	} else {
		seen := make(map[int64]struct{}, len(ids))
		for _, id := range ids {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			if l, ok := r.cache.ChunkList(id); ok {
				out[id] = l.Shared()
				continue
			}
			misses = append(misses, id)
		}
	}
	var projects map[int64]int64
	if r.fillsChunks(ctx) {
		projects = make(map[int64]int64, len(misses))
	}
	add := func(row ChunkRow) {
		out[row.ContentID] = append(out[row.ContentID], row.Chunk)
		if projects != nil {
			projects[row.ContentID] = row.ProjectID
		}
	}
	for start := 0; start < len(misses); start += ChunkBatch {
		if err := r.src.ChunkLists(ctx, misses[start:min(start+ChunkBatch, len(misses))], add); err != nil {
			return nil, err
		}
	}
	for id, project := range projects {
		r.cache.PutChunkList(treecache.NewChunkList(id, project, out[id]))
	}
	return out, nil
}

// distinct drops repeated ids, keeping first-seen order (ids itself when it
// has none).
func distinct(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := ids[:0:0]
	dup := false
	for i, id := range ids {
		if _, ok := seen[id]; ok {
			if !dup {
				dup = true
				out = append(make([]int64, 0, len(ids)), ids[:i]...)
			}
			continue
		}
		seen[id] = struct{}{}
		if dup {
			out = append(out, id)
		}
	}
	if !dup {
		return ids
	}
	return out
}

// Chunks returns the chunk lists of the contents ids (File.ID), each a fresh
// slice in chunk-index order. Contents without chunks (and unknown ids) have
// no entry.
func (r Reader) Chunks(ctx context.Context, ids []int64) (map[int64][]domain.Chunk, error) {
	lists, err := r.chunkLists(ctx, ids)
	if err != nil {
		return nil, err
	}
	for id, l := range lists {
		lists[id] = append([]domain.Chunk(nil), l...)
	}
	return lists, nil
}

// Files returns the files of the trees ids with their chunk lists (Level,
// then the chunk lists of its contents), keyed by tree id. Every file has
// its own File value and chunk slice (AttachChunks).
func (r Reader) Files(ctx context.Context, ids []int64) (map[int64][]*domain.File, error) {
	level, err := r.Level(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(level.ContentIDs) == 0 {
		return level.Files, nil
	}
	lists, err := r.chunkLists(ctx, level.ContentIDs)
	if err != nil {
		return nil, err
	}
	AttachChunks(level.Files, lists)
	return level.Files, nil
}
