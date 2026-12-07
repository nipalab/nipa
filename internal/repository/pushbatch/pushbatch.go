// Package pushbatch batches the bulk statements of a push. Both push
// repositories resolve a push's chunks through ResolveChunks (ChunkLookup) and
// insert chunk rows through InsertChunkRows/InsertHashes.
package pushbatch

import (
	"bytes"
	"context"
	"slices"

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

// ChunkIDs maps the chunk hashes of a push to their ids. It is two sorted
// arrays (40 bytes per distinct chunk) rather than a map: the first push of a
// big repository resolves millions of chunks.
type ChunkIDs struct {
	hashes []domain.Hash
	ids    []int64
	// buckets[b] is the first index whose hash starts with the two bytes b
	// (only for big sets); a lookup then searches about n/65536 hashes.
	buckets []int32
}

// notFound marks a hash the project has no chunk row for while
// ResolveChunks still checks the list (a returned ChunkIDs holds none).
const notFound = -1

// bucketMin is the size from which ChunkIDs indexes its hashes by their
// first two bytes.
const bucketMin = 1 << 14

// NewChunkIDs builds a ChunkIDs from ids looked up elsewhere.
func NewChunkIDs(ids map[domain.Hash]int64) ChunkIDs {
	hashes := make([]domain.Hash, 0, len(ids))
	for hash := range ids {
		hashes = append(hashes, hash)
	}
	slices.SortFunc(hashes, compareHashes)
	out := ChunkIDs{hashes: hashes, ids: make([]int64, len(hashes))}
	for i, hash := range hashes {
		out.ids[i] = ids[hash]
	}
	if len(hashes) >= bucketMin {
		out.buckets = bucketIndex(hashes)
	}
	return out
}

// Len is the number of distinct chunks.
func (c ChunkIDs) Len() int { return len(c.hashes) }

// Get returns the id of a chunk of the push.
func (c ChunkIDs) Get(hash domain.Hash) (int64, bool) {
	lo, hi := 0, len(c.hashes)
	if c.buckets != nil {
		b := int(hash[0])<<8 | int(hash[1])
		lo, hi = int(c.buckets[b]), int(c.buckets[b+1])
	}
	i, ok := slices.BinarySearchFunc(c.hashes[lo:hi], hash, compareHashes)
	if !ok {
		return 0, false
	}
	return c.ids[lo+i], true
}

func compareHashes(a, b domain.Hash) int { return bytes.Compare(a[:], b[:]) }

// ResolveChunks looks up every chunk of the files' chunk lists (one list per
// file) in as few queries as possible, in hash order, and fails with the first
// missing hash in file order, before anything is written.
func ResolveChunks(ctx context.Context, store ChunkLookup, chunkLists [][]domain.Hash) (ChunkIDs, error) {
	total := 0
	for _, list := range chunkLists {
		total += len(list)
	}
	hashes := make([]domain.Hash, 0, total)
	for _, list := range chunkLists {
		hashes = append(hashes, list...)
	}
	slices.SortFunc(hashes, compareHashes)
	hashes = slices.Clip(slices.Compact(hashes))
	ids := make([]int64, len(hashes))

	missing := false
	for start := 0; start < len(hashes); start += lookupBatch {
		end := min(start+lookupBatch, len(hashes))
		batch := make([][]byte, 0, end-start)
		for i := start; i < end; i++ {
			batch = append(batch, hashes[i][:])
		}
		found, err := store.ChunkIDs(ctx, batch)
		if err != nil {
			return ChunkIDs{}, err
		}
		for i := start; i < end; i++ {
			id, ok := found[hashes[i]]
			if !ok {
				missing, id = true, notFound
			}
			ids[i] = id
		}
	}
	out := ChunkIDs{hashes: hashes, ids: ids}
	if len(hashes) >= bucketMin {
		out.buckets = bucketIndex(hashes)
	}
	if missing {
		for _, list := range chunkLists {
			for _, hash := range list {
				if id, _ := out.Get(hash); id == notFound {
					return ChunkIDs{}, domain.NewErrorUser("missing chunk data for " + hash.String())
				}
			}
		}
	}
	return out, nil
}

// bucketIndex returns, for every two-byte prefix b, the index of the first
// sorted hash at or after it; entry 65536 is len(hashes).
func bucketIndex(hashes []domain.Hash) []int32 {
	buckets := make([]int32, 1<<16+1)
	b := 0
	for i, h := range hashes {
		prefix := int(h[0])<<8 | int(h[1])
		for b <= prefix {
			buckets[b] = int32(i)
			b++
		}
	}
	for ; b <= 1<<16; b++ {
		buckets[b] = int32(len(hashes))
	}
	return buckets
}
