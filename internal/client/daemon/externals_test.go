package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/externals"
)

// stubExternals records the calls and answers from its funcs.
type stubExternals struct {
	listFn   func(root string, opts usecase.ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error)
	syncFn   func(root string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error)
	addFn    func(root string, req usecase.ExternalAddRequest, opts usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error)
	editFn   func(root string, req usecase.ExternalAddRequest, opts usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error)
	removeFn func(root, path string, keep bool) (usecase.ExternalResult, error)
	pinFn    func(root string, paths []string) ([]usecase.ExternalResult, error)
	bumpFn   func(root string, paths []string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error)

	listCalls, syncCalls int
}

func (s *stubExternals) List(_ context.Context, root string, opts usecase.ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error) {
	s.listCalls++
	if s.listFn != nil {
		return s.listFn(root, opts)
	}
	return nil, nil, nil
}

func (s *stubExternals) Sync(_ context.Context, root string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
	s.syncCalls++
	if s.syncFn != nil {
		return s.syncFn(root, opts)
	}
	return nil, nil
}

func (s *stubExternals) Add(_ context.Context, root string, req usecase.ExternalAddRequest, opts usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error) {
	return s.addFn(root, req, opts)
}

func (s *stubExternals) Edit(_ context.Context, root string, req usecase.ExternalAddRequest, opts usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error) {
	return s.editFn(root, req, opts)
}

func (s *stubExternals) Remove(_ context.Context, root, path string, keep bool) (usecase.ExternalResult, error) {
	return s.removeFn(root, path, keep)
}

func (s *stubExternals) Pin(_ context.Context, root string, paths []string) ([]usecase.ExternalResult, error) {
	return s.pinFn(root, paths)
}

func (s *stubExternals) Bump(_ context.Context, root string, paths []string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
	return s.bumpFn(root, paths, opts)
}

func newExternalsServer(t *testing.T, ops RepoOps, x ExternalsRunner, accounts Accounts) *Server {
	t.Helper()
	opts := Options{
		EndpointPath:      filepath.Join(t.TempDir(), "daemon.json"),
		Runners:           Runners{New: func(string) RepoOps { return ops }},
		Accounts:          accounts,
		ThumbnailCacheDir: filepath.Join(t.TempDir(), "thumbs"),
	}
	if x != nil {
		opts.Externals = x
	}
	srv, err := NewServer(opts)
	require.NoError(t, err)
	t.Cleanup(func() {
		srv.Stop()
		srv.repos.closeAll()
		_ = srv.listener.Close()
		srv.bridge.close()
	})
	return srv
}

func watchedExternalsServer(t *testing.T, x ExternalsRunner) (*Server, string) {
	t.Helper()
	root := newTestClone(t)
	srv := newExternalsServer(t, RepoOps{Update: &stubUpdateRunner{}}, x, Accounts{})
	_, err := srv.repos.watch(root)
	require.NoError(t, err)
	return srv, root
}

func failureOf(t *testing.T, events []*daemonpb.OpEvent) *daemonpb.OpFailure {
	t.Helper()
	require.NotEmpty(t, events)
	f := events[len(events)-1].GetFailure()
	require.NotNil(t, f, "the stream must end with a failure: %v", events[len(events)-1])
	return f
}

func externalEvents(events []*daemonpb.OpEvent) []*daemonpb.ExternalResult {
	var out []*daemonpb.ExternalResult
	for _, ev := range events {
		if e := ev.GetExternal(); e != nil {
			out = append(out, e)
		}
	}
	return out
}

func startedPhases(events []*daemonpb.OpEvent) []string {
	var out []string
	for _, ev := range events {
		if s := ev.GetStarted(); s != nil {
			out = append(out, s.GetPhase())
		}
	}
	return out
}

// reportingSync reports results through opts.Report, like the usecase.
func reportingSync(results []usecase.ExternalResult, err error) func(string, usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
	return func(_ string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		opts.Warn("tag moved")
		for _, r := range results {
			opts.Report(r)
		}
		return results, err
	}
}

func TestServer_ListExternals(t *testing.T) {
	var gotOpts usecase.ExternalsListOptions
	x := &stubExternals{listFn: func(_ string, opts usecase.ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error) {
		gotOpts = opts
		return []clientDomain.ExternalInfo{{
			Path: "lib", URL: "../lib", Resolved: "https://h/o/lib", Commit: "c1", Branch: "main", Root: "src",
			Sparse: []string{"a"}, Optional: true, CheckedOut: "c1", Head: "commit c1", State: clientDomain.ExternalStateModified,
			Detail: "2 changes", Status: &clientDomain.Status{Modified: []string{"x.txt"}, Untracked: []string{"y"}},
		}, {Path: "tools", URL: "/o/tools", Float: true, Branch: "dev", State: clientDomain.ExternalStateMissing}}, []string{"w1"}, nil
	}}
	srv, root := watchedExternalsServer(t, x)

	resp, err := srv.ListExternals(context.Background(), &daemonpb.ListExternalsRequest{Root: root, Status: true})
	require.NoError(t, err)
	require.True(t, gotOpts.Status)
	require.Equal(t, []string{"w1"}, resp.GetWarnings())
	require.Len(t, resp.GetExternals(), 2)
	lib := resp.GetExternals()[0]
	require.Equal(t, "lib", lib.GetPath())
	require.Equal(t, "commit c1", lib.GetPin())
	require.Equal(t, "src", lib.GetSourceRoot())
	require.Equal(t, "https://h/o/lib", lib.GetResolved())
	require.True(t, lib.GetOptional())
	require.Equal(t, "modified", lib.GetState())
	require.Equal(t, []string{"x.txt"}, lib.GetStatus().GetModified())
	require.Equal(t, []string{"y"}, lib.GetStatus().GetUntracked())
	require.Equal(t, "branch dev (floating)", resp.GetExternals()[1].GetPin())
	require.Nil(t, resp.GetExternals()[1].GetStatus())

	x.listFn = func(string, usecase.ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error) {
		return nil, nil, clientDomain.NewUserError(".nipaexternals: line 1: bad")
	}
	_, err = srv.ListExternals(context.Background(), &daemonpb.ListExternalsRequest{Root: root})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = srv.ListExternals(context.Background(), &daemonpb.ListExternalsRequest{Root: t.TempDir()})
	require.Error(t, err, "an unwatched folder is refused")

	plain := newExternalsServer(t, RepoOps{}, nil, Accounts{})
	_, err = plain.ListExternals(context.Background(), &daemonpb.ListExternalsRequest{Root: root})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestServer_SyncExternalsStreamsResults(t *testing.T) {
	var gotOpts usecase.ExternalsSyncOptions
	failed := usecase.ExternalResult{Path: "art", Action: usecase.ExternalFailed, Err: clientDomain.NewUserError("no permission")}
	results := []usecase.ExternalResult{{Path: "lib", Action: usecase.ExternalCloned, Commit: "c1"}, failed}
	x := &stubExternals{}
	x.syncFn = func(root string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		gotOpts = opts
		opts.Progress.DownloadStart(1, 10)
		opts.Progress.DownloadEnd()
		return reportingSync(results, &usecase.ExternalsSyncError{Failed: []usecase.ExternalResult{failed}})(root, opts)
	}
	srv, root := watchedExternalsServer(t, x)
	nested := filepath.Join(root, "lib")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	cloneInto(t, nested)
	nestedRepo, err := srv.repos.watch(nested)
	require.NoError(t, err)
	before := nestedRepo.changes.generation()

	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.SyncExternals(&daemonpb.SyncExternalsRequest{Root: root, Paths: []string{"lib"}, Force: true, Mode: "all"}, stream))
	require.Equal(t, usecase.ExternalsAll, gotOpts.Mode)
	require.True(t, gotOpts.Force)
	require.Equal(t, []string{"lib"}, gotOpts.Paths)

	events := stream.events()
	require.Equal(t, []string{"externals", "download", "externals"}, startedPhases(events))
	got := externalEvents(events)
	require.Len(t, got, 2)
	require.Equal(t, "cloned at c1", got[0].GetMessage())
	require.Equal(t, "no permission", got[1].GetError())

	outcome := terminalEvent(t, events).GetResult().GetExternals()
	require.Len(t, outcome.GetResults(), 2)
	require.EqualValues(t, 1, outcome.GetFailed())
	require.Equal(t, "1 external not synced: art: no permission", outcome.GetError())
	require.Equal(t, []string{"tag moved"}, outcome.GetWarnings())
	require.Greater(t, nestedRepo.changes.generation(), before, "watched nested copies are told to refresh")
}

func TestServer_SyncExternalsFailures(t *testing.T) {
	x := &stubExternals{syncFn: func(string, usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		return nil, clientDomain.NewUserError(".nipaexternals: line 2: unknown option")
	}}
	srv, root := watchedExternalsServer(t, x)

	for mode, want := range map[string]string{"none": "mode none", "bogus": "invalid --externals value", "": "unknown option"} {
		stream := &opTestStream{ctx: context.Background()}
		require.NoError(t, srv.SyncExternals(&daemonpb.SyncExternalsRequest{Root: root, Mode: mode}, stream))
		f := failureOf(t, stream.events())
		require.EqualValues(t, 400, f.GetCode(), mode)
		require.Contains(t, f.GetMessage(), want)
	}

	plain := newExternalsServer(t, RepoOps{}, nil, Accounts{})
	_, err := plain.repos.watch(root)
	require.NoError(t, err)
	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, plain.SyncExternals(&daemonpb.SyncExternalsRequest{Root: root}, stream))
	require.EqualValues(t, 409, failureOf(t, stream.events()).GetCode())
	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, plain.AddExternal(&daemonpb.AddExternalRequest{Root: root}, stream))
	require.EqualValues(t, 409, failureOf(t, stream.events()).GetCode())
	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, plain.BumpExternals(&daemonpb.BumpExternalsRequest{Root: root}, stream))
	require.EqualValues(t, 409, failureOf(t, stream.events()).GetCode())
}

func TestServer_AddExternal(t *testing.T) {
	var got usecase.ExternalAddRequest
	var gotMode string
	x := &stubExternals{addFn: func(_ string, req usecase.ExternalAddRequest, opts usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error) {
		got, gotMode = req, opts.Mode
		if req.Path == "bad" {
			return externals.Entry{}, nil, clientDomain.NewUserError("path exists")
		}
		r := usecase.ExternalResult{Path: req.Path, Action: usecase.ExternalCloned, Commit: "c9"}
		opts.Report(r)
		return externals.Entry{Path: req.Path}, []usecase.ExternalResult{r}, nil
	}}
	srv, root := watchedExternalsServer(t, x)

	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.AddExternal(&daemonpb.AddExternalRequest{
		Root: root, Path: "lib", Url: "../lib", Branch: "main", Tag: "v1", Commit: "c9", Float: false,
		SourceRoot: "src", Sparse: []string{"a"}, Optional: true,
	}, stream))
	require.Equal(t, usecase.ExternalAddRequest{Path: "lib", URL: "../lib", Branch: "main", Tag: "v1", Commit: "c9", Root: "src", Sparse: []string{"a"}, Optional: true}, got)
	require.Equal(t, usecase.ExternalsAll, gotMode)
	outcome := terminalEvent(t, stream.events()).GetResult().GetExternals()
	require.Equal(t, "cloned", outcome.GetResults()[0].GetAction())
	require.Zero(t, outcome.GetFailed())

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.AddExternal(&daemonpb.AddExternalRequest{Root: root, Path: "bad", Url: "../lib"}, stream))
	f := failureOf(t, stream.events())
	require.EqualValues(t, 400, f.GetCode())
	require.Equal(t, "path exists", f.GetMessage())
}

func TestServer_AddExternalDeclaredButNotSynced(t *testing.T) {
	failed := usecase.ExternalResult{Path: "lib", Action: usecase.ExternalFailed, Err: errors.New("no permission")}
	x := &stubExternals{addFn: func(_ string, req usecase.ExternalAddRequest, _ usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error) {
		return externals.Entry{Path: req.Path}, []usecase.ExternalResult{failed}, &usecase.ExternalsSyncError{Failed: []usecase.ExternalResult{failed}}
	}}
	srv, root := watchedExternalsServer(t, x)
	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.AddExternal(&daemonpb.AddExternalRequest{Root: root, Path: "lib", Url: "../lib"}, stream))
	outcome := terminalEvent(t, stream.events()).GetResult().GetExternals()
	require.EqualValues(t, 1, outcome.GetFailed())
	require.Contains(t, outcome.GetError(), "lib: no permission")
}

func TestServer_EditExternal(t *testing.T) {
	var got usecase.ExternalAddRequest
	x := &stubExternals{editFn: func(_ string, req usecase.ExternalAddRequest, opts usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error) {
		got = req
		switch req.Path {
		case "bad":
			return externals.Entry{}, nil, clientDomain.NewUserError("bad is not an external")
		case "denied":
			failed := usecase.ExternalResult{Path: req.Path, Action: usecase.ExternalFailed, Err: errors.New("no permission")}
			return externals.Entry{Path: req.Path}, []usecase.ExternalResult{failed}, &usecase.ExternalsSyncError{Failed: []usecase.ExternalResult{failed}}
		}
		r := usecase.ExternalResult{Path: req.Path, Action: usecase.ExternalSwitched, Commit: "c7"}
		opts.Report(r)
		return externals.Entry{Path: req.Path}, []usecase.ExternalResult{r}, nil
	}}
	srv, root := watchedExternalsServer(t, x)

	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.EditExternal(&daemonpb.EditExternalRequest{
		Root: root, Path: "lib", Url: "/o/lib", Branch: "dev", Commit: "c7", SourceRoot: "src", Sparse: []string{"a"}, Optional: true,
	}, stream))
	require.Equal(t, usecase.ExternalAddRequest{Path: "lib", URL: "/o/lib", Branch: "dev", Commit: "c7", Root: "src", Sparse: []string{"a"}, Optional: true}, got)
	require.Len(t, externalEvents(stream.events()), 1)
	outcome := terminalEvent(t, stream.events()).GetResult().GetExternals()
	require.Equal(t, "switched", outcome.GetResults()[0].GetAction())

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.EditExternal(&daemonpb.EditExternalRequest{Root: root, Path: "denied", Url: "../x", Tag: "v1", Float: true}, stream))
	require.True(t, got.Float)
	outcome = terminalEvent(t, stream.events()).GetResult().GetExternals()
	require.EqualValues(t, 1, outcome.GetFailed())

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.EditExternal(&daemonpb.EditExternalRequest{Root: root, Path: "bad", Url: "../x"}, stream))
	require.Equal(t, "bad is not an external", failureOf(t, stream.events()).GetMessage())

	plain := newExternalsServer(t, RepoOps{Update: &stubUpdateRunner{}}, nil, Accounts{})
	_, err := plain.repos.watch(root)
	require.NoError(t, err)
	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, plain.EditExternal(&daemonpb.EditExternalRequest{Root: root, Path: "lib"}, stream))
	require.Contains(t, failureOf(t, stream.events()).GetMessage(), "not configured")
}

func TestServer_BumpExternals(t *testing.T) {
	var gotPaths []string
	var gotForce bool
	var gotMode string
	x := &stubExternals{bumpFn: func(_ string, paths []string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		gotPaths, gotForce, gotMode = paths, opts.Force, opts.Mode
		if len(paths) == 0 {
			return nil, clientDomain.NewUserError("HEAD is detached")
		}
		return []usecase.ExternalResult{{Path: "lib", Action: usecase.ExternalPinned, Commit: "c2"}}, nil
	}}
	srv, root := watchedExternalsServer(t, x)
	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.BumpExternals(&daemonpb.BumpExternalsRequest{Root: root, Paths: []string{"lib"}, Force: true}, stream))
	require.Equal(t, []string{"lib"}, gotPaths)
	require.True(t, gotForce)
	require.Equal(t, usecase.ExternalsAll, gotMode, "bumped optional entries are synced, like the CLI")
	require.Equal(t, "pinned to c2", terminalEvent(t, stream.events()).GetResult().GetExternals().GetResults()[0].GetMessage())

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.BumpExternals(&daemonpb.BumpExternalsRequest{Root: root}, stream))
	require.Contains(t, failureOf(t, stream.events()).GetMessage(), "detached")
}

func TestServer_RemoveExternal(t *testing.T) {
	x := &stubExternals{removeFn: func(_, path string, keep bool) (usecase.ExternalResult, error) {
		if path == "nope" {
			return usecase.ExternalResult{}, clientDomain.NewUserError("no external at nope")
		}
		action := usecase.ExternalRemoved
		if keep {
			action = usecase.ExternalKept
		}
		return usecase.ExternalResult{Path: path, Action: action, Detail: "kept on request"}, nil
	}}
	srv, root := watchedExternalsServer(t, x)
	resp, err := srv.RemoveExternal(context.Background(), &daemonpb.RemoveExternalRequest{Root: root, Path: "lib", KeepFiles: true})
	require.NoError(t, err)
	require.Equal(t, "kept", resp.GetResult().GetAction())
	require.Equal(t, "kept (kept on request)", resp.GetResult().GetMessage())

	_, err = srv.RemoveExternal(context.Background(), &daemonpb.RemoveExternalRequest{Root: root, Path: "nope"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	plain := newExternalsServer(t, RepoOps{}, nil, Accounts{})
	_, err = plain.RemoveExternal(context.Background(), &daemonpb.RemoveExternalRequest{Root: root, Path: "lib"})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestServer_PinExternals(t *testing.T) {
	failed := usecase.ExternalResult{Path: "tools", Action: usecase.ExternalFailed, Err: errors.New("pending merge")}
	x := &stubExternals{pinFn: func(_ string, paths []string) ([]usecase.ExternalResult, error) {
		if len(paths) == 0 {
			return nil, clientDomain.NewUserError("inside a re-rooted copy")
		}
		return []usecase.ExternalResult{{Path: "lib", Action: usecase.ExternalPinned, Commit: "c3"}, failed},
			&usecase.ExternalsSyncError{Failed: []usecase.ExternalResult{failed}}
	}}
	srv, root := watchedExternalsServer(t, x)
	outcome, err := srv.PinExternals(context.Background(), &daemonpb.PinExternalsRequest{Root: root, Paths: []string{"lib", "tools"}})
	require.NoError(t, err)
	require.Len(t, outcome.GetResults(), 2)
	require.EqualValues(t, 1, outcome.GetFailed())
	require.Equal(t, "1 external not synced: tools: pending merge", outcome.GetError())

	_, err = srv.PinExternals(context.Background(), &daemonpb.PinExternalsRequest{Root: root})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	plain := newExternalsServer(t, RepoOps{}, nil, Accounts{})
	_, err = plain.PinExternals(context.Background(), &daemonpb.PinExternalsRequest{Root: root})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestServer_UpdateRunsExternalsStep(t *testing.T) {
	var gotMode string
	x := &stubExternals{}
	x.syncFn = func(root string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		gotMode = opts.Mode
		return reportingSync([]usecase.ExternalResult{{Path: "lib", Action: usecase.ExternalUpToDate}}, nil)(root, opts)
	}
	srv, root := watchedExternalsServer(t, x)

	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Update(&daemonpb.UpdateRequest{Root: root}, stream))
	require.Equal(t, usecase.ExternalsDefault, gotMode, "the daemon syncs externals like nipa update")
	sync := terminalEvent(t, stream.events()).GetResult().GetSync()
	require.Equal(t, "main", sync.GetBranch())
	require.Equal(t, "up to date", sync.GetExternals().GetResults()[0].GetAction())
	require.Equal(t, []string{"tag moved"}, sync.GetExternals().GetWarnings())

	x.syncCalls = 0
	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Update(&daemonpb.UpdateRequest{Root: root, Externals: "none"}, stream))
	require.Zero(t, x.syncCalls)
	require.Nil(t, terminalEvent(t, stream.events()).GetResult().GetSync().GetExternals())

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Update(&daemonpb.UpdateRequest{Root: root, Externals: "some"}, stream))
	require.EqualValues(t, 400, failureOf(t, stream.events()).GetCode())
	require.Zero(t, x.syncCalls, "an invalid mode is refused before the update runs")

	// Nothing to report: no externals outcome.
	x.syncFn = func(string, usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) { return nil, nil }
	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Update(&daemonpb.UpdateRequest{Root: root, Externals: "all"}, stream))
	require.Nil(t, terminalEvent(t, stream.events()).GetResult().GetSync().GetExternals())

	// A step that cannot run is reported, the update still succeeds.
	x.syncFn = func(string, usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		return nil, clientDomain.NewUserError(".nipaexternals: line 1: bad")
	}
	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Update(&daemonpb.UpdateRequest{Root: root}, stream))
	require.Contains(t, terminalEvent(t, stream.events()).GetResult().GetSync().GetExternals().GetError(), "line 1")
}

func TestServer_SwitchCommitAndExternals(t *testing.T) {
	var gotCommit, gotMode string
	x := &stubExternals{syncFn: func(_ string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		gotMode = opts.Mode
		return []usecase.ExternalResult{{Path: "lib", Action: usecase.ExternalSwitched}}, nil
	}}
	root := newTestClone(t)
	srv := newExternalsServer(t, RepoOps{Update: &stubUpdateRunner{commitFn: func(_ context.Context, _, commit string, _ ...usecase.DownloadProgress) error {
		gotCommit = commit
		if commit == "bad" {
			return clientDomain.NewUserError("unknown commit")
		}
		return nil
	}}}, x, Accounts{})
	_, err := srv.repos.watch(root)
	require.NoError(t, err)
	seedCommit(t, root, "c77", "h77")

	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Switch(&daemonpb.SwitchRequest{Root: root, Commit: "c77", Externals: "all"}, stream))
	require.Equal(t, "c77", gotCommit)
	require.Equal(t, usecase.ExternalsAll, gotMode)
	sync := terminalEvent(t, stream.events()).GetResult().GetSync()
	require.Equal(t, "main", sync.GetBranch())
	require.Equal(t, "c77", sync.GetCommitId())
	require.Len(t, sync.GetExternals().GetResults(), 1)

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Switch(&daemonpb.SwitchRequest{Root: root, Commit: "bad"}, stream))
	require.Contains(t, failureOf(t, stream.events()).GetMessage(), "unknown commit")

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Switch(&daemonpb.SwitchRequest{Root: root, Branch: "dev", Tag: "v1"}, stream))
	require.Contains(t, failureOf(t, stream.events()).GetMessage(), "one of branch, tag or commit")

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Switch(&daemonpb.SwitchRequest{Root: root, Branch: "dev", Externals: "x"}, stream))
	require.EqualValues(t, 400, failureOf(t, stream.events()).GetCode())
}

func TestServer_CloneRunsExternalsStep(t *testing.T) {
	var gotRoot string
	x := &stubExternals{syncFn: func(root string, _ usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		gotRoot = root
		return []usecase.ExternalResult{{Path: "lib", Action: usecase.ExternalCloned, Commit: "c1"}}, nil
	}}
	srv := newExternalsServer(t, RepoOps{}, x, Accounts{Clone: fakeClone(t)})
	target := filepath.Join(t.TempDir(), "game")

	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Clone(&daemonpb.CloneRequest{Url: "https://nipa.studio.test/studio/game", Branch: "main", Target: target}, stream))
	require.Equal(t, target, gotRoot)
	sync := terminalEvent(t, stream.events()).GetResult().GetSync()
	require.Equal(t, "c42", sync.GetCommitId())
	require.Equal(t, "cloned at c1", sync.GetExternals().GetResults()[0].GetMessage())

	stream = &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Clone(&daemonpb.CloneRequest{Url: "u", Target: filepath.Join(t.TempDir(), "y"), Externals: "nope"}, stream))
	require.EqualValues(t, 400, failureOf(t, stream.events()).GetCode())
}

// The result lists what the clone and its externals skipped, as paths in the
// parent working copy.
func TestServer_CloneReportsSkippedNames(t *testing.T) {
	target := filepath.Join(t.TempDir(), "game")
	x := &stubExternals{syncFn: func(_ string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		opts.Progress.(usecase.SkippedProgress).Skipped(filepath.Join(target, "vendor", "lib"), []string{"con.txt"})
		return nil, nil
	}}
	clone := fakeClone(t)
	srv := newExternalsServer(t, RepoOps{}, x, Accounts{Clone: func(ctx context.Context, url, branch string, sparse []string, target string, progress usecase.DownloadProgress) error {
		progress.(usecase.SkippedProgress).Skipped(target, []string{"q?.txt", "art/aux.d/"})
		return clone(ctx, url, branch, sparse, target, progress)
	}})

	stream := &opTestStream{ctx: context.Background()}
	require.NoError(t, srv.Clone(&daemonpb.CloneRequest{Url: "u", Branch: "main", Target: target}, stream))
	require.Equal(t, []string{"art/aux.d/", "q?.txt", "vendor/lib/con.txt"}, terminalEvent(t, stream.events()).GetResult().GetSkipped())
}

func TestServer_StatusListsExternalsNotOK(t *testing.T) {
	x := &stubExternals{listFn: func(string, usecase.ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error) {
		return []clientDomain.ExternalInfo{
			{Path: "ok", State: clientDomain.ExternalStateOK},
			{Path: "far", State: clientDomain.ExternalStateOutsideSparse},
			{Path: "gone", State: clientDomain.ExternalStateMissing, Commit: "c1"},
		}, []string{".nipaexternals has local changes"}, nil
	}}
	srv, root := watchedExternalsServer(t, x)

	resp, err := srv.Status(context.Background(), &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err)
	require.Empty(t, resp.GetExternals())
	require.Zero(t, x.listCalls, "no .nipaexternals: the list is not even opened")

	require.NoError(t, os.WriteFile(filepath.Join(root, externals.FileName), []byte("gone /o/p commit=c1\n"), 0o644))
	resp, err = srv.Status(context.Background(), &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err)
	require.Len(t, resp.GetExternals(), 1)
	require.Equal(t, "gone", resp.GetExternals()[0].GetPath())
	require.Equal(t, "commit c1", resp.GetExternals()[0].GetPin())
	require.Contains(t, resp.GetWarnings(), ".nipaexternals has local changes")

	x.listFn = func(string, usecase.ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error) {
		return nil, nil, errors.New("broken")
	}
	resp, err = srv.Status(context.Background(), &daemonpb.StatusRequest{Root: root})
	require.NoError(t, err, "externals never fail status")
	require.Contains(t, resp.GetWarnings(), "externals: broken")
}

func TestStatusExternalsDedupesWarnings(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, externals.FileName), nil, 0o644))
	srv := &Server{externals: &stubExternals{listFn: func(string, usecase.ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error) {
		return nil, []string{"same"}, nil
	}}}
	infos, warnings := srv.statusExternals(context.Background(), root, []string{"same"})
	require.Empty(t, infos)
	require.Equal(t, []string{"same"}, warnings)

	none := &Server{}
	infos, warnings = none.statusExternals(context.Background(), root, nil)
	require.Nil(t, infos)
	require.Nil(t, warnings)
}

// cloneInto makes dir a minimal working copy the registry can watch.
func cloneInto(t *testing.T, dir string) {
	t.Helper()
	src := newTestClone(t)
	require.NoError(t, os.CopyFS(dir, os.DirFS(src)))
}

// A nested copy watched as its own repository is held while the parent's
// externals operation changes it, and a busy one makes the parent wait.
func TestServer_ExternalsWaitForWatchedNestedCopies(t *testing.T) {
	called := make(chan struct{}, 4)
	x := &stubExternals{
		syncFn: func(string, usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
			called <- struct{}{}
			return []usecase.ExternalResult{{Path: "lib", Action: usecase.ExternalUpToDate}}, nil
		},
		removeFn: func(_, path string, _ bool) (usecase.ExternalResult, error) {
			called <- struct{}{}
			return usecase.ExternalResult{Path: path, Action: usecase.ExternalRemoved}, nil
		},
	}
	srv, root := watchedExternalsServer(t, x)
	nested := filepath.Join(root, "lib")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	cloneInto(t, nested)
	nestedRepo, err := srv.repos.watch(nested)
	require.NoError(t, err)
	sibling := root + "-other" // shares the prefix but is not below root
	require.NoError(t, os.MkdirAll(sibling, 0o755))
	cloneInto(t, sibling)
	siblingRepo, err := srv.repos.watch(sibling)
	require.NoError(t, err)
	freeSibling, _, err := siblingRepo.coord.Acquire(context.Background(), true)
	require.NoError(t, err)
	defer freeSibling()

	free, _, err := nestedRepo.coord.Acquire(context.Background(), true)
	require.NoError(t, err)
	done := make(chan error, 1)
	stream := &opTestStream{ctx: context.Background()}
	go func() { done <- srv.SyncExternals(&daemonpb.SyncExternalsRequest{Root: root}, stream) }()
	require.Eventually(t, func() bool { return nestedRepo.coord.queuedLen() == 1 }, 5*time.Second, 5*time.Millisecond)
	select {
	case <-called:
		t.Fatal("the sync ran while the nested copy was busy")
	default:
	}
	free()
	<-called
	require.NoError(t, <-done)
	require.Len(t, terminalEvent(t, stream.events()).GetResult().GetExternals().GetResults(), 1)
	busy, _ := nestedRepo.coord.pending()
	require.False(t, busy, "the nested slot is released afterwards")

	// Remove holds it too.
	free, _, err = nestedRepo.coord.Acquire(context.Background(), true)
	require.NoError(t, err)
	removed := make(chan error, 1)
	go func() {
		_, err := srv.RemoveExternal(context.Background(), &daemonpb.RemoveExternalRequest{Root: root, Path: "lib"})
		removed <- err
	}()
	require.Eventually(t, func() bool { return nestedRepo.coord.queuedLen() == 1 }, 5*time.Second, 5*time.Millisecond)
	free()
	<-called
	require.NoError(t, <-removed)

	// Cancelled while waiting for the nested copy: the call fails, nothing ran.
	free, _, err = nestedRepo.coord.Acquire(context.Background(), true)
	require.NoError(t, err)
	defer free()
	ctx, cancel := context.WithCancel(context.Background())
	stream = &opTestStream{ctx: ctx}
	go func() { done <- srv.SyncExternals(&daemonpb.SyncExternalsRequest{Root: root}, stream) }()
	require.Eventually(t, func() bool { return nestedRepo.coord.queuedLen() == 1 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	require.NotNil(t, failureOf(t, stream.events()))
	_, err = srv.RemoveExternal(ctx, &daemonpb.RemoveExternalRequest{Root: root, Path: "lib"})
	require.Error(t, err)

	// The externals step reports a step it could not start.
	require.Contains(t, srv.externalsStep(ctx, root, usecase.ExternalsDefault, newProgressAdapter()).GetError(), "context canceled")
	require.Empty(t, called)
}
