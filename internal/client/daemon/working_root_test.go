package daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/localrepo"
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
	require.Equal(t, "src/tex.png", files[1].GetLockPath(), "the lock keeps its server path")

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
