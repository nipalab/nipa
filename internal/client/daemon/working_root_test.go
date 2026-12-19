package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
)

// rootedDir is a folder registered as a re-rooted working copy of src/.
func rootedDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	wr, err := clientDomain.NewWorkingRoot("src")
	require.NoError(t, err)
	clientDomain.SetWorkingRoot(dir, wr)
	t.Cleanup(func() { clientDomain.SetWorkingRoot(dir, clientDomain.WorkingRoot{}) })
	return dir
}

func TestLockRequestPath(t *testing.T) {
	plain := t.TempDir()
	require.Equal(t, "a/b.png", lockRequestPath(plain, "a/b.png"))

	root := rootedDir(t)
	require.Equal(t, "src/a/b.png", lockRequestPath(root, "./a/b.png"))
	require.Equal(t, "", lockRequestPath(root, ""))
	require.Equal(t, "../x", lockRequestPath(root, "../x"), "an invalid path goes through for the server to refuse")
}

func TestLockStatus_RootedPaths(t *testing.T) {
	root := rootedDir(t)
	st := &clientDomain.Status{Modified: []string{"tex.png"}, Untracked: []string{"new.png"}}
	snap := &clientDomain.Snapshot{Files: []clientDomain.SnapshotFile{{Path: "src/tex.png", IsBinary: true}}}
	locks := []*pb.FileLockDetail{{Path: "src/tex.png", HeldBy: "u1"}}

	view := rootedLockView(root, st)
	require.Equal(t, []string{"src/tex.png"}, view.Modified)
	require.Equal(t, []string{"tex.png"}, st.Modified, "the status itself is not changed")

	files := fileLockStates(view, snap, locks, "u1")
	displayLockStates(root, files)
	require.Len(t, files, 2)
	require.Equal(t, "new.png", files[0].GetPath())
	require.Equal(t, "tex.png", files[1].GetPath())
	require.Equal(t, "mine", files[1].GetState())
	require.Equal(t, "tex.png", files[1].GetLockPath(), "the lock path is a working-copy path too")

	plain := t.TempDir()
	require.Same(t, st, rootedLockView(plain, st))
	same := []*daemonpb.FileLockState{{Path: "src/a.png"}}
	displayLockStates(plain, same)
	require.Equal(t, "src/a.png", same[0].GetPath())
}

func TestRootedHits(t *testing.T) {
	hits := []localrepo.PathHit{{Path: "src/a.go"}, {Path: "docs/b.md"}, {Path: "src"}}
	require.Equal(t, hits, rootedHits(t.TempDir(), hits))

	got := rootedHits(rootedDir(t), []localrepo.PathHit{{Path: "src/a.go"}, {Path: "docs/b.md"}, {Path: "src/x/c.go"}})
	require.Equal(t, []localrepo.PathHit{{Path: "a.go"}, {Path: "x/c.go"}}, got)
}

func TestStatusToPB_Root(t *testing.T) {
	require.Equal(t, "src", statusToPB(&clientDomain.Status{Root: "src"}).GetRoot())
	require.Empty(t, statusToPB(&clientDomain.Status{}).GetRoot())
}

func TestServer_ProxyUnlockRootedMapsThePathOnce(t *testing.T) {
	pins := &stubPinRunner{}
	var sent []string
	conn := &fakeProxyConn{client: &fakeService{
		unlockFile: func(_ context.Context, req *pb.UnlockFileRequest) (*pb.UnlockFileResponse, error) {
			sent = append(sent, req.GetPath())
			return &pb.UnlockFileResponse{}, nil
		},
	}}
	srv, root := pinnedProxyServer(t, conn, pins)
	wr, err := clientDomain.NewWorkingRoot("src")
	require.NoError(t, err)
	clientDomain.SetWorkingRoot(root, wr)
	t.Cleanup(func() { clientDomain.SetWorkingRoot(root, clientDomain.WorkingRoot{}) })

	_, err = srv.ProxyUnlockFile(context.Background(), &daemonpb.ProxyUnlockFileRequest{Root: root, Request: &pb.UnlockFileRequest{Path: "a.png"}})
	require.NoError(t, err)
	require.Equal(t, []string{"src/a.png"}, sent)
	require.Equal(t, []string{"src/a.png"}, pins.unpinned, "the unpin uses the same server path, not src/src/a.png")
}

func TestDisplayLockStates_LockPaths(t *testing.T) {
	wr, err := clientDomain.NewWorkingRoot("assets/art")
	require.NoError(t, err)
	root := t.TempDir()
	clientDomain.SetWorkingRoot(root, wr)
	t.Cleanup(func() { clientDomain.SetWorkingRoot(root, clientDomain.WorkingRoot{}) })

	files := []*daemonpb.FileLockState{
		{Path: "assets/art/a/b.png", LockPath: "assets/art/a"},
		{Path: "assets/art/c.png", LockPath: "assets/art"},
		{Path: "assets/art/d.png", LockPath: "assets"},
		{Path: "assets/art/e.png", LockPath: "assets/"},
		{Path: "assets/art/f.png", LockPath: "other"},
		{Path: "assets/art/g.png", LockPath: "assets/artwork"},
		{Path: "assets/art/h.png"},
	}
	displayLockStates(root, files)
	got := make([]string, len(files))
	for i, f := range files {
		got[i] = f.GetLockPath()
	}
	require.Equal(t, []string{"a", "", "", "", "/other", "/assets/artwork", ""}, got,
		"a folder lock above the root covers the whole working copy; unrelated paths stay visibly outside it")
	require.Equal(t, "a/b.png", files[0].GetPath())
}

// rootedTestClone is a clone of src/ whose config keeps the server sparse
// prefixes given.
func rootedTestClone(t *testing.T, sparse []string) string {
	t.Helper()
	root := t.TempDir()
	lr := localrepo.NewLocalRepoWithTarget(root)
	require.NoError(t, lr.Init(root))
	wr, err := clientDomain.NewWorkingRoot("src")
	require.NoError(t, err)
	require.NoError(t, lr.SetWorkingRoot(wr))
	require.NoError(t, lr.SaveConfig(clientDomain.Config{Url: "https://nipa.example.com/default/default", Branch: "main", Sparse: sparse}))
	require.NoError(t, lr.Close())
	t.Cleanup(func() { clientDomain.SetWorkingRoot(root, clientDomain.WorkingRoot{}) })
	return root
}

func TestRepoInfoAndDiskUsage_RootedSparseIsRelativeToTheRoot(t *testing.T) {
	root := rootedTestClone(t, []string{"src/lib", "src/art"})
	srv := newOpServer(t, RepoOps{})
	rp, err := srv.repos.watch(root)
	require.NoError(t, err)

	require.Equal(t, []string{"lib", "art"}, rp.info().GetSparse(), "what SetSparse takes back")
	res, err := srv.DiskUsage(context.Background(), &daemonpb.DiskUsageRequest{Root: root})
	require.NoError(t, err)
	require.Equal(t, []string{"lib", "art"}, res.GetSparse())

	require.NoError(t, rp.localRepo.SaveConfig(clientDomain.Config{Url: rp.cfg.Url, Branch: "main", Sparse: []string{"src"}}))
	require.Empty(t, rp.info().GetSparse(), "the root alone is a full checkout of the working copy")
}

func TestDiskUsage_RootedPinnedPathsAreWorkingCopyPaths(t *testing.T) {
	root := rootedTestClone(t, nil)
	srv := newOpServer(t, RepoOps{})
	rp, err := srv.repos.watch(root)
	require.NoError(t, err)
	require.NoError(t, rp.localRepo.PinPaths([]string{"src/art/hero.png", "docs/a.md"}))

	res, err := srv.DiskUsage(context.Background(), &daemonpb.DiskUsageRequest{Root: root})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"art/hero.png", "/docs/a.md"}, res.GetPinnedPaths())
}

func TestSearchFiles_RootedMatchesBelowTheRoot(t *testing.T) {
	root := rootedTestClone(t, nil)
	lr := localrepo.NewLocalRepoWithTarget(root)
	require.NoError(t, lr.Init(root))
	require.NoError(t, lr.SaveTree(&serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1}, TreeChildren: []*serverDomain.TreeNode{{
		Name: "src", Hash: serverDomain.Hash{2},
		FileChildren: []*serverDomain.File{
			{Name: "main.go", Hash: serverDomain.Hash{3}, Mode: 2},
			{Name: "sub.go", Hash: serverDomain.Hash{4}, Mode: 2},
		},
	}}}))
	require.NoError(t, lr.Close())
	srv := newOpServer(t, RepoOps{})
	_, err := srv.repos.watch(root)
	require.NoError(t, err)

	res, err := srv.SearchFiles(context.Background(), &daemonpb.SearchFilesRequest{Root: root, Query: "s"})
	require.NoError(t, err)
	require.Len(t, res.GetHits(), 1, "src/ alone is no match")
	require.Equal(t, "sub.go", res.GetHits()[0].GetPath())
}

func TestServer_ProxyLockRootedPinWarningNamesTheWorkingCopyPath(t *testing.T) {
	pins := &stubPinRunner{pinErr: errors.New("offline")}
	conn := &fakeProxyConn{client: &fakeService{
		lockFile: func(_ context.Context, req *pb.LockFileRequest) (*pb.LockFileResponse, error) {
			return &pb.LockFileResponse{Lock: &pb.FileLockDetail{Path: req.GetPath()}}, nil
		},
	}}
	srv, root := pinnedProxyServer(t, conn, pins)
	wr, err := clientDomain.NewWorkingRoot("src")
	require.NoError(t, err)
	clientDomain.SetWorkingRoot(root, wr)
	t.Cleanup(func() { clientDomain.SetWorkingRoot(root, clientDomain.WorkingRoot{}) })

	res, err := srv.ProxyLockFile(context.Background(), &daemonpb.ProxyLockFileRequest{Root: root, Request: &pb.LockFileRequest{Path: "logo.png"}})
	require.NoError(t, err)
	require.Equal(t, []string{"src/logo.png"}, pins.pinned, "the pin keeps the server's lock path")
	require.Contains(t, res.GetWarning(), "the old version of logo.png was not kept locally")
}
