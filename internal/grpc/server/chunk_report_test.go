package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/chunkproof"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/storage"
	"github.com/nipalab/nipa/internal/usecase"
)

// newReportChunkUsecase is a chunk usecase over a direct (deleting) store
// whose objects and rows the test fills.
func newReportChunkUsecase(t *testing.T) (*usecase.Chunk, *storage.LocalStore, *stubChunkRepo) {
	t.Helper()
	store, err := storage.NewLocalStore(t.TempDir())
	require.NoError(t, err)
	repo := newStubChunkRepo()
	uc := usecase.NewChunk(repo, directStubStore{ChunkStore: store}, usecase.ChunkTransferConfig{
		SigningKey:  testSigningKey,
		PresignTTL:  time.Hour,
		MaxPageSize: 100,
	})
	return uc, store, repo
}

func TestReportCorruptChunksHandler(t *testing.T) {
	ctx := context.Background()
	chunk, store, repo := newReportChunkUsecase(t)
	visibleHash := chunker.Sum([]byte("public bytes"))
	hiddenHash := chunker.Sum([]byte("secret bytes"))
	for _, hash := range []domain.Hash{visibleHash, hiddenHash} {
		require.NoError(t, store.Put(ctx, testChunkProject, hash, []byte("garbage")))
		require.NoError(t, repo.InsertChunkRows(ctx, testChunkProject, []usecase.ChunkRow{{Hash: hash, SizeBytes: 7}}))
	}

	srv := New(&mockUsecaseContainer{branch: newVisibleChunkBranch(t, visibleHash), common: newTestCommon(), chunk: chunk})
	res, err := srv.ReportCorruptChunks(ctx, &pb.ReportCorruptChunksRequest{
		Context:       testChunkContext(),
		CommitIds:     []string{snow.ID(7).Base36()},
		Hashes:        []string{visibleHash.String(), hiddenHash.String()},
		ChunkProtocol: chunkproof.Protocol,
	})
	require.NoError(t, err)
	require.Equal(t, chunkproof.Protocol, res.GetChunkProtocol())
	require.Len(t, res.GetResults(), 1, "a hash the caller cannot read gets no result")
	require.Equal(t, visibleHash.String(), res.GetResults()[0].GetHash())
	require.Equal(t, pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_REMOVED, res.GetResults()[0].GetOutcome())
}

func TestReportCorruptChunksHandler_NoProjectAccess(t *testing.T) {
	chunk, _, _ := newReportChunkUsecase(t)
	branch, perm, _ := newTestBranchUc(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), testChunkProject, domain.PermissionRead).Return(false)
	srv := New(&mockUsecaseContainer{branch: branch, common: newTestCommon(), chunk: chunk})

	_, err := srv.ReportCorruptChunks(context.Background(), &pb.ReportCorruptChunksRequest{
		Context:       testChunkContext(),
		CommitIds:     []string{snow.ID(7).Base36()},
		Hashes:        []string{chunker.Sum([]byte("x")).String()},
		ChunkProtocol: chunkproof.Protocol,
	})
	require.Equal(t, codes.PermissionDenied, status.Code(err))
}

func TestReportCorruptChunksHandler_Rejected(t *testing.T) {
	tooMany := make([]string, usecase.MaxCorruptChunkReport+1)
	for i := range tooMany {
		tooMany[i] = chunker.Sum([]byte{byte(i)}).String()
	}
	hash := chunker.Sum([]byte("x")).String()
	cases := []struct {
		name string
		req  *pb.ReportCorruptChunksRequest
		code codes.Code
	}{
		{name: "old protocol", req: &pb.ReportCorruptChunksRequest{Context: testChunkContext(), Hashes: []string{hash}}, code: codes.FailedPrecondition},
		{name: "over the cap", req: &pb.ReportCorruptChunksRequest{Context: testChunkContext(), Hashes: tooMany, ChunkProtocol: chunkproof.Protocol}, code: codes.InvalidArgument},
		{name: "no context", req: &pb.ReportCorruptChunksRequest{Hashes: []string{hash}, ChunkProtocol: chunkproof.Protocol}, code: codes.InvalidArgument},
		{name: "invalid hash", req: &pb.ReportCorruptChunksRequest{Context: testChunkContext(), Hashes: []string{"nope"}, ChunkProtocol: chunkproof.Protocol}, code: codes.InvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunk, _, _ := newReportChunkUsecase(t)
			branch, _, _ := newTestBranchUc(t)
			srv := New(&mockUsecaseContainer{branch: branch, common: newTestCommon(), chunk: chunk})
			_, err := srv.ReportCorruptChunks(context.Background(), tc.req)
			require.Equal(t, tc.code, status.Code(err))
		})
	}
}

// A visible hash whose read-back fails surfaces the store's error.
func TestReportCorruptChunksHandler_UsecaseError(t *testing.T) {
	visibleHash := chunker.Sum([]byte("public bytes"))
	repo := newStubChunkRepo()
	require.NoError(t, repo.InsertChunkRows(context.Background(), testChunkProject, []usecase.ChunkRow{{Hash: visibleHash, SizeBytes: 7}}))
	chunk := usecase.NewChunk(repo, failingGetStore{}, usecase.ChunkTransferConfig{SigningKey: testSigningKey, PresignTTL: time.Hour})
	srv := New(&mockUsecaseContainer{branch: newVisibleChunkBranch(t, visibleHash), common: newTestCommon(), chunk: chunk})

	_, err := srv.ReportCorruptChunks(context.Background(), &pb.ReportCorruptChunksRequest{
		Context:       testChunkContext(),
		CommitIds:     []string{snow.ID(7).Base36()},
		Hashes:        []string{visibleHash.String()},
		ChunkProtocol: chunkproof.Protocol,
	})
	require.Error(t, err)
	require.NotEqual(t, codes.OK, status.Code(err))
}

type failingGetStore struct{ storage.ChunkStore }

func (failingGetStore) Get(context.Context, snow.ID, domain.Hash) ([]byte, error) {
	return nil, context.DeadlineExceeded
}

func TestToPBCorruptOutcome(t *testing.T) {
	for outcome, want := range map[usecase.CorruptChunkOutcome]pb.CorruptChunkOutcome{
		usecase.CorruptChunkRemoved:    pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_REMOVED,
		usecase.CorruptChunkIntact:     pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_INTACT,
		usecase.CorruptChunkMissing:    pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_MISSING,
		usecase.CorruptChunkSkipped:    pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_SKIPPED,
		usecase.CorruptChunkDamaged:    pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_DAMAGED,
		usecase.CorruptChunkOutcome(0): pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_UNSPECIFIED,
	} {
		require.Equal(t, want, toPBCorruptOutcome(outcome))
	}
}
