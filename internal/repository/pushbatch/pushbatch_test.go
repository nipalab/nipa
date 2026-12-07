package pushbatch

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
)

// fakeLookup answers chunk lookups from a map and records each batch.
type fakeLookup struct {
	chunks map[domain.Hash]int64

	lookups      [][][]byte
	lookupErr    error
	failLookupAt int
}

func newFakeLookup() *fakeLookup {
	return &fakeLookup{chunks: map[domain.Hash]int64{}}
}

func (s *fakeLookup) ChunkIDs(_ context.Context, hashes [][]byte) (map[domain.Hash]int64, error) {
	s.lookups = append(s.lookups, hashes)
	if s.lookupErr != nil && (s.failLookupAt == 0 || len(s.lookups) == s.failLookupAt) {
		return nil, s.lookupErr
	}
	out := map[domain.Hash]int64{}
	for _, raw := range hashes {
		hash, err := domain.HashFromBytes(raw)
		if err != nil {
			return nil, err
		}
		if id, ok := s.chunks[hash]; ok {
			out[hash] = id
		}
	}
	return out, nil
}

func hashOf(i int) domain.Hash {
	var h domain.Hash
	binary.BigEndian.PutUint32(h[:4], uint32(i))
	return h
}

func withLookupBatch(t *testing.T, n int) {
	t.Helper()
	old := lookupBatch
	lookupBatch = n
	t.Cleanup(func() { lookupBatch = old })
}

// chunkList is one file's chunk list.
func chunkList(chunks ...int) []domain.Hash {
	out := make([]domain.Hash, 0, len(chunks))
	for _, c := range chunks {
		out = append(out, hashOf(c))
	}
	return out
}

func TestResolveChunks_BatchesDistinctHashes(t *testing.T) {
	withLookupBatch(t, 3)
	store := newFakeLookup()
	for i := 1; i <= 7; i++ {
		store.chunks[hashOf(i)] = int64(100 + i)
	}
	lists := [][]domain.Hash{chunkList(1, 2, 3), chunkList(3, 4, 1), chunkList(5, 6, 7, 2)}

	ids, err := ResolveChunks(context.Background(), store, lists)
	require.NoError(t, err)
	require.Equal(t, 7, ids.Len())
	for i := 1; i <= 7; i++ {
		id, ok := ids.Get(hashOf(i))
		require.True(t, ok)
		require.Equal(t, int64(100+i), id)
	}
	require.Len(t, store.lookups, 3, "seven distinct hashes in batches of three")
	require.Len(t, store.lookups[0], 3)
	require.Len(t, store.lookups[1], 3)
	require.Len(t, store.lookups[2], 1)
}

func TestResolveChunks_ReportsFirstMissingInFileOrder(t *testing.T) {
	withLookupBatch(t, 2)
	store := newFakeLookup()
	for _, i := range []int{1, 2, 3, 7} {
		store.chunks[hashOf(i)] = int64(i)
	}
	// 6 is missing from the second file and 4 from the third: file order,
	// not hash or batch order, decides which one is reported.
	lists := [][]domain.Hash{chunkList(1, 2), chunkList(3, 6), chunkList(4, 7)}

	_, err := ResolveChunks(context.Background(), store, lists)
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Contains(t, err.Error(), "missing chunk data for "+hashOf(6).String())
}

func TestResolveChunks_EmptyAndErrors(t *testing.T) {
	store := newFakeLookup()
	ids, err := ResolveChunks(context.Background(), store, nil)
	require.NoError(t, err)
	require.Zero(t, ids.Len())
	require.Empty(t, store.lookups, "nothing to look up")

	ids, err = ResolveChunks(context.Background(), store, [][]domain.Hash{nil})
	require.NoError(t, err)
	require.Zero(t, ids.Len(), "a file without chunks needs no lookup")

	boom := errors.New("db down")
	withLookupBatch(t, 2)
	failing := newFakeLookup()
	failing.chunks[hashOf(1)] = 1
	failing.lookupErr = boom
	failing.failLookupAt = 2
	_, err = ResolveChunks(context.Background(), failing, [][]domain.Hash{chunkList(1, 2, 3, 4)})
	require.ErrorIs(t, err, boom)
}

// TestChunkIDs_LargeSetsAreIndexed resolves more hashes than bucketMin, so
// lookups go through the two-byte index, and checks every hit and some
// misses against the map the store answered from.
func TestChunkIDs_LargeSetsAreIndexed(t *testing.T) {
	store := newFakeLookup()
	const n = bucketMin + 1000
	var list []domain.Hash
	for i := 0; i < n; i++ {
		h := domain.Hash(sha256.Sum256([]byte{byte(i), byte(i >> 8), byte(i >> 16)}))
		store.chunks[h] = int64(i + 1)
		list = append(list, h)
	}
	ids, err := ResolveChunks(context.Background(), store, [][]domain.Hash{list[:n/2], list[n/3:], list[:10]})
	require.NoError(t, err)
	require.Equal(t, n, ids.Len())
	require.NotNil(t, ids.buckets)
	for h, want := range store.chunks {
		got, ok := ids.Get(h)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	for _, miss := range []domain.Hash{{}, {0xff, 0xff, 0xff}, {0x80}} {
		_, ok := ids.Get(miss)
		require.False(t, ok)
	}
	require.Equal(t, ids, NewChunkIDs(store.chunks), "the same set built from a map")

	small := NewChunkIDs(map[domain.Hash]int64{hashOf(1): 5})
	require.Nil(t, small.buckets)
	got, ok := small.Get(hashOf(1))
	require.True(t, ok)
	require.Equal(t, int64(5), got)
	_, ok = small.Get(hashOf(2))
	require.False(t, ok)
}
