package usecase

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/provenance"
)

// Paths the parent tracked before sub/ext was declared an external and
// sub/nested became a nested working copy.
const (
	trackedInExternal = "sub/ext/src/e.c"
	trackedInNested   = "sub/nested/lib/n.txt"
)

var trackedInsideBoundaries = []string{trackedInExternal, trackedInNested}

// trackedBoundaryTree is a working copy whose snapshot tracks files that now
// lie inside a declared external and inside a nested working copy. Every
// tracked file has a fingerprint that vouches for it. With identical, the
// files inside the boundaries still hold the tracked content (an add would
// drop them as unchanged); otherwise they hold the nested copies' own.
func trackedBoundaryTree(t *testing.T, identical bool) (string, *stubLocalRepo) {
	t.Helper()
	root := t.TempDir()
	tracked := map[string]string{
		externals.FileName: "sub/ext ../ext commit=4fz1k9q2ab\n",
		"keep.txt":         "keep",
		"sub/own.txt":      "parent file",
		trackedInExternal:  "old parent content",
		trackedInNested:    "old parent content too",
	}
	writeTree(t, root, tracked)
	writeTree(t, root, map[string]string{"sub/nested/.nipa/config": "{}"})
	if !identical {
		writeTree(t, root, map[string]string{
			trackedInExternal: "the external's own content",
			trackedInNested:   "the nested copy's own content",
		})
	}
	local := &stubLocalRepo{snapshot: &domain.Snapshot{}, statCache: map[string]domain.StatEntry{}}
	for _, p := range sortedKeys(tracked) {
		hash := contentHash(t, tracked[p])
		local.snapshot.Files = append(local.snapshot.Files, domain.SnapshotFile{Path: p, Hash: hash, Mode: 2})
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(p)))
		require.NoError(t, err)
		entry := statEntryFromInfo(info, contentHash(t, readTestFile(t, root, p)))
		local.statCache[p] = entry
	}
	return root, local
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return dedupeSorted(keys)
}

func readTestFile(t *testing.T, root, p string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	require.NoError(t, err)
	return string(data)
}

func TestBoundary_AddStagesTrackedPathsInsideAsDeletions(t *testing.T) {
	for _, identical := range []bool{true, false} {
		for _, target := range []string{"", ".", "sub", "./sub/"} {
			name := "differs/" + target
			if identical {
				name = "identical/" + target
			}
			t.Run(name, func(t *testing.T) {
				root, local := trackedBoundaryTree(t, identical)
				wc := newWorkingCopy(t, local, root)

				require.NoError(t, wc.Add(context.Background(), []string{target}))
				require.Equal(t, trackedInsideBoundaries, local.stageAdd, "only the paths inside the boundaries changed for the parent")

				st, err := wc.Status(context.Background())
				require.NoError(t, err)
				require.Equal(t, trackedInsideBoundaries, st.Deleted)
				require.Empty(t, st.Staged)
				require.Empty(t, st.Missing)
				require.Empty(t, st.Untracked)

				baseByPath := make(map[string]domain.SnapshotFile)
				for _, f := range local.snapshot.Files {
					baseByPath[f.Path] = f
				}
				toRead, removed, err := classifyStaged(root, local.staged, baseByPath)
				require.NoError(t, err, "a push removes tracked paths inside a boundary")
				require.Empty(t, toRead)
				require.Equal(t, trackedInsideBoundaries, removed)
			})
		}
	}
}

// The folders holding the tracked files inside the boundaries cannot be
// searched: any stat or read below the boundary would fail the add.
func TestBoundary_AddNeverLooksInsideBoundaries(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not apply to root")
	}
	root, local := trackedBoundaryTree(t, false)
	for _, dir := range []string{"sub/ext/src", "sub/nested/lib"} {
		abs := filepath.Join(root, filepath.FromSlash(dir))
		require.NoError(t, os.Chmod(abs, 0))
		t.Cleanup(func() { _ = os.Chmod(abs, 0o755) })
	}
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(trackedInNested)))
	require.ErrorIs(t, err, os.ErrPermission)
	f := provenance.New()
	require.NoError(t, f.Set(trackedInExternal, &provenance.Record{Tool: "Manual", ContentHash: provenance.HashBytes([]byte("x")), Source: provenance.SourceManual}))
	require.NoError(t, SaveProvenance(root, f))
	local.snapshot.Files = append(local.snapshot.Files, domain.SnapshotFile{Path: provenance.FileName})
	wc := newWorkingCopy(t, local, root)

	rep, err := wc.AddWithReport(context.Background(), []string{"sub"})
	require.NoError(t, err)
	require.Equal(t, ProvenanceReport{Deleted: 1}, rep, "the record of a path inside a boundary goes with its deletion")
	require.Nil(t, readProvenance(t, root).Get(trackedInExternal))
	require.Equal(t, append([]string{provenance.FileName}, trackedInsideBoundaries...), dedupeSorted(local.stageAdd))

	st, err := wc.Status(context.Background())
	require.NoError(t, err)
	require.Equal(t, trackedInsideBoundaries, st.Deleted)
}

// A new folder that only differs in case from the boundary's folder does
// not collide with it once every tracked file there is staged as deleted.
func TestBoundary_AddNameCheckCountsDeletionsInside(t *testing.T) {
	root, local := trackedBoundaryTree(t, true)
	writeTree(t, root, map[string]string{"sub/NESTED/new.txt": "new"})
	if _, err := os.Stat(filepath.Join(root, "sub", "nested", "lib")); err == nil {
		if _, err := os.Stat(filepath.Join(root, "sub", "NESTED", "lib")); err == nil {
			t.Skip("case-insensitive file system")
		}
	}
	wc := newWorkingCopy(t, local, root)

	require.NoError(t, wc.Add(context.Background(), []string{"sub"}))
	require.Equal(t, []string{"sub/NESTED/new.txt", trackedInExternal, trackedInNested}, local.stageAdd)
}

func TestBoundary_PushScanRefusesUntrackedStagedPathInside(t *testing.T) {
	root, local := trackedBoundaryTree(t, true)
	baseByPath := map[string]domain.SnapshotFile{}
	for _, f := range local.snapshot.Files {
		baseByPath[f.Path] = f
	}
	writeTree(t, root, map[string]string{"sub/nested/lib/new.txt": "new"})
	_, _, err := classifyStaged(root, []string{trackedInNested, "sub/nested/lib/new.txt"}, baseByPath)
	require.ErrorContains(t, err, `cannot push sub/nested/lib/new.txt: it is inside external "sub/nested"`)
}

// An untracked path staged before the boundary existed is listed from its row
// without a stat inside the boundary, and status warns that push refuses it.
func TestBoundary_StatusNeverStatsUntrackedStagedPathInside(t *testing.T) {
	root, local := trackedBoundaryTree(t, true)
	staged := []string{"sub/nested/lib/new.txt", "sub/ext/src/new.c"}
	writeTree(t, root, map[string]string{staged[0]: "new", staged[1]: "new"})
	local.staged = append([]string(nil), staged...)
	if os.Geteuid() != 0 {
		for _, dir := range []string{"sub/ext/src", "sub/nested/lib"} {
			abs := filepath.Join(root, filepath.FromSlash(dir))
			require.NoError(t, os.Chmod(abs, 0))
			t.Cleanup(func() { _ = os.Chmod(abs, 0o755) })
		}
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(staged[0])))
		require.ErrorIs(t, err, os.ErrPermission)
	}
	wc := newWorkingCopy(t, local, root)

	st, err := wc.Status(context.Background())
	require.NoError(t, err)
	require.ElementsMatch(t, staged, st.Staged)
	require.ElementsMatch(t, staged, st.Added)
	require.Empty(t, st.Deleted)
	require.Equal(t, []string{
		"2 staged paths are inside an external or nested working copy and cannot be pushed (sub/ext/src/new.c, sub/nested/lib/new.txt); unstage with: nipa remove <path>",
	}, st.Warnings)
}

func TestStagedInsideWarning(t *testing.T) {
	require.Empty(t, stagedInsideWarning(nil))
	require.Equal(t,
		"1 staged path is inside an external or nested working copy and cannot be pushed (ext/a); unstage with: nipa remove ext/a",
		stagedInsideWarning([]string{"ext/a"}))
	require.Equal(t,
		"5 staged paths are inside an external or nested working copy and cannot be pushed (ext/a, ext/b, ext/c and 2 more); unstage with: nipa remove <path>",
		stagedInsideWarning([]string{"ext/e", "ext/d", "ext/c", "ext/b", "ext/a"}))
}

// In a re-rooted clone the warning names the working-copy path that
// nipa remove takes, not the server path of the staged row.
func TestBoundary_StagedInsideWarningUsesWorkingCopyPaths(t *testing.T) {
	root := t.TempDir()
	wr, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	domain.SetWorkingRoot(root, wr)
	t.Cleanup(func() { domain.SetWorkingRoot(root, domain.WorkingRoot{}) })
	writeTree(t, root, map[string]string{"vendor/.nipa/config": "{}", "vendor/x.txt": "new"})
	local := &stubLocalRepo{snapshot: &domain.Snapshot{}, statCache: map[string]domain.StatEntry{}, staged: []string{"src/vendor/x.txt"}}

	st, err := newWorkingCopy(t, local, root).Status(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{
		"1 staged path is inside an external or nested working copy and cannot be pushed (vendor/x.txt); unstage with: nipa remove vendor/x.txt",
	}, st.Warnings)
}
