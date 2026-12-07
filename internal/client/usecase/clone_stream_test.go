package usecase

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treedelta"
)

// streamingRepoInterface is stubRepoInterface with the streamed manifest:
// the manifest tree is delivered entry by entry, depth first.
type streamingRepoInterface struct {
	*stubRepoInterface
	view       []byte
	streamErr  error
	restarts   int
	target     treedelta.Target
	sinkErr    error
	downloader *recordingDownloader
	// failOn fails the download of any batch that asks for this chunk.
	failOn serverDomain.Hash
}

func (s *streamingRepoInterface) StreamTreeManifestTo(_ context.Context, _, _ string, target treedelta.Target, paths []string, sink domain.ManifestSink) ([]byte, error) {
	s.target = target
	s.manifestPaths = append(s.manifestPaths, paths...)
	for i := 0; i <= s.restarts; i++ {
		if err := sink.Restart(); err != nil {
			return nil, err
		}
		if err := streamTree(s.manifest, sink); err != nil {
			s.sinkErr = err
			return nil, err
		}
	}
	if s.streamErr != nil {
		return nil, s.streamErr
	}
	return s.view, nil
}

func (s *streamingRepoInterface) DownloadChunks(ctx context.Context, scope domain.ChunkScope, hashes []serverDomain.Hash, onChunk func(serverDomain.Hash, []byte) error) error {
	for _, h := range hashes {
		if h == s.failOn {
			return errors.New("connection reset")
		}
	}
	return s.downloader.DownloadChunks(ctx, scope, hashes, onChunk)
}

func streamTree(root *serverDomain.TreeNode, sink domain.ManifestSink) error {
	var walk func(node *serverDomain.TreeNode, path string) error
	walk = func(node *serverDomain.TreeNode, path string) error {
		if err := sink.Dir(path, node.Hash); err != nil {
			return err
		}
		for _, f := range node.FileChildren {
			if err := sink.File(joinRepoPath(path, f.Name), f); err != nil {
				return err
			}
		}
		for _, child := range node.TreeChildren {
			if err := walk(child, joinRepoPath(path, child.Name)); err != nil {
				return err
			}
		}
		return nil
	}
	if root == nil {
		return nil
	}
	return walk(root, "")
}

// cloneFixture is a tree with raw multi-chunk files (some sharing chunks),
// compressed text, an empty file and an unsized raw file, over a few levels.
func cloneFixture(t *testing.T) (*serverDomain.TreeNode, map[serverDomain.Hash][]byte, map[string]string) {
	t.Helper()
	data := map[serverDomain.Hash][]byte{}
	want := map[string]string{}
	raw := func(name string, parts ...string) *serverDomain.File {
		return rawManifestFile(name, data, parts...)
	}
	text := func(name, content string) *serverDomain.File {
		hash, chunks, stored, encoding := testEncodedFile(t, name, content)
		for h, b := range stored {
			data[h] = b
		}
		return &serverDomain.File{Name: name, Mode: 2, SizeBytes: int64(len(content)), Encoding: encoding, Hash: hash, Chunks: chunks}
	}
	unsized := raw("unsized.bin", "no ", "sizes")
	for i := range unsized.Chunks {
		unsized.Chunks[i].SizeBytes = 0
	}
	root := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1}, FileChildren: []*serverDomain.File{
		raw("a.bin", "alpha", "-", "beta"),
		text("readme.md", strings.Repeat("hello clone\n", 40)),
		{Name: "empty.txt", Mode: 2, Encoding: "raw", Hash: serverDomain.Hash{}},
	}, TreeChildren: []*serverDomain.TreeNode{
		{Name: "assets", Hash: serverDomain.Hash{2}, FileChildren: []*serverDomain.File{
			raw("shared.bin", "alpha", "gamma"),
			unsized,
		}, TreeChildren: []*serverDomain.TreeNode{
			{Name: "deep", Hash: serverDomain.Hash{3}, FileChildren: []*serverDomain.File{
				raw("x.bin", "x1", "x2", "x3", "x4"),
				text("notes.txt", "deep notes"),
			}},
		}},
		{Name: "b", Hash: serverDomain.Hash{4}, FileChildren: []*serverDomain.File{raw("y.bin", "gamma", "omega")}},
	}}
	root.FileChildren[2].Hash = treeFileHash(root.FileChildren[2])
	want["a.bin"] = "alpha-beta"
	want["readme.md"] = strings.Repeat("hello clone\n", 40)
	want["empty.txt"] = ""
	want["assets/shared.bin"] = "alphagamma"
	want["assets/unsized.bin"] = "no sizes"
	want["assets/deep/x.bin"] = "x1x2x3x4"
	want["assets/deep/notes.txt"] = "deep notes"
	want["b/y.bin"] = "gammaomega"
	return root, data, want
}

func streamedCloneRepo(t *testing.T, tree *serverDomain.TreeNode, data map[serverDomain.Hash][]byte) (*Repo, *streamingRepoInterface, *localrepo.LocalRepo) {
	t.Helper()
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: signTestToken(t, "secret")}}
	head := snow.ID(42)
	remote := &streamingRepoInterface{
		stubRepoInterface: &stubRepoInterface{branch: &serverDomain.Branch{Name: "main", CommitID: &head}, manifest: tree},
		view:              []byte("view-1"),
		downloader:        &recordingDownloader{data: data},
	}
	lr := localrepo.NewLocalRepo()
	t.Cleanup(func() { _ = lr.Close() })
	return NewRepo(NewAuth(nil, storage, nil), remote, lr), remote, lr
}

func withCloneBatches(t *testing.T, files, chunks int) {
	t.Helper()
	oldFiles, oldChunks := cloneBatchFiles, cloneBatchChunks
	cloneBatchFiles, cloneBatchChunks = files, chunks
	t.Cleanup(func() { cloneBatchFiles, cloneBatchChunks = oldFiles, oldChunks })
}

func readWorkingFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	got := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if d.Name() == ".nipa" {
				return filepath.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		got[filepath.ToSlash(rel)] = string(b)
		return nil
	}))
	return got
}

func TestRepo_CloneStreamed_MatchesTheTreeClone(t *testing.T) {
	tree, data, want := cloneFixture(t)
	// Batches of at most two files or three chunks: every batch boundary
	// kind is crossed, and a file with more chunks than that goes alone.
	withCloneBatches(t, 2, 3)

	repo, remote, lr := streamedCloneRepo(t, tree, data)
	remote.restarts = 1
	target := filepath.Join(t.TempDir(), "streamed")
	prog := &stubProgress{}
	require.NoError(t, repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, target, prog))
	require.Equal(t, want, readWorkingFiles(t, target))
	require.Equal(t, treedelta.Target{CommitID: snow.ID(42).Base36()}, remote.target, "the manifest is asked by the head commit")

	// The tree clone of the same manifest, through the old path.
	head := snow.ID(42)
	oldLR := localrepo.NewLocalRepo()
	t.Cleanup(func() { _ = oldLR.Close() })
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: signTestToken(t, "secret")}}
	old := NewRepo(NewAuth(nil, storage, nil), &stubRepoInterface{
		branch: &serverDomain.Branch{Name: "main", CommitID: &head}, manifest: tree, download: data,
	}, oldLR)
	oldTarget := filepath.Join(t.TempDir(), "tree")
	require.NoError(t, old.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, oldTarget))
	require.Equal(t, want, readWorkingFiles(t, oldTarget))

	gotSnap, err := lr.Snapshot()
	require.NoError(t, err)
	wantSnap, err := oldLR.Snapshot()
	require.NoError(t, err)
	require.Equal(t, wantSnap, gotSnap, "the stored rows are the tree clone's")
	synced, err := lr.LoadSyncedTree()
	require.NoError(t, err)
	require.Equal(t, &domain.SyncedTree{CommitID: head.Base36(), Sparse: []string{}, View: []byte("view-1")}, synced)
	commit, err := lr.LoadCommit()
	require.NoError(t, err)
	require.Equal(t, head.Base36(), commit.CommitID)
	cfg, err := lr.LoadConfig()
	require.NoError(t, err)
	require.Equal(t, "main", cfg.Branch)
	stats, err := lr.LoadStatCache()
	require.NoError(t, err)
	require.Len(t, stats, len(want), "every written file is fingerprinted")
	requireNoTempFiles(t, target)
	entries, err := os.ReadDir(filepath.Join(target, ".nipa"))
	require.NoError(t, err)
	for _, e := range entries {
		require.False(t, strings.HasPrefix(e.Name(), "clone-manifest-"), "the spool is gone")
	}

	// One download run over every batch.
	require.Len(t, prog.starts, 1)
	require.True(t, prog.endCalled)
	for i := 1; i < len(prog.counts); i++ {
		require.GreaterOrEqual(t, prog.counts[i].objects, prog.counts[i-1].objects, "counts carry over between batches")
	}
	last := prog.counts[len(prog.counts)-1]
	require.LessOrEqual(t, last.objects, prog.starts[0].objects)

	// The status of the fresh clone is clean.
	wc, err := NewWorkingCopy(lr, target)
	require.NoError(t, err)
	st, err := wc.Status(context.Background())
	require.NoError(t, err)
	require.Empty(t, st.Modified)
	require.Empty(t, st.Untracked)
	require.Empty(t, st.Missing)
}

func TestRepo_CloneStreamed_ManifestFailureLeavesNothing(t *testing.T) {
	tree, data, _ := cloneFixture(t)
	for name, existing := range map[string]bool{"new target": false, "empty target": true} {
		t.Run(name, func(t *testing.T) {
			repo, remote, _ := streamedCloneRepo(t, tree, data)
			remote.streamErr = errors.New("stream cut")
			target := filepath.Join(t.TempDir(), "clone")
			if existing {
				require.NoError(t, os.Mkdir(target, 0o755))
			}
			err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, target)
			require.EqualError(t, err, "stream cut")
			if !existing {
				require.NoDirExists(t, target)
				return
			}
			entries, err := os.ReadDir(target)
			require.NoError(t, err)
			require.Empty(t, entries, "the target is as empty as it was")
		})
	}
}

func TestRepo_CloneStreamed_RefusesAFileThatIsAlsoAFolder(t *testing.T) {
	data := map[serverDomain.Hash][]byte{}
	tree := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1},
		FileChildren: []*serverDomain.File{rawManifestFile("ok.bin", data, "ok"), rawManifestFile("a", data, "file")},
		TreeChildren: []*serverDomain.TreeNode{{Name: "a", Hash: serverDomain.Hash{2}, FileChildren: []*serverDomain.File{rawManifestFile("b", data, "below")}}},
	}
	repo, _, _ := streamedCloneRepo(t, tree, data)
	target := filepath.Join(t.TempDir(), "clone")
	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, target)
	require.ErrorContains(t, err, `cannot check out this commit: it holds "a" as both a file and a folder`)
	require.NoDirExists(t, target, "nothing was written")

	// The other order (a folder, then a file of the same name, which only a
	// malformed stream sends) is refused too.
	spool := newTestSpool(t)
	require.NoError(t, spool.Dir("", serverDomain.Hash{}))
	require.NoError(t, spool.Dir("d", serverDomain.Hash{}))
	require.NoError(t, spool.Dir("d/e", serverDomain.Hash{}))
	require.NoError(t, spool.Dir("d/x", serverDomain.Hash{}))
	require.NoError(t, spool.File("d/x/e", &serverDomain.File{Name: "e"}))
	require.NoError(t, spool.File("d/x/f", &serverDomain.File{Name: "f"}))
	require.NoError(t, spool.Dir("d/x/f", serverDomain.Hash{}))
	require.ErrorContains(t, spool.finish(), `"d/x/f"`)
}

// chunkedFixture is a tree whose files were cut by the client's own chunker
// (a tiny profile, so they have several chunks), as a server's are: hashing a
// working file gives its manifest hash.
func chunkedFixture(t *testing.T) (*serverDomain.TreeNode, map[serverDomain.Hash][]byte, map[string]string) {
	t.Helper()
	t.Cleanup(chunker.SetHarnessConfig(chunker.Config{Min: 32, Avg: 64, Max: 256}))
	data := map[serverDomain.Hash][]byte{}
	want := map[string]string{}
	file := func(path string, n int) *serverDomain.File {
		content := make([]byte, n)
		x := uint32(n)
		for i := range content {
			x = x*1664525 + 1013904223
			content[i] = byte(x >> 24)
		}
		content[0] = 0
		hash, chunks, stored, encoding := testEncodedFile(t, path, string(content))
		for h, b := range stored {
			data[h] = b
		}
		want[path] = string(content)
		return &serverDomain.File{Name: filepath.Base(path), Mode: 2, IsBinary: true, SizeBytes: int64(n), Encoding: encoding, Hash: hash, Chunks: chunks}
	}
	root := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1},
		FileChildren: []*serverDomain.File{file("a.bin", 700), file("b.bin", 900)},
		TreeChildren: []*serverDomain.TreeNode{
			{Name: "d", Hash: serverDomain.Hash{2}, FileChildren: []*serverDomain.File{file("d/c.bin", 1100), file("d/e.bin", 500)}},
			{Name: "z", Hash: serverDomain.Hash{3}, FileChildren: []*serverDomain.File{file("z/last.bin", 1300)}},
		},
	}
	return root, data, want
}

func TestRepo_CloneStreamed_InterruptedCloneResumesWithAFullSync(t *testing.T) {
	tree, data, want := chunkedFixture(t)
	withCloneBatches(t, 2, 1000)
	repo, remote, lr := streamedCloneRepo(t, tree, data)
	// The download fails on a chunk only the last batch has: earlier batches
	// are in place, nothing else lands.
	remote.failOn = chunkOf(t, tree, "z/last.bin")
	target := filepath.Join(t.TempDir(), "clone")
	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, target)
	require.ErrorContains(t, err, "connection reset")

	partial := readWorkingFiles(t, target)
	require.Len(t, partial, 4, "the batches before the failure are written")
	require.NotContains(t, partial, "z/last.bin")
	requireNoTempFiles(t, target)
	snap, err := lr.Snapshot()
	require.NoError(t, err)
	require.Empty(t, snap.Files, "no rows before every file is written")
	synced, err := lr.LoadSyncedTree()
	require.NoError(t, err)
	require.Nil(t, synced)
	commit, err := lr.LoadCommit()
	require.NoError(t, err)
	require.Empty(t, commit.CommitID)
	cfg, err := lr.LoadConfig()
	require.NoError(t, err)
	require.Equal(t, "main", cfg.Branch, "the config is saved, so update can finish the clone")

	// What update does next: the full sync over an empty snapshot, which
	// keeps local changes. The files already written hold the target's
	// content, so it goes through.
	remote.failOn = serverDomain.Hash{}
	require.NoError(t, syncWorkingCopyOpts(context.Background(), remote, lr, target, tree, domain.ChunkScope{}, syncOptions{keepLocalChanges: true}))
	require.Equal(t, want, readWorkingFiles(t, target))
}

func chunkOf(t *testing.T, tree *serverDomain.TreeNode, path string) serverDomain.Hash {
	t.Helper()
	var out *serverDomain.Hash
	walkTreeFiles(tree, "", func(p string, f *serverDomain.File) {
		if p == path {
			out = &f.Chunks[len(f.Chunks)-1].Hash
		}
	})
	require.NotNil(t, out, path)
	return *out
}

func newTestSpool(t *testing.T) *manifestSpool {
	t.Helper()
	spool, err := newManifestSpool(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(spool.close)
	return spool
}

func TestManifestSpool_RoundTripsAndRestarts(t *testing.T) {
	tree, _, _ := cloneFixture(t)
	spool := newTestSpool(t)
	require.NoError(t, spool.Restart())
	require.NoError(t, spool.Dir("", serverDomain.Hash{9}))
	require.NoError(t, spool.File("stale.bin", &serverDomain.File{Name: "stale.bin"}))
	require.NoError(t, spool.w.Flush())

	// A restart drops what came before it.
	require.NoError(t, spool.Restart())
	require.NoError(t, streamTree(tree, spool))
	require.NoError(t, spool.finish())
	require.Equal(t, 8, spool.files)

	var paths []string
	var files []materializedFile
	require.NoError(t, spool.batches(3, 1000, func(batch []materializedFile) error {
		require.LessOrEqual(t, len(batch), 3)
		for _, f := range batch {
			paths = append(paths, f.Path)
			files = append(files, f)
		}
		return nil
	}))
	require.Equal(t, []string{"a.bin", "readme.md", "empty.txt", "assets/shared.bin", "assets/unsized.bin", "assets/deep/x.bin", "assets/deep/notes.txt", "b/y.bin"}, paths)
	byPath := map[string]materializedFile{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	walkTreeFiles(tree, "", func(p string, f *serverDomain.File) {
		got := byPath[p]
		want := materializedFromTree(p, f)
		if got.ChunkSizes == nil {
			// Unsized (or empty) files spool no sizes, which plans them the
			// same way as the zero sizes the tree carries.
			require.Equal(t, directEligible(want, nil), directEligible(got, nil), p)
			want.ChunkSizes = nil
		}
		require.Equal(t, want, got, p)
	})

	// The rows read back are the tree.
	var rebuilt []string
	require.NoError(t, spool.rows(func(p string, h serverDomain.Hash) error {
		rebuilt = append(rebuilt, "D "+p)
		return nil
	}, func(p string, f *serverDomain.File) error {
		rebuilt = append(rebuilt, "F "+p+" "+f.Hash.String()[:8])
		return nil
	}))
	require.Len(t, rebuilt, 8+4)
	require.Equal(t, "D ", rebuilt[0])

	boom := errors.New("stop")
	require.ErrorIs(t, spool.batches(1, 1, func([]materializedFile) error { return boom }), boom)
	require.ErrorIs(t, spool.rows(func(string, serverDomain.Hash) error { return boom }, nil), boom)
}

func TestManifestSpool_RefusesMalformedInputAndDamage(t *testing.T) {
	spool := newTestSpool(t)
	require.ErrorContains(t, spool.File("x", &serverDomain.File{Name: "x"}), "outside the tree")
	require.ErrorContains(t, spool.Dir("a/b", serverDomain.Hash{}), "outside the tree")

	for name, raw := range map[string][]byte{
		"unknown record": {'Z', 0},
		"cut string":     {spoolDirRecord, 5, 'a'},
		"huge string":    {spoolDirRecord, 0xff, 0xff, 0xff, 0xff, 0x0f},
		"cut hash":       {spoolDirRecord, 0, 1, 2},
		"cut file":       {spoolFileRecord, 0, 2},
	} {
		_, err := readSpoolRecord(bufio.NewReader(bytes.NewReader(raw[1:])), raw[0])
		require.Error(t, err, name)
	}
	damaged := newTestSpool(t)
	_, err := damaged.file.Write([]byte{'Z'})
	require.NoError(t, err)
	require.ErrorContains(t, damaged.read(func(spoolRecord) error { return nil }), "manifest spool")
}

func TestRunProgress_OneRunOverBatches(t *testing.T) {
	inner := &stubProgress{}
	p := &runProgress{inner: inner, objects: 10, bytes: 100}
	p.DownloadStart(3, 30)
	p.DownloadProgress(1, 10)
	p.DownloadProgress(3, 30)
	p.DownloadEnd()
	p.DownloadStart(2, 20)
	p.DownloadProgress(2, 20)
	p.DownloadEnd()
	require.False(t, inner.endCalled, "a batch's end is not the run's")
	p.end()
	require.Equal(t, []progressStart{{objects: 10, bytes: 100}}, inner.starts)
	require.Equal(t, []progressCount{{1, 10}, {3, 30}, {5, 50}}, inner.counts)
	require.True(t, inner.endCalled)

	var none *runProgress
	none.end()
	idle := &runProgress{inner: &stubProgress{}}
	idle.end()
	require.False(t, idle.inner.(*stubProgress).endCalled, "no download, no end")
}

func TestRepo_CloneStreamed_EmptyBranch(t *testing.T) {
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: signTestToken(t, "secret")}}
	remote := &streamingRepoInterface{
		stubRepoInterface: &stubRepoInterface{branch: &serverDomain.Branch{Name: "main"}},
		downloader:        &recordingDownloader{},
	}
	lr := localrepo.NewLocalRepo()
	t.Cleanup(func() { _ = lr.Close() })
	target := filepath.Join(t.TempDir(), "clone")
	require.NoError(t, NewRepo(NewAuth(nil, storage, nil), remote, lr).Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, target))
	require.Equal(t, treedelta.Target{Branch: "main"}, remote.target, "a branch without commits is asked by name")
	require.Equal(t, []string{"src"}, remote.manifestPaths)
	snap, err := lr.Snapshot()
	require.NoError(t, err)
	require.Empty(t, snap.Files)
	synced, err := lr.LoadSyncedTree()
	require.NoError(t, err)
	require.Nil(t, synced)
	files := readWorkingFiles(t, target)
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	require.Empty(t, keys)
}

func TestRepo_CloneStreamed_ReusesWhatEarlierBatchesCached(t *testing.T) {
	data := map[serverDomain.Hash][]byte{}
	text := func(name, content string) *serverDomain.File {
		hash, chunks, stored, encoding := testEncodedFile(t, name, content)
		for h, b := range stored {
			data[h] = b
		}
		return &serverDomain.File{Name: name, Mode: 2, SizeBytes: int64(len(content)), Encoding: encoding, Hash: hash, Chunks: chunks}
	}
	same := strings.Repeat("shared script\n", 20)
	tree := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1}, TreeChildren: []*serverDomain.TreeNode{
		{Name: "a", Hash: serverDomain.Hash{2}, FileChildren: []*serverDomain.File{text("one.lua", same)}},
		{Name: "b", Hash: serverDomain.Hash{3}, FileChildren: []*serverDomain.File{text("two.lua", same), text("other.lua", "other")}},
	}}
	withCloneBatches(t, 1, 100)
	repo, remote, _ := streamedCloneRepo(t, tree, data)
	target := filepath.Join(t.TempDir(), "clone")
	require.NoError(t, repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, target))
	require.Len(t, remote.downloader.requested, 2, "the shared text chunk is downloaded by the first batch only")
	got := readWorkingFiles(t, target)
	require.Equal(t, same, got["a/one.lua"])
	require.Equal(t, same, got["b/two.lua"])
}

func TestCloneObjects_AsksTheDiskOnlyAboutKnownKeys(t *testing.T) {
	lr, _ := newDirectRepo(t)
	stored := serverDomain.Hash{1, 2, 3}
	require.NoError(t, lr.StoreChunks([]*serverDomain.ChunkData{{Hash: stored, Data: []byte("x")}}))
	sameKey := stored
	sameKey[31] = 9 // shares the 8-byte key, not in the cache
	other := serverDomain.Hash{7}

	var objects cloneObjects
	objects.add(nil)
	objects.add(map[serverDomain.Hash]struct{}{stored: {}})
	missing, err := objects.missing(lr, []serverDomain.Hash{other, stored, sameKey, other})
	require.NoError(t, err)
	require.ElementsMatch(t, []serverDomain.Hash{other, sameKey}, missing, "each chunk once; a key hit is checked on disk")

	missing, err = objects.missing(failingMissingRepo{lr}, []serverDomain.Hash{stored})
	require.ErrorContains(t, err, "disk gone")
	require.Nil(t, missing)
}

type failingMissingRepo struct{ *localrepo.LocalRepo }

func (failingMissingRepo) MissingChunks([]serverDomain.Hash) ([]serverDomain.Hash, error) {
	return nil, errors.New("disk gone")
}
