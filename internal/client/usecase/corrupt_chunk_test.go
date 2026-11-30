package usecase

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// reportingFake is a streaming downloader that also takes corrupt chunk
// reports, like grpc.Client.
type reportingFake struct {
	*streamingFake
	outcome   domain.CorruptChunkOutcome
	reportErr error

	reportMu sync.Mutex
	reports  [][]serverDomain.Hash
	scopes   []domain.ChunkScope
	ctxErr   error
}

func (r *reportingFake) ReportCorruptChunks(ctx context.Context, scope domain.ChunkScope, hashes []serverDomain.Hash) (map[serverDomain.Hash]domain.CorruptChunkOutcome, error) {
	r.reportMu.Lock()
	defer r.reportMu.Unlock()
	r.reports = append(r.reports, hashes)
	r.scopes = append(r.scopes, scope)
	r.ctxErr = ctx.Err()
	if r.reportErr != nil {
		return nil, r.reportErr
	}
	out := map[serverDomain.Hash]domain.CorruptChunkOutcome{}
	for _, hash := range hashes {
		out[hash] = r.outcome
	}
	return out, nil
}

// A buffered chunk that fails its hash is reported once, the download still
// fails with the mismatch, and the message says what to do.
func TestDownloadChunksStream_ReportsCorruptBufferedChunk(t *testing.T) {
	bad := chunker.Sum([]byte("expected"))
	client := &reportingFake{
		streamingFake: newStreamingFake(map[serverDomain.Hash][]byte{bad: []byte("something else")}),
		outcome:       domain.CorruptChunkRemoved,
	}
	scope := domain.ChunkScope{Org: "o", Project: "p", CommitIDs: []string{"c"}}
	ctx, cancel := context.WithCancel(context.Background())
	sink := func(*serverDomain.ChunkData) error { cancel(); return nil }

	err := downloadChunksStream(ctx, client, scope, []serverDomain.Hash{bad}, 1, sink, nil)
	require.ErrorContains(t, err, "chunk hash mismatch for "+bad.String())
	require.ErrorContains(t, err, "the server removed it")
	require.ErrorContains(t, err, "needs to push it again")
	corrupt, ok := errorsAsCorrupt(err)
	require.True(t, ok, "the original mismatch stays the cause")
	require.Equal(t, bad, corrupt.Hash)
	require.Equal(t, [][]serverDomain.Hash{{bad}}, client.reports)
	require.Equal(t, []domain.ChunkScope{scope}, client.scopes, "the report carries the download's scope")
	require.NoError(t, client.ctxErr)
}

// A streamed chunk (direct write and object cache) is reported the same way.
func TestSyncWorkingCopy_ReportsCorruptStreamedChunk(t *testing.T) {
	for _, forged := range []string{"FREE", "SHARED"} {
		t.Run(forged, func(t *testing.T) {
			lr, root := newDirectRepo(t)
			require.NoError(t, lr.PinPaths([]string{"pinned"}))
			data := map[serverDomain.Hash][]byte{}
			tree := pinnedAndFreeTree(t, data)
			hash := chunker.Sum([]byte(forged))
			data[hash] = []byte("XX")
			client := &reportingFake{streamingFake: newStreamingFake(data), outcome: domain.CorruptChunkIntact}

			err := syncWorkingCopy(context.Background(), client, lr, root, tree, domain.ChunkScope{Org: "o", Project: "p"})
			require.ErrorContains(t, err, "checks out")
			corrupt, ok := errorsAsCorrupt(err)
			require.True(t, ok)
			require.Equal(t, hash, corrupt.Hash)
			require.Equal(t, [][]serverDomain.Hash{{hash}}, client.reports)
		})
	}
}

// A failed report (an older server, no connection) never replaces the
// mismatch.
func TestDownloadChunksStream_FailedReportKeepsTheMismatch(t *testing.T) {
	bad := chunker.Sum([]byte("expected"))
	client := &reportingFake{
		streamingFake: newStreamingFake(map[serverDomain.Hash][]byte{bad: []byte("something else")}),
		reportErr:     errors.New("unknown method ReportCorruptChunks"),
	}
	sink := func(*serverDomain.ChunkData) error { return nil }

	err := downloadChunksStream(context.Background(), client, domain.ChunkScope{}, []serverDomain.Hash{bad}, 1, sink, nil)
	require.ErrorContains(t, err, "chunk hash mismatch for "+bad.String())
	require.ErrorContains(t, err, "reporting it failed (unknown method ReportCorruptChunks)")
	_, ok := errorsAsCorrupt(err)
	require.True(t, ok)
	require.NotErrorIs(t, err, client.reportErr, "the report's failure is not the command's")
}

func TestReportCorruptChunk_LeavesOtherErrorsAlone(t *testing.T) {
	client := &reportingFake{streamingFake: newStreamingFake(nil)}
	plain := errors.New("disk full")
	require.Same(t, plain, reportCorruptChunk(context.Background(), client, domain.ChunkScope{}, plain))
	require.NoError(t, reportCorruptChunk(context.Background(), client, domain.ChunkScope{}, nil))

	corrupt := domain.NewCorruptChunkError(chunker.Sum([]byte("x")), "chunk hash mismatch")
	require.Same(t, error(corrupt), reportCorruptChunk(context.Background(), newStreamingFake(nil), domain.ChunkScope{}, corrupt),
		"a client that cannot report returns the mismatch as it is")
	reported := reportCorruptChunk(context.Background(), client, domain.ChunkScope{}, corrupt)
	require.Same(t, reported, reportCorruptChunk(context.Background(), client, domain.ChunkScope{}, reported), "a reported chunk is not reported twice")
	require.Len(t, client.reports, 1)
}

func errorsAsCorrupt(err error) (*domain.CorruptChunkError, bool) {
	var corrupt *domain.CorruptChunkError
	ok := errors.As(err, &corrupt)
	return corrupt, ok
}
