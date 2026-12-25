package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/chunker"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

func writeWorkingFile(t *testing.T, root, rel, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(content), 0o644))
}

// newTestCloneWithContent builds a clone whose tracked.txt has real stored
// chunks, so restore can materialize it through the localrepo stack.
func newTestCloneWithContent(t *testing.T, rel, content string) string {
	t.Helper()
	root := t.TempDir()
	lr := localrepo.NewLocalRepoWithTarget(root)
	require.NoError(t, lr.Init(root))
	require.NoError(t, lr.SaveConfig(clientDomain.Config{
		Url:    "https://nipa.example.com/default/default",
		Branch: "main",
	}))
	data := []byte(content)
	_, chunks, err := chunker.EncodeBytes(data, rel, false, chunker.EncodingRaw)
	require.NoError(t, err)
	hashes := make([]serverDomain.Hash, 0, len(chunks))
	stored := make([]*serverDomain.ChunkData, 0, len(chunks))
	wrapped := make([]serverDomain.Chunk, 0, len(chunks))
	for _, c := range chunks {
		hashes = append(hashes, c.Hash)
		stored = append(stored, &serverDomain.ChunkData{Hash: c.Hash, Data: c.Data})
		wrapped = append(wrapped, serverDomain.Chunk{Hash: c.Hash, SizeBytes: c.SizeBytes})
	}
	require.NoError(t, lr.StoreChunks(stored))
	require.NoError(t, lr.SaveTree(&serverDomain.TreeNode{
		Hash: serverDomain.Hash{0x01},
		Name: "root",
		FileChildren: []*serverDomain.File{{
			Name:      rel,
			Hash:      chunker.FileHash(hashes),
			SizeBytes: int64(len(data)),
			Chunks:    wrapped,
		}},
	}))
	require.NoError(t, lr.Close())
	return root
}

func TestServer_WatchRepoRejectsNonRepo(t *testing.T) {
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: t.TempDir()})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestServer_UnwatchRepoRejectsMissingRoot(t *testing.T) {
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.UnwatchRepo(ctx, &daemonpb.UnwatchRepoRequest{})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "required")
}

func TestServer_StageUnstageRejectsEscapingPath(t *testing.T) {
	root := newTestClone(t)
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	_, err = srv.client.Stage(ctx, &daemonpb.StageRequest{Root: root, Unstage: []string{"../escape"}})
	require.NotEqual(t, codes.OK, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "outside the repository")
}

func TestServer_StatusAndStageSurfaceHandleErrors(t *testing.T) {
	root := newTestClone(t)
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	rp, unref, err := srv.repos.ref(root)
	require.NoError(t, err)
	defer unref()
	require.NoError(t, rp.localRepo.Close(), "break the handle on purpose")

	_, err = srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	require.NotEqual(t, codes.OK, status.Code(err))

	_, err = srv.client.Stage(ctx, &daemonpb.StageRequest{Root: root})
	require.NotEqual(t, codes.OK, status.Code(err))
}

func TestServer_WatchRepoResolvesSubdirectory(t *testing.T) {
	root := newTestClone(t)
	sub := filepath.Join(root, "assets")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	res, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: sub})
	require.NoError(t, err)
	require.Equal(t, root, res.GetRepo().GetRoot())
	require.Equal(t, "main", res.GetRepo().GetBranch())
	require.Equal(t, "https://nipa.example.com/default/default", res.GetRepo().GetUrl())
}

func TestServer_StatusStageFlow(t *testing.T) {
	root := newTestClone(t)
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	st, err := srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err)
	require.Equal(t, []string{"tracked.txt"}, st.GetMissing(), "a tracked file absent from disk is missing")
	require.Equal(t, "main", st.GetBranch())
	require.Nil(t, st.GetHead())

	writeWorkingFile(t, root, "tracked.txt", "hello")
	writeWorkingFile(t, root, "untracked.txt", "new")

	st, err = srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err)
	require.Equal(t, []string{"tracked.txt"}, st.GetModified())
	require.Equal(t, []string{"untracked.txt"}, st.GetUntracked())
	require.Empty(t, st.GetMissing())

	st, err = srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root, NoCache: true})
	require.NoError(t, err)
	require.Equal(t, []string{"tracked.txt"}, st.GetModified(), "no_cache returns the same answer")

	st, err = srv.client.Stage(ctx, &daemonpb.StageRequest{
		Root: root,
		Add:  []string{"tracked.txt", "untracked.txt"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"tracked.txt", "untracked.txt"}, st.GetStaged())
	require.Empty(t, st.GetModified())
	require.Empty(t, st.GetUntracked())

	st, err = srv.client.Stage(ctx, &daemonpb.StageRequest{
		Root:    root,
		Unstage: []string{"untracked.txt"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"tracked.txt"}, st.GetStaged())
	require.Equal(t, []string{"untracked.txt"}, st.GetUntracked())
}

func TestServer_RestoreFlow(t *testing.T) {
	root := newTestCloneWithContent(t, "tracked.txt", "hello")
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	writeWorkingFile(t, root, "tracked.txt", "edited")
	st, err := srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err)
	require.Equal(t, []string{"tracked.txt"}, st.GetModified())

	st, err = srv.client.Restore(ctx, &daemonpb.RestoreRequest{Root: root, Paths: []string{"tracked.txt"}})
	require.NoError(t, err)
	require.Empty(t, st.GetModified())

	data, err := os.ReadFile(filepath.Join(root, "tracked.txt"))
	require.NoError(t, err)
	require.Equal(t, "hello", string(data))
}

func TestServer_RestoreRejectsStagedFile(t *testing.T) {
	root := newTestCloneWithContent(t, "tracked.txt", "hello")
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)
	writeWorkingFile(t, root, "tracked.txt", "edited")
	_, err = srv.client.Stage(ctx, &daemonpb.StageRequest{Root: root, Add: []string{"tracked.txt"}})
	require.NoError(t, err)

	_, err = srv.client.Restore(ctx, &daemonpb.RestoreRequest{Root: root, Paths: []string{"tracked.txt"}})
	require.NotEqual(t, codes.OK, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "staged changes")

	data, err := os.ReadFile(filepath.Join(root, "tracked.txt"))
	require.NoError(t, err)
	require.Equal(t, "edited", string(data))
}

func TestServer_RestoreRejectsUntrackedPath(t *testing.T) {
	root := newTestCloneWithContent(t, "tracked.txt", "hello")
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)
	writeWorkingFile(t, root, "local.txt", "mine")

	_, err = srv.client.Restore(ctx, &daemonpb.RestoreRequest{Root: root, Paths: []string{"local.txt"}})
	require.NotEqual(t, codes.OK, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "not tracked")
}

func TestServer_StatusDetachedTag(t *testing.T) {
	root := newTestClone(t)
	lr := localrepo.NewLocalRepoWithTarget(root)
	require.NoError(t, lr.Init(root))
	require.NoError(t, lr.SaveConfig(clientDomain.Config{
		Url: "https://nipa.example.com/default/default", Branch: "main",
		Head: &clientDomain.HeadRef{Kind: clientDomain.HeadKindTag, Name: "v1.0.0"},
	}))
	require.NoError(t, lr.Close())

	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	st, err := srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err)
	require.Equal(t, "main", st.GetBranch())
	require.NotNil(t, st.GetHead())
	require.Equal(t, "tag", st.GetHead().GetKind())
	require.Equal(t, "v1.0.0", st.GetHead().GetName())
}

func TestServer_StageRejectsMissingPath(t *testing.T) {
	root := newTestClone(t)
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	_, err = srv.client.Stage(ctx, &daemonpb.StageRequest{Root: root, Add: []string{"nope.txt"}})
	require.NotEqual(t, codes.OK, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "nope.txt")
}

func TestServer_StatusRequiresWatch(t *testing.T) {
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.Status(ctx, &daemonpb.StatusRequest{Root: newTestClone(t)})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "not watched")
}

func TestServer_UnwatchRepo(t *testing.T) {
	root := newTestClone(t)
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	_, err = srv.client.UnwatchRepo(ctx, &daemonpb.UnwatchRepoRequest{Root: root})
	require.NoError(t, err)

	repos, err := srv.client.ListRepos(ctx, &daemonpb.ListReposRequest{})
	require.NoError(t, err)
	require.Empty(t, repos.GetRepos())

	_, err = srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = srv.client.UnwatchRepo(ctx, &daemonpb.UnwatchRepoRequest{Root: root})
	require.NoError(t, err, "unwatching twice is a no-op")
}

func TestServer_ListRepos(t *testing.T) {
	rootA := newTestClone(t)
	rootB := newTestClone(t)
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	for _, root := range []string{rootB, rootA} {
		_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
		require.NoError(t, err)
	}

	res, err := srv.client.ListRepos(ctx, &daemonpb.ListReposRequest{})
	require.NoError(t, err)
	require.Len(t, res.GetRepos(), 2)
	require.Less(t, res.GetRepos()[0].GetRoot(), res.GetRepos()[1].GetRoot())
}

func TestStatusToPB_CarriesPendingOperation(t *testing.T) {
	res := statusToPB(&clientDomain.Status{Branch: "main", Conflicts: []string{"a.txt"}, Pending: "revert", PendingRemaining: 2})
	require.Equal(t, "revert", res.GetPending())
	require.Equal(t, int32(2), res.GetPendingRemaining())
	require.Equal(t, []string{"a.txt"}, res.GetConflicts())
}

func TestStatusToPB_CarriesWarnings(t *testing.T) {
	res := statusToPB(&clientDomain.Status{Warnings: []string{"w1", "w2"}})
	require.Equal(t, []string{"w1", "w2"}, res.GetWarnings())
	require.Empty(t, statusToPB(&clientDomain.Status{}).GetWarnings())
}

// A malformed .nipaexternals disables every declared boundary; the daemon
// reports the warning the CLI prints instead of dropping it.
func TestServer_StatusCarriesWarnings(t *testing.T) {
	root := newTestClone(t)
	writeWorkingFile(t, root, ".nipaexternals", "ext ../ext\n=======\n")
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)

	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)
	st, err := srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err)
	require.Len(t, st.GetWarnings(), 1)
	require.Contains(t, st.GetWarnings()[0], ".nipaexternals:2")
}

type stubContentDownloader struct {
	data  map[serverDomain.Hash][]byte
	calls int
}

func (s *stubContentDownloader) Connect(context.Context, string) error { return nil }

func (s *stubContentDownloader) DownloadChunks(_ context.Context, _ clientDomain.ChunkScope, hashes []serverDomain.Hash, onChunk func(serverDomain.Hash, []byte) error) error {
	s.calls++
	for _, h := range hashes {
		if err := onChunk(h, s.data[h]); err != nil {
			return err
		}
	}
	return nil
}

func TestServer_RestoreDownloadsMissingContent(t *testing.T) {
	root := newTestCloneWithContent(t, "tracked.txt", "hello")
	objects := filepath.Join(root, localrepo.ConfigDir, localrepo.ObjectsDir)
	data := map[serverDomain.Hash][]byte{}
	require.NoError(t, filepath.WalkDir(objects, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		h, err := serverDomain.ParseHashHex(filepath.Base(filepath.Dir(p)) + d.Name())
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		data[h] = b
		return err
	}))
	require.NoError(t, os.RemoveAll(objects))
	require.NoError(t, os.MkdirAll(objects, 0o755))
	dl := &stubContentDownloader{data: data}
	srv := startTestServer(t, Options{Runners: Runners{New: func(string) RepoOps { return RepoOps{Downloader: dl} }}})
	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	writeWorkingFile(t, root, "tracked.txt", "edited")
	_, err = srv.client.Restore(ctx, &daemonpb.RestoreRequest{Root: root, Paths: []string{"tracked.txt"}})
	require.NoError(t, err)
	require.Equal(t, 1, dl.calls)
	got, err := os.ReadFile(filepath.Join(root, "tracked.txt"))
	require.NoError(t, err)
	require.Equal(t, "hello", string(got))
}

func TestServer_StageReportsLineEndings(t *testing.T) {
	root := newTestCloneWithContent(t, "tracked.txt", "a\nb\n")
	srv := startTestServer(t, Options{})
	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)

	writeWorkingFile(t, root, "tracked.txt", "a\r\nb\r\n")
	writeWorkingFile(t, root, "mixed.txt", "a\r\nb\n")
	writeWorkingFile(t, root, "fine.txt", "a\r\n")
	all := []string{"tracked.txt", "mixed.txt", "fine.txt"}

	st, err := srv.client.Stage(ctx, &daemonpb.StageRequest{Root: root, Add: all})
	require.NoError(t, err)
	require.Nil(t, st.GetLineEndings(), "a caller that did not ask, like an older plugin, gets no report")

	st, err = srv.client.Stage(ctx, &daemonpb.StageRequest{Root: root, Add: all, CheckLineEndings: true})
	require.NoError(t, err)
	require.Len(t, st.GetStaged(), 3)
	got := st.GetLineEndings()
	require.EqualValues(t, 1, got.GetMixed().GetCount())
	require.Equal(t, []string{"mixed.txt"}, got.GetMixed().GetExamples())
	require.Equal(t, []string{"tracked.txt"}, got.GetToCrlf().GetExamples())
	require.Nil(t, got.GetToLf())

	st, err = srv.client.Stage(ctx, &daemonpb.StageRequest{Root: root, Add: []string{"fine.txt"}, CheckLineEndings: true})
	require.NoError(t, err)
	require.Nil(t, st.GetLineEndings(), "nothing to warn about")

	st, err = srv.client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err)
	require.Nil(t, st.GetLineEndings(), "a status reads no content for it")
}
