package e2e

import (
	"testing"

	"github.com/stretchr/testify/require"

	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/sqlite"
)

// assertCommitNotTreeEmpty fails when commit's tree is identical to its first
// parent's (an empty commit, which every commit UI renders with no files).
func assertCommitNotTreeEmpty(t *testing.T, env *strategyEnv, commit *serverDomain.Commit) {
	t.Helper()
	if commit.Parent1ID == nil {
		return
	}
	repo := sqlite.NewBranchRepository(env.dbConn)
	parent, err := repo.GetCommit(env.ctx, *commit.Parent1ID)
	require.NoError(t, err)
	root, err := repo.GetTreeNode(env.ctx, commit.TreeID)
	require.NoError(t, err)
	parentRoot, err := repo.GetTreeNode(env.ctx, parent.TreeID)
	require.NoError(t, err)
	require.NotEqual(t, parentRoot.Hash, root.Hash, "commit %s %q must not be empty", commit.ID.Base36(), commit.Message)
}

func assertFirstParentCommitsHaveChanges(t *testing.T, env *strategyEnv, head *serverDomain.Commit, count int) {
	t.Helper()
	repo := sqlite.NewBranchRepository(env.dbConn)
	current := head
	for i := 0; i < count && current.Parent1ID != nil; i++ {
		assertCommitNotTreeEmpty(t, env, current)
		next, err := repo.GetCommit(env.ctx, *current.Parent1ID)
		require.NoError(t, err)
		current = next
	}
}

func TestEndToEnd_MergeRequestStrategyMatrix(t *testing.T) {
	for _, strategy := range []string{"ff", "merge", "squash", "rebase"} {
		t.Run(strategy, func(t *testing.T) {
			env := setupStrategyEnv(t)
			env.commit(t, env.mainDir, "base.txt", "base\n", "seed base")
			env.commit(t, env.mainDir, "text.txt", "1\n2\n3\n4\n5\n", "seed text")
			env.commit(t, env.mainDir, "gone.txt", "gone\n", "seed gone")

			featureDir := env.branch(t, "feature")
			env.commit(t, featureDir, "feature.txt", "feature\n", "feature add")
			env.commit(t, featureDir, "text.txt", "1\n2\n3\n4\nfive-feature\n", "feature text")
			env.remove(t, featureDir, "gone.txt", "feature delete")

			if strategy != "ff" {
				mainDir := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
				env.commit(t, mainDir, "main.txt", "main\n", "main add")
				env.commit(t, mainDir, "text.txt", "one-main\n2\n3\n4\n5\n", "main text")
			}

			number := env.createMR(t, "feature", "Strategy "+strategy)
			info := env.check(t, number)
			if strategy == "ff" {
				require.Equal(t, "mergeable", info.GetStatus())
			} else {
				require.Equal(t, "behind_target", info.GetStatus())
			}

			res, err := env.merge(t, number, strategy, false)
			require.NoError(t, err)
			require.Equal(t, "merged", res.GetMergeRequest().GetStatus())

			head := branchHeadCommit(t, env.dbConn, "main")
			require.NotNil(t, head.Parent1ID)
			switch strategy {
			case "ff":
				require.Nil(t, head.Parent2ID, "ff moves the target pointer")
			case "merge":
				require.NotNil(t, head.Parent2ID, "merge records the source head as second parent")
			default:
				require.Nil(t, head.Parent2ID, "%s authors single-parent commits", strategy)
			}
			assertFirstParentCommitsHaveChanges(t, env, head, 4)

			after := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
			assertFileContent(t, after, "base.txt", "base\n")
			assertFileContent(t, after, "feature.txt", "feature\n")
			if strategy == "ff" {
				require.NoFileExists(t, after+"/main.txt")
				assertFileContent(t, after, "text.txt", "1\n2\n3\n4\nfive-feature\n")
			} else {
				assertFileContent(t, after, "main.txt", "main\n")
				assertFileContent(t, after, "text.txt", "one-main\n2\n3\n4\nfive-feature\n")
			}
			require.NoFileExists(t, after+"/gone.txt")
		})
	}
}

func TestEndToEnd_MergeRequestSourceMergedTargetMoved(t *testing.T) {
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		t.Run(strategy, func(t *testing.T) {
			env := setupStrategyEnv(t)
			env.commit(t, env.mainDir, "base.txt", "base\n", "seed base")

			featureDir := env.branch(t, "feature")
			env.commit(t, featureDir, "feature.txt", "feature\n", "feature add")
			number := env.createMR(t, "feature", "Catch-up "+strategy)

			// main advances, then feature merges main locally (a 2-parent
			// merge commit on the source branch).
			env.commit(t, env.mainDir, "main.txt", "main\n", "main add")
			_, err := env.merger.Run(env.ctx, featureDir, "main", clientusecase.MergeOptions{})
			require.NoError(t, err)
			require.NotNil(t, branchHeadCommit(t, env.dbConn, "feature").Parent2ID)

			// main moves again after the source merged it: rebase must replay
			// the source's own commit but skip its now-empty merge replay.
			main2Dir := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
			env.commit(t, main2Dir, "main2.txt", "main2\n", "main add two")

			info := env.check(t, number)
			require.Equal(t, "behind_target", info.GetStatus())

			res, err := env.merge(t, number, strategy, false)
			require.NoError(t, err)
			require.Equal(t, "merged", res.GetMergeRequest().GetStatus())

			head := branchHeadCommit(t, env.dbConn, "main")
			assertFirstParentCommitsHaveChanges(t, env, head, 5)
			if strategy == "rebase" {
				require.Equal(t, "feature add", head.Message, "the source merge commit replay is skipped as empty")
				require.Nil(t, head.Parent2ID)
			}

			after := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
			assertFileContent(t, after, "base.txt", "base\n")
			assertFileContent(t, after, "feature.txt", "feature\n")
			assertFileContent(t, after, "main.txt", "main\n")
			assertFileContent(t, after, "main2.txt", "main2\n")
		})
	}
}

func TestEndToEnd_MergeRequestRebaseAfterSourceMergedTargetIsNonEmpty(t *testing.T) {
	env := setupStrategyEnv(t)
	env.commit(t, env.mainDir, "base.txt", "base\n", "seed base")

	featureDir := env.branch(t, "feature")
	env.commit(t, featureDir, "feature.txt", "feature\n", "feature add")
	number := env.createMR(t, "feature", "Rebase catch-up")

	env.commit(t, env.mainDir, "main.txt", "main\n", "main add")
	_, err := env.merger.Run(env.ctx, featureDir, "main", clientusecase.MergeOptions{})
	require.NoError(t, err)

	// Target did not move after feature merged it: rebase fast-forwards to the
	// source merge commit, which must still show its merged changes.
	res, err := env.merge(t, number, "rebase", false)
	require.NoError(t, err)
	require.Equal(t, "merged", res.GetMergeRequest().GetStatus())

	head := branchHeadCommit(t, env.dbConn, "main")
	require.NotNil(t, head.Parent2ID, "fast-forward lands the source merge commit")
	assertCommitNotTreeEmpty(t, env, head)
}

func TestEndToEnd_MergeRequestIdenticalChangeLandsNoEmptyCommit(t *testing.T) {
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		t.Run(strategy, func(t *testing.T) {
			env := setupStrategyEnv(t)
			env.commit(t, env.mainDir, "base.txt", "base\n", "seed base")

			featureDir := env.branch(t, "feature")
			env.commit(t, featureDir, "same.txt", "same\n", "feature same")
			number := env.createMR(t, "feature", "Identical "+strategy)

			mainDir := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
			env.commit(t, mainDir, "same.txt", "same\n", "main same")
			before := branchHeadCommit(t, env.dbConn, "main")

			info := env.check(t, number)
			require.Equal(t, "behind_target", info.GetStatus())

			res, err := env.merge(t, number, strategy, false)
			require.NoError(t, err)
			require.Equal(t, "merged", res.GetMergeRequest().GetStatus())

			head := branchHeadCommit(t, env.dbConn, "main")
			require.Equal(t, before.ID, head.ID, "no empty merge/squash/rebase commit is landed")
			require.Nil(t, head.Parent2ID)

			after := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
			assertFileContent(t, after, "same.txt", "same\n")
		})
	}
}

func TestEndToEnd_MergeRequestStrategyConflictMatrix(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, env *strategyEnv, featureDir, mainDir string)
	}{
		{"text", func(t *testing.T, env *strategyEnv, featureDir, mainDir string) {
			env.commit(t, featureDir, "a.txt", "feature\n", "feature edit")
			env.commit(t, mainDir, "a.txt", "main\n", "main edit")
		}},
		{"add-add", func(t *testing.T, env *strategyEnv, featureDir, mainDir string) {
			env.commit(t, featureDir, "new.txt", "feature\n", "feature add")
			env.commit(t, mainDir, "new.txt", "main\n", "main add")
		}},
		{"modify-delete", func(t *testing.T, env *strategyEnv, featureDir, mainDir string) {
			env.commit(t, featureDir, "a.txt", "feature\n", "feature edit")
			env.remove(t, mainDir, "a.txt", "main delete")
		}},
	}
	for _, tc := range cases {
		for _, strategy := range []string{"merge", "squash", "rebase"} {
			t.Run(tc.name+"_"+strategy, func(t *testing.T) {
				env := setupStrategyEnv(t)
				env.commit(t, env.mainDir, "a.txt", "base\n", "seed a")
				featureDir := env.branch(t, "feature")
				number := env.createMR(t, "feature", "Conflict "+tc.name+" "+strategy)
				mainDir := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
				tc.setup(t, env, featureDir, mainDir)
				before := branchHeadCommit(t, env.dbConn, "main")

				_, err := env.merge(t, number, strategy, false)
				require.Error(t, err)
				require.Contains(t, err.Error(), "merge conflicts")

				head := branchHeadCommit(t, env.dbConn, "main")
				require.Equal(t, before.ID, head.ID, "a conflicting merge must not move the target")
			})
		}
	}
}

// TestEndToEnd_Merge_BranchFlow reproduces the two-branch flow: A and B fork
// from main, A merges first, B merges main locally, then B merges. The commit
// landed on main must have a non-empty diff and contain both branches' changes.
func TestEndToEnd_Merge_BranchFlow(t *testing.T) {
	env := setupStrategyEnv(t)
	env.commit(t, env.mainDir, "base.txt", "base\n", "seed base")

	aDir := env.branch(t, "branchA")
	env.commit(t, aDir, "a.txt", "from A\n", "add a")
	mrA := env.createMR(t, "branchA", "MR A")

	bDir := env.branch(t, "branchB")
	env.commit(t, bDir, "b.txt", "from B\n", "add b")
	mrB := env.createMR(t, "branchB", "MR B")

	_, err := env.merge(t, mrA, "ff", false)
	require.NoError(t, err)

	_, err = env.merger.Run(env.ctx, bDir, "main", clientusecase.MergeOptions{})
	require.NoError(t, err)
	bHead := branchHeadCommit(t, env.dbConn, "branchB")
	require.NotNil(t, bHead.Parent2ID, "merging main into B creates a 2-parent merge commit")

	res, err := env.merge(t, mrB, "ff", false)
	require.NoError(t, err)
	require.Equal(t, "merged", res.GetMergeRequest().GetStatus())

	head := branchHeadCommit(t, env.dbConn, "main")
	require.Equal(t, bHead.ID, head.ID, "ff moves main to B's merge commit")
	require.NotNil(t, head.Parent2ID)
	assertFirstParentCommitsHaveChanges(t, env, head, 3)

	after := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
	assertFileContent(t, after, "base.txt", "base\n")
	assertFileContent(t, after, "a.txt", "from A\n")
	assertFileContent(t, after, "b.txt", "from B\n")
}

func TestEndToEnd_Merge_IdenticalChangeIsUpToDate(t *testing.T) {
	env := setupStrategyEnv(t)
	env.commit(t, env.mainDir, "base.txt", "base\n", "seed base")

	featureDir := env.branch(t, "feature")
	env.commit(t, featureDir, "same.txt", "same\n", "feature same")

	mainDir := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
	env.commit(t, mainDir, "same.txt", "same\n", "main same")
	before := branchHeadCommit(t, env.dbConn, "main")

	outcome, err := env.merger.Run(env.ctx, mainDir, "feature", clientusecase.MergeOptions{})
	require.NoError(t, err)
	require.True(t, outcome.UpToDate)
	require.Nil(t, loadMergeState(t, mainDir))
	head := branchHeadCommit(t, env.dbConn, "main")
	require.Equal(t, before.ID, head.ID)
}

func TestEndToEnd_MergeRequestRebaseReplaysNonTargetMergeCommit(t *testing.T) {
	env := setupStrategyEnv(t)
	env.commit(t, env.mainDir, "base.txt", "base\n", "seed base")

	featureDir := env.branch(t, "feature")
	env.commit(t, featureDir, "feature.txt", "feature\n", "feature add")

	otherDir := env.branch(t, "other")
	env.commit(t, otherDir, "other.txt", "other\n", "other add")
	_, err := env.merger.Run(env.ctx, featureDir, "other", clientusecase.MergeOptions{})
	require.NoError(t, err)
	featureHead := branchHeadCommit(t, env.dbConn, "feature")
	require.NotNil(t, featureHead.Parent2ID, "feature merged another branch, not the target")

	mainDir := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
	env.commit(t, mainDir, "main.txt", "main\n", "main add")

	number := env.createMR(t, "feature", "Rebase non-target merge")
	res, err := env.merge(t, number, "rebase", false)
	require.NoError(t, err)
	require.Equal(t, "merged", res.GetMergeRequest().GetStatus())

	head := branchHeadCommit(t, env.dbConn, "main")
	require.Contains(t, head.Message, "Merge branch 'other' into 'feature'")
	assertFirstParentCommitsHaveChanges(t, env, head, 4)

	after := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
	assertFileContent(t, after, "base.txt", "base\n")
	assertFileContent(t, after, "feature.txt", "feature\n")
	assertFileContent(t, after, "other.txt", "other\n")
	assertFileContent(t, after, "main.txt", "main\n")
}

func TestEndToEnd_Merge_ClientConflictKinds(t *testing.T) {
	cases := []struct {
		name  string
		setup func(env *strategyEnv, featureDir, mainDir string)
	}{
		{"binary", func(env *strategyEnv, featureDir, mainDir string) {
			env.commit(t, featureDir, "b.bin", "\x00feature", "feature binary")
			env.commit(t, mainDir, "b.bin", "\x00main", "main binary")
		}},
		{"add-add", func(env *strategyEnv, featureDir, mainDir string) {
			env.commit(t, featureDir, "new.txt", "feature\n", "feature add")
			env.commit(t, mainDir, "new.txt", "main\n", "main add")
		}},
		{"modify-delete", func(env *strategyEnv, featureDir, mainDir string) {
			env.commit(t, featureDir, "a.txt", "feature\n", "feature edit")
			env.remove(t, mainDir, "a.txt", "main delete")
		}},
		{"delete-modify", func(env *strategyEnv, featureDir, mainDir string) {
			env.remove(t, featureDir, "a.txt", "feature delete")
			env.commit(t, mainDir, "a.txt", "main\n", "main edit")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := setupStrategyEnv(t)
			env.commit(t, env.mainDir, "a.txt", "base\n", "seed a")
			featureDir := env.branch(t, "feature")
			mainDir := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
			tc.setup(env, featureDir, mainDir)

			outcome, err := env.merger.Run(env.ctx, mainDir, "feature", clientusecase.MergeOptions{})
			require.NoError(t, err)
			require.NotEmpty(t, outcome.Conflicts)
			state := loadMergeState(t, mainDir)
			require.NotNil(t, state, "a conflicted merge must persist merge state")
			require.Equal(t, outcome.Conflicts, state.Conflicts)
			if tc.name == "binary" {
				require.Contains(t, state.ConflictBinary, "b.bin")
			}

			_, err = env.merger.Run(env.ctx, mainDir, "", clientusecase.MergeOptions{Abort: true})
			require.NoError(t, err)
			require.Nil(t, loadMergeState(t, mainDir))
		})
	}
}
