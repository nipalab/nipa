package usecase

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
)

func (fx *extFixture) file() string {
	fx.t.Helper()
	data, err := os.ReadFile(filepath.Join(fx.root, externals.FileName))
	require.NoError(fx.t, err)
	return string(data)
}

func (fx *extFixture) staged() []string {
	fx.t.Helper()
	lr := localrepo.NewLocalRepo()
	defer func() { _ = lr.Close() }()
	require.NoError(fx.t, lr.Init(fx.root))
	staged, err := lr.ListStaged()
	require.NoError(fx.t, err)
	return staged
}

func infoByPath(infos []clientDomain.ExternalInfo) map[string]clientDomain.ExternalInfo {
	out := map[string]clientDomain.ExternalInfo{}
	for _, i := range infos {
		out[i.Path] = i
	}
	return out
}

func TestExternalsList_States(t *testing.T) {
	fx := newExtFixture(t, strings.Join([]string{
		"ok ../ok commit=1",
		"moved ../moved commit=2",
		"missing ../missing commit=3",
		"opt ../opt commit=4 optional",
		"denied ../denied commit=5",
		"broken ../broken commit=6",
		"float ../float branch=main float",
		"other ../other commit=7",
		"later ../later commit=8",
		"docs/x ../x commit=9",
		"rooted ../rooted commit=10 root=src",
	}, "\n")+"\n")
	fx.setConfig(func(cfg *clientDomain.Config) {
		cfg.Sparse = []string{"ok", "moved", "missing", "opt", "denied", "broken", "float", "other", "later", "rooted"}
	})
	fx.ops.fail["clone denied"] = &clientDomain.Error{Code: 403, Message: "no permission"}
	fx.ops.fail["clone broken"] = errors.New("disk full")
	_, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, "missing")))
	fx.moveNested("moved", "22")
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, "other")))
	require.NoError(t, fx.ops.clone(context.Background(), externalClone{
		res: externals.Resolved{URL: "http://example.com/org/somewhere", Project: "somewhere"}, target: filepath.Join(fx.root, "other"),
	}))
	fx.write(strings.Replace(fx.file(), "commit=8", "commit=88", 1))

	infos, warnings, err := fx.x.List(context.Background(), fx.root, ExternalsListOptions{})
	require.NoError(t, err)
	require.Empty(t, warnings)
	got := infoByPath(infos)
	states := map[string]string{}
	for p, i := range got {
		states[p] = i.State
	}
	require.Equal(t, map[string]string{
		"ok": clientDomain.ExternalStateOK, "moved": clientDomain.ExternalStateMoved,
		"missing": clientDomain.ExternalStateMissing, "opt": clientDomain.ExternalStateOptional,
		"denied": clientDomain.ExternalStateNoAccess, "broken": clientDomain.ExternalStateError,
		"float": clientDomain.ExternalStateNotPinned, "other": clientDomain.ExternalStateError,
		"later": clientDomain.ExternalStateOutOfDate, "docs/x": clientDomain.ExternalStateOutsideSparse,
		"rooted": clientDomain.ExternalStateOK,
	}, states)
	require.Equal(t, "1", got["ok"].CheckedOut)
	require.Equal(t, "commit 1", got["ok"].Head)
	require.Equal(t, "commit 1", got["ok"].Pin())
	require.Equal(t, "branch main (floating)", got["float"].Pin())
	require.Equal(t, "http://example.com/org/ok", got["ok"].Resolved)
	require.Contains(t, got["other"].Detail, "somewhere")
	require.Equal(t, "no permission", got["denied"].Detail)
	require.Equal(t, "", clientDomain.ExternalInfo{}.Pin())
	require.Equal(t, `tag v1`, clientDomain.ExternalInfo{Tag: "v1"}.Pin())

	// --status reports local changes.
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "ok", "new.txt"), []byte("x"), 0o644))
	infos, _, err = fx.x.List(context.Background(), fx.root, ExternalsListOptions{Status: true})
	require.NoError(t, err)
	got = infoByPath(infos)
	require.Equal(t, clientDomain.ExternalStateModified, got["ok"].State)
	require.Equal(t, []string{"new.txt"}, got["ok"].Status.Untracked)
	require.Equal(t, clientDomain.ExternalStateNotPinned, got["float"].State)
}

func TestExternalsList_NestedAndFileErrors(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=1\nbad ../bad commit=2\n")
	fx.ops.files["engine"] = map[string]string{externals.FileName: "core ../core commit=3 future=1\n"}
	fx.ops.files["bad"] = map[string]string{externals.FileName: "<<<<<<< x\n"}
	_, _ = fx.sync(ExternalsSyncOptions{})
	infos, warnings, err := fx.x.List(context.Background(), fx.root, ExternalsListOptions{})
	require.NoError(t, err)
	got := infoByPath(infos)
	require.Equal(t, clientDomain.ExternalStateOK, got["engine/core"].State)
	require.Equal(t, clientDomain.ExternalStateError, got["bad/"+externals.FileName].State)
	require.Len(t, warnings, 1)
	require.True(t, strings.HasPrefix(warnings[0], "engine/"))

	fx.write("garbage\n")
	_, _, err = fx.x.List(context.Background(), fx.root, ExternalsListOptions{})
	require.Error(t, err)

	fx.write("x ../x commit=1\n")
	fx.setConfig(func(cfg *clientDomain.Config) { cfg.Url = "not a url" })
	infos, _, err = fx.x.List(context.Background(), fx.root, ExternalsListOptions{})
	require.NoError(t, err)
	require.Equal(t, clientDomain.ExternalStateError, infos[0].State)
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.Equal(t, ExternalFailed, results[0].Action)
}

func TestUnpinnedAndCheckExternalsFile(t *testing.T) {
	root := t.TempDir()
	require.Nil(t, UnpinnedExternals(root))
	require.NoError(t, CheckExternalsFile(root))
	require.NoError(t, os.WriteFile(filepath.Join(root, externals.FileName), []byte("a ../a commit=1\nb ../b tag=v1\nc ../c branch=main float\n"), 0o644))
	require.Equal(t, []string{"b", "c"}, UnpinnedExternals(root))
	require.NoError(t, os.WriteFile(filepath.Join(root, externals.FileName), []byte("a ../a branch=main\n"), 0o644))
	require.Nil(t, UnpinnedExternals(root))
	err := CheckExternalsFile(root)
	require.Error(t, err)
	var de *clientDomain.Error
	require.ErrorAs(t, err, &de)
	require.Equal(t, 400, de.Code)

	require.Error(t, checkStagedExternals(root, []stagedFile{{path: externals.FileName}}))
	require.NoError(t, checkStagedExternals(root, []stagedFile{{path: "x"}}))
	require.ErrorContains(t, checkStagedExternals(root, []stagedFile{{path: externals.FileName}}), "cannot push: .nipaexternals:1")
	dir := filepath.Join(root, "sub")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, externals.FileName), 0o755))
	require.Error(t, checkStagedExternals(dir, []stagedFile{{path: externals.FileName}}))
}

func TestExternalsAdd(t *testing.T) {
	fx := newExtFixture(t, "# shared code\nengine ../engine commit=1\n")
	fx.ops.heads["ui"] = "77"
	fx.ops.tags["v3"] = "33"
	ctx := context.Background()

	e, results, err := fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "Packages/ui", URL: "../ui", Sparse: []string{}}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, "77", e.Commit)
	require.Equal(t, "main", e.Branch)
	require.Equal(t, map[string]string{"Packages/ui": ExternalCloned}, actions(results))
	require.Equal(t, "# shared code\nengine ../engine commit=1\nPackages/ui ../ui commit=77 branch=main\n", fx.file())
	require.Equal(t, []string{externals.FileName}, fx.staged())
	require.Equal(t, "77", fx.state().Entries["Packages/ui"].CheckedOut)
	require.Nil(t, fx.nested("engine"), "the other entries are not synced by add")

	e, _, err = fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "tagged", URL: "../ui", Tag: "v3"}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, "33", e.Commit)
	require.Equal(t, "v3", e.Tag)

	e, _, err = fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "lib", URL: "../lib", Float: true}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.True(t, e.Float)
	require.Equal(t, "main", e.Branch)
	require.Empty(t, e.Commit)

	e, _, err = fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "opt", URL: "../opt", Commit: "9", Optional: true, Root: "src", Sparse: []string{"a"}}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, "9", e.Commit)
	require.NotNil(t, fx.nested("opt"), "adding an optional entry checks it out")
	require.Equal(t, "src", fx.nested("opt").cfg.Root)

	for _, tc := range []struct {
		req  ExternalAddRequest
		want string
	}{
		{ExternalAddRequest{Path: "x", URL: "../x", Tag: "v1", Commit: "1"}, "--tag cannot be combined"},
		{ExternalAddRequest{Path: "x", URL: "../x", Float: true, Commit: "1"}, "--float follows a branch head"},
		{ExternalAddRequest{Path: "engine", URL: "../x"}, "already an external"},
		{ExternalAddRequest{Path: "engine/sub", URL: "../x"}, "inside external"},
		{ExternalAddRequest{Path: "../x", URL: "../x"}, ".."},
		{ExternalAddRequest{Path: "y", URL: "nope:/"}, ""},
	} {
		_, _, err := fx.x.Add(ctx, fx.root, tc.req, ExternalsSyncOptions{})
		require.Error(t, err, tc.req.Path)
		require.ErrorContains(t, err, tc.want)
	}

	fx.ops.heads["empty"] = ""
	_, _, err = fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "e", URL: "../empty"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "has no commit to pin")
	fx.ops.fail["tag gone"] = errors.New("no tag")
	_, _, err = fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "g", URL: "../gone", Tag: "v1"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "no tag")
	fx.ops.fail["branch-head gone"] = errors.New("no branch")
	_, _, err = fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "g", URL: "../gone"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "no branch")
}

func TestExternalsAdd_RefusesTrackedDetachedAndAdoptsCopy(t *testing.T) {
	fx := newExtFixture(t, "")
	ctx := context.Background()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(fx.root))
	require.NoError(t, lr.SaveTree(&serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1}, TreeChildren: []*serverDomain.TreeNode{
		{Name: "src", Hash: serverDomain.Hash{2}, FileChildren: []*serverDomain.File{{Name: "a.c", Hash: serverDomain.Hash{4}, Mode: 2}}},
	}}))
	require.NoError(t, lr.Close())
	_, _, err := fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "src", URL: "../x", Commit: "1"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "the parent tracks files under src")

	// A copy already at the path is adopted when it is of the project.
	require.NoError(t, fx.ops.clone(ctx, externalClone{res: externals.Resolved{URL: "http://example.com/org/x", Project: "x"}, target: filepath.Join(fx.root, "lib")}))
	_, results, err := fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "lib", URL: "../x", Commit: "100"}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, ExternalUpToDate, results[0].Action)

	fx.setConfig(func(cfg *clientDomain.Config) {
		cfg.Head = &clientDomain.HeadRef{Kind: clientDomain.HeadKindTag, Name: "v1"}
	})
	_, _, err = fx.x.Add(ctx, fx.root, ExternalAddRequest{Path: "y", URL: "../y", Commit: "1"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "HEAD is detached")
	_, err = fx.x.Remove(ctx, fx.root, "lib", false)
	require.ErrorContains(t, err, "HEAD is detached")
	_, err = fx.x.Pin(ctx, fx.root, nil)
	require.ErrorContains(t, err, "HEAD is detached")
	_, err = fx.x.Bump(ctx, fx.root, nil, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "HEAD is detached")
}

func TestExternalsRemove(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1 # first\ntwo ../two commit=2\nthree ../three commit=3\nfour ../four commit=4 optional\n")
	fx.mustSync(ExternalsSyncOptions{})
	ctx := context.Background()
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "two", "edit.txt"), []byte("x"), 0o644))

	r, err := fx.x.Remove(ctx, fx.root, "one", false)
	require.NoError(t, err)
	require.Equal(t, ExternalRemoved, r.Action)
	require.NoDirExists(t, filepath.Join(fx.root, "one"))
	r, err = fx.x.Remove(ctx, fx.root, "two", false)
	require.NoError(t, err)
	require.Equal(t, ExternalKept, r.Action)
	require.Contains(t, r.Detail, "local changes")
	r, err = fx.x.Remove(ctx, fx.root, "three", true)
	require.NoError(t, err)
	require.Equal(t, ExternalKept, r.Action)
	require.DirExists(t, filepath.Join(fx.root, "three"))
	r, err = fx.x.Remove(ctx, fx.root, "four", false)
	require.NoError(t, err)
	require.Equal(t, ExternalRemoved, r.Action)
	require.Equal(t, "", fx.file())
	require.Empty(t, fx.state().Entries)
	require.Equal(t, []string{externals.FileName}, fx.staged())

	_, err = fx.x.Remove(ctx, fx.root, "nope", false)
	require.ErrorContains(t, err, "not an external")
	_, err = fx.x.Remove(ctx, fx.root, "", false)
	require.Error(t, err)
}

func TestExternalsPin(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=1 branch=main\nlib ../lib branch=dev float\nui ../ui tag=v1\nmissing ../m commit=1 optional\n")
	fx.ops.tags["v1"] = "40"
	fx.mustSync(ExternalsSyncOptions{})
	ctx := context.Background()
	fx.moveNested("engine", "2")

	results, err := fx.x.Pin(ctx, fx.root, []string{"engine", "lib", "ui"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"engine": ExternalPinned, "lib": ExternalPinned, "ui": ExternalPinned}, actions(results))
	require.Equal(t, "engine ../engine commit=2 branch=main\nlib ../lib commit=100 branch=dev\nui ../ui commit=40 tag=v1\nmissing ../m commit=1 optional\n", fx.file())
	require.Equal(t, "2", fx.state().Entries["engine"].CheckedOut)
	require.Equal(t, []string{externals.FileName}, fx.staged())

	// The state records the pin as applied: the next sync leaves them.
	fx.ops.reset()
	sync := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalUpToDate, actions(sync)["engine"])
	require.Empty(t, fx.ops.networkCalls())

	results, err = fx.x.Pin(ctx, fx.root, nil)
	var se *ExternalsSyncError
	require.ErrorAs(t, err, &se)
	require.Equal(t, ExternalAlreadyPinned, actions(results)["engine"])
	require.Equal(t, ExternalFailed, actions(results)["missing"])

	// A copy that left its tag loses the tag; one on a branch fills branch=.
	fx.ops.edit(filepath.Join(fx.root, "ui"), func(cfg *clientDomain.Config) string { cfg.Head = nil; cfg.Branch = "rel"; return "41" })
	fx.write("ui ../ui commit=40 tag=v1\n")
	results, err = fx.x.Pin(ctx, fx.root, nil)
	require.NoError(t, err)
	require.Equal(t, ExternalPinned, results[0].Action)
	require.Equal(t, "ui ../ui commit=41 branch=rel\n", fx.file())

	// A pending merge is refused.
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(filepath.Join(fx.root, "ui")))
	require.NoError(t, lr.SaveMergeState(&clientDomain.MergeState{}))
	require.NoError(t, lr.Close())
	_, err = fx.x.Pin(ctx, fx.root, nil)
	require.ErrorContains(t, err, "pending merge")
	_, err = fx.x.Pin(ctx, fx.root, []string{"nope"})
	require.ErrorContains(t, err, "not an external")
}

func TestExternalsRemove_FailedDeletionKeepsEntry(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\n")
	fx.mustSync(ExternalsSyncOptions{})
	// A copy whose status cannot be read fails the removal.
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "one", ".nipa", "config"), []byte("{"), 0o644))
	_, err := fx.x.Remove(context.Background(), fx.root, "one", false)
	require.Error(t, err)
	require.Equal(t, "one ../one commit=1\n", fx.file())
	require.Empty(t, fx.staged())
	require.Contains(t, fx.state().Entries, "one")
}

func TestExternalsPin_KeepsPendingSparseChange(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1 sparse=a\n")
	fx.mustSync(ExternalsSyncOptions{})
	ctx := context.Background()
	target := filepath.Join(fx.root, "one")

	// sparse= changes, then pin runs before any sync: the state keeps the
	// applied set, so the change is still pending for list and sync.
	fx.moveNested("one", "2")
	fx.write("one ../one commit=1 sparse=b\n")
	_, err := fx.x.Pin(ctx, fx.root, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, fx.state().Entries["one"].Sparse)
	infos, _, err := fx.x.List(ctx, fx.root, ExternalsListOptions{})
	require.NoError(t, err)
	require.Equal(t, clientDomain.ExternalStateOutOfDate, infos[0].State)

	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalUpdated, results[0].Action)
	require.Equal(t, []string{"b"}, fx.ops.sparse[target])
	require.Equal(t, []string{"b"}, fx.state().Entries["one"].Sparse)

	// An entry the state never knew records no sparse set.
	fx2 := newExtFixture(t, "one ../one commit=1 sparse=a\n")
	require.NoError(t, fx2.ops.clone(ctx, externalClone{res: externals.Resolved{URL: "http://example.com/org/one", Project: "one"}, target: filepath.Join(fx2.root, "one")}))
	_, err = fx2.x.Pin(ctx, fx2.root, nil)
	require.NoError(t, err)
	require.Empty(t, fx2.state().Entries["one"].Sparse)
}

func TestExternalsPin_WrongRoot(t *testing.T) {
	fx := newExtFixture(t, "ui ../ui commit=1 root=src\n")
	ctx := context.Background()
	require.NoError(t, fx.ops.clone(ctx, externalClone{res: externals.Resolved{URL: "http://example.com/org/ui", Project: "ui"}, target: filepath.Join(fx.root, "ui")}))
	results, err := fx.x.Pin(ctx, fx.root, nil)
	require.Error(t, err)
	require.ErrorContains(t, results[0].Err, "holds a working copy of http://example.com/org/ui, not http://example.com/org/ui (root src)")
	require.Empty(t, fx.state().Entries)
}

func TestExternalsList_SparseOnlyChangeIsOutOfDate(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1 sparse=a\n")
	fx.mustSync(ExternalsSyncOptions{})
	fx.write("one ../one commit=1 sparse=b\n")
	infos, _, err := fx.x.List(context.Background(), fx.root, ExternalsListOptions{})
	require.NoError(t, err)
	require.Equal(t, clientDomain.ExternalStateOutOfDate, infos[0].State)
	require.Contains(t, infos[0].Detail, "sparse set changed")

	fx.mustSync(ExternalsSyncOptions{})
	infos, _, err = fx.x.List(context.Background(), fx.root, ExternalsListOptions{})
	require.NoError(t, err)
	require.Equal(t, clientDomain.ExternalStateOK, infos[0].State)
}

func TestExternalsPin_WrongProjectAndNoCommit(t *testing.T) {
	fx := newExtFixture(t, "a ../a commit=1\nb ../b commit=1\n")
	ctx := context.Background()
	require.NoError(t, fx.ops.clone(ctx, externalClone{res: externals.Resolved{URL: "http://example.com/org/zzz", Project: "zzz"}, target: filepath.Join(fx.root, "a")}))
	require.NoError(t, fx.ops.clone(ctx, externalClone{res: externals.Resolved{URL: "http://example.com/org/b", Project: "b"}, target: filepath.Join(fx.root, "b")}))
	fx.ops.edit(filepath.Join(fx.root, "b"), func(*clientDomain.Config) string { return "" })
	results, err := fx.x.Pin(ctx, fx.root, nil)
	require.Error(t, err)
	require.ErrorContains(t, results[0].Err, "holds a working copy")
	require.ErrorContains(t, results[1].Err, "no commit checked out")
}

func TestExternalsBump(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=1 branch=main tag=v1\nlib ../lib branch=main float\nplain ../plain commit=1\nsame ../same commit=100 branch=main\n")
	fx.ops.tags["v1"] = "1"
	fx.mustSync(ExternalsSyncOptions{})
	fx.ops.heads["engine"] = "5"
	ctx := context.Background()

	results, err := fx.x.Bump(ctx, fx.root, nil, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, ExternalPinned, results[0].Action)
	require.Equal(t, "pinned to 5 (head of main)", results[0].Message())
	require.Equal(t, ExternalAlreadyPinned, results[1].Action)
	require.Equal(t, ExternalSwitched, results[2].Action, "the bumped external is synced")
	require.Equal(t, "5", fx.nested("engine").commitID())
	require.Contains(t, fx.file(), "engine ../engine commit=5 branch=main\n")
	require.Equal(t, []string{externals.FileName}, fx.staged())

	results, err = fx.x.Bump(ctx, fx.root, []string{"lib", "plain"}, ExternalsSyncOptions{})
	var se *ExternalsSyncError
	require.ErrorAs(t, err, &se)
	require.Len(t, se.Failed, 2)
	require.Len(t, results, 2)

	fx.ops.fail["branch-head same"] = errors.New("offline")
	_, err = fx.x.Bump(ctx, fx.root, []string{"same"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "offline")
	fx.ops.heads["same"] = ""
	delete(fx.ops.fail, "branch-head same")
	_, err = fx.x.Bump(ctx, fx.root, []string{"same"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "has no commit")
	_, err = fx.x.Bump(ctx, fx.root, []string{"nope"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "not an external")

	// A failing sync after the bump is reported, the file stays bumped.
	fx.ops.heads["same"] = "200"
	fx.ops.fail["switch-commit same"] = errors.New("local changes")
	results, err = fx.x.Bump(ctx, fx.root, []string{"same"}, ExternalsSyncOptions{})
	require.ErrorAs(t, err, &se)
	require.Equal(t, ExternalFailed, results[len(results)-1].Action)
	require.Contains(t, fx.file(), "same ../same commit=200 branch=main")
}

func TestExternalsEdit_ReRootedRefused(t *testing.T) {
	fx := newExtFixture(t, "")
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(fx.root))
	wr, err := clientDomain.NewWorkingRoot("src")
	require.NoError(t, err)
	require.NoError(t, lr.SetWorkingRoot(wr))
	require.NoError(t, lr.Close())
	t.Cleanup(func() { clientDomain.SetWorkingRoot(fx.root, clientDomain.WorkingRoot{}) })
	_, err = fx.x.Pin(context.Background(), fx.root, nil)
	require.ErrorContains(t, err, "re-rooted")
}

func TestExternalsEdit(t *testing.T) {
	fx := newExtFixture(t, "# shared\nengine ../engine commit=1 branch=main future=x # pinned\nopt ../opt commit=4 optional\nlast ../last commit=2\n")
	fx.ops.tags["v2"] = "22"
	fx.ops.heads["engine"] = "50"
	fx.mustSync(ExternalsSyncOptions{})
	ctx := context.Background()

	// A tag: the commit it names is recorded, unknown options are kept, the
	// other lines stay as they were and the copy is switched.
	e, results, err := fx.x.Edit(ctx, fx.root, ExternalAddRequest{Path: "engine", URL: "../engine", Tag: "v2"}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, "22", e.Commit)
	require.Equal(t, "v2", e.Tag)
	require.Equal(t, "# shared\nengine ../engine commit=22 tag=v2 future=x\nopt ../opt commit=4 optional\nlast ../last commit=2\n", fx.file())
	require.Equal(t, []string{externals.FileName}, fx.staged())
	require.Equal(t, map[string]string{"engine": ExternalSwitched}, actions(results))
	require.Equal(t, "22", fx.nested("engine").commitID())

	// A branch head (pinned), a commit with its branch, and a floating branch.
	e, _, err = fx.x.Edit(ctx, fx.root, ExternalAddRequest{Path: "engine", URL: "../engine", Branch: "dev"}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, "50", e.Commit)
	require.Equal(t, "dev", e.Branch)
	e, _, err = fx.x.Edit(ctx, fx.root, ExternalAddRequest{Path: "engine/", URL: "../engine", Branch: "dev", Commit: "7", Root: "src", Sparse: []string{"a"}}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, "engine", e.Path)
	require.Contains(t, fx.file(), "engine ../engine commit=7 branch=dev root=src sparse=a future=x\n")
	require.Equal(t, "src", fx.nested("engine").cfg.Root, "a changed root replaces the clean copy")
	e, _, err = fx.x.Edit(ctx, fx.root, ExternalAddRequest{Path: "engine", URL: "../engine", Branch: "dev", Float: true, Sparse: []string{}}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.True(t, e.Float)
	require.Empty(t, e.Commit)
	require.Nil(t, e.Sparse)

	// An unchanged pin is written back as it was, tag and commit included.
	e, _, err = fx.x.Edit(ctx, fx.root, ExternalAddRequest{Path: "last", URL: "../last", Commit: "2", Tag: "v0", Branch: "main"}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, "2", e.Commit)
	require.Contains(t, fx.file(), "last ../last commit=2 tag=v0 branch=main\n")
	require.NotContains(t, fx.ops.calls, "tag last", "a given commit is not resolved again")

	// An optional entry that was not checked out stays so.
	_, results, err = fx.x.Edit(ctx, fx.root, ExternalAddRequest{Path: "opt", URL: "../opt", Commit: "5", Optional: true}, ExternalsSyncOptions{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"opt": ExternalSkippedOpt}, actions(results))
	require.Nil(t, fx.nested("opt"))

	for _, tc := range []struct {
		req  ExternalAddRequest
		want string
	}{
		{ExternalAddRequest{Path: "engine", URL: "../engine", Tag: "v1", Float: true, Branch: "main"}, "--float follows a branch head"},
		{ExternalAddRequest{Path: "nope", URL: "../nope"}, "not an external"},
		{ExternalAddRequest{Path: "last", URL: ""}, ""},
		{ExternalAddRequest{Path: "last", URL: "../last", Root: "../up"}, ""},
		{ExternalAddRequest{Path: "last", URL: "../last", Tag: "missing"}, "tag missing not found"},
	} {
		_, _, err := fx.x.Edit(ctx, fx.root, tc.req, ExternalsSyncOptions{})
		require.Error(t, err, tc.req.Path)
		require.ErrorContains(t, err, tc.want)
	}
	require.Contains(t, fx.file(), "last ../last commit=2 tag=v0 branch=main\n", "a refused edit leaves the line")

	fx.setConfig(func(cfg *clientDomain.Config) {
		cfg.Head = &clientDomain.HeadRef{Kind: clientDomain.HeadKindTag, Name: "v1"}
	})
	_, _, err = fx.x.Edit(ctx, fx.root, ExternalAddRequest{Path: "last", URL: "../last", Commit: "3"}, ExternalsSyncOptions{})
	require.ErrorContains(t, err, "HEAD is detached")
}
