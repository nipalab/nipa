package usecase

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/diff"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/provenance"
	"github.com/nipalab/nipa/internal/snow"
)

// newRootedClone is a working copy of the deltaServer's project showing its
// src/ folder as the root (nipa clone --root src), with sparse prefixes
// relative to that root, synced to the base commit as a clone leaves it.
func newRootedClone(t *testing.T, server *deltaServer, sparse ...string) (*deltaClone, string) {
	t.Helper()
	base := server.commit(deltaBaseFiles)
	server.head("main", base)
	c := &deltaClone{t: t, root: t.TempDir(), lr: localrepo.NewLocalRepo(), server: server}
	t.Cleanup(func() {
		_ = c.lr.Close()
		domain.SetWorkingRoot(c.root, domain.WorkingRoot{})
	})
	require.NoError(t, c.lr.Init(c.root))
	wr, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	require.NoError(t, c.lr.SetWorkingRoot(wr))
	require.NoError(t, c.lr.SaveConfig(domain.Config{Url: deltaURL, Branch: "main", Sparse: wr.SparseToServer(sparse)}))
	require.NoError(t, c.update(false).Run(context.Background(), c.root))
	server.calls = nil
	return c, base
}

func (c *deltaClone) write(p, content string) {
	c.t.Helper()
	require.NoError(c.t, os.MkdirAll(filepath.Dir(c.path(p)), 0o755))
	require.NoError(c.t, os.WriteFile(c.path(p), []byte(content), 0o644))
}

func (c *deltaClone) trackedPaths() []string {
	c.t.Helper()
	snap, err := c.lr.Snapshot()
	require.NoError(c.t, err)
	var out []string
	for _, f := range snap.Files {
		out = append(out, f.Path)
	}
	sort.Strings(out)
	return out
}

func (c *deltaClone) wc() *WorkingCopy {
	c.t.Helper()
	wc, err := NewWorkingCopy(c.lr, c.root)
	require.NoError(c.t, err)
	return wc
}

func TestRooted_SyncPlacesTheRootAtTheWorkingCopy(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))

	require.Equal(t, map[string]string{
		"main.go":     deltaBaseFiles["src/main.go"],
		"util.go":     deltaBaseFiles["src/util.go"],
		"pkg/deep.go": deltaBaseFiles["src/pkg/deep.go"],
	}, c.working(), "server src/x is disk x, nothing outside src/ is written")
	require.Equal(t, []string{"src/main.go", "src/pkg/deep.go", "src/util.go"}, c.trackedPaths(), "rows keep server paths")
	cfg, err := c.lr.LoadConfig()
	require.NoError(t, err)
	require.Equal(t, "src", cfg.Root)
	require.Equal(t, []string{"src"}, cfg.Sparse, "to the server a re-rooted clone is a sparse checkout of its root")
}

func TestRooted_UpdateAppliesADeltaInsideTheRoot(t *testing.T) {
	server := newDeltaServer(t)
	c, _ := newRootedClone(t, server)
	next := server.commit(deltaNextFiles)
	server.head("main", next)

	require.NoError(t, c.update(false).Run(context.Background(), c.root))
	require.Equal(t, map[string]string{
		"main.go":     deltaNextFiles["src/main.go"],
		"pkg/deep.go": deltaNextFiles["src/pkg/deep.go"],
		"gen/api.go":  deltaNextFiles["src/gen/api.go"],
	}, c.working())
	require.Equal(t, []string{"src/gen/api.go", "src/main.go", "src/pkg/deep.go"}, c.trackedPaths())
	require.Len(t, server.calls, 1)
	require.True(t, server.calls[0].delta)
	require.Equal(t, []string{"src"}, server.calls[0].paths)
}

func TestRooted_UpdateRefusesToReplaceALocalChange(t *testing.T) {
	server := newDeltaServer(t)
	c, _ := newRootedClone(t, server)
	server.head("main", server.commit(deltaNextFiles))
	c.write("main.go", "mine\n")

	err := c.update(false).Run(context.Background(), c.root)
	require.Error(t, err)
	data, rerr := os.ReadFile(c.path("main.go"))
	require.NoError(t, rerr)
	require.Equal(t, "mine\n", string(data))
}

func TestRooted_StatusShowsDiskPathsAndTheRoot(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	c.write("main.go", "changed\n")
	c.write("new.txt", "new\n")
	require.NoError(t, os.Remove(c.path("util.go")))

	st, err := c.wc().Status(context.Background())
	require.NoError(t, err)
	require.Equal(t, "src", st.Root)
	require.Equal(t, []string{"main.go"}, st.Modified)
	require.Equal(t, []string{"new.txt"}, st.Untracked)
	require.Equal(t, []string{"util.go"}, st.Missing)
}

func TestRooted_AddAndPushSendServerPaths(t *testing.T) {
	c, base := newRootedClone(t, newDeltaServer(t))
	c.write("main.go", "changed\n")
	c.write("lib/new.txt", "new\n")
	require.NoError(t, os.Remove(c.path("util.go")))

	wc := c.wc()
	require.NoError(t, wc.Add(context.Background(), []string{"main.go", "lib", "util.go"}, AddOptions{NoProvenance: true}))
	staged, err := c.lr.ListStaged()
	require.NoError(t, err)
	sort.Strings(staged)
	require.Equal(t, []string{"src/lib/new.txt", "src/main.go", "src/util.go"}, staged, "staged rows are server paths")

	st, err := wc.Status(context.Background())
	require.NoError(t, err)
	sort.Strings(st.Staged)
	require.Equal(t, []string{"lib/new.txt", "main.go"}, st.Staged)
	require.Equal(t, []string{"lib/new.txt"}, st.Added)
	require.Equal(t, []string{"util.go"}, st.Deleted)

	plan, err := newTestPush(t, c.lr, &rootedPushClient{}).Plan(context.Background(), c.root)
	require.NoError(t, err)
	var planned []string
	for _, ch := range plan.Changes {
		planned = append(planned, ch.Path)
	}
	sort.Strings(planned)
	require.Equal(t, []string{"lib/new.txt", "main.go", "util.go"}, planned, "the plan shows disk paths")

	next := map[string]string{}
	for p, content := range deltaBaseFiles {
		next[p] = content
	}
	next["src/main.go"] = "changed\n"
	next["src/lib/new.txt"] = "new\n"
	delete(next, "src/util.go")
	client := &rootedPushClient{server: c.server, next: next}
	require.NoError(t, newTestPush(t, c.lr, client).Run(context.Background(), c.root, "msg"))
	var sent []string
	for _, f := range client.files {
		sent = append(sent, f.Path)
	}
	sort.Strings(sent)
	require.Equal(t, []string{"src/lib/new.txt", "src/main.go"}, sent)
	require.Equal(t, []string{"src/util.go"}, client.removed)
	require.Equal(t, base, client.base, "the push is based on the synced commit")
	require.Equal(t, []string{"src/lib/new.txt", "src/main.go", "src/pkg/deep.go"}, c.trackedPaths())
}

// rootedPushClient records a push and answers it with the commit next on the
// deltaServer, whose manifest the client fetches after the push.
type rootedPushClient struct {
	server  *deltaServer
	next    map[string]string
	files   []*serverDomain.PushFile
	removed []string
	base    string
	err     error
}

func (c *rootedPushClient) Connect(context.Context, string) error { return nil }

func (c *rootedPushClient) Push(_ context.Context, _, _, _, _, _ string, files []*serverDomain.PushFile, removed []string, _, baseCommitID string) (*serverDomain.PushResult, error) {
	c.files, c.removed, c.base = files, removed, baseCommitID
	if c.err != nil {
		return nil, c.err
	}
	id := c.server.commit(c.next)
	c.server.head("main", id)
	commit, err := snow.ParseBase36(id)
	if err != nil {
		return nil, err
	}
	return &serverDomain.PushResult{CommitID: commit, TreeHash: c.server.manifest(id, nil).Hash}, nil
}

func (c *rootedPushClient) UploadChunks(_ context.Context, _ domain.ChunkScope, chunks []*serverDomain.ChunkData, _ ...func(*serverDomain.ChunkData)) (int, int, error) {
	return len(chunks), 0, nil
}

func (c *rootedPushClient) GetTreeNodeManifest(_ context.Context, _, _, branch string, paths []string) (*serverDomain.TreeNode, error) {
	return c.server.manifest(c.server.branches[branch], paths), nil
}

func TestRooted_RestorePutsTheSyncedVersionBack(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	c.write("main.go", "changed\n")
	require.NoError(t, os.Remove(c.path("pkg/deep.go")))

	require.NoError(t, c.wc().Restore(context.Background(), []string{"main.go", "pkg"}))
	require.Equal(t, deltaBaseFiles["src/main.go"], c.working()["main.go"])
	require.Equal(t, deltaBaseFiles["src/pkg/deep.go"], c.working()["pkg/deep.go"])
}

func TestRooted_ShelveRoundTrip(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	c.write("main.go", "shelved\n")
	wc := c.wc()
	sh := NewShelve(c.lr, wc, c.root)

	shelf, err := sh.Create(context.Background(), ShelveOptions{Name: "wip", Paths: []string{"main.go"}})
	require.NoError(t, err)
	require.Len(t, shelf.Entries, 1)
	require.Equal(t, "main.go", shelf.Entries[0].Path, "shelf entries are shown as disk paths")
	require.Equal(t, deltaBaseFiles["src/main.go"], c.working()["main.go"], "the change is put back")

	list, err := sh.List()
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "main.go", list[0].Entries[0].Path)

	_, diffs, err := sh.Show(shelf.ID)
	require.NoError(t, err)
	require.Len(t, diffs, 1)
	require.Equal(t, "main.go", diffs[0].Change.Path)

	res, err := sh.Apply(context.Background(), shelf.ID, false)
	require.NoError(t, err)
	require.Empty(t, res.Conflicts)
	require.Equal(t, "shelved\n", c.working()["main.go"])
}

func TestRooted_DiffShowsDiskPaths(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	c.write("main.go", "changed\n")

	files, err := NewDiff(nil, nil, c.lr).Run(context.Background(), c.root, nil, DiffOptions{})
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "main.go", files[0].Change.Path)

	files, err = NewDiff(nil, nil, c.lr).Run(context.Background(), c.root, nil, DiffOptions{Paths: []string{"pkg"}})
	require.NoError(t, err)
	require.Empty(t, files, "a filter is relative to the root")
}

func TestRooted_LockMapsThePathToTheServer(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	client := &stubLockClient{lockResult: &domain.FileLock{Path: "src/main.go"}}
	locks := newTestFileLockUsecase(t, c.lr, client)

	_, err := locks.Lock(context.Background(), c.root, "main.go", LockOptions{})
	require.NoError(t, err)
	require.Equal(t, "src/main.go", client.lockPath)
	require.NoError(t, locks.Unlock(context.Background(), c.root, "./pkg/deep.go", ""))
	require.Equal(t, "src/pkg/deep.go", client.unlockPath)
}

func TestRooted_MergeAndRevertAreRefused(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	auth := NewAuth(nil, &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: signTestToken(t, "secret")}}, nil)

	_, err := NewMerge(auth, nil, c.lr, nil).Run(context.Background(), c.root, "feature", MergeOptions{})
	require.ErrorContains(t, err, `merging in a re-rooted clone (root "src/") is not supported`)
	_, err = NewRevert(auth, nil, c.lr, nil).Run(context.Background(), c.root, "abc", RevertOptions{})
	require.ErrorContains(t, err, `reverting in a re-rooted clone (root "src/") is not supported`)
}

func TestRooted_SparseIsRelativeToTheRoot(t *testing.T) {
	server := newDeltaServer(t)
	c, _ := newRootedClone(t, server, "pkg")
	require.Equal(t, map[string]string{"pkg/deep.go": deltaBaseFiles["src/pkg/deep.go"]}, c.working())

	u := c.update(false)
	require.NoError(t, u.SetSparse(c.root, nil))
	cfg, err := c.lr.LoadConfig()
	require.NoError(t, err)
	require.Equal(t, []string{"src"}, cfg.Sparse, "no prefix is the whole root")
	require.NoError(t, u.SetSparse(c.root, []string{"./pkg/"}))
	cfg, err = c.lr.LoadConfig()
	require.NoError(t, err)
	require.Equal(t, []string{"src/pkg"}, cfg.Sparse)
}

func TestRooted_TheRootIsFixed(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	other, err := domain.NewWorkingRoot("docs")
	require.NoError(t, err)
	require.ErrorContains(t, c.lr.SetWorkingRoot(other), "fixed when cloning")
}

func TestRooted_WritesOutsideTheRootAreRefused(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))

	_, err := diskName(c.root, "docs/guide.md")
	require.ErrorContains(t, err, "outside the working copy root")
	_, err = diskName(c.root, "src")
	require.Error(t, err, "the root folder itself is no file")
	require.Equal(t, filepath.Join(c.root, ".nipa", outsideRootDir, "docs", "guide.md"), diskPath(c.root, "docs/guide.md"))
	require.Error(t, checkWriteInsideRoot(c.root, "docs/guide.md"))
	require.NoError(t, checkWriteInsideRoot(c.root, "src/main.go"))
	assert.False(t, belowRoot(c.root, "src"))
	assert.True(t, belowRoot(c.root, "src/pkg"))
}

func TestRootHelpers(t *testing.T) {
	root := t.TempDir()
	wr, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)

	// The identity first: everything as it was.
	assert.Equal(t, []string{"a", ""}, rootTargets(root, []string{"a", ""}))
	assert.Nil(t, rootFilters(root, nil))
	assert.Equal(t, "docs/a", displayPath(root, "docs/a"))
	in := []diff.FileDiff{{Change: diff.Change{Path: "src/a"}}}
	assert.Equal(t, "src/a", displayDiffs(root, in)[0].Change.Path)

	domain.SetWorkingRoot(root, wr)
	t.Cleanup(func() { domain.SetWorkingRoot(root, domain.WorkingRoot{}) })
	assert.Equal(t, []string{"src/a", "src", "", "../x"}, rootTargets(root, []string{"a", ".", "", "../x"}))
	assert.Equal(t, []string{"src"}, rootFilters(root, nil))
	assert.Equal(t, []string{"src/pkg", "src/x"}, rootFilters(root, []string{"./pkg/", `x`}))
	assert.Equal(t, "/docs/a", displayPath(root, "docs/a"))
	assert.Equal(t, []string{"a", "/docs/b"}, displayPaths(root, []string{"src/a", "docs/b"}))
	assert.Nil(t, displayPaths(root, nil))
	out := displayDiffs(root, []diff.FileDiff{{Change: diff.Change{
		Path: "src/new", Old: diff.Entry{Path: "src/old"}, New: diff.Entry{Path: "src/new"},
	}}})
	assert.Equal(t, "new", out[0].Change.Path)
	assert.Equal(t, "old", out[0].Change.Old.Path)
	assert.Equal(t, "new", out[0].Change.New.Path)
	assert.Equal(t, "a", serverRel(root, "a")[len("src/"):])
}

func TestRefusePartialCheckout(t *testing.T) {
	nu := &domain.NipaUrl{}
	require.NoError(t, refusePartialCheckout(&domain.Config{}, nu, "merging"))
	require.ErrorContains(t, refusePartialCheckout(&domain.Config{Sparse: []string{"a"}}, nu, "merging"), "sparse or subdirectory")
	require.ErrorContains(t, refusePartialCheckout(&domain.Config{}, &domain.NipaUrl{Path: "a"}, "reverting"), "sparse or subdirectory")
	err := refusePartialCheckout(&domain.Config{Root: "src", Sparse: []string{"src"}}, nu, "merging")
	require.ErrorContains(t, err, `root "src/"`)
}

func TestOverwrittenPathsIn_MapsARootedStatus(t *testing.T) {
	root := t.TempDir()
	wr, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	domain.SetWorkingRoot(root, wr)
	t.Cleanup(func() { domain.SetWorkingRoot(root, domain.WorkingRoot{}) })

	snapshot := &domain.Snapshot{Files: []domain.SnapshotFile{{Path: "src/a.txt", Hash: serverDomain.Hash{1}}}}
	tree := &serverDomain.TreeNode{Name: "root", TreeChildren: []*serverDomain.TreeNode{{
		Name: "src", FileChildren: []*serverDomain.File{{Name: "a.txt", Hash: serverDomain.Hash{2}}},
	}}}
	st := &domain.Status{Modified: []string{"a.txt"}}
	require.Equal(t, []string{"a.txt"}, OverwrittenPathsIn(root, snapshot, tree, st, false))
	require.Equal(t, []string{"a.txt"}, st.Modified, "the caller's status is not changed")
	require.Empty(t, OverwrittenPathsIn(t.TempDir(), snapshot, tree, st, false), "without a root the paths are server paths")
}

func TestRepo_CloneRooted_StreamsTheRoot(t *testing.T) {
	tree, data, _ := cloneFixture(t)
	// What the server sends for the prefix assets/deep: that folder alone.
	assets := tree.TreeChildren[0]
	assets.FileChildren = nil
	tree.FileChildren, tree.TreeChildren = nil, []*serverDomain.TreeNode{assets}
	repo, remote, lr := streamedCloneRepo(t, tree, data)
	target := filepath.Join(t.TempDir(), "rooted")
	t.Cleanup(func() { domain.SetWorkingRoot(target, domain.WorkingRoot{}) })

	require.NoError(t, repo.CloneRooted(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", "/assets/", []string{"deep"}, target))
	require.Equal(t, []string{"assets/deep"}, remote.manifestPaths, "sparse prefixes are relative to the root")
	require.Equal(t, map[string]string{"deep/x.bin": "x1x2x3x4", "deep/notes.txt": "deep notes"}, readWorkingFiles(t, target))
	snap, err := lr.Snapshot()
	require.NoError(t, err)
	require.Len(t, snap.Files, 2)
	require.Equal(t, "assets/deep/notes.txt", snap.Files[0].Path, "rows keep server paths")
	wr, err := lr.WorkingRoot()
	require.NoError(t, err)
	require.Equal(t, "assets", wr.Prefix())
	cfg, err := lr.LoadConfig()
	require.NoError(t, err)
	require.Equal(t, "assets", cfg.Root)
	require.Equal(t, []string{"assets/deep"}, cfg.Sparse)
}

func TestRepo_CloneRooted_TreeClone(t *testing.T) {
	server := newDeltaServer(t)
	head := server.commit(deltaBaseFiles)
	server.head("main", head)
	id, err := snow.ParseBase36(head)
	require.NoError(t, err)
	client := &deltaRepoClient{stubRepoInterface: &stubRepoInterface{branch: &serverDomain.Branch{Name: "main", CommitID: &id}}, deltaServer: server}
	lr := localrepo.NewLocalRepo()
	t.Cleanup(func() { _ = lr.Close() })
	auth := NewAuth(nil, &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: signTestToken(t, "secret")}}, nil)
	target := filepath.Join(t.TempDir(), "clone")
	t.Cleanup(func() { domain.SetWorkingRoot(target, domain.WorkingRoot{}) })

	require.NoError(t, NewRepo(auth, client, lr).CloneRooted(context.Background(), deltaURL, "example.com", "org", "project", "main", "src", nil, target))
	require.Equal(t, map[string]string{
		"main.go":     deltaBaseFiles["src/main.go"],
		"util.go":     deltaBaseFiles["src/util.go"],
		"pkg/deep.go": deltaBaseFiles["src/pkg/deep.go"],
	}, readWorkingFiles(t, target))
	require.Equal(t, []string{"src"}, server.calls[0].paths)
}

func TestRepo_CloneRooted_Refusals(t *testing.T) {
	tree, data, _ := cloneFixture(t)
	repo, _, _ := streamedCloneRepo(t, tree, data)
	ctx := context.Background()

	err := repo.CloneRooted(ctx, "http://example.com/org/project/src", "example.com", "org", "project", "main", "src", nil, filepath.Join(t.TempDir(), "a"))
	require.ErrorContains(t, err, "--root cannot be combined with a path in the URL")
	err = repo.CloneRooted(ctx, "http://example.com/org/project", "example.com", "org", "project", "main", "../up", nil, filepath.Join(t.TempDir(), "b"))
	require.Error(t, err)
	err = repo.CloneRooted(ctx, "http://example.com/org/project", "example.com", "org", "project", "main", ".nipa", nil, filepath.Join(t.TempDir(), "c"))
	require.ErrorContains(t, err, ".nipa")

	stubbed := NewRepo(NewAuth(nil, &stubSecureStorage{}, nil), &stubRepoInterface{}, &stubLocalRepo{})
	err = stubbed.CloneRooted(ctx, "http://example.com/org/project", "example.com", "org", "project", "main", "src", nil, filepath.Join(t.TempDir(), "d"))
	require.ErrorContains(t, err, "cannot hold a working root")
}

func TestRooted_ProvenanceIsOff(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	_, err := c.wc().SetProvenance(context.Background(), "main.go", ProvenanceInput{})
	require.ErrorContains(t, err, "re-rooted working copy")
	f, err := LoadProvenance(c.root)
	require.NoError(t, err)
	require.Nil(t, f)
	require.ErrorContains(t, SaveProvenance(c.root, provenance.New()), "re-rooted working copy")
	_, err = os.Stat(filepath.Join(c.root, provenance.FileName))
	require.ErrorIs(t, err, os.ErrNotExist, "nothing is written into the root folder")
	require.NoError(t, RefuseRootedProvenance(t.TempDir()), "an ordinary clone may record provenance")
}

func TestRooted_ReadBlobUsesThePathOfTheWorkingCopy(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	c.write("main.go", "working\n")
	d := NewDiff(nil, nil, c.lr)

	read := func(req BlobRequest) (diff.Entry, string) {
		t.Helper()
		var entry diff.Entry
		var body []byte
		require.NoError(t, d.ReadBlob(context.Background(), c.root, req, func(e diff.Entry, r io.Reader) error {
			entry = e
			var err error
			body, err = io.ReadAll(r)
			return err
		}))
		return entry, string(body)
	}
	_, body := read(BlobRequest{Path: "main.go", Source: BlobWorking})
	require.Equal(t, "working\n", body)
	entry, body := read(BlobRequest{Path: "main.go", Source: BlobSnapshot})
	require.Equal(t, deltaBaseFiles["src/main.go"], body)
	require.Equal(t, "main.go", entry.Path)
}

func TestRepo_CloneRooted_RefusesAFileOutsideTheRoot(t *testing.T) {
	tree, data, _ := cloneFixture(t)
	repo, _, _ := streamedCloneRepo(t, tree, data)
	target := filepath.Join(t.TempDir(), "rooted")
	t.Cleanup(func() { domain.SetWorkingRoot(target, domain.WorkingRoot{}) })

	// A server that answers more than the root is asked for never gets a
	// file written outside the working copy.
	err := repo.CloneRooted(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", "assets", nil, target)
	require.ErrorContains(t, err, "outside the working copy root")
}

func TestRooted_ShelveMessagesNameWorkingCopyPaths(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	sh := NewShelve(c.lr, c.wc(), c.root)
	ctx := context.Background()

	c.write("main.go", "shelved\n")
	shelf, err := sh.Create(ctx, ShelveOptions{Name: "wip", Paths: []string{"main.go"}})
	require.NoError(t, err)
	c.write("main.go", "dirty\n")
	_, err = sh.Apply(ctx, shelf.ID, false)
	require.ErrorContains(t, err, "local changes to main.go would be overwritten")
	require.NotContains(t, err.Error(), "src/")

	require.NoError(t, c.lr.SaveShelfState(&domain.ShelfState{
		ShelfID: shelf.ID, ShelfName: "wip", Keep: true,
		Conflicts: []string{"src/main.go", "src/util.go"}, ConflictBinary: []string{"src/main.go"},
	}))
	_, err = sh.Continue()
	var derr *domain.Error
	require.ErrorAs(t, err, &derr)
	require.Equal(t, "main.go is still unresolved; pick a side first", derr.Message)
	require.Equal(t, "nipa shelve resolve main.go --theirs", derr.Action, "the hint is a command that works here")

	c.write("util.go", "<<<<<<< ours\na\n=======\nb\n>>>>>>> theirs\n")
	require.NoError(t, c.lr.SaveShelfState(&domain.ShelfState{
		ShelfID: shelf.ID, ShelfName: "wip", Keep: true,
		Conflicts: []string{"src/main.go", "src/util.go"}, ConflictBinary: []string{"src/main.go"}, Resolved: []string{"src/main.go"},
	}))
	_, err = sh.Continue()
	require.ErrorContains(t, err, "util.go")
	require.NotContains(t, err.Error(), "src/util.go")
}

func TestRooted_BlobErrorsNameWorkingCopyPaths(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	d := NewDiff(nil, nil, c.lr)
	ctx := context.Background()

	_, err := d.StatBlob(ctx, c.root, BlobRequest{Source: BlobSnapshot, Path: "nope.go"})
	require.ErrorIs(t, err, ErrFileMissing)
	require.EqualError(t, err, "nope.go is not tracked")

	c.write("main.go", "shelved\n")
	shelf, err := NewShelve(c.lr, c.wc(), c.root).Create(ctx, ShelveOptions{Name: "wip", Paths: []string{"main.go"}})
	require.NoError(t, err)
	err = d.ReadBlob(ctx, c.root, BlobRequest{Source: BlobShelf, Revision: shelf.ID, Path: "util.go"}, func(diff.Entry, io.Reader) error { return nil })
	require.ErrorIs(t, err, ErrFileMissing)
	require.ErrorContains(t, err, "util.go is not in this side of shelf")
	require.NotContains(t, err.Error(), "src/")
	_, err = d.StatBlob(ctx, c.root, BlobRequest{Source: BlobShelf, Revision: shelf.ID, Path: "util.go"})
	require.ErrorContains(t, err, "util.go is not in this side of shelf")
	require.NotContains(t, err.Error(), "src/")
}

func TestDisplayMissing(t *testing.T) {
	missing := missingFile("src/a.go is not tracked")
	require.EqualError(t, displayMissing(missing, "src/a.go", "a.go"), "a.go is not tracked")
	require.EqualError(t, missing, "src/a.go is not tracked", "the original error is not changed")
	require.Same(t, missing, displayMissing(missing, "a.go", "a.go"), "no root, nothing to map")
	other := errors.New("src/a.go is not tracked")
	require.Same(t, other, displayMissing(other, "src/a.go", "a.go"), "only missing-file errors are rewritten")
	unrelated := missingFile("src/b.go is not tracked")
	require.Same(t, unrelated, displayMissing(unrelated, "src/a.go", "a.go"), "a message about another path stays")
	require.NoError(t, displayMissing(nil, "src/a.go", "a.go"))
}

// rootedAt registers root as a re-rooted working copy of src/.
func rootedAt(t *testing.T, root string) {
	t.Helper()
	wr, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	domain.SetWorkingRoot(root, wr)
	t.Cleanup(func() { domain.SetWorkingRoot(root, domain.WorkingRoot{}) })
}

func TestRooted_PushRefusalsNameWorkingCopyPaths(t *testing.T) {
	root := t.TempDir()
	rootedAt(t, root)

	err := stagedClashError(root, []stagedClash{{path: "src/a", staged: true, left: []string{"src/a/x", "docs/y"}}})
	var derr *domain.Error
	require.ErrorAs(t, err, &derr)
	require.Contains(t, derr.Message, `"a" is staged as a file, but the tracked files below it are not staged for deletion: a/x, /docs/y`)
	require.Equal(t, "nipa add a", derr.Action)
	err = stagedClashError(root, []stagedClash{{path: "src/b", below: "src/b/c"}})
	require.ErrorContains(t, err, `"b/c" is staged below "b"`)

	err = nameCollisionError("push", root, [][]string{{"src/Foo.png", "src/foo.png"}})
	require.ErrorAs(t, err, &derr)
	require.NotContains(t, derr.Message, "src/")
	require.Equal(t, "nipa add Foo.png", derr.Action)

	writeRepoFile(t, root, "a.txt", "abc")
	_, _, err = scanPushFile(stagedFile{path: "src/a.txt", root: root, info: fileStat{size: 99}, cfg: chunker.DefaultConfig}, newPlanCollector(), false)
	require.ErrorAs(t, err, &derr)
	require.Equal(t, `file "a.txt" changed while reading`, derr.Message)
	require.Equal(t, "nipa add a.txt", derr.Action)
}

func TestRooted_RequestReleaseNamesTheGivenPath(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	client := &stubRequestClient{stubLockClient: &stubLockClient{}}
	_, _, err := newTestFileLockUsecase(t, c.lr, client).RequestRelease(context.Background(), c.root, "main.go", "", "")
	require.EqualError(t, err, "main.go is not locked")
}

func TestRooted_RevisionRestoreMissingNamesTheGivenPath(t *testing.T) {
	fx := newRevisionFixture(t, map[string]string{}, map[string]string{"src/a.txt": "old\n"})
	wr, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	require.NoError(t, fx.lr.SetWorkingRoot(wr))
	t.Cleanup(func() { domain.SetWorkingRoot(fx.root, domain.WorkingRoot{}) })

	err = fx.run(t, "nope.txt", fx.commit)
	require.ErrorIs(t, err, ErrFileMissing)
	require.ErrorContains(t, err, "nope.txt does not exist in")
	require.NotContains(t, err.Error(), "src/")
}

func TestRooted_RestoreShelveAndSwapMessagesNameWorkingCopyPaths(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	ctx := context.Background()

	err := c.wc().Restore(ctx, []string{"nope.go"})
	require.EqualError(t, err, `path "nope.go" is not tracked`)
	err = restoreError(c.root, &materializeError{path: "src/a.bin", err: errors.New("boom")})
	require.EqualError(t, err, "restore a.bin: boom")
	require.Equal(t, ".", c.wc().showTarget("src"), "the working-copy folder itself")

	_, err = NewShelve(c.lr, c.wc(), c.root).Create(ctx, ShelveOptions{Name: "wip", Paths: []string{"main.go"}})
	require.EqualError(t, err, "main.go has no changes to shelve")

	err = swapConflictError(c.root, []swapBlocker{{"src/a/x", "untracked or kept file where a folder is needed"}, {"docs/y", "locally changed"}})
	require.ErrorContains(t, err, "\n  /docs/y (locally changed)\n  a/x (untracked or kept file where a folder is needed)")
}

func TestRooted_LockPinWarningNamesTheWorkingCopyPath(t *testing.T) {
	root := t.TempDir()
	rootedAt(t, root)
	local := lockTestLocalRepo()
	local.pinErr = errors.New("disk full")
	client := &stubLockClient{lockResult: &domain.FileLock{Path: "src/a.bin"}}
	lock, err := newTestFileLockUsecase(t, local, client).Lock(context.Background(), root, "a.bin", LockOptions{})
	require.NoError(t, err)
	require.Equal(t, "src/a.bin", client.lockPath, "the lock and the pin keep the server path")
	require.Contains(t, lock.Warning, "the old version of a.bin was not kept locally")
}

func TestServerMessageInRoot(t *testing.T) {
	root := t.TempDir()
	plain := &domain.Error{Code: 409, Message: `binary file "src/a.bin" requires a lock; run ` + "`nipa lock src/a.bin`" + ` first`}
	require.Same(t, error(plain), serverMessageInRoot(root, plain), "no root: unchanged")
	require.NoError(t, serverMessageInRoot(root, nil))

	rootedAt(t, root)
	got := serverMessageInRoot(root, plain)
	var derr *domain.Error
	require.ErrorAs(t, got, &derr)
	require.Equal(t, 409, derr.Code, "the code is kept")
	require.Equal(t, `binary file "a.bin" requires a lock; run `+"`nipa lock a.bin`"+` first`, derr.Message)
	require.ErrorIs(t, got, plain, "the server error stays in the chain")

	other := &domain.Error{Code: 400, Message: `path "docs/x" (srcfoo/y) is outside; mysrc/z`}
	require.Same(t, error(other), serverMessageInRoot(root, other), "nothing of the root: unchanged")
	raw := errors.New(`"src/a"`)
	require.Same(t, raw, serverMessageInRoot(root, raw), "not a domain error: unchanged")
	require.Equal(t, "no lock on 'b' in (c)", stripRootPrefix("no lock on 'src/b' in (src/c)", "src/"))
	require.Equal(t, "x", stripRootPrefix("src/x", "src/"))
}

func TestRooted_PushAndLockServerErrorsNameWorkingCopyPaths(t *testing.T) {
	c, _ := newRootedClone(t, newDeltaServer(t))
	c.write("main.go", "changed\n")
	require.NoError(t, c.wc().Add(context.Background(), []string{"main.go"}, AddOptions{NoProvenance: true}))
	client := &rootedPushClient{server: c.server, err: &domain.Error{Code: 409, Message: `binary file "src/main.go" requires a lock; run ` + "`nipa lock src/main.go`" + ` first`}}
	err := newTestPush(t, c.lr, client).Run(context.Background(), c.root, "msg")
	require.EqualError(t, err, `binary file "main.go" requires a lock; run `+"`nipa lock main.go`"+` first`)

	locks := newTestFileLockUsecase(t, c.lr, &stubLockClient{
		lockErr:   &domain.Error{Code: 409, Message: `"src/main.go" is already locked by bob`},
		unlockErr: &domain.Error{Code: 404, Message: `no lock on "src/pkg/deep.go" in branch main`},
	})
	_, err = locks.Lock(context.Background(), c.root, "main.go", LockOptions{})
	require.EqualError(t, err, `"main.go" is already locked by bob`)
	err = locks.Unlock(context.Background(), c.root, "pkg/deep.go", "")
	require.EqualError(t, err, `no lock on "pkg/deep.go" in branch main`)
}

func TestRooted_StagedPathErrorsNameWorkingCopyPaths(t *testing.T) {
	root := t.TempDir()
	rootedAt(t, root)
	_, _, err := classifyStaged(root, []string{"src/gone.txt"}, map[string]domain.SnapshotFile{})
	require.EqualError(t, err, `staged file "gone.txt" does not exist`)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "fifo"), 0o755))
	symlinkOrSkip(t, filepath.Join(root, "fifo"), filepath.Join(root, "link"))
	_, _, err = classifyStaged(root, []string{"src/link"}, map[string]domain.SnapshotFile{})
	require.EqualError(t, err, `"link" is not a regular file`)
}
