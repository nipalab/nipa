package usecase

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/storage"
)

// TestChunk_ReportCorruptChunks_RoundTrip is the repair path in both verify
// modes: garbage at a chunk's key with a row (what head mode accepts, or bit
// rot) is read back and deleted on report, the row stays, presign offers the
// upload again and a correct upload confirms.
func TestChunk_ReportCorruptChunks_RoundTrip(t *testing.T) {
	ctx := context.Background()
	data := []byte("the real content")
	hash := chunker.Sum(data)
	for _, mode := range []VerifyMode{VerifyModeHead, VerifyModeReadback} {
		t.Run(string(mode), func(t *testing.T) {
			store := newSizeCountingDirectStore()
			store.uploadTarget = storage.UploadTarget{URL: "https://s3.example.com/put"}
			uc, repo := newLinkFixture(t, store)
			metrics := obs.NewMetrics()
			uc.WithMetrics(metrics).WithVerifyMode(mode)
			require.NoError(t, store.put(hash, []byte("garbage of the same len")))
			repo.recordAt(testProject.ID, hash, int64(len(data)), ChunkLocation{})

			results, err := uc.ReportCorruptChunks(ctx, testProject, []domain.Hash{hash})
			require.NoError(t, err)
			require.Equal(t, []CorruptChunkResult{{Hash: hash, Outcome: CorruptChunkRemoved}}, results)
			require.Equal(t, []domain.Hash{hash}, store.deletedHashes())
			require.Equal(t, int64(1), store.readCount(), "the report reads the bytes back whatever the mode")
			require.True(t, repo.has(testProject.ID, hash), "the row is kept")
			scraped := scrapeUsecaseMetrics(t, metrics)
			require.Contains(t, scraped, `nipa_chunk_verify_failures_total{stage="report"} 1`)
			require.Contains(t, scraped, `nipa_chunk_ops_total{op="report_corrupt",result="ok"} 1`)

			presign, err := uc.PresignUploadURLs(ctx, testOrg, testProject, []ChunkRef{{Hash: hash, SizeBytes: int64(len(data))}}, 0, "")
			require.NoError(t, err)
			require.Len(t, presign.URLs, 1)
			require.False(t, presign.URLs[0].AlreadyStored, "the removed object is offered for upload again")
			require.Equal(t, "https://s3.example.com/put", presign.URLs[0].URL)

			require.NoError(t, store.put(hash, data))
			missing, err := uc.ConfirmUploads(ctx, testOrg, testProject, []domain.Hash{hash}, nil)
			require.NoError(t, err)
			require.Empty(t, missing)

			results, err = uc.ReportCorruptChunks(ctx, testProject, []domain.Hash{hash})
			require.NoError(t, err)
			require.Equal(t, []CorruptChunkResult{{Hash: hash, Outcome: CorruptChunkIntact}}, results)
			require.Len(t, store.deletedHashes(), 1, "the correct upload is left alone")
		})
	}
}

// TestChunk_ReportCorruptChunks_DecisionTable covers every outcome of one
// report: the client's claim decides nothing, the server's own hash does.
func TestChunk_ReportCorruptChunks_DecisionTable(t *testing.T) {
	ctx := context.Background()
	good := []byte("good bytes")
	goodHash := chunker.Sum(good)
	badHash := chunker.Sum([]byte("what it should be"))
	oversized := bytes.Repeat([]byte{3}, int(chunker.MaxChunkSize())+1)
	oversizedHash := chunker.Sum([]byte("small real chunk"))
	lostHash := chunker.Sum([]byte("row without object"))
	unknownHash := chunker.Sum([]byte("never recorded"))
	packedHash := chunker.Sum([]byte("packed"))

	store := newSizeCountingDirectStore()
	uc, repo := newLinkFixture(t, store)
	require.NoError(t, store.put(goodHash, good))
	require.NoError(t, store.put(badHash, []byte("garbage")))
	require.NoError(t, store.put(oversizedHash, oversized))
	require.NoError(t, store.put(unknownHash, []byte("an object without a row")))
	require.NoError(t, store.put(packedHash, []byte("a loose copy that must not be read")))
	for _, hash := range []domain.Hash{goodHash, badHash, oversizedHash, lostHash} {
		repo.recordAt(testProject.ID, hash, 10, ChunkLocation{})
	}
	repo.recordAt(testProject.ID, packedHash, 6, ChunkLocation{PackID: 9, Offset: 4})
	repo.states[9] = ChunkPackStored

	results, err := uc.ReportCorruptChunks(ctx, testProject,
		[]domain.Hash{goodHash, badHash, oversizedHash, lostHash, unknownHash, packedHash, badHash})
	require.NoError(t, err)
	require.Equal(t, []CorruptChunkResult{
		{Hash: goodHash, Outcome: CorruptChunkIntact},
		{Hash: badHash, Outcome: CorruptChunkRemoved},
		{Hash: oversizedHash, Outcome: CorruptChunkRemoved},
		{Hash: lostHash, Outcome: CorruptChunkMissing},
		{Hash: unknownHash, Outcome: CorruptChunkMissing},
		{Hash: packedHash, Outcome: CorruptChunkSkipped},
	}, results, "repeated hashes are checked once")
	require.ElementsMatch(t, []domain.Hash{badHash, oversizedHash}, store.deletedHashes())
	require.Equal(t, int64(4), store.readCount(), "only loose rows are read back")
	require.Equal(t, ChunkLocation{PackID: 9, Offset: 4}, repo.location(testProject.ID, packedHash), "packed rows are never touched")
	require.Empty(t, repo.moves)
}

// A store that cannot drop objects (the free local store) or a read-only
// project keeps the damaged object; the report says so.
func TestChunk_ReportCorruptChunks_DamagedKept(t *testing.T) {
	ctx := context.Background()
	hash := chunker.Sum([]byte("expected"))

	t.Run("local store", func(t *testing.T) {
		local, err := storage.NewLocalStore(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, local.Put(ctx, testProject.ID, hash, []byte("rotted")))
		uc, repo := newLinkFixture(t, local)
		repo.recordAt(testProject.ID, hash, 6, ChunkLocation{})
		metrics := obs.NewMetrics()
		uc.WithMetrics(metrics)

		results, err := uc.ReportCorruptChunks(ctx, testProject, []domain.Hash{hash})
		require.NoError(t, err)
		require.Equal(t, []CorruptChunkResult{{Hash: hash, Outcome: CorruptChunkDamaged}}, results)
		exists, err := local.Exists(ctx, testProject.ID, hash)
		require.NoError(t, err)
		require.True(t, exists)
		require.Contains(t, scrapeUsecaseMetrics(t, metrics), `nipa_chunk_verify_failures_total{stage="report"} 1`)
	})

	t.Run("read-only project", func(t *testing.T) {
		store := newSizeCountingDirectStore()
		require.NoError(t, store.put(hash, []byte("rotted")))
		uc, repo := newLinkFixture(t, store)
		uc.WithChunkStores(fakeChunkStores{projects: map[snow.ID]ProjectStore{testProject.ID: {Store: store, External: true, ReadOnly: true}}})
		repo.recordAt(testProject.ID, hash, 6, ChunkLocation{})

		results, err := uc.ReportCorruptChunks(ctx, testProject, []domain.Hash{hash})
		require.NoError(t, err)
		require.Equal(t, []CorruptChunkResult{{Hash: hash, Outcome: CorruptChunkDamaged}}, results)
		require.Empty(t, store.deletedHashes())
	})
}

func TestChunk_ReportCorruptChunks_Cap(t *testing.T) {
	uc, _ := newLinkFixture(t, newSizeCountingDirectStore())
	hashes := make([]domain.Hash, MaxCorruptChunkReport+1)
	for i := range hashes {
		hashes[i] = chunker.Sum([]byte{byte(i), byte(i >> 8)})
	}
	_, err := uc.ReportCorruptChunks(context.Background(), testProject, hashes)
	var domainErr *domain.Error
	require.ErrorAs(t, err, &domainErr)
	require.Equal(t, 400, domainErr.Code)

	require.NoError(t, CheckCorruptChunkReport(MaxCorruptChunkReport))
	results, err := uc.ReportCorruptChunks(context.Background(), testProject, nil)
	require.NoError(t, err)
	require.Empty(t, results)
}

func TestChunk_ReportCorruptChunks_Errors(t *testing.T) {
	ctx := context.Background()
	hash := chunker.Sum([]byte("expected"))

	t.Run("stores", func(t *testing.T) {
		uc, _ := newLinkFixture(t, newSizeCountingDirectStore())
		uc.WithChunkStores(fakeChunkStores{err: errors.New("no store")})
		_, err := uc.ReportCorruptChunks(ctx, testProject, []domain.Hash{hash})
		require.EqualError(t, err, "no store")
	})
	t.Run("rows", func(t *testing.T) {
		uc, repo := newLinkFixture(t, newSizeCountingDirectStore())
		repo.sizesErr = errors.New("db down")
		_, err := uc.ReportCorruptChunks(ctx, testProject, []domain.Hash{hash})
		require.EqualError(t, err, "db down")
	})
	t.Run("read", func(t *testing.T) {
		store := newStubChunkStore()
		store.getErr = errors.New("connection reset")
		uc, repo := newLinkFixture(t, store)
		repo.recordAt(testProject.ID, hash, 6, ChunkLocation{})
		_, err := uc.ReportCorruptChunks(ctx, testProject, []domain.Hash{hash})
		var domainErr *domain.Error
		require.ErrorAs(t, err, &domainErr)
		require.Contains(t, domainErr.InternalMessage, "connection reset")
	})
	t.Run("delete", func(t *testing.T) {
		store := newSizeCountingDirectStore()
		store.deleteErr = errors.New("s3 down")
		require.NoError(t, store.put(hash, []byte("garbage")))
		uc, repo := newLinkFixture(t, store)
		repo.recordAt(testProject.ID, hash, 7, ChunkLocation{})
		_, err := uc.ReportCorruptChunks(ctx, testProject, []domain.Hash{hash})
		var domainErr *domain.Error
		require.ErrorAs(t, err, &domainErr)
		require.Equal(t, 500, domainErr.Code)
	})
}

func TestChunk_ReportLockStripes(t *testing.T) {
	uc, _ := newLinkFixture(t, newStubChunkStore())
	a := chunker.Sum([]byte("a"))
	b := a
	b[1]++
	require.Same(t, uc.reportLock(a), uc.reportLock(b), "the same leading byte shares a stripe")
	c := a
	c[0]++
	require.NotSame(t, uc.reportLock(a), uc.reportLock(c))
}
