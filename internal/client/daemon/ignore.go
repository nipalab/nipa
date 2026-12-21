package daemon

import (
	"context"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/ignore"
)

// IgnorePaths appends anchored ignore rules for the targets to the clone's
// shared .nipaignore, or to its local .nipa/ignore when local is set. It is
// the daemon form of the desktop app's add-to-ignore action: paths are
// relative to the working-copy folder and each target becomes /path or
// /dir/. It takes the exclusive slot because ignore files are rewritten with
// an unlocked read-modify-write, so concurrent calls must not lose a rule.
func (s *Server) IgnorePaths(ctx context.Context, req *daemonpb.IgnorePathsRequest) (*daemonpb.IgnorePathsResponse, error) {
	var resp *daemonpb.IgnorePathsResponse
	err := s.repos.withRepo(ctx, req.GetRoot(), true, func(rp *repo) error {
		patterns := make([]string, 0, len(req.GetTargets()))
		for _, target := range req.GetTargets() {
			rule, err := ignore.RuleFor(target.GetPath(), target.GetDir())
			if err != nil {
				return clientDomain.NewUserError(err.Error())
			}
			patterns = append(patterns, rule)
		}
		appendRules := ignore.AppendRules
		if req.GetLocal() {
			appendRules = ignore.AppendLocalRules
		}
		added, err := appendRules(rp.root, patterns)
		if err != nil {
			return err
		}
		if added > 0 {
			rp.changes.publish(nil)
		}
		resp = &daemonpb.IgnorePathsResponse{Added: int32(added), Rules: patterns}
		return nil
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return resp, nil
}
