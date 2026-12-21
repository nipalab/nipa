package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
)

type externalsDaemon struct {
	*opsDaemon
	list    *daemonpb.ListExternalsResponse
	listReq *daemonpb.ListExternalsRequest
	syncReq *daemonpb.SyncExternalsRequest
	pin     *daemonpb.ExternalsOutcome
	pinReq  *daemonpb.PinExternalsRequest
	addReq  *daemonpb.AddExternalRequest
	editReq *daemonpb.EditExternalRequest
	updReq  *daemonpb.UpdateRequest
	bumpReq *daemonpb.BumpExternalsRequest
	rmReq   *daemonpb.RemoveExternalRequest
	rm      *daemonpb.RemoveExternalResponse
	extErr  error
}

func (d *externalsDaemon) AddExternal(_ context.Context, req *daemonpb.AddExternalRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
	d.addReq = req
	return d.opStream()
}

func (d *externalsDaemon) EditExternal(_ context.Context, req *daemonpb.EditExternalRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
	d.editReq = req
	return d.opStream()
}

func (d *externalsDaemon) Update(_ context.Context, req *daemonpb.UpdateRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
	d.updReq = req
	return d.opStream()
}

func (d *externalsDaemon) BumpExternals(_ context.Context, req *daemonpb.BumpExternalsRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
	d.bumpReq = req
	return d.opStream()
}

func (d *externalsDaemon) RemoveExternal(_ context.Context, req *daemonpb.RemoveExternalRequest, _ ...grpc.CallOption) (*daemonpb.RemoveExternalResponse, error) {
	d.rmReq = req
	return d.rm, d.extErr
}

func (d *externalsDaemon) ListExternals(_ context.Context, req *daemonpb.ListExternalsRequest, _ ...grpc.CallOption) (*daemonpb.ListExternalsResponse, error) {
	d.listReq = req
	return d.list, d.extErr
}

func (d *externalsDaemon) SyncExternals(_ context.Context, req *daemonpb.SyncExternalsRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
	d.syncReq = req
	return d.opStream()
}

func (d *externalsDaemon) PinExternals(_ context.Context, req *daemonpb.PinExternalsRequest, _ ...grpc.CallOption) (*daemonpb.ExternalsOutcome, error) {
	d.pinReq = req
	return d.pin, d.extErr
}

func newExternalsService(t *testing.T) (*Service, *externalsDaemon, *recorder) {
	t.Helper()
	_, ops, rec, _ := newOps(t)
	d := &externalsDaemon{opsDaemon: ops}
	svc := New(func(context.Context) (Session, error) { return &opsSession{client: d}, nil }, &memStore{}, nil)
	svc.Events = rec.emit
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	return svc, d, rec
}

func libInfo() *daemonpb.ExternalInfo {
	return &daemonpb.ExternalInfo{
		Path: "vendor/lib", Url: "https://nipa.test/org/lib", Resolved: "https://nipa.test/org/lib",
		Pin: "commit c1", Commit: "c1", Tag: "v1", Branch: "main", Float: true, SourceRoot: "src",
		Sparse: []string{"a"}, Optional: true, CheckedOut: "c0", Head: "commit c0", State: "moved", Detail: "at c0",
	}
}

func libExternal() External {
	return External{
		Path: "vendor/lib", URL: "https://nipa.test/org/lib", Resolved: "https://nipa.test/org/lib", Pin: "commit c1", Commit: "c1", Tag: "v1", Branch: "main",
		Float: true, SourceRoot: "src", Sparse: []string{"a"}, Optional: true, CheckedOut: "c0", Head: "commit c0",
		State: "moved", Detail: "at c0",
	}
}

func TestService_ExternalsList(t *testing.T) {
	svc, d, _ := newExternalsService(t)
	d.list = &daemonpb.ListExternalsResponse{
		Externals: []*daemonpb.ExternalInfo{libInfo(), {Path: "art", State: "missing"}},
		Warnings:  []string{".nipaexternals has local changes"},
	}
	list, err := svc.Externals(ctx, "/work/game")
	require.NoError(t, err)
	require.Equal(t, ExternalsList{
		Externals: []External{libExternal(), {Path: "art", State: "missing", Sparse: []string{}}},
		Warnings:  []string{".nipaexternals has local changes"},
	}, list)
	require.Equal(t, "/work/game", d.listReq.GetRoot())
	require.False(t, d.listReq.GetStatus(), "the list stays cheap")

	d.list = &daemonpb.ListExternalsResponse{}
	list, err = svc.Externals(ctx, "/work/game")
	require.NoError(t, err)
	require.NotNil(t, list.Externals)
	require.NotNil(t, list.Warnings)
	require.Empty(t, list.Externals)

	d.extErr = status.Error(codes.Internal, "bad file")
	list, err = svc.Externals(ctx, "/work/game")
	require.EqualError(t, err, "bad file")
	require.NotNil(t, list.Externals)
}

func TestService_SyncExternalsStreamsResults(t *testing.T) {
	svc, d, rec := newExternalsService(t)
	d.op = opEvents(
		&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Started{Started: &daemonpb.OpStarted{Phase: "externals"}}},
		&daemonpb.OpEvent{Event: &daemonpb.OpEvent_External{External: &daemonpb.ExternalResult{Path: "vendor/lib", Action: "switched", Commit: "c1", Message: "switched to c1"}}},
		&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Result{Result: &daemonpb.OpResult{Outcome: &daemonpb.OpResult_Externals{Externals: &daemonpb.ExternalsOutcome{
			Results: []*daemonpb.ExternalResult{
				{Path: "vendor/lib", Action: "switched", Commit: "c1", Message: "switched to c1"},
				{Path: "art", Action: "failed", Detail: "d", Error: "no permission"},
			},
			Warnings: []string{"w"},
			Failed:   1,
			Error:    "1 external not synced: art: no permission",
		}}}}},
	)
	out, err := svc.SyncExternals(ctx, "/work/game", []string{"vendor/lib", "art"}, true)
	require.NoError(t, err)
	require.Equal(t, OpOutcome{Externals: &ExternalsOutcome{
		Results: []ExternalResult{
			{Path: "vendor/lib", Action: "switched", Commit: "c1", Message: "switched to c1"},
			{Path: "art", Action: "failed", Detail: "d", Error: "no permission"},
		},
		Warnings: []string{"w"},
		Failed:   1,
		Error:    "1 external not synced: art: no permission",
	}}, out)
	require.Equal(t, []string{"vendor/lib", "art"}, d.syncReq.GetPaths())
	require.True(t, d.syncReq.GetForce())
	require.Equal(t, "/work/game", d.syncReq.GetRoot())
	require.Equal(t, []any{
		OpProgress{Root: "/work/game", Op: "externals", Phase: "externals"},
		OpProgress{Root: "/work/game", Op: "externals", Phase: "external", External: &ExternalResult{Path: "vendor/lib", Action: "switched", Commit: "c1", Message: "switched to c1"}},
	}, rec.snapshot())

	d.op = opEvents(&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Failure{Failure: &daemonpb.OpFailure{Code: 400, Message: "no externals"}}})
	_, err = svc.SyncExternals(ctx, "/work/game", nil, false)
	require.EqualError(t, err, "no externals")
}

func TestService_UpdateCarriesExternalsOutcome(t *testing.T) {
	svc, d, _ := newExternalsService(t)
	d.op = opEvents(&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Result{Result: &daemonpb.OpResult{Outcome: &daemonpb.OpResult_Sync{Sync: &daemonpb.SyncResult{
		Branch: "main", CommitId: "c2",
		Externals: &daemonpb.ExternalsOutcome{Failed: 1, Error: "1 external not synced: lib: no permission", Results: []*daemonpb.ExternalResult{{Path: "lib", Error: "no permission"}}},
	}}}}})
	out, err := svc.Update(ctx, "/work/game", "all")
	require.NoError(t, err)
	require.Equal(t, OpOutcome{Branch: "main", CommitID: "c2", Externals: &ExternalsOutcome{
		Results:  []ExternalResult{{Path: "lib", Error: "no permission"}},
		Warnings: []string{},
		Failed:   1,
		Error:    "1 external not synced: lib: no permission",
	}}, out)
	require.Equal(t, "all", d.updReq.GetExternals())
}

func TestService_PinExternals(t *testing.T) {
	svc, d, _ := newExternalsService(t)
	d.pin = &daemonpb.ExternalsOutcome{Results: []*daemonpb.ExternalResult{{Path: "vendor/lib", Action: "pinned", Commit: "c3"}}}
	out, err := svc.PinExternals(ctx, "/work/game", []string{"vendor/lib"})
	require.NoError(t, err)
	require.Equal(t, ExternalsOutcome{Results: []ExternalResult{{Path: "vendor/lib", Action: "pinned", Commit: "c3"}}, Warnings: []string{}}, out)
	require.Equal(t, []string{"vendor/lib"}, d.pinReq.GetPaths())

	d.extErr = status.Error(codes.FailedPrecondition, "HEAD is detached")
	out, err = svc.PinExternals(ctx, "/work/game", nil)
	require.EqualError(t, err, "HEAD is detached")
	require.NotNil(t, out.Results)
}

func TestService_ExternalsClientErrors(t *testing.T) {
	svc := New(func(context.Context) (Session, error) { return nil, status.Error(codes.Unavailable, "no daemon") }, &memStore{}, nil)
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	list, err := svc.Externals(ctx, "/work/game")
	require.Error(t, err)
	require.NotNil(t, list.Externals)
	pin, err := svc.PinExternals(ctx, "/work/game", nil)
	require.Error(t, err)
	require.NotNil(t, pin.Results)
}

func TestService_ChangesHeadKindAndExternals(t *testing.T) {
	svc, d, _, _ := newOps(t)
	d.status = &daemonpb.StatusResponse{
		Head:      &daemonpb.StatusHead{Kind: "commit", Name: "4fz1k9q2abcdef"},
		Externals: []*daemonpb.ExternalInfo{libInfo()},
	}
	changes, err := svc.Changes(ctx, "/work/game")
	require.NoError(t, err)
	require.Equal(t, "4fz1k9q2abcdef", changes.Detached)
	require.Equal(t, "commit", changes.DetachedKind)
	require.Equal(t, []External{libExternal()}, changes.Externals)

	d.status = &daemonpb.StatusResponse{Branch: "main"}
	changes, err = svc.Changes(ctx, "/work/game")
	require.NoError(t, err)
	require.Empty(t, changes.DetachedKind)
	require.Nil(t, changes.Externals)
}

func TestService_ExternalsStatusCarriesFiles(t *testing.T) {
	svc, d, _ := newExternalsService(t)
	info := libInfo()
	info.Status = &daemonpb.ExternalFileStatus{Modified: []string{"a.txt"}, Untracked: []string{"b.txt"}}
	d.list = &daemonpb.ListExternalsResponse{Externals: []*daemonpb.ExternalInfo{info, {Path: "art", State: "missing"}}}
	list, err := svc.ExternalsStatus(ctx, "/work/game")
	require.NoError(t, err)
	require.True(t, d.listReq.GetStatus())
	want := libExternal()
	want.Files = &ExternalFiles{
		Staged: []string{}, Modified: []string{"a.txt"}, Deleted: []string{}, Untracked: []string{"b.txt"},
		Missing: []string{}, Conflicts: []string{},
	}
	require.Equal(t, []External{want, {Path: "art", State: "missing", Sparse: []string{}}}, list.Externals)
}

func TestService_AddExternal(t *testing.T) {
	svc, d, rec := newExternalsService(t)
	d.op = opEvents(
		&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Started{Started: &daemonpb.OpStarted{Phase: "externals"}}}, &daemonpb.OpEvent{Event: &daemonpb.OpEvent_Result{Result: &daemonpb.OpResult{Outcome: &daemonpb.OpResult_Externals{Externals: &daemonpb.ExternalsOutcome{
			Results: []*daemonpb.ExternalResult{{Path: "vendor/lib", Action: "cloned", Commit: "c1"}},
		}}}}})
	out, err := svc.AddExternal(ctx, "/work/game", ExternalInput{
		Path: "vendor/lib", URL: "../lib", Branch: "main", Float: true, Root: "src", Sparse: []string{"a", "b"}, Optional: true,
	})
	require.NoError(t, err)
	require.Equal(t, []ExternalResult{{Path: "vendor/lib", Action: "cloned", Commit: "c1"}}, out.Externals.Results)
	require.Equal(t, "/work/game", d.addReq.GetRoot())
	require.Equal(t, "vendor/lib", d.addReq.GetPath())
	require.Equal(t, "../lib", d.addReq.GetUrl())
	require.Equal(t, "main", d.addReq.GetBranch())
	require.True(t, d.addReq.GetFloat())
	require.Equal(t, "src", d.addReq.GetSourceRoot())
	require.Equal(t, []string{"a", "b"}, d.addReq.GetSparse())
	require.True(t, d.addReq.GetOptional())
	require.Equal(t, []any{OpProgress{Root: "/work/game", Op: "addExternal", Phase: "externals"}}, rec.snapshot(), "progress carries the add op")

	d.op = opEvents(&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Failure{Failure: &daemonpb.OpFailure{Code: 400, Message: "path is already declared"}}})
	_, err = svc.AddExternal(ctx, "/work/game", ExternalInput{Path: "vendor/lib", URL: "../lib", Tag: "v1", Commit: "c1"})
	require.EqualError(t, err, "path is already declared")
	require.Equal(t, "v1", d.addReq.GetTag())
	require.Equal(t, "c1", d.addReq.GetCommit())
}

func TestService_EditExternal(t *testing.T) {
	svc, d, rec := newExternalsService(t)
	d.op = opEvents(
		&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Started{Started: &daemonpb.OpStarted{Phase: "externals"}}}, &daemonpb.OpEvent{Event: &daemonpb.OpEvent_Result{Result: &daemonpb.OpResult{Outcome: &daemonpb.OpResult_Externals{Externals: &daemonpb.ExternalsOutcome{
			Results: []*daemonpb.ExternalResult{{Path: "vendor/lib", Action: "switched", Commit: "c4"}},
		}}}}})
	out, err := svc.EditExternal(ctx, "/work/game", ExternalInput{
		Path: "vendor/lib", URL: "/org/lib", Branch: "dev", Commit: "c4", Root: "src", Sparse: []string{"a"}, Optional: true,
	})
	require.NoError(t, err)
	require.Equal(t, "c4", out.Externals.Results[0].Commit)
	require.Equal(t, "/work/game", d.editReq.GetRoot())
	require.Equal(t, "vendor/lib", d.editReq.GetPath())
	require.Equal(t, "/org/lib", d.editReq.GetUrl())
	require.Equal(t, "dev", d.editReq.GetBranch())
	require.Equal(t, "c4", d.editReq.GetCommit())
	require.Equal(t, "src", d.editReq.GetSourceRoot())
	require.Equal(t, []string{"a"}, d.editReq.GetSparse())
	require.True(t, d.editReq.GetOptional())
	require.Equal(t, []any{OpProgress{Root: "/work/game", Op: "editExternal", Phase: "externals"}}, rec.snapshot())

	d.op = opEvents(&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Failure{Failure: &daemonpb.OpFailure{Code: 400, Message: "lib is not an external"}}})
	_, err = svc.EditExternal(ctx, "/work/game", ExternalInput{Path: "lib", URL: "../lib", Tag: "v1", Float: true})
	require.EqualError(t, err, "lib is not an external")
	require.Equal(t, "v1", d.editReq.GetTag())
	require.True(t, d.editReq.GetFloat())
}

func TestService_BumpExternals(t *testing.T) {
	svc, d, rec := newExternalsService(t)
	d.op = opEvents(
		&daemonpb.OpEvent{Event: &daemonpb.OpEvent_Started{Started: &daemonpb.OpStarted{Phase: "externals"}}}, &daemonpb.OpEvent{Event: &daemonpb.OpEvent_Result{Result: &daemonpb.OpResult{Outcome: &daemonpb.OpResult_Externals{Externals: &daemonpb.ExternalsOutcome{
			Results: []*daemonpb.ExternalResult{{Path: "vendor/lib", Action: "switched", Commit: "c2"}},
		}}}}})
	out, err := svc.BumpExternals(ctx, "/work/game", []string{"vendor/lib"}, true)
	require.NoError(t, err)
	require.Equal(t, "c2", out.Externals.Results[0].Commit)
	require.Equal(t, []string{"vendor/lib"}, d.bumpReq.GetPaths())
	require.True(t, d.bumpReq.GetForce())
	require.Equal(t, "/work/game", d.bumpReq.GetRoot())
	require.Equal(t, []any{OpProgress{Root: "/work/game", Op: "bumpExternals", Phase: "externals"}}, rec.snapshot())
}

func TestService_RemoveExternal(t *testing.T) {
	svc, d, _ := newExternalsService(t)
	d.rm = &daemonpb.RemoveExternalResponse{Result: &daemonpb.ExternalResult{Path: "vendor/lib", Action: "kept", Detail: "it has local changes"}}
	out, err := svc.RemoveExternal(ctx, "/work/game", "vendor/lib", true)
	require.NoError(t, err)
	require.Equal(t, ExternalResult{Path: "vendor/lib", Action: "kept", Detail: "it has local changes"}, out)
	require.Equal(t, "vendor/lib", d.rmReq.GetPath())
	require.True(t, d.rmReq.GetKeepFiles())

	d.extErr = status.Error(codes.FailedPrecondition, "HEAD is detached")
	_, err = svc.RemoveExternal(ctx, "/work/game", "vendor/lib", false)
	require.EqualError(t, err, "HEAD is detached")
	require.False(t, d.rmReq.GetKeepFiles())
}

func TestService_ExternalsEditClientErrors(t *testing.T) {
	svc := New(func(context.Context) (Session, error) { return nil, status.Error(codes.Unavailable, "no daemon") }, &memStore{}, nil)
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	_, err := svc.RemoveExternal(ctx, "/work/game", "lib", false)
	require.Error(t, err)
	_, err = svc.ExternalsStatus(ctx, "/work/game")
	require.Error(t, err)
}
