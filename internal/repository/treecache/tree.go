package treecache

import (
	"strings"
	"unsafe"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treelisting"
)

// Tree is one stored directory listing, decoded: the trees row of a project
// (id, project_id, hash, entries). Rows are never updated, so a Tree is
// immutable and shared by every goroutine that reads it. Nothing a method
// returns aliases its memory: domain values and entry slices are fresh
// copies (strings are immutable in Go and may be shared).
type Tree struct {
	id        int64
	projectID int64
	hash      domain.Hash
	entries   []treelisting.Entry
	size      int64
}

var (
	entrySize = int64(unsafe.Sizeof(treelisting.Entry{}))
	treeSize  = int64(unsafe.Sizeof(Tree{}))
)

// NewTree wraps decoded entries (in name order, as treelisting.Decode returns
// them) as the tree with the given id. The Tree takes ownership of entries:
// the caller must not change them afterwards. Decode gives every listing its
// own slice and one name string, so a decoded listing is owned as it is; a
// listing merged from other entries (a push) goes through Compact first.
func NewTree(id, projectID int64, hash domain.Hash, entries []treelisting.Entry) *Tree {
	t := &Tree{id: id, projectID: projectID, hash: hash, entries: entries}
	t.size = t.footprint()
	return t
}

// Compact returns a copy of entries whose names live in one fresh string,
// so a cached listing neither pins the memory its names were sliced from
// (a push request, another listing) nor shares it, and its size is exactly
// what Size accounts.
func Compact(entries []treelisting.Entry) []treelisting.Entry {
	n := 0
	for i := range entries {
		n += len(entries[i].Name)
	}
	var b strings.Builder
	b.Grow(n)
	for i := range entries {
		b.WriteString(entries[i].Name)
	}
	names := b.String()
	out := make([]treelisting.Entry, len(entries))
	start := 0
	for i := range entries {
		out[i] = entries[i]
		end := start + len(entries[i].Name)
		out[i].Name = names[start:end]
		start = end
	}
	return out
}

// footprint is the memory the tree holds: the Tree itself, its entry slice
// (by capacity), the names and any encoding spelled out. The names of a
// decoded or compacted listing share one string, so their lengths add up to
// it; encodings with a one-byte code are package constants.
func (t *Tree) footprint() int64 {
	size := treeSize + int64(cap(t.entries))*entrySize
	for i := range t.entries {
		e := &t.entries[i]
		size += int64(len(e.Name))
		if e.Encoding != "" && e.Encoding != treelisting.EncodingRaw && e.Encoding != treelisting.EncodingZstd {
			size += int64(len(e.Encoding))
		}
	}
	return size
}

// EstimateSize is the footprint a listing of count entries encoded in
// rawLen bytes will have once decoded, without decoding it: the entries,
// plus the encoded length as an upper bound for the names. It lets a caller
// skip decoding a listing the cache would not admit.
func EstimateSize(count, rawLen int) int64 {
	return treeSize + int64(count)*entrySize + int64(rawLen)
}

func (t *Tree) project() int64 { return t.projectID }

// ID is the tree id.
func (t *Tree) ID() int64 { return t.id }

// ProjectID is the project the tree belongs to.
func (t *Tree) ProjectID() int64 { return t.projectID }

// Hash is the tree hash.
func (t *Tree) Hash() domain.Hash { return t.hash }

// Len is the number of entries.
func (t *Tree) Len() int { return len(t.entries) }

// Size is the memory the tree holds, as the cache accounts it (without the
// cache's own per-entry bookkeeping).
func (t *Tree) Size() int64 { return t.size }

// Domain returns the files and sub-directories as fresh domain values, each
// in name order, the files carrying the tree id (treelisting.ToDomain).
func (t *Tree) Domain() (files []*domain.File, dirs []*domain.TreeNode) {
	return treelisting.ToDomain(t.entries, t.id)
}

// Find returns a copy of the entry called name.
func (t *Tree) Find(name string) (treelisting.Entry, bool) {
	lo, hi := 0, len(t.entries)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if t.entries[mid].Name < name {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(t.entries) && t.entries[lo].Name == name {
		return t.entries[lo], true
	}
	return treelisting.Entry{}, false
}

// TreeEntries returns the entries as fresh domain tree entries, in name
// order.
func (t *Tree) TreeEntries() []domain.TreeEntry {
	out := make([]domain.TreeEntry, len(t.entries))
	for i := range t.entries {
		e := &t.entries[i]
		out[i] = domain.TreeEntry{
			Name:      e.Name,
			IsDir:     e.IsDir(),
			Mode:      e.Mode,
			ID:        e.ID,
			Hash:      e.Hash,
			SizeBytes: e.Size,
			IsBinary:  e.IsBinary,
			Encoding:  e.Encoding,
		}
	}
	return out
}

// Merge returns the entries changed by puts and deletes in a fresh slice
// (treelisting.MergeEntries); the tree is only read. A nil tree is the empty
// listing.
func (t *Tree) Merge(puts []treelisting.Entry, deletes []string) ([]treelisting.Entry, error) {
	var base []treelisting.Entry
	if t != nil {
		base = t.entries
	}
	return treelisting.MergeEntries(base, puts, deletes)
}

// ChunkList is the chunk list of one stored content (content_chunks joined
// with chunks), in chunk-index order. It is immutable and shared like Tree.
type ChunkList struct {
	contentID int64
	projectID int64
	chunks    []domain.Chunk
	size      int64
}

var (
	chunkSize     = int64(unsafe.Sizeof(domain.Chunk{}))
	chunkListSize = int64(unsafe.Sizeof(ChunkList{}))
)

// NewChunkList wraps the chunk list of a content; it takes ownership of
// chunks.
func NewChunkList(contentID, projectID int64, chunks []domain.Chunk) *ChunkList {
	return &ChunkList{
		contentID: contentID,
		projectID: projectID,
		chunks:    chunks,
		size:      chunkListSize + int64(cap(chunks))*chunkSize,
	}
}

func (l *ChunkList) project() int64 { return l.projectID }

// ContentID is the content id.
func (l *ChunkList) ContentID() int64 { return l.contentID }

// Size is the memory the list holds, as the cache accounts it.
func (l *ChunkList) Size() int64 { return l.size }

// Len is the number of chunks.
func (l *ChunkList) Len() int { return len(l.chunks) }

// Chunks returns a fresh copy of the chunks.
func (l *ChunkList) Chunks() []domain.Chunk {
	return append([]domain.Chunk(nil), l.chunks...)
}

// Shared returns the cached slice itself, for a caller that copies it
// before anything can change it (treestore.AttachChunks gives every file its
// own copy). It must never be handed out or written.
func (l *ChunkList) Shared() []domain.Chunk { return l.chunks }
