package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
	"github.com/nipalab/nipa/internal/snow"
)

type fakeFileLockServer struct {
	pb.UnimplementedNipaServiceServer

	lockReq  *pb.LockFileRequest
	lockResp *pb.LockFileResponse
	lockErr  error

	unlockReq *pb.UnlockFileRequest
	unlockErr error

	listResp *pb.ListFileLocksResponse
	listErr  error

	requestReq *pb.RequestFileLockReleaseRequest
	requestErr error
}

func (f *fakeFileLockServer) RequestFileLockRelease(_ context.Context, req *pb.RequestFileLockReleaseRequest) (*pb.RequestFileLockReleaseResponse, error) {
	f.requestReq = req
	if f.requestErr != nil {
		return nil, f.requestErr
	}
	return &pb.RequestFileLockReleaseResponse{Request: &pb.FileLockRequestDetail{
		Id: "r1", RequesterId: "u2", RequesterName: "alice", Message: req.GetMessage(), RequestedAt: timestamppb.New(time.Unix(200, 0)),
	}}, nil
}

func (f *fakeFileLockServer) LockFile(_ context.Context, req *pb.LockFileRequest) (*pb.LockFileResponse, error) {
	f.lockReq = req
	if f.lockErr != nil {
		return nil, f.lockErr
	}
	return f.lockResp, nil
}

func (f *fakeFileLockServer) UnlockFile(_ context.Context, req *pb.UnlockFileRequest) (*pb.UnlockFileResponse, error) {
	f.unlockReq = req
	if f.unlockErr != nil {
		return nil, f.unlockErr
	}
	return &pb.UnlockFileResponse{}, nil
}

func (f *fakeFileLockServer) ListFileLocks(_ context.Context, _ *pb.ListFileLocksRequest) (*pb.ListFileLocksResponse, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.listResp, nil
}

func fileLockDetail() *pb.FileLockDetail {
	mrNumber := int64(7)
	return &pb.FileLockDetail{
		Id:                 snow.ID(5).Base36(),
		Path:               "assets/orc.png",
		Branch:             "main",
		Global:             true,
		HeldBy:             snow.ID(9).Base36(),
		HeldByName:         "bob",
		MergeRequestNumber: &mrNumber,
		AcquiredAt:         timestamppb.New(time.Unix(100, 0)),
	}
}

func newFileLockTestClient(t *testing.T, srv pb.NipaServiceServer) *Client {
	t.Helper()
	addr := startTestServer(t, srv)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))
	return c
}

func TestClient_LockFile_Success(t *testing.T) {
	fs := &fakeFileLockServer{lockResp: &pb.LockFileResponse{Lock: fileLockDetail()}}
	c := newFileLockTestClient(t, fs)

	got, err := c.LockFile(context.Background(), "default", "sample", "assets/orc.png", "main", 0)
	require.NoError(t, err)
	require.NotNil(t, fs.lockReq)
	require.Equal(t, "default", fs.lockReq.GetContext().GetOrg())
	require.Equal(t, "sample", fs.lockReq.GetContext().GetProject())
	require.Equal(t, "assets/orc.png", fs.lockReq.GetPath())
	require.Equal(t, "main", fs.lockReq.GetBranch())

	require.Equal(t, snow.ID(5).Base36(), got.ID)
	require.Equal(t, "assets/orc.png", got.Path)
	require.Equal(t, "main", got.Branch)
	require.True(t, got.Global)
	require.Equal(t, snow.ID(9).Base36(), got.HeldBy)
	require.Equal(t, "bob", got.HeldByName)
	require.NotNil(t, got.MergeRequestNumber)
	require.Equal(t, int64(7), *got.MergeRequestNumber)
	require.Equal(t, time.Unix(100, 0).UTC(), got.AcquiredAt.UTC())
}

func TestClient_LockFile_Error(t *testing.T) {
	addr := startTestServer(t, &fakeFileLockServer{lockErr: status.Error(codes.FailedPrecondition, "locked by bob")})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.LockFile(context.Background(), "default", "sample", "a.png", "", 0)
	require.Error(t, err)

	var domErr *clientDomain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Equal(t, "locked by bob", domErr.Message)
}

func TestClient_LockFile_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	_, err := c.LockFile(context.Background(), "default", "sample", "a.png", "", 0)
	require.EqualError(t, err, "not connected to a nipa server")
}

func TestClient_UnlockFile_Success(t *testing.T) {
	fs := &fakeFileLockServer{}
	c := newFileLockTestClient(t, fs)

	require.NoError(t, c.UnlockFile(context.Background(), "default", "sample", "assets/orc.png", "main"))
	require.NotNil(t, fs.unlockReq)
	require.Equal(t, "default", fs.unlockReq.GetContext().GetOrg())
	require.Equal(t, "sample", fs.unlockReq.GetContext().GetProject())
	require.Equal(t, "assets/orc.png", fs.unlockReq.GetPath())
	require.Equal(t, "main", fs.unlockReq.GetBranch())
}

func TestClient_UnlockFile_Error(t *testing.T) {
	addr := startTestServer(t, &fakeFileLockServer{unlockErr: status.Error(codes.NotFound, "no lock")})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	err := c.UnlockFile(context.Background(), "default", "sample", "a.png", "")
	require.Error(t, err)

	var domErr *clientDomain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestClient_UnlockFile_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	err := c.UnlockFile(context.Background(), "default", "sample", "a.png", "")
	require.EqualError(t, err, "not connected to a nipa server")
}

func TestClient_ListFileLocks_Success(t *testing.T) {
	fs := &fakeFileLockServer{listResp: &pb.ListFileLocksResponse{Locks: []*pb.FileLockDetail{fileLockDetail()}}}
	c := newFileLockTestClient(t, fs)

	locks, err := c.ListFileLocks(context.Background(), "default", "sample")
	require.NoError(t, err)
	require.Len(t, locks.Locks, 1)
	require.Equal(t, snow.ID(5).Base36(), locks.Locks[0].ID)
	require.Equal(t, "branch", locks.LockScope, "an old server without lock_scope reads as branch")
	require.False(t, locks.Global())
}

func TestClient_ListFileLocks_Error(t *testing.T) {
	addr := startTestServer(t, &fakeFileLockServer{listErr: status.Error(codes.PermissionDenied, "no permission")})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.ListFileLocks(context.Background(), "default", "sample")
	require.Error(t, err)

	var domErr *clientDomain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestClient_ListFileLocks_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	_, err := c.ListFileLocks(context.Background(), "default", "sample")
	require.EqualError(t, err, "not connected to a nipa server")
}

func TestToClientFileLock_Nil(t *testing.T) {
	require.Nil(t, toClientFileLock(nil))
}

func TestClient_LockFile_TTL(t *testing.T) {
	detail := fileLockDetail()
	detail.ExpiresAt = timestamppb.New(time.Unix(700, 0))
	fs := &fakeFileLockServer{lockResp: &pb.LockFileResponse{Lock: detail}}
	c := newFileLockTestClient(t, fs)

	got, err := c.LockFile(context.Background(), "default", "sample", "a.png", "", 1500*time.Millisecond+time.Minute)
	require.NoError(t, err)
	require.NotNil(t, fs.lockReq.TtlSeconds)
	require.Equal(t, int64(62), fs.lockReq.GetTtlSeconds())
	require.NotNil(t, got.ExpiresAt)
	require.Equal(t, time.Unix(700, 0).UTC(), got.ExpiresAt.UTC())

	got, err = c.LockFile(context.Background(), "default", "sample", "a.png", "", 0)
	require.NoError(t, err)
	require.Nil(t, fs.lockReq.TtlSeconds)
	require.NotNil(t, got.ExpiresAt)
}

func TestClient_RequestFileLockRelease(t *testing.T) {
	fs := &fakeFileLockServer{}
	c := newFileLockTestClient(t, fs)

	got, err := c.RequestFileLockRelease(context.Background(), "default", "sample", "l1", "please")
	require.NoError(t, err)
	require.Equal(t, "default", fs.requestReq.GetContext().GetOrg())
	require.Equal(t, "l1", fs.requestReq.GetLockId())
	require.Equal(t, "please", fs.requestReq.GetMessage())
	require.Equal(t, clientDomain.FileLockRequest{ID: "r1", RequesterID: "u2", RequesterName: "alice", Message: "please", RequestedAt: time.Unix(200, 0).UTC()}, clientDomainUTC(*got))

	addr := startTestServer(t, &fakeFileLockServer{requestErr: status.Error(codes.InvalidArgument, "you hold this lock")})
	failing := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, failing.Connect(context.Background(), addr))
	_, err = failing.RequestFileLockRelease(context.Background(), "default", "sample", "l1", "")
	var domErr *clientDomain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)

	_, err = NewClient(NewTransport(), &stubSession{accessToken: "tok"}).RequestFileLockRelease(context.Background(), "o", "p", "l", "")
	require.EqualError(t, err, "not connected to a nipa server")
}

func TestClient_ListFileLocksCarriesRequests(t *testing.T) {
	detail := fileLockDetail()
	detail.Requests = []*pb.FileLockRequestDetail{{Id: "r1", RequesterName: "alice", Message: "hi", RequestedAt: timestamppb.New(time.Unix(300, 0))}}
	c := newFileLockTestClient(t, &fakeFileLockServer{listResp: &pb.ListFileLocksResponse{Locks: []*pb.FileLockDetail{detail}}})
	locks, err := c.ListFileLocks(context.Background(), "default", "sample")
	require.NoError(t, err)
	require.Len(t, locks.Locks[0].Requests, 1)
	require.Equal(t, "alice", locks.Locks[0].Requests[0].RequesterName)
}

func TestClient_ListFileLocksCarriesScope(t *testing.T) {
	c := newFileLockTestClient(t, &fakeFileLockServer{listResp: &pb.ListFileLocksResponse{LockScope: "global"}})
	list, err := c.ListFileLocks(context.Background(), "default", "sample")
	require.NoError(t, err)
	require.True(t, list.Global())
	require.Equal(t, "global", list.LockScope)
}

func clientDomainUTC(r clientDomain.FileLockRequest) clientDomain.FileLockRequest {
	r.RequestedAt = r.RequestedAt.UTC()
	return r
}
