package treecache

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treelisting"
)

// sized returns a tree of id whose cached size (with the entry overhead) is
// exactly size bytes: entries, and a name making up the rest.
func sized(id int64, size int64) *Tree {
	need := size - entryOverhead - treeSize
	if need < 0 {
		panic("too small")
	}
	entries := make([]treelisting.Entry, need/entrySize)
	if rest := need % entrySize; rest > 0 {
		if len(entries) == 0 {
			panic("too small for its rest")
		}
		entries[0].Name = strings.Repeat("x", int(rest))
	}
	t := NewTree(id, 1, domain.Hash{byte(id)}, entries)
	if t.Size()+entryOverhead != size {
		panic("sized is off")
	}
	return t
}

// checkConsistent walks every shard and checks that the counters match the
// lists and maps and that the budget holds.
func checkConsistent(t *testing.T, c *Cache) {
	t.Helper()
	var bytes, entries int64
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		var shardBytes int64
		n := 0
		for node := s.sentinel.next; node != &s.sentinel; node = node.next {
			require.Same(t, node, s.items[node.key], "listed nodes are the mapped nodes")
			shardBytes += node.size
			n++
		}
		require.Equal(t, len(s.items), n, "every mapped node is listed once")
		require.Equal(t, s.bytes, shardBytes)
		bytes += shardBytes
		entries += int64(n)
		s.mu.Unlock()
	}
	require.Equal(t, bytes, c.bytes.Load())
	require.Equal(t, entries, c.entries.Load())
	require.LessOrEqual(t, bytes, c.budget, "the budget is never exceeded")
}

func TestCache_Disabled(t *testing.T) {
	require.Nil(t, New(0))
	require.Nil(t, New(-5))
	var c *Cache
	_, ok := c.Tree(1)
	require.False(t, ok)
	c.PutTree(sized(1, 400))
	c.PutTrees([]*Tree{sized(2, 400)})
	_, ok = c.Tree(1)
	require.False(t, ok)
	require.False(t, c.Admits(1))
	require.Zero(t, c.Budget())
	require.Zero(t, c.MaxEntry())
	require.Zero(t, c.DropProject(1))
	require.Equal(t, Stats{}, c.Stats())
}

func TestCache_HitMissAndStats(t *testing.T) {
	c := New(1 << 20)
	tree := sized(7, 1000)
	_, ok := c.Tree(7)
	require.False(t, ok)
	c.PutTree(tree)
	got, ok := c.Tree(7)
	require.True(t, ok)
	require.Same(t, tree, got)
	c.PutTree(nil)

	// A second put of the id keeps the first tree and counts nothing twice.
	c.PutTree(sized(7, 5000))
	got, _ = c.Tree(7)
	require.Same(t, tree, got)

	st := c.Stats()
	require.Equal(t, int64(1), st.Entries)
	require.Equal(t, tree.Size()+entryOverhead, st.Bytes)
	require.Equal(t, int64(1<<20), st.Budget)
	require.Equal(t, []KindStats{{Kind: "trees", Hits: 2, Misses: 1}, {Kind: "chunks"}}, st.Kinds)
	checkConsistent(t, c)
}

// TestCache_ChunkLists: chunk lists share the budget, are keyed apart from
// trees (a content id may equal a tree id) and never hand out their memory.
func TestCache_ChunkLists(t *testing.T) {
	var disabled *Cache
	disabled.PutChunkList(NewChunkList(1, 1, nil))
	_, ok := disabled.ChunkList(1)
	require.False(t, ok)

	c := NewSharded(1<<20, 4)
	chunks := []domain.Chunk{{ID: 1, Hash: domain.Hash{1}, SizeBytes: 10}, {ID: 2, Hash: domain.Hash{2}, SizeBytes: 20}}
	l := NewChunkList(5, 3, chunks)
	require.Equal(t, int64(5), l.ContentID())
	require.Equal(t, 2, l.Len())
	require.Equal(t, chunkListSize+2*chunkSize, l.Size())
	c.PutChunkList(l)
	c.PutChunkList(nil)
	c.PutTree(sized(5, 1000))
	_, ok = c.ChunkList(6)
	require.False(t, ok)
	got, ok := c.ChunkList(5)
	require.True(t, ok)
	require.Same(t, l, got)
	tree, ok := c.Tree(5)
	require.True(t, ok)
	require.Equal(t, int64(5), tree.ID())

	copied := got.Chunks()
	copied[0].ID = 99
	require.Equal(t, chunks, got.Shared())
	require.Equal(t, chunks, got.chunks, "callers get copies")

	st := c.Stats()
	require.Equal(t, int64(2), st.Entries)
	require.Equal(t, KindStats{Kind: "chunks", Hits: 1, Misses: 1}, st.Kinds[1])
	require.Equal(t, 1, c.DropProject(3), "the chunk list of project 3")
	_, ok = c.ChunkList(5)
	require.False(t, ok)
	checkConsistent(t, c)
}

// TestCache_EvictsLeastRecentlyUsed: one shard is one LRU list.
func TestCache_EvictsLeastRecentlyUsed(t *testing.T) {
	c := NewSharded(4000, 1) // eight entries of 500 bytes, the largest admitted
	for id := int64(1); id <= 8; id++ {
		c.PutTree(sized(id, 500))
	}
	checkConsistent(t, c)
	require.Equal(t, int64(8), c.Stats().Entries)
	_, ok := c.Tree(1) // 1 is now the most recently used; 2 the least
	require.True(t, ok)

	c.PutTree(sized(9, 500))
	_, ok = c.Tree(2)
	require.False(t, ok, "the least recently used entry goes first")
	for _, id := range []int64{1, 3, 4, 5, 6, 7, 8, 9} {
		_, ok := c.Tree(id)
		require.True(t, ok, "tree %d stays", id)
	}
	// Reading them in that order made 3 and 4 the least recently used
	// after 1.
	_, _ = c.Tree(1)
	c.PutTree(sized(10, 500))
	c.PutTree(sized(11, 500))
	for id, want := range map[int64]bool{1: true, 3: false, 4: false, 5: true, 10: true, 11: true} {
		_, ok := c.Tree(id)
		require.Equal(t, want, ok, "tree %d", id)
	}
	require.Equal(t, uint64(3), c.Stats().Kinds[0].Evictions)
	checkConsistent(t, c)
}

// TestCache_OversizeIsNotCached: a listing bigger than budget/MaxEntryFraction
// is refused and flushes nothing.
func TestCache_OversizeIsNotCached(t *testing.T) {
	c := NewSharded(80_000, 1)
	require.Equal(t, int64(10_000), c.MaxEntry())
	for id := int64(1); id <= 16; id++ {
		c.PutTree(sized(id, 5000))
	}
	before := c.Stats()
	require.Equal(t, int64(80_000), before.Bytes, "full")
	big := sized(99, 10_001)
	require.False(t, c.Admits(big.Size()))
	c.PutTree(big)
	_, ok := c.Tree(99)
	require.False(t, ok)
	after := c.Stats()
	require.Equal(t, before.Entries, after.Entries, "nothing evicted for it")
	require.Equal(t, uint64(1), after.Kinds[0].Rejected)

	// One just within the limit is cached and evicts only what it needs.
	fits := sized(100, 10_000)
	require.True(t, c.Admits(fits.Size()))
	c.PutTree(fits)
	_, ok = c.Tree(100)
	require.True(t, ok)
	require.Equal(t, int64(15), c.Stats().Entries, "two 5000-byte entries made room for it")
	checkConsistent(t, c)
}

// TestCache_BigEntryAcrossShards: an entry bigger than its shard's share
// empties its shard first, and when such entries push the total over the
// budget the other shards give up their oldest entries.
func TestCache_BigEntryAcrossShards(t *testing.T) {
	c := NewSharded(64_000, 4) // share 16,000, largest entry 8,000
	for id := int64(1); id <= 200; id++ {
		c.PutTree(sized(id, 400))
		checkConsistent(t, c)
	}
	small := c.Stats().Entries
	require.Greater(t, small, int64(150))
	for id := int64(1000); id < 1040; id++ {
		c.PutTree(sized(id, 8000))
		checkConsistent(t, c)
	}
	st := c.Stats()
	require.LessOrEqual(t, st.Bytes, int64(64_000))
	require.Greater(t, st.Kinds[0].Evictions, uint64(0))
	// The newest big entry is always kept.
	_, ok := c.Tree(1039)
	require.True(t, ok)
}

func TestCache_BudgetNeverExceededUnderRandomSizes(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, shards := range []int{1, 3, 16} {
		c := NewSharded(200_000, shards)
		for i := 0; i < 3000; i++ {
			id := int64(rng.IntN(1500))
			size := int64(400 + rng.IntN(20_000))
			if rng.IntN(50) == 0 {
				size = 30_000 // oversize: refused
			}
			c.PutTree(sized(id, size))
			c.Tree(int64(rng.IntN(1500)))
			if i%97 == 0 {
				checkConsistent(t, c)
			}
		}
		checkConsistent(t, c)
	}
}

func TestCache_DropProject(t *testing.T) {
	c := New(1 << 20)
	for id := int64(1); id <= 10; id++ {
		c.PutTree(NewTree(id, id%2, domain.Hash{}, nil))
	}
	require.Equal(t, 5, c.DropProject(0))
	for id := int64(1); id <= 10; id++ {
		_, ok := c.Tree(id)
		require.Equal(t, id%2 == 1, ok)
	}
	require.Zero(t, c.DropProject(0))
	checkConsistent(t, c)
}

// TestCache_ConcurrentAccess runs readers, writers and project drops
// together (go test -race): the lists, maps and counters stay consistent and
// the budget holds once they are done.
func TestCache_ConcurrentAccess(t *testing.T) {
	c := NewSharded(300_000, 8)
	var wg sync.WaitGroup
	for g := 0; g < 48; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(g), 7))
			for i := 0; i < 2000; i++ {
				id := int64(rng.IntN(400))
				switch op := rng.IntN(10); {
				case op < 6:
					if tree, ok := c.Tree(id); ok {
						files, dirs := tree.Domain()
						for _, f := range files {
							f.Name = "changed by a caller"
						}
						_ = dirs
					}
				case op < 8:
					c.PutTree(NewTree(id, id%3, domain.Hash{byte(id)}, make([]treelisting.Entry, 1+rng.IntN(100))))
				case op < 9:
					c.PutChunkList(NewChunkList(id, id%3, make([]domain.Chunk, 1+rng.IntN(50))))
					if l, ok := c.ChunkList(id); ok {
						chunks := l.Chunks()
						chunks[0].ID = -1
					}
				case i%200 == 0:
					c.DropProject(id % 3)
				default:
					c.Stats()
				}
			}
		}(g)
	}
	wg.Wait()
	checkConsistent(t, c)
}

func TestCache_ShardsRoundUpToAPowerOfTwo(t *testing.T) {
	require.Len(t, NewSharded(1000, 5).shards, 8)
	require.Len(t, NewSharded(1000, 0).shards, 1)
	require.Len(t, New(1000).shards, DefaultShards)
}

// TestCache_AccountingMatchesTheHeap compares what the cache accounts for
// decoded listings with what the heap grows by when they are cached: within
// 25% either way for small and large listings.
func TestCache_AccountingMatchesTheHeap(t *testing.T) {
	for _, tc := range []struct{ trees, entries int }{{4000, 8}, {2000, 63}, {20, 10_000}} {
		t.Run(fmt.Sprint(tc.entries), func(t *testing.T) {
			raw := encoded(t, tc.entries)
			c := New(4 << 30)
			heap := func() uint64 {
				runtime.GC()
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				return m.HeapAlloc
			}
			before := heap()
			for id := 0; id < tc.trees; id++ {
				entries, err := treelisting.Decode(raw)
				require.NoError(t, err)
				c.PutTree(NewTree(int64(id), 1, domain.Hash{}, entries))
			}
			grown := float64(heap() - before)
			accounted := float64(c.Stats().Bytes)
			ratio := accounted / grown
			t.Logf("%d trees of %d entries: accounted %.0f, heap grew %.0f (ratio %.2f, %.1f B/entry)", tc.trees, tc.entries, accounted, grown, ratio, accounted/float64(tc.trees*tc.entries))
			require.InDelta(t, 1.0, ratio, 0.25)
			runtime.KeepAlive(c)
		})
	}
}

func TestTree_ReadsNeverAlias(t *testing.T) {
	raw := encoded(t, 63)
	entries, err := treelisting.Decode(raw)
	require.NoError(t, err)
	tree := NewTree(5, 2, domain.Hash{9}, entries)
	require.Equal(t, int64(5), tree.ID())
	require.Equal(t, int64(2), tree.ProjectID())
	require.Equal(t, domain.Hash{9}, tree.Hash())
	require.Equal(t, 63, tree.Len())
	want, err := treelisting.Decode(raw)
	require.NoError(t, err)

	files, dirs := tree.Domain()
	require.NotEmpty(t, files)
	require.NotEmpty(t, dirs)
	for _, f := range files {
		require.Equal(t, int64(5), f.TreeID)
		f.Name, f.ID, f.Hash[0] = "x", -1, 0xff
		f.Chunks = append(f.Chunks, domain.Chunk{ID: 1})
	}
	for _, d := range dirs {
		d.Name, d.ID = "y", -1
	}
	listed := tree.TreeEntries()
	listed[0].Name, listed[0].Hash[0] = "z", 0xee

	found, ok := tree.Find(want[10].Name)
	require.True(t, ok)
	require.Equal(t, want[10], found)
	found.Name, found.Hash[0] = "w", 0xdd
	_, ok = tree.Find("no such name")
	require.False(t, ok)
	_, ok = tree.Find("")
	require.False(t, ok)

	merged, err := tree.Merge([]treelisting.Entry{{Name: "zz-new", Kind: treelisting.KindFile, ID: 1}}, []string{want[0].Name})
	require.NoError(t, err)
	require.Len(t, merged, 63)
	for i := range merged {
		merged[i].Name, merged[i].ID = "m", -2
	}

	require.Equal(t, want, tree.entries, "nothing a reader changed reached the cached listing")
	again, _ := tree.Domain()
	require.Equal(t, want[0].Name, again[0].Name, "files sort first (asset_ < dir_)")
}

func TestTree_NilMergeIsTheEmptyListing(t *testing.T) {
	var tree *Tree
	got, err := tree.Merge([]treelisting.Entry{{Name: "a", Kind: treelisting.KindFile}}, nil)
	require.NoError(t, err)
	require.Len(t, got, 1)
	_, err = tree.Merge(nil, []string{"missing"})
	require.ErrorIs(t, err, treelisting.ErrInvalidEntry)
}

func TestCompact(t *testing.T) {
	long := "prefix/that/a/request/held/a.txt"
	in := []treelisting.Entry{
		{Name: long[len(long)-5:], Kind: treelisting.KindFile, Encoding: "custom-enc"},
		{Name: "b", Kind: treelisting.KindDir},
	}
	out := Compact(in)
	require.Equal(t, in, out)
	in[0].Name = "changed"
	require.Equal(t, "a.txt", out[0].Name, "a copy")
	tree := NewTree(1, 1, domain.Hash{}, out)
	require.Equal(t, treeSize+2*entrySize+int64(len("a.txt")+len("b")+len("custom-enc")), tree.Size())
	require.Empty(t, Compact(nil))
}

func TestEstimateSize_BoundsTheDecodedSize(t *testing.T) {
	for _, n := range []int{0, 1, 63, 10_000} {
		raw := encoded(t, n)
		entries, err := treelisting.Decode(raw)
		require.NoError(t, err)
		got := NewTree(1, 1, domain.Hash{}, entries).Size()
		require.GreaterOrEqual(t, EstimateSize(n, len(raw)), got, "%d entries", n)
	}
}

// BenchmarkCache_ParallelHits measures hit throughput under contention: 32
// and 64 goroutines reading a warm cache, for several shard counts.
func BenchmarkCache_ParallelHits(b *testing.B) {
	const ids = 4096
	for _, shards := range []int{1, 4, 16, 64} {
		c := NewSharded(1<<30, shards)
		for id := int64(0); id < ids; id++ {
			c.PutTree(NewTree(id, 1, domain.Hash{}, make([]treelisting.Entry, 8)))
		}
		for _, goroutines := range []int{32, 64} {
			b.Run(fmt.Sprintf("shards=%d/goroutines=%d", shards, goroutines), func(b *testing.B) {
				b.SetParallelism(max(1, goroutines/runtime.GOMAXPROCS(0)))
				b.RunParallel(func(pb *testing.PB) {
					rng := rand.New(rand.NewPCG(rand.Uint64(), 1))
					for pb.Next() {
						if _, ok := c.Tree(int64(rng.IntN(ids))); !ok {
							b.Fatal("miss")
						}
					}
				})
			})
		}
	}
}

// BenchmarkCache_ParallelMixed is 90% hits, 10% puts of new ids (which
// evict) at 32 goroutines.
func BenchmarkCache_ParallelMixed(b *testing.B) {
	for _, shards := range []int{1, 16, 64} {
		b.Run(fmt.Sprintf("shards=%d", shards), func(b *testing.B) {
			c := NewSharded(4<<20, shards)
			b.SetParallelism(max(1, 32/runtime.GOMAXPROCS(0)))
			b.RunParallel(func(pb *testing.PB) {
				rng := rand.New(rand.NewPCG(rand.Uint64(), 1))
				for pb.Next() {
					id := int64(rng.IntN(20_000))
					if rng.IntN(10) == 0 {
						c.PutTree(NewTree(id, 1, domain.Hash{}, make([]treelisting.Entry, 8)))
						continue
					}
					c.Tree(id)
				}
			})
		})
	}
}
