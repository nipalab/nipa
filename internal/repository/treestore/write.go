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
	// InsertTrees inserts the rows in the given (hash) order, skipping hashes
	// already stored, and returns how many rows it inserted.
	InsertTrees(ctx context.Context, rows []Tree) (int, error)
}

// WriteResult is what WritePushes stored.
type WriteResult struct {
	// RootIDs holds the root tree id of every request, in request order.
	RootIDs []int64
	// Trees and Contents count the rows inserted; Links the content_chunks
	// rows.
	Trees    int
	Contents int
	Links    int
}

// node is one request node with its children and files.
type node struct {
	row      *usecase.PushNodeRow
	children []*node
	files    []*usecase.PushFileRow
	root     bool
}

// rebuilt reports whether the node is a directory the request lists in full
// (the root, or any directory with files or sub-directories) rather than a
// reference to a stored directory it keeps unchanged.
func (n *node) rebuilt() bool {
	return n.root || len(n.children) > 0 || len(n.files) > 0 || n.row.Hash == EmptyTreeHash
}

// WritePushes stores the trees of the requests (today's push request shape:
// every rebuilt directory with all its files and their chunk lists, plus a
// reference node per kept sub-directory) and returns their root tree ids.
// Requests are written together, so a later request may keep a directory an
// earlier one rebuilt (a rebase replays several commits in one transaction).
//
// The statements do not depend on the tree depth: one chunk lookup and one
// content upsert per batch, one content_chunks insert per batch of new
// contents, one tree resolve (which also allocates ids for new trees) and one
// tree insert per batch. A kept directory that is not stored is an internal
// error, never a silent re-create.
func WritePushes(ctx context.Context, store Store, reqs []usecase.ApplyPushRequest) (WriteResult, error) {
	var result WriteResult
	var allFiles []usecase.PushFileRow
	roots := make([]*node, len(reqs))
	var ordered []*node
	for i := range reqs {
		nodes, err := buildNodes(&reqs[i])
		if err != nil {
			return result, err
		}
		roots[i] = nodes[0]
		ordered = append(ordered, nodes...)
		allFiles = append(allFiles, reqs[i].Files...)
	}

	chunkIDs, err := pushbatch.ResolveChunks(ctx, store, allFiles)
	if err != nil {
		return result, err
	}
	contents, err := writeContents(ctx, store, allFiles, chunkIDs, &result)
	if err != nil {
		return result, err
	}

	// Every hash the requests name: rebuilt directories (to reuse a stored
	// listing or allocate an id) and kept ones (to find the stored row).
	rebuiltByHash := map[domain.Hash]*node{}
	var rebuiltOrder []domain.Hash
	keptHashes := map[domain.Hash]string{}
	for _, n := range ordered {
		if n.rebuilt() {
			// The first directory of a hash in request order is the one
			// stored, should two disagree on what the hash does not cover.
			if _, ok := rebuiltByHash[n.row.Hash]; !ok {
				rebuiltByHash[n.row.Hash] = n
				rebuiltOrder = append(rebuiltOrder, n.row.Hash)
			}
			continue
		}
		keptHashes[n.row.Hash] = n.row.Name
	}
	all := make([]domain.Hash, 0, len(rebuiltByHash)+len(keptHashes))
	all = append(all, rebuiltOrder...)
	for h := range keptHashes {
		if _, ok := rebuiltByHash[h]; !ok {
			all = append(all, h)
		}
	}
	refs, err := resolveTrees(ctx, store, all)
	if err != nil {
		return result, err
	}
	for h, name := range keptHashes {
		if _, ok := rebuiltByHash[h]; ok {
			continue
		}
		if !refs[h].Stored {
			return result, domain.NewErrorInternalServer(fmt.Sprintf("kept directory %q (tree %s) is not stored in the project", name, h))
		}
	}

	var rows []Tree
	for _, h := range rebuiltOrder {
		ref := refs[h]
		if ref.Stored {
			continue
		}
		entries, err := listingOf(rebuiltByHash[h], refs, contents)
		if err != nil {
			return result, err
		}
		rows = append(rows, Tree{ID: ref.ID, Hash: h, Entries: entries})
	}
	inserted, err := insertTrees(ctx, store, rows)
	if err != nil {
		return result, err
	}
	result.Trees = inserted
	for _, root := range roots {
		result.RootIDs = append(result.RootIDs, refs[root.row.Hash].ID)
	}
	return result, nil
}

func walk(n *node, fn func(*node)) {
	stack := []*node{n}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		fn(cur)
		stack = append(stack, cur.children...)
	}
}

// buildNodes links the request's nodes and files and checks the shape the
// usecase produces: the first node is the root, every parent and file tree is
// a node of the request, names are unique per directory.
func buildNodes(req *usecase.ApplyPushRequest) ([]*node, error) {
	if len(req.Nodes) == 0 {
		return nil, domain.NewErrorDatabase("push produced no tree nodes")
	}
	byID := make(map[int64]*node, len(req.Nodes))
	ordered := make([]*node, 0, len(req.Nodes))
	for i := range req.Nodes {
		row := &req.Nodes[i]
		if _, dup := byID[row.ID]; dup {
			return nil, domain.NewErrorInternalServer(fmt.Sprintf("push has two tree nodes with id %d", row.ID))
		}
		n := &node{row: row}
		byID[row.ID] = n
		ordered = append(ordered, n)
	}
	root := ordered[0]
	if req.Nodes[0].ParentID != nil {
		return nil, domain.NewErrorInternalServer("the first push tree node is not the root")
	}
	root.root = true
	for i := 1; i < len(req.Nodes); i++ {
		row := &req.Nodes[i]
		if row.ParentID == nil {
			return nil, domain.NewErrorInternalServer("push has more than one root tree node")
		}
		parent, ok := byID[*row.ParentID]
		if !ok {
			return nil, domain.NewErrorInternalServer("push tree nodes reference a parent that is not in the push")
		}
		parent.children = append(parent.children, byID[row.ID])
	}
	for i := range req.Files {
		f := &req.Files[i]
		parent, ok := byID[f.TreeID]
		if !ok {
			return nil, domain.NewErrorInternalServer(fmt.Sprintf("push file %q references a tree node that is not in the push", f.Name))
		}
		parent.files = append(parent.files, f)
	}
	// A node reachable from the root only: a cycle through ParentID would
	// have left some node unreachable.
	reached := 0
	walk(root, func(*node) { reached++ })
	if reached != len(req.Nodes) {
		return nil, domain.NewErrorInternalServer("push tree nodes do not form one tree")
	}
	return ordered, nil
}

// writeContents upserts every distinct file content (sorted by hash, so
// concurrent writers lock in the same order) and inserts the chunk lists of
// the ones this write created.
func writeContents(ctx context.Context, store Store, files []usecase.PushFileRow, chunkIDs map[domain.Hash]int64, result *WriteResult) (map[domain.Hash]StoredContent, error) {
	first := map[domain.Hash]*usecase.PushFileRow{}
	var distinct []Content
	for i := range files {
		f := &files[i]
		if _, ok := first[f.Hash]; ok {
			continue
		}
		first[f.Hash] = f
		distinct = append(distinct, Content{Hash: f.Hash, Size: f.SizeBytes})
	}
	slices.SortFunc(distinct, func(a, b Content) int { return bytes.Compare(a.Hash[:], b.Hash[:]) })

	stored := make(map[domain.Hash]StoredContent, len(distinct))
	for start := 0; start < len(distinct); start += contentBatch {
		batch := distinct[start:min(start+contentBatch, len(distinct))]
		got, err := store.UpsertContents(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, c := range batch {
			row, ok := got[c.Hash]
			if !ok {
				return nil, domain.NewErrorDatabase(fmt.Sprintf("file content %s was not stored", c.Hash))
			}
			stored[c.Hash] = row
		}
	}

	links := make([]ContentChunk, 0, min(linkBatch, len(distinct)))
	flush := func() error {
		if len(links) == 0 {
			return nil
		}
		err := store.InsertContentChunks(ctx, links)
		result.Links += len(links)
		links = links[:0]
		return err
	}
	for _, c := range distinct {
		row := stored[c.Hash]
		if !row.Created {
			continue
		}
		result.Contents++
		for index, hash := range first[c.Hash].ChunkHashes {
			links = append(links, ContentChunk{ContentID: row.ID, Index: int64(index), ChunkID: chunkIDs[hash]})
			if len(links) >= linkBatch {
				if err := flush(); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return stored, nil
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

// listingOf encodes a rebuilt directory and checks that its entries hash to
// the hash the request carries: a listing is stored under the hash of what it
// lists.
func listingOf(n *node, refs map[domain.Hash]TreeRef, contents map[domain.Hash]StoredContent) ([]byte, error) {
	entries := make([]treelisting.Entry, 0, len(n.files)+len(n.children))
	fileEntries := make([]treehash.FileEntry, 0, len(n.files))
	treeEntries := make([]treehash.TreeEntry, 0, len(n.children))
	for _, f := range n.files {
		c := contents[f.Hash]
		entries = append(entries, treelisting.Entry{
			Name:     f.Name,
			Kind:     treelisting.KindFile,
			Mode:     f.Mode,
			ID:       c.ID,
			Hash:     f.Hash,
			Size:     c.Size,
			IsBinary: f.IsBinary,
			Encoding: f.Encoding,
		})
		fileEntries = append(fileEntries, treehash.FileEntry{Name: f.Name, Mode: f.Mode, Hash: f.Hash})
	}
	for _, c := range n.children {
		entries = append(entries, treelisting.Entry{
			Name: c.row.Name,
			Kind: treelisting.KindDir,
			Mode: c.row.Mode,
			ID:   refs[c.row.Hash].ID,
			Hash: c.row.Hash,
		})
		treeEntries = append(treeEntries, treehash.TreeEntry{Name: c.row.Name, Hash: c.row.Hash})
	}
	if got := treehash.TreeHash(fileEntries, treeEntries); got != n.row.Hash {
		return nil, domain.NewErrorInternalServer(fmt.Sprintf("directory %q hashes to %s, not %s", n.row.Name, got, n.row.Hash))
	}
	treelisting.SortEntries(entries)
	encoded, err := treelisting.Encode(entries)
	if err != nil {
		return nil, domain.NewErrorInternalServer(fmt.Sprintf("directory %q: %v", n.row.Name, err))
	}
	return encoded, nil
}

// insertTrees inserts the new listings sorted by hash, so concurrent writers
// take the unique-index locks in the same order, and fails with
// ErrConcurrentTree when a row was skipped: another transaction stored that
// hash after the resolve, and the ids this write allocated (and listed in
// parents) are not the stored ones.
func insertTrees(ctx context.Context, store Store, rows []Tree) (int, error) {
	slices.SortFunc(rows, func(a, b Tree) int { return bytes.Compare(a.Hash[:], b.Hash[:]) })
	inserted := 0
	for start := 0; start < len(rows); start += treeBatch {
		batch := rows[start:min(start+treeBatch, len(rows))]
		n, err := store.InsertTrees(ctx, batch)
		if err != nil {
			return inserted, err
		}
		inserted += n
		if n != len(batch) {
			return inserted, ErrConcurrentTree
		}
	}
	return inserted, nil
}
