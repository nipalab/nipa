package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/usecase"
)

func TestServer_RestoreLinesAndUndo(t *testing.T) {
	root := newTestCloneWithContent(t, "tracked.txt", "a\nb\nc\n")
	srv := startTestServer(t, Options{Runners: Runners{New: func(string) RepoOps {
		return RepoOps{Diff: usecase.NewDiff(nil, nil, localrepo.NewLocalRepo())}
	}}})
	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)
	writeWorkingFile(t, root, "tracked.txt", "A\nb\nC\n")
	content := func() string {
		data, err := os.ReadFile(filepath.Join(root, "tracked.txt"))
		require.NoError(t, err)
		return string(data)
	}

	// The hash and line numbers a viewer has are those of DiffFiles.
	stream, err := srv.client.DiffFiles(ctx, &daemonpb.DiffRequest{Root: root, Paths: []string{"tracked.txt"}})
	require.NoError(t, err)
	ev, err := stream.Recv()
	require.NoError(t, err)
	req := &daemonpb.RestoreLinesRequest{Root: root, Path: "tracked.txt", Hash: ev.GetFile().GetNew().GetHash(), OldLines: []int32{1}, NewLines: []int32{1}}
	require.NotEmpty(t, req.GetHash())

	res, err := srv.client.RestoreLines(ctx, req)
	require.NoError(t, err)
	require.Equal(t, "a\nb\nC\n", content())
	require.Equal(t, []string{"tracked.txt"}, res.GetStatus().GetModified())

	_, err = srv.client.RestoreLines(ctx, req)
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "the lines belong to the earlier content")

	_, err = srv.client.UndoRestoreLines(ctx, &daemonpb.UndoRestoreLinesRequest{Root: root, UndoId: "other"})
	require.Equal(t, codes.NotFound, status.Code(err))
	st, err := srv.client.UndoRestoreLines(ctx, &daemonpb.UndoRestoreLinesRequest{Root: root, UndoId: res.GetUndoId()})
	require.NoError(t, err)
	require.Equal(t, []string{"tracked.txt"}, st.GetModified())
	require.Equal(t, "A\nb\nC\n", content())
	_, err = srv.client.UndoRestoreLines(ctx, &daemonpb.UndoRestoreLinesRequest{Root: root, UndoId: res.GetUndoId()})
	require.Equal(t, codes.NotFound, status.Code(err), "an undo runs once")

	res, err = srv.client.RestoreLines(ctx, req)
	require.NoError(t, err)
	writeWorkingFile(t, root, "tracked.txt", "edited\n")
	_, err = srv.client.UndoRestoreLines(ctx, &daemonpb.UndoRestoreLinesRequest{Root: root, UndoId: res.GetUndoId()})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	require.Equal(t, "edited\n", content())
}

func TestRepo_LineUndoKeepsTheLast(t *testing.T) {
	rp := &repo{}
	first := rp.keepLineUndo(usecase.LineUndo{Path: "a"})
	second := rp.keepLineUndo(usecase.LineUndo{Path: "b"})
	_, err := rp.findLineUndo(first)
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	rp.dropLineUndo(first)
	undo, err := rp.findLineUndo(second)
	require.NoError(t, err)
	require.Equal(t, "b", undo.Path)
}

func TestServer_RestoreProperty(t *testing.T) {
	scene := func(speed string) string {
		return "[gd_resource type=\"Resource\" format=3]\n\n[resource]\nspeed = " + speed + "\n"
	}
	root := newTestCloneWithContent(t, "hero.tres", scene("5"))
	srv := startTestServer(t, Options{Runners: Runners{New: func(string) RepoOps {
		return RepoOps{Diff: usecase.NewDiff(nil, nil, localrepo.NewLocalRepo())}
	}}})
	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.WatchRepo(ctx, &daemonpb.WatchRepoRequest{Root: root})
	require.NoError(t, err)
	writeWorkingFile(t, root, "hero.tres", scene("50"))
	stream, err := srv.client.DiffFiles(ctx, &daemonpb.DiffRequest{Root: root, Paths: []string{"hero.tres"}})
	require.NoError(t, err)
	ev, err := stream.Recv()
	require.NoError(t, err)

	req := &daemonpb.RestorePropertyRequest{Root: root, Path: "hero.tres", Hash: ev.GetFile().GetNew().GetHash(), Object: "resource", Property: "speed"}
	res, err := srv.client.RestoreProperty(ctx, req)
	require.NoError(t, err)
	require.Empty(t, res.GetStatus().GetModified(), "it was the only change")
	_, err = srv.client.RestoreProperty(ctx, req)
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	st, err := srv.client.UndoRestoreLines(ctx, &daemonpb.UndoRestoreLinesRequest{Root: root, UndoId: res.GetUndoId()})
	require.NoError(t, err)
	require.Equal(t, []string{"hero.tres"}, st.GetModified())
}
