package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/grpc/pb"
)

type fakeProxyConn struct {
	host     string
	connects int
	client   pb.NipaServiceClient
	err      error
	closed   bool
}

func (f *fakeProxyConn) Connect(_ context.Context, host string) error {
	f.connects++
	f.host = host
	return f.err
}

func (f *fakeProxyConn) ServiceClient() (pb.NipaServiceClient, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.client, nil
}

func (f *fakeProxyConn) Close() error {
	f.closed = true
	return nil
}

// fakeService embeds the full server client and implements only the proxied
// methods the tests exercise; any other call would panic, which is fine.
type fakeService struct {
	pb.NipaServiceClient

	listBranches func(ctx context.Context, req *pb.GetListBranchRequest) (*pb.GetListBranchResponse, error)
	treeManifest func(ctx context.Context, req *pb.GetTreeManifestRequest) (*pb.GetTreeManifestResponse, error)
	createBranch func(ctx context.Context, req *pb.CreateBranchRequest) (*pb.CreateBranchResponse, error)
	mergeBase    func(ctx context.Context, req *pb.GetMergeBaseRequest) (*pb.GetMergeBaseResponse, error)
	createMR     func(ctx context.Context, req *pb.CreateMergeRequestRequest) (*pb.CreateMergeRequestResponse, error)
	getMR        func(ctx context.Context, req *pb.GetMergeRequestRequest) (*pb.GetMergeRequestResponse, error)
	checkMR      func(ctx context.Context, req *pb.CheckMergeRequestRequest) (*pb.CheckMergeRequestResponse, error)
	reopenMR     func(ctx context.Context, req *pb.ReopenMergeRequestRequest) (*pb.ReopenMergeRequestResponse, error)
	submitReview func(ctx context.Context, req *pb.SubmitMergeRequestReviewRequest) (*pb.SubmitMergeRequestReviewResponse, error)
	lockFile     func(ctx context.Context, req *pb.LockFileRequest) (*pb.LockFileResponse, error)
	unlockFile   func(ctx context.Context, req *pb.UnlockFileRequest) (*pb.UnlockFileResponse, error)
}

func (f *fakeService) GetListBranch(ctx context.Context, req *pb.GetListBranchRequest, _ ...grpc.CallOption) (*pb.GetListBranchResponse, error) {
	if f.listBranches != nil {
		return f.listBranches(ctx, req)
	}
	return &pb.GetListBranchResponse{}, nil
}

func (f *fakeService) GetTreeManifest(ctx context.Context, req *pb.GetTreeManifestRequest, _ ...grpc.CallOption) (*pb.GetTreeManifestResponse, error) {
	if f.treeManifest != nil {
		return f.treeManifest(ctx, req)
	}
	return &pb.GetTreeManifestResponse{}, nil
}

func (f *fakeService) CreateBranch(ctx context.Context, req *pb.CreateBranchRequest, _ ...grpc.CallOption) (*pb.CreateBranchResponse, error) {
	if f.createBranch != nil {
		return f.createBranch(ctx, req)
	}
	return &pb.CreateBranchResponse{}, nil
}

func (f *fakeService) GetMergeBase(ctx context.Context, req *pb.GetMergeBaseRequest, _ ...grpc.CallOption) (*pb.GetMergeBaseResponse, error) {
	if f.mergeBase != nil {
		return f.mergeBase(ctx, req)
	}
	return &pb.GetMergeBaseResponse{}, nil
}

func (f *fakeService) CreateMergeRequest(ctx context.Context, req *pb.CreateMergeRequestRequest, _ ...grpc.CallOption) (*pb.CreateMergeRequestResponse, error) {
	if f.createMR != nil {
		return f.createMR(ctx, req)
	}
	return &pb.CreateMergeRequestResponse{}, nil
}

func (f *fakeService) GetMergeRequest(ctx context.Context, req *pb.GetMergeRequestRequest, _ ...grpc.CallOption) (*pb.GetMergeRequestResponse, error) {
	if f.getMR != nil {
		return f.getMR(ctx, req)
	}
	return &pb.GetMergeRequestResponse{}, nil
}

func (f *fakeService) CheckMergeRequest(ctx context.Context, req *pb.CheckMergeRequestRequest, _ ...grpc.CallOption) (*pb.CheckMergeRequestResponse, error) {
	if f.checkMR != nil {
		return f.checkMR(ctx, req)
	}
	return &pb.CheckMergeRequestResponse{}, nil
}

func (f *fakeService) ReopenMergeRequest(ctx context.Context, req *pb.ReopenMergeRequestRequest, _ ...grpc.CallOption) (*pb.ReopenMergeRequestResponse, error) {
	if f.reopenMR != nil {
		return f.reopenMR(ctx, req)
	}
	return &pb.ReopenMergeRequestResponse{}, nil
}

func (f *fakeService) SubmitMergeRequestReview(ctx context.Context, req *pb.SubmitMergeRequestReviewRequest, _ ...grpc.CallOption) (*pb.SubmitMergeRequestReviewResponse, error) {
	if f.submitReview != nil {
		return f.submitReview(ctx, req)
	}
	return &pb.SubmitMergeRequestReviewResponse{}, nil
}

func (f *fakeService) LockFile(ctx context.Context, req *pb.LockFileRequest, _ ...grpc.CallOption) (*pb.LockFileResponse, error) {
	if f.lockFile != nil {
		return f.lockFile(ctx, req)
	}
	return &pb.LockFileResponse{}, nil
}

// emptyService implements every proxied server method with an empty response,
// for exercising handler plumbing.
type emptyService struct {
	pb.NipaServiceClient
}

func (emptyService) GetListBranch(context.Context, *pb.GetListBranchRequest, ...grpc.CallOption) (*pb.GetListBranchResponse, error) {
	return &pb.GetListBranchResponse{}, nil
}

func (emptyService) CreateBranch(context.Context, *pb.CreateBranchRequest, ...grpc.CallOption) (*pb.CreateBranchResponse, error) {
	return &pb.CreateBranchResponse{}, nil
}

func (emptyService) DeleteBranch(context.Context, *pb.DeleteBranchRequest, ...grpc.CallOption) (*pb.DeleteBranchResponse, error) {
	return &pb.DeleteBranchResponse{}, nil
}

func (emptyService) SetMergeRequestAssignees(context.Context, *pb.SetMergeRequestAssigneesRequest, ...grpc.CallOption) (*pb.SetMergeRequestAssigneesResponse, error) {
	return &pb.SetMergeRequestAssigneesResponse{}, nil
}

func (emptyService) RequestMergeRequestReview(context.Context, *pb.RequestMergeRequestReviewRequest, ...grpc.CallOption) (*pb.RequestMergeRequestReviewResponse, error) {
	return &pb.RequestMergeRequestReviewResponse{}, nil
}

func (emptyService) UpdateMergeRequest(context.Context, *pb.UpdateMergeRequestRequest, ...grpc.CallOption) (*pb.UpdateMergeRequestResponse, error) {
	return &pb.UpdateMergeRequestResponse{}, nil
}

func (emptyService) ListMergeRequestCommits(context.Context, *pb.ListMergeRequestCommitsRequest, ...grpc.CallOption) (*pb.ListMergeRequestCommitsResponse, error) {
	return &pb.ListMergeRequestCommitsResponse{}, nil
}

func (emptyService) ListMergeRequestChecks(context.Context, *pb.ListMergeRequestChecksRequest, ...grpc.CallOption) (*pb.ListMergeRequestChecksResponse, error) {
	return &pb.ListMergeRequestChecksResponse{}, nil
}

func (emptyService) ListMergeRequestTimeline(context.Context, *pb.ListMergeRequestTimelineRequest, ...grpc.CallOption) (*pb.ListMergeRequestTimelineResponse, error) {
	return &pb.ListMergeRequestTimelineResponse{}, nil
}

func (emptyService) AddMergeRequestComment(context.Context, *pb.AddMergeRequestCommentRequest, ...grpc.CallOption) (*pb.AddMergeRequestCommentResponse, error) {
	return &pb.AddMergeRequestCommentResponse{}, nil
}

func (emptyService) ReplyMergeRequestThread(context.Context, *pb.ReplyMergeRequestThreadRequest, ...grpc.CallOption) (*pb.ReplyMergeRequestThreadResponse, error) {
	return &pb.ReplyMergeRequestThreadResponse{}, nil
}

func (emptyService) ResolveMergeRequestThread(context.Context, *pb.ResolveMergeRequestThreadRequest, ...grpc.CallOption) (*pb.ResolveMergeRequestThreadResponse, error) {
	return &pb.ResolveMergeRequestThreadResponse{}, nil
}

func (emptyService) ListProjectMembers(context.Context, *pb.ListProjectMembersRequest, ...grpc.CallOption) (*pb.ListProjectMembersResponse, error) {
	return &pb.ListProjectMembersResponse{}, nil
}

func (emptyService) ResolveIssues(context.Context, *pb.ResolveIssuesRequest, ...grpc.CallOption) (*pb.ResolveIssuesResponse, error) {
	return &pb.ResolveIssuesResponse{}, nil
}

func (emptyService) SearchIssues(context.Context, *pb.SearchIssuesRequest, ...grpc.CallOption) (*pb.SearchIssuesResponse, error) {
	return &pb.SearchIssuesResponse{}, nil
}

func (emptyService) ListTags(context.Context, *pb.ListTagsRequest, ...grpc.CallOption) (*pb.ListTagsResponse, error) {
	return &pb.ListTagsResponse{}, nil
}

func (emptyService) CreateTag(context.Context, *pb.CreateTagRequest, ...grpc.CallOption) (*pb.CreateTagResponse, error) {
	return &pb.CreateTagResponse{}, nil
}

func (emptyService) DeleteTag(context.Context, *pb.DeleteTagRequest, ...grpc.CallOption) (*pb.DeleteTagResponse, error) {
	return &pb.DeleteTagResponse{}, nil
}

func (emptyService) GetTreeManifest(context.Context, *pb.GetTreeManifestRequest, ...grpc.CallOption) (*pb.GetTreeManifestResponse, error) {
	return &pb.GetTreeManifestResponse{}, nil
}

func (emptyService) GetCommitLog(context.Context, *pb.GetCommitLogRequest, ...grpc.CallOption) (*pb.GetCommitLogResponse, error) {
	return &pb.GetCommitLogResponse{}, nil
}

func (emptyService) GetCommit(context.Context, *pb.GetCommitRequest, ...grpc.CallOption) (*pb.GetCommitResponse, error) {
	return &pb.GetCommitResponse{}, nil
}

func (emptyService) WalkCommits(context.Context, *pb.WalkCommitsRequest, ...grpc.CallOption) (*pb.WalkCommitsResponse, error) {
	return &pb.WalkCommitsResponse{}, nil
}

func (emptyService) GetMergeBase(context.Context, *pb.GetMergeBaseRequest, ...grpc.CallOption) (*pb.GetMergeBaseResponse, error) {
	return &pb.GetMergeBaseResponse{}, nil
}

func (emptyService) ListMergeRequests(context.Context, *pb.ListMergeRequestsRequest, ...grpc.CallOption) (*pb.ListMergeRequestsResponse, error) {
	return &pb.ListMergeRequestsResponse{}, nil
}

func (emptyService) CreateMergeRequest(context.Context, *pb.CreateMergeRequestRequest, ...grpc.CallOption) (*pb.CreateMergeRequestResponse, error) {
	return &pb.CreateMergeRequestResponse{}, nil
}

func (emptyService) MergeMergeRequest(context.Context, *pb.MergeMergeRequestRequest, ...grpc.CallOption) (*pb.MergeMergeRequestResponse, error) {
	return &pb.MergeMergeRequestResponse{}, nil
}

func (emptyService) CloseMergeRequest(context.Context, *pb.CloseMergeRequestRequest, ...grpc.CallOption) (*pb.CloseMergeRequestResponse, error) {
	return &pb.CloseMergeRequestResponse{}, nil
}

func (emptyService) ListMergeRequestReviews(context.Context, *pb.ListMergeRequestReviewsRequest, ...grpc.CallOption) (*pb.ListMergeRequestReviewsResponse, error) {
	return &pb.ListMergeRequestReviewsResponse{}, nil
}

func (emptyService) GetMergeRequestReviewState(context.Context, *pb.GetMergeRequestReviewStateRequest, ...grpc.CallOption) (*pb.GetMergeRequestReviewStateResponse, error) {
	return &pb.GetMergeRequestReviewStateResponse{}, nil
}

func (emptyService) ListMergeRequestThreads(context.Context, *pb.ListMergeRequestThreadsRequest, ...grpc.CallOption) (*pb.ListMergeRequestThreadsResponse, error) {
	return &pb.ListMergeRequestThreadsResponse{}, nil
}

func (emptyService) GetMergeRequest(context.Context, *pb.GetMergeRequestRequest, ...grpc.CallOption) (*pb.GetMergeRequestResponse, error) {
	return &pb.GetMergeRequestResponse{}, nil
}

func (emptyService) CheckMergeRequest(context.Context, *pb.CheckMergeRequestRequest, ...grpc.CallOption) (*pb.CheckMergeRequestResponse, error) {
	return &pb.CheckMergeRequestResponse{}, nil
}

func (emptyService) ReopenMergeRequest(context.Context, *pb.ReopenMergeRequestRequest, ...grpc.CallOption) (*pb.ReopenMergeRequestResponse, error) {
	return &pb.ReopenMergeRequestResponse{}, nil
}

func (emptyService) SubmitMergeRequestReview(context.Context, *pb.SubmitMergeRequestReviewRequest, ...grpc.CallOption) (*pb.SubmitMergeRequestReviewResponse, error) {
	return &pb.SubmitMergeRequestReviewResponse{}, nil
}

func (emptyService) LockFile(context.Context, *pb.LockFileRequest, ...grpc.CallOption) (*pb.LockFileResponse, error) {
	return &pb.LockFileResponse{}, nil
}

func (emptyService) UnlockFile(context.Context, *pb.UnlockFileRequest, ...grpc.CallOption) (*pb.UnlockFileResponse, error) {
	return &pb.UnlockFileResponse{}, nil
}

func (emptyService) RequestFileLockRelease(context.Context, *pb.RequestFileLockReleaseRequest, ...grpc.CallOption) (*pb.RequestFileLockReleaseResponse, error) {
	return &pb.RequestFileLockReleaseResponse{}, nil
}

func (emptyService) ListFileLocks(context.Context, *pb.ListFileLocksRequest, ...grpc.CallOption) (*pb.ListFileLocksResponse, error) {
	return &pb.ListFileLocksResponse{}, nil
}

// proxyCalls exercises every proxy handler with a nil wrapped request.
func proxyCalls(srv *Server, ctx context.Context, root string) []struct {
	name string
	call func() error
} {
	return []struct {
		name string
		call func() error
	}{
		{"BranchList", func() error {
			_, err := srv.ProxyBranchList(ctx, &daemonpb.ProxyBranchListRequest{Root: root})
			return err
		}},
		{"BranchCreate", func() error {
			_, err := srv.ProxyBranchCreate(ctx, &daemonpb.ProxyBranchCreateRequest{Root: root})
			return err
		}},
		{"BranchDelete", func() error {
			_, err := srv.ProxyBranchDelete(ctx, &daemonpb.ProxyBranchDeleteRequest{Root: root})
			return err
		}},
		{"ProjectMembers", func() error {
			_, err := srv.ProxyProjectMembers(ctx, &daemonpb.ProxyProjectMembersRequest{Root: root})
			return err
		}},
		{"ResolveIssues", func() error {
			_, err := srv.ProxyResolveIssues(ctx, &daemonpb.ProxyResolveIssuesRequest{Root: root})
			return err
		}},
		{"SearchIssues", func() error {
			_, err := srv.ProxySearchIssues(ctx, &daemonpb.ProxySearchIssuesRequest{Root: root})
			return err
		}},
		{"TagList", func() error {
			_, err := srv.ProxyTagList(ctx, &daemonpb.ProxyTagListRequest{Root: root})
			return err
		}},
		{"TagCreate", func() error {
			_, err := srv.ProxyTagCreate(ctx, &daemonpb.ProxyTagCreateRequest{Root: root})
			return err
		}},
		{"TagDelete", func() error {
			_, err := srv.ProxyTagDelete(ctx, &daemonpb.ProxyTagDeleteRequest{Root: root})
			return err
		}},
		{"TreeManifest", func() error {
			_, err := srv.ProxyTreeManifest(ctx, &daemonpb.ProxyTreeManifestRequest{Root: root})
			return err
		}},
		{"CommitLog", func() error {
			_, err := srv.ProxyCommitLog(ctx, &daemonpb.ProxyCommitLogRequest{Root: root})
			return err
		}},
		{"CommitGet", func() error {
			_, err := srv.ProxyCommitGet(ctx, &daemonpb.ProxyCommitGetRequest{Root: root})
			return err
		}},
		{"CommitWalk", func() error {
			_, err := srv.ProxyCommitWalk(ctx, &daemonpb.ProxyCommitWalkRequest{Root: root})
			return err
		}},
		{"MergeBase", func() error {
			_, err := srv.ProxyMergeBase(ctx, &daemonpb.ProxyMergeBaseRequest{Root: root})
			return err
		}},
		{"MergeRequestList", func() error {
			_, err := srv.ProxyMergeRequestList(ctx, &daemonpb.ProxyMergeRequestListRequest{Root: root})
			return err
		}},
		{"MergeRequestCreate", func() error {
			_, err := srv.ProxyMergeRequestCreate(ctx, &daemonpb.ProxyMergeRequestCreateRequest{Root: root})
			return err
		}},
		{"MergeRequestMerge", func() error {
			_, err := srv.ProxyMergeRequestMerge(ctx, &daemonpb.ProxyMergeRequestMergeRequest{Root: root})
			return err
		}},
		{"MergeRequestAssign", func() error {
			_, err := srv.ProxyMergeRequestAssign(ctx, &daemonpb.ProxyMergeRequestAssignRequest{Root: root})
			return err
		}},
		{"MergeRequestRequestReview", func() error {
			_, err := srv.ProxyMergeRequestRequestReview(ctx, &daemonpb.ProxyMergeRequestRequestReviewRequest{Root: root})
			return err
		}},
		{"MergeRequestClose", func() error {
			_, err := srv.ProxyMergeRequestClose(ctx, &daemonpb.ProxyMergeRequestCloseRequest{Root: root})
			return err
		}},
		{"MergeRequestReviews", func() error {
			_, err := srv.ProxyMergeRequestReviews(ctx, &daemonpb.ProxyMergeRequestReviewsRequest{Root: root})
			return err
		}},
		{"MergeRequestReviewState", func() error {
			_, err := srv.ProxyMergeRequestReviewState(ctx, &daemonpb.ProxyMergeRequestReviewStateRequest{Root: root})
			return err
		}},
		{"MergeRequestThreads", func() error {
			_, err := srv.ProxyMergeRequestThreads(ctx, &daemonpb.ProxyMergeRequestThreadsRequest{Root: root})
			return err
		}},
		{"MergeRequestGet", func() error {
			_, err := srv.ProxyMergeRequestGet(ctx, &daemonpb.ProxyMergeRequestGetRequest{Root: root})
			return err
		}},
		{"MergeRequestCheck", func() error {
			_, err := srv.ProxyMergeRequestCheck(ctx, &daemonpb.ProxyMergeRequestCheckRequest{Root: root})
			return err
		}},
		{"MergeRequestReopen", func() error {
			_, err := srv.ProxyMergeRequestReopen(ctx, &daemonpb.ProxyMergeRequestReopenRequest{Root: root})
			return err
		}},
		{"MergeRequestSubmitReview", func() error {
			_, err := srv.ProxyMergeRequestSubmitReview(ctx, &daemonpb.ProxyMergeRequestSubmitReviewRequest{Root: root})
			return err
		}},
		{"MergeRequestUpdate", func() error {
			_, err := srv.ProxyMergeRequestUpdate(ctx, &daemonpb.ProxyMergeRequestUpdateRequest{Root: root})
			return err
		}},
		{"MergeRequestCommits", func() error {
			_, err := srv.ProxyMergeRequestCommits(ctx, &daemonpb.ProxyMergeRequestCommitsRequest{Root: root})
			return err
		}},
		{"MergeRequestChecks", func() error {
			_, err := srv.ProxyMergeRequestChecks(ctx, &daemonpb.ProxyMergeRequestChecksRequest{Root: root})
			return err
		}},
		{"MergeRequestTimeline", func() error {
			_, err := srv.ProxyMergeRequestTimeline(ctx, &daemonpb.ProxyMergeRequestTimelineRequest{Root: root})
			return err
		}},
		{"MergeRequestAddComment", func() error {
			_, err := srv.ProxyMergeRequestAddComment(ctx, &daemonpb.ProxyMergeRequestAddCommentRequest{Root: root})
			return err
		}},
		{"MergeRequestReply", func() error {
			_, err := srv.ProxyMergeRequestReply(ctx, &daemonpb.ProxyMergeRequestReplyRequest{Root: root})
			return err
		}},
		{"MergeRequestResolve", func() error {
			_, err := srv.ProxyMergeRequestResolve(ctx, &daemonpb.ProxyMergeRequestResolveRequest{Root: root})
			return err
		}},
		{"LockFile", func() error {
			_, err := srv.ProxyLockFile(ctx, &daemonpb.ProxyLockFileRequest{Root: root})
			return err
		}},
		{"UnlockFile", func() error {
			_, err := srv.ProxyUnlockFile(ctx, &daemonpb.ProxyUnlockFileRequest{Root: root})
			return err
		}},
		{"LockRequestRelease", func() error {
			_, err := srv.ProxyLockRequestRelease(ctx, &daemonpb.ProxyLockRequestReleaseRequest{Root: root})
			return err
		}},
		{"ListFileLocks", func() error {
			_, err := srv.ProxyListFileLocks(ctx, &daemonpb.ProxyListFileLocksRequest{Root: root})
			return err
		}},
	}
}

func TestServer_ProxyNilRequestsForEveryHandler(t *testing.T) {
	srv, root := watchedProxyServer(t, &fakeProxyConn{client: emptyService{}})

	for _, tt := range proxyCalls(srv, context.Background(), root) {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, tt.call(), "a nil wrapped request must be defaulted")
		})
	}
}

func TestServer_ProxyEveryHandlerMapsErrors(t *testing.T) {
	srv, root := watchedProxyServer(t, &fakeProxyConn{err: errors.New("no route to host")})

	for _, tt := range proxyCalls(srv, context.Background(), root) {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			require.Equal(t, codes.Unknown, status.Code(err))
			require.Contains(t, status.Convert(err).Message(), "no route to host")
		})
	}
}

func watchedProxyServer(t *testing.T, conn ProxyConn) (*Server, string) {
	t.Helper()
	root := newTestClone(t)
	srv := newOpServer(t, RepoOps{Proxy: conn})
	_, err := srv.repos.watch(root)
	require.NoError(t, err)
	return srv, root
}

func TestServer_ProxyFillsProjectContext(t *testing.T) {
	var got *pb.GetListBranchRequest
	conn := &fakeProxyConn{client: &fakeService{
		listBranches: func(_ context.Context, req *pb.GetListBranchRequest) (*pb.GetListBranchResponse, error) {
			got = req
			return &pb.GetListBranchResponse{Branches: []*pb.Branch{{Name: "main", IsDefault: true}}}, nil
		},
	}}
	srv, root := watchedProxyServer(t, conn)

	res, err := srv.ProxyBranchList(context.Background(), &daemonpb.ProxyBranchListRequest{Root: root})
	require.NoError(t, err)
	require.Equal(t, "default", got.GetContext().GetOrg())
	require.Equal(t, "default", got.GetContext().GetProject())
	require.Equal(t, "https://nipa.example.com", conn.host, "the proxy connects to the clone's server origin")
	require.Equal(t, 1, conn.connects)
	require.Equal(t, "main", res.GetResponse().GetBranches()[0].GetName())
}

func TestServer_ProxyOverwritesCallerContext(t *testing.T) {
	var got *pb.GetTreeManifestRequest
	conn := &fakeProxyConn{client: &fakeService{
		treeManifest: func(_ context.Context, req *pb.GetTreeManifestRequest) (*pb.GetTreeManifestResponse, error) {
			got = req
			return &pb.GetTreeManifestResponse{}, nil
		},
	}}
	srv, root := watchedProxyServer(t, conn)

	_, err := srv.ProxyTreeManifest(context.Background(), &daemonpb.ProxyTreeManifestRequest{
		Root: root,
		Request: &pb.GetTreeManifestRequest{
			Context:   &pb.ProjectContext{Org: "evil", Project: "evil"},
			Branch:    "main",
			Recursive: true,
		},
	})
	require.NoError(t, err)
	require.Equal(t, "default", got.GetContext().GetOrg(), "the clone config wins over caller-supplied context")
	require.Equal(t, "main", got.GetBranch())
	require.True(t, got.GetRecursive())
}

func TestServer_ProxyNilRequestIsFilled(t *testing.T) {
	var got *pb.LockFileRequest
	conn := &fakeProxyConn{client: &fakeService{
		lockFile: func(_ context.Context, req *pb.LockFileRequest) (*pb.LockFileResponse, error) {
			got = req
			return &pb.LockFileResponse{Lock: &pb.FileLockDetail{Path: req.GetPath()}}, nil
		},
	}}
	srv, root := watchedProxyServer(t, conn)

	res, err := srv.ProxyLockFile(context.Background(), &daemonpb.ProxyLockFileRequest{Root: root})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "default", got.GetContext().GetOrg())
	require.Empty(t, res.GetResponse().GetLock().GetPath())
}

func TestServer_ProxyPassesMRAndLockFields(t *testing.T) {
	var gotMR *pb.CreateMergeRequestRequest
	var gotLock *pb.LockFileRequest
	conn := &fakeProxyConn{client: &fakeService{
		createMR: func(_ context.Context, req *pb.CreateMergeRequestRequest) (*pb.CreateMergeRequestResponse, error) {
			gotMR = req
			return &pb.CreateMergeRequestResponse{MergeRequest: &pb.MergeRequestDetail{Number: 7}}, nil
		},
		lockFile: func(_ context.Context, req *pb.LockFileRequest) (*pb.LockFileResponse, error) {
			gotLock = req
			return &pb.LockFileResponse{Lock: &pb.FileLockDetail{Path: req.GetPath(), Global: true}}, nil
		},
	}}
	srv, root := watchedProxyServer(t, conn)

	mrRes, err := srv.ProxyMergeRequestCreate(context.Background(), &daemonpb.ProxyMergeRequestCreateRequest{
		Root: root,
		Request: &pb.CreateMergeRequestRequest{
			Title:        "Feature",
			SourceBranch: "feature",
			TargetBranch: "main",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "feature", gotMR.GetSourceBranch())
	require.Equal(t, "main", gotMR.GetTargetBranch())
	require.EqualValues(t, 7, mrRes.GetResponse().GetMergeRequest().GetNumber())

	ttl := int64(600)
	lockRes, err := srv.ProxyLockFile(context.Background(), &daemonpb.ProxyLockFileRequest{
		Root:    root,
		Request: &pb.LockFileRequest{Path: "assets/logo.png", TtlSeconds: &ttl},
	})
	require.NoError(t, err)
	require.Equal(t, "assets/logo.png", gotLock.GetPath())
	require.Equal(t, int64(600), gotLock.GetTtlSeconds(), "the ttl passes through unchanged")
	require.True(t, lockRes.GetResponse().GetLock().GetGlobal())
}

func TestServer_ProxyPassesReviewWorkflowFields(t *testing.T) {
	var gotGet *pb.GetMergeRequestRequest
	var gotCheck *pb.CheckMergeRequestRequest
	var gotReopen *pb.ReopenMergeRequestRequest
	var gotSubmit *pb.SubmitMergeRequestReviewRequest
	conn := &fakeProxyConn{client: &fakeService{
		getMR: func(_ context.Context, req *pb.GetMergeRequestRequest) (*pb.GetMergeRequestResponse, error) {
			gotGet = req
			return &pb.GetMergeRequestResponse{Mergeability: &pb.MergeabilityDetail{Status: "mergeable"}}, nil
		},
		checkMR: func(_ context.Context, req *pb.CheckMergeRequestRequest) (*pb.CheckMergeRequestResponse, error) {
			gotCheck = req
			return &pb.CheckMergeRequestResponse{Mergeability: &pb.MergeabilityDetail{BlockedBy: "insufficient_approvals"}}, nil
		},
		reopenMR: func(_ context.Context, req *pb.ReopenMergeRequestRequest) (*pb.ReopenMergeRequestResponse, error) {
			gotReopen = req
			return &pb.ReopenMergeRequestResponse{MergeRequest: &pb.MergeRequestDetail{Status: "open"}}, nil
		},
		submitReview: func(_ context.Context, req *pb.SubmitMergeRequestReviewRequest) (*pb.SubmitMergeRequestReviewResponse, error) {
			gotSubmit = req
			return &pb.SubmitMergeRequestReviewResponse{Review: &pb.MergeRequestReviewDetail{State: req.GetState()}}, nil
		},
	}}
	srv, root := watchedProxyServer(t, conn)

	getRes, err := srv.ProxyMergeRequestGet(context.Background(), &daemonpb.ProxyMergeRequestGetRequest{
		Root:    root,
		Request: &pb.GetMergeRequestRequest{Number: 7},
	})
	require.NoError(t, err)
	require.Equal(t, int64(7), gotGet.GetNumber())
	require.Equal(t, "mergeable", getRes.GetResponse().GetMergeability().GetStatus())

	checkRes, err := srv.ProxyMergeRequestCheck(context.Background(), &daemonpb.ProxyMergeRequestCheckRequest{
		Root:    root,
		Request: &pb.CheckMergeRequestRequest{Number: 7},
	})
	require.NoError(t, err)
	require.Equal(t, int64(7), gotCheck.GetNumber())
	require.Equal(t, "insufficient_approvals", checkRes.GetResponse().GetMergeability().GetBlockedBy())

	reopenRes, err := srv.ProxyMergeRequestReopen(context.Background(), &daemonpb.ProxyMergeRequestReopenRequest{
		Root:    root,
		Request: &pb.ReopenMergeRequestRequest{Number: 7},
	})
	require.NoError(t, err)
	require.Equal(t, int64(7), gotReopen.GetNumber())
	require.Equal(t, "open", reopenRes.GetResponse().GetMergeRequest().GetStatus())

	submitRes, err := srv.ProxyMergeRequestSubmitReview(context.Background(), &daemonpb.ProxyMergeRequestSubmitReviewRequest{
		Root:    root,
		Request: &pb.SubmitMergeRequestReviewRequest{Number: 7, State: "approved"},
	})
	require.NoError(t, err)
	require.Equal(t, int64(7), gotSubmit.GetNumber())
	require.Equal(t, "approved", gotSubmit.GetState())
	require.Equal(t, "approved", submitRes.GetResponse().GetReview().GetState())

	for name, got := range map[string]string{
		"get":    gotGet.GetContext().GetOrg(),
		"check":  gotCheck.GetContext().GetOrg(),
		"reopen": gotReopen.GetContext().GetOrg(),
		"submit": gotSubmit.GetContext().GetOrg(),
	} {
		require.Equal(t, "default", got, "%s must carry the clone project context", name)
	}
}

func TestServer_ProxyServerErrorPassesThrough(t *testing.T) {
	conn := &fakeProxyConn{client: &fakeService{
		listBranches: func(context.Context, *pb.GetListBranchRequest) (*pb.GetListBranchResponse, error) {
			return nil, status.Error(codes.NotFound, "branch not found")
		},
	}}
	srv, root := watchedProxyServer(t, conn)

	_, err := srv.ProxyBranchList(context.Background(), &daemonpb.ProxyBranchListRequest{Root: root})
	require.Equal(t, codes.NotFound, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "branch not found")
}

func TestServer_ProxyConnectError(t *testing.T) {
	srv, root := watchedProxyServer(t, &fakeProxyConn{err: errors.New("no route to host")})

	_, err := srv.ProxyBranchList(context.Background(), &daemonpb.ProxyBranchListRequest{Root: root})
	require.Equal(t, codes.Unknown, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "no route to host")
}

func TestServer_ProxyUnwatchedRoot(t *testing.T) {
	srv := newOpServer(t, RepoOps{Proxy: &fakeProxyConn{client: &fakeService{}}})

	_, err := srv.ProxyBranchList(context.Background(), &daemonpb.ProxyBranchListRequest{Root: newTestClone(t)})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "not watched")
}

func TestServer_ProxyWithoutConn(t *testing.T) {
	root := newTestClone(t)
	srv := newOpServer(t, RepoOps{})
	_, err := srv.repos.watch(root)
	require.NoError(t, err)

	_, err = srv.ProxyBranchList(context.Background(), &daemonpb.ProxyBranchListRequest{Root: root})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "not configured")
}

func TestRepo_CloseClosesProxy(t *testing.T) {
	conn := &fakeProxyConn{client: &fakeService{}}
	rp, err := openRepo(newTestClone(t), Runners{New: func(string) RepoOps {
		return RepoOps{Proxy: conn}
	}})
	require.NoError(t, err)
	require.NoError(t, rp.close())
	require.True(t, conn.closed)
}

type streamingProxyConn struct {
	fakeProxyConn
	reqs   []*pb.GetTreeManifestRequest
	tree   *pb.TreeManifest
	commit *pb.CommitDetail
	err    error
}

func (s *streamingProxyConn) StreamTreeManifest(_ context.Context, req *pb.GetTreeManifestRequest) (*pb.GetTreeManifestResponse, *pb.CommitDetail, error) {
	s.reqs = append(s.reqs, req)
	if s.err != nil {
		return nil, nil, s.err
	}
	return &pb.GetTreeManifestResponse{Branch: req.GetBranch(), RootTree: s.tree}, s.commit, nil
}

func TestServer_ProxyTreeManifestStreams(t *testing.T) {
	conn := &streamingProxyConn{tree: &pb.TreeManifest{Path: "root"}}
	srv, root := watchedProxyServer(t, conn)

	res, err := srv.ProxyTreeManifest(context.Background(), &daemonpb.ProxyTreeManifestRequest{
		Root:    root,
		Request: &pb.GetTreeManifestRequest{Context: &pb.ProjectContext{Org: "evil"}, Branch: "main", Recursive: true},
	})
	require.NoError(t, err)
	require.Equal(t, "root", res.GetResponse().GetRootTree().GetPath())
	require.Len(t, conn.reqs, 1)
	require.Equal(t, "default", conn.reqs[0].GetContext().GetOrg())
	require.True(t, conn.reqs[0].GetRecursive())

	conn.err = status.Error(codes.NotFound, "branch not found")
	_, err = srv.ProxyTreeManifest(context.Background(), &daemonpb.ProxyTreeManifestRequest{Root: root})
	require.Equal(t, codes.NotFound, status.Code(err))
}

func TestServer_ProxyCommitGetStreams(t *testing.T) {
	conn := &streamingProxyConn{tree: &pb.TreeManifest{Path: "root"}, commit: &pb.CommitDetail{CommitId: "abc", Message: "seed"}}
	srv, root := watchedProxyServer(t, conn)

	res, err := srv.ProxyCommitGet(context.Background(), &daemonpb.ProxyCommitGetRequest{
		Root:    root,
		Request: &pb.GetCommitRequest{CommitId: "abc"},
	})
	require.NoError(t, err)
	require.Equal(t, "seed", res.GetResponse().GetCommit().GetMessage())
	require.Equal(t, "root", res.GetResponse().GetRootTree().GetPath())
	require.Equal(t, "abc", conn.reqs[0].GetCommitId())
	require.True(t, conn.reqs[0].GetRecursive())
	require.Empty(t, conn.reqs[0].GetPaths())
	require.Equal(t, "default", conn.reqs[0].GetContext().GetOrg())

	conn.err = status.Error(codes.NotFound, "commit not found")
	_, err = srv.ProxyCommitGet(context.Background(), &daemonpb.ProxyCommitGetRequest{Root: root})
	require.Equal(t, codes.NotFound, status.Code(err))
}

// commitLogLimitService records the limit of every GetCommitLog request.
type commitLogLimitService struct {
	emptyService
	limits []int32
}

func (s *commitLogLimitService) GetCommitLog(_ context.Context, req *pb.GetCommitLogRequest, _ ...grpc.CallOption) (*pb.GetCommitLogResponse, error) {
	s.limits = append(s.limits, req.GetLimit())
	return &pb.GetCommitLogResponse{}, nil
}

func TestServer_ProxyCommitLogBoundsMissingLimit(t *testing.T) {
	svc := &commitLogLimitService{}
	srv, root := watchedProxyServer(t, &fakeProxyConn{client: svc})

	_, err := srv.ProxyCommitLog(context.Background(), &daemonpb.ProxyCommitLogRequest{Root: root})
	require.NoError(t, err)
	_, err = srv.ProxyCommitLog(context.Background(), &daemonpb.ProxyCommitLogRequest{Root: root, Request: &pb.GetCommitLogRequest{Limit: -3}})
	require.NoError(t, err)
	_, err = srv.ProxyCommitLog(context.Background(), &daemonpb.ProxyCommitLogRequest{Root: root, Request: &pb.GetCommitLogRequest{Limit: 7}})
	require.NoError(t, err)
	require.Equal(t, []int32{defaultProxyCommitLogLimit, defaultProxyCommitLogLimit, 7}, svc.limits)
}
