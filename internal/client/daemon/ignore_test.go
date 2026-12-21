package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
)

func TestServer_IgnorePathsUsesExclusiveSlot(t *testing.T) {
	root := newTestClone(t)
	srv := newOpServer(t, RepoOps{})
	rp, err := srv.repos.watch(root)
	require.NoError(t, err)
	release, _, err := rp.coord.Acquire(context.Background(), true)
	require.NoError(t, err)
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	done := make(chan error, 1)
	go func() {
		_, err := srv.IgnorePaths(context.Background(), &daemonpb.IgnorePathsRequest{
			Root:    root,
			Targets: []*daemonpb.IgnoreTarget{{Path: "a.txt"}},
		})
		done <- err
	}()
	require.Eventually(t, func() bool { return rp.coord.queuedLen() == 1 }, 2*time.Second, 10*time.Millisecond,
		"IgnorePaths must wait for the exclusive slot")
	select {
	case err := <-done:
		t.Fatalf("IgnorePaths returned while the exclusive slot was held: %v", err)
	default:
	}
	release()
	released = true
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("IgnorePaths did not finish after the exclusive slot was released")
	}
}

func TestServer_IgnorePathsSharedAndLocal(t *testing.T) {
	root := newTestClone(t)
	srv := newOpServer(t, RepoOps{})
	rp, err := srv.repos.watch(root)
	require.NoError(t, err)
	sub, unsubscribe := rp.changes.subscribe()
	defer unsubscribe()

	resp, err := srv.IgnorePaths(context.Background(), &daemonpb.IgnorePathsRequest{
		Root: root,
		Targets: []*daemonpb.IgnoreTarget{
			{Path: "Assets/Mesh/hero.fbx"},
			{Path: "Temp", Dir: true},
		},
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, resp.GetAdded())
	require.Equal(t, []string{"/Assets/Mesh/hero.fbx", "/Temp/"}, resp.GetRules())
	shared, err := os.ReadFile(filepath.Join(root, ".nipaignore"))
	require.NoError(t, err)
	require.Equal(t, "/Assets/Mesh/hero.fbx\n/Temp/\n", string(shared))
	change := sub.take()
	require.NotNil(t, change)
	require.Empty(t, change.GetPaths(), "the first new rule refreshes every GUI path")

	resp, err = srv.IgnorePaths(context.Background(), &daemonpb.IgnorePathsRequest{
		Root:    root,
		Targets: []*daemonpb.IgnoreTarget{{Path: "Temp", Dir: true}},
	})
	require.NoError(t, err)
	require.Zero(t, resp.GetAdded())
	require.Equal(t, []string{"/Temp/"}, resp.GetRules())
	require.Nil(t, sub.take(), "nothing new publishes no change")

	resp, err = srv.IgnorePaths(context.Background(), &daemonpb.IgnorePathsRequest{
		Root:    root,
		Targets: []*daemonpb.IgnoreTarget{{Path: "scratch", Dir: true}},
		Local:   true,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, resp.GetAdded())
	require.Equal(t, []string{"/scratch/"}, resp.GetRules())
	local, err := os.ReadFile(filepath.Join(root, ".nipa", "ignore"))
	require.NoError(t, err)
	require.Equal(t, "/scratch/\n", string(local))
	shared, err = os.ReadFile(filepath.Join(root, ".nipaignore"))
	require.NoError(t, err)
	require.Equal(t, "/Assets/Mesh/hero.fbx\n/Temp/\n", string(shared), "local rules leave .nipaignore alone")
	require.NotNil(t, sub.take())
}

func TestServer_IgnorePathsRejectsInvalidTargetsBeforeWriting(t *testing.T) {
	root := newTestClone(t)
	srv := newOpServer(t, RepoOps{})
	_, err := srv.repos.watch(root)
	require.NoError(t, err)

	for name, target := range map[string]*daemonpb.IgnoreTarget{
		"escape":      {Path: "../escape"},
		"absolute":    {Path: "/abs"},
		"wildcard":    {Path: "a*b"},
		"leading gap": {Path: " pad.txt"},
		"empty":       {},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := srv.IgnorePaths(context.Background(), &daemonpb.IgnorePathsRequest{
				Root:    root,
				Targets: []*daemonpb.IgnoreTarget{{Path: "ok.txt"}, target},
			})
			require.Equal(t, codes.InvalidArgument, status.Code(err))
			_, statErr := os.Stat(filepath.Join(root, ".nipaignore"))
			require.True(t, os.IsNotExist(statErr), "an invalid target writes nothing")
		})
	}
}

func TestServer_IgnorePathsRequiresWatchedRoot(t *testing.T) {
	root := newTestClone(t)
	srv := newOpServer(t, RepoOps{})
	_, err := srv.IgnorePaths(context.Background(), &daemonpb.IgnorePathsRequest{
		Root:    root,
		Targets: []*daemonpb.IgnoreTarget{{Path: "x.txt"}},
	})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Contains(t, err.Error(), "not watched")
}

func TestServer_IgnorePathsReportsWriteFailure(t *testing.T) {
	root := newTestClone(t)
	srv := newOpServer(t, RepoOps{})
	_, err := srv.repos.watch(root)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(root, ".nipaignore"), 0o755))

	_, err = srv.IgnorePaths(context.Background(), &daemonpb.IgnorePathsRequest{
		Root:    root,
		Targets: []*daemonpb.IgnoreTarget{{Path: "x.txt"}},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "read ignore rules")
}

func TestServer_IgnorePathsEmptyTargets(t *testing.T) {
	root := newTestClone(t)
	srv := newOpServer(t, RepoOps{})
	_, err := srv.repos.watch(root)
	require.NoError(t, err)

	resp, err := srv.IgnorePaths(context.Background(), &daemonpb.IgnorePathsRequest{Root: root})
	require.NoError(t, err)
	require.Zero(t, resp.GetAdded())
	require.Empty(t, resp.GetRules())
	_, statErr := os.Stat(filepath.Join(root, ".nipaignore"))
	require.True(t, os.IsNotExist(statErr))
}
