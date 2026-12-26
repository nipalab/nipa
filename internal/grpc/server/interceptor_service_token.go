package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
)

type serviceTokenAuthenticator interface {
	Authenticate(ctx context.Context, plaintext, orgSlug, projectSlug, scope string) (*domain.Claims, error)
}

// serviceTokenRPC describes an RPC a service token may call: the scope
// it needs and, for a server-streaming RPC, how to allocate its single request
// message so the interceptor can read it before the handler runs.
type serviceTokenRPC struct {
	scope      string
	newRequest func() proto.Message
}

// serviceTokenRPCs is the gRPC allowlist for service tokens: the
// read-only content calls `nipa clone`, `update`, `switch` (branch or tag),
// `log`, `diff`, `branch`/`tag` listing make (`status` is local).
// Every request names its project in a ProjectContext, which must resolve to
// the token's project or to a project of its organization. Any other RPC (pushes, branch/tag writes, locks, merge
// requests, ...) is refused with PermissionDenied.
var serviceTokenRPCs = map[string]serviceTokenRPC{
	nipaSvc + "GetDefaultBranch":     {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetBranchByName":      {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetBranch":            {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetListBranch":        {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "ListTags":             {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetTagByName":         {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetTreeManifest":      {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetCommitLog":         {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetCommit":            {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "WalkCommits":          {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetMergeBase":         {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "GetChunkDownloadUrls": {scope: domain.ServiceTokenScopeContentsRead},
	nipaSvc + "StreamTreeManifest": {
		scope:      domain.ServiceTokenScopeContentsRead,
		newRequest: func() proto.Message { return new(pb.GetTreeManifestRequest) },
	},
}

func (i *Interceptor) isServiceToken(token string) bool {
	return i.serviceTokens != nil && strings.HasPrefix(token, domain.ServiceTokenPrefix)
}

// serviceTokenClaims authenticates a service token for one request of method:
// the method must be allowlisted and the request's ProjectContext must name
// a project the token covers.
func (i *Interceptor) serviceTokenClaims(ctx context.Context, method, token string, req any) (*domain.Claims, error) {
	rpc, ok := serviceTokenRPCs[method]
	if !ok {
		return nil, serviceTokenNotAllowed(method)
	}
	scoped, ok := req.(projectContextRequest)
	if !ok {
		return nil, status.Error(codes.PermissionDenied, "service token request names no project")
	}
	org, project := scoped.GetContext().GetOrg(), scoped.GetContext().GetProject()
	if org == "" || project == "" {
		return nil, status.Error(codes.PermissionDenied, "service token request names no project")
	}
	claims, err := i.serviceTokens.Authenticate(ctx, token, org, project, rpc.scope)
	if err != nil {
		return nil, serviceTokenError(err)
	}
	return claims, nil
}

// serviceTokenStream authenticates a service token on a server-streaming RPC.
// The request message only arrives on the stream, so the interceptor reads it
// itself, authenticates against its ProjectContext and only then calls the
// handler (and the interceptors chained after this one) with the claims in
// the context; the handler's own RecvMsg gets the buffered message back.
// Nothing downstream runs before authentication succeeds.
func (i *Interceptor) serviceTokenStream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, md metadata.MD, token string, handler grpc.StreamHandler) error {
	rpc, ok := serviceTokenRPCs[info.FullMethod]
	if !ok || rpc.newRequest == nil || info.IsClientStream {
		return serviceTokenNotAllowed(info.FullMethod)
	}
	req := rpc.newRequest()
	if err := ss.RecvMsg(req); err != nil {
		if errors.Is(err, io.EOF) {
			return status.Error(codes.InvalidArgument, "missing request message")
		}
		return err
	}
	claims, err := i.serviceTokenClaims(ss.Context(), info.FullMethod, token, req)
	if err != nil {
		return err
	}
	ctx := domain.ContextWithClaim(ss.Context(), *claims)
	ctx = domain.ContextWithRequestMeta(ctx, requestMeta(ctx, md, i.proxies))
	return handler(srv, &prereadStream{ServerStream: ss, ctx: ctx, first: req})
}

func serviceTokenNotAllowed(method string) error {
	name := method[strings.LastIndex(method, "/")+1:]
	return status.Errorf(codes.PermissionDenied, "service tokens are read-only and cannot call %s; sign in as a user for this operation", name)
}

// serviceTokenError maps ServiceToken.Authenticate errors: 403 (wrong project,
// missing scope, creator no longer admin) to PermissionDenied, other client
// errors (unknown, revoked or expired token) to Unauthenticated and server
// errors to Internal.
func serviceTokenError(err error) error {
	var domErr *domain.Error
	if !errors.As(err, &domErr) || domErr.Code >= http.StatusInternalServerError {
		slog.Error("service token authentication failed", "error", err)
		return status.Error(codes.Internal, "internal server error")
	}
	if domErr.Code == http.StatusForbidden {
		return status.Error(codes.PermissionDenied, domErr.Message)
	}
	return status.Error(codes.Unauthenticated, "invalid service token (unknown, revoked or expired)")
}

// prereadStream hands the request message the interceptor already read to the
// handler's first RecvMsg and serves the authenticated context.
type prereadStream struct {
	grpc.ServerStream
	ctx      context.Context
	first    proto.Message
	consumed bool
}

func (s *prereadStream) Context() context.Context {
	return s.ctx
}

func (s *prereadStream) RecvMsg(m any) error {
	if s.consumed {
		return s.ServerStream.RecvMsg(m)
	}
	dst, ok := m.(proto.Message)
	if !ok || dst.ProtoReflect().Descriptor() != s.first.ProtoReflect().Descriptor() {
		return status.Error(codes.Internal, "unexpected request message type")
	}
	s.consumed = true
	proto.Reset(dst)
	proto.Merge(dst, s.first)
	return nil
}
