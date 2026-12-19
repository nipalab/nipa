package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

const extParentURL = "http://example.com/org/parent"

func newExtLocal() ExternalsLocalRepo { return localrepo.NewLocalRepo() }

// stubExternalOps simulates the nested operations with real local
// repositories: a clone writes a nested .nipa with the asked config and
// commit, switches and updates rewrite it.
type stubExternalOps struct {
	t     *testing.T
	heads map[string]string // project -> head commit of its branches
	tags  map[string]string // tag -> commit
	// files are written into a clone of the project (its own externals).
	files map[string]map[string]string
	fail  map[string]error // "<op> <project>" -> error
	calls []string
	// upToDate answers update with UpToDate when the head did not move.
	sparse map[string][]string
	forced []bool
	// emptyBranches have no commit yet.
	emptyBranches map[string]bool
}

func newStubOps(t *testing.T) *stubExternalOps {
	return &stubExternalOps{
		t:      t,
		heads:  map[string]string{},
		tags:   map[string]string{},
		files:  map[string]map[string]string{},
		fail:   map[string]error{},
		sparse: map[string][]string{},
	}
}

func (s *stubExternalOps) record(op string, res externals.Resolved) error {
	s.calls = append(s.calls, op+" "+res.Project)
	return s.fail[op+" "+res.Project]
}

func (s *stubExternalOps) head(project string) string {
	if h, ok := s.heads[project]; ok {
		return h
	}
	return "100"
}

func (s *stubExternalOps) edit(target string, fn func(cfg *clientDomain.Config) string) {
	lr := localrepo.NewLocalRepo()
	defer func() { _ = lr.Close() }()
	require.NoError(s.t, lr.Init(target))
	cfg, err := lr.LoadConfig()
	require.NoError(s.t, err)
	commit := fn(cfg)
	require.NoError(s.t, lr.SaveConfig(*cfg))
	require.NoError(s.t, lr.SaveCommit(commit, ""))
}

func (s *stubExternalOps) clone(_ context.Context, req externalClone) error {
	if err := s.record("clone", req.res); err != nil {
		return err
	}
	require.NoError(s.t, os.MkdirAll(req.target, 0o755))
	lr := localrepo.NewLocalRepo()
	defer func() { _ = lr.Close() }()
	require.NoError(s.t, lr.Init(req.target))
	if req.root != "" {
		wr, err := clientDomain.NewWorkingRoot(req.root)
		require.NoError(s.t, err)
		require.NoError(s.t, lr.SetWorkingRoot(wr))
	}
	branch := req.branch
	if branch == "" {
		branch = "main"
	}
	cfg := clientDomain.Config{Url: req.res.URL, Branch: branch, Sparse: req.sparse}
	commit := s.head(req.res.Project)
	if req.commitID != "" {
		head := req.head
		cfg.Head = &head
		commit = req.commitID
	}
	require.NoError(s.t, lr.SaveConfig(cfg))
	require.NoError(s.t, lr.SaveCommit(commit, ""))
	for name, content := range s.files[req.res.Project] {
		require.NoError(s.t, os.WriteFile(filepath.Join(req.target, name), []byte(content), 0o644))
	}
	return nil
}

func (s *stubExternalOps) switchCommit(_ context.Context, res externals.Resolved, target, commit string, force bool) error {
	s.forced = append(s.forced, force)
	if err := s.record("switch-commit", res); err != nil {
		return err
	}
	s.edit(target, func(cfg *clientDomain.Config) string {
		cfg.Head = &clientDomain.HeadRef{Kind: clientDomain.HeadKindCommit, Name: commit}
		return commit
	})
	return nil
}

func (s *stubExternalOps) switchTag(_ context.Context, res externals.Resolved, target, tag string, force bool) error {
	s.forced = append(s.forced, force)
	if err := s.record("switch-tag", res); err != nil {
		return err
	}
	s.edit(target, func(cfg *clientDomain.Config) string {
		cfg.Head = &clientDomain.HeadRef{Kind: clientDomain.HeadKindTag, Name: tag}
		return s.tags[tag]
	})
	return nil
}

func (s *stubExternalOps) switchBranch(_ context.Context, res externals.Resolved, target, branch string, force bool) error {
	s.forced = append(s.forced, force)
	if err := s.record("switch-branch", res); err != nil {
		return err
	}
	s.edit(target, func(cfg *clientDomain.Config) string {
		cfg.Head, cfg.Branch = nil, branch
		return s.head(res.Project)
	})
	return nil
}

func (s *stubExternalOps) update(_ context.Context, res externals.Resolved, target string, force bool) (UpdateResult, error) {
	s.forced = append(s.forced, force)
	if err := s.record("update", res); err != nil {
		return UpdateResult{}, err
	}
	nested, err := inspectNested(newExtLocal, target)
	require.NoError(s.t, err)
	if nested.cfg.Head != nil {
		return UpdateResult{UpToDate: true}, nil
	}
	if nested.commitID() == s.head(res.Project) {
		return UpdateResult{UpToDate: true}, nil
	}
	s.edit(target, func(*clientDomain.Config) string { return s.head(res.Project) })
	return UpdateResult{}, nil
}

func (s *stubExternalOps) setSparse(target string, sparse []string) error {
	s.calls = append(s.calls, "sparse "+filepath.Base(target))
	s.sparse[target] = sparse
	return nil
}

func (s *stubExternalOps) branchHead(_ context.Context, res externals.Resolved, branch string) (string, string, error) {
	if err := s.record("branch-head", res); err != nil {
		return "", "", err
	}
	if err := s.fail["branch-head-of "+branch]; err != nil {
		return "", "", err
	}
	if s.emptyBranches[branch] {
		return branch, "", nil
	}
	if branch == "" {
		branch = "main"
	}
	return branch, s.head(res.Project), nil
}

func (s *stubExternalOps) tagCommit(_ context.Context, res externals.Resolved, tag string) (string, error) {
	if err := s.record("tag", res); err != nil {
		return "", err
	}
	c, ok := s.tags[tag]
	if !ok {
		return "", clientDomain.NewUserError("tag " + tag + " not found")
	}
	return c, nil
}

func (s *stubExternalOps) close() {}

// networkCalls are the recorded calls that would reach a server.
func (s *stubExternalOps) networkCalls() []string {
	var out []string
	for _, c := range s.calls {
		if !strings.HasPrefix(c, "sparse ") {
			out = append(out, c)
		}
	}
	return out
}

func (s *stubExternalOps) reset() { s.calls, s.forced = nil, nil }

type extFixture struct {
	t    *testing.T
	root string
	ops  *stubExternalOps
	x    *Externals
}

func newExtFixture(t *testing.T, file string) *extFixture {
	t.Helper()
	root := t.TempDir()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(root))
	require.NoError(t, lr.SaveConfig(clientDomain.Config{Url: extParentURL, Branch: "main"}))
	require.NoError(t, lr.Close())
	fx := &extFixture{t: t, root: root, ops: newStubOps(t)}
	fx.x = NewExternals(newExtLocal, nil)
	fx.x.now = func() time.Time { return time.Unix(1766000000, 0) }
	fx.x.newOps = func([]DownloadProgress) externalOps { return fx.ops }
	if file != "" {
		fx.write(file)
	}
	return fx
}

func (fx *extFixture) write(file string) {
	fx.t.Helper()
	require.NoError(fx.t, os.WriteFile(filepath.Join(fx.root, externals.FileName), []byte(file), 0o644))
}

func (fx *extFixture) sync(opts ExternalsSyncOptions) ([]ExternalResult, error) {
	fx.t.Helper()
	return fx.x.Sync(context.Background(), fx.root, opts)
}

func (fx *extFixture) mustSync(opts ExternalsSyncOptions) []ExternalResult {
	fx.t.Helper()
	results, err := fx.sync(opts)
	require.NoError(fx.t, err)
	return results
}

func (fx *extFixture) nested(path string) *nestedCopy {
	fx.t.Helper()
	n, err := inspectNested(newExtLocal, filepath.Join(fx.root, path))
	require.NoError(fx.t, err)
	return n
}

func (fx *extFixture) state() *clientDomain.ExternalsState {
	fx.t.Helper()
	lr := localrepo.NewLocalRepo()
	defer func() { _ = lr.Close() }()
	require.NoError(fx.t, lr.Init(fx.root))
	st, err := lr.LoadExternalsState()
	require.NoError(fx.t, err)
	return st
}

func (fx *extFixture) setConfig(fn func(cfg *clientDomain.Config)) {
	fx.t.Helper()
	lr := localrepo.NewLocalRepo()
	defer func() { _ = lr.Close() }()
	require.NoError(fx.t, lr.Init(fx.root))
	cfg, err := lr.LoadConfig()
	require.NoError(fx.t, err)
	fn(cfg)
	require.NoError(fx.t, lr.SaveConfig(*cfg))
}

// moveNested checks commit out in the nested copy, as a user would.
func (fx *extFixture) moveNested(path, commit string) {
	fx.ops.edit(filepath.Join(fx.root, path), func(cfg *clientDomain.Config) string { return commit })
}

func actions(results []ExternalResult) map[string]string {
	out := map[string]string{}
	for _, r := range results {
		out[r.Path] = r.Action
	}
	return out
}

func TestParseExternalsMode(t *testing.T) {
	for in, want := range map[string]string{"": ExternalsDefault, "default": ExternalsDefault, "all": ExternalsAll, " none ": ExternalsNone} {
		got, err := ParseExternalsMode(in)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, err := ParseExternalsMode("some")
	require.ErrorContains(t, err, "invalid --externals value")
}

func TestExternalsSync_ClonesEveryKind(t *testing.T) {
	fx := newExtFixture(t, strings.Join([]string{
		"# externals",
		"engine ../engine commit=4fz1k9q2ab branch=main",
		"ui /org/ui tag=v2",
		"lib ../lib branch=dev float",
		"vendor/physics ../physics commit=2bb9k1m0qq root=src sparse=a,b",
		"art ../art/textures commit=7qq1x0aa2b sparse=x",
		"big ../big commit=1 optional",
	}, "\n")+"\n")
	fx.ops.tags["v2"] = "222"
	fx.ops.heads["lib"] = "333"
	var reported []string
	results := fx.mustSync(ExternalsSyncOptions{Report: func(r ExternalResult) { reported = append(reported, r.Path+": "+r.Message()) }})

	require.Equal(t, map[string]string{
		"engine": ExternalCloned, "ui": ExternalCloned, "lib": ExternalCloned,
		"vendor/physics": ExternalCloned, "art": ExternalCloned, "big": ExternalSkippedOpt,
	}, actions(results))
	require.Contains(t, reported, "engine: cloned at 4fz1k9q2ab")
	require.Contains(t, reported, "big: skipped (optional)")

	engine := fx.nested("engine")
	require.Equal(t, "4fz1k9q2ab", engine.commitID())
	require.Equal(t, &clientDomain.HeadRef{Kind: clientDomain.HeadKindCommit, Name: "4fz1k9q2ab"}, engine.cfg.Head)
	require.Equal(t, "http://example.com/org/engine", engine.cfg.Url)
	ui := fx.nested("ui")
	require.Equal(t, "222", ui.commitID())
	require.Equal(t, clientDomain.HeadKindTag, ui.cfg.Head.Kind)
	lib := fx.nested("lib")
	require.Nil(t, lib.cfg.Head)
	require.Equal(t, "dev", lib.cfg.Branch)
	require.Equal(t, "333", lib.commitID())
	physics := fx.nested("vendor/physics")
	require.Equal(t, "src", physics.cfg.Root)
	require.Equal(t, []string{"a", "b"}, physics.cfg.Sparse, "relative to the root (the stub does not map them)")
	art := fx.nested("art")
	require.Equal(t, []string{"x", "textures"}, art.cfg.Sparse)
	require.Nil(t, fx.nested("big"))

	st := fx.state()
	require.Len(t, st.Entries, 5)
	require.Equal(t, clientDomain.ExternalState{
		URL: "http://example.com/org/engine", Commit: "4fz1k9q2ab", Branch: "main",
		CheckedOut: "4fz1k9q2ab", AppliedAt: 1766000000,
	}, st.Entries["engine"])
	require.Equal(t, "333", st.Entries["lib"].CheckedOut)

	// Nothing changed: no server call for pinned entries, one for the
	// floating one, one for the tag-only one.
	fx.ops.reset()
	results = fx.mustSync(ExternalsSyncOptions{})
	for path, action := range actions(results) {
		if path != "big" {
			require.Equal(t, ExternalUpToDate, action, path)
		}
	}
	require.ElementsMatch(t, []string{"update lib", "tag ui"}, fx.ops.networkCalls())

	// --externals=all checks the optional one out.
	results = fx.mustSync(ExternalsSyncOptions{Mode: ExternalsAll, Paths: []string{"big"}})
	require.Equal(t, map[string]string{"big": ExternalCloned}, actions(results))
	results = fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalUpToDate, actions(results)["big"], "a checked-out optional entry is synced")
}

func TestExternalsSync_ModeNoneAndInvalid(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=1\n")
	results, err := fx.sync(ExternalsSyncOptions{Mode: ExternalsNone})
	require.NoError(t, err)
	require.Empty(t, results)
	require.Empty(t, fx.ops.calls)
	_, err = fx.sync(ExternalsSyncOptions{Mode: "bad"})
	require.Error(t, err)
	_, err = fx.sync(ExternalsSyncOptions{Paths: []string{"../x"}})
	require.Error(t, err)
	_, err = fx.sync(ExternalsSyncOptions{Paths: []string{"."}})
	require.Error(t, err)
	_, err = fx.sync(ExternalsSyncOptions{Paths: []string{"nope"}})
	require.ErrorContains(t, err, `"nope" is not an external`)
}

func TestExternalsSync_PinChangeMovedAndForce(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=10 branch=main\n")
	fx.mustSync(ExternalsSyncOptions{})

	// The user moves the copy: left alone while the file keeps the pin.
	fx.moveNested("engine", "11")
	fx.ops.reset()
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalMoved, results[0].Action)
	require.Contains(t, results[0].Message(), "moved")
	require.Empty(t, fx.ops.calls)
	require.Equal(t, "11", fx.nested("engine").commitID())
	require.Equal(t, "10", fx.state().Entries["engine"].CheckedOut)

	// The file changes the pin: the copy switches, with --force passed on.
	fx.write("engine ../engine commit=12 branch=main\n")
	results = fx.mustSync(ExternalsSyncOptions{Force: true})
	require.Equal(t, ExternalSwitched, results[0].Action)
	require.Equal(t, "switched to 12", results[0].Message())
	require.Equal(t, []bool{true}, fx.ops.forced)
	require.Equal(t, "12", fx.state().Entries["engine"].CheckedOut)

	// A branch= change next to the pin is informational.
	fx.ops.reset()
	fx.write("engine ../engine commit=12 branch=dev\n")
	results = fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalUpToDate, results[0].Action)
	require.Empty(t, fx.ops.calls)
}

func TestExternalsSync_HexPinClonesThenSwitches(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	fx := newExtFixture(t, "engine ../engine commit="+hash+"\n")
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalCloned, results[0].Action)
	require.Equal(t, []string{"clone engine", "switch-commit engine"}, fx.ops.calls)
}

func TestExternalsSync_HexPinBranchFallsBackToDefault(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	fx := newExtFixture(t, "gone ../gone commit="+hash+" branch=gone\nempty ../empty commit="+hash+" branch=empty\nlive ../live commit="+hash+" branch=live\nbroken ../broken commit="+hash+" branch=broken\n")
	fx.ops.fail["branch-head-of gone"] = &clientDomain.Error{Code: 404, Message: "branch not found"}
	fx.ops.emptyBranches = map[string]bool{"empty": true}
	fx.ops.fail["branch-head-of broken"] = errors.New("connection reset")
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)

	// A deleted or empty informational branch clones the default branch.
	require.Equal(t, ExternalCloned, actions(results)["gone"])
	require.Equal(t, "main", fx.nested("gone").cfg.Branch)
	require.Equal(t, ExternalCloned, actions(results)["empty"])
	require.Equal(t, "main", fx.nested("empty").cfg.Branch)
	// A branch with commits is kept, the hash is searched in it.
	require.Equal(t, ExternalCloned, actions(results)["live"])
	require.Equal(t, "live", fx.nested("live").cfg.Branch)
	// Any other lookup failure fails the entry without cloning.
	require.Equal(t, ExternalFailed, actions(results)["broken"])
	require.NotContains(t, fx.ops.calls, "clone broken")
}

func TestExternalsSync_TagDriftAndFloating(t *testing.T) {
	fx := newExtFixture(t, "ui ../ui tag=v1\nlib ../lib branch=main float\nengine ../engine commit=5 tag=v1\n")
	fx.ops.tags["v1"] = "50"
	fx.ops.heads["lib"] = "60"
	var warnings []string
	fx.mustSync(ExternalsSyncOptions{Warn: func(w string) { warnings = append(warnings, w) }})
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], `tag "v1" now names commit 50, the pin is 5`)

	// The tag moves on the server: the tag-only entry follows it.
	fx.ops.tags["v1"] = "51"
	fx.ops.heads["lib"] = "61"
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, map[string]string{"ui": ExternalSwitched, "lib": ExternalUpdated, "engine": ExternalUpToDate}, actions(results))
	require.Equal(t, "51", fx.nested("ui").commitID())
	require.Equal(t, "61", fx.nested("lib").commitID())

	// The floating entry changes branch: the copy switches.
	fx.write("ui ../ui tag=v1\nlib ../lib branch=dev float\nengine ../engine commit=5 tag=v1\n")
	results = fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalSwitched, actions(results)["lib"])
	require.Equal(t, "dev", fx.nested("lib").cfg.Branch)

	// A user detaching the floating copy or leaving the tag moved it.
	fx.ops.edit(filepath.Join(fx.root, "lib"), func(cfg *clientDomain.Config) string {
		cfg.Head = &clientDomain.HeadRef{Kind: clientDomain.HeadKindCommit, Name: "1"}
		return "1"
	})
	fx.ops.edit(filepath.Join(fx.root, "ui"), func(cfg *clientDomain.Config) string { cfg.Head = nil; return "1" })
	results = fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalMoved, actions(results)["lib"])
	require.Equal(t, ExternalMoved, actions(results)["ui"])

	// The tag entry switches to another tag.
	fx.ops.tags["v2"] = "70"
	fx.write("ui ../ui tag=v2\nlib ../lib branch=dev float\nengine ../engine commit=5 tag=v1\n")
	results = fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalSwitched, actions(results)["ui"])
	require.Equal(t, "70", fx.nested("ui").commitID())
}

func TestExternalsSync_SparseChangesOnlyFromTheFile(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=5 sparse=a\nui ../ui tag=v1 sparse=a\n")
	fx.ops.tags["v1"] = "9"
	fx.mustSync(ExternalsSyncOptions{})
	fx.ops.reset()

	// Unchanged: a local sparse-checkout inside stays.
	fx.mustSync(ExternalsSyncOptions{})
	require.NotContains(t, fx.ops.calls, "sparse engine")

	fx.write("engine ../engine commit=5 sparse=a,b\nui ../ui tag=v1 sparse=b\n")
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalUpdated, results[0].Action)
	require.Equal(t, "updated to 5 (sparse set changed)", results[0].Message())
	require.Equal(t, []string{"a", "b"}, fx.ops.sparse[filepath.Join(fx.root, "engine")])
	require.Equal(t, ExternalUpdated, results[1].Action)
}

func TestExternalsSync_SparseChangeWhileMovedIsKept(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=10 sparse=a\n")
	fx.mustSync(ExternalsSyncOptions{})
	target := filepath.Join(fx.root, "engine")
	require.Equal(t, []string{"a"}, fx.state().Entries["engine"].Sparse)

	// The copy is moved, then the file changes the sparse set: nothing is
	// applied to the moved copy, and the old sparse set stays recorded.
	fx.moveNested("engine", "11")
	fx.write("engine ../engine commit=10 sparse=b\n")
	fx.ops.reset()
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalMoved, results[0].Action)
	require.Empty(t, fx.ops.calls)
	require.Equal(t, []string{"a"}, fx.state().Entries["engine"].Sparse)

	// Back at the pin, the next sync applies the pending sparse change.
	fx.moveNested("engine", "10")
	results = fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalUpdated, results[0].Action)
	require.Equal(t, []string{"b"}, fx.ops.sparse[target])
	require.Equal(t, []string{"b"}, fx.state().Entries["engine"].Sparse)
}

func TestExternalsSync_AdoptsExistingCopy(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=5 sparse=a\n")
	fx.ops.heads["engine"] = "5"
	require.NoError(t, fx.ops.clone(context.Background(), externalClone{
		res: externals.Resolved{URL: "http://example.com/org/engine", Project: "engine"}, target: filepath.Join(fx.root, "engine"),
	}))
	fx.ops.reset()
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalUpdated, results[0].Action, "same commit, but the sparse set is applied")
	require.Equal(t, []string{"sparse engine", "update engine"}, fx.ops.calls)
}

func TestExternalsSync_SourceChangeReplacesCleanCopy(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=5\n")
	fx.mustSync(ExternalsSyncOptions{})
	fx.write("engine ../engine2 commit=6\n")
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalReplaced, results[0].Action)
	require.Equal(t, "replaced to 6", results[0].Message())
	require.Equal(t, "http://example.com/org/engine2", fx.nested("engine").cfg.Url)

	// A dirty copy is kept.
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "engine", "local.txt"), []byte("x"), 0o644))
	fx.write("engine ../engine3 commit=6\n")
	results, err := fx.sync(ExternalsSyncOptions{})
	var se *ExternalsSyncError
	require.ErrorAs(t, err, &se)
	require.Contains(t, results[0].Err.Error(), "has local changes; kept")
	require.Equal(t, "http://example.com/org/engine2", fx.nested("engine").cfg.Url)

	// A copy of another project that the sync never applied is refused.
	fx2 := newExtFixture(t, "engine ../engine commit=5\n")
	require.NoError(t, fx2.ops.clone(context.Background(), externalClone{
		res: externals.Resolved{URL: "http://example.com/org/other", Project: "other"}, target: filepath.Join(fx2.root, "engine"),
	}))
	results, err = fx2.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.Contains(t, results[0].Err.Error(), "holds a working copy of http://example.com/org/other")
}

func TestExternalsSync_SkipsOutsideSparseAndTrackedPaths(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=5\nsrc/lib ../lib commit=6\ndocs/x ../x commit=7\n")
	fx.setConfig(func(cfg *clientDomain.Config) { cfg.Sparse = []string{"src", "engine/sub"} })
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(fx.root))
	require.NoError(t, lr.SaveTree(&serverDomain.TreeNode{Name: "root", Hash: serverDomain.Hash{1}, TreeChildren: []*serverDomain.TreeNode{
		{Name: "src", Hash: serverDomain.Hash{2}, TreeChildren: []*serverDomain.TreeNode{
			{Name: "lib", Hash: serverDomain.Hash{3}, FileChildren: []*serverDomain.File{{Name: "a.c", Hash: serverDomain.Hash{4}, Mode: 2}}},
		}},
	}}))
	require.NoError(t, lr.Close())

	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	got := actions(results)
	require.Equal(t, ExternalCloned, got["engine"], "the sparse set reaches inside it")
	require.Equal(t, ExternalSkippedSparse, got["docs/x"])
	require.Equal(t, ExternalFailed, got["src/lib"])
	require.Contains(t, results[1].Err.Error(), "the parent tracks files under src/lib")
}

func TestExternalsSync_RemovesCleanKeepsDirty(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\ntwo ../two commit=2\nthree ../three commit=3\n")
	fx.mustSync(ExternalsSyncOptions{})
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "two", "edit.txt"), []byte("x"), 0o644))
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, "three")))

	fx.write("# none left\n")
	results := fx.mustSync(ExternalsSyncOptions{})
	got := actions(results)
	require.Equal(t, ExternalRemoved, got["one"])
	require.Equal(t, ExternalKept, got["two"])
	require.Equal(t, ExternalRemoved, got["three"])
	require.NoDirExists(t, filepath.Join(fx.root, "one"))
	require.FileExists(t, filepath.Join(fx.root, "two", "edit.txt"))
	require.Empty(t, fx.state().Entries)
	for _, r := range results {
		if r.Path == "two" {
			require.Contains(t, r.Message(), "local changes")
		}
	}
}

func TestExternalsSync_MissingTrackedFileKeepsCopy(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\n")
	fx.mustSync(ExternalsSyncOptions{})
	// The copy tracks a.txt, which the user deleted from disk.
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(filepath.Join(fx.root, "one")))
	require.NoError(t, lr.SaveTree(encodedTree(t, map[string]string{"a.txt": "a"}, map[serverDomain.Hash][]byte{})))
	require.NoError(t, lr.Close())

	fx.write("")
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalKept, results[0].Action)
	require.Contains(t, results[0].Message(), "local changes")
	require.DirExists(t, filepath.Join(fx.root, "one", ".nipa"))
}

func TestExternalsSync_RemovalChecksNestedCopiesBelow(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\n")
	fx.ops.files["one"] = map[string]string{externals.FileName: "inner ../inner commit=9\n"}
	fx.mustSync(ExternalsSyncOptions{})
	require.NotNil(t, fx.nested("one/inner"))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "one", "inner", "edit.txt"), []byte("x"), 0o644))
	// The outer copy is clean (its own file was untracked); the inner one is not.
	require.NoError(t, os.Remove(filepath.Join(fx.root, "one", externals.FileName)))

	fx.write("")
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalKept, results[0].Action)
	require.Contains(t, results[0].Detail, "local changes in inner")
}

func TestExternalsSync_RecursionDepthAndCycles(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=1\n")
	fx.ops.files["engine"] = map[string]string{externals.FileName: "core ../core commit=2\n"}
	fx.ops.files["core"] = map[string]string{externals.FileName: "back ../parent commit=3\nself ../engine commit=4\n"}
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	got := actions(results)
	require.Equal(t, ExternalCloned, got["engine"])
	require.Equal(t, ExternalCloned, got["engine/core"])
	require.Equal(t, ExternalFailed, got["engine/core/back"])
	require.Equal(t, ExternalFailed, got["engine/core/self"])
	for _, r := range results {
		if r.Err != nil {
			require.Contains(t, r.Err.Error(), "external cycle")
		}
	}
	require.NotNil(t, fx.nested("engine/core"))
	// The nested level keeps its own state.
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(filepath.Join(fx.root, "engine")))
	st, err := lr.LoadExternalsState()
	require.NoError(t, err)
	require.NoError(t, lr.Close())
	require.Contains(t, st.Entries, "core")

	// A chain deeper than the limit stops.
	deep := newExtFixture(t, "l1 ../p1 commit=1\n")
	for i := 1; i <= maxExternalsDepth+1; i++ {
		deep.ops.files[fmt.Sprintf("p%d", i)] = map[string]string{externals.FileName: fmt.Sprintf("l%d ../p%d commit=1\n", i+1, i+1)}
	}
	results, err = deep.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	last := results[len(results)-1]
	require.ErrorContains(t, last.Err, "deeper than 8 levels")
	require.Equal(t, maxExternalsDepth+1, strings.Count(last.Path, "/")+1)
}

func TestExternalsSync_CollectsFailures(t *testing.T) {
	fx := newExtFixture(t, "one ../one commit=1\ntwo ../two commit=2\nthree ../three commit=3\n")
	fx.ops.fail["clone one"] = &clientDomain.Error{Code: 403, Message: "no permission"}
	fx.ops.fail["clone three"] = errors.New("boom")
	results, err := fx.sync(ExternalsSyncOptions{})
	var se *ExternalsSyncError
	require.ErrorAs(t, err, &se)
	require.Len(t, se.Failed, 2)
	require.Equal(t, "2 externals not synced: one: no permission; three: boom", se.Error())
	require.Equal(t, ExternalCloned, actions(results)["two"])
	st := fx.state().Entries
	require.True(t, st["one"].NoAccess)
	require.Equal(t, "no permission", st["one"].Error)
	require.False(t, st["three"].NoAccess)
	require.Equal(t, "error: boom", results[2].Message())

	single := &ExternalsSyncError{Failed: se.Failed[:1]}
	require.Equal(t, "1 external not synced: one: no permission", single.Error())

	// The next sync retries and clears the error.
	delete(fx.ops.fail, "clone one")
	delete(fx.ops.fail, "clone three")
	fx.mustSync(ExternalsSyncOptions{})
	require.Empty(t, fx.state().Entries["one"].Error)

	// A failing switch keeps the last applied pin in the state.
	fx.write("one ../one commit=11\ntwo ../two commit=2\nthree ../three commit=3\n")
	fx.ops.fail["switch-commit one"] = errors.New("local changes")
	_, err = fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.Equal(t, "1", fx.state().Entries["one"].Commit)
	require.Equal(t, "local changes", fx.state().Entries["one"].Error)
}

func TestExternalsSync_FileProblems(t *testing.T) {
	fx := newExtFixture(t, "<<<<<<< ours\n")
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.Equal(t, externals.FileName, results[0].Path)
	require.ErrorContains(t, results[0].Err, "resolve the conflict")

	// Unknown options warn; no file declares nothing.
	fx.write("engine ../engine commit=1 future=x\n")
	var warnings []string
	fx.mustSync(ExternalsSyncOptions{Warn: func(w string) { warnings = append(warnings, w) }})
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "future")
	require.NoError(t, os.Remove(filepath.Join(fx.root, externals.FileName)))
	results = fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalRemoved, results[0].Action, "no file declares nothing: the clean copy goes")
}

func TestExternalsSync_TrackedFileModifiedOrMissing(t *testing.T) {
	fx := newExtFixture(t, "")
	stored := map[serverDomain.Hash][]byte{}
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(fx.root))
	require.NoError(t, lr.SaveTree(encodedTree(t, map[string]string{externals.FileName: "engine ../engine commit=1\n"}, stored)))
	require.NoError(t, lr.Close())

	fx.write("engine ../engine commit=2\n")
	var warnings []string
	fx.mustSync(ExternalsSyncOptions{Warn: func(w string) { warnings = append(warnings, w) }})
	require.Equal(t, []string{externals.FileName + " has local changes; the externals follow the working file"}, warnings)
	require.Equal(t, "2", fx.nested("engine").commitID())

	require.NoError(t, os.Remove(filepath.Join(fx.root, externals.FileName)))
	results, err := fx.sync(ExternalsSyncOptions{})
	require.Error(t, err)
	require.ErrorContains(t, results[0].Err, "tracked but missing")
	require.NotNil(t, fx.nested("engine"), "nothing is removed")
}

func TestExternalsSync_OptionalDroppedWhenDeleted(t *testing.T) {
	fx := newExtFixture(t, "big ../big commit=1 optional\n")
	fx.mustSync(ExternalsSyncOptions{Mode: ExternalsAll})
	require.Contains(t, fx.state().Entries, "big")
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, "big")))
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Equal(t, ExternalSkippedOpt, results[0].Action)
	require.NotContains(t, fx.state().Entries, "big")
}

func TestExternalsSync_ReRootedParentHasNone(t *testing.T) {
	fx := newExtFixture(t, "engine ../engine commit=1\n")
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(fx.root))
	wr, err := clientDomain.NewWorkingRoot("src")
	require.NoError(t, err)
	require.NoError(t, lr.SetWorkingRoot(wr))
	require.NoError(t, lr.Close())
	t.Cleanup(func() { clientDomain.SetWorkingRoot(fx.root, clientDomain.WorkingRoot{}) })
	results := fx.mustSync(ExternalsSyncOptions{})
	require.Empty(t, results)
	infos, _, err := fx.x.List(context.Background(), fx.root, ExternalsListOptions{})
	require.NoError(t, err)
	require.Empty(t, infos)
}

func TestExternalsSync_ParentNotAWorkingCopy(t *testing.T) {
	x := NewExternals(newExtLocal, nil)
	x.newOps = func([]DownloadProgress) externalOps { return newStubOps(t) }
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, err := x.Sync(context.Background(), file, ExternalsSyncOptions{})
	require.Error(t, err)
}

func TestExternalsHelpers(t *testing.T) {
	require.True(t, isBase36Commit("4fz1k9q2ab"))
	require.False(t, isBase36Commit(strings.Repeat("ab", 32)))
	require.False(t, isBase36Commit("not-valid!"))
	require.True(t, isNoAccess(&clientDomain.Error{Code: 401}))
	require.True(t, isNoAccess(serverDomain.NewErrorNoPermission()))
	require.False(t, isNoAccess(errors.New("x")))
	require.True(t, inSparseSet(nil, "a"))
	require.True(t, inSparseSet([]string{"a/b"}, "a"))
	require.True(t, inSparseSet([]string{"a"}, "a/b"))
	require.False(t, inSparseSet([]string{"c"}, "a"))
	require.Equal(t, "garbage", externalKeyOfURL("garbage"))
	require.Equal(t, "x (root src)", describeNested(&clientDomain.Config{Url: "x", Root: "src"}))
	require.Equal(t, "u (root src)", describeWant(externals.Resolved{URL: "u"}, "src"))
	require.Equal(t, "branch main", describeHead(&clientDomain.Config{Branch: "main"}))
	n := &nestedCopy{cfg: &clientDomain.Config{}, commit: &clientDomain.LocalCommit{CommitID: snow.ID(36).Base36(), CommitHash: "AbC"}}
	require.True(t, n.atCommit("abc"))
	require.True(t, n.atCommit("010"))
	require.False(t, n.atCommit(""))
	require.Equal(t, "", (*nestedCopy)(nil).commitID())
	require.Equal(t, "kept (why)", ExternalResult{Action: ExternalKept, Detail: "why"}.Message())
	_, err := normalizeExternalPaths([]string{"a/../.."})
	require.Error(t, err)
	require.True(t, slices.Equal([]string{"x"}, nestedSparse(externals.Entry{Sparse: []string{"x"}}, externals.Resolved{Path: "x"})))
}
