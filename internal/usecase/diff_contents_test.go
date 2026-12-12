package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/diff"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// countingChunkReader serves chunks from memory, counting reads per hash and
// prefetch calls, and tracking the peak number of concurrent reads.
type countingChunkReader struct {
	data        map[domain.Hash][]byte
	fail        map[domain.Hash]bool
	delay       time.Duration
	prefetchErr error

	mu         sync.Mutex
	gets       map[domain.Hash]int
	prefetches [][]domain.Hash
	active     atomic.Int32
	peak       atomic.Int32
}

func newCountingChunkReader() *countingChunkReader {
	return &countingChunkReader{
		data: make(map[domain.Hash][]byte),
		fail: make(map[domain.Hash]bool),
		gets: make(map[domain.Hash]int),
	}
}

func (r *countingChunkReader) Get(ctx context.Context, _ snow.ID, hash domain.Hash) ([]byte, error) {
	n := r.active.Add(1)
	defer r.active.Add(-1)
	for {
		p := r.peak.Load()
		if n <= p || r.peak.CompareAndSwap(p, n) {
			break
		}
	}
	r.mu.Lock()
	r.gets[hash]++
	r.mu.Unlock()
	if r.delay > 0 {
		select {
		case <-time.After(r.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if r.fail[hash] {
		return nil, errors.New("storage unavailable")
	}
	data, ok := r.data[hash]
	if !ok {
		return nil, errors.New("chunk not found")
	}
	return data, nil
}

func (r *countingChunkReader) Prefetch(_ context.Context, _ snow.ID, hashes []domain.Hash) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prefetches = append(r.prefetches, append([]domain.Hash(nil), hashes...))
	return r.prefetchErr
}

func (r *countingChunkReader) chunk(content string) domain.Hash {
	h := domain.Hash(sha256.Sum256([]byte(content)))
	r.data[h] = []byte(content)
	return h
}

// entry builds a diff entry whose chunks are stored in r.
func (r *countingChunkReader) entry(path string, binary bool, chunks ...string) diff.Entry {
	e := diff.Entry{Path: path, Mode: 0o644, IsBinary: binary}
	for _, c := range chunks {
		e.ChunkHashes = append(e.ChunkHashes, r.chunk(c))
		e.ChunkSizes = append(e.ChunkSizes, int64(len(c)))
		e.SizeBytes += int64(len(c))
	}
	e.Hash = chunker.FileHash(e.ChunkHashes)
	return e
}

func (r *countingChunkReader) maxGets() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	most := 0
	for _, n := range r.gets {
		most = max(most, n)
	}
	return most
}

func lines(prefix string, n int) string {
	var sb strings.Builder
	for i := range n {
		fmt.Fprintf(&sb, "%s line %d\n", prefix, i)
	}
	return sb.String()
}

func newDiffTestBranch(t *testing.T, chunks chunkReader) *Branch {
	return NewBranchWithChunks(nil, nil, newTestBranchNode(t), chunks)
}

// diffFixture covers every change kind: modified files sharing chunks, an
// exact rename, a similar rename, adds/deletes, binary files, an empty file
// and a side whose chunk cannot be read.
func diffFixture(r *countingChunkReader) (base, head map[string]diff.Entry) {
	shared := lines("shared", 40)
	similar := lines("similar", 30)
	base = map[string]diff.Entry{
		"mod.txt":      r.entry("mod.txt", false, shared, "old tail\n"),
		"exact-old.go": r.entry("exact-old.go", false, "package exact\n"),
		"sim-old.txt":  r.entry("sim-old.txt", false, similar+"old\n"),
		"gone.txt":     r.entry("gone.txt", false, "deleted\n"),
		"img.png":      r.entry("img.png", true, "\x89PNG old"),
		"broken.txt":   r.entry("broken.txt", false, "broken old\n"),
		"same.txt":     r.entry("same.txt", false, "unchanged\n"),
	}
	head = map[string]diff.Entry{
		"mod.txt":      r.entry("mod.txt", false, shared, "new tail\n"),
		"exact-new.go": r.entry("exact-new.go", false, "package exact\n"),
		"sim-new.txt":  r.entry("sim-new.txt", false, similar+"new\n"),
		"added.txt":    r.entry("added.txt", false, "added\n"),
		"empty.txt":    r.entry("empty.txt", false),
		"img.png":      r.entry("img.png", true, "\x89PNG new"),
		"broken.txt":   r.entry("broken.txt", false, "broken new\n"),
		"same.txt":     r.entry("same.txt", false, "unchanged\n"),
	}
	r.fail[head["broken.txt"].ChunkHashes[0]] = true
	return base, head
}

func TestDiffChanges_MatchesTreeDiffEntries(t *testing.T) {
	r := newCountingChunkReader()
	base, head := diffFixture(r)
	b := newDiffTestBranch(t, r)

	got, err := b.diffChanges(context.Background(), snow.ID(1), base, head)
	require.NoError(t, err)
	want := diff.TreeDiffEntries(base, head, b.loadChunk(context.Background(), snow.ID(1)))
	require.Equal(t, want, got)

	byPath := make(map[string]diff.FileDiff, len(got))
	for _, f := range got {
		byPath[f.Change.Path] = f
	}
	require.Equal(t, diff.Renamed, byPath["exact-new.go"].Change.Status)
	require.Equal(t, diff.Renamed, byPath["sim-new.txt"].Change.Status)
	require.True(t, byPath["broken.txt"].NewUnavailable)
	require.False(t, byPath["broken.txt"].OldUnavailable)
	require.Equal(t, []byte("broken old\n"), byPath["broken.txt"].Old)
	require.False(t, byPath["empty.txt"].NewUnavailable)
}

func TestDiffChanges_LoadsEachChunkOnceAndPrefetchesOnce(t *testing.T) {
	r := newCountingChunkReader()
	base, head := diffFixture(r)
	b := newDiffTestBranch(t, r)

	_, err := b.diffChanges(context.Background(), snow.ID(1), base, head)
	require.NoError(t, err)

	require.Equal(t, 1, r.maxGets(), "every chunk is read once, even when shared or a rename candidate")
	_, binaryRead := r.gets[head["img.png"].ChunkHashes[0]]
	require.False(t, binaryRead, "binary sides are not loaded")
	_, unchangedRead := r.gets[base["same.txt"].ChunkHashes[0]]
	require.False(t, unchangedRead, "unchanged files are not loaded")

	require.Len(t, r.prefetches, 1)
	require.ElementsMatch(t, keys(r.gets), r.prefetches[0])
}

func keys(m map[domain.Hash]int) []domain.Hash {
	out := make([]domain.Hash, 0, len(m))
	for h := range m {
		out = append(out, h)
	}
	return out
}

func TestDiffChanges_PrefetchErrorIsIgnored(t *testing.T) {
	r := newCountingChunkReader()
	r.prefetchErr = errors.New("db down")
	base := map[string]diff.Entry{}
	head := map[string]diff.Entry{"a.txt": r.entry("a.txt", false, "hello\n")}
	b := newDiffTestBranch(t, r)

	files, err := b.diffChanges(context.Background(), snow.ID(1), base, head)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, []byte("hello\n"), files[0].New)
}

func TestDiffChanges_LoadsConcurrentlyWithinBound(t *testing.T) {
	r := newCountingChunkReader()
	r.delay = 5 * time.Millisecond
	head := make(map[string]diff.Entry)
	for i := range 64 {
		p := fmt.Sprintf("f%02d.txt", i)
		head[p] = r.entry(p, false, fmt.Sprintf("file %d\n", i))
	}
	b := newDiffTestBranch(t, r)

	files, err := b.diffChanges(context.Background(), snow.ID(1), nil, head)
	require.NoError(t, err)
	require.Len(t, files, 64)
	for _, f := range files {
		require.False(t, f.NewUnavailable)
	}
	require.Greater(t, r.peak.Load(), int32(1))
	require.LessOrEqual(t, r.peak.Load(), int32(diffLoadWorkers))
}

func TestDiffChanges_CancelledContext(t *testing.T) {
	r := newCountingChunkReader()
	head := map[string]diff.Entry{"a.txt": r.entry("a.txt", false, "a\n")}
	b := newDiffTestBranch(t, r)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := b.diffChanges(ctx, snow.ID(1), nil, head)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, r.gets)
}

func TestDiffChanges_CancelledWhileLoading(t *testing.T) {
	r := newCountingChunkReader()
	r.delay = time.Second
	head := make(map[string]diff.Entry)
	for i := range 64 {
		p := fmt.Sprintf("f%02d.txt", i)
		head[p] = r.entry(p, false, fmt.Sprintf("file %d\n", i))
	}
	b := newDiffTestBranch(t, r)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := b.diffChanges(ctx, snow.ID(1), nil, head)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 500*time.Millisecond)
}

func TestDiffChanges_NoChunkReader(t *testing.T) {
	b := newDiffTestBranch(t, nil)
	r := newCountingChunkReader()
	head := map[string]diff.Entry{"a.txt": r.entry("a.txt", false, "a\n")}

	files, err := b.diffChanges(context.Background(), snow.ID(1), nil, head)
	require.NoError(t, err)
	require.Equal(t, diff.TreeDiffEntries(nil, head, nil), files)
	require.True(t, files[0].NewUnavailable)
}

func TestPreloadDiffContents_CapsSidesAtLimit(t *testing.T) {
	r := newCountingChunkReader()
	big := r.entry("big.txt", false, "0123456789", "abcdefghij", "never read")
	small := r.entry("small.txt", false, "short\n")
	changes := []diff.Change{
		{Path: "big.txt", Status: diff.Added, New: big},
		{Path: "small.txt", Status: diff.Added, New: small},
	}
	b := newDiffTestBranch(t, r)

	contents, err := b.preloadDiffContents(context.Background(), snow.ID(1), changes,
		b.loadChunk(context.Background(), snow.ID(1)), 12)
	require.NoError(t, err)
	_, thirdRead := r.gets[big.ChunkHashes[2]]
	require.False(t, thirdRead, "chunks past the limit are not downloaded")

	data, ok := contents.forAttach(big, true)
	require.True(t, ok)
	require.Equal(t, []byte("0123456789abc"), data, "limit+1 bytes")
	_, ok = contents.forRename(big)
	require.False(t, ok, "a truncated side is not scored for renames")

	res := diff.FileHunksBudget(diff.FileDiff{Change: changes[0], New: data},
		diff.Options{Context: diff.DefaultContext}, diff.Budget{MaxBytes: 12})
	require.True(t, res.Omitted, "the budget still marks the side too large")

	data, ok = contents.forRename(small)
	require.True(t, ok)
	require.Equal(t, []byte("short\n"), data)

	data, ok = contents.forRename(r.entry("bin", true, "x"))
	require.True(t, ok)
	require.Nil(t, data)
	data, ok = contents.forAttach(r.entry("bin", true, "x"), false)
	require.True(t, ok)
	require.Nil(t, data)
}

func TestPreloadDiffContents_DefaultLimitMarksTooLarge(t *testing.T) {
	r := newCountingChunkReader()
	part := int(diffContentLimit / 2)
	chunks := []string{
		strings.Repeat("a\n", part/2),
		strings.Repeat("b\n", part/2),
		strings.Repeat("c\n", part/2),
		strings.Repeat("d\n", part/2),
	}
	huge := r.entry("huge.txt", false, chunks...)
	b := newDiffTestBranch(t, r)

	files, err := b.diffChanges(context.Background(), snow.ID(1), nil, map[string]diff.Entry{"huge.txt": huge})
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Len(t, files[0].New, int(diffContentLimit)+1)
	_, read := r.gets[huge.ChunkHashes[3]]
	require.False(t, read)
	res := diff.FileHunksBudget(files[0], diff.Options{Context: diff.DefaultContext}, diff.DefaultBudget)
	require.True(t, res.Omitted)
}

func TestDiffContents_LookupMissLoadsDirectly(t *testing.T) {
	r := newCountingChunkReader()
	b := newDiffTestBranch(t, r)
	contents, err := b.preloadDiffContents(context.Background(), snow.ID(1), nil,
		b.loadChunk(context.Background(), snow.ID(1)), diffContentLimit)
	require.NoError(t, err)
	require.Empty(t, r.prefetches, "nothing to prefetch")

	data, ok := contents.forAttach(r.entry("late.txt", false, "late\n"), true)
	require.True(t, ok)
	require.Equal(t, []byte("late\n"), data)

	missing := diff.Entry{Path: "missing.txt", ChunkHashes: []domain.Hash{{7}}}
	_, ok = contents.forAttach(missing, true)
	require.False(t, ok)
}

func TestSharedChunks_ReadsSharedChunkOnceConcurrently(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	h := domain.Hash{1}
	entries := make([]diff.Entry, 8)
	for i := range entries {
		entries[i] = diff.Entry{ChunkHashes: []domain.Hash{h}}
	}
	s := newSharedChunks(entries, func(domain.Hash) ([]byte, error) {
		calls.Add(1)
		<-release
		return []byte("payload"), nil
	})

	var wg sync.WaitGroup
	results := make([][]byte, len(entries))
	errs := make([]error, len(entries))
	for i := range entries {
		wg.Go(func() {
			results[i], errs[i] = s.get(h)
		})
	}
	time.Sleep(10 * time.Millisecond)
	close(release)
	wg.Wait()

	require.Equal(t, int32(1), calls.Load())
	for _, err := range errs {
		require.NoError(t, err)
	}
	for _, data := range results {
		require.True(t, bytes.Equal([]byte("payload"), data))
	}
	require.Empty(t, s.chunks, "the chunk is dropped after its last reader")
}

func TestSharedChunks_SharesErrors(t *testing.T) {
	h := domain.Hash{2}
	entries := []diff.Entry{{ChunkHashes: []domain.Hash{h}}, {ChunkHashes: []domain.Hash{h}}}
	var calls int
	s := newSharedChunks(entries, func(domain.Hash) ([]byte, error) {
		calls++
		return nil, errors.New("boom")
	})
	_, err1 := s.get(h)
	_, err2 := s.get(h)
	require.Error(t, err1)
	require.Equal(t, err1, err2)
	require.Equal(t, 1, calls)

	// a hash read more often than counted goes straight to the store
	_, err := s.get(h)
	require.Error(t, err)
	require.Equal(t, 2, calls)
}

func TestBranch_CommitDiff_PrefetchesChangedChunks(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	r := newCountingChunkReader()
	oldHash, newHash := r.chunk("old\n"), r.chunk("new\n")
	uc := NewBranchWithChunks(perm, repo, newTestBranchNode(t), r)

	headID, baseID := snow.ID(11), snow.ID(10)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)
	perm.EXPECT().CompileFilter(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(AllowAllFilter(), nil).AnyTimes()
	repo.EXPECT().GetCommit(gomock.Any(), headID).Return(&domain.Commit{ID: headID, ProjectID: 1, TreeID: 101}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), baseID).Return(&domain.Commit{ID: baseID, ProjectID: 1, TreeID: 100}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(101)).Return(&domain.TreeNode{ID: 101, Name: "root"}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	expectTreeRows(repo, map[int64][]*domain.File{
		101: {{ID: 1, Name: "a.txt", Hash: domain.Hash{9}, SizeBytes: 4, Chunks: []domain.Chunk{{Hash: newHash, SizeBytes: 4}}}},
		100: {{ID: 2, Name: "a.txt", Hash: domain.Hash{8}, SizeBytes: 4, Chunks: []domain.Chunk{{Hash: oldHash, SizeBytes: 4}}}},
	}, map[int64][]*domain.TreeNode{})

	files, _, err := uc.CommitDiff(context.Background(), snow.ID(1), headID, &baseID)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, diff.Modified, files[0].Change.Status)
	require.Equal(t, []byte("old\n"), files[0].Old)
	require.Equal(t, []byte("new\n"), files[0].New)
	require.Len(t, r.prefetches, 1)
	require.ElementsMatch(t, []domain.Hash{oldHash, newHash}, r.prefetches[0])
}
