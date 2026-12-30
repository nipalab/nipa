package grpc

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	pb "github.com/nipalab/nipa/internal/grpc/pb"
	"github.com/nipalab/nipa/internal/snow"
)

type stubSession struct {
	accessToken  string
	getTokenErr  error
	refreshToken string
	refreshErr   error
	refreshCalls int
}

func (s *stubSession) AccessToken(_ context.Context, _ string) (string, error) {
	return s.accessToken, s.getTokenErr
}

func (s *stubSession) Refresh(_ context.Context, _ string) (string, error) {
	s.refreshCalls++
	return s.refreshToken, s.refreshErr
}

type fakeServer struct {
	pb.UnimplementedNipaServiceServer
	loginErr            error
	refreshErr          error
	accessToken         string
	refreshToken        string
	expiresIn           int32
	lastUsername        string
	lastPassword        string
	lastSupportsMFA     bool
	mfaChallenge        string
	mfaErr              error
	lastMFAReq          *pb.CompleteLoginMFARequest
	lastRefreshToken    string
	defaultBranchErr    error
	defaultBranch       *pb.Branch
	treeManifestErr     error
	treeManifest        *pb.TreeManifest
	lastBranch          string
	lastRecursive       bool
	lastPaths           []string
	listBranchesErr     error
	listBranches        []*pb.Branch
	createBranch        *pb.Branch
	createBranchErr     error
	createReq           *pb.CreateBranchRequest
	pushParts           []*pb.PushStreamRequest
	pushAuth            []string
	pushErr             error
	pushErrs            []error
	pushFailAfterHeader error
	manifestAuth        []string
	manifestErrs        []error
	rawManifestParts    []*pb.TreeManifestPart
	pushResp            *pb.PushResponse
	mergeBaseErr        error
	mergeBaseResp       *pb.GetMergeBaseResponse
	lastMergeReq        *pb.GetMergeBaseRequest
	getBranchResp       *pb.Branch
	getBranchErr        error
	lastGetBranchByName *pb.GetBranchByNameRequest
	deleteBranchErr     error
	lastDeleteBranchReq *pb.DeleteBranchRequest
	ffErr               error
	ffResp              *pb.MergeFastForwardResponse
	lastFFReq           *pb.MergeFastForwardRequest
	commitLogErr        error
	commitLog           []*pb.CommitLogEntry
	lastCommitLogReq    *pb.GetCommitLogRequest
	getCommitErr        error
	getCommitResp       *pb.GetCommitResponse
	lastGetCommitReq    *pb.GetCommitRequest
	walkCommitsErr      error
	walkCommitsResp     *pb.WalkCommitsResponse
	lastWalkCommitsReq  *pb.WalkCommitsRequest
	createTagReq        *pb.CreateTagRequest
	createTag           *pb.Tag
	createTagErr        error
	allTags             []*pb.Tag
	listTagsErr         error
	lastListTagsReq     *pb.ListTagsRequest
	deleteTagErr        error
	lastDeleteTagReq    *pb.DeleteTagRequest
	getTagResp          *pb.Tag
	getTagErr           error
	lastGetTagReq       *pb.GetTagByNameRequest
	lastTreeHash        string
	lastManifestReq     *pb.GetTreeManifestRequest
	lastCommitID        string
	sshBeginErr         error
	sshCompleteErr      error
	sshNonce            string
	lastSSHEmail        string
	lastSSHNonce        string
	lastSSHPublicKey    []byte
	lastSSHSignature    []byte
}

func (f *fakeServer) GetDefaultBranch(_ context.Context, _ *pb.GetDefaultBranchRequest) (*pb.GetBranchResponse, error) {
	if f.defaultBranchErr != nil {
		return nil, f.defaultBranchErr
	}
	return &pb.GetBranchResponse{Branch: f.defaultBranch}, nil
}

func (f *fakeServer) GetListBranch(_ context.Context, _ *pb.GetListBranchRequest) (*pb.GetListBranchResponse, error) {
	if f.listBranchesErr != nil {
		return nil, f.listBranchesErr
	}
	return &pb.GetListBranchResponse{Branches: f.listBranches}, nil
}

func (f *fakeServer) GetBranchByName(_ context.Context, req *pb.GetBranchByNameRequest) (*pb.GetBranchByNameResponse, error) {
	f.lastGetBranchByName = req
	if f.getBranchErr != nil {
		return nil, f.getBranchErr
	}
	return &pb.GetBranchByNameResponse{Branch: f.getBranchResp}, nil
}

func (f *fakeServer) CreateBranch(_ context.Context, req *pb.CreateBranchRequest) (*pb.CreateBranchResponse, error) {
	f.createReq = req
	if f.createBranchErr != nil {
		return nil, f.createBranchErr
	}
	return &pb.CreateBranchResponse{Branch: f.createBranch}, nil
}

func (f *fakeServer) DeleteBranch(_ context.Context, req *pb.DeleteBranchRequest) (*pb.DeleteBranchResponse, error) {
	f.lastDeleteBranchReq = req
	if f.deleteBranchErr != nil {
		return nil, f.deleteBranchErr
	}
	return &pb.DeleteBranchResponse{}, nil
}

func (f *fakeServer) GetTreeManifest(_ context.Context, req *pb.GetTreeManifestRequest) (*pb.GetTreeManifestResponse, error) {
	f.lastBranch = req.GetBranch()
	f.lastRecursive = req.GetRecursive()
	f.lastPaths = req.GetPaths()
	f.lastTreeHash = req.GetTreeHash()
	f.lastCommitID = req.GetCommitId()
	if f.treeManifestErr != nil {
		return nil, f.treeManifestErr
	}
	return &pb.GetTreeManifestResponse{Branch: "main", RootTree: f.treeManifest}, nil
}

func (f *fakeServer) LoginWithUsernamePassword(_ context.Context, req *pb.LoginUsernamePasswordRequest) (*pb.LoginResponse, error) {
	f.lastUsername = req.GetUsername()
	f.lastPassword = req.GetPassword()
	f.lastSupportsMFA = req.GetSupportsMfa()
	if f.loginErr != nil {
		return nil, f.loginErr
	}
	if f.mfaChallenge != "" {
		return &pb.LoginResponse{MfaChallenge: f.mfaChallenge, ExpiresIn: 300}, nil
	}
	return &pb.LoginResponse{
		AccessToken:  f.accessToken,
		RefreshToken: f.refreshToken,
		ExpiresIn:    f.expiresIn,
	}, nil
}

func (f *fakeServer) CompleteLoginMFA(_ context.Context, req *pb.CompleteLoginMFARequest) (*pb.LoginResponse, error) {
	f.lastMFAReq = req
	if f.mfaErr != nil {
		return nil, f.mfaErr
	}
	return &pb.LoginResponse{
		AccessToken:  f.accessToken,
		RefreshToken: f.refreshToken,
		ExpiresIn:    f.expiresIn,
	}, nil
}

func (f *fakeServer) LoginWithRefreshToken(_ context.Context, req *pb.LoginWithRefreshRequest) (*pb.LoginResponse, error) {
	f.lastRefreshToken = req.GetRefreshToken()
	if f.refreshErr != nil {
		return nil, f.refreshErr
	}
	return &pb.LoginResponse{
		AccessToken:  f.accessToken,
		RefreshToken: f.refreshToken,
		ExpiresIn:    f.expiresIn,
	}, nil
}

func (f *fakeServer) BeginLoginSSHKey(_ context.Context, req *pb.BeginLoginSSHKeyRequest) (*pb.BeginLoginSSHKeyResponse, error) {
	f.lastSSHEmail = req.GetEmail()
	if f.sshBeginErr != nil {
		return nil, f.sshBeginErr
	}
	return &pb.BeginLoginSSHKeyResponse{Nonce: f.sshNonce, ExpiresIn: 60}, nil
}

func (f *fakeServer) CompleteLoginSSHKey(_ context.Context, req *pb.CompleteLoginSSHKeyRequest) (*pb.LoginResponse, error) {
	f.lastSSHEmail = req.GetEmail()
	f.lastSSHNonce = req.GetNonce()
	f.lastSSHPublicKey = req.GetPublicKey()
	f.lastSSHSignature = req.GetSignature()
	if f.sshCompleteErr != nil {
		return nil, f.sshCompleteErr
	}
	return &pb.LoginResponse{
		AccessToken:  f.accessToken,
		RefreshToken: f.refreshToken,
		ExpiresIn:    f.expiresIn,
	}, nil
}

func (f *fakeServer) GetMergeBase(_ context.Context, req *pb.GetMergeBaseRequest) (*pb.GetMergeBaseResponse, error) {
	f.lastMergeReq = req
	if f.mergeBaseErr != nil {
		return nil, f.mergeBaseErr
	}
	return f.mergeBaseResp, nil
}

func (f *fakeServer) MergeFastForward(_ context.Context, req *pb.MergeFastForwardRequest) (*pb.MergeFastForwardResponse, error) {
	f.lastFFReq = req
	if f.ffErr != nil {
		return nil, f.ffErr
	}
	return f.ffResp, nil
}

func (f *fakeServer) GetCommitLog(_ context.Context, req *pb.GetCommitLogRequest) (*pb.GetCommitLogResponse, error) {
	f.lastCommitLogReq = req
	if f.commitLogErr != nil {
		return nil, f.commitLogErr
	}
	return &pb.GetCommitLogResponse{Branch: req.GetBranch(), Commits: f.commitLog}, nil
}

func startTestServer(t *testing.T, srv pb.NipaServiceServer) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	gs := grpc.NewServer()
	pb.RegisterNipaServiceServer(gs, srv)
	go func() {
		_ = gs.Serve(lis)
	}()
	t.Cleanup(gs.Stop)
	return lis.Addr().String()
}

func TestNewClient(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{})
	require.NotNil(t, c)
	require.Nil(t, c.transport.clientConn)
}

func TestClient_Close_NoConnection(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{})
	require.NoError(t, c.Close())
}

func TestClient_ConnectAndClose(t *testing.T) {
	addr := startTestServer(t, &fakeServer{accessToken: "tok", refreshToken: "ref", expiresIn: 1800})
	c := NewClient(NewTransport(), &stubSession{})

	require.NoError(t, c.Connect(context.Background(), addr))
	require.Equal(t, addr, c.transport.url)
	require.NotNil(t, c.transport.clientConn)

	require.NoError(t, c.Close())
}

func TestClient_LoginWithUsernamePassword(t *testing.T) {
	addr := startTestServer(t, &fakeServer{accessToken: "access", refreshToken: "refresh", expiresIn: 1800})
	c := NewClient(NewTransport(), &stubSession{accessToken: "access"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.LoginWithUsernamePassword(context.Background(), addr, "apin", "secret")
	require.NoError(t, err)
	require.Equal(t, &domain.LoginResult{
		AccessToken:  "access",
		RefreshToken: "refresh",
		ExpiresIn:    1800,
		Host:         addr,
	}, got)
}

func TestClient_LoginWithUsernamePassword_SendsSupportsMFA(t *testing.T) {
	srv := &fakeServer{mfaChallenge: "ch-1"}
	addr := startTestServer(t, srv)
	c := NewClient(NewTransport(), &stubSession{})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.LoginWithUsernamePassword(context.Background(), addr, "apin", "secret")
	require.NoError(t, err)
	require.True(t, srv.lastSupportsMFA)
	require.Equal(t, &domain.LoginResult{ExpiresIn: 300, Host: addr, MFAChallenge: "ch-1"}, got)
}

func TestClient_CompleteLoginMFA(t *testing.T) {
	srv := &fakeServer{accessToken: "access", refreshToken: "refresh", expiresIn: 1800}
	addr := startTestServer(t, srv)
	c := NewClient(NewTransport(), &stubSession{getTokenErr: errors.New("no token stored")})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.CompleteLoginMFA(context.Background(), addr, "ch-1", "123456")
	require.NoError(t, err)
	require.Equal(t, &domain.LoginResult{AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 1800, Host: addr}, got)
	require.Equal(t, "ch-1", srv.lastMFAReq.GetChallenge())
	require.Equal(t, "123456", srv.lastMFAReq.GetCode())
}

func TestClient_CompleteLoginMFA_Errors(t *testing.T) {
	addr := startTestServer(t, &fakeServer{mfaErr: status.Error(codes.InvalidArgument, "invalid code")})
	c := NewClient(NewTransport(), &stubSession{})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.CompleteLoginMFA(context.Background(), addr, "ch-1", "000000")
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Equal(t, "invalid code", domErr.Message)

	_, err = NewClient(NewTransport(), &stubSession{}).CompleteLoginMFA(context.Background(), addr, "ch", "1")
	require.ErrorContains(t, err, "not connected to a nipa server")
}

func TestClient_LoginWithUsernamePassword_ServerError(t *testing.T) {
	addr := startTestServer(t, &fakeServer{loginErr: status.Error(codes.InvalidArgument, "bad credentials")})
	c := NewClient(NewTransport(), &stubSession{})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.LoginWithUsernamePassword(context.Background(), addr, "apin", "secret")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Equal(t, "bad credentials", domErr.Message)
}

func TestClient_LoginWithRefreshToken(t *testing.T) {
	addr := startTestServer(t, &fakeServer{accessToken: "access", refreshToken: "refresh", expiresIn: 1800})
	c := NewClient(NewTransport(), &stubSession{accessToken: "access"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.LoginWithRefreshToken(context.Background(), addr, "refresh")
	require.NoError(t, err)
	require.Equal(t, &domain.LoginResult{
		AccessToken:  "access",
		RefreshToken: "refresh",
		ExpiresIn:    1800,
		Host:         addr,
	}, got)
}

func TestClient_LoginWithRefreshToken_ServerError(t *testing.T) {
	addr := startTestServer(t, &fakeServer{refreshErr: status.Error(codes.InvalidArgument, "invalid refresh token")})
	c := NewClient(NewTransport(), &stubSession{})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.LoginWithRefreshToken(context.Background(), addr, "expired")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Equal(t, "invalid refresh token", domErr.Message)
}

func TestClient_LoginWithUsernamePassword_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{})

	_, err := c.LoginWithUsernamePassword(context.Background(), "host", "apin", "secret")
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestClient_LoginWithRefreshToken_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{})

	_, err := c.LoginWithRefreshToken(context.Background(), "host", "token")
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestClient_LoginMethodPassthrough(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	interceptor := c.unaryAuthInterceptor()

	invoker := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		_, ok := metadata.FromOutgoingContext(ctx)
		require.False(t, ok, "authorization metadata should not be present on login methods")
		return nil
	}

	err := interceptor(context.Background(), "/greet.NipaService/LoginWithUsernamePassword", nil, nil, nil, invoker)
	require.NoError(t, err)
}

func TestClient_AuthenticatedRequest(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "abc123"})
	interceptor := c.unaryAuthInterceptor()

	var gotAuth string
	invoker := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		md, _ := metadata.FromOutgoingContext(ctx)
		gotAuth = md.Get("authorization")[0]
		return nil
	}

	err := interceptor(context.Background(), "/greet.NipaService/GetBranch", nil, nil, nil, invoker)
	require.NoError(t, err)
	require.Equal(t, "Bearer abc123", gotAuth)
}

func TestClient_AccessTokenError(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{getTokenErr: status.Error(codes.NotFound, "no token")})
	interceptor := c.unaryAuthInterceptor()

	err := interceptor(context.Background(), "/greet.NipaService/GetBranch", nil, nil, nil, func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		return nil
	})
	require.Error(t, err)
	require.Equal(t, codes.Unauthenticated, status.Code(err))
}

func TestClient_RefreshAndRetry(t *testing.T) {
	session := &stubSession{accessToken: "old-token", refreshToken: "new-token"}
	c := NewClient(NewTransport(), session)
	interceptor := c.unaryAuthInterceptor()

	firstCall := true
	var gotAuth string
	invoker := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		if firstCall {
			firstCall = false
			return status.Error(codes.Unauthenticated, "token expired")
		}
		md, _ := metadata.FromOutgoingContext(ctx)
		gotAuth = md.Get("authorization")[0]
		return nil
	}

	err := interceptor(context.Background(), "/greet.NipaService/GetBranch", nil, nil, nil, invoker)
	require.NoError(t, err)
	require.Equal(t, 1, session.refreshCalls)
	require.Equal(t, "Bearer new-token", gotAuth)
}

func TestClient_RefreshAndRetryReplacesStaleAuthorization(t *testing.T) {
	session := &stubSession{accessToken: "old-token", refreshToken: "new-token"}
	c := NewClient(NewTransport(), session)
	interceptor := c.unaryAuthInterceptor()

	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer stale-token")
	firstCall := true
	var gotAuth []string
	invoker := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		md, _ := metadata.FromOutgoingContext(ctx)
		if firstCall {
			firstCall = false
			return status.Error(codes.Unauthenticated, "invalid token")
		}
		gotAuth = md.Get("authorization")
		return nil
	}

	err := interceptor(ctx, "/greet.NipaService/GetBranch", nil, nil, nil, invoker)
	require.NoError(t, err)
	require.Equal(t, 1, session.refreshCalls)
	require.Equal(t, []string{"Bearer new-token"}, gotAuth, "the stale authorization header must not precede the refreshed one")
}

func TestClient_RefreshFails(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{
		accessToken: "old-token",
		refreshErr:  status.Error(codes.Unavailable, "network down"),
	})
	interceptor := c.unaryAuthInterceptor()

	invoker := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		return status.Error(codes.Unauthenticated, "token expired")
	}

	err := interceptor(context.Background(), "/greet.NipaService/GetBranch", nil, nil, nil, invoker)
	require.Equal(t, codes.Unavailable, status.Code(err))
}

func TestClient_GetDefaultBranch_NotFound(t *testing.T) {
	addr := startTestServer(t, &fakeServer{defaultBranchErr: status.Error(codes.NotFound, `project "sample" not found`)})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetDefaultBranch(context.Background(), "default", "sample")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `project "sample" not found`, domErr.Message)
}

func TestClient_GetDefaultBranch_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})

	_, err := c.GetDefaultBranch(context.Background(), "default", "sample")
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestToDomainError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		code int
		msg  string
	}{
		{"not found", status.Error(codes.NotFound, `project "sample" not found`), 404, `project "sample" not found`},
		{"invalid argument", status.Error(codes.InvalidArgument, "bad credentials"), 400, "bad credentials"},
		{"unauthenticated", status.Error(codes.Unauthenticated, "invalid token"), 401, "invalid token"},
		{"permission denied", status.Error(codes.PermissionDenied, "no permission"), 403, "no permission"},
		{"conflict", status.Error(codes.FailedPrecondition, "branch has moved"), 409, "branch has moved"},
		{"quota exceeded", status.Error(codes.ResourceExhausted, "storage quota exceeded"), 402, "storage quota exceeded"},
		{"rate limited", status.Error(codes.ResourceExhausted, "rate limit exceeded, retry in 3s"), 429, "rate limit exceeded, retry in 3s"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := toDomainError(tt.err)
			require.Error(t, err)

			var domErr *domain.Error
			require.ErrorAs(t, err, &domErr)
			require.Equal(t, tt.code, domErr.Code)
			require.Equal(t, tt.msg, domErr.Message)
		})
	}
}

func TestToDomainError_UnmappedCodePassthrough(t *testing.T) {
	err := toDomainError(status.Error(codes.Unavailable, "network down"))
	require.Equal(t, codes.Unavailable, status.Code(err))
}

func TestToDomainError_Nil(t *testing.T) {
	require.NoError(t, toDomainError(nil))
}

func TestToDomainError_NonStatusError(t *testing.T) {
	raw := errors.New("raw error")
	require.Equal(t, raw, toDomainError(raw))
}

func TestTransport_Connect_Reconnect(t *testing.T) {
	addr1 := startTestServer(t, &fakeServer{accessToken: "tok"})
	addr2 := startTestServer(t, &fakeServer{accessToken: "tok"})

	tr := NewTransport()
	require.NoError(t, tr.Connect(addr1))
	require.Equal(t, addr1, tr.url)
	conn1 := tr.clientConn

	require.NoError(t, tr.Connect(addr2))
	require.Equal(t, addr2, tr.url)
	require.NotSame(t, conn1, tr.clientConn, "connecting to a different url should replace the connection")
}

func TestTransport_Connect_SameURLReusesConnection(t *testing.T) {
	addr := startTestServer(t, &fakeServer{accessToken: "tok"})

	tr := NewTransport()
	require.NoError(t, tr.Connect(addr))
	conn := tr.clientConn

	require.NoError(t, tr.Connect(addr))
	require.Same(t, conn, tr.clientConn, "reconnecting to the same host must reuse the connection")
	require.Equal(t, addr, tr.URL())
	require.NoError(t, tr.Close())
}

func TestTransport_Connect_ConcurrentSafe(t *testing.T) {
	tr := NewTransport()
	addr := "127.0.0.1:1" // grpc.NewClient dials lazily, so no server is needed

	errs := make(chan error, 16)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := tr.Connect(addr); err != nil {
				errs <- err
				return
			}
			if _, err := tr.NipaServiceClient(); err != nil {
				errs <- err
			}
			_ = tr.URL()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.NoError(t, tr.Close())
}

func TestDialTarget(t *testing.T) {
	tests := []struct {
		name         string
		address      string
		wantTarget   string
		wantProtocol string
	}{
		{name: "bare host stays cleartext", address: "example.com:6745", wantTarget: "example.com:6745", wantProtocol: "insecure"},
		{name: "bare host without port", address: "example.com", wantTarget: "example.com", wantProtocol: "insecure"},
		{name: "https selects tls", address: "https://example.com", wantTarget: "example.com", wantProtocol: "tls"},
		{name: "https keeps the port", address: "https://example.com:8443", wantTarget: "example.com:8443", wantProtocol: "tls"},
		{name: "https strips the path", address: "https://example.com/org/project", wantTarget: "example.com", wantProtocol: "tls"},
		{name: "http stays cleartext", address: "http://example.com:6745", wantTarget: "example.com:6745", wantProtocol: "insecure"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, creds, err := dialTarget(tt.address)
			require.NoError(t, err)
			require.Equal(t, tt.wantTarget, target)
			require.Equal(t, tt.wantProtocol, creds.Info().SecurityProtocol)
		})
	}

	_, _, err := dialTarget("")
	require.Error(t, err)
}

func TestTransport_Connect_HTTPSSelectsTLS(t *testing.T) {
	addr := startTestServer(t, &fakeServer{accessToken: "tok"})

	tr := NewTransport()
	require.NoError(t, tr.Connect("https://"+addr))
	require.Equal(t, "https://"+addr, tr.URL())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := tr.LoginWithUsernamePassword(ctx, "https://"+addr, "alice", "secret")
	require.Error(t, err, "a TLS client must not complete a handshake with a cleartext server")
	require.NoError(t, tr.Close())
}

func TestTransport_Connect_HTTPStaysCleartext(t *testing.T) {
	addr := startTestServer(t, &fakeServer{accessToken: "tok"})

	tr := NewTransport()
	require.NoError(t, tr.Connect("http://"+addr))
	require.Equal(t, "http://"+addr, tr.URL())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := tr.LoginWithUsernamePassword(ctx, "http://"+addr, "alice", "secret")
	require.NoError(t, err)
	require.Equal(t, "tok", res.AccessToken)
	require.NoError(t, tr.Close())
}

func TestClient_GetDefaultBranch_Success(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	commitID := snow.ID(7).Base36()
	fs := &fakeServer{defaultBranch: &pb.Branch{
		Id:          snow.ID(42).Base36(),
		Name:        "main",
		IsProtected: true,
		IsDefault:   true,
		CommitId:    &commitID,
		CreatedAt:   timestamppb.New(now),
		UpdatedAt:   timestamppb.New(now.Add(time.Hour)),
	}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetDefaultBranch(context.Background(), "default", "sample")
	require.NoError(t, err)
	require.Equal(t, snow.ID(42), got.ID)
	require.Equal(t, "main", got.Name)
	require.True(t, got.IsProtected)
	require.True(t, got.IsDefault)
	require.NotNil(t, got.CommitID)
	require.Equal(t, snow.ID(7), *got.CommitID)
	require.Equal(t, now, got.CreatedAt)
	require.Equal(t, now.Add(time.Hour), got.UpdatedAt)
}

func TestClient_ListBranches_Success(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	fs := &fakeServer{listBranches: []*pb.Branch{
		{Id: snow.ID(1).Base36(), Name: "main", IsDefault: true, CreatedAt: timestamppb.New(now)},
		{Id: snow.ID(2).Base36(), Name: "dev", CreatedAt: timestamppb.New(now)},
	}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.ListBranches(context.Background(), "default", "sample")
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, snow.ID(1), got[0].ID)
	require.Equal(t, "main", got[0].Name)
	require.True(t, got[0].IsDefault)
	require.Equal(t, "dev", got[1].Name)
}

func TestClient_ListBranches_Error(t *testing.T) {
	addr := startTestServer(t, &fakeServer{listBranchesErr: status.Error(codes.NotFound, `project "sample" not found`)})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.ListBranches(context.Background(), "default", "sample")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `project "sample" not found`, domErr.Message)
}

func TestClient_ListBranches_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})

	_, err := c.ListBranches(context.Background(), "default", "sample")
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestClient_GetTreeNodeManifest_Success(t *testing.T) {
	var hash1 serverDomain.Hash
	hash1[0] = 0x01
	var hash2 serverDomain.Hash
	hash2[31] = 0x02
	var chunkHash serverDomain.Hash
	chunkHash[15] = 0xab

	fs := &fakeServer{treeManifest: &pb.TreeManifest{
		Path: "root",
		Files: []*pb.FileNode{{
			Path:        "README.md",
			Mode:        pb.FileMode_FILE_MODE_READ_WRITE,
			SizeBytes:   12,
			ChunkHashes: []string{hash1.String(), hash2.String()},
		}},
		SubTrees: []*pb.TreeManifest{{
			Path: "assets",
			Files: []*pb.FileNode{{
				Path:        "logo.png",
				Mode:        pb.FileMode_FILE_MODE_EXECUTABLE,
				SizeBytes:   99,
				IsBinary:    true,
				ChunkHashes: []string{chunkHash.String()},
			}},
		}},
	}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetTreeNodeManifest(context.Background(), "default", "sample", "main", []string{"src/sedotan"})
	require.NoError(t, err)
	require.Equal(t, "main", fs.lastBranch, "client should send the requested branch")
	require.True(t, fs.lastRecursive, "client should request a recursive manifest")
	require.Equal(t, []string{"src/sedotan"}, fs.lastPaths, "client should send the requested paths")

	require.Equal(t, "root", got.Name)
	require.Len(t, got.FileChildren, 1)
	file := got.FileChildren[0]
	require.Equal(t, "README.md", file.Name)
	require.Equal(t, int(pb.FileMode_FILE_MODE_READ_WRITE), file.Mode)
	require.Equal(t, int64(12), file.SizeBytes)
	require.Len(t, file.Chunks, 2)
	require.Equal(t, hash1, file.Chunks[0].Hash)
	require.Equal(t, hash2, file.Chunks[1].Hash)

	require.Len(t, got.TreeChildren, 1)
	assets := got.TreeChildren[0]
	require.Equal(t, "assets", assets.Name)
	require.Len(t, assets.FileChildren, 1)
	require.Equal(t, "logo.png", assets.FileChildren[0].Name)
	require.Equal(t, int(pb.FileMode_FILE_MODE_EXECUTABLE), assets.FileChildren[0].Mode)
	require.True(t, assets.FileChildren[0].IsBinary)
}

func TestClient_GetTreeNodeManifest_NotFound(t *testing.T) {
	addr := startTestServer(t, &fakeServer{
		treeManifestErr: status.Error(codes.NotFound, `path "missing" not found in branch "main"`),
	})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetTreeNodeManifest(context.Background(), "default", "sample", "main", []string{"missing"})
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `path "missing" not found in branch "main"`, domErr.Message)
}

func TestClient_GetCommitTreeManifest_Success(t *testing.T) {
	fs := &fakeServer{treeManifest: &pb.TreeManifest{Path: "root"}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetCommitTreeManifest(context.Background(), "default", "sample", "abc123", []string{"src"})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "abc123", fs.lastCommitID, "the manifest must be fetched for the requested commit")
	require.Empty(t, fs.lastTreeHash, "no tree hash must be sent for a commit tree")
	require.Empty(t, fs.lastBranch, "no branch must be sent for a commit tree")
	require.True(t, fs.lastRecursive)
	require.Equal(t, []string{"src"}, fs.lastPaths)
}

func TestClient_GetCommitTreeManifest_NotFound(t *testing.T) {
	addr := startTestServer(t, &fakeServer{treeManifestErr: status.Error(codes.NotFound, "commit not found")})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetCommitTreeManifest(context.Background(), "default", "sample", "missing", nil)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestClient_GetTreeNodeManifest_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})

	_, err := c.GetTreeNodeManifest(context.Background(), "default", "sample", "main", []string{"src"})
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestToServerBranch(t *testing.T) {
	require.Nil(t, toServerBranch(nil))

	now := time.Now().UTC().Truncate(time.Microsecond)
	commitID := snow.ID(7).Base36()
	got := toServerBranch(&pb.Branch{
		Id:          snow.ID(42).Base36(),
		Name:        "main",
		IsProtected: true,
		IsDefault:   true,
		CommitId:    &commitID,
		CreatedAt:   timestamppb.New(now),
		UpdatedAt:   timestamppb.New(now.Add(time.Hour)),
	})
	require.Equal(t, snow.ID(42), got.ID)
	require.Equal(t, "main", got.Name)
	require.True(t, got.IsProtected)
	require.True(t, got.IsDefault)
	require.NotNil(t, got.CommitID)
	require.Equal(t, snow.ID(7), *got.CommitID)
	require.Equal(t, now, got.CreatedAt)
	require.Equal(t, now.Add(time.Hour), got.UpdatedAt)
}

func TestToServerBranch_NoCommit(t *testing.T) {
	empty := ""
	got := toServerBranch(&pb.Branch{Id: snow.ID(1).Base36(), Name: "main", CommitId: &empty})
	require.NotNil(t, got)
	require.Nil(t, got.CommitID)
}

func TestToServerTreeNode(t *testing.T) {
	require.Nil(t, toServerTreeNode(nil))

	got := toServerTreeNode(&pb.TreeManifest{
		Path: "root",
		SubTrees: []*pb.TreeManifest{
			{Path: "assets"},
		},
	})
	require.Equal(t, "root", got.Name)
	require.Len(t, got.TreeChildren, 1)
	require.Equal(t, "assets", got.TreeChildren[0].Name)
	require.Empty(t, got.TreeChildren[0].TreeChildren)
	require.Empty(t, got.TreeChildren[0].FileChildren)
}

func TestToServerFile(t *testing.T) {
	require.Nil(t, toServerFile(nil))

	var h serverDomain.Hash
	h[0] = 0xbe

	got := toServerFile(&pb.FileNode{
		Path:        "main.go",
		Mode:        pb.FileMode_FILE_MODE_READ_ONLY,
		SizeBytes:   42,
		ChunkHashes: []string{h.String(), "not-a-valid-hash"},
	})
	require.Equal(t, "main.go", got.Name)
	require.Equal(t, int(pb.FileMode_FILE_MODE_READ_ONLY), got.Mode)
	require.Equal(t, int64(42), got.SizeBytes)
	require.Len(t, got.Chunks, 1)
	require.Equal(t, h, got.Chunks[0].Hash)
	require.Zero(t, got.Chunks[0].SizeBytes)
}

func TestToServerFile_ChunkSizes(t *testing.T) {
	a, b := serverDomain.Hash{0x0a}, serverDomain.Hash{0x0b}

	got := toServerFile(&pb.FileNode{
		Path:        "hero.png",
		SizeBytes:   7,
		ChunkHashes: []string{a.String(), b.String()},
		ChunkSizes:  []int64{4, 3},
	})
	require.Equal(t, []serverDomain.Chunk{{Hash: a, SizeBytes: 4}, {Hash: b, SizeBytes: 3}}, got.Chunks)

	mismatched := toServerFile(&pb.FileNode{
		Path:        "hero.png",
		ChunkHashes: []string{a.String(), b.String()},
		ChunkSizes:  []int64{4},
	})
	require.Equal(t, []serverDomain.Chunk{{Hash: a}, {Hash: b}}, mismatched.Chunks, "a size list that does not line up is ignored")
}

func TestDecodeHash(t *testing.T) {
	var h serverDomain.Hash
	for i := range h {
		h[i] = byte(i)
	}

	got, err := decodeHash(h.String())
	require.NoError(t, err)
	require.Equal(t, h, got)

	_, err = decodeHash("abcd")
	require.Error(t, err)

	_, err = decodeHash(strings.Repeat("z", 64))
	require.Error(t, err)
}
func TestClient_CreateBranch_Success(t *testing.T) {
	fs := &fakeServer{
		createBranch: &pb.Branch{
			Id:       snow.ID(9).Base36(),
			Name:     "feature",
			CommitId: mustBase36Ptr(snow.ID(7)),
		},
	}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.CreateBranch(context.Background(), "default", "sample", "feature", "main", "abc123", "beefcafe")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, snow.ID(9), got.ID)
	require.Equal(t, "feature", got.Name)
	require.NotNil(t, got.CommitID)
	require.Equal(t, snow.ID(7), *got.CommitID)
	require.NotNil(t, fs.createReq)
	require.Equal(t, "feature", fs.createReq.GetName())
	require.Equal(t, "main", fs.createReq.GetFromBranch())
	require.Equal(t, "abc123", fs.createReq.GetFromCommitId())
	require.Equal(t, "beefcafe", fs.createReq.GetFromCommitHash())
	require.Equal(t, "default", fs.createReq.GetContext().GetOrg())
	require.Equal(t, "sample", fs.createReq.GetContext().GetProject())
}

func mustBase36Ptr(id snow.ID) *string {
	s := id.Base36()
	return &s
}

func TestClient_CreateBranch_Conflict(t *testing.T) {
	addr := startTestServer(t, &fakeServer{createBranchErr: status.Error(codes.FailedPrecondition, `branch "feature" already exists`)})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.CreateBranch(context.Background(), "default", "sample", "feature", "main", "abc123", "beefcafe")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Equal(t, `branch "feature" already exists`, domErr.Message)
}

func TestClient_CreateBranch_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})

	_, err := c.CreateBranch(context.Background(), "default", "sample", "feature", "main", "abc123", "beefcafe")
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestClient_DeleteBranch_Success(t *testing.T) {
	fs := &fakeServer{}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	require.NoError(t, c.DeleteBranch(context.Background(), "default", "sample", "feature"))
	require.NotNil(t, fs.lastDeleteBranchReq)
	require.Equal(t, "feature", fs.lastDeleteBranchReq.GetName())
	require.Equal(t, "default", fs.lastDeleteBranchReq.GetContext().GetOrg())
	require.Equal(t, "sample", fs.lastDeleteBranchReq.GetContext().GetProject())
}

func TestClient_DeleteBranch_Error(t *testing.T) {
	addr := startTestServer(t, &fakeServer{deleteBranchErr: status.Error(codes.NotFound, `branch "feature" not found`)})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	err := c.DeleteBranch(context.Background(), "default", "sample", "feature")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `branch "feature" not found`, domErr.Message)
}

func TestClient_DeleteBranch_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})

	err := c.DeleteBranch(context.Background(), "default", "sample", "feature")
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestClient_GetMergeBase_Success(t *testing.T) {
	fs := &fakeServer{mergeBaseResp: &pb.GetMergeBaseResponse{
		TargetBranch:      "main",
		SourceBranch:      "feature",
		TargetCommitId:    snow.ID(1).Base36(),
		SourceCommitId:    snow.ID(2).Base36(),
		MergeBaseCommitId: snow.ID(3).Base36(),
		TargetCommitHash:  "target-hash",
		SourceCommitHash:  "source-hash",
		MergeBaseTree:     &pb.TreeManifest{Path: "root", Files: []*pb.FileNode{{Path: "README.md", Mode: pb.FileMode_FILE_MODE_READ_WRITE, SizeBytes: 12}}},
	}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetMergeBase(context.Background(), "default", "sample", domain.MergeRef{Branch: "main"}, domain.MergeRef{Branch: "feature"})
	require.NoError(t, err)
	require.NotNil(t, fs.lastMergeReq)
	require.Equal(t, "default", fs.lastMergeReq.GetContext().GetOrg())
	require.Equal(t, "sample", fs.lastMergeReq.GetContext().GetProject())
	require.Equal(t, "main", fs.lastMergeReq.GetTargetBranch())
	require.Equal(t, "feature", fs.lastMergeReq.GetSourceBranch())

	require.Equal(t, "main", got.TargetBranch)
	require.Equal(t, "feature", got.SourceBranch)
	require.Equal(t, snow.ID(1).Base36(), got.TargetCommitID)
	require.Equal(t, snow.ID(2).Base36(), got.SourceCommitID)
	require.Equal(t, snow.ID(3).Base36(), got.MergeBaseCommitID)
	require.Equal(t, "target-hash", got.TargetCommitHash)
	require.Equal(t, "source-hash", got.SourceCommitHash)
	require.NotNil(t, got.MergeBaseTree)
	require.Equal(t, "root", got.MergeBaseTree.Name)
	require.Len(t, got.MergeBaseTree.FileChildren, 1)
	require.Equal(t, "README.md", got.MergeBaseTree.FileChildren[0].Name)
}

func TestClient_GetMergeBase_RejectsUnsafeTree(t *testing.T) {
	fs := &fakeServer{mergeBaseResp: &pb.GetMergeBaseResponse{
		TargetBranch:      "main",
		SourceBranch:      "feature",
		MergeBaseCommitId: snow.ID(3).Base36(),
		MergeBaseTree:     &pb.TreeManifest{Path: "root", SubTrees: []*pb.TreeManifest{{Path: ".nipa", Files: []*pb.FileNode{{Path: "config"}}}}},
	}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetMergeBase(context.Background(), "default", "sample", domain.MergeRef{Branch: "main"}, domain.MergeRef{Branch: "feature"})
	require.ErrorContains(t, err, `unsafe path ".nipa"`)
}

func TestClient_GetMergeBase_StreamsOmittedTree(t *testing.T) {
	base := snow.ID(3).Base36()
	fs := &fakeServer{
		mergeBaseResp: &pb.GetMergeBaseResponse{
			TargetBranch:      "main",
			SourceBranch:      "feature",
			MergeBaseCommitId: base,
		},
		treeManifest: &pb.TreeManifest{Path: "root", Files: []*pb.FileNode{{Path: "a.txt", Mode: pb.FileMode_FILE_MODE_READ_WRITE, SizeBytes: 3}}},
	}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetMergeBase(context.Background(), "default", "sample", domain.MergeRef{Branch: "main"}, domain.MergeRef{Branch: "feature"})
	require.NoError(t, err)
	require.True(t, fs.lastMergeReq.GetOmitTree())
	require.Equal(t, base, fs.lastCommitID)
	require.True(t, fs.lastRecursive)
	require.Empty(t, fs.lastPaths)
	require.NotNil(t, got.MergeBaseTree)
	require.Len(t, got.MergeBaseTree.FileChildren, 1)
	require.Equal(t, "a.txt", got.MergeBaseTree.FileChildren[0].Name)
}

func TestClient_GetMergeBase_TreeStreamError(t *testing.T) {
	fs := &fakeServer{
		mergeBaseResp:   &pb.GetMergeBaseResponse{MergeBaseCommitId: snow.ID(3).Base36()},
		treeManifestErr: status.Error(codes.NotFound, "commit not found"),
	}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetMergeBase(context.Background(), "default", "sample", domain.MergeRef{Branch: "main"}, domain.MergeRef{Branch: "feature"})
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestClient_GetMergeBase_NilTree(t *testing.T) {
	fs := &fakeServer{mergeBaseResp: &pb.GetMergeBaseResponse{
		TargetBranch: "main",
		SourceBranch: "feature",
	}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetMergeBase(context.Background(), "default", "sample", domain.MergeRef{Branch: "main"}, domain.MergeRef{Branch: "feature"})
	require.NoError(t, err)
	require.Nil(t, got.MergeBaseTree)
}

func TestClient_GetMergeBase_Error(t *testing.T) {
	addr := startTestServer(t, &fakeServer{mergeBaseErr: status.Error(codes.NotFound, `branch "feature" not found`)})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetMergeBase(context.Background(), "default", "sample", domain.MergeRef{Branch: "main"}, domain.MergeRef{Branch: "feature"})
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `branch "feature" not found`, domErr.Message)
}

func TestClient_GetMergeBase_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})

	_, err := c.GetMergeBase(context.Background(), "default", "sample", domain.MergeRef{Branch: "main"}, domain.MergeRef{Branch: "feature"})
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestClient_GetBranchByName_Success(t *testing.T) {
	commitID := snow.ID(7).Base36()
	fs := &fakeServer{getBranchResp: &pb.Branch{Id: snow.ID(42).Base36(), Name: "develop", CommitId: &commitID}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetBranchByName(context.Background(), "default", "sample", "develop")
	require.NoError(t, err)
	require.NotNil(t, fs.lastGetBranchByName)
	require.Equal(t, "develop", fs.lastGetBranchByName.GetName())
	require.Equal(t, "develop", got.Name)
	require.NotNil(t, got.CommitID)
	require.Equal(t, snow.ID(7), *got.CommitID)
}

func TestClient_GetBranchByName_Error(t *testing.T) {
	addr := startTestServer(t, &fakeServer{getBranchErr: status.Error(codes.NotFound, `branch "missing" not found`)})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetBranchByName(context.Background(), "default", "sample", "missing")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestClient_GetMergeBase_CommitRefs(t *testing.T) {
	fs := &fakeServer{mergeBaseResp: &pb.GetMergeBaseResponse{MergeBaseCommitId: snow.ID(3).Base36()}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetMergeBase(context.Background(), "default", "sample",
		domain.MergeRef{CommitID: snow.ID(1).Base36()}, domain.MergeRef{Branch: "feature"})
	require.NoError(t, err)
	require.Equal(t, snow.ID(1).Base36(), fs.lastMergeReq.GetTargetCommitId())
	require.Empty(t, fs.lastMergeReq.GetTargetBranch())
	require.Empty(t, fs.lastMergeReq.GetSourceCommitId())
	require.Equal(t, "feature", fs.lastMergeReq.GetSourceBranch())
}

func TestClient_MergeFastForward_Success(t *testing.T) {
	commitID := snow.ID(7).Base36()
	fs := &fakeServer{ffResp: &pb.MergeFastForwardResponse{
		Branch:          &pb.Branch{Id: snow.ID(42).Base36(), Name: "main", CommitId: &commitID},
		MovedToCommitId: commitID,
	}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.MergeFastForward(context.Background(), "default", "sample", "main", "feature", "src1")
	require.NoError(t, err)
	require.NotNil(t, fs.lastFFReq)
	require.Equal(t, "default", fs.lastFFReq.GetContext().GetOrg())
	require.Equal(t, "sample", fs.lastFFReq.GetContext().GetProject())
	require.Equal(t, "main", fs.lastFFReq.GetTargetBranch())
	require.Equal(t, "feature", fs.lastFFReq.GetSourceBranch())
	require.Equal(t, "src1", fs.lastFFReq.GetSourceCommitId())

	require.NotNil(t, got)
	require.Equal(t, snow.ID(42), got.ID)
	require.Equal(t, "main", got.Name)
	require.NotNil(t, got.CommitID)
	require.Equal(t, snow.ID(7), *got.CommitID)
}

func TestClient_MergeFastForward_Error(t *testing.T) {
	addr := startTestServer(t, &fakeServer{ffErr: status.Error(codes.FailedPrecondition, "not a fast-forward")})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.MergeFastForward(context.Background(), "default", "sample", "main", "feature", "src1")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Equal(t, "not a fast-forward", domErr.Message)
}

func TestClient_MergeFastForward_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})

	_, err := c.MergeFastForward(context.Background(), "default", "sample", "main", "feature", "src1")
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestClient_GetCommitLog_Success(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	commitID := snow.ID(42)
	parentID := snow.ID(7)
	var hash serverDomain.Hash
	hash[0] = 0xaa
	parentStr := parentID.Base36()
	fs := &fakeServer{commitLog: []*pb.CommitLogEntry{
		{
			CommitId:    commitID.Base36(),
			CommitHash:  hash.String(),
			Parent_1Id:  &parentStr,
			AuthorName:  "Alice",
			AuthorEmail: "alice@example.com",
			Message:     "first commit",
			CreatedAt:   timestamppb.New(now),
			Origin:      "git:default:0123456789abcdef0123456789abcdef01234567",
		},
	}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetCommitLog(context.Background(), "default", "sample", "main", nil, 10)
	require.NoError(t, err)
	require.Len(t, got, 1)
	e := got[0]
	require.Equal(t, commitID, e.ID)
	require.Equal(t, hash, e.Hash)
	require.NotNil(t, e.Parent1ID)
	require.Equal(t, parentID, *e.Parent1ID)
	require.Equal(t, "Alice", e.AuthorName)
	require.Equal(t, "alice@example.com", e.AuthorEmail)
	require.Equal(t, "first commit", e.Message)
	require.Equal(t, "git:default:0123456789abcdef0123456789abcdef01234567", e.Origin)
	require.Equal(t, now, e.CreatedAt)
	require.Equal(t, "main", fs.lastCommitLogReq.GetBranch())
	require.Equal(t, int32(10), fs.lastCommitLogReq.GetLimit())
	require.Nil(t, fs.lastCommitLogReq.StartCommitId)
}

func TestClient_GetCommitLog_WithCursor(t *testing.T) {
	fs := &fakeServer{}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	start := snow.ID(123)
	_, err := c.GetCommitLog(context.Background(), "default", "sample", "dev", &start, 50)
	require.NoError(t, err)
	require.NotNil(t, fs.lastCommitLogReq.GetStartCommitId())
	require.Equal(t, start.Base36(), fs.lastCommitLogReq.GetStartCommitId())
	require.Equal(t, "dev", fs.lastCommitLogReq.GetBranch())
}

func TestClient_GetCommitLog_Error(t *testing.T) {
	addr := startTestServer(t, &fakeServer{commitLogErr: status.Error(codes.NotFound, `branch "nope" not found`)})
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetCommitLog(context.Background(), "default", "sample", "nope", nil, 10)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `branch "nope" not found`, domErr.Message)
}

func TestClient_GetPathCommitLog(t *testing.T) {
	fs := &fakeServer{commitLog: []*pb.CommitLogEntry{{CommitId: snow.ID(5).Base36(), Message: "m"}}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.GetPathCommitLog(context.Background(), "default", "sample", "abc", "src/a.txt", 500)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, snow.ID(5), got[0].ID)
	require.Equal(t, "abc", fs.lastCommitLogReq.GetBranch())
	require.Equal(t, "src/a.txt", fs.lastCommitLogReq.GetPath())
	require.Equal(t, int32(500), fs.lastCommitLogReq.GetLimit())

	fs.commitLogErr = status.Error(codes.NotFound, "nope")
	_, err = c.GetPathCommitLog(context.Background(), "default", "sample", "abc", "x", 1)
	require.Error(t, err)

	_, err = NewClient(NewTransport(), &stubSession{}).GetPathCommitLog(context.Background(), "o", "p", "r", "x", 1)
	require.Error(t, err)
}

func TestClient_GetCommitDirManifest(t *testing.T) {
	fs := &fakeServer{treeManifest: &pb.TreeManifest{Path: "root"}}
	addr := startTestServer(t, fs)
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.GetCommitDirManifest(context.Background(), "default", "sample", "abc", "")
	require.NoError(t, err)
	require.Equal(t, "abc", fs.lastCommitID)
	require.False(t, fs.lastRecursive)
	require.Empty(t, fs.lastPaths)

	_, err = c.GetCommitDirManifest(context.Background(), "default", "sample", "abc", "src/lib")
	require.NoError(t, err)
	require.True(t, fs.lastRecursive)
	require.Equal(t, []string{"src/lib"}, fs.lastPaths)

	fs.treeManifestErr = status.Error(codes.NotFound, "missing")
	_, err = c.GetCommitDirManifest(context.Background(), "default", "sample", "abc", "src")
	require.Error(t, err)

	_, err = NewClient(NewTransport(), &stubSession{}).GetCommitDirManifest(context.Background(), "o", "p", "c", "")
	require.Error(t, err)
}

func TestClient_GetCommitLog_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})

	_, err := c.GetCommitLog(context.Background(), "default", "sample", "main", nil, 10)
	require.Error(t, err)
	require.Equal(t, "not connected to a nipa server", err.Error())
}

func TestClient_BeginLoginSSHKey(t *testing.T) {
	addr := startTestServer(t, &fakeServer{sshNonce: "nonce-1"})
	c := NewClient(NewTransport(), &stubSession{getTokenErr: errors.New("no token stored")})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.BeginLoginSSHKey(context.Background(), addr, "alice@example.com")
	require.NoError(t, err)
	require.Equal(t, "nonce-1", got.Nonce)
	require.Equal(t, 60, got.ExpiresIn)
}

func TestClient_BeginLoginSSHKey_ServerError(t *testing.T) {
	addr := startTestServer(t, &fakeServer{sshBeginErr: status.Error(codes.InvalidArgument, "email must not be empty")})
	c := NewClient(NewTransport(), &stubSession{})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.BeginLoginSSHKey(context.Background(), addr, "")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
}

func TestClient_CompleteLoginSSHKey(t *testing.T) {
	srv := &fakeServer{accessToken: "access", refreshToken: "refresh", expiresIn: 1800}
	addr := startTestServer(t, srv)
	c := NewClient(NewTransport(), &stubSession{getTokenErr: errors.New("no token stored")})
	require.NoError(t, c.Connect(context.Background(), addr))

	got, err := c.CompleteLoginSSHKey(context.Background(), addr, "alice@example.com", "nonce-1", []byte("pub"), []byte("sig"))
	require.NoError(t, err)
	require.Equal(t, &domain.LoginResult{
		AccessToken:  "access",
		RefreshToken: "refresh",
		ExpiresIn:    1800,
		Host:         addr,
	}, got)
	require.Equal(t, "alice@example.com", srv.lastSSHEmail)
	require.Equal(t, "nonce-1", srv.lastSSHNonce)
	require.Equal(t, []byte("pub"), srv.lastSSHPublicKey)
	require.Equal(t, []byte("sig"), srv.lastSSHSignature)
}

func TestClient_CompleteLoginSSHKey_ServerError(t *testing.T) {
	addr := startTestServer(t, &fakeServer{sshCompleteErr: status.Error(codes.InvalidArgument, "invalid email or SSH key")})
	c := NewClient(NewTransport(), &stubSession{})
	require.NoError(t, c.Connect(context.Background(), addr))

	_, err := c.CompleteLoginSSHKey(context.Background(), addr, "alice@example.com", "nonce", []byte("pub"), []byte("sig"))
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
}

func TestClient_SSHLoginMethods_NotConnected(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{})

	_, err := c.BeginLoginSSHKey(context.Background(), "example.com", "alice@example.com")
	require.ErrorContains(t, err, "not connected to a nipa server")

	_, err = c.CompleteLoginSSHKey(context.Background(), "example.com", "alice@example.com", "nonce", []byte("pub"), []byte("sig"))
	require.ErrorContains(t, err, "not connected to a nipa server")
}

func TestClientAddressReportsDialedOrigin(t *testing.T) {
	c := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	require.Empty(t, c.Address())
	require.NoError(t, c.Connect(context.Background(), "https://nipa.example.com"))
	t.Cleanup(func() { _ = c.Close() })
	require.Equal(t, "https://nipa.example.com", c.Address())
}
