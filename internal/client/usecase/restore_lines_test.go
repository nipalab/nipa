package usecase

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

const (
	linesOld = "name: hero\nspeed: 5\nlives: 3\n"
	linesNew = "name: hero\nspeed: 50\nlives: 4\n"
)

// linesRepo is a clone with one tracked file, conf/a.txt, synced as old and
// holding cur on disk. It returns the hash the diff would report for cur.
func linesRepo(t *testing.T, old, cur, encoding string) (*WorkingCopy, *stubLocalRepo, string, string) {
	t.Helper()
	root := t.TempDir()
	writeRepoFile(t, root, "conf/a.txt", cur)
	snap, stored := snapshotFileWithContent(t, "conf/a.txt", old, encoding)
	local := &stubLocalRepo{
		snapshot:     &domain.Snapshot{Files: []domain.SnapshotFile{snap}},
		storedChunks: stored,
	}
	hash, err := hashWorkingPath(root, "conf/a.txt", encoding)
	require.NoError(t, err)
	return newWorkingCopy(t, local, root), local, root, hash.String()
}

func requireErrCode(t *testing.T, err error, code int) {
	t.Helper()
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, code, domErr.Code, domErr.Message)
}

func TestWorkingCopy_RestoreLines(t *testing.T) {
	for _, encoding := range []string{chunker.EncodingRaw, chunker.EncodingZstd} {
		t.Run(encoding, func(t *testing.T) {
			wc, _, root, hash := linesRepo(t, linesOld, linesNew, encoding)
			abs := filepath.Join(root, "conf/a.txt")
			require.NoError(t, os.Chmod(abs, 0o755))

			undo, err := wc.RestoreLines(context.Background(), LineSelection{Path: "conf/a.txt", Hash: hash, OldLines: []int{2}, NewLines: []int{2}})
			require.NoError(t, err)
			require.Equal(t, "name: hero\nspeed: 5\nlives: 4\n", string(readRepoFile(t, root, "conf/a.txt")))
			info, err := os.Stat(abs)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "the permissions stay")
			entries, err := os.ReadDir(filepath.Dir(abs))
			require.NoError(t, err)
			require.Len(t, entries, 1, "no temp file is left")

			require.NoError(t, wc.UndoRestoreLines(context.Background(), *undo))
			require.Equal(t, linesNew, string(readRepoFile(t, root, "conf/a.txt")))
		})
	}
}

func TestWorkingCopy_RestoreLines_RefusesAChangedFile(t *testing.T) {
	wc, _, root, hash := linesRepo(t, linesOld, linesNew, chunker.EncodingRaw)
	sel := LineSelection{Path: "conf/a.txt", Hash: hash, OldLines: []int{2}, NewLines: []int{2}}

	writeRepoFile(t, root, "conf/a.txt", "saved by an editor\n")
	_, err := wc.RestoreLines(context.Background(), sel)
	requireErrCode(t, err, 409)
	require.Equal(t, "saved by an editor\n", string(readRepoFile(t, root, "conf/a.txt")))

	writeRepoFile(t, root, "conf/a.txt", linesNew)
	undo, err := wc.RestoreLines(context.Background(), sel)
	require.NoError(t, err)
	writeRepoFile(t, root, "conf/a.txt", "saved again\n")
	requireErrCode(t, wc.UndoRestoreLines(context.Background(), *undo), 409)
	require.Equal(t, "saved again\n", string(readRepoFile(t, root, "conf/a.txt")))

	require.NoError(t, os.Remove(filepath.Join(root, "conf/a.txt")))
	_, err = wc.RestoreLines(context.Background(), sel)
	requireErrCode(t, err, 409)
}

// savingRepo saves the working file while the synced version is loaded.
type savingRepo struct {
	*stubLocalRepo
	save func()
}

func (r *savingRepo) OpenChunk(h serverDomain.Hash) (io.ReadCloser, error) {
	r.save()
	return r.stubLocalRepo.OpenChunk(h)
}

func TestWorkingCopy_RestoreLines_RefusesASaveMeanwhile(t *testing.T) {
	_, local, root, hash := linesRepo(t, linesOld, linesNew, chunker.EncodingRaw)
	wc := newWorkingCopy(t, &savingRepo{stubLocalRepo: local, save: func() { writeRepoFile(t, root, "conf/a.txt", "saved\n") }}, root)

	_, err := wc.RestoreLines(context.Background(), LineSelection{Path: "conf/a.txt", Hash: hash, OldLines: []int{2}, NewLines: []int{2}})
	requireErrCode(t, err, 409)
	require.Equal(t, "saved\n", string(readRepoFile(t, root, "conf/a.txt")))
}

func TestWorkingCopy_RestoreLines_Refusals(t *testing.T) {
	ctx := context.Background()
	wc, local, root, hash := linesRepo(t, linesOld, linesNew, chunker.EncodingRaw)
	sel := func(path string, lines ...int) LineSelection {
		return LineSelection{Path: path, Hash: hash, OldLines: lines, NewLines: lines}
	}

	for name, s := range map[string]LineSelection{
		"no lines":       sel("conf/a.txt"),
		"unchanged line": sel("conf/a.txt", 1),
		"no path":        sel("", 2),
		"outside":        sel("../a.txt", 2),
		"metadata":       sel(".nipa/config", 2),
		"folder":         sel("conf", 2),
	} {
		_, err := wc.RestoreLines(ctx, s)
		require.Error(t, err, name)
		requireErrCode(t, err, 400)
	}
	_, err := wc.RestoreLines(ctx, sel("conf/new.txt", 2))
	require.ErrorContains(t, err, "not tracked")

	local.staged = []string{"conf/a.txt"}
	_, err = wc.RestoreLines(ctx, sel("conf/a.txt", 2))
	require.ErrorContains(t, err, "staged changes")
	local.staged, local.stagedErr = nil, errors.New("db down")
	_, err = wc.RestoreLines(ctx, sel("conf/a.txt", 2))
	require.ErrorContains(t, err, "db down")
	local.stagedErr = nil

	local.storedChunks = nil
	_, err = wc.RestoreLines(ctx, sel("conf/a.txt", 2))
	require.ErrorContains(t, err, "load chunk")
	require.Equal(t, linesNew, string(readRepoFile(t, root, "conf/a.txt")))

	require.NoError(t, os.Remove(filepath.Join(root, "conf/a.txt")))
	require.NoError(t, os.Symlink("b.txt", filepath.Join(root, "conf/a.txt")))
	_, err = wc.RestoreLines(ctx, sel("conf/a.txt", 2))
	requireErrCode(t, err, 400)
}

func TestWorkingCopy_RestoreLines_BinaryAndLarge(t *testing.T) {
	ctx := context.Background()
	wc, _, _, hash := linesRepo(t, linesOld, "a\x00b\n", chunker.EncodingRaw)
	_, err := wc.RestoreLines(ctx, LineSelection{Path: "conf/a.txt", Hash: hash, OldLines: []int{1}})
	require.ErrorContains(t, err, "not a text file")

	many := strings.Repeat("x\n", 210_000)
	wc, _, _, hash = linesRepo(t, linesOld, many, chunker.EncodingRaw)
	_, err = wc.RestoreLines(ctx, LineSelection{Path: "conf/a.txt", Hash: hash, OldLines: []int{1}})
	require.ErrorContains(t, err, "too large")

	huge := strings.Repeat("x", 17<<20)
	wc, _, _, hash = linesRepo(t, linesOld, huge, chunker.EncodingRaw)
	_, err = wc.RestoreLines(ctx, LineSelection{Path: "conf/a.txt", Hash: hash, OldLines: []int{1}})
	require.ErrorContains(t, err, "too large")

	wc, _, _, hash = linesRepo(t, huge, linesNew, chunker.EncodingRaw)
	_, err = wc.RestoreLines(ctx, LineSelection{Path: "conf/a.txt", Hash: hash, OldLines: []int{1}})
	require.ErrorContains(t, err, "too large")
}

func TestWorkingCopy_RestoreProperty(t *testing.T) {
	ctx := context.Background()
	unity := func(body string) string {
		return "%YAML 1.1\n%TAG !u! tag:unity3d.com,2011:\n--- !u!114 &1\nMonoBehaviour:\n" + body
	}
	godot := func(body string) string { return "[gd_resource type=\"Resource\" format=3]\n\n[resource]\n" + body }
	for _, tc := range []struct{ path, object, key, old, cur, want string }{
		{"Main.prefab", "1", "speed", unity("  speed: 5\n  lives: 3\n"), unity("  speed: 50\n  lives: 4\n"), unity("  speed: 5\n  lives: 4\n")},
		{"main.tres", "resource", "speed", godot("speed = 5\nlives = 3\n"), godot("speed = 50\nlives = 4\n"), godot("speed = 5\nlives = 4\n")},
	} {
		root := t.TempDir()
		writeRepoFile(t, root, tc.path, tc.cur)
		snap, stored := snapshotFileWithContent(t, tc.path, tc.old, chunker.EncodingRaw)
		wc := newWorkingCopy(t, &stubLocalRepo{snapshot: &domain.Snapshot{Files: []domain.SnapshotFile{snap}}, storedChunks: stored}, root)
		hash, err := hashWorkingPath(root, tc.path, chunker.EncodingRaw)
		require.NoError(t, err)
		sel := PropertySelection{Path: tc.path, Hash: hash.String(), Object: tc.object, Property: "nope"}

		_, err = wc.RestoreProperty(ctx, sel)
		requireErrCode(t, err, 400)
		sel.Property = tc.key
		undo, err := wc.RestoreProperty(ctx, sel)
		require.NoError(t, err)
		require.Equal(t, tc.want, string(readRepoFile(t, root, tc.path)))
		_, err = wc.RestoreProperty(ctx, sel)
		requireErrCode(t, err, 409)
		require.NoError(t, wc.UndoRestoreLines(ctx, *undo))
		require.Equal(t, tc.cur, string(readRepoFile(t, root, tc.path)))
	}

	wc, _, _, hash := linesRepo(t, linesOld, linesNew, chunker.EncodingRaw)
	_, err := wc.RestoreProperty(ctx, PropertySelection{Path: "conf/a.txt", Hash: hash, Object: "1", Property: "speed"})
	requireErrCode(t, err, 400)
	require.NotContains(t, err.Error(), "preview:")
}
