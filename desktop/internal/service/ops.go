package service

import (
	"context"
	"errors"
	"io"

	"google.golang.org/grpc"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
)

const EventOpProgress = "op:progress"

// OpProgress reports a running push or update. Phase is "queued" while
// another operation holds the clone, then the daemon's phase names (push,
// update, upload, download), and "external" with External set each time an
// external is done (SyncExternals and the externals step of Update/Switch).
type OpProgress struct {
	Root         string `json:"root"`
	Op           string `json:"op"`
	Phase        string `json:"phase"`
	Ahead        int    `json:"ahead"`
	ObjectsDone  int64  `json:"objectsDone"`
	ObjectsTotal int64  `json:"objectsTotal"`
	BytesDone    int64  `json:"bytesDone"`
	BytesTotal   int64  `json:"bytesTotal"`
	// External is the external just finished while Phase is "external".
	External *ExternalResult `json:"external,omitempty"`
}

type OpOutcome struct {
	Branch     string             `json:"branch,omitempty"`
	CommitID   string             `json:"commitId,omitempty"`
	CommitHash string             `json:"commitHash,omitempty"`
	Revert     *RevertOutcome     `json:"revert,omitempty"`
	Merge      *MergeOutcome      `json:"merge,omitempty"`
	Shelf      *Shelf             `json:"shelf,omitempty"`
	ShelfApply *ShelfApplyOutcome `json:"shelfApply,omitempty"`
	// Externals is the externals step of Update/Switch/Clone or the result
	// of SyncExternals; unset when it did not run.
	Externals *ExternalsOutcome `json:"externals,omitempty"`
	// Skipped lists the files and folders (trailing slash) left out of the
	// working copy because this machine cannot store their names (Windows).
	Skipped []string `json:"skipped,omitempty"`
	// LineEndings warns about the files a push sent.
	LineEndings *LineEndingReport `json:"lineEndings,omitempty"`
}

// Push uploads the staged files and commits them with message. Cancelling the
// call stops the push.
func (s *Service) Push(ctx context.Context, root, message string) (OpOutcome, error) {
	return s.runOp(ctx, root, "push", func(c daemonpb.NipaDaemonClient) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
		return c.Push(ctx, &daemonpb.PushRequest{Root: root, Message: message})
	})
}

// Update gets the latest version of the branch into the working copy, then
// syncs the externals: externals is "" or default (the non-optional ones and
// those already checked out), all (optional ones too) or none.
func (s *Service) Update(ctx context.Context, root, externals string) (OpOutcome, error) {
	return s.runOp(ctx, root, "update", func(c daemonpb.NipaDaemonClient) (grpc.ServerStreamingClient[daemonpb.OpEvent], error) {
		return c.Update(ctx, &daemonpb.UpdateRequest{Root: root, Externals: externals})
	})
}

func (s *Service) runOp(ctx context.Context, root, op string, open func(daemonpb.NipaDaemonClient) (grpc.ServerStreamingClient[daemonpb.OpEvent], error)) (OpOutcome, error) {
	client, err := s.client(ctx, root)
	if err != nil {
		return OpOutcome{}, err
	}
	return s.streamOp(ctx, client, root, op, open)
}

func (s *Service) streamOp(ctx context.Context, client daemonpb.NipaDaemonClient, root, op string, open func(daemonpb.NipaDaemonClient) (grpc.ServerStreamingClient[daemonpb.OpEvent], error)) (OpOutcome, error) {
	stream, err := open(client)
	if err != nil {
		s.dropIfDisconnected(err)
		return OpOutcome{}, cleanError(err)
	}
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return OpOutcome{}, errors.New(op + " ended without a result")
		}
		if err != nil {
			if ctx.Err() != nil {
				return OpOutcome{}, ctx.Err()
			}
			s.dropIfDisconnected(err)
			return OpOutcome{}, cleanError(err)
		}
		progress := OpProgress{Root: root, Op: op}
		switch {
		case ev.GetQueued() != nil:
			progress.Phase = "queued"
			progress.Ahead = int(ev.GetQueued().GetAhead())
		case ev.GetStarted() != nil:
			progress.Phase = ev.GetStarted().GetPhase()
		case ev.GetProgress() != nil:
			p := ev.GetProgress()
			progress.Phase = p.GetPhase()
			progress.ObjectsDone, progress.ObjectsTotal = p.GetObjectsDone(), p.GetObjectsTotal()
			progress.BytesDone, progress.BytesTotal = p.GetBytesDone(), p.GetBytesTotal()
		case ev.GetExternal() != nil:
			progress.Phase = "external"
			r := toExternalResult(ev.GetExternal())
			progress.External = &r
		case ev.GetFailure() != nil:
			return OpOutcome{}, failureError(ev.GetFailure())
		default:
			out := toOutcome(ev.GetResult())
			out.Skipped = ev.GetResult().GetSkipped()
			return out, nil
		}
		s.emit(EventOpProgress, progress)
	}
}

func toOutcome(result *daemonpb.OpResult) OpOutcome {
	if push := result.GetPush(); push != nil {
		return OpOutcome{CommitID: push.GetCommitId(), CommitHash: push.GetCommitHash(), LineEndings: toLineEndings(push.GetLineEndings())}
	}
	if r := result.GetRevert(); r != nil {
		return OpOutcome{Revert: &RevertOutcome{Committed: r.GetCommitted(), NoChange: r.GetNoChange(), Skipped: r.GetSkipped(), Aborted: r.GetAborted(), Conflicts: append([]string{}, r.GetConflicts()...)}}
	}
	if m := result.GetMerge(); m != nil {
		return OpOutcome{Merge: &MergeOutcome{UpToDate: m.GetUpToDate(), FastForwarded: m.GetFastForwarded(), MergeCommitted: m.GetMergeCommitted(), Aborted: m.GetAborted(), Conflicts: append([]string{}, m.GetConflicts()...)}}
	}
	if sh := result.GetShelve(); sh != nil {
		shelf := toShelf(sh.GetShelf())
		return OpOutcome{Shelf: &shelf}
	}
	if a := result.GetShelveApply(); a != nil {
		return OpOutcome{ShelfApply: toShelfApply(a)}
	}
	if r := result.GetRestore(); r != nil {
		return OpOutcome{CommitID: r.GetCommitId()}
	}
	if e := result.GetExternals(); e != nil {
		return OpOutcome{Externals: toExternalsOutcome(e)}
	}
	sync := result.GetSync()
	return OpOutcome{Branch: sync.GetBranch(), CommitID: sync.GetCommitId(), Externals: toExternalsOutcome(sync.GetExternals())}
}
