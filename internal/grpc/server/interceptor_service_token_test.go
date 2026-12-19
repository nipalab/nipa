package server

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
	"github.com/nipalab/nipa/internal/ratelimit"
	"github.com/nipalab/nipa/internal/snow"
)

const testServiceToken = domain.ServiceTokenPrefix + "secret"

type authCall struct {
	token, org, project, scope string
}

type fakeServiceTokens struct {
	claims *domain.Claims
	err    error
	calls  []authCall
}

func (f *fakeServiceTokens) Authenticate(_ context.Context, plaintext, orgSlug, projectSlug, scope string) (*domain.Claims, error) {
	f.calls = append(f.calls, authCall{plaintext, orgSlug, projectSlug, scope})
	if f.err != nil {
		return nil, f.err
	}
	return f.claims, nil
}

func tokenClaims() *domain.Claims {
	return &domain.Claims{UserID: snow.ID(7), ServiceTokenID: snow.ID(99)}
}

func stInterceptor(st *fakeServiceTokens, jwt *mockTokenValidator) *Interceptor {
	return NewInterceptor(jwt).WithServiceTokens(st)
}

func callServiceTokenUnary(t *testing.T, i *Interceptor, method string, req any) (*domain.Claims, error) {
	t.Helper()
	var got *domain.Claims
	_, err := i.JWTUnary()(bearerCtx(testServiceToken), req, &grpc.UnaryServerInfo{FullMethod: nipaSvc + method}, func(ctx context.Context, _ any) (any, error) {
		claims, ok := domain.ClaimFromContext(ctx)
		require.True(t, ok)
		got = &claims
		return "ok", nil
	})
	return got, err
}

func TestServiceTokenUnaryAllowedRPC(t *testing.T) {
	st := &fakeServiceTokens{claims: tokenClaims()}
	jwt := &mockTokenValidator{err: errors.New("must not be called")}
	claims, err := callServiceTokenUnary(t, stInterceptor(st, jwt), "GetDefaultBranch", &pb.GetDefaultBranchRequest{Context: pctx("acme", "game")})
	require.NoError(t, err)
	require.Equal(t, snow.ID(99), claims.ServiceTokenID)
	require.Equal(t, snow.ID(7), claims.UserID)
	require.Equal(t, []authCall{{testServiceToken, "acme", "game", domain.ServiceTokenScopeContentsRead}}, st.calls)
}

func TestServiceTokenAllowlistIsReadOnly(t *testing.T) {
	for method, rpc := range serviceTokenRPCs {
		require.Equal(t, domain.ServiceTokenScopeContentsRead, rpc.scope, method)
		require.Contains(t, methodClass, method)
		require.Equal(t, "read", string(classOf(method)), "%s must be a read RPC", method)
	}
}

func TestServiceTokenUnaryErrors(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		code    codes.Code
		message string
	}{
		{"wrong scope", domain.NewErrorForbidden(`service token lacks the "contents:read" scope`), codes.PermissionDenied, "contents:read"},
		{"wrong project", domain.NewErrorForbidden("service token is not valid for this project"), codes.PermissionDenied, "not valid for this project"},
		{"revoked or expired", domain.NewErrorUnauthorized("unauthorized access, token not valid"), codes.Unauthenticated, "revoked or expired"},
		{"server error", domain.NewErrorDatabase("boom"), codes.Internal, "internal server error"},
		{"plain error", errors.New("boom"), codes.Internal, "internal server error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := &fakeServiceTokens{err: tt.err}
			_, err := callServiceTokenUnary(t, stInterceptor(st, nil), "GetCommitLog", &pb.GetCommitLogRequest{Context: pctx("acme", "game")})
			require.Equal(t, tt.code, status.Code(err))
			require.Contains(t, status.Convert(err).Message(), tt.message)
		})
	}
}

func TestServiceTokenUnaryRefusesNonAllowlistedRPC(t *testing.T) {
	for _, method := range []string{"Push", "CreateTag", "CreateBranch", "LockFile", "GetChunkUploadUrls", "ReportCorruptChunks", "ListMyProjects"} {
		t.Run(method, func(t *testing.T) {
			st := &fakeServiceTokens{claims: tokenClaims()}
			jwt := &mockTokenValidator{err: errors.New("must not be called")}
			_, err := callServiceTokenUnary(t, stInterceptor(st, jwt), method, &pb.CreateTagRequest{Context: pctx("acme", "game")})
			require.Equal(t, codes.PermissionDenied, status.Code(err))
			require.Contains(t, status.Convert(err).Message(), "service tokens are read-only and cannot call "+method)
			require.Empty(t, st.calls)
		})
	}
}

func TestServiceTokenUnaryRequiresProject(t *testing.T) {
	for name, req := range map[string]any{
		"no request":      nil,
		"no context":      &pb.GetDefaultBranchRequest{},
		"empty project":   &pb.GetDefaultBranchRequest{Context: pctx("acme", "")},
		"not project req": &pb.GetServerVersionRequest{},
	} {
		t.Run(name, func(t *testing.T) {
			st := &fakeServiceTokens{claims: tokenClaims()}
			_, err := callServiceTokenUnary(t, stInterceptor(st, nil), "GetDefaultBranch", req)
			require.Equal(t, codes.PermissionDenied, status.Code(err))
			require.Contains(t, status.Convert(err).Message(), "names no project")
			require.Empty(t, st.calls)
		})
	}
}

func TestServiceTokenJWTUnchanged(t *testing.T) {
	st := &fakeServiceTokens{err: errors.New("must not be called")}
	jwt := &mockTokenValidator{claims: &domain.Claims{UserID: snow.ID(5)}}
	var got domain.Claims
	_, err := stInterceptor(st, jwt).JWTUnary()(bearerCtx("header.payload.sig"), &pb.PushRequest{}, &grpc.UnaryServerInfo{FullMethod: nipaSvc + "Push"}, func(ctx context.Context, _ any) (any, error) {
		got, _ = domain.ClaimFromContext(ctx)
		return "ok", nil
	})
	require.NoError(t, err)
	require.Equal(t, snow.ID(5), got.UserID)
	require.Empty(t, st.calls)
}

func TestServiceTokenWithoutAuthenticatorFallsBackToJWT(t *testing.T) {
	jwt := &mockTokenValidator{err: domain.NewErrorUnauthorized("bad")}
	_, err := NewInterceptor(jwt).JWTUnary()(bearerCtx(testServiceToken), &pb.GetDefaultBranchRequest{Context: pctx("acme", "game")}, &grpc.UnaryServerInfo{FullMethod: nipaSvc + "GetDefaultBranch"}, okHandler)
	require.Equal(t, codes.Unauthenticated, status.Code(err))
}

type streamRecv struct {
	recvStream
	ctx   context.Context
	recvs int
}

func (s *streamRecv) Context() context.Context { return s.ctx }

func (s *streamRecv) RecvMsg(m any) error {
	s.recvs++
	return s.recvStream.RecvMsg(m)
}

func treeStream(token string, req proto.Message) *streamRecv {
	s := &streamRecv{ctx: bearerCtx(token)}
	if req != nil {
		s.msgs = []proto.Message{req}
	}
	return s
}

var treeStreamInfo = &grpc.StreamServerInfo{FullMethod: nipaSvc + "StreamTreeManifest", IsServerStream: true}

func TestServiceTokenStreamAuthenticatesBeforeHandler(t *testing.T) {
	st := &fakeServiceTokens{claims: tokenClaims()}
	ss := treeStream(testServiceToken, &pb.GetTreeManifestRequest{Context: pctx("acme", "game"), Branch: "main", Recursive: true})
	handled := false
	err := stInterceptor(st, nil).JWTStream()(nil, ss, treeStreamInfo, func(_ any, stream grpc.ServerStream) error {
		handled = true
		require.Len(t, st.calls, 1, "authenticated before the handler runs")
		claims, ok := domain.ClaimFromContext(stream.Context())
		require.True(t, ok)
		require.Equal(t, snow.ID(99), claims.ServiceTokenID)
		req := new(pb.GetTreeManifestRequest)
		req.Path = "stale"
		require.NoError(t, stream.RecvMsg(req))
		require.Equal(t, "main", req.GetBranch())
		require.Equal(t, "acme", req.GetContext().GetOrg())
		require.Empty(t, req.GetPath(), "the buffered request replaces the destination")
		require.ErrorIs(t, stream.RecvMsg(new(pb.GetTreeManifestRequest)), io.EOF, "later reads go to the real stream")
		return nil
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, []authCall{{testServiceToken, "acme", "game", domain.ServiceTokenScopeContentsRead}}, st.calls)
}

func TestServiceTokenStreamRejectsBeforeHandler(t *testing.T) {
	never := func(any, grpc.ServerStream) error {
		t.Fatal("handler must not run")
		return nil
	}
	t.Run("wrong project", func(t *testing.T) {
		st := &fakeServiceTokens{err: domain.NewErrorForbidden("service token is not valid for this project")}
		err := stInterceptor(st, nil).JWTStream()(nil, treeStream(testServiceToken, &pb.GetTreeManifestRequest{Context: pctx("acme", "other")}), treeStreamInfo, never)
		require.Equal(t, codes.PermissionDenied, status.Code(err))
	})
	t.Run("revoked", func(t *testing.T) {
		st := &fakeServiceTokens{err: domain.NewErrorUnauthorized("x")}
		err := stInterceptor(st, nil).JWTStream()(nil, treeStream(testServiceToken, &pb.GetTreeManifestRequest{Context: pctx("acme", "game")}), treeStreamInfo, never)
		require.Equal(t, codes.Unauthenticated, status.Code(err))
	})
	t.Run("no request", func(t *testing.T) {
		st := &fakeServiceTokens{claims: tokenClaims()}
		err := stInterceptor(st, nil).JWTStream()(nil, treeStream(testServiceToken, nil), treeStreamInfo, never)
		require.Equal(t, codes.InvalidArgument, status.Code(err))
		require.Empty(t, st.calls)
	})
	t.Run("receive error", func(t *testing.T) {
		st := &fakeServiceTokens{claims: tokenClaims()}
		ss := treeStream(testServiceToken, nil)
		ss.err = status.Error(codes.Canceled, "gone")
		err := stInterceptor(st, nil).JWTStream()(nil, ss, treeStreamInfo, never)
		require.Equal(t, codes.Canceled, status.Code(err))
	})
	for _, info := range []*grpc.StreamServerInfo{
		{FullMethod: nipaSvc + "PushStream", IsClientStream: true},
		{FullMethod: nipaSvc + "ImportStream", IsClientStream: true, IsServerStream: true},
		{FullMethod: nipaSvc + "StreamMergeRequestDiff", IsServerStream: true},
		{FullMethod: nipaSvc + "GetDefaultBranch", IsServerStream: true},
		{FullMethod: nipaSvc + "StreamTreeManifest", IsClientStream: true, IsServerStream: true},
	} {
		t.Run(info.FullMethod, func(t *testing.T) {
			st := &fakeServiceTokens{claims: tokenClaims()}
			ss := treeStream(testServiceToken, &pb.GetTreeManifestRequest{Context: pctx("acme", "game")})
			err := stInterceptor(st, nil).JWTStream()(nil, ss, info, never)
			require.Equal(t, codes.PermissionDenied, status.Code(err))
			require.Zero(t, ss.recvs, "nothing is read from a refused stream")
			require.Empty(t, st.calls)
		})
	}
}

func TestServiceTokenStreamJWTUnchanged(t *testing.T) {
	st := &fakeServiceTokens{err: errors.New("must not be called")}
	jwt := &mockTokenValidator{claims: &domain.Claims{UserID: snow.ID(5)}}
	ss := treeStream("header.payload.sig", &pb.GetTreeManifestRequest{Context: pctx("acme", "game")})
	err := stInterceptor(st, jwt).JWTStream()(nil, ss, treeStreamInfo, func(_ any, stream grpc.ServerStream) error {
		claims, _ := domain.ClaimFromContext(stream.Context())
		require.Equal(t, snow.ID(5), claims.UserID)
		require.Zero(t, ss.recvs, "a JWT stream is not pre-read")
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, st.calls)
}

func TestPrereadStreamRejectsOtherMessageType(t *testing.T) {
	s := &prereadStream{first: &pb.GetTreeManifestRequest{}}
	require.Equal(t, codes.Internal, status.Code(s.RecvMsg(&pb.GetCommitLogRequest{})))
	require.Equal(t, codes.Internal, status.Code(s.RecvMsg("not a proto")))
}

func TestRateLimiterServiceTokenBucket(t *testing.T) {
	rl := NewRateLimiter(newTestLimiter(ratelimit.ScopeAPIUser, 1), nil)
	info := &grpc.UnaryServerInfo{FullMethod: nipaSvc + "GetDefaultBranch"}
	user := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: snow.ID(42)})
	token := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: snow.ID(42), ServiceTokenID: snow.ID(1)})

	_, err := rl.Unary()(user, nil, info, okHandler)
	require.NoError(t, err)
	_, err = rl.Unary()(token, nil, info, okHandler)
	require.NoError(t, err, "the token has its own bucket, not its creator's")
	_, err = rl.Unary()(token, nil, info, okHandler)
	require.Equal(t, codes.ResourceExhausted, status.Code(err))
}
