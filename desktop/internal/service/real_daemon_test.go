package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/desktop/internal/connector"
	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/daemon"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

func seedClone(t *testing.T, rel, content string) string {
	t.Helper()
	root := t.TempDir()
	lr := localrepo.NewLocalRepoWithTarget(root)
	require.NoError(t, lr.Init(root))
	require.NoError(t, lr.SaveConfig(clientDomain.Config{Url: "https://nipa.test/org/game", Branch: "main"}))
	data := []byte(content)
	_, chunks, err := chunker.EncodeBytes(data, rel, false, chunker.EncodingRaw)
	require.NoError(t, err)
	hashes := make([]serverDomain.Hash, 0, len(chunks))
	stored := make([]*serverDomain.ChunkData, 0, len(chunks))
	refs := make([]serverDomain.Chunk, 0, len(chunks))
	for _, c := range chunks {
		hashes = append(hashes, c.Hash)
		stored = append(stored, &serverDomain.ChunkData{Hash: c.Hash, Data: c.Data})
		refs = append(refs, serverDomain.Chunk{Hash: c.Hash, SizeBytes: c.SizeBytes})
	}
	require.NoError(t, lr.StoreChunks(stored))
	require.NoError(t, lr.SaveTree(&serverDomain.TreeNode{
		Hash: serverDomain.Hash{0x01},
		Name: "root",
		FileChildren: []*serverDomain.File{{
			Name: rel, Hash: chunker.FileHash(hashes), SizeBytes: int64(len(data)), Chunks: refs,
		}},
	}))
	require.NoError(t, lr.Close())
	require.NoError(t, os.WriteFile(filepath.Join(root, rel), data, 0o644))
	return root
}

func startRealDaemon(t *testing.T) string {
	t.Helper()
	endpoint := filepath.Join(t.TempDir(), "daemon.json")
	srv, err := daemon.NewServer(daemon.Options{EndpointPath: endpoint, Runners: daemon.Runners{New: func(string) daemon.RepoOps {
		return daemon.RepoOps{Diff: daemon.SerialDiff(usecase.NewDiff(nil, nil, localrepo.NewLocalRepo()))}
	}}})
	require.NoError(t, err)
	serveCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(serveCtx) }()
	t.Cleanup(func() { cancel(); <-done })
	<-srv.Ready()
	return endpoint
}

func newRealService(endpoint string) *Service {
	return New(ConnectorDialer(connector.Options{EndpointPath: endpoint}), &memStore{}, nil)
}

func TestChangesWithRealDaemon(t *testing.T) {
	endpoint := startRealDaemon(t)
	root := seedClone(t, "notes.txt", "one\ntwo\n")
	rec := &recorder{}
	svc := newRealService(endpoint)
	svc.Events = rec.emit
	defer func() { _ = svc.ServiceShutdown() }()

	changes, err := svc.Changes(ctx, root)
	require.NoError(t, err)
	require.Empty(t, changes.Staged)
	require.Empty(t, changes.Unstaged)

	require.NoError(t, os.WriteFile(filepath.Join(root, "notes.txt"), []byte("one\nthree\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "new.txt"), []byte("hello\n"), 0o644))
	require.Eventually(t, func() bool { return len(rec.snapshot()) > 0 }, 5*time.Second, 10*time.Millisecond, "watcher changes reach the frontend")

	changes, err = svc.Changes(ctx, root)
	require.NoError(t, err)
	require.Equal(t, []FileChange{
		{Path: "new.txt", Status: "untracked", Kind: "text"},
		{Path: "notes.txt", Status: "modified", Kind: "text"},
	}, changes.Unstaged)

	diff, err := svc.FileDiff(ctx, root, "notes.txt")
	require.NoError(t, err)
	require.Equal(t, "modified", diff.Status)
	require.EqualValues(t, 1, diff.Additions)
	require.EqualValues(t, 1, diff.Deletions)
	var kinds []string
	for _, l := range diff.Hunks[0].Lines {
		kinds = append(kinds, l.Kind)
	}
	require.Equal(t, []string{"context", "removed", "added"}, kinds)

	diff, err = svc.FileDiff(ctx, root, "new.txt")
	require.NoError(t, err)
	require.True(t, diff.Untracked)
	require.Equal(t, "hello", diff.Hunks[0].Lines[0].Text)

	changes, err = svc.Stage(ctx, root, []string{"new.txt"})
	require.NoError(t, err)
	require.Equal(t, []FileChange{{Path: "new.txt", Status: "added", Kind: "text"}}, changes.Staged)

	changes, err = svc.Discard(ctx, root, []string{"notes.txt"})
	require.NoError(t, err)
	require.Empty(t, changes.Unstaged)
	data, err := os.ReadFile(filepath.Join(root, "notes.txt"))
	require.NoError(t, err)
	require.Equal(t, "one\ntwo\n", string(data))

	changes, err = svc.Unstage(ctx, root, []string{"new.txt"})
	require.NoError(t, err)
	require.Empty(t, changes.Staged)

	_, err = svc.Push(ctx, root, "m")
	require.Error(t, err, "a daemon without runners cannot push")
}

func TestDiscardPropertyWithRealDaemon(t *testing.T) {
	scene := func(speed, lives string) string {
		return "%YAML 1.1\n%TAG !u! tag:unity3d.com,2011:\n--- !u!114 &7\nMonoBehaviour:\n  m_Name: Hero\n  speed: " + speed + "\n  lives: " + lives + "\n"
	}
	root := seedClone(t, "Hero.asset", scene("5", "3"))
	svc := newRealService(startRealDaemon(t))
	defer func() { _ = svc.ServiceShutdown() }()
	path := filepath.Join(root, "Hero.asset")
	require.NoError(t, os.WriteFile(path, []byte(scene("50", "4")), 0o644))
	content := func() string {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(data)
	}

	diff, err := svc.FileDiff(ctx, root, "Hero.asset")
	require.NoError(t, err)
	compare, err := svc.SceneDiff(ctx, root, &ImageRef{Source: "snapshot", Path: "Hero.asset"}, &ImageRef{Source: "working", Path: "Hero.asset"})
	require.NoError(t, err)
	require.Len(t, compare.Changes, 1)
	require.Equal(t, []PropChange{{Key: "lives", Old: "3", New: "4", Restorable: true}, {Key: "speed", Old: "5", New: "50", Restorable: true}}, compare.Changes[0].Props)

	out, err := svc.DiscardProperty(ctx, root, PropertySelection{Path: "Hero.asset", Hash: diff.New.Hash, Object: compare.Changes[0].ID, Property: "speed"})
	require.NoError(t, err)
	require.Len(t, out.Changes.Unstaged, 1)
	require.Equal(t, scene("5", "4"), content(), "only the speed goes back")

	_, err = svc.UndoDiscardLines(ctx, root, out.UndoID)
	require.NoError(t, err)
	require.Equal(t, scene("50", "4"), content())
}
