package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/externals"
)

// ExternalsRunner is the externals usecase (usecase.Externals) behind
// ListExternals, SyncExternals, the edit RPCs, the externals step of
// Update/Switch/Clone and the externals array of Status. It dials every
// external's server itself (one connection per host and run), so it is shared
// by every watched root.
type ExternalsRunner interface {
	List(ctx context.Context, root string, opts usecase.ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error)
	Sync(ctx context.Context, root string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error)
	Add(ctx context.Context, root string, req usecase.ExternalAddRequest, opts usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error)
	Edit(ctx context.Context, root string, req usecase.ExternalAddRequest, opts usecase.ExternalsSyncOptions) (externals.Entry, []usecase.ExternalResult, error)
	Remove(ctx context.Context, root, path string, keepFiles bool) (usecase.ExternalResult, error)
	Pin(ctx context.Context, root string, paths []string) ([]usecase.ExternalResult, error)
	Bump(ctx context.Context, root string, paths []string, opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error)
}

var errExternalsNotConfigured = status.Error(codes.FailedPrecondition, "externals are not configured")

func (s *Server) externalsRunner() (ExternalsRunner, error) {
	if s.externals == nil {
		return nil, errExternalsNotConfigured
	}
	return s.externals, nil
}

// ListExternals answers `nipa externals list [--status]` for a watched root
// under the shared slot. Without status it reads only local metadata.
func (s *Server) ListExternals(ctx context.Context, req *daemonpb.ListExternalsRequest) (*daemonpb.ListExternalsResponse, error) {
	x, err := s.externalsRunner()
	if err != nil {
		return nil, err
	}
	resp := &daemonpb.ListExternalsResponse{}
	err = s.repos.withRepo(ctx, req.GetRoot(), false, func(rp *repo) error {
		infos, warnings, err := x.List(ctx, rp.root, usecase.ExternalsListOptions{Status: req.GetStatus()})
		if err != nil {
			return err
		}
		resp.Externals = externalInfosToPB(infos)
		resp.Warnings = warnings
		return nil
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return resp, nil
}

// SyncExternals brings the nested copies of a watched root to their pins
// (`nipa externals sync`) under the exclusive slot. Each external done is an
// `external` event; failures are per-external results in the outcome.
func (s *Server) SyncExternals(req *daemonpb.SyncExternalsRequest, stream daemonpb.NipaDaemon_SyncExternalsServer) error {
	ctx := stream.Context()
	return s.runOp(ctx, req.GetRoot(), "externals", stream.Send, func(rp *repo, progress *progressAdapter) (*daemonpb.OpEvent, error) {
		x, err := s.externalsRunner()
		if err != nil {
			return nil, err
		}
		mode, err := usecase.ParseExternalsMode(req.GetMode())
		if err != nil {
			return nil, err
		}
		if mode == usecase.ExternalsNone {
			return nil, clientDomain.NewUserError("mode none syncs no external")
		}
		release, err := s.holdNested(ctx, rp.root)
		if err != nil {
			return nil, err
		}
		defer release()
		outcome, err := runExternals(progress, func(opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
			opts.Mode, opts.Force, opts.Paths = mode, req.GetForce(), req.GetPaths()
			return x.Sync(ctx, rp.root, opts)
		})
		if err != nil {
			return nil, err
		}
		return externalsResultEvent(outcome), nil
	})
}

// AddExternal declares an external, stages .nipaexternals and checks the
// external out (`nipa externals add`).
func (s *Server) AddExternal(req *daemonpb.AddExternalRequest, stream daemonpb.NipaDaemon_AddExternalServer) error {
	ctx := stream.Context()
	return s.runOp(ctx, req.GetRoot(), "externals", stream.Send, func(rp *repo, progress *progressAdapter) (*daemonpb.OpEvent, error) {
		x, err := s.externalsRunner()
		if err != nil {
			return nil, err
		}
		release, err := s.holdNested(ctx, rp.root)
		if err != nil {
			return nil, err
		}
		defer release()
		add := usecase.ExternalAddRequest{
			Path: req.GetPath(), URL: req.GetUrl(), Branch: req.GetBranch(), Tag: req.GetTag(), Commit: req.GetCommit(),
			Float: req.GetFloat(), Root: req.GetSourceRoot(), Sparse: req.GetSparse(), Optional: req.GetOptional(),
		}
		outcome, err := runExternals(progress, func(opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
			opts.Mode = usecase.ExternalsAll
			e, results, err := x.Add(ctx, rp.root, add, opts)
			if err != nil && e.Path == "" {
				// Nothing was declared: the request failed as a whole.
				return results, wholeFailure{err}
			}
			return results, err
		})
		if err != nil {
			return nil, err
		}
		return externalsResultEvent(outcome), nil
	})
}

// EditExternal rewrites a declared external in place (URL, version, root,
// sparse set, optional), stages .nipaexternals and syncs that external.
func (s *Server) EditExternal(req *daemonpb.EditExternalRequest, stream daemonpb.NipaDaemon_EditExternalServer) error {
	ctx := stream.Context()
	return s.runOp(ctx, req.GetRoot(), "externals", stream.Send, func(rp *repo, progress *progressAdapter) (*daemonpb.OpEvent, error) {
		x, err := s.externalsRunner()
		if err != nil {
			return nil, err
		}
		release, err := s.holdNested(ctx, rp.root)
		if err != nil {
			return nil, err
		}
		defer release()
		edit := usecase.ExternalAddRequest{
			Path: req.GetPath(), URL: req.GetUrl(), Branch: req.GetBranch(), Tag: req.GetTag(), Commit: req.GetCommit(),
			Float: req.GetFloat(), Root: req.GetSourceRoot(), Sparse: req.GetSparse(), Optional: req.GetOptional(),
		}
		outcome, err := runExternals(progress, func(opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
			e, results, err := x.Edit(ctx, rp.root, edit, opts)
			if err != nil && e.Path == "" {
				// Nothing was written: the request failed as a whole.
				return results, wholeFailure{err}
			}
			return results, err
		})
		if err != nil {
			return nil, err
		}
		return externalsResultEvent(outcome), nil
	})
}

// BumpExternals moves entries with branch= to their branch head, stages the
// file and syncs them (`nipa externals bump`).
func (s *Server) BumpExternals(req *daemonpb.BumpExternalsRequest, stream daemonpb.NipaDaemon_BumpExternalsServer) error {
	ctx := stream.Context()
	return s.runOp(ctx, req.GetRoot(), "externals", stream.Send, func(rp *repo, progress *progressAdapter) (*daemonpb.OpEvent, error) {
		x, err := s.externalsRunner()
		if err != nil {
			return nil, err
		}
		release, err := s.holdNested(ctx, rp.root)
		if err != nil {
			return nil, err
		}
		defer release()
		outcome, err := runExternals(progress, func(opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
			// Like `nipa externals bump`: a bumped optional entry is synced
			// even when it was not checked out yet.
			opts.Mode, opts.Force = usecase.ExternalsAll, req.GetForce()
			return x.Bump(ctx, rp.root, req.GetPaths(), opts)
		})
		if err != nil {
			return nil, err
		}
		return externalsResultEvent(outcome), nil
	})
}

// RemoveExternal drops an external's line and stages the file; the nested
// copy is deleted only when clean (`nipa externals remove`). Exclusive slot.
func (s *Server) RemoveExternal(ctx context.Context, req *daemonpb.RemoveExternalRequest) (*daemonpb.RemoveExternalResponse, error) {
	x, err := s.externalsRunner()
	if err != nil {
		return nil, err
	}
	var result usecase.ExternalResult
	err = s.repos.withRepo(ctx, req.GetRoot(), true, func(rp *repo) error {
		defer rp.changes.publish(nil)
		release, err := s.holdNested(ctx, rp.root)
		if err != nil {
			return err
		}
		defer release()
		result, err = x.Remove(ctx, rp.root, req.GetPath(), req.GetKeepFiles())
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.RemoveExternalResponse{Result: externalResultToPB(result)}, nil
}

// PinExternals writes each nested copy's checked-out commit as its pin and
// stages the file (`nipa externals pin`). Exclusive slot; a refused external
// is a failed result, not an RPC error. Pin only reads the nested copies
// (their checked-out commit), so their slots are not taken.
func (s *Server) PinExternals(ctx context.Context, req *daemonpb.PinExternalsRequest) (*daemonpb.ExternalsOutcome, error) {
	x, err := s.externalsRunner()
	if err != nil {
		return nil, err
	}
	var outcome *daemonpb.ExternalsOutcome
	err = s.repos.withRepo(ctx, req.GetRoot(), true, func(rp *repo) error {
		defer rp.changes.publish(nil)
		results, err := x.Pin(ctx, rp.root, req.GetPaths())
		outcome, err = buildOutcome(results, nil, err)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return outcome, nil
}

// wholeFailure marks an error that fails the call even though it may come
// with results (AddExternal before anything was declared).
type wholeFailure struct{ error }

// runExternals runs one externals call with the stream's progress: download
// progress of the nested operations, one `external` event per external done
// (an "externals" phase starts with the first) and the warnings collected
// into the outcome. An *ExternalsSyncError becomes the outcome's summary;
// any other error fails the call.
func runExternals(progress *progressAdapter, fn func(usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error)) (*daemonpb.ExternalsOutcome, error) {
	var warnings []string
	opts := usecase.ExternalsSyncOptions{
		Progress: progress,
		Report:   progress.external,
		Warn:     func(msg string) { warnings = append(warnings, msg) },
	}
	results, err := fn(opts)
	var whole wholeFailure
	if errors.As(err, &whole) {
		return nil, whole.error
	}
	return buildOutcome(results, warnings, err)
}

// buildOutcome turns usecase results into the wire outcome. A sync error
// (some externals failed) is part of the outcome; other errors are returned.
func buildOutcome(results []usecase.ExternalResult, warnings []string, err error) (*daemonpb.ExternalsOutcome, error) {
	var syncErr *usecase.ExternalsSyncError
	if err != nil && !errors.As(err, &syncErr) {
		return nil, err
	}
	out := &daemonpb.ExternalsOutcome{Warnings: warnings}
	for _, r := range results {
		pb := externalResultToPB(r)
		if pb.Error != "" {
			out.Failed++
		}
		out.Results = append(out.Results, pb)
	}
	if syncErr != nil {
		out.Error = syncErr.Error()
	}
	return out, nil
}

// externalsStep is the externals step of Update, Switch and Clone: it runs
// after the parent operation succeeded and never fails it. A step that could
// not run at all (a malformed .nipaexternals) is reported in the outcome's
// error. nil means nothing to report.
func (s *Server) externalsStep(ctx context.Context, root, mode string, progress *progressAdapter) *daemonpb.ExternalsOutcome {
	if s.externals == nil || mode == usecase.ExternalsNone {
		return nil
	}
	release, err := s.holdNested(ctx, root)
	if err != nil {
		return &daemonpb.ExternalsOutcome{Error: err.Error()}
	}
	outcome, err := runExternals(progress, func(opts usecase.ExternalsSyncOptions) ([]usecase.ExternalResult, error) {
		opts.Mode = mode
		return s.externals.Sync(ctx, root, opts)
	})
	release()
	if err != nil {
		return &daemonpb.ExternalsOutcome{Error: err.Error()}
	}
	if len(outcome.GetResults()) == 0 && len(outcome.GetWarnings()) == 0 && outcome.GetError() == "" {
		return nil
	}
	return outcome
}

// statusExternals is the externals array of Status: the externals not ok
// (outside the sparse checkout counts as ok), from local metadata only. A
// root without a .nipaexternals file costs one stat. Problems become
// warnings; Status itself never fails on them.
func (s *Server) statusExternals(ctx context.Context, root string, warnings []string) ([]*daemonpb.ExternalInfo, []string) {
	if s.externals == nil {
		return nil, warnings
	}
	if _, err := os.Stat(filepath.Join(root, externals.FileName)); err != nil {
		return nil, warnings
	}
	infos, ws, err := s.externals.List(ctx, root, usecase.ExternalsListOptions{})
	for _, w := range ws {
		if !slices.Contains(warnings, w) {
			warnings = append(warnings, w)
		}
	}
	if err != nil {
		return nil, append(warnings, "externals: "+err.Error())
	}
	var notOK []clientDomain.ExternalInfo
	for _, i := range infos {
		if i.State != clientDomain.ExternalStateOK && i.State != clientDomain.ExternalStateOutsideSparse {
			notOK = append(notOK, i)
		}
	}
	return externalInfosToPB(notOK), warnings
}

// holdNested takes the exclusive slot of every watched working copy below
// root (a nested copy opened as its own repository), so an externals
// operation of the parent never interleaves with an operation the daemon
// runs on the nested copy itself. The caller already holds root's slot.
// Slots are taken in root order (an ancestor sorts before its descendants),
// so two holders never wait on each other. release publishes a refresh
// notice to each of them (their watchers did not take part) and frees the
// slots; it must be called once.
func (s *Server) holdNested(ctx context.Context, root string) (func(), error) {
	prefix := strings.TrimSuffix(root, string(filepath.Separator)) + string(filepath.Separator)
	type held struct {
		rp      *repo
		release func()
	}
	var hold []held
	release := func() {
		for i := len(hold) - 1; i >= 0; i-- {
			hold[i].rp.changes.publish(nil)
			hold[i].release()
		}
	}
	for _, listed := range s.repos.list() {
		if !strings.HasPrefix(listed.root, prefix) {
			continue
		}
		rp, unref, err := s.repos.ref(listed.root)
		if err != nil {
			continue // unwatched in the meantime
		}
		free, _, err := rp.coord.Acquire(ctx, true)
		if err != nil {
			unref()
			release()
			return nil, err
		}
		hold = append(hold, held{rp: rp, release: func() { free(); unref() }})
	}
	return release, nil
}

func externalsResultEvent(outcome *daemonpb.ExternalsOutcome) *daemonpb.OpEvent {
	return opResultEvent(&daemonpb.OpResult{Outcome: &daemonpb.OpResult_Externals{Externals: outcome}})
}

func externalResultToPB(r usecase.ExternalResult) *daemonpb.ExternalResult {
	out := &daemonpb.ExternalResult{
		Path: r.Path, Action: r.Action, Commit: r.Commit, Detail: r.Detail, Message: r.Message(),
	}
	if r.Err != nil {
		out.Error = r.Err.Error()
	}
	return out
}

func externalInfosToPB(infos []clientDomain.ExternalInfo) []*daemonpb.ExternalInfo {
	out := make([]*daemonpb.ExternalInfo, 0, len(infos))
	for _, i := range infos {
		e := &daemonpb.ExternalInfo{
			Path: i.Path, Url: i.URL, Resolved: i.Resolved, Pin: i.Pin(), Commit: i.Commit, Tag: i.Tag,
			Branch: i.Branch, Float: i.Float, SourceRoot: i.Root, Sparse: i.Sparse, Optional: i.Optional,
			CheckedOut: i.CheckedOut, Head: i.Head, State: i.State, Detail: i.Detail,
		}
		if st := i.Status; st != nil {
			e.Status = &daemonpb.ExternalFileStatus{
				Staged: st.Staged, Deleted: st.Deleted, Modified: st.Modified,
				Untracked: st.Untracked, Missing: st.Missing, Conflicts: st.Conflicts,
			}
		}
		out = append(out, e)
	}
	return out
}
