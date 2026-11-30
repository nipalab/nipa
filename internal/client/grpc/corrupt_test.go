package grpc

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/chunkproof"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	pb "github.com/nipalab/nipa/internal/grpc/pb"
)

// reportTestServer answers ReportCorruptChunks with fixed outcomes and logs
// every request.
type reportTestServer struct {
	pb.UnimplementedNipaServiceServer

	mu          sync.Mutex
	outcomes    map[string]pb.CorruptChunkOutcome
	requests    []*pb.ReportCorruptChunksRequest
	err         error
	oldProtocol bool
}

func (s *reportTestServer) ReportCorruptChunks(_ context.Context, req *pb.ReportCorruptChunksRequest) (*pb.ReportCorruptChunksResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	if s.err != nil {
		return nil, s.err
	}
	res := &pb.ReportCorruptChunksResponse{ChunkProtocol: chunkproof.Protocol}
	if s.oldProtocol {
		res.ChunkProtocol = 0
	}
	for _, hash := range req.GetHashes() {
		if outcome, ok := s.outcomes[hash]; ok {
			res.Results = append(res.Results, &pb.CorruptChunkResult{Hash: hash, Outcome: outcome})
		}
	}
	return res, nil
}

func (s *reportTestServer) requestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func connectReportClient(t *testing.T, srv *reportTestServer) *Client {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	gs := grpc.NewServer()
	pb.RegisterNipaServiceServer(gs, srv)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), lis.Addr().String()))
	return c
}

func TestClient_ReportCorruptChunks_OncePerHash(t *testing.T) {
	bad, intact, unanswered := testChunkHash(0x01), testChunkHash(0x02), testChunkHash(0x03)
	srv := &reportTestServer{outcomes: map[string]pb.CorruptChunkOutcome{
		bad.String():    pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_REMOVED,
		intact.String(): pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_INTACT,
	}}
	c := connectReportClient(t, srv)
	scope := domain.ChunkScope{Org: "org", Project: "proj", CommitIDs: []string{"c1"}, Paths: []string{"art"}}

	outcomes, err := c.ReportCorruptChunks(context.Background(), scope, []serverDomain.Hash{bad, intact, unanswered})
	require.NoError(t, err)
	require.Equal(t, map[serverDomain.Hash]domain.CorruptChunkOutcome{
		bad:        domain.CorruptChunkRemoved,
		intact:     domain.CorruptChunkIntact,
		unanswered: domain.CorruptChunkUnknown,
	}, outcomes)
	require.Len(t, srv.requests, 1)
	req := srv.requests[0]
	require.Equal(t, "org", req.GetContext().GetOrg())
	require.Equal(t, "proj", req.GetContext().GetProject())
	require.Equal(t, []string{"c1"}, req.GetCommitIds(), "the download's visibility scope travels with the report")
	require.Equal(t, []string{"art"}, req.GetPaths())
	require.Equal(t, chunkproof.Protocol, req.GetChunkProtocol())

	outcomes, err = c.ReportCorruptChunks(context.Background(), scope, []serverDomain.Hash{bad})
	require.NoError(t, err)
	require.Equal(t, domain.CorruptChunkRemoved, outcomes[bad], "a repeated report answers what the first one got")
	require.Equal(t, 1, srv.requestCount(), "a hash is sent once per client")

	other := scope
	other.Project = "other"
	_, err = c.ReportCorruptChunks(context.Background(), other, []serverDomain.Hash{bad})
	require.NoError(t, err)
	require.Equal(t, 2, srv.requestCount(), "the same hash in another project is its own report")
}

func TestClient_ReportCorruptChunks_FailureIsRemembered(t *testing.T) {
	hash := testChunkHash(0x01)
	srv := &reportTestServer{err: status.Error(codes.Unimplemented, "unknown method ReportCorruptChunks")}
	c := connectReportClient(t, srv)

	_, err := c.ReportCorruptChunks(context.Background(), testScope, []serverDomain.Hash{hash})
	require.Error(t, err)
	_, again := c.ReportCorruptChunks(context.Background(), testScope, []serverDomain.Hash{hash})
	require.Equal(t, err, again)
	require.Equal(t, 1, srv.requestCount(), "an older server is asked once")
}

func TestClient_ReportCorruptChunks_OldProtocol(t *testing.T) {
	srv := &reportTestServer{oldProtocol: true}
	c := connectReportClient(t, srv)
	_, err := c.ReportCorruptChunks(context.Background(), testScope, []serverDomain.Hash{testChunkHash(0x01)})
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
}

func TestClient_ReportCorruptChunks_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	_, err := c.ReportCorruptChunks(context.Background(), testScope, []serverDomain.Hash{testChunkHash(0x01)})
	require.Error(t, err)
}

func TestFromPBCorruptOutcome(t *testing.T) {
	for in, want := range map[pb.CorruptChunkOutcome]domain.CorruptChunkOutcome{
		pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_REMOVED:     domain.CorruptChunkRemoved,
		pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_INTACT:      domain.CorruptChunkIntact,
		pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_MISSING:     domain.CorruptChunkMissing,
		pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_SKIPPED:     domain.CorruptChunkSkipped,
		pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_DAMAGED:     domain.CorruptChunkDamaged,
		pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_UNSPECIFIED: domain.CorruptChunkUnknown,
	} {
		require.Equal(t, want, fromPBCorruptOutcome(in))
	}
}

func TestOversizedChunkErrorIsCorrupt(t *testing.T) {
	hash := testChunkHash(0x01)
	err := oversizedChunkError(hash, 10)
	require.True(t, errors.Is(err, errChunkTooLarge))
	corrupt, ok := domain.AsCorruptChunk(err)
	require.True(t, ok)
	require.Equal(t, hash, corrupt.Hash)
}
