package treestore

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/repository/treelisting"
)

// fakeSource is a Source over rows, counting the calls of each method.
type fakeSource struct {
	mu     sync.Mutex
	rows   map[int64]Row
	chunks map[int64]fakeChunks
	calls  map[string]int
	ids    [][]int64
	failOn string
}

func newFakeSource(rows ...Row) *fakeSource {
	s := &fakeSource{rows: map[int64]Row{}, chunks: map[int64]fakeChunks{}, calls: map[string]int{}}
	for _, r := range rows {
		if r.Hash == nil {
			r.Hash = sum(fmt.Sprint(r.ID)).Bytes()
		}
		s.rows[r.ID] = r
	}
	return s
}

func (s *fakeSource) call(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[name]++
	if s.failOn == name {
		return errBoom
	}
	return nil
}

func (s *fakeSource) count(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[name]
}

func (s *fakeSource) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		n += c
	}
	return n
}

func (s *fakeSource) Root(_ context.Context, id int64) (Row, error) {
	if err := s.call("Root"); err != nil {
		return Row{}, err
	}
	row, ok := s.rows[id]
	if !ok {
		return Row{}, domain.NewErrorRecordNotFound()
	}
	return Row{ID: row.ID, Hash: row.Hash}, nil
}

func (s *fakeSource) Listing(_ context.Context, id int64) (Row, error) {
	if err := s.call("Listing"); err != nil {
		return Row{}, err
	}
	row, ok := s.rows[id]
	if !ok {
		return Row{}, domain.NewErrorRecordNotFound()
	}
	return row, nil
}

func (s *fakeSource) Listings(_ context.Context, ids []int64) ([]Row, error) {
	if err := s.call("Listings"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.ids = append(s.ids, append([]int64(nil), ids...))
	s.mu.Unlock()
	var out []Row
	for _, id := range ids {
		if row, ok := s.rows[id]; ok {
			out = append(out, row)
		}
	}
	return out, nil
}

// fakeChunks is the chunk list of a content in a fakeSource.
type fakeChunks struct {
	project int64
	chunks  []domain.Chunk
}

func (s *fakeSource) ChunkLists(_ context.Context, ids []int64, add func(ChunkRow)) error {
	if err := s.call("ChunkLists"); err != nil {
		return err
	}
	s.mu.Lock()
	s.ids = append(s.ids, append([]int64(nil), ids...))
	s.mu.Unlock()
	for _, id := range ids {
		for _, c := range s.chunks[id].chunks {
			add(ChunkRow{ContentID: id, ProjectID: s.chunks[id].project, Chunk: c})
		}
	}
	return nil
}

// testListing is a listing of two files sharing a content and a
// sub-directory "sub" (tree 9).
func testListing(t *testing.T) []byte {
	t.Helper()
	file := treelisting.Entry{Name: "f", Kind: treelisting.KindFile, Mode: 0o755, ID: 7, Hash: sum("f"), Size: 3, Encoding: "raw"}
	twin := file
	twin.Name = "g"
	dir := treelisting.Entry{Name: "sub", Kind: treelisting.KindDir, Mode: 0o444, ID: 9, Hash: sum("sub")}
	b, err := treelisting.Encode([]treelisting.Entry{file, twin, dir})
	require.NoError(t, err)
	return b
}

func TestReader_WithoutCacheReadsEveryTime(t *testing.T) {
	ctx := context.Background()
	src := newFakeSource(Row{ID: 1, ProjectID: 3, Entries: testListing(t)})
	r := NewReader(src, nil)
	for i := 0; i < 2; i++ {
		_, err := r.Level(ctx, []int64{1})
		require.NoError(t, err)
		_, err = r.Entries(ctx, 1)
		require.NoError(t, err)
		_, err = r.ChildDir(ctx, 1, "sub")
		require.NoError(t, err)
		_, err = r.Root(ctx, 1)
		require.NoError(t, err)
	}
	require.Equal(t, 2, src.count("Listings"))
	require.Equal(t, 4, src.count("Listing"))
	require.Equal(t, 2, src.count("Root"))
}

// TestReader_WarmCacheSendsNoRead: every read path is served from the cache
// once the listing is in it, and gives the same answer as a cold read.
func TestReader_WarmCacheSendsNoRead(t *testing.T) {
	ctx := context.Background()
	rows := []Row{{ID: 1, ProjectID: 3, Entries: testListing(t)}, {ID: 9, ProjectID: 3, Entries: EmptyListing}}
	cold := NewReader(newFakeSource(rows...), nil)
	src := newFakeSource(rows...)
	cache := treecache.New(1 << 20)
	r := NewReader(src, cache)

	wantLevel, err := cold.Level(ctx, []int64{1, 9, 404})
	require.NoError(t, err)
	wantEntries, err := cold.Entries(ctx, 1)
	require.NoError(t, err)
	wantDir, err := cold.ChildDir(ctx, 1, "sub")
	require.NoError(t, err)
	wantRoot, err := cold.Root(ctx, 1)
	require.NoError(t, err)

	_, err = r.Level(ctx, []int64{1, 9, 404})
	require.NoError(t, err)
	require.Equal(t, 1, src.total(), "one read fills the cache")
	tree, ok := cache.Tree(1)
	require.True(t, ok)
	require.Equal(t, int64(3), tree.ProjectID())

	for i := 0; i < 3; i++ {
		level, err := r.Level(ctx, []int64{9, 1, 1})
		require.NoError(t, err)
		require.Equal(t, wantLevel, level)
		entries, err := r.Entries(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, wantEntries, entries)
		dir, err := r.ChildDir(ctx, 1, "sub")
		require.NoError(t, err)
		require.Equal(t, wantDir, dir)
		root, err := r.Root(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, wantRoot, root)
		_, err = r.ChildDir(ctx, 1, "f")
		require.True(t, domain.IsErrorNotFound(err), "a file is no directory")
		_, err = r.ChildDir(ctx, 1, "nope")
		require.True(t, domain.IsErrorNotFound(err))

		// What a caller does with its values never reaches the cache.
		level.Files[1][0].Name = "mutated"
		level.Files[1][0].Chunks = append(level.Files[1][0].Chunks, domain.Chunk{ID: 5})
		level.Dirs[1][0].ID = -1
		entries[0].Name = "mutated"
		dir.Name = "mutated"
	}
	require.Equal(t, 1, src.total(), "a warm cache reads nothing")
	// The unknown id is asked again (nothing negative is cached).
	_, err = r.Level(ctx, []int64{404})
	require.NoError(t, err)
	require.Equal(t, 2, src.count("Listings"))
}

func TestReader_EntriesAndChildDirFillTheCache(t *testing.T) {
	ctx := context.Background()
	src := newFakeSource(Row{ID: 1, Entries: testListing(t)}, Row{ID: 2, Entries: testListing(t)})
	r := NewReader(src, treecache.New(1<<20))
	_, err := r.Entries(ctx, 1)
	require.NoError(t, err)
	_, err = r.ChildDir(ctx, 2, "sub")
	require.NoError(t, err)
	require.Equal(t, 2, src.total())
	_, err = r.Level(ctx, []int64{1, 2})
	require.NoError(t, err)
	_, err = r.Root(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, 2, src.total())
}

// TestReader_ChildDirSkipsDecodingWhatTheCacheWouldRefuse: a listing too big
// for the cache is searched in place (one restart group), not decoded.
func TestReader_ChildDirSkipsDecodingWhatTheCacheWouldRefuse(t *testing.T) {
	ctx := context.Background()
	src := newFakeSource(Row{ID: 1, Entries: testListing(t)})
	cache := treecache.New(64) // admits nothing
	r := NewReader(src, cache)
	dir, err := r.ChildDir(ctx, 1, "sub")
	require.NoError(t, err)
	require.Equal(t, int64(9), dir.ID)
	_, ok := cache.Tree(1)
	require.False(t, ok)
	require.Zero(t, cache.Stats().Kinds[0].Rejected, "never offered")

	// Entries decode anyway and the cache refuses the tree.
	_, err = r.Entries(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, uint64(1), cache.Stats().Kinds[0].Rejected)
}

// TestReader_ReadsInATransactionDoNotFill: a read made with a context that
// carries a transaction may see that transaction's own uncommitted rows, so
// it uses the cache but never fills it.
func TestReader_ReadsInATransactionDoNotFill(t *testing.T) {
	src := newFakeSource(Row{ID: 1, Entries: testListing(t)}, Row{ID: 2, Entries: testListing(t)})
	cache := treecache.New(1 << 20)
	r := NewReader(src, cache)
	inTx := dbtx.WithTx(context.Background(), new(sql.Tx))
	require.True(t, dbtx.InTx(inTx))

	_, err := r.Level(inTx, []int64{1})
	require.NoError(t, err)
	_, err = r.Entries(inTx, 1)
	require.NoError(t, err)
	_, err = r.ChildDir(inTx, 1, "sub")
	require.NoError(t, err)
	require.Zero(t, cache.Stats().Entries)

	// Outside it fills, and inside it then reads from the cache.
	_, err = r.Entries(context.Background(), 2)
	require.NoError(t, err)
	before := src.total()
	_, err = r.Level(inTx, []int64{2})
	require.NoError(t, err)
	require.Equal(t, before, src.total())
}

func TestReader_Batches(t *testing.T) {
	var rows []Row
	var ids []int64
	for id := int64(1); id <= 2*ReadBatch+1; id++ {
		rows = append(rows, Row{ID: id, Entries: EmptyListing})
		ids = append(ids, id, id)
	}
	src := newFakeSource(rows...)
	cache := treecache.New(1 << 20)
	r := NewReader(src, cache)
	_, err := r.Level(context.Background(), ids[:2*ReadBatch]) // ids 1..ReadBatch, each twice
	require.NoError(t, err)
	require.Equal(t, 1, src.count("Listings"))
	_, err = r.Level(context.Background(), ids)
	require.NoError(t, err)
	require.Equal(t, 3, src.count("Listings"), "only the ReadBatch+1 uncached ids, in two batches")
	require.Len(t, src.ids[1], ReadBatch)
	require.Len(t, src.ids[2], 1)
}

func TestReader_Errors(t *testing.T) {
	ctx := context.Background()
	for _, method := range []string{"Root", "Listing", "Listings"} {
		src := newFakeSource(Row{ID: 1, Entries: testListing(t)})
		src.failOn = method
		r := NewReader(src, treecache.New(1<<20))
		var err error
		switch method {
		case "Root":
			_, err = r.Root(ctx, 1)
		case "Listing":
			_, err = r.Entries(ctx, 1)
			require.ErrorIs(t, err, errBoom)
			_, err = r.ChildDir(ctx, 1, "sub")
		case "Listings":
			_, err = r.Level(ctx, []int64{1})
		}
		require.ErrorIs(t, err, errBoom, method)
	}

	for _, broken := range [][]byte{{9}, {treelisting.Version1, 2, 0}} {
		for _, cache := range []*treecache.Cache{nil, treecache.New(1 << 20)} {
			r := NewReader(newFakeSource(Row{ID: 1, Entries: broken}), cache)
			var domErr *domain.Error
			_, err := r.Level(ctx, []int64{1})
			require.ErrorAs(t, err, &domErr)
			_, err = r.Entries(ctx, 1)
			require.ErrorAs(t, err, &domErr)
			_, err = r.ChildDir(ctx, 1, "sub")
			require.ErrorAs(t, err, &domErr)
		}
	}
	// An entry count the bytes cannot hold fails Open: the cache path checks
	// it before deciding whether to decode.
	r := NewReader(newFakeSource(Row{ID: 1, Entries: []byte{treelisting.Version1, 200}}), treecache.New(1<<20))
	_, err := r.ChildDir(ctx, 1, "sub")
	require.Error(t, err)

	r = NewReader(newFakeSource(), treecache.New(1<<20))
	_, err = r.Root(ctx, 5)
	require.True(t, domain.IsErrorNotFound(err))
	_, err = r.ChildDir(ctx, 5, "x")
	require.True(t, domain.IsErrorNotFound(err))
}

// TestReader_ConcurrentReadersShareTheCache runs many readers over one cache
// (go test -race), each changing what it got: the cached listings stay as
// stored.
func TestReader_ConcurrentReadersShareTheCache(t *testing.T) {
	ctx := context.Background()
	var rows []Row
	for id := int64(1); id <= 20; id++ {
		rows = append(rows, Row{ID: id, Entries: testListing(t)})
	}
	r := NewReader(newFakeSource(rows...), treecache.New(1<<20))
	want, err := NewReader(newFakeSource(rows...), nil).Level(ctx, []int64{1})
	require.NoError(t, err)
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				id := int64(1 + (g+i)%20)
				level, err := r.Level(ctx, []int64{id})
				if err != nil {
					t.Error(err)
					return
				}
				for _, f := range level.Files[id] {
					f.Name, f.Hash[0] = "x", 0xff
					f.Chunks = append(f.Chunks, domain.Chunk{ID: int64(g)})
				}
				entries, err := r.Entries(ctx, id)
				if err != nil {
					t.Error(err)
					return
				}
				entries[0].Name = "y"
			}
		}(g)
	}
	wg.Wait()
	got, err := r.Level(ctx, []int64{1})
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestReader_ChunksAreCachedAndCopied(t *testing.T) {
	ctx := context.Background()
	src := newFakeSource(Row{ID: 1, ProjectID: 3, Entries: testListing(t)}, Row{ID: 2, ProjectID: 3, Entries: testListing(t)})
	want := []domain.Chunk{{ID: 11, Hash: sum("c1"), SizeBytes: 2}, {ID: 12, Hash: sum("c2"), SizeBytes: 1}}
	src.chunks[7] = fakeChunks{project: 3, chunks: want}
	cache := treecache.New(1 << 20)
	r := NewReader(src, cache)

	for i := 0; i < 3; i++ {
		files, err := r.Files(ctx, []int64{1, 2})
		require.NoError(t, err)
		require.Len(t, files[1], 2)
		for _, list := range files {
			for _, f := range list {
				require.Equal(t, want, f.Chunks)
				f.Chunks[0].ID = 99 // each file has its own slice
			}
		}
		chunks, err := r.Chunks(ctx, []int64{7, 7, 8})
		require.NoError(t, err)
		require.Equal(t, map[int64][]domain.Chunk{7: want}, chunks, "8 has no chunks")
		chunks[7][1].Hash[0] = 0xff
	}
	// The listings once, the chunk list of 7 once; 8 (no chunks) every time.
	require.Equal(t, 1, src.count("Listings"))
	require.Equal(t, 4, src.count("ChunkLists"))
	l, ok := cache.ChunkList(7)
	require.True(t, ok)
	require.Equal(t, want, l.Chunks())
	require.Equal(t, 1, cache.DropProject(3)-2, "two listings and the chunk list")

	// Without a cache every read goes to the source; in a transaction the
	// cache is not filled.
	cold := NewReader(src, nil)
	_, err := cold.Chunks(ctx, []int64{7})
	require.NoError(t, err)
	_, err = cold.Files(ctx, []int64{1})
	require.NoError(t, err)
	require.Equal(t, 6, src.count("ChunkLists"))
	_, err = r.Chunks(dbtx.WithTx(ctx, new(sql.Tx)), []int64{7})
	require.NoError(t, err)
	_, ok = cache.ChunkList(7)
	require.False(t, ok)

	// A tree without files reads no chunk list.
	src.rows[3] = Row{ID: 3, Entries: EmptyListing}
	files, err := r.Files(ctx, []int64{3})
	require.NoError(t, err)
	require.Empty(t, files)
	require.Equal(t, 7, src.count("ChunkLists"))
}

func TestReader_ChunkBatchesAndErrors(t *testing.T) {
	ctx := context.Background()
	src := newFakeSource(Row{ID: 1, Entries: testListing(t)})
	ids := make([]int64, ChunkBatch+1)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	r := NewReader(src, treecache.New(1<<20))
	_, err := r.Chunks(ctx, ids)
	require.NoError(t, err)
	require.Equal(t, 2, src.count("ChunkLists"))

	src.failOn = "ChunkLists"
	_, err = r.Chunks(ctx, []int64{1})
	require.ErrorIs(t, err, errBoom)
	_, err = r.Files(ctx, []int64{1})
	require.ErrorIs(t, err, errBoom)
	src.failOn = "Listings"
	_, err = NewReader(src, nil).Files(ctx, []int64{1})
	require.ErrorIs(t, err, errBoom)
}

func TestDistinct(t *testing.T) {
	in := []int64{1, 2, 3}
	require.Equal(t, in, distinct(in))
	require.Equal(t, []int64{1, 2, 3}, distinct([]int64{1, 2, 1, 3, 2}))
	require.Equal(t, []int64{4}, distinct([]int64{4, 4}))
	require.Empty(t, distinct(nil))
	// Without a cache the source still gets every content once.
	src := newFakeSource()
	_, err := NewReader(src, nil).Chunks(context.Background(), []int64{5, 5, 6})
	require.NoError(t, err)
	require.Equal(t, []int64{5, 6}, src.ids[0])
}

// TestReader_BulkReadUsesTheCacheButFillsItSparingly: a read carrying a
// domain.BulkRead (a full manifest) is served from what the cache holds, adds
// listings only up to budget/BulkListingShare bytes for the whole bulk read
// and never adds a chunk list; reads without it keep filling.
func TestReader_BulkReadUsesTheCacheButFillsItSparingly(t *testing.T) {
	ctx := context.Background()
	var rows []Row
	var ids []int64
	for id := int64(1); id <= 200; id++ {
		rows = append(rows, Row{ID: id, ProjectID: 3, Entries: testListing(t)})
		ids = append(ids, id)
	}
	src := newFakeSource(rows...)
	src.chunks[7] = fakeChunks{project: 3, chunks: []domain.Chunk{{ID: 11, Hash: sum("c1"), SizeBytes: 2}}}
	src.chunks[8] = fakeChunks{project: 3, chunks: []domain.Chunk{{ID: 12, Hash: sum("c2"), SizeBytes: 1}}}
	cache := treecache.NewSharded(256<<10, 1)
	r := NewReader(src, cache)
	limit := cache.Budget() / BulkListingShare

	// An everyday read caches listing 1 and the chunk list of 7.
	_, err := r.Files(ctx, []int64{1})
	require.NoError(t, err)
	_, err = r.Chunks(ctx, []int64{7})
	require.NoError(t, err)
	tree, ok := cache.Tree(1)
	require.True(t, ok)
	size := tree.Size()
	require.Greater(t, int64(len(ids))*size, limit, "the walk is bigger than its share")
	before := cache.Stats()
	listings, chunkLists := src.count("Listings"), src.count("ChunkLists")

	bulk := &domain.BulkRead{}
	bctx := domain.ContextWithBulkRead(ctx, bulk)
	require.Same(t, bulk, domain.BulkReadFromContext(bctx))
	files, err := r.Files(bctx, ids)
	require.NoError(t, err)
	require.Len(t, files, len(ids))
	chunks, err := r.Chunks(bctx, []int64{7, 8})
	require.NoError(t, err)
	require.Len(t, chunks, 2)
	after := cache.Stats()

	// Listing 1 and chunk list 7 were hits, the rest one read each.
	require.Equal(t, listings+1, src.count("Listings"))
	require.Equal(t, chunkLists+1, src.count("ChunkLists"), "every file lists 7, a hit; 8 is read")
	require.Equal(t, before.Kinds[1].Hits+2, after.Kinds[1].Hits, "7 served from the cache twice")
	_, ok = cache.ChunkList(8)
	require.False(t, ok, "a bulk read caches no chunk list")
	// The listings it admitted: the first ones, within its share.
	admitted := int(after.Entries - before.Entries)
	require.Positive(t, admitted)
	require.Less(t, admitted, len(ids)-1)
	require.LessOrEqual(t, int64(admitted)*size, limit)
	_, ok = cache.Tree(2)
	require.True(t, ok, "the first listings a walk reads are its top levels")
	_, ok = cache.Tree(ids[len(ids)-1])
	require.False(t, ok)

	// Past its share, the single-listing paths do not fill for it either.
	last := ids[len(ids)-1]
	_, err = r.Entries(bctx, last)
	require.NoError(t, err)
	_, err = r.ChildDir(bctx, last-1, "sub")
	require.NoError(t, err)
	require.Equal(t, after.Entries, cache.Stats().Entries)

	// Another request without a bulk read fills as before.
	_, err = r.Entries(ctx, last)
	require.NoError(t, err)
	_, err = r.Chunks(ctx, []int64{8})
	require.NoError(t, err)
	_, ok = cache.Tree(last)
	require.True(t, ok)
	_, ok = cache.ChunkList(8)
	require.True(t, ok)

	// A fresh bulk read gets a share of its own; ChildDir fills for it.
	fresh := domain.ContextWithBulkRead(ctx, &domain.BulkRead{})
	_, err = r.ChildDir(fresh, last-1, "sub")
	require.NoError(t, err)
	_, ok = cache.Tree(last - 1)
	require.True(t, ok)
}
