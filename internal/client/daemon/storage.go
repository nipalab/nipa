package daemon

import (
	"context"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/usecase"
)

// DiskUsage reports what the clone occupies locally under the shared slot:
// snapshot sizes summed in SQL and one pass over the object cache.
func (s *Server) DiskUsage(ctx context.Context, req *daemonpb.DiskUsageRequest) (*daemonpb.DiskUsageResponse, error) {
	var res *daemonpb.DiskUsageResponse
	err := s.repos.withRepo(ctx, req.GetRoot(), false, func(rp *repo) error {
		usage, err := rp.localRepo.DiskUsage()
		if err != nil {
			return err
		}
		// Pins and sparse prefixes are kept as server paths; the daemon
		// returns working-copy paths.
		wr := clientDomain.WorkingRootOf(rp.root)
		res = &daemonpb.DiskUsageResponse{
			WorkingFiles: usage.WorkingFiles,
			WorkingBytes: usage.WorkingBytes,
			CacheObjects: usage.CacheObjects,
			CacheBytes:   usage.CacheBytes,
			PinnedPaths:  displayPaths(wr, usage.Pins),
			Sparse:       append([]string{}, wr.SparseToDisk(rp.config().Sparse)...),
		}
		return nil
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return res, nil
}

// GC prunes the object cache like nipa gc. It queues for the exclusive slot,
// so it never overlaps an operation or the idle pruner, and a completed run
// cancels the pruner's pending request.
func (s *Server) GC(ctx context.Context, req *daemonpb.GCRequest) (*daemonpb.GCResponse, error) {
	var res usecase.PruneResult
	err := s.repos.withRepo(ctx, req.GetRoot(), true, func(rp *repo) error {
		var err error
		res, err = usecase.PruneCache(rp.localRepo)
		if err == nil && !res.Skipped {
			rp.pruner.settle()
		}
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.GCResponse{
		Objects:    int64(res.Objects),
		Bytes:      res.Bytes,
		Skipped:    res.Skipped,
		SkipReason: res.SkipReason,
	}, nil
}

// displayPaths maps server paths to working-copy paths (a path outside the
// working root shown with a leading slash); never nil.
func displayPaths(wr clientDomain.WorkingRoot, paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = wr.DiskOrServer(p)
	}
	return out
}
