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
)

// sizeCountingDirectStore is the streaming direct store (S3 stand-in) that
// also counts size checks, so a test sees which verification ran.
type sizeCountingDirectStore struct {
	*openingDirectStore
	sizes   int
	sizeErr error
}

func (s *sizeCountingDirectStore) Size(ctx context.Context, projectID snow.ID, hash domain.Hash) (int64, error) {
	s.mu.Lock()
	s.sizes++
	s.mu.Unlock()
	if s.sizeErr != nil {
		return 0, s.sizeErr
	}
	return s.openingDirectStore.Size(ctx, projectID, hash)
}

func newSizeCountingDirectStore() *sizeCountingDirectStore {
	return &sizeCountingDirectStore{openingDirectStore: &openingDirectStore{
		stubDirectChunkStore: &stubDirectChunkStore{stubChunkStore: newStubChunkStore()},
	}}
}

func TestChunk_WithVerifyMode(t *testing.T) {
	uc, _ := newLinkFixture(t, newStubChunkStore())
	require.Equal(t, VerifyModeReadback, uc.verifyMode, "read-back is the default")
	uc.WithVerifyMode(VerifyModeHead)
	require.Equal(t, VerifyModeHead, uc.verifyMode)
	uc.WithVerifyMode("sideways")
	require.Equal(t, VerifyModeReadback, uc.verifyMode, "an unknown mode never skips the hash check")
	uc.WithVerifyMode(VerifyModeHead).WithVerifyMode(VerifyModeReadback)
	require.Equal(t, VerifyModeReadback, uc.verifyMode)
}

// TestChunk_ConfirmUploads_HeadModeDecisionTable runs every head-mode
// decision for a chunk without a receipt: only the store's size is asked,
// never the bytes.
func TestChunk_ConfirmUploads_HeadModeDecisionTable(t *testing.T) {
	data := []byte("chunk content")
	hash := chunker.Sum(data)
	oversized := bytes.Repeat([]byte{7}, int(chunker.MaxChunkSize())+1)
	oversizedHash := chunker.Sum(oversized)

	cases := []struct {
		name     string
		hash     domain.Hash
		stored   []byte
		recorded bool
		deleted  bool
	}{
		{name: "present", hash: hash, stored: data, recorded: true},
		{name: "garbage of a legal size is trusted", hash: hash, stored: []byte("garbage at the key"), recorded: true},
		{name: "oversized object", hash: oversizedHash, stored: oversized, deleted: true},
		{name: "empty object", hash: hash, stored: []byte{}, deleted: true},
		{name: "not found", hash: hash},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newSizeCountingDirectStore()
			if tc.stored != nil {
				require.NoError(t, store.put(tc.hash, tc.stored))
			}
			uc, repo := newLinkFixture(t, store)
			metrics := obs.NewMetrics()
			uc = uc.WithMetrics(metrics).WithVerifyMode(VerifyModeHead)

			missing, err := uc.ConfirmUploads(context.Background(), testOrg, testProject, []domain.Hash{tc.hash}, nil)
			require.NoError(t, err)
			if tc.recorded {
				require.Empty(t, missing)
				require.Equal(t, [][]ChunkRow{{{Hash: tc.hash, SizeBytes: int64(len(tc.stored))}}}, repo.inserts,
					"the store-measured size is recorded")
			} else {
				require.Equal(t, []domain.Hash{tc.hash}, missing)
				require.Empty(t, repo.inserts)
			}
			require.Equal(t, 1, store.sizes)
			require.Zero(t, store.readCount(), "head mode never reads the bytes")
			if tc.deleted {
				require.Equal(t, []domain.Hash{tc.hash}, store.deletedHashes())
				require.Contains(t, scrapeUsecaseMetrics(t, metrics), `nipa_chunk_verify_failures_total{stage="confirm"} 1`)
			} else {
				require.Empty(t, store.deletedHashes())
			}
		})
	}
}

// TestChunk_ConfirmUploads_GarbageAcceptedOnlyInHeadMode is the trade-off in
// one test: the same garbage object of a legal size is recorded in head mode
// and deleted in the default read-back mode.
func TestChunk_ConfirmUploads_GarbageAcceptedOnlyInHeadMode(t *testing.T) {
	hash := chunker.Sum([]byte("the real content"))
	garbage := []byte("not the real content")

	for mode, accepted := range map[VerifyMode]bool{VerifyModeHead: true, VerifyModeReadback: false} {
		t.Run(string(mode), func(t *testing.T) {
			store := newSizeCountingDirectStore()
			require.NoError(t, store.put(hash, garbage))
			uc, repo := newLinkFixture(t, store)
			uc.WithVerifyMode(mode)

			missing, err := uc.ConfirmUploads(context.Background(), testOrg, testProject, []domain.Hash{hash}, nil)
			require.NoError(t, err)
			require.Equal(t, accepted, repo.has(testProject.ID, hash))
			if accepted {
				require.Empty(t, missing)
				require.Zero(t, store.readCount())
				require.Empty(t, store.deletedHashes())
			} else {
				require.Equal(t, []domain.Hash{hash}, missing)
				require.Equal(t, int64(1), store.readCount())
				require.Zero(t, store.sizes, "read-back measures the size from the bytes it read")
				require.Equal(t, []domain.Hash{hash}, store.deletedHashes())
			}
		})
	}
}

func TestChunk_ConfirmUploads_HeadModeSizeErrorSurfaces(t *testing.T) {
	hash := chunker.Sum([]byte("payload"))
	store := newSizeCountingDirectStore()
	store.sizeErr = errors.New("connection reset")
	uc, repo := newLinkFixture(t, store)
	uc.WithVerifyMode(VerifyModeHead)

	_, err := uc.ConfirmUploads(context.Background(), testOrg, testProject, []domain.Hash{hash}, nil)
	var domainErr *domain.Error
	require.ErrorAs(t, err, &domainErr)
	require.Equal(t, domain.NewErrorDatabase("").Code, domainErr.Code)
	require.Contains(t, domainErr.InternalMessage, "connection reset")
	require.Empty(t, repo.inserts)
}

func TestChunk_ConfirmUploads_HeadModeDropInvalidChunkError(t *testing.T) {
	hash := chunker.Sum([]byte("payload"))
	store := newSizeCountingDirectStore()
	store.deleteErr = errors.New("s3 down")
	require.NoError(t, store.put(hash, bytes.Repeat([]byte{1}, int(chunker.MaxChunkSize())+1)))
	uc, _ := newLinkFixture(t, store)
	uc.WithVerifyMode(VerifyModeHead)

	_, err := uc.ConfirmUploads(context.Background(), testOrg, testProject, []domain.Hash{hash}, nil)
	var domainErr *domain.Error
	require.ErrorAs(t, err, &domainErr)
	require.Equal(t, 500, domainErr.Code)
}

// TestChunk_ConfirmUploads_HeadModeLeavesReceiptsAlone: a valid receipt still
// skips every store request, and an invalid one gets the head check.
func TestChunk_ConfirmUploads_HeadModeLeavesReceiptsAlone(t *testing.T) {
	ctx := context.Background()
	data := []byte("proxied payload")
	hash := chunker.Sum(data)
	direct := []byte("direct payload")
	directHash := chunker.Sum(direct)

	store := newSizeCountingDirectStore()
	uc, repo := newLinkFixture(t, store)
	uc.WithVerifyMode(VerifyModeHead)
	receipts, err := storeBundle(uc, bundleOf(t, data))
	require.NoError(t, err)
	require.NoError(t, store.put(directHash, direct))

	missing, err := uc.ConfirmUploads(ctx, testOrg, testProject, []domain.Hash{hash, directHash},
		[]ChunkReceipt{{Hash: hash, Receipt: receipts[0].Receipt}, {Hash: directHash, Receipt: "not-a-receipt"}})
	require.NoError(t, err)
	require.Empty(t, missing)
	require.Equal(t, 1, store.sizes, "only the chunk without a valid receipt is checked")
	require.Zero(t, store.readCount())
	require.ElementsMatch(t, []ChunkRow{
		{Hash: hash, SizeBytes: int64(len(data))},
		{Hash: directHash, SizeBytes: int64(len(direct))},
	}, repo.inserts[0])
}
