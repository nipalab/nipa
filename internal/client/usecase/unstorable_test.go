package usecase

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/merge"
	"github.com/nipalab/nipa/internal/snow"
)

// onWindows applies the Windows rule for names on every system.
func onWindows(t *testing.T) {
	t.Helper()
	before := unstorableName
	unstorableName = windowsUnstorable
	t.Cleanup(func() { unstorableName = before })
}

// skipProgress records what a sync says it skipped.
type skipProgress struct {
	stubProgress
	skipped []string
}

func (p *skipProgress) Skipped(_ string, paths []string) { p.skipped = append(p.skipped, paths...) }

func TestUnstorableName(t *testing.T) {
	require.Equal(t, runtime.GOOS == "windows", unstorableName("aux.txt"))
	onWindows(t)
	for _, name := range []string{"aux.txt", "a:b", "trailing."} {
		require.True(t, unstorableName(name), name)
	}
	// Unsafe on every system: refused, never skipped.
	for _, name := range []string{"ok.txt", "..", "", ".nipa.", `a\b:`} {
		require.False(t, unstorableName(name), name)
	}
	require.True(t, unstorablePath("a/aux.d/b.txt"))
	require.False(t, unstorablePath("a/b.txt"))
}

// Every step moves a clone to a commit holding names Windows cannot store:
// they are left out and reported, status stays clean, and the stored root hash
// is the commit's, with the delta sync and with the full one.
func TestUpdate_SkipsUnstorableNames(t *testing.T) {
	const good, skipped = "good\n", "skipped\n"
	steps := []struct {
		name           string
		files, working map[string]string
		skipped        []string
	}{
		{"a sibling changes",
			map[string]string{"aux.txt": skipped, "art/con.d/x.txt": skipped, "art/ok.txt": "new\n", "deep/a/b.txt": good},
			map[string]string{"art/ok.txt": "new\n", "deep/a/b.txt": good},
			[]string{"aux.txt", "art/con.d/"}},
		{"a skipped file changes",
			map[string]string{"aux.txt": "changed\n", "art/con.d/x.txt": skipped, "art/ok.txt": "new\n", "deep/a/b.txt": good},
			map[string]string{"art/ok.txt": "new\n", "deep/a/b.txt": good},
			[]string{"aux.txt", "art/con.d/"}},
		{"one is added and one deleted",
			map[string]string{"aux.txt": "changed\n", "art/ok.txt": "new\n", "deep/a/b.txt": good, "deep/a/q?.txt": skipped},
			map[string]string{"art/ok.txt": "new\n", "deep/a/b.txt": good},
			[]string{"aux.txt", "deep/a/q?.txt"}},
		{"one is renamed to a good name",
			map[string]string{"aux1.txt": "changed\n", "art/ok.txt": "new\n", "deep/a/b.txt": good, "deep/a/q?.txt": skipped},
			map[string]string{"aux1.txt": "changed\n", "art/ok.txt": "new\n", "deep/a/b.txt": good},
			[]string{"deep/a/q?.txt"}},
		{"none is left",
			map[string]string{"art/ok.txt": "new\n"},
			map[string]string{"art/ok.txt": "new\n"},
			nil},
	}
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "delta", true: "full"}[full], func(t *testing.T) {
			onWindows(t)
			server := newDeltaServer(t)
			c, _ := newSwapClone(t, server, map[string]string{"aux.txt": skipped, "art/con.d/x.txt": skipped, "art/ok.txt": good, "deep/a/b.txt": good})
			require.Equal(t, map[string]string{"art/ok.txt": good, "deep/a/b.txt": good}, c.working())
			for _, step := range steps {
				if full {
					require.NoError(t, c.lr.ClearSyncedTree())
				}
				target := server.commit(step.files)
				server.head("main", target)
				progress := &skipProgress{}
				require.NoError(t, c.update(false).Run(context.Background(), c.root, progress), step.name)
				require.Equal(t, step.working, c.working(), step.name)
				// A delta away from the skipped names has nothing to report.
				if full || len(progress.skipped) > 0 {
					require.ElementsMatch(t, step.skipped, progress.skipped, step.name)
				}

				snapshot, err := c.lr.Snapshot()
				require.NoError(t, err)
				require.Len(t, snapshot.Files, len(step.working), step.name)
				require.Equal(t, server.manifest(target, nil).Hash.String(), snapshot.TreeHash, step.name)
				status, err := c.wc().Status(context.Background())
				require.NoError(t, err)
				require.Empty(t, append(append(status.Missing, status.Deleted...), status.Modified...), step.name)
			}
		})
	}
}

// A delta that touches only folders without a skipped name still applies.
func TestUpdate_DeltaBesideAnUnstorableName(t *testing.T) {
	onWindows(t)
	recorder := recordSpans(t)
	server := newDeltaServer(t)
	c, _ := newSwapClone(t, server, map[string]string{"art/x/aux.txt": "s\n", "src/a.txt": "a\n"})
	server.head("main", server.commit(map[string]string{"art/x/aux.txt": "s\n", "src/a.txt": "b\n"}))
	require.NoError(t, c.update(false).Run(context.Background(), c.root))
	require.Equal(t, attrsDelta, syncTreeAttrs(t, recorder))
	require.Equal(t, map[string]string{"src/a.txt": "b\n"}, c.working())

	server.head("main", server.commit(map[string]string{"art/x/aux.txt": "s\n", "art/x/b.txt": "b\n", "src/a.txt": "b\n"}))
	require.NoError(t, c.update(false).Run(context.Background(), c.root))
	require.Equal(t, attrsFull("names"), syncTreeAttrs(t, recorder))
}

// A stored tree that tracks such a name, saved by an older client, neither
// blocks a sync that drops it nor a forced one that would restore it.
func TestUpdate_UnstorableNameTrackedByAnOlderClient(t *testing.T) {
	onWindows(t)
	server := newDeltaServer(t)
	c, base := newSwapClone(t, server, map[string]string{"aux.txt": "s\n", "a.txt": "a\n"})
	track := func() {
		require.NoError(t, c.lr.SaveSyncedTreeView(server.manifest(base, nil), base, nil, server.view))
	}
	track()
	same := server.commit(map[string]string{"aux.txt": "s\n", "a.txt": "a\n", "sub/b.txt": "b\n"})
	require.NoError(t, c.move("update", true, false, same))
	require.Equal(t, map[string]string{"a.txt": "a\n", "sub/b.txt": "b\n"}, c.working())

	track()
	gone := server.commit(map[string]string{"a.txt": "a2\n"})
	require.NoError(t, c.move("update", false, false, gone))
	require.Equal(t, "a2\n", c.working()["a.txt"])
}

func TestRepo_CloneAndAdoptSkipUnstorableNames(t *testing.T) {
	forBothTransports(t, func(t *testing.T, streamed bool) {
		for _, adopt := range []bool{false, true} {
			onWindows(t)
			tree, data := adoptFixture(t)
			tree.FileChildren[2].Name = "aux.txt"
			tree.TreeChildren[0].Name = "fresh:1"
			head := snow.ID(42)
			repo, _, remote, lr := adoptRepos(t, streamed, tree, data, &head)
			if streamed {
				remote.restarts = 1
			}
			progress := &skipProgress{}
			root := filepath.Join(t.TempDir(), "clone")
			want := []string{"diff.txt", "keep/remote.txt", "same.txt"}
			if adopt {
				root, _ = adoptFolder(t)
				require.NoError(t, repo.Adopt(context.Background(), adoptURL, "example.com", "org", "project", "main", root, progress))
			} else {
				require.NoError(t, repo.Clone(context.Background(), adoptURL, "example.com", "org", "project", "main", nil, root, progress))
			}
			require.ElementsMatch(t, []string{"aux.txt", "fresh:1/"}, progress.skipped)
			snapshot, err := lr.Snapshot()
			require.NoError(t, err)
			var tracked []string
			for _, f := range snapshot.Files {
				tracked = append(tracked, f.Path)
			}
			require.ElementsMatch(t, want, tracked)
			require.Empty(t, adoptStatus(t, lr, root).Missing)
			require.NoError(t, lr.Close())
		}
	})
}

// A merge or revert (applyThreeWay) refuses to change a file that is not in
// the working copy, and leaves one alone that it does not change.
func TestApplyThreeWay_UnstorableNames(t *testing.T) {
	onWindows(t)
	side := func(content string) map[string]merge.File {
		out := map[string]merge.File{}
		if content != "" {
			f, _, err := encodeMergedFile("d/aux.txt", []byte(content), 2, false)
			require.NoError(t, err)
			out["d/aux.txt"] = f
		}
		return out
	}
	for _, tc := range []struct {
		name               string
		base, ours, theirs string
		refused            bool
	}{
		{"unchanged", "a", "a", "a", false},
		{"changed by ours", "a", "b", "a", false},
		{"added by both alike", "", "a", "a", false},
		{"already gone from ours", "a", "", "a", false},
		{"changed by theirs", "a", "a", "b", true},
		{"added by theirs", "", "", "a", true},
		{"deleted by theirs", "a", "a", "", true},
		{"changed by both", "a", "b", "c", true},
		{"changed by theirs, gone from ours", "a", "", "b", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lr, root := newDirectRepo(t)
			ours := side(tc.ours)
			res := merge.ThreeWay(side(tc.base), ours, side(tc.theirs))
			applied, err := applyThreeWay(context.Background(), noDownload{}, lr, root, ours, nil, res, domain.ChunkScope{}, true)
			if tc.refused {
				require.ErrorContains(t, err, "changes 1 file(s) whose names Windows cannot store:\n  d/aux.txt\nno file was changed")
				return
			}
			require.NoError(t, err)
			require.Empty(t, applied.Staged)
			require.Empty(t, planChanges(ours, applied.Files), "a dry run does not list it")
			tree := treeFromFiles(applied.Files)
			require.Empty(t, flattenTree(tree, ""), "the stored tree does not hold it")
		})
	}
}

// Merge and revert tell what their own syncs skip, like an update.
func TestMergeAndRevert_ReportSkippedNames(t *testing.T) {
	onWindows(t)
	tree := func() *serverDomain.TreeNode {
		return treeWithFiles(map[string]serverDomain.File{"aux.txt": fileOf("aux.txt", serverDomain.Hash{0x01}, nil)})
	}
	merging := func(client *stubMergeClient, local *stubLocalRepo, opts MergeOptions) func(string, *skipProgress) error {
		client.treeByBranch = map[string]*serverDomain.TreeNode{"main": tree()}
		return func(root string, p *skipProgress) error {
			_, err := newTestMerge(t, client, local, nil).Run(context.Background(), root, "feature", opts, p)
			return err
		}
	}
	reverting := func(opts RevertOptions) func(string, *skipProgress) error {
		local := &stubLocalRepo{loadConfig: revertConfig(), revertState: &domain.RevertState{Targets: []domain.CommitRef{{ID: "2"}}}, snapshot: &domain.Snapshot{}}
		revert, _ := newTestRevert(t, &stubRevertClient{headTree: tree()}, local)
		return func(root string, p *skipProgress) error {
			_, err := revert.Run(context.Background(), root, "", opts, p)
			return err
		}
	}
	ffClient, ffLocal := fastForwardSeed()
	_, abortLocal := fastForwardSeed()
	abortLocal.mergeState = &domain.MergeState{SourceBranch: "feature"}
	for name, run := range map[string]func(string, *skipProgress) error{
		"fast-forward": merging(ffClient, ffLocal, MergeOptions{}),
		"merge abort":  merging(&stubMergeClient{}, abortLocal, MergeOptions{Abort: true}),
		"revert abort": reverting(RevertOptions{Abort: true}),
		"revert skip":  reverting(RevertOptions{Skip: true}),
	} {
		t.Run(name, func(t *testing.T) {
			progress := &skipProgress{}
			require.NoError(t, run(t.TempDir(), progress))
			require.Equal(t, []string{"aux.txt"}, progress.skipped)
		})
	}
}

// Inside a parent boundary a deletion is staged without touching the disk, if
// the stored tree tracks the file. Otherwise push would drop it, so the merge
// is refused there too instead of losing the deletion.
func TestApplyThreeWay_UnstorableDeletionInsideABoundary(t *testing.T) {
	onWindows(t)
	const p = "vendor/lib/aux.txt"
	f, _, err := encodeMergedFile(p, []byte("a"), 2, false)
	require.NoError(t, err)
	ours := map[string]merge.File{p: f}
	for _, tracked := range []bool{true, false} {
		lr, root := newDirectRepo(t)
		writeTree(t, root, map[string]string{"vendor/lib/.nipa/config": nestedConfig})
		base := map[string]domain.SnapshotFile{}
		if tracked {
			base[p] = domain.SnapshotFile{Path: p, Hash: f.Hash, Mode: 2}
		}
		res := merge.ThreeWay(ours, ours, nil)
		applied, err := applyThreeWay(context.Background(), noDownload{}, lr, root, ours, base, res, domain.ChunkScope{}, true)
		if !tracked {
			require.ErrorContains(t, err, "whose names Windows cannot store:\n  "+p)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, []string{p}, applied.Staged)
		_, removed, err := classifyStaged(root, applied.Staged, base)
		require.NoError(t, err)
		require.Equal(t, []string{p}, removed, "push deletes it")
	}
}
