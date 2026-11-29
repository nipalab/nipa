package postgres

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
)

// TestApplyPush_StatementCountFollowsDepthNotWidth is the postgres twin of
// the sqlite test: a push into one directory of a wide tree writes a node row
// for every sibling directory it keeps, in one statement per tree level, so
// the push transaction sends as many statements for 4 as for 40 top-level
// directories of 6 subdirectories each.
func (s *PushRepositorySuite) TestApplyPush_StatementCountFollowsDepthNotWidth() {
	t := s.T()
	counts := map[int]int64{}
	for _, tops := range []int{4, 40} {
		f := newPathHistoryFixture(t)
		seed := map[string]string{}
		for top := 0; top < tops; top++ {
			for leaf := 0; leaf < 6; leaf++ {
				seed[fmt.Sprintf("t%02d/l%d/f.txt", top, leaf)] = fmt.Sprintf("seed %d %d", top, leaf)
			}
		}
		f.commit(seed)

		var counter *countingDBTX
		f.pushes.wrapTx = func(inner sqlcPostgres.DBTX) sqlcPostgres.DBTX {
			counter = &countingDBTX{inner: inner}
			return counter
		}
		// Two files in two leaves of two top-level directories: the root, two
		// top-level directories (rebuilt) and the other top-level ones (kept),
		// two leaves (rebuilt) and ten (kept).
		f.commit(map[string]string{"t00/l0/f.txt": "changed", "t01/l3/g.txt": "added"})
		require.NotNil(t, counter)
		counts[tops] = counter.statements.Load()

		root, err := f.repo.GetTreeNode(f.ctx, mustCommit(t, f).TreeID)
		require.NoError(t, err)
		children, err := f.repo.ListTreeChildren(f.ctx, root.ID)
		require.NoError(t, err)
		require.Len(t, children, tops, "every top-level directory is still in the tree")
		files, err := f.repo.ListFileMetaByTree(f.ctx, mustChild(t, f, root.ID, "t01", "l3").ID)
		require.NoError(t, err)
		require.Len(t, files, 2)
	}
	require.Equal(t, counts[4], counts[40], "statements must not grow with the kept directories: %v", counts)
	// chunk lookup, 3 node levels, files, links, commit, path change rows,
	// path index marker, branch head.
	require.Equal(t, int64(10), counts[40])
}

func mustCommit(t *testing.T, f *pathHistoryFixture) *domain.Commit {
	t.Helper()
	branch, err := f.repo.GetBranchByName(f.ctx, 1, "main")
	require.NoError(t, err)
	require.NotNil(t, branch.CommitID)
	commit, err := f.repo.GetCommit(f.ctx, *branch.CommitID)
	require.NoError(t, err)
	return commit
}

func mustChild(t *testing.T, f *pathHistoryFixture, parent int64, names ...string) *domain.TreeNode {
	t.Helper()
	var node *domain.TreeNode
	for _, name := range names {
		child, err := f.repo.GetTreeChildByName(f.ctx, parent, name)
		require.NoError(t, err)
		node, parent = child, child.ID
	}
	return node
}
