package service

import (
	"context"

	"google.golang.org/grpc"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
)

// External is one nested working copy declared in the clone's
// .nipaexternals, as `nipa externals list` shows it (docs/EXTERNALS.md 4.4).
type External struct {
	Path string `json:"path"`
	URL  string `json:"url"`
	// Pin is the display form: "commit x", "tag v1", "branch main (floating)";
	// empty when the entry has none.
	Pin        string   `json:"pin"`
	Commit     string   `json:"commit,omitempty"`
	Tag        string   `json:"tag,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	Float      bool     `json:"float,omitempty"`
	SourceRoot string   `json:"sourceRoot,omitempty"`
	Sparse     []string `json:"sparse"`
	Optional   bool     `json:"optional,omitempty"`
	// CheckedOut is the nested copy's commit, empty when not checked out.
	CheckedOut string `json:"checkedOut,omitempty"`
	Head       string `json:"head,omitempty"`
	// State is ok, missing, moved, modified, not pinned, optional,
	// out of date, outside sparse, no access or error.
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

type ExternalsList struct {
	Externals []External `json:"externals"`
	Warnings  []string   `json:"warnings"`
}

// ExternalResult is what an externals operation did to one external.
type ExternalResult struct {
	Path    string `json:"path"`
	Action  string `json:"action"`
	Commit  string `json:"commit,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

// ExternalsOutcome lists every external an operation touched. Failed counts
// the results with an error and Error summarizes them; per-external failures
// never fail the operation itself.
type ExternalsOutcome struct {
	Results  []ExternalResult `json:"results"`
	Warnings []string         `json:"warnings"`
	Failed   int              `json:"failed"`
	Error    string           `json:"error,omitempty"`
}

// Externals lists the clone's externals with their pins and states. It reads
// local metadata only (no file status).
func (s *Service) Externals(ctx context.Context, root string) (ExternalsList, error) {
	out := ExternalsList{Externals: []External{}, Warnings: []string{}}
	client, err := s.client(ctx, root)
	if err != nil {
		return out, err
	}
	resp, err := client.ListExternals(ctx, &daemonpb.ListExternalsRequest{Root: root})
	if err != nil {
		s.dropIfDisconnected(err)
		return out, cleanError(err)
	}
	out.Externals = toExternals(resp.GetExternals())
	out.Warnings = append(out.Warnings, resp.GetWarnings()...)
	return out, nil
}

// SyncExternals brings the nested copies at paths (every entry when empty) to
// their pins. force overwrites local changes inside them. The outcome's
// Externals carries the per-external results.
func (s *Service) SyncExternals(ctx context.Context, root string, paths []string, force bool) (OpOutcome, error) {
	return s.runOp(ctx, root, "externals", func(c daemonpb.NipaDaemonClient) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
		return c.SyncExternals(ctx, &daemonpb.SyncExternalsRequest{Root: root, Paths: paths, Force: force})
	})
}

// PinExternals writes each nested copy's checked-out commit as its entry's pin
// and stages .nipaexternals.
func (s *Service) PinExternals(ctx context.Context, root string, paths []string) (ExternalsOutcome, error) {
	client, err := s.client(ctx, root)
	if err != nil {
		return emptyExternalsOutcome(), err
	}
	resp, err := client.PinExternals(ctx, &daemonpb.PinExternalsRequest{Root: root, Paths: paths})
	if err != nil {
		s.dropIfDisconnected(err)
		return emptyExternalsOutcome(), cleanError(err)
	}
	return *toExternalsOutcome(resp), nil
}

func emptyExternalsOutcome() ExternalsOutcome {
	return ExternalsOutcome{Results: []ExternalResult{}, Warnings: []string{}}
}

func toExternals(list []*daemonpb.ExternalInfo) []External {
	out := make([]External, 0, len(list))
	for _, e := range list {
		out = append(out, External{
			Path:       e.GetPath(),
			URL:        e.GetUrl(),
			Pin:        e.GetPin(),
			Commit:     e.GetCommit(),
			Tag:        e.GetTag(),
			Branch:     e.GetBranch(),
			Float:      e.GetFloat(),
			SourceRoot: e.GetSourceRoot(),
			Sparse:     append([]string{}, e.GetSparse()...),
			Optional:   e.GetOptional(),
			CheckedOut: e.GetCheckedOut(),
			Head:       e.GetHead(),
			State:      e.GetState(),
			Detail:     e.GetDetail(),
		})
	}
	return out
}

func toExternalResult(r *daemonpb.ExternalResult) ExternalResult {
	return ExternalResult{
		Path:    r.GetPath(),
		Action:  r.GetAction(),
		Commit:  r.GetCommit(),
		Detail:  r.GetDetail(),
		Error:   r.GetError(),
		Message: r.GetMessage(),
	}
}

// toExternalsOutcome maps an outcome; nil stays nil (the externals step did
// not run).
func toExternalsOutcome(o *daemonpb.ExternalsOutcome) *ExternalsOutcome {
	if o == nil {
		return nil
	}
	out := emptyExternalsOutcome()
	for _, r := range o.GetResults() {
		out.Results = append(out.Results, toExternalResult(r))
	}
	out.Warnings = append(out.Warnings, o.GetWarnings()...)
	out.Failed = int(o.GetFailed())
	out.Error = o.GetError()
	return &out
}
