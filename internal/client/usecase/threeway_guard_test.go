package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/merge"
	"github.com/nipalab/nipa/internal/snow"
)

func requireLocalChangesRefused(t *testing.T, err error, paths string) {
	t.Helper()
	var userErr *domain.Error
	require.ErrorAs(t, err, &userErr)
	require.Equal(t, 400, userErr.Code)
	require.Contains(t, userErr.Message, "would be overwritten:"+paths)
	require.NotContains(t, userErr.Action, "--force", "merge and revert have no such flag")
}

// revertRangeSeed is a.txt v1 -> v2 (commit 2) and b.txt v1 -> v2 (commit 3)
// on top of commit 1, checked out and unchanged.
func revertRangeSeed(t *testing.T) (string, *stubRevertClient, *stubLocalRepo) {
	t.Helper()
	root := t.TempDir()
	a1, a2 := testFile(t, "a.txt", "a1"), testFile(t, "a.txt", "a2")
	b1, b2 := testFile(t, "b.txt", "b1"), testFile(t, "b.txt", "b2")
	other := testFile(t, "other.txt", "other")
	writeRepoFile(t, root, "a.txt", "a2")
	writeRepoFile(t, root, "b.txt", "b2")
	writeRepoFile(t, root, "other.txt", "other")
	head := testTree(0xaa, a2.file, b2.file, other.file)
	client := &stubRevertClient{
		walkEntries: []*domain.CommitWalkEntry{
			{ID: "3", Hash: "h3", Parent1ID: "2", Message: "third"},
			{ID: "2", Hash: "h2", Parent1ID: "1", Message: "second"},
		},
		details: map[string]*domain.CommitDetail{
			"3": {ID: "3", Hash: "h3", Parent1ID: "2", Tree: testTree(0x03, a2.file, b2.file, other.file)},
			"2": {ID: "2", Hash: "h2", Parent1ID: "1", Tree: testTree(0x02, a2.file, b1.file, other.file)},
			"1": {ID: "1", Hash: "h1", Tree: testTree(0x01, a1.file, b1.file, other.file)},
		},
		headTree: head,
	}
	local := &stubLocalRepo{loadConfig: revertConfig(), snapshot: snapshotOf(head)}
	storeBlobs(local, a1, a2, b1, b2, other)
	return root, client, local
}

func TestRevert_RefusesToOverwriteLocalEdit(t *testing.T) {
	root, client, local := revertRangeSeed(t)
	writeRepoFile(t, root, "a.txt", "mine")
	revert, push := newTestRevert(t, client, local)

	_, err := revert.Run(context.Background(), root, "2", RevertOptions{})

	requireLocalChangesRefused(t, err, "\n  a.txt")
	require.Equal(t, "mine", string(readRepoFile(t, root, "a.txt")))
	require.Nil(t, local.savedRevert, "a refused revert is not left in progress")
	require.Empty(t, push.pushes)
}

func TestRevert_KeepsUnrelatedLocalEdit(t *testing.T) {
	root, client, local := revertRangeSeed(t)
	writeRepoFile(t, root, "other.txt", "mine")
	revert, push := newTestRevert(t, client, local)

	outcome, err := revert.Run(context.Background(), root, "2", RevertOptions{})

	require.NoError(t, err)
	require.True(t, outcome.Committed)
	require.Len(t, push.pushes, 1)
	require.Equal(t, "a1", string(readRepoFile(t, root, "a.txt")))
	require.Equal(t, "mine", string(readRepoFile(t, root, "other.txt")))
}

func TestRevert_Range_ChecksEveryTargetFirst(t *testing.T) {
	root, client, local := revertRangeSeed(t)
	writeRepoFile(t, root, "a.txt", "mine") // only the second target touches it
	revert, push := newTestRevert(t, client, local)

	_, err := revert.Run(context.Background(), root, "1..3", RevertOptions{})

	requireLocalChangesRefused(t, err, "\n  a.txt")
	require.Equal(t, "b2", string(readRepoFile(t, root, "b.txt")), "the first target is not applied either")
	require.Nil(t, local.savedRevert)
	require.Empty(t, push.pushes)
}

func TestRevert_ContinueAndSkip_CheckRemainingTargets(t *testing.T) {
	for name, opts := range map[string]RevertOptions{"continue": {Continue: true}, "skip": {Skip: true}} {
		t.Run(name, func(t *testing.T) {
			root, client, local := revertRangeSeed(t)
			state := &domain.RevertState{
				Targets:   []domain.CommitRef{{ID: "3"}, {ID: "2"}},
				Conflicts: []string{"b.txt"},
			}
			local.revertState = state
			writeRepoFile(t, root, "a.txt", "mine")
			writeRepoFile(t, root, "b.txt", "resolved")
			revert, push := newTestRevert(t, client, local)

			_, err := revert.Run(context.Background(), root, "", opts)

			requireLocalChangesRefused(t, err, "\n  a.txt")
			require.Len(t, state.Targets, 2, "the stopped step is still there to retry")
			require.Equal(t, "resolved", string(readRepoFile(t, root, "b.txt")))
			require.Empty(t, push.pushes)
		})
	}
}

func TestRevert_RefuseLocalChanges_Errors(t *testing.T) {
	root, client, local := revertRangeSeed(t)
	revert, _ := newTestRevert(t, client, local)
	url, err := domain.ParseNipaUrl(revertConfig().Url)
	require.NoError(t, err)
	check := func(id string) error {
		return revert.refuseLocalChanges(context.Background(), root, url, []domain.CommitRef{{ID: id}}, 0, nil, nil)
	}

	require.ErrorContains(t, check("9"), "commit 9 not found")
	delete(client.details, "1")
	require.ErrorContains(t, check("2"), "commit 1 not found")
}

func TestMerge_RefusesToOverwriteLocalEdit(t *testing.T) {
	seeds := map[string]struct{ base, ours, theirs string }{
		"their version": {"one\n", "one\n", "two\n"},
		"text merge":    {"a\nb\nc\n", "A\nb\nc\n", "a\nb\nC\n"},
	}
	for name, s := range seeds {
		t.Run(name, func(t *testing.T) {
			client, local := seedTrueMerge(t,
				map[string]string{"a.txt": s.base}, map[string]string{"a.txt": s.ours}, map[string]string{"a.txt": s.theirs})
			local.snapshot = snapshotOf(client.treeByBranch["main"])
			root := t.TempDir()
			writeRepoFile(t, root, "a.txt", "mine\n")
			m := newTestMerge(t, client, local, nil)

			_, err := m.Run(context.Background(), root, "feature", MergeOptions{NoFF: true})

			requireLocalChangesRefused(t, err, "\n  a.txt")
			require.Equal(t, "mine\n", string(readRepoFile(t, root, "a.txt")))
			require.Nil(t, local.savedMerge)
		})
	}
}

func TestMerge_RefusesToOverwriteUntrackedFile(t *testing.T) {
	client, local := seedTrueMerge(t, nil, nil, map[string]string{"new.txt": "theirs\n"})
	root := t.TempDir()
	writeRepoFile(t, root, "new.txt", "mine\n")
	m := newTestMerge(t, client, local, nil)

	_, err := m.Run(context.Background(), root, "feature", MergeOptions{NoFF: true})

	requireLocalChangesRefused(t, err, "\n  new.txt")
	require.Equal(t, "mine\n", string(readRepoFile(t, root, "new.txt")))
}

// ffSeed fast-forwards main from a.txt "one" to feature's "two".
func ffSeed(t *testing.T) (string, *stubMergeClient, *stubLocalRepo) {
	t.Helper()
	id := snow.ID(42)
	one, two := testFile(t, "a.txt", "one"), testFile(t, "a.txt", "two")
	source := testTree(0x02, two.file)
	client := &stubMergeClient{
		baseInfo:     &domain.MergeBaseInfo{TargetCommitID: "T1", MergeBaseCommitID: "T1", SourceCommitID: id.Base36(), SourceCommitHash: "h"},
		treeByBranch: map[string]*serverDomain.TreeNode{"feature": source, "main": source},
		ffBranch:     &serverDomain.Branch{Name: "main", CommitID: &id},
	}
	local := &stubLocalRepo{loadConfig: revertConfig(), snapshot: snapshotOf(testTree(0x01, one.file))}
	storeBlobs(local, one, two)
	root := t.TempDir()
	writeRepoFile(t, root, "a.txt", "one")
	return root, client, local
}

func TestMerge_FastForward_RefusesBeforeTheBranchMoves(t *testing.T) {
	root, client, local := ffSeed(t)
	writeRepoFile(t, root, "a.txt", "mine")

	_, err := newTestMerge(t, client, local, nil).Run(context.Background(), root, "feature", MergeOptions{})

	requireLocalChangesRefused(t, err, "\n  a.txt")
	require.Equal(t, "mine", string(readRepoFile(t, root, "a.txt")))
	require.Nil(t, client.lastFF, "the server's branch is not moved")
}

func TestMerge_FastForward_FetchesTheManifestOnce(t *testing.T) {
	root, client, local := ffSeed(t)

	outcome, err := newTestMerge(t, client, local, nil).Run(context.Background(), root, "feature", MergeOptions{})

	require.NoError(t, err)
	require.True(t, outcome.FastForwarded)
	require.Equal(t, "two", string(readRepoFile(t, root, "a.txt")))
	require.Equal(t, []string{"feature"}, client.manifestFor)
	require.Equal(t, client.baseInfo.SourceCommitID, client.lastFFCommit, "the server moves to the checked commit only")
	require.Equal(t, "h", local.savedCommitHash)
}

func TestMerge_FastForward_SourceMovedMeanwhile(t *testing.T) {
	root, client, local := ffSeed(t)
	client.baseInfo.SourceCommitID = "F1"

	_, err := newTestMerge(t, client, local, nil).Run(context.Background(), root, "feature", MergeOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"feature", "main"}, client.manifestFor)
	require.Equal(t, snow.ID(42).Base36(), local.savedCommitID)
	require.Empty(t, local.savedCommitHash, "the old head's hash is not the new head's")

	root, client, local = ffSeed(t)
	client.baseInfo.SourceCommitID = "F1"
	client.treeErr, client.treeErrOn = errors.New("manifest failed"), 2
	_, err = newTestMerge(t, client, local, nil).Run(context.Background(), root, "feature", MergeOptions{})
	require.ErrorIs(t, err, client.treeErr)
}

func TestThreeWayGuard_Check(t *testing.T) {
	root := t.TempDir()
	one, two := testFile(t, "a.txt", "one"), testFile(t, "a.txt", "two")
	gone := testFile(t, "gone.txt", "gone")
	ours := map[string]merge.File{"a.txt": one.file, "gone.txt": gone.file}
	snapshot := snapshotOf(testTree(0x01, one.file, gone.file))
	base := map[string]domain.SnapshotFile{}
	for _, f := range snapshot.Files {
		base[f.Path] = f
	}
	guard := newThreeWayGuard(root, base)
	guard.add(merge.ThreeWay(ours, ours, map[string]merge.File{"a.txt": two.file}))
	local := &stubLocalRepo{snapshot: snapshot}
	check := func(settled map[string]bool) error { return guard.check(context.Background(), local, settled) }

	writeRepoFile(t, root, "gone.txt", "mine")
	require.NoError(t, check(nil), "a missing file has nothing to lose, an edited removal is kept")
	writeRepoFile(t, root, "a.txt", "two")
	require.NoError(t, check(nil), "the file already holds the result")
	writeRepoFile(t, root, "a.txt", "mine")
	require.Error(t, check(nil))
	require.NoError(t, check(map[string]bool{"a.txt": true}))
}
