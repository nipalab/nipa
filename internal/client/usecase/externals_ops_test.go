package usecase

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

// extHostClient is one external server: the repo and update stubs behind
// the ExternalsClient interface.
type extHostClient struct {
	*stubRepoInterface
	*stubUpdateClient
}

func (c *extHostClient) GetBranchByName(ctx context.Context, org, project, name string) (*serverDomain.Branch, error) {
	return c.stubUpdateClient.GetBranchByName(ctx, org, project, name)
}

func (c *extHostClient) GetTreeNodeManifest(ctx context.Context, org, project, branch string, paths []string) (*serverDomain.TreeNode, error) {
	return c.stubUpdateClient.GetTreeNodeManifest(ctx, org, project, branch, paths)
}

func (c *extHostClient) DownloadChunks(ctx context.Context, scope clientDomain.ChunkScope, hashes []serverDomain.Hash, onChunk func(serverDomain.Hash, []byte) error) error {
	return c.stubUpdateClient.DownloadChunks(ctx, scope, hashes, onChunk)
}

func newHostOpsFixture(t *testing.T) (*hostOps, *extHostClient, *int) {
	t.Helper()
	head := snow.ID(70)
	client := &extHostClient{
		stubRepoInterface: &stubRepoInterface{defaultBranch: &serverDomain.Branch{Name: "trunk", CommitID: &head}},
		stubUpdateClient: &stubUpdateClient{
			branchInfo:     &serverDomain.Branch{Name: "main", CommitID: &head},
			manifest:       &serverDomain.TreeNode{Name: "root"},
			commitManifest: &serverDomain.TreeNode{Name: "root"},
		},
	}
	connects := 0
	auth := NewAuth(nil, &stubSecureStorage{loadResult: &clientDomain.LoginResult{AccessToken: signTestToken(t, "secret")}}, nil)
	x := NewExternals(newExtLocal, func(_ context.Context, origin string) (*ExternalsConn, error) {
		connects++
		return &ExternalsConn{Client: client, Auth: auth, Close: func() error { return nil }}, nil
	})
	ops := x.ops(nil).(*hostOps)
	return ops, client, &connects
}

func TestHostOps_CloneSwitchUpdate(t *testing.T) {
	ops, client, connects := newHostOpsFixture(t)
	ctx := context.Background()
	res := externals.Resolved{URL: "http://example.com/org/engine", Origin: "http://example.com", Host: "example.com", Org: "org", Project: "engine"}
	target := filepath.Join(t.TempDir(), "engine")

	require.NoError(t, ops.clone(ctx, externalClone{res: res, commitID: "a", head: clientDomain.HeadRef{Kind: clientDomain.HeadKindCommit, Name: "a"}, target: target}))
	nested, err := inspectNested(newExtLocal, target)
	require.NoError(t, err)
	require.Equal(t, "a", nested.commitID())
	require.Equal(t, "trunk", nested.cfg.Branch)
	require.Equal(t, clientDomain.HeadKindCommit, nested.cfg.Head.Kind)

	result, err := ops.update(ctx, res, target, false)
	require.NoError(t, err)
	require.True(t, result.UpToDate)

	require.NoError(t, ops.switchCommit(ctx, res, target, "b", false))
	nested, _ = inspectNested(newExtLocal, target)
	require.Equal(t, "b", nested.commitID())

	client.tagInfo = &clientDomain.Tag{Name: "v1", CommitID: "c"}
	require.NoError(t, ops.switchTag(ctx, res, target, "v1", true))
	nested, _ = inspectNested(newExtLocal, target)
	require.Equal(t, "c", nested.commitID())
	commit, err := ops.tagCommit(ctx, res, "v1")
	require.NoError(t, err)
	require.Equal(t, "c", commit)

	require.NoError(t, ops.switchBranch(ctx, res, target, "main", false))
	nested, _ = inspectNested(newExtLocal, target)
	require.Nil(t, nested.cfg.Head)
	require.Equal(t, snow.ID(70).Base36(), nested.commitID())

	require.NoError(t, ops.setSparse(target, []string{"docs"}))
	nested, _ = inspectNested(newExtLocal, target)
	require.Equal(t, []string{"docs"}, nested.cfg.Sparse)

	name, head, err := ops.branchHead(ctx, res, "")
	require.NoError(t, err)
	require.Equal(t, "trunk", name)
	require.Equal(t, snow.ID(70).Base36(), head)

	floating := filepath.Join(t.TempDir(), "lib")
	require.NoError(t, ops.clone(ctx, externalClone{res: res, branch: "main", target: floating}))
	nested, _ = inspectNested(newExtLocal, floating)
	require.Nil(t, nested.cfg.Head)
	require.Equal(t, "main", nested.cfg.Branch)

	require.Equal(t, 1, *connects, "one connection per server for the run")
	ops.close()
	require.Empty(t, ops.conns)
}

func TestHostOps_Failures(t *testing.T) {
	ops, client, _ := newHostOpsFixture(t)
	ctx := context.Background()
	res := externals.Resolved{Origin: "http://example.com", Host: "example.com", Org: "org", Project: "engine"}
	client.tagInfo = nil
	_, err := ops.tagCommit(ctx, res, "v9")
	require.ErrorContains(t, err, "tag v9 not found")
	client.tagErr = errors.New("rpc")
	_, err = ops.tagCommit(ctx, res, "v9")
	require.ErrorContains(t, err, "rpc")

	// A failed connection or login fails every op of that server, once.
	closed := 0
	attempts := 0
	x := NewExternals(newExtLocal, func(_ context.Context, origin string) (*ExternalsConn, error) {
		attempts++
		if origin == "http://down" {
			return nil, errors.New("dial failed")
		}
		auth := NewAuth(&stubLoginExecutor{}, &stubSecureStorage{loadErr: errors.New("none")}, &stubUserInput{err: errors.New("no tty")})
		return &ExternalsConn{Client: client, Auth: auth, Close: func() error { closed++; return nil }}, nil
	})
	failing := x.ops(nil).(*hostOps)
	down := externals.Resolved{Origin: "http://down", Host: "down"}
	locked := externals.Resolved{Origin: "http://locked", Host: "locked"}
	for i := 0; i < 2; i++ {
		require.ErrorContains(t, failing.clone(ctx, externalClone{res: down}), "dial failed")
		require.ErrorContains(t, failing.switchCommit(ctx, locked, t.TempDir(), "1", false), "no tty")
		_, _, err := failing.branchHead(ctx, locked, "")
		require.Error(t, err)
		_, err = failing.tagCommit(ctx, locked, "v1")
		require.Error(t, err)
		_, err = failing.update(ctx, locked, t.TempDir(), false)
		require.Error(t, err)
	}
	require.Equal(t, 2, attempts)
	require.Equal(t, 1, closed)
	failing.close()
}

func TestRepo_CloneDetached(t *testing.T) {
	auth := NewAuth(nil, &stubSecureStorage{loadResult: &clientDomain.LoginResult{AccessToken: signTestToken(t, "secret")}}, nil)
	local := &stubLocalRepo{}
	head := snow.ID(7)
	remote := &stubRepoInterface{branch: &serverDomain.Branch{Name: "main", CommitID: &head}, manifest: &serverDomain.TreeNode{}}
	repo := NewRepo(auth, remote, local)
	tag := clientDomain.HeadRef{Kind: clientDomain.HeadKindTag, Name: "v1"}

	require.NoError(t, repo.CloneDetached(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", "", "abc", tag, nil, t.TempDir()))
	require.Equal(t, "abc", local.savedCommitID)
	require.Equal(t, &tag, local.config.Head)
	require.Equal(t, "main", local.config.Branch)

	err := repo.CloneDetached(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", "", " ", tag, nil, t.TempDir())
	require.ErrorContains(t, err, "commit is required")
}

func TestRepo_CloneDetached_BranchOnlyRecorded(t *testing.T) {
	auth := NewAuth(nil, &stubSecureStorage{loadResult: &clientDomain.LoginResult{AccessToken: signTestToken(t, "secret")}}, nil)
	pin := clientDomain.HeadRef{Kind: clientDomain.HeadKindCommit, Name: "abc"}

	// A given branch is recorded without asking the server: a pinned
	// external clones even when its informational branch= was deleted.
	local := &stubLocalRepo{}
	remote := &stubRepoInterface{branchErr: errors.New("branch gone"), manifest: &serverDomain.TreeNode{}}
	repo := NewRepo(auth, remote, local)
	require.NoError(t, repo.CloneDetached(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "release", "", "abc", pin, nil, t.TempDir()))
	require.Empty(t, remote.branchName, "no branch lookup")
	require.Equal(t, "release", local.config.Branch)
	require.Equal(t, "abc", local.savedCommitID)

	// Without one the default branch is recorded; its lookup failing fails.
	local = &stubLocalRepo{}
	remote = &stubRepoInterface{defaultBranch: &serverDomain.Branch{Name: "trunk"}, manifest: &serverDomain.TreeNode{}}
	repo = NewRepo(auth, remote, local)
	require.NoError(t, repo.CloneDetached(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "", "", "abc", pin, nil, t.TempDir()))
	require.Equal(t, "trunk", local.config.Branch)
	require.Equal(t, "abc", local.savedCommitID)

	remote = &stubRepoInterface{defaultErr: errors.New("no default"), manifest: &serverDomain.TreeNode{}}
	repo = NewRepo(auth, remote, &stubLocalRepo{})
	err := repo.CloneDetached(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "", "", "abc", pin, nil, t.TempDir())
	require.ErrorContains(t, err, "no default")
}
