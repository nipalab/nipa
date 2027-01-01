package daemon

import (
	"context"
	"crypto/rand"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/usecase"
)

// lineUndo is the last RestoreLines of a clone. Only one is kept, so at most
// one file's previous content stays in memory per clone.
type lineUndo struct {
	id   string
	undo usecase.LineUndo
}

func (r *repo) keepLineUndo(undo usecase.LineUndo) string {
	r.lineUndoMu.Lock()
	defer r.lineUndoMu.Unlock()
	r.lineUndo = &lineUndo{id: rand.Text(), undo: undo}
	return r.lineUndo.id
}

func (r *repo) findLineUndo(id string) (usecase.LineUndo, error) {
	r.lineUndoMu.Lock()
	defer r.lineUndoMu.Unlock()
	if r.lineUndo == nil || r.lineUndo.id != id {
		return usecase.LineUndo{}, clientDomain.NewNotFoundError("this can no longer be undone")
	}
	return r.lineUndo.undo, nil
}

func (r *repo) dropLineUndo(id string) {
	r.lineUndoMu.Lock()
	defer r.lineUndoMu.Unlock()
	if r.lineUndo != nil && r.lineUndo.id == id {
		r.lineUndo = nil
	}
}

// RestoreLines discards the selected changed lines of one file and returns
// the refreshed status with an id to undo it. It takes the exclusive slot: two
// of them on one file must not read the same content.
func (s *Server) RestoreLines(ctx context.Context, req *daemonpb.RestoreLinesRequest) (*daemonpb.RestoreLinesResponse, error) {
	var resp *daemonpb.RestoreLinesResponse
	err := s.repos.withRepo(ctx, req.GetRoot(), true, func(rp *repo) error {
		defer rp.changes.publish(nil)
		defer rp.pruner.request()
		undo, err := rp.wc.RestoreLines(ctx, usecase.LineSelection{
			Path:     req.GetPath(),
			Hash:     req.GetHash(),
			OldLines: toInts(req.GetOldLines()),
			NewLines: toInts(req.GetNewLines()),
		})
		if err != nil {
			return err
		}
		id := rp.keepLineUndo(*undo)
		st, err := rp.wc.Status(ctx)
		if err != nil {
			return err
		}
		resp = &daemonpb.RestoreLinesResponse{Status: statusToPB(st), UndoId: id}
		return nil
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return resp, nil
}

// UndoRestoreLines takes back the last RestoreLines of a clone.
func (s *Server) UndoRestoreLines(ctx context.Context, req *daemonpb.UndoRestoreLinesRequest) (*daemonpb.StatusResponse, error) {
	var st *clientDomain.Status
	err := s.repos.withRepo(ctx, req.GetRoot(), true, func(rp *repo) error {
		defer rp.changes.publish(nil)
		undo, err := rp.findLineUndo(req.GetUndoId())
		if err != nil {
			return err
		}
		if err := rp.wc.UndoRestoreLines(ctx, undo); err != nil {
			return err
		}
		rp.dropLineUndo(req.GetUndoId())
		st, err = rp.wc.Status(ctx)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return statusToPB(st), nil
}

func toInts(lines []int32) []int {
	out := make([]int, len(lines))
	for i, n := range lines {
		out[i] = int(n)
	}
	return out
}
