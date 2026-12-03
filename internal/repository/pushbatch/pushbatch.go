// Package pushbatch batches the bulk statements of a push. Both push
// repositories resolve a push's chunks through ResolveChunks (ChunkLookup) and
// insert chunk rows through InsertChunkRows/InsertHashes.
package pushbatch

import (
	"context"

	"github.com/nipalab/nipa/internal/domain"
)

// lookupBatch bounds the hashes of one chunk lookup; sqlite expands them into
// bound variables.
var lookupBatch = 500

// ChunkLookup resolves the project's chunk ids by hash.
type ChunkLookup interface {
	// ChunkIDs returns the ids of the chunks the project holds, for the hashes
	// that exist; unknown or unlinked hashes are simply absent.
	ChunkIDs(ctx context.Context, hashes [][]byte) (map[domain.Hash]int64, error)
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
