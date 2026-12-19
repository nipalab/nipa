package usecase

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/merge"
)

// The commands that write tracked snapshot paths to disk never touch a file
// inside a parent boundary (a declared external or a nested working copy),
// even when the parent still tracks it from before the boundary existed.

const nestedConfig = "{}"

// lockBoundaryFolders makes the folders below the boundaries unreadable and
// unwritable for the rest of the test (restored on cleanup), so any stat,
// read, write or create inside them fails. It reports false when that cannot
// be enforced (running as root).
func lockBoundaryFolders(t *testing.T, root string, dirs ...string) bool {
	t.Helper()
	if os.Geteuid() == 0 {
		return false
	}
	for _, dir := range dirs {
		abs := filepath.Join(root, filepath.FromSlash(dir))
		require.NoError(t, os.Chmod(abs, 0))
		t.Cleanup(func() { _ = os.Chmod(abs, 0o755) })
	}
	return true
}

func unlockBoundaryFolders(t *testing.T, root string, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		require.NoError(t, os.Chmod(filepath.Join(root, filepath.FromSlash(dir)), 0o755))
	}
}

// restoreBoundaryFixture is a real working copy that tracks files inside the
// declared external sub/ext and the nested working copy sub/nested; with
// identical, the files there still hold the tracked content. Either way
// sub/nested/lib/gone.txt is tracked but missing from the nested copy, and
// two files outside the boundaries are edited.
func restoreBoundaryFixture(t *testing.T, identical bool) *shelfFixture {
	t.Helper()
	fx := newShelfFixture(t, map[string]string{
		externals.FileName:        "sub/ext ../ext commit=4fz1k9q2ab\n",
		"keep.txt":                "keep\n",
		"sub/own.txt":             "parent file\n",
		trackedInExternal:         "old parent content\n",
		trackedInNested:           "old parent content too\n",
		"sub/nested/lib/gone.txt": "gone\n",
	})
	writeRepoFile(t, fx.root, "sub/nested/.nipa/config", nestedConfig)
	require.NoError(t, os.Remove(filepath.Join(fx.root, "sub", "nested", "lib", "gone.txt")))
	if !identical {
		writeRepoFile(t, fx.root, trackedInExternal, "the external's own content\n")
		writeRepoFile(t, fx.root, trackedInNested, "the nested copy's own content\n")
	}
	writeRepoFile(t, fx.root, "keep.txt", "edited\n")
	writeRepoFile(t, fx.root, "sub/own.txt", "edited too\n")
	return fx
}

func requireBoundaryFilesUntouched(t *testing.T, fx *shelfFixture, identical bool) {
	t.Helper()
	ext, nested := "the external's own content\n", "the nested copy's own content\n"
	if identical {
		ext, nested = "old parent content\n", "old parent content too\n"
	}
	require.Equal(t, ext, fx.read(t, trackedInExternal))
	require.Equal(t, nested, fx.read(t, trackedInNested))
	require.NoFileExists(t, filepath.Join(fx.root, "sub", "nested", "lib", "gone.txt"))
	require.Equal(t, nestedConfig, fx.read(t, "sub/nested/.nipa/config"))
}

func TestBoundary_RestoreFolderSkipsTrackedPathsInside(t *testing.T) {
	for _, identical := range []bool{true, false} {
		for _, target := range []string{".", "sub", "./sub/"} {
			name := "differs/" + target
			if identical {
				name = "identical/" + target
			}
			t.Run(name, func(t *testing.T) {
				fx := restoreBoundaryFixture(t, identical)
				locked := lockBoundaryFolders(t, fx.root, "sub/ext/src", "sub/nested/lib")

				require.NoError(t, fx.wc.Restore(context.Background(), []string{target}))

				if locked {
					unlockBoundaryFolders(t, fx.root, "sub/ext/src", "sub/nested/lib")
				}
				if target == "." {
					require.Equal(t, "keep\n", fx.read(t, "keep.txt"))
				}
				require.Equal(t, "parent file\n", fx.read(t, "sub/own.txt"))
				requireBoundaryFilesUntouched(t, fx, identical)
				stats, err := fx.lr.LoadStatCache()
				require.NoError(t, err)
				for _, p := range []string{trackedInExternal, trackedInNested, "sub/nested/lib/gone.txt"} {
					require.NotContains(t, stats, p, "no fingerprint claims the parent wrote %s", p)
				}
			})
		}
	}
}

// The tracked paths inside a boundary staged as deletions (by a folder add)
// do not block a restore of the folder holding them.
func TestBoundary_RestoreIgnoresStagedDeletionsInside(t *testing.T) {
	ctx := context.Background()
	fx := restoreBoundaryFixture(t, false)
	require.NoError(t, fx.wc.Restore(ctx, []string{"sub/own.txt"}))
	require.NoError(t, fx.wc.Add(ctx, []string{"sub"}))
	staged, err := fx.lr.ListStaged()
	require.NoError(t, err)
	require.ElementsMatch(t, []string{trackedInExternal, trackedInNested, "sub/nested/lib/gone.txt"}, staged)
	writeRepoFile(t, fx.root, "sub/own.txt", "edited again\n")

	require.NoError(t, fx.wc.Restore(ctx, []string{"."}))
	require.Equal(t, "parent file\n", fx.read(t, "sub/own.txt"))
	require.Equal(t, "keep\n", fx.read(t, "keep.txt"))
	requireBoundaryFilesUntouched(t, fx, false)
}

func TestBoundary_RestoreStillRefusesTargetsInside(t *testing.T) {
	fx := restoreBoundaryFixture(t, false)
	err := fx.wc.Restore(context.Background(), []string{trackedInNested})
	require.ErrorContains(t, err, `inside external "sub/nested"`)
	requireBoundaryFilesUntouched(t, fx, false)
}

func TestBoundary_ShelveLeavesTrackedPathsInsideAlone(t *testing.T) {
	ctx := context.Background()
	fx := restoreBoundaryFixture(t, false)
	before := fx.status(t)
	require.Equal(t, []string{"sub/ext/src/e.c", "sub/nested/lib/gone.txt", "sub/nested/lib/n.txt"}, before.Missing, "status lists them missing: the walk never enters a boundary")

	_, err := fx.sh.Create(ctx, ShelveOptions{Paths: []string{"sub/nested"}})
	require.ErrorContains(t, err, "has no changes to shelve")

	locked := lockBoundaryFolders(t, fx.root, "sub/ext/src", "sub/nested/lib")
	shelf, err := fx.sh.Create(ctx, ShelveOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"keep.txt", "sub/own.txt"}, entryPaths(shelf))
	if locked {
		unlockBoundaryFolders(t, fx.root, "sub/ext/src", "sub/nested/lib")
	}
	require.Equal(t, "keep\n", fx.read(t, "keep.txt"))
	requireBoundaryFilesUntouched(t, fx, false)

	res, err := fx.sh.Apply(ctx, shelf.ID, false)
	require.NoError(t, err, "a shelf without the paths inside applies although status still lists them")
	require.Empty(t, res.Conflicts)
	require.Equal(t, "edited\n", fx.read(t, "keep.txt"))
	requireBoundaryFilesUntouched(t, fx, false)

	// Restoring through the shelf code (abort, clear) skips them as well.
	snap, err := fx.lr.Snapshot()
	require.NoError(t, err)
	tracked := map[string]clientDomain.SnapshotFile{}
	for _, f := range snap.Files {
		tracked[f.Path] = f
	}
	require.NoError(t, fx.wc.restoreSnapshot(ctx, []string{"keep.txt", trackedInExternal, trackedInNested, "sub/nested/lib/gone.txt"}, tracked))
	require.Equal(t, "keep\n", fx.read(t, "keep.txt"))
	requireBoundaryFilesUntouched(t, fx, false)
}

func TestBoundary_RevisionRestoreRefusesPathInside(t *testing.T) {
	fx := newRevisionFixture(t,
		map[string]string{"a.txt": "a\n", "sub/nested/n.txt": "current\n"},
		map[string]string{"a.txt": "old a\n", "sub/nested/n.txt": "old\n"})
	writeRepoFile(t, fx.root, "sub/nested/.nipa/config", nestedConfig)
	writeRepoFile(t, fx.root, "sub/nested/n.txt", "nested\n")

	require.ErrorContains(t, fx.run(t, "sub/nested/n.txt", fx.commit), `inside external "sub/nested"`)
	require.Equal(t, "nested\n", fx.read(t, "sub/nested/n.txt"))
}

func TestBoundary_ResolveRefusesConflictInside(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"sub/nested/.nipa/config": nestedConfig, "sub/nested/n.txt": "nested\n"})
	local := &stubLocalRepo{mergeState: &clientDomain.MergeState{
		SourceBranch: "feature",
		Conflicts:    []string{"sub/nested/n.txt"},
	}}
	c := newConflicts(t, local, root)

	for _, res := range []Resolution{{Delete: true}, {}} {
		err := c.Resolve(context.Background(), "sub/nested/n.txt", res)
		require.ErrorContains(t, err, `inside external "sub/nested"`)
	}
	require.Equal(t, "nested\n", readTestFile(t, root, "sub/nested/n.txt"))
	require.Empty(t, local.mergeState.Resolved)
}

// threeWayBoundaryFixture is a working copy tracking keep.txt and three files
// inside the nested working copy sub/nested, which holds its own content.
func threeWayBoundaryFixture(t *testing.T) (*shelfFixture, map[string]clientDomain.SnapshotFile) {
	t.Helper()
	fx := newShelfFixture(t, map[string]string{
		"keep.txt":                "keep\n",
		"sub/nested/lib/n.txt":    "ours n\n",
		"sub/nested/lib/c.txt":    "ours c\n",
		"sub/nested/lib/gone.txt": "gone\n",
		"sub/nested/aa.txt":       "ours aa\n",
	})
	writeTree(t, fx.root, map[string]string{
		"sub/nested/.nipa/config": nestedConfig,
		"sub/nested/aa.txt":       "nested aa\n",
		"sub/nested/lib/n.txt":    "nested n\n",
		"sub/nested/lib/c.txt":    "nested c\n",
		"sub/nested/lib/gone.txt": "nested gone\n",
	})
	snap, err := fx.lr.Snapshot()
	require.NoError(t, err)
	byPath := map[string]clientDomain.SnapshotFile{}
	for _, f := range snap.Files {
		byPath[f.Path] = f
	}
	return fx, byPath
}

// A merge (revert, shelf apply) keeps ours on a path inside a boundary:
// theirs' modification, addition and conflicting edit there are not taken,
// written or staged; a clean deletion is staged without touching the disk.
func TestBoundary_ThreeWayKeepsOursInside(t *testing.T) {
	ours := map[string]string{
		"sub/nested/aa.txt":       "ours aa\n",
		"keep.txt":                "keep\n",
		"sub/nested/lib/n.txt":    "ours n\n",
		"sub/nested/lib/c.txt":    "ours c\n",
		"sub/nested/lib/gone.txt": "gone\n",
	}
	base := map[string]string{
		"keep.txt":                "keep\n",
		"sub/nested/lib/n.txt":    "ours n\n",
		"sub/nested/lib/c.txt":    "older c\n",
		"sub/nested/lib/gone.txt": "gone\n",
	}
	theirs := map[string]string{
		"keep.txt":             "theirs keep\n",
		"sub/nested/lib/n.txt": "theirs n\n",
		"sub/nested/lib/c.txt": "theirs c\n",
		"sub/nested/new.txt":   "theirs new\n",
		"sub/nested/aa.txt":    "theirs aa\n",
	}
	for _, write := range []bool{false, true} {
		name := "dry-run"
		if write {
			name = "write"
		}
		t.Run(name, func(t *testing.T) {
			fx, byPath := threeWayBoundaryFixture(t)
			o := threeWaySide(t, fx.lr, ours)
			res := merge.ThreeWay(threeWaySide(t, fx.lr, base), o, threeWaySide(t, fx.lr, theirs))
			require.Equal(t, merge.TextMerge, res.Entries["sub/nested/lib/c.txt"].Decision)
			require.Len(t, res.Conflicts, 1, "aa.txt is an add/add conflict without the boundary rule")
			locked := write && lockBoundaryFolders(t, fx.root, "sub/nested/lib")

			out, err := applyThreeWay(context.Background(), noDownload{}, fx.lr, fx.root, o, byPath, res, clientDomain.ChunkScope{}, write)
			require.NoError(t, err)
			if locked {
				unlockBoundaryFolders(t, fx.root, "sub/nested/lib")
			}

			require.Empty(t, out.Conflicted)
			require.Equal(t, []string{"sub/nested/lib/gone.txt"}, out.Deleted)
			require.ElementsMatch(t, []string{"keep.txt", "sub/nested/lib/gone.txt"}, out.Staged)
			require.Equal(t, o["sub/nested/lib/n.txt"], out.Files["sub/nested/lib/n.txt"])
			require.Equal(t, o["sub/nested/lib/c.txt"], out.Files["sub/nested/lib/c.txt"])
			require.NotContains(t, out.Files, "sub/nested/new.txt")
			require.NotContains(t, out.Files, "sub/nested/lib/gone.txt")

			wantKeep := "keep\n"
			if write {
				wantKeep = "theirs keep\n"
				staged, err := fx.lr.ListStaged()
				require.NoError(t, err)
				require.ElementsMatch(t, []string{"keep.txt", "sub/nested/lib/gone.txt"}, staged)
				st := fx.status(t)
				require.Equal(t, []string{"sub/nested/lib/gone.txt"}, st.Deleted)
			}
			require.Equal(t, wantKeep, fx.read(t, "keep.txt"))
			require.Equal(t, "nested n\n", fx.read(t, "sub/nested/lib/n.txt"))
			require.Equal(t, "nested c\n", fx.read(t, "sub/nested/lib/c.txt"))
			require.Equal(t, "nested aa\n", fx.read(t, "sub/nested/aa.txt"))
			require.Equal(t, "nested gone\n", fx.read(t, "sub/nested/lib/gone.txt"))
			require.NoFileExists(t, filepath.Join(fx.root, "sub", "nested", "new.txt"))
			stats, err := fx.lr.LoadStatCache()
			require.NoError(t, err)
			require.NotContains(t, stats, "sub/nested/lib/n.txt")
		})
	}
}

func TestWithoutBoundaryEntries_KeepsResultWithoutBoundaries(t *testing.T) {
	res := &merge.Result{Entries: map[string]merge.Entry{"a.txt": {Decision: merge.KeepTheirs}}}
	require.Same(t, res, withoutBoundaryEntries(res, newBoundaryFilter(t.TempDir())))
}

func TestBoundaryFilter_Outside(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"n/.nipa/config": nestedConfig})
	paths := []string{"a", "b/c"}
	require.Equal(t, paths, outsideBoundaries(root, paths), "nothing covered: the same slice")
	require.Empty(t, outsideBoundaries(root, nil))
	require.Equal(t, []string{"a", "b/c"}, outsideBoundaries(root, []string{"n/x", "a", "n/y/z", "b/c"}))
	require.Equal(t, []string{"a"}, outsideBoundaries(root, []string{"a", "n"}))
}

// Files the parent tracks inside vendor/engine, which becomes a nested
// working copy (or a declared external) after the clone.
var boundaryUpdateBase = map[string]string{
	"keep.txt":              "keep\n",
	"vendor/own.txt":        "own\n",
	"vendor/engine/same.c":  "same\n",
	"vendor/engine/src/a.c": "parent a\n",
	"vendor/engine/src/b.c": "parent b\n",
}

// The next commit modifies a.c, deletes b.c and adds new.c inside the
// boundary (another clone pushed them), and changes files outside it.
var boundaryUpdateNext = map[string]string{
	"keep.txt":              "keep 2\n",
	"vendor/own.txt":        "own\n",
	"vendor/new.txt":        "outside new\n",
	"vendor/engine/same.c":  "same\n",
	"vendor/engine/src/a.c": "parent a2\n",
	"vendor/engine/new.c":   "new\n",
}

const declaredEngine = "vendor/engine ../engine commit=4fz1k9q2ab\n"

func TestBoundary_UpdateNeverWritesOrDeletesInside(t *testing.T) {
	for _, kind := range []string{"nested", "declared"} {
		for _, full := range []bool{false, true} {
			for _, force := range []bool{false, true} {
				name := kind + "/delta"
				if full {
					name = kind + "/full"
				}
				if force {
					name += "/force"
				}
				t.Run(name, func(t *testing.T) {
					server := newDeltaServer(t)
					server.decline = full
					baseFiles, nextFiles := boundaryUpdateBase, boundaryUpdateNext
					if kind == "declared" {
						baseFiles = withFile(baseFiles, externals.FileName, declaredEngine)
						nextFiles = withFile(nextFiles, externals.FileName, declaredEngine)
					}
					base := server.commit(baseFiles)
					server.head("main", base)
					c := newBoundaryClone(t, server)

					// The boundary appears after the clone and holds its own
					// files: a.c and b.c differ, same.c is not there.
					inside := map[string]string{
						"vendor/engine/src/a.c": "engine a\n",
						"vendor/engine/src/b.c": "engine b\n",
					}
					if kind == "nested" {
						inside["vendor/engine/.nipa/config"] = nestedConfig
					}
					if kind == "declared" {
						// The cloned commit declares the external: the clone
						// wrote nothing inside it.
						require.NoFileExists(t, c.path("vendor/engine/same.c"))
						require.NoFileExists(t, c.path("vendor/engine/src/a.c"))
					}
					writeTree(t, c.root, inside)
					if kind == "nested" {
						require.NoError(t, os.Remove(c.path("vendor/engine/same.c")))
					}

					next := server.commit(nextFiles)
					server.head("main", next)
					locked := lockBoundaryFolders(t, c.root, "vendor/engine/src")
					require.NoError(t, c.update(force).Run(context.Background(), c.root))
					if locked {
						unlockBoundaryFolders(t, c.root, "vendor/engine/src")
					}
					if !full {
						require.True(t, server.calls[len(server.calls)-1].delta, "the update used the delta")
					}

					want := map[string]string{
						"keep.txt":       "keep 2\n",
						"vendor/own.txt": "own\n",
						"vendor/new.txt": "outside new\n",
					}
					for p, content := range inside {
						want[p] = content
					}
					if kind == "declared" {
						want[externals.FileName] = declaredEngine
					}
					require.Equal(t, want, c.working())

					// The stored tree is the commit's: the rows inside the
					// boundary follow it (b.c leaves, a.c and new.c are the
					// commit's), but no fingerprint vouches for them.
					snap, err := c.lr.Snapshot()
					require.NoError(t, err)
					rows := map[string]clientDomain.SnapshotFile{}
					for _, f := range snap.Files {
						rows[f.Path] = f
					}
					require.Len(t, rows, len(nextFiles))
					require.NotContains(t, rows, "vendor/engine/src/b.c")
					stats, err := c.lr.LoadStatCache()
					require.NoError(t, err)
					require.NotContains(t, stats, "vendor/engine/new.c")
					require.NotContains(t, stats, "vendor/engine/src/b.c")
					if entry, ok := stats["vendor/engine/src/a.c"]; ok {
						require.NotEqual(t, rows["vendor/engine/src/a.c"].Hash, entry.Hash, "no fingerprint claims the parent wrote a.c")
					}

					// Status lists the tracked paths inside as missing, as for
					// any path tracked from before the boundary existed, and
					// nothing else changed.
					wc, err := NewWorkingCopy(c.lr, c.root)
					require.NoError(t, err)
					st, err := wc.Status(context.Background())
					require.NoError(t, err)
					require.Equal(t, []string{"vendor/engine/new.c", "vendor/engine/same.c", "vendor/engine/src/a.c"}, st.Missing)
					require.Empty(t, st.Modified)
					require.Empty(t, st.Untracked)
					require.Empty(t, st.Staged)

					// Another update has nothing to do inside either.
					require.NoError(t, c.update(force).Run(context.Background(), c.root))
					require.Equal(t, want, c.working())
				})
			}
		}
	}
}

// An update that deletes the tracked paths inside the boundary (the commit
// the parent's `nipa add` + push produces) leaves the nested copy's files on
// a second clone, and status is clean afterwards.
func TestBoundary_UpdateTakesTheParentsDeletionWithoutTouchingTheNestedCopy(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "delta", true: "full"}[full], func(t *testing.T) {
			server := newDeltaServer(t)
			server.decline = full
			base := server.commit(boundaryUpdateBase)
			server.head("main", base)
			c := newBoundaryClone(t, server)
			inside := map[string]string{
				"vendor/engine/.nipa/config": nestedConfig,
				"vendor/engine/same.c":       "same\n",
				"vendor/engine/src/a.c":      "parent a\n",
				"vendor/engine/src/b.c":      "engine b\n",
			}
			writeTree(t, c.root, inside)

			server.head("main", server.commit(map[string]string{"keep.txt": "keep\n", "vendor/own.txt": "own\n"}))
			require.NoError(t, c.update(false).Run(context.Background(), c.root))

			want := map[string]string{"keep.txt": "keep\n", "vendor/own.txt": "own\n"}
			for p, content := range inside {
				want[p] = content
			}
			require.Equal(t, want, c.working(), "unchanged files inside are kept too")
			wc, err := NewWorkingCopy(c.lr, c.root)
			require.NoError(t, err)
			st, err := wc.Status(context.Background())
			require.NoError(t, err)
			require.Empty(t, st.Missing)
			require.Empty(t, st.Modified)
			require.Empty(t, st.Untracked)
		})
	}
}

func newBoundaryClone(t *testing.T, server *deltaServer) *deltaClone {
	t.Helper()
	c := &deltaClone{t: t, root: t.TempDir(), lr: localrepo.NewLocalRepo(), server: server}
	t.Cleanup(func() { _ = c.lr.Close() })
	require.NoError(t, c.lr.Init(c.root))
	require.NoError(t, c.lr.SaveConfig(clientDomain.Config{Url: deltaURL, Branch: "main"}))
	require.NoError(t, c.update(false).Run(context.Background(), c.root))
	server.calls = nil
	return c
}

func withFile(files map[string]string, p, content string) map[string]string {
	out := make(map[string]string, len(files)+1)
	for k, v := range files {
		out[k] = v
	}
	out[p] = content
	return out
}

func TestSyncPlan_DropBoundariesRebuildsTheDownloads(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"n/.nipa/config": nestedConfig})
	plan := newSyncPlan(nil, syncOptions{keepLocalChanges: true}, nil)
	inText := materializedFile{Path: "n/a.txt", ChunkHashes: []serverDomain.Hash{{1}}}
	outText := materializedFile{Path: "a.txt", ChunkHashes: []serverDomain.Hash{{2}}}
	inRaw := materializedFile{Path: "n/b.bin", Encoding: chunker.EncodingRaw, SizeBytes: 1, ChunkSizes: []int64{1}, ChunkHashes: []serverDomain.Hash{{3}}}
	outRaw := materializedFile{Path: "b.bin", Encoding: chunker.EncodingRaw, SizeBytes: 1, ChunkSizes: []int64{1}, ChunkHashes: []serverDomain.Hash{{4}}}
	for _, f := range []materializedFile{inText, outText, inRaw, outRaw} {
		plan.write(f, clientDomain.SnapshotFile{}, false)
	}
	plan.removals = []clientDomain.SnapshotFile{{Path: "n/gone.txt"}, {Path: "gone.txt"}}
	require.Len(t, plan.directJobs, 2, "the raw files go straight into their working files")

	plan.dropBoundaries(root)

	require.Equal(t, []materializedFile{outText, outRaw}, plan.jobFiles)
	require.Equal(t, []materializeJob{{file: outText}}, plan.jobs)
	require.Equal(t, []materializeJob{{file: outRaw}}, plan.directJobs)
	require.Len(t, plan.replaced, 2)
	require.Equal(t, []serverDomain.Hash{{2}, {4}}, plan.want)
	require.Equal(t, map[serverDomain.Hash]struct{}{{2}: {}}, plan.cached)
	require.Equal(t, []clientDomain.SnapshotFile{{Path: "gone.txt"}}, plan.removals)

	empty := newSyncPlan(nil, syncOptions{}, nil)
	empty.dropBoundaries(root)
	require.Nil(t, empty.bounds, "an empty plan loads no boundary")
}

func TestWithoutBoundaryEntries_KeepsConflictsOutside(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"n/.nipa/config": nestedConfig})
	res := &merge.Result{
		Entries: map[string]merge.Entry{
			"a.txt":   {Decision: merge.AddAddConflict},
			"n/b.txt": {Decision: merge.AddAddConflict},
		},
		Deleted:   []string{"n/gone.txt"},
		Conflicts: []merge.Conflict{{Path: "a.txt"}, {Path: "n/b.txt"}},
	}
	out := withoutBoundaryEntries(res, newBoundaryFilter(root))
	require.Equal(t, map[string]merge.Entry{"a.txt": {Decision: merge.AddAddConflict}}, out.Entries)
	require.Equal(t, []merge.Conflict{{Path: "a.txt"}}, out.Conflicts)
	require.Equal(t, []string{"n/gone.txt"}, out.Deleted, "a deletion is staged, not dropped")
	require.Len(t, res.Entries, 2, "the input is not changed")
}
