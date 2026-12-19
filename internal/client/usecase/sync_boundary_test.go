package usecase

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/boundary"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

// The boundary of a sync is declared by the target tree's .nipaexternals,
// not by the one on disk (absent on a clone, stale on an update that adds,
// changes or removes the file).

// declaringTree is a commit that declares vendor/engine and still tracks
// files inside it.
var declaringTree = map[string]string{
	externals.FileName:       declaredEngine,
	"keep.txt":               "keep\n",
	"vendor/own.txt":         "own\n",
	"vendor/engine/file":     "parent copy\n",
	"vendor/engine/src/a.c":  "parent a\n",
	"vendor/engine2/out.txt": "a sibling, not the external\n",
}

func outsideEngine(files map[string]string) map[string]string {
	out := map[string]string{}
	for p, c := range files {
		if _, inside := boundary.FromFile("", []byte(declaredEngine), true).DeclaredCovering(p); !inside {
			out[p] = c
		}
	}
	return out
}

func TestClone_TargetDeclaresExternals_WritesNothingInside(t *testing.T) {
	batches := map[string][2]int{"one batch": {16384, 131072}, "a file per batch": {1, 1000}, "a chunk per batch": {1000, 1}}
	for name, size := range batches {
		t.Run("streamed/"+name, func(t *testing.T) {
			withCloneBatches(t, size[0], size[1])
			server := newDeltaServer(t)
			tree := server.manifest(server.commit(declaringTree), nil)
			repo, remote, _ := streamedCloneRepo(t, tree, server.chunks)
			target := filepath.Join(t.TempDir(), "clone")

			require.NoError(t, repo.Clone(context.Background(), deltaURL, "example.com", "org", "project", "main", nil, target))

			require.Equal(t, outsideEngine(declaringTree), readWorkingFiles(t, target))
			require.NoDirExists(t, filepath.Join(target, "vendor", "engine"))
			require.NotEmpty(t, remote.downloader.requested)
		})
	}
	t.Run("tree", func(t *testing.T) {
		server := newDeltaServer(t)
		head := server.commit(declaringTree)
		server.head("main", head)
		client := &deltaRepoClient{stubRepoInterface: &stubRepoInterface{}, deltaServer: server}
		id, err := snow.ParseBase36(head)
		require.NoError(t, err)
		client.branch = &serverDomain.Branch{Name: "main", CommitID: &id}
		lr := localrepo.NewLocalRepo()
		t.Cleanup(func() { _ = lr.Close() })
		auth := NewAuth(nil, &stubSecureStorage{loadResult: &clientDomain.LoginResult{AccessToken: signTestToken(t, "secret")}}, nil)
		target := filepath.Join(t.TempDir(), "clone")

		require.NoError(t, NewRepo(auth, client, lr).Clone(context.Background(), deltaURL, "example.com", "org", "project", "main", nil, target))

		require.Equal(t, outsideEngine(declaringTree), readWorkingFiles(t, target))
	})
}

func TestAdopt_TargetDeclaresExternals_WritesNothingInside(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		withCloneBatches(t, 1, 1000)
		server := newDeltaServer(t)
		tree := server.manifest(server.commit(declaringTree), nil)
		head := snow.ID(42)
		repo, _, _, _ := adoptRepos(t, streamed, tree, server.chunks, &head)
		root := t.TempDir()
		// The external is already there with its own files; the folder is
		// locked so any stat or write inside it fails.
		writeTree(t, root, map[string]string{"vendor/engine/file": "the external's own\n"})
		locked := lockBoundaryFolders(t, root, "vendor/engine")

		require.NoError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "", root))

		if locked {
			unlockBoundaryFolders(t, root, "vendor/engine")
		}
		want := outsideEngine(declaringTree)
		want["vendor/engine/file"] = "the external's own\n"
		require.Equal(t, want, readWorkingFiles(t, root))
	})
}

func TestAdopt_ExternalsFileOnDiskStaysTheBoundary(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		server := newDeltaServer(t)
		tree := server.manifest(server.commit(declaringTree), nil)
		head := snow.ID(42)
		repo, _, _, _ := adoptRepos(t, streamed, tree, server.chunks, &head)
		root := t.TempDir()
		// The folder's own .nipaexternals declares nothing: it is kept, so the
		// tracked files below vendor/engine are written.
		writeTree(t, root, map[string]string{externals.FileName: "# none\n"})

		require.NoError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "", root))

		got := readWorkingFiles(t, root)
		require.Equal(t, "# none\n", got[externals.FileName])
		require.Equal(t, "parent copy\n", got["vendor/engine/file"])
	})
}

// updateModes runs fn for the delta and the full update, forced or not.
func updateModes(t *testing.T, fn func(t *testing.T, full, force bool)) {
	for _, full := range []bool{false, true} {
		for _, force := range []bool{false, true} {
			name := map[bool]string{false: "delta", true: "full"}[full] + map[bool]string{false: "", true: "/force"}[force]
			t.Run(name, func(t *testing.T) { fn(t, full, force) })
		}
	}
}

func TestUpdate_TargetAddsTheDeclaration_LeavesThePathAlone(t *testing.T) {
	updateModes(t, func(t *testing.T, full, force bool) {
		server := newDeltaServer(t)
		server.decline = full
		server.head("main", server.commit(map[string]string{
			"keep.txt":              "keep\n",
			"vendor/engine/file":    "parent copy\n",
			"vendor/engine/src/a.c": "parent a\n",
		}))
		c := newBoundaryClone(t, server)
		// The external replaces the parent's files with its own.
		writeTree(t, c.root, map[string]string{
			"vendor/engine/file":    "the external's own\n",
			"vendor/engine/src/a.c": "engine a\n",
		})

		server.head("main", server.commit(map[string]string{
			externals.FileName:      declaredEngine,
			"keep.txt":              "keep 2\n",
			"vendor/engine/file":    "parent copy 2\n",
			"vendor/engine/src/a.c": "parent a\n",
			"vendor/engine/new.c":   "new\n",
		}))
		locked := lockBoundaryFolders(t, c.root, "vendor/engine")
		require.NoError(t, c.update(force).Run(context.Background(), c.root))
		if locked {
			unlockBoundaryFolders(t, c.root, "vendor/engine")
		}
		if !full {
			require.True(t, server.calls[len(server.calls)-1].delta, "the update used the delta")
		}
		require.Equal(t, map[string]string{
			externals.FileName:      declaredEngine,
			"keep.txt":              "keep 2\n",
			"vendor/engine/file":    "the external's own\n",
			"vendor/engine/src/a.c": "engine a\n",
		}, c.working())
	})
}

func TestUpdate_TargetRemovesTheDeclaration_WritesThePathAgain(t *testing.T) {
	for _, nested := range []bool{false, true} {
		t.Run(map[bool]string{false: "no copy", true: "nested copy"}[nested], func(t *testing.T) {
			updateModes(t, func(t *testing.T, full, force bool) {
				server := newDeltaServer(t)
				server.decline = full
				server.head("main", server.commit(declaringTree))
				c := newBoundaryClone(t, server)
				require.NoDirExists(t, c.path("vendor/engine"), "the clone left the external alone")
				if nested {
					writeTree(t, c.root, map[string]string{"vendor/engine/.nipa/config": nestedConfig, "vendor/engine/src/own.c": "own\n"})
				}

				next := map[string]string{}
				for p, content := range declaringTree {
					if p != externals.FileName {
						next[p] = content
					}
				}
				next["keep.txt"] = "keep 2\n"
				server.head("main", server.commit(next))
				locked := nested && lockBoundaryFolders(t, c.root, "vendor/engine/src")
				require.NoError(t, c.update(force).Run(context.Background(), c.root))
				if locked {
					unlockBoundaryFolders(t, c.root, "vendor/engine/src")
				}
				if !full {
					require.True(t, server.calls[len(server.calls)-1].delta, "the update used the delta")
				}

				want := map[string]string{}
				for p, content := range next {
					want[p] = content
				}
				if nested {
					delete(want, "vendor/engine/file")
					delete(want, "vendor/engine/src/a.c")
					want["vendor/engine/.nipa/config"] = nestedConfig
					want["vendor/engine/src/own.c"] = "own\n"
				}
				require.Equal(t, want, c.working())
			})
		})
	}
}

func TestUpdate_TargetChangesTheDeclaration(t *testing.T) {
	updateModes(t, func(t *testing.T, full, force bool) {
		server := newDeltaServer(t)
		server.decline = full
		server.head("main", server.commit(declaringTree))
		c := newBoundaryClone(t, server)

		// The declaration moves from vendor/engine to vendor/engine2.
		next := withFile(declaringTree, externals.FileName, "vendor/engine2 ../engine2 commit=4fz1k9q2ab\n")
		next["vendor/engine2/out.txt"] = "changed in the parent\n"
		server.head("main", server.commit(next))
		require.NoError(t, c.update(force).Run(context.Background(), c.root))

		got := c.working()
		require.Equal(t, "parent copy\n", got["vendor/engine/file"], "the released path is the parent's again")
		require.Equal(t, "parent a\n", got["vendor/engine/src/a.c"])
		require.Equal(t, "a sibling, not the external\n", got["vendor/engine2/out.txt"], "the newly declared path is left alone")
	})
}

func TestUpdate_TargetExternalsDoNotParse_DeclaresNothing(t *testing.T) {
	updateModes(t, func(t *testing.T, full, force bool) {
		server := newDeltaServer(t)
		server.decline = full
		server.head("main", server.commit(map[string]string{"keep.txt": "keep\n"}))
		c := newBoundaryClone(t, server)

		broken := "vendor/engine ../engine\n<<<<<<< ours\n"
		server.head("main", server.commit(map[string]string{
			externals.FileName:   broken,
			"keep.txt":           "keep\n",
			"vendor/engine/file": "parent copy\n",
		}))
		require.NoError(t, c.update(force).Run(context.Background(), c.root))
		require.Equal(t, map[string]string{
			externals.FileName:   broken,
			"keep.txt":           "keep\n",
			"vendor/engine/file": "parent copy\n",
		}, c.working())
	})
}

func TestUpdate_ForcedDeltaFetchesAMissingStoredExternalsFile(t *testing.T) {
	server := newDeltaServer(t)
	server.head("main", server.commit(declaringTree))
	c := newBoundaryClone(t, server)
	require.NoError(t, os.Remove(c.path(externals.FileName)))

	server.head("main", server.commit(withFile(declaringTree, "keep.txt", "keep 2\n")))
	require.NoError(t, c.update(true).Run(context.Background(), c.root))

	require.True(t, server.calls[len(server.calls)-1].delta)
	require.Equal(t, outsideEngine(withFile(declaringTree, "keep.txt", "keep 2\n")), c.working())
}

func TestSyncBoundaries(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{externals.FileName: "disk/ext ../x commit=4fz1k9q2ab\n"})
	ctx := context.Background()

	set, err := syncBoundaries(ctx, nil, nil, root, clientDomain.ChunkScope{}, nil, false)
	require.NoError(t, err)
	require.Empty(t, set.Declared(), "a target without the file declares nothing")

	ext := &materializedFile{Path: externals.FileName}
	set, err = syncBoundaries(ctx, nil, nil, root, clientDomain.ChunkScope{}, ext, true)
	require.NoError(t, err)
	require.Equal(t, []string{"disk/ext"}, set.Declared(), "a file the disk holds is read there")

	big := &materializedFile{Path: externals.FileName, SizeBytes: maxExternalsFileBytes + 1}
	set, err = syncBoundaries(ctx, nil, nil, root, clientDomain.ChunkScope{}, big, false)
	require.NoError(t, err)
	require.Empty(t, set.Declared(), "an oversized file declares nothing and is not fetched")
}

// failingChunkCache has no chunk and refuses to store one.
type failingChunkCache struct{}

func (failingChunkCache) LoadChunk(serverDomain.Hash) ([]byte, error) {
	return nil, os.ErrNotExist
}
func (failingChunkCache) StoreChunks([]*serverDomain.ChunkData) error { return errors.New("disk full") }

func TestFetchFileContent(t *testing.T) {
	content := declaredEngine
	hash, chunks, stored, encoding := testEncodedFile(t, externals.FileName, content)
	f := materializedFromTree(externals.FileName, &serverDomain.File{Name: externals.FileName, Mode: 2, SizeBytes: int64(len(content)), Encoding: encoding, Hash: hash, Chunks: chunks})
	ctx := context.Background()

	t.Run("downloads and caches", func(t *testing.T) {
		dl := &recordingDownloader{data: stored}
		lr := localrepo.NewLocalRepo()
		t.Cleanup(func() { _ = lr.Close() })
		require.NoError(t, lr.Init(t.TempDir()))
		got, err := fetchFileContent(ctx, dl, lr, clientDomain.ChunkScope{}, f)
		require.NoError(t, err)
		require.Equal(t, content, string(got))
		require.Len(t, dl.requested, len(chunks))
		missing, err := lr.MissingChunks(f.ChunkHashes)
		require.NoError(t, err)
		require.Empty(t, missing, "the chunks are cached for the plan")

		// A second read comes from the cache alone.
		dl.requested = nil
		got, err = fetchFileContent(ctx, dl, lr, clientDomain.ChunkScope{}, f)
		require.NoError(t, err)
		require.Equal(t, content, string(got))
		require.Empty(t, dl.requested)
	})
	t.Run("without a cache", func(t *testing.T) {
		got, err := fetchFileContent(ctx, &recordingDownloader{data: stored}, nil, clientDomain.ChunkScope{}, f)
		require.NoError(t, err)
		require.Equal(t, content, string(got))
	})
	t.Run("download fails", func(t *testing.T) {
		_, err := fetchFileContent(ctx, &recordingDownloader{data: stored, failErr: errors.New("offline")}, nil, clientDomain.ChunkScope{}, f)
		require.Error(t, err)
	})
	t.Run("cache store fails", func(t *testing.T) {
		_, err := fetchFileContent(ctx, &recordingDownloader{data: stored}, failingChunkCache{}, clientDomain.ChunkScope{}, f)
		require.ErrorContains(t, err, "disk full")
	})
	t.Run("length mismatch", func(t *testing.T) {
		short := f
		short.SizeBytes++
		_, err := fetchFileContent(ctx, &recordingDownloader{data: stored}, nil, clientDomain.ChunkScope{}, short)
		require.ErrorContains(t, err, "content length mismatch")
	})
	t.Run("undecodable chunk", func(t *testing.T) {
		raw := []byte("not zstd")
		h := chunker.Sum(raw)
		bad := materializedFile{Path: externals.FileName, Encoding: chunker.EncodingZstd, SizeBytes: 3, ChunkHashes: []serverDomain.Hash{h}}
		_, err := fetchFileContent(ctx, &recordingDownloader{data: map[serverDomain.Hash][]byte{h: raw}}, nil, clientDomain.ChunkScope{}, bad)
		require.ErrorContains(t, err, "decode chunk")
	})
	t.Run("an update fails when the fetch fails", func(t *testing.T) {
		root := t.TempDir()
		lr := localrepo.NewLocalRepo()
		t.Cleanup(func() { _ = lr.Close() })
		require.NoError(t, lr.Init(root))
		tree := &serverDomain.TreeNode{Name: "root", FileChildren: []*serverDomain.File{{Name: externals.FileName, Mode: 2, SizeBytes: int64(len(content)), Encoding: encoding, Hash: hash, Chunks: chunks}}}
		err := syncWorkingCopy(ctx, &recordingDownloader{data: stored, failErr: errors.New("offline")}, lr, root, tree, clientDomain.ChunkScope{})
		require.Error(t, err)
		require.NoFileExists(t, filepath.Join(root, externals.FileName))
	})
}

func TestReleasedDeclarations(t *testing.T) {
	require.Equal(t, []string{"a", "c"}, releasedDeclarations([]string{"a", "b", "c"}, []string{"b", "d"}))
	require.Nil(t, releasedDeclarations(nil, []string{"x"}))
}

// snapshotOnlyRepo hides the range scan, so trackedUnder reads the snapshot.
type snapshotOnlyRepo struct{ workingCopyLocalRepo }

func TestTrackedUnder(t *testing.T) {
	snap := &clientDomain.Snapshot{Files: []clientDomain.SnapshotFile{{Path: "a/x"}, {Path: "ab/y"}, {Path: "a/b/z"}, {Path: "a"}}}
	rows, err := trackedUnder(nil, "a", snap)
	require.NoError(t, err)
	require.Equal(t, []clientDomain.SnapshotFile{{Path: "a/x"}, {Path: "a/b/z"}}, rows)

	fx := newShelfFixture(t, map[string]string{"a/x": "x\n", "b/y": "y\n"})
	rows, err = trackedUnder(snapshotOnlyRepo{fx.lr}, "a", nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "a/x", rows[0].Path)
	rows, err = trackedUnder(fx.lr, "a", nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
}
