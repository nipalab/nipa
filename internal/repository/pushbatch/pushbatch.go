// Package pushbatch batches the bulk statements of a push. Both push
// repositories resolve a push's chunks through ResolveChunks (ChunkLookup) and
// insert chunk rows through InsertChunkRows/InsertHashes. InsertNodes and
// InsertFiles (Store, over NodeRow and FileRow) are the old tree layout's
// write path (tree_nodes / files / file_chunks); no repository runs them since
// the tree conversion, and they stay, with LegacyRows, for the old-layout
// fixtures of the conversion tests.
package pushbatch

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/nipalab/nipa/internal/domain"
)

var (
	// lookupBatch bounds the hashes of one chunk lookup; sqlite expands them
	// into bound variables.
	lookupBatch = 500
	// fileBatch and linkBatch bound the rows of one bulk insert, which keeps a
	// single statement a moderate size on very large pushes.
	fileBatch = 5000
	linkBatch = 20000
	// nodeBatch bounds the tree nodes of one bulk insert.
	nodeBatch = 5000
)

// NodeRow is an old-layout tree node (directory) to insert. IDs are logical
// and parent-first; InsertNodes maps them to row ids.
type NodeRow struct {
	ID       int64
	Hash     domain.Hash
	Name     string
	Mode     int
	ParentID *int64
}

// FileRow is an old-layout file row attached to the node with the logical id
// TreeID.
type FileRow struct {
	Name        string
	Mode        int
	SizeBytes   int64
	IsBinary    bool
	Encoding    string
	Hash        domain.Hash
	TreeID      int64
	ChunkHashes []domain.Hash
}

// FileKey identifies an inserted file: names are unique within a tree node.
type FileKey struct {
	TreeID int64
	Name   string
}

// NodeKey identifies an inserted tree node: names are unique within a parent
// node. ParentID is 0 for the root, which has no parent.
type NodeKey struct {
	ParentID int64
	Name     string
}

// ChunkLookup resolves the project's chunk ids by hash.
type ChunkLookup interface {
	// ChunkIDs returns the ids of the chunks the project holds, for the hashes
	// that exist; unknown or unlinked hashes are simply absent.
	ChunkIDs(ctx context.Context, hashes [][]byte) (map[domain.Hash]int64, error)
}

// Store runs the bulk statements of one dialect inside the push transaction.
type Store interface {
	// InsertNodes inserts the JSON array of tree node rows, in array order,
	// and returns their ids.
	InsertNodes(ctx context.Context, payload []byte) (map[NodeKey]int64, error)
	// ChunkIDs returns the ids of the chunks the project holds, for the hashes
	// that exist; unknown or unlinked hashes are simply absent.
	ChunkIDs(ctx context.Context, hashes [][]byte) (map[domain.Hash]int64, error)
	// InsertFiles inserts the JSON array of file rows and returns their ids.
	InsertFiles(ctx context.Context, payload []byte) (map[FileKey]int64, error)
	// InsertLinks inserts the JSON array of [file_id, chunk_id, chunk_index].
	InsertLinks(ctx context.Context, payload []byte) error
}

type nodeRow struct {
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	Mode     int64  `json:"mode"`
	ParentID *int64 `json:"parent_tree_id"`
}

type fileRow struct {
	Name      string `json:"name"`
	Mode      int64  `json:"mode"`
	TreeID    int64  `json:"tree_id"`
	Hash      string `json:"hash"`
	SizeBytes int64  `json:"size_bytes"`
	IsBinary  bool   `json:"is_binary"`
	Encoding  string `json:"encoding"`
}

// InsertNodes inserts the tree nodes of a push and maps their logical ids to
// the real ones. A node's parent must come before it (the push builds them
// breadth first), so the nodes go in one statement per tree level, not one
// per node: a push that rebuilds a directory of a wide tree writes a row for
// every sibling directory it keeps, which used to be one round trip each.
// Within a level, rows keep the request order, and so do their ids.
func InsertNodes(ctx context.Context, store Store, nodes []NodeRow) (map[int64]int64, error) {
	ids := make(map[int64]int64, len(nodes))
	pending := nodes
	for len(pending) > 0 {
		var level, later []NodeRow
		for _, n := range pending {
			if n.ParentID != nil {
				if _, ok := ids[*n.ParentID]; !ok {
					later = append(later, n)
					continue
				}
			}
			level = append(level, n)
		}
		if len(level) == 0 {
			return nil, domain.NewErrorInternalServer("push tree nodes reference a parent that is not in the push")
		}
		for start := 0; start < len(level); start += nodeBatch {
			batch := level[start:min(start+nodeBatch, len(level))]
			rows := make([]nodeRow, 0, len(batch))
			keys := make(map[NodeKey]struct{}, len(batch))
			for _, n := range batch {
				row := nodeRow{Hash: hex.EncodeToString(n.Hash.Bytes()), Name: n.Name, Mode: int64(n.Mode)}
				key := NodeKey{Name: n.Name}
				if n.ParentID != nil {
					parent := ids[*n.ParentID]
					row.ParentID = &parent
					key.ParentID = parent
				}
				if _, dup := keys[key]; dup {
					return nil, domain.NewErrorInternalServer(fmt.Sprintf("push has two tree nodes named %q under one parent", n.Name))
				}
				keys[key] = struct{}{}
				rows = append(rows, row)
			}
			payload, err := json.Marshal(rows)
			if err != nil {
				return nil, domain.NewErrorInternalServer(err.Error())
			}
			inserted, err := store.InsertNodes(ctx, payload)
			if err != nil {
				return nil, err
			}
			for i, n := range batch {
				key := NodeKey{Name: n.Name}
				if rows[i].ParentID != nil {
					key.ParentID = *rows[i].ParentID
				}
				id, ok := inserted[key]
				if !ok {
					return nil, domain.NewErrorDatabase(fmt.Sprintf("inserted tree node %q was not returned", n.Name))
				}
				ids[n.ID] = id
			}
		}
		pending = later
	}
	return ids, nil
}

// ResolveChunks looks up every chunk of the files' chunk lists (one list per
// file) in as few queries as possible and fails with the first missing hash in
// file order, before anything is written.
func ResolveChunks(ctx context.Context, store ChunkLookup, chunkLists [][]domain.Hash) (map[domain.Hash]int64, error) {
	var distinct [][]byte
	seen := map[domain.Hash]struct{}{}
	for _, list := range chunkLists {
		for _, hash := range list {
			if _, ok := seen[hash]; ok {
				continue
			}
			seen[hash] = struct{}{}
			distinct = append(distinct, hash.Bytes())
		}
	}

	ids := make(map[domain.Hash]int64, len(distinct))
	for start := 0; start < len(distinct); start += lookupBatch {
		end := min(start+lookupBatch, len(distinct))
		found, err := store.ChunkIDs(ctx, distinct[start:end])
		if err != nil {
			return nil, err
		}
		for hash, id := range found {
			ids[hash] = id
		}
	}

	for _, list := range chunkLists {
		for _, hash := range list {
			if _, ok := ids[hash]; !ok {
				return nil, domain.NewErrorUser("missing chunk data for " + hash.String())
			}
		}
	}
	return ids, nil
}

// InsertFiles inserts the files and then their chunk links. nodeIDs maps the
// logical tree ids of the request to real node ids and chunkIDs comes from
// ResolveChunks.
func InsertFiles(ctx context.Context, store Store, files []FileRow, nodeIDs map[int64]int64, chunkIDs map[domain.Hash]int64) error {
	fileIDs := make([]int64, len(files))
	for start := 0; start < len(files); start += fileBatch {
		end := min(start+fileBatch, len(files))
		rows := make([]fileRow, 0, end-start)
		for _, f := range files[start:end] {
			rows = append(rows, fileRow{
				Name:      f.Name,
				Mode:      int64(f.Mode),
				TreeID:    nodeIDs[f.TreeID],
				Hash:      hex.EncodeToString(f.Hash.Bytes()),
				SizeBytes: f.SizeBytes,
				IsBinary:  f.IsBinary,
				Encoding:  f.Encoding,
			})
		}
		payload, err := json.Marshal(rows)
		if err != nil {
			return domain.NewErrorInternalServer(err.Error())
		}
		ids, err := store.InsertFiles(ctx, payload)
		if err != nil {
			return err
		}
		for i, f := range files[start:end] {
			id, ok := ids[FileKey{TreeID: nodeIDs[f.TreeID], Name: f.Name}]
			if !ok {
				return domain.NewErrorDatabase(fmt.Sprintf("inserted file %q was not returned", f.Name))
			}
			fileIDs[start+i] = id
		}
	}

	links := make([][3]int64, 0, min(linkBatch, len(files)))
	flush := func() error {
		if len(links) == 0 {
			return nil
		}
		payload, err := json.Marshal(links)
		if err != nil {
			return domain.NewErrorInternalServer(err.Error())
		}
		links = links[:0]
		return store.InsertLinks(ctx, payload)
	}
	for i, f := range files {
		for index, hash := range f.ChunkHashes {
			links = append(links, [3]int64{fileIDs[i], chunkIDs[hash], int64(index)})
			if len(links) >= linkBatch {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
	return flush()
}
