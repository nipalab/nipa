package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/grpc/pb"
)

type accountDaemon struct {
	*opsDaemon
	signedIn bool
	address  string
	err      error
	login    *daemonpb.LoginRequest
	loginRes *daemonpb.LoginResponse
	ssh      *daemonpb.LoginSSHRequest
	clone    *daemonpb.CloneRequest
	sparse   *daemonpb.SetSparseRequest
	treeReq  *daemonpb.RemoteTreeRequest
	cloneOps []*daemonpb.OpEvent
	cloneErr error
	tags     []*pb.Tag
	tagsReq  *daemonpb.RemoteTagsRequest
	commits  []*pb.CommitLogEntry
	logReq   *daemonpb.RemoteCommitsRequest
}

func (d *accountDaemon) RemoteTags(_ context.Context, req *daemonpb.RemoteTagsRequest, _ ...grpc.CallOption) (*daemonpb.RemoteTagsResponse, error) {
	d.tagsReq = req
	return &daemonpb.RemoteTagsResponse{Response: &pb.ListTagsResponse{Tags: d.tags}}, d.err
}

func (d *accountDaemon) RemoteCommits(_ context.Context, req *daemonpb.RemoteCommitsRequest, _ ...grpc.CallOption) (*daemonpb.RemoteCommitsResponse, error) {
	d.logReq = req
	return &daemonpb.RemoteCommitsResponse{Response: &pb.GetCommitLogResponse{Commits: d.commits}}, d.err
}

func (d *accountDaemon) AccountStatus(_ context.Context, req *daemonpb.AccountStatusRequest, _ ...grpc.CallOption) (*daemonpb.AccountStatusResponse, error) {
	return &daemonpb.AccountStatusResponse{Host: "studio.test", Address: d.address, SignedIn: d.signedIn, Email: "ann@studio.test", UserId: "u1"}, d.err
}

func (d *accountDaemon) Login(_ context.Context, req *daemonpb.LoginRequest, _ ...grpc.CallOption) (*daemonpb.LoginResponse, error) {
	d.login = req
	if d.loginRes != nil {
		return d.loginRes, d.err
	}
	return &daemonpb.LoginResponse{}, d.err
}

func (d *accountDaemon) LoginSSH(_ context.Context, req *daemonpb.LoginSSHRequest, _ ...grpc.CallOption) (*daemonpb.LoginResponse, error) {
	d.ssh = req
	return &daemonpb.LoginResponse{}, d.err
}

func (d *accountDaemon) ListProjects(context.Context, *daemonpb.ListProjectsRequest, ...grpc.CallOption) (*daemonpb.ListProjectsResponse, error) {
	return &daemonpb.ListProjectsResponse{Projects: []*pb.ProjectSummary{{Org: "studio", OrgName: "Studio", OrgRole: "owner", Project: "game", Name: "Game", Description: "d"}}}, d.err
}

func (d *accountDaemon) RemoteBranches(context.Context, *daemonpb.RemoteBranchesRequest, ...grpc.CallOption) (*daemonpb.RemoteBranchesResponse, error) {
	return &daemonpb.RemoteBranchesResponse{Branches: []*pb.Branch{{Name: "main", IsDefault: true, IsProtected: true}, {Name: "feature"}}}, d.err
}

func (d *accountDaemon) RemoteTree(_ context.Context, req *daemonpb.RemoteTreeRequest, _ ...grpc.CallOption) (*daemonpb.RemoteTreeResponse, error) {
	d.treeReq = req
	return &daemonpb.RemoteTreeResponse{Dirs: []*daemonpb.RemoteTreeDir{{Name: "art", Path: "art"}}, Files: 2, FileBytes: 30, HasExternals: true}, d.err
}

func (d *accountDaemon) Clone(_ context.Context, req *daemonpb.CloneRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
	d.clone = req
	if d.cloneErr != nil {
		return nil, d.cloneErr
	}
	return &listStream[daemonpb.OpEvent]{items: d.cloneOps}, nil
}

func (d *accountDaemon) SetSparse(_ context.Context, req *daemonpb.SetSparseRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
	d.sparse = req
	return &listStream[daemonpb.OpEvent]{items: d.cloneOps}, nil
}

func newAccounts(t *testing.T) (*Service, *accountDaemon, *recorder) {
	t.Helper()
	d := &accountDaemon{opsDaemon: &opsDaemon{fakeDaemon: &fakeDaemon{watchErr: map[string]error{}, changes: make(chan *daemonpb.RepoChange, 4)}}, address: "http://studio.test"}
	svc := New(func(context.Context) (Session, error) { return &opsSession{client: d}, nil }, &memStore{}, nil)
	rec := &recorder{}
	svc.Events = rec.emit
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	return svc, d, rec
}

func syncResult(branch string) *daemonpb.OpEvent {
	return &daemonpb.OpEvent{Event: &daemonpb.OpEvent_Result{Result: &daemonpb.OpResult{Outcome: &daemonpb.OpResult_Sync{Sync: &daemonpb.SyncResult{Branch: branch, CommitId: "c1"}}}}}
}

func TestService_Accounts(t *testing.T) {
	svc, d, _ := newAccounts(t)
	acc, err := svc.AccountStatus(ctx, "studio.test")
	require.NoError(t, err)
	assert.Equal(t, Account{Host: "studio.test", Address: "http://studio.test", Email: "ann@studio.test", UserID: "u1"}, *acc)

	res, err := svc.SignIn(ctx, "studio.test", " ann@studio.test ", "pw")
	require.NoError(t, err)
	assert.Equal(t, &SignInResult{}, res)
	assert.Equal(t, "ann@studio.test", d.login.GetUsername())
	assert.Equal(t, "studio.test", d.login.GetHost())
	require.NoError(t, svc.SignInSSH(ctx, "studio.test", ""))
	assert.Equal(t, "studio.test", d.ssh.GetServer())

	projects, err := svc.ListProjects(ctx, "studio.test")
	require.NoError(t, err)
	assert.Equal(t, []RemoteProject{{Org: "studio", OrgName: "Studio", OrgRole: "owner", Project: "game", Name: "Game", Description: "d"}}, projects)
	branches, err := svc.RemoteBranches(ctx, "studio.test", "studio", "game")
	require.NoError(t, err)
	assert.Equal(t, []RemoteBranch{{Name: "main", IsDefault: true, Protected: true}, {Name: "feature"}}, branches)
	tree, err := svc.RemoteTree(ctx, "studio.test", "studio", "game", "feature", "art")
	require.NoError(t, err)
	assert.Equal(t, &RemoteListing{Dirs: []RemoteDir{{Name: "art", Path: "art"}}, Files: 2, FileBytes: 30, HasExternals: true}, tree)
	assert.Equal(t, "feature", d.treeReq.GetBranch())

	d.err = status.Error(codes.Unauthenticated, "unable to get access token")
	_, err = svc.AccountStatus(ctx, "x")
	assert.EqualError(t, err, "unable to get access token")
	_, err = svc.SignIn(ctx, "x", "a", "b")
	assert.Error(t, err)
	assert.Error(t, svc.SignInMFA(ctx, "x", "a", "ch", "1"))
	assert.Error(t, svc.SignInSSH(ctx, "x", ""))
	_, err = svc.ListProjects(ctx, "x")
	assert.Error(t, err)
	_, err = svc.RemoteBranches(ctx, "x", "o", "p")
	assert.Error(t, err)
	_, err = svc.RemoteTree(ctx, "x", "o", "p", "", "")
	assert.Error(t, err)
}

func TestService_SignInMFA(t *testing.T) {
	svc, d, _ := newAccounts(t)
	d.loginRes = &daemonpb.LoginResponse{MfaRequired: true, MfaChallenge: "ch-1", ExpiresIn: 300}

	res, err := svc.SignIn(ctx, "studio.test", "ann@studio.test", "pw")
	require.NoError(t, err)
	assert.Equal(t, &SignInResult{MFARequired: true, Challenge: "ch-1", ExpiresIn: 300}, res)

	d.loginRes = nil
	require.NoError(t, svc.SignInMFA(ctx, "studio.test", " ann@studio.test ", "ch-1", " 123456 "))
	assert.Equal(t, "studio.test", d.login.GetHost())
	assert.Equal(t, "ann@studio.test", d.login.GetUsername())
	assert.Equal(t, "ch-1", d.login.GetMfaChallenge())
	assert.Equal(t, "123456", d.login.GetOtp())
	assert.Empty(t, d.login.GetPassword())

	d.err = status.Error(codes.InvalidArgument, "invalid code")
	assert.EqualError(t, svc.SignInMFA(ctx, "studio.test", "ann@studio.test", "ch-1", "000000"), "invalid code")
}

func TestService_AccountsNeedTheDaemon(t *testing.T) {
	svc := New(func(context.Context) (Session, error) { return nil, errors.New("no daemon") }, &memStore{}, nil)
	_, err := svc.AccountStatus(ctx, "x")
	assert.Error(t, err)
	_, err = svc.SignIn(ctx, "x", "a", "b")
	assert.Error(t, err)
	assert.Error(t, svc.SignInMFA(ctx, "x", "a", "ch", "1"))
	assert.Error(t, svc.SignInSSH(ctx, "x", ""))
	_, err = svc.ListProjects(ctx, "x")
	assert.Error(t, err)
	_, err = svc.RemoteBranches(ctx, "x", "o", "p")
	assert.Error(t, err)
	_, err = svc.RemoteTree(ctx, "x", "o", "p", "", "")
	assert.Error(t, err)
	_, err = svc.Clone(ctx, CloneRequest{Server: "x", Target: "/tmp/x"})
	assert.Error(t, err)
}

func TestService_Clone(t *testing.T) {
	svc, d, rec := newAccounts(t)
	target := filepath.Join(t.TempDir(), "game")
	skipped := syncResult("main")
	skipped.GetResult().Skipped = []string{"aux.txt"}
	d.cloneOps = []*daemonpb.OpEvent{
		{Event: &daemonpb.OpEvent_Started{Started: &daemonpb.OpStarted{Phase: "clone"}}},
		{Event: &daemonpb.OpEvent_Progress{Progress: &daemonpb.OpProgress{Phase: "download", ObjectsDone: 1, ObjectsTotal: 2}}},
		skipped,
	}
	repo, err := svc.Clone(ctx, CloneRequest{Server: "studio.test", Org: "studio", Project: "game", Branch: "main", Sparse: []string{"art"}, Target: target + "/", Externals: "none"})
	require.NoError(t, err)
	assert.Equal(t, "none", d.clone.GetExternals())
	assert.Equal(t, target, repo.Root)
	assert.Equal(t, []string{"aux.txt"}, repo.Skipped)
	assert.Equal(t, "http://studio.test/studio/game", d.clone.GetUrl())
	assert.Equal(t, []string{"art"}, d.clone.GetSparse())
	assert.Equal(t, target, d.clone.GetTarget())
	events := rec.snapshot()
	require.Len(t, events, 2)
	assert.Equal(t, OpProgress{Root: target, Op: "clone", Phase: "download", ObjectsDone: 1, ObjectsTotal: 2}, events[1])

	d.address = "studio.test:6799"
	_, err = svc.Clone(ctx, CloneRequest{Server: "studio.test:6799", Org: "o", Project: "p", Target: target})
	require.NoError(t, err)
	assert.Equal(t, "http://studio.test:6799/o/p", d.clone.GetUrl())

	_, err = svc.Clone(ctx, CloneRequest{Server: "s", Target: "relative"})
	assert.EqualError(t, err, "choose where the clone goes")
	_, err = svc.Clone(ctx, CloneRequest{Server: "s", Target: " "})
	assert.Error(t, err)

	d.cloneOps = []*daemonpb.OpEvent{{Event: &daemonpb.OpEvent_Failure{Failure: &daemonpb.OpFailure{Code: 400, Message: "target directory is not empty"}}}}
	_, err = svc.Clone(ctx, CloneRequest{Server: "s", Target: target})
	assert.EqualError(t, err, "target directory is not empty")

	d.cloneOps = []*daemonpb.OpEvent{syncResult("main")}
	d.watchErr[target] = status.Error(codes.InvalidArgument, "not a clone")
	_, err = svc.Clone(ctx, CloneRequest{Server: "s", Target: target})
	assert.EqualError(t, err, "not a clone")

	d.err = status.Error(codes.Internal, "boom")
	_, err = svc.Clone(ctx, CloneRequest{Server: "s", Target: target})
	assert.EqualError(t, err, "boom")
}

func TestService_SetSparseAndFolders(t *testing.T) {
	svc, d, _ := newAccounts(t)
	d.cloneOps = []*daemonpb.OpEvent{syncResult("main")}
	out, err := svc.SetSparse(ctx, "/work/game", []string{"art"})
	require.NoError(t, err)
	assert.Equal(t, "main", out.Branch)
	assert.Equal(t, []string{"art"}, d.sparse.GetPaths())

	_, err = svc.ChooseFolder(ctx, "Where?")
	assert.EqualError(t, err, "folder dialogs are not available")
	svc.ChooseFolderFunc = func(title string) (string, error) { return "/picked/" + title, nil }
	dir, err := svc.ChooseFolder(ctx, "x")
	require.NoError(t, err)
	assert.Equal(t, "/picked/x", dir)
}

func TestService_RemoteVersions(t *testing.T) {
	svc, d, _ := newAccounts(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
	for i := range remoteVersionPage + 1 {
		d.tags = append(d.tags, &pb.Tag{Id: fmt.Sprintf("t%d", i), Name: fmt.Sprintf("v%d", i), CommitId: "c", CreatedAt: timestamppb.New(at)})
		d.commits = append(d.commits, &pb.CommitLogEntry{CommitId: fmt.Sprintf("c%d", i), Message: "m", AuthorName: "Ann"})
	}
	tags, err := svc.RemoteTags(ctx, "https://other.test", "studio", "engine", "")
	require.NoError(t, err)
	require.Len(t, tags.Tags, remoteVersionPage)
	assert.Equal(t, "v0", tags.Tags[0].Name)
	assert.Equal(t, fmt.Sprintf("%d:t%d", at.UnixNano(), remoteVersionPage-1), tags.Next)
	assert.Equal(t, "https://other.test", d.tagsReq.GetServer())
	assert.Equal(t, "engine", d.tagsReq.GetRequest().GetContext().GetProject())
	assert.EqualValues(t, remoteVersionPage+1, d.tagsReq.GetRequest().GetLimit())
	assert.Nil(t, d.tagsReq.GetRequest().LastId)

	d.tags = d.tags[:2]
	tags, err = svc.RemoteTags(ctx, "h", "studio", "engine", tagCursor(at, "t49"))
	require.NoError(t, err)
	assert.Empty(t, tags.Next)
	assert.Equal(t, "t49", d.tagsReq.GetRequest().GetLastId())
	assert.True(t, d.tagsReq.GetRequest().GetLastCreatedAt().AsTime().Equal(at), "the cursor keeps nanoseconds")
	for _, bad := range []string{"x", "1:", "nan:t1"} {
		_, err = svc.RemoteTags(ctx, "h", "o", "p", bad)
		assert.Error(t, err, bad)
	}

	page, err := svc.RemoteCommits(ctx, "h", "studio", "engine", "dev", "")
	require.NoError(t, err)
	require.Len(t, page.Commits, remoteVersionPage)
	assert.Equal(t, fmt.Sprintf("c%d", remoteVersionPage), page.Next)
	assert.Equal(t, "Ann", page.Commits[0].Author)
	assert.Equal(t, "dev", d.logReq.GetRequest().GetBranch())
	assert.Nil(t, d.logReq.GetRequest().StartCommitId)
	d.commits = d.commits[:1]
	page, err = svc.RemoteCommits(ctx, "h", "studio", "engine", "", "c50")
	require.NoError(t, err)
	assert.Empty(t, page.Next)
	assert.Equal(t, "c50", d.logReq.GetRequest().GetStartCommitId())

	d.err = status.Error(codes.PermissionDenied, "no read access")
	_, err = svc.RemoteTags(ctx, "h", "o", "p", "")
	assert.EqualError(t, err, "no read access")
	_, err = svc.RemoteCommits(ctx, "h", "o", "p", "", "")
	assert.EqualError(t, err, "no read access")

	down := New(func(context.Context) (Session, error) { return nil, errors.New("no daemon") }, &memStore{}, nil)
	_, err = down.RemoteTags(ctx, "h", "o", "p", "")
	assert.Error(t, err)
	_, err = down.RemoteCommits(ctx, "h", "o", "p", "", "")
	assert.Error(t, err)
}
