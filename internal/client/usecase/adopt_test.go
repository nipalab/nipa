package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treedelta"
)

const adoptURL = "http://example.com/org/project"

// adoptText is a server file whose chunks are the client's own encoding of
// content, so hashing an identical local file gives the same file hash.
func adoptText(t *testing.T, data map[serverDomain.Hash][]byte, name, content string) *serverDomain.File {
	t.Helper()
	hash, chunks, stored, encoding := testEncodedFile(t, name, content)
	for h, b := range stored {
		data[h] = b
	}
	return &serverDomain.File{Name: name, Mode: 2, SizeBytes: int64(len(content)), Encoding: encoding, Hash: hash, Chunks: chunks}
}

// adoptFixture is a remote tree with files the folder will hold identically,
// differently, not at all, and a folder the folder already has.
func adoptFixture(t *testing.T) (*serverDomain.TreeNode, map[serverDomain.Hash][]byte) {
	t.Helper()
	data := map[serverDomain.Hash][]byte{}
	tree := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1},
		FileChildren: []*serverDomain.File{
			adoptText(t, data, "same.txt", "identical content\n"),
			adoptText(t, data, "diff.txt", "remote content\n"),
			adoptText(t, data, "new.txt", "only on the server\n"),
		},
		TreeChildren: []*serverDomain.TreeNode{
			{Name: "fresh", Hash: serverDomain.Hash{2}, TreeChildren: []*serverDomain.TreeNode{
				{Name: "deep", Hash: serverDomain.Hash{3}, FileChildren: []*serverDomain.File{adoptText(t, data, "a.txt", "deep remote file\n")}},
			}},
			{Name: "keep", Hash: serverDomain.Hash{4}, FileChildren: []*serverDomain.File{adoptText(t, data, "remote.txt", "remote in an existing folder\n")}},
		},
	}
	return tree, data
}

// adoptFolder is the local folder of the fixture.
func adoptFolder(t *testing.T) (string, map[string]string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "work")
	local := map[string]string{
		"same.txt":       "identical content\n",
		"diff.txt":       "my local edit\n",
		"local.txt":      "only here\n",
		"keep/local.txt": "mine too\n",
	}
	writeTree(t, root, local)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "empty"), 0o755))
	return root, local
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	}
}

// adoptRepos returns a Repo over a real local repository, streamed or not.
func adoptRepos(t *testing.T, streamed bool, tree *serverDomain.TreeNode, data map[serverDomain.Hash][]byte, head *snow.ID) (*Repo, *stubRepoInterface, *streamingRepoInterface, *localrepo.LocalRepo) {
	t.Helper()
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: signTestToken(t, "secret")}}
	base := &stubRepoInterface{branch: &serverDomain.Branch{Name: "main", CommitID: head}, defaultBranch: &serverDomain.Branch{Name: "main", CommitID: head}, manifest: tree, download: data}
	lr := localrepo.NewLocalRepo()
	t.Cleanup(func() { _ = lr.Close() })
	if !streamed {
		return NewRepo(NewAuth(nil, storage, nil), base, lr), base, nil, lr
	}
	remote := &streamingRepoInterface{stubRepoInterface: base, view: []byte("view-1"), downloader: &recordingDownloader{data: data}}
	return NewRepo(NewAuth(nil, storage, nil), remote, lr), base, remote, lr
}

func adoptStatus(t *testing.T, lr *localrepo.LocalRepo, root string) *domain.Status {
	t.Helper()
	wc, err := NewWorkingCopy(lr, root)
	require.NoError(t, err)
	st, err := wc.Status(context.Background())
	require.NoError(t, err)
	return st
}

func forBothTransports(t *testing.T, fn func(t *testing.T, streamed bool)) {
	for _, streamed := range []bool{true, false} {
		name := "tree"
		if streamed {
			name = "streamed"
		}
		t.Run(name, func(t *testing.T) { fn(t, streamed) })
	}
}

func TestRepo_Adopt_MergesWithTheFolder(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		// One file per batch: the absent files land across several batches.
		withCloneBatches(t, 1, 1000)
		tree, data := adoptFixture(t)
		head := snow.ID(42)
		repo, _, remote, lr := adoptRepos(t, streamed, tree, data, &head)
		root, local := adoptFolder(t)
		prog := &stubProgress{}

		require.NoError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "", root, prog))

		got := readWorkingFiles(t, root)
		for p, content := range local {
			require.Equal(t, content, got[p], "%s is untouched", p)
		}
		require.Equal(t, "only on the server\n", got["new.txt"])
		require.Equal(t, "deep remote file\n", got["fresh/deep/a.txt"])
		require.Equal(t, "remote in an existing folder\n", got["keep/remote.txt"])
		require.DirExists(t, filepath.Join(root, "empty"))
		if streamed {
			require.Equal(t, treedelta.Target{CommitID: head.Base36()}, remote.target)
			require.Len(t, prog.starts, 1, "one download run over all batches")
			require.True(t, prog.endCalled)
		}

		// Only the written files carry a fingerprint: the skipped ones are
		// hashed by status instead of trusted as the remote content.
		stats, err := lr.LoadStatCache()
		require.NoError(t, err)
		require.Len(t, stats, 3)
		for _, p := range []string{"new.txt", "fresh/deep/a.txt", "keep/remote.txt"} {
			require.Contains(t, stats, p)
		}

		cfg, err := lr.LoadConfig()
		require.NoError(t, err)
		require.Equal(t, adoptURL, cfg.Url)
		require.Equal(t, "main", cfg.Branch)
		commit, err := lr.LoadCommit()
		require.NoError(t, err)
		require.Equal(t, head.Base36(), commit.CommitID)
		snap, err := lr.Snapshot()
		require.NoError(t, err)
		require.Len(t, snap.Files, 5)

		for range 2 {
			// The second run trusts the fingerprints the first one saved.
			st := adoptStatus(t, lr, root)
			require.Equal(t, []string{"diff.txt"}, st.Modified)
			require.Equal(t, []string{"keep/local.txt", "local.txt"}, st.Untracked)
			require.Empty(t, st.Missing)
		}
	})
}

func TestRepo_Adopt_EmptyProject(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		repo, base, remote, lr := adoptRepos(t, streamed, nil, nil, nil)
		root, local := adoptFolder(t)

		require.NoError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "dev", root))
		require.Equal(t, "dev", base.branchName)
		if streamed {
			require.Equal(t, treedelta.Target{Branch: "dev"}, remote.target, "a branch without commits is asked by name")
		}
		require.Equal(t, local, readWorkingFiles(t, root))
		snap, err := lr.Snapshot()
		require.NoError(t, err)
		require.Empty(t, snap.Files)
		commit, err := lr.LoadCommit()
		require.NoError(t, err)
		require.Empty(t, commit.CommitID)
		cfg, err := lr.LoadConfig()
		require.NoError(t, err)
		require.Equal(t, "dev", cfg.Branch)

		st := adoptStatus(t, lr, root)
		require.Empty(t, st.Modified)
		require.Equal(t, []string{"diff.txt", "keep/local.txt", "local.txt", "same.txt"}, st.Untracked)
	})
}

func TestRepo_Adopt_RefusesFileFolderClashesBeforeWriting(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		data := map[serverDomain.Hash][]byte{}
		tree := &serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1},
			FileChildren: []*serverDomain.File{
				adoptText(t, data, "aaa-new.txt", "would be written"),
				adoptText(t, data, "b.txt", "remote file, local folder"),
			},
			TreeChildren: []*serverDomain.TreeNode{
				{Name: "assets", Hash: serverDomain.Hash{2}, FileChildren: []*serverDomain.File{adoptText(t, data, "x.txt", "below a local file")}},
			},
		}
		head := snow.ID(7)
		repo, _, _, _ := adoptRepos(t, streamed, tree, data, &head)
		root := filepath.Join(t.TempDir(), "work")
		writeTree(t, root, map[string]string{"assets": "a local file", "b.txt/inner.txt": "a local folder"})

		err := repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root)
		require.ErrorContains(t, err, `"assets", "b.txt" are a file on one side and a folder on the other`)
		require.ErrorContains(t, err, "Nothing was written")
		require.NoDirExists(t, filepath.Join(root, ".nipa"))
		require.Equal(t, map[string]string{"assets": "a local file", "b.txt/inner.txt": "a local folder"}, readWorkingFiles(t, root))
	})
}

func TestAdoption_RefuseClashesListsAtMostTwenty(t *testing.T) {
	a := newAdoption("work")
	require.NoError(t, a.refuseClashes())
	a.clashes = []string{"one"}
	require.ErrorContains(t, a.refuseClashes(), `"one" is a file`)
	a.clashes = nil
	for i := range 25 {
		a.clashes = append(a.clashes, fmt.Sprintf("p%02d", i))
	}
	err := a.refuseClashes()
	require.ErrorContains(t, err, `"p19" (and 5 more) are`)
	require.NotContains(t, err.Error(), `"p20"`)
}

func TestRepo_Adopt_RefusesTargets(t *testing.T) {
	repo, base, _, _ := adoptRepos(t, true, nil, nil, nil)
	dir := t.TempDir()

	err := repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "", filepath.Join(dir, "missing"))
	require.ErrorContains(t, err, "does not exist")

	file := filepath.Join(dir, "file.txt")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
	err = repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "", file)
	require.ErrorContains(t, err, "not a directory")

	wc := filepath.Join(dir, "wc")
	writeTree(t, wc, map[string]string{".nipa/keep": "metadata", "a.txt": "a"})
	err = repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "", wc)
	var userErr *domain.Error
	require.ErrorAs(t, err, &userErr)
	require.Equal(t, 400, userErr.Code)
	require.ErrorContains(t, err, "already a nipa working copy")
	require.FileExists(t, filepath.Join(wc, ".nipa", "keep"), "an existing .nipa is left alone")
	require.Empty(t, base.branchName, "nothing was asked of the server")
}

func TestRepo_Adopt_BranchAndLoginFailures(t *testing.T) {
	root := t.TempDir()
	repo, base, _, _ := adoptRepos(t, true, nil, nil, nil)
	base.defaultErr = errors.New("no default")
	require.EqualError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "", root), "no default")
	base.branchErr = errors.New("no such branch")
	require.EqualError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "x", root), "no such branch")
	require.NoDirExists(t, filepath.Join(root, ".nipa"))

	wantErr := errors.New("login failed")
	auth := NewAuth(&stubLoginExecutor{usernameErr: wantErr}, &stubSecureStorage{loadErr: errors.New("none")}, &stubUserInput{username: "u", password: "p"})
	err := NewRepo(auth, base, localrepo.NewLocalRepo()).Adopt(context.Background(), adoptURL, "example.com", "org", "project", "", root)
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Adopt_ManifestFailureLeavesTheFolderAsItWas(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		tree, data := adoptFixture(t)
		head := snow.ID(42)
		repo, base, remote, _ := adoptRepos(t, streamed, tree, data, &head)
		if streamed {
			remote.streamErr = errors.New("stream cut")
		} else {
			base.manifestErr = errors.New("stream cut")
		}
		root, local := adoptFolder(t)
		require.EqualError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root), "stream cut")
		require.NoDirExists(t, filepath.Join(root, ".nipa"))
		require.Equal(t, local, readWorkingFiles(t, root))
		require.DirExists(t, filepath.Join(root, "empty"))
	})
}

func TestRepo_Adopt_DownloadFailureRemovesOnlyWhatItWrote(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		withCloneBatches(t, 1, 1000)
		tree, data := adoptFixture(t)
		// keep/remote.txt is the last file streamed: by then the earlier
		// batches wrote new.txt and fresh/deep/a.txt.
		failOn := tree.TreeChildren[1].FileChildren[0].Chunks[0].Hash
		head := snow.ID(42)
		repo, base, remote, _ := adoptRepos(t, streamed, tree, data, &head)
		if streamed {
			remote.failOn = failOn
		} else {
			base.downloadErr = errors.New("connection reset")
		}
		root, local := adoptFolder(t)

		err := repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root)
		require.ErrorContains(t, err, "connection reset")
		require.NoDirExists(t, filepath.Join(root, ".nipa"))
		require.Equal(t, local, readWorkingFiles(t, root), "only the files that were there before are left")
		require.NoDirExists(t, filepath.Join(root, "fresh"), "the folders it created are gone")
		require.DirExists(t, filepath.Join(root, "keep"))
		require.DirExists(t, filepath.Join(root, "empty"), "an empty folder that was there stays")
	})
}

func TestRepo_Adopt_FailureAfterWritingRollsBack(t *testing.T) {
	tree, data := adoptFixture(t)
	head := snow.ID(42)
	repo, base, _, _ := adoptRepos(t, false, tree, data, &head)
	root, local := adoptFolder(t)
	// A local repository that fails at the very end, after every write.
	repo.localRepo = failingCommitRepo{repo.localRepo.(*localrepo.LocalRepo)}
	err := repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root)
	require.EqualError(t, err, "disk full")
	require.NotEmpty(t, base.downloaded)
	require.NoDirExists(t, filepath.Join(root, ".nipa"))
	require.Equal(t, local, readWorkingFiles(t, root))
	require.NoDirExists(t, filepath.Join(root, "fresh"))
}

type failingCommitRepo struct{ *localrepo.LocalRepo }

func (failingCommitRepo) SaveCommit(string, string) error { return errors.New("disk full") }

type failingTreeRepo struct{ *localrepo.LocalRepo }

func (failingTreeRepo) SaveSyncedTree(*serverDomain.TreeNode, string, []string) error {
	return errors.New("disk full")
}

func TestRepo_Adopt_SaveTreeFailureRollsBack(t *testing.T) {
	tree, data := adoptFixture(t)
	head := snow.ID(42)
	repo, _, _, _ := adoptRepos(t, false, tree, data, &head)
	root, local := adoptFolder(t)
	repo.localRepo = failingTreeRepo{repo.localRepo.(*localrepo.LocalRepo)}
	require.EqualError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root), "disk full")
	require.NoDirExists(t, filepath.Join(root, ".nipa"))
	require.Equal(t, local, readWorkingFiles(t, root))
}

func TestRepo_Adopt_RefusesUnsafeRemotePaths(t *testing.T) {
	data := map[serverDomain.Hash][]byte{}
	tree := &serverDomain.TreeNode{Name: "root", FileChildren: []*serverDomain.File{adoptText(t, data, "..", "escape")}}
	head := snow.ID(1)
	for _, streamed := range []bool{true, false} {
		repo, _, _, _ := adoptRepos(t, streamed, tree, data, &head)
		root := t.TempDir()
		err := repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root)
		require.ErrorContains(t, err, "unsafe path")
		require.NoDirExists(t, filepath.Join(root, ".nipa"))
	}
}

func TestRepo_Adopt_StubRepositoryErrors(t *testing.T) {
	tree, data := adoptFixture(t)
	head := snow.ID(42)
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: signTestToken(t, "secret")}}
	remote := &stubRepoInterface{branch: &serverDomain.Branch{Name: "main", CommitID: &head}, manifest: tree, download: data}
	for name, local := range map[string]*stubLocalRepo{
		"init":   {initErr: errors.New("boom")},
		"config": {configErr: errors.New("boom")},
	} {
		t.Run(name, func(t *testing.T) {
			root, files := adoptFolder(t)
			err := NewRepo(NewAuth(nil, storage, nil), remote, local).Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root)
			require.EqualError(t, err, "boom")
			got := readWorkingFiles(t, root)
			for p, content := range files {
				require.Equal(t, content, got[p])
			}
			require.NotContains(t, got, "new.txt")
		})
	}
}

func TestStoredBytes(t *testing.T) {
	require.Equal(t, int64(7), storedBytes(&materializedFile{SizeBytes: 7}))
	require.Equal(t, int64(5), storedBytes(&materializedFile{SizeBytes: 9, ChunkSizes: []int64{2, 3}}))
}
