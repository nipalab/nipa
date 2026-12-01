package sqlite

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
)

// TestApplyPush_StatementCountFollowsDepthNotWidth pins the statements of the
// push transaction. A kept directory costs no row (the rebuilt parent's
// listing names the stored tree), and the rebuilt directories of every depth
// go in one resolve and one insert, so the push transaction sends as many
// statements for 4 as for 40 top-level directories of 6 subdirectories each.
func TestApplyPush_StatementCountFollowsDepthNotWidth(t *testing.T) {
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
		f.pushes.wrapTx = func(inner sqlcSqlite.DBTX) sqlcSqlite.DBTX {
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
	// chunk lookup, stored contents lookup, new contents insert, content
	// chunk lists, tree resolve (and id allocation), tree insert, commit, path
	// change rows, path index marker, branch head. The old layout also sent 10
	// (three node levels, files, links), but its count grew with the depth
	// and it wrote a row per kept sibling directory.
	require.Equal(t, int64(10), counts[40])
}

// TestApplyPush_OneFilePushCost pins a one-file push into a 63-file leaf
// three directories deep: the statements of the push transaction and the
// rows it writes. A new content is one file_contents row and its chunk list;
// every rebuilt directory is one trees row; the 62 unchanged files and the
// kept siblings cost nothing but the one lookup that finds them stored.
func TestApplyPush_OneFilePushCost(t *testing.T) {
	f := newPathHistoryFixture(t)
	seed := map[string]string{}
	for i := 0; i < 63; i++ {
		seed[fmt.Sprintf("a/b/leaf/f%02d.txt", i)] = fmt.Sprintf("seed %d", i)
	}
	for i := 0; i < 5; i++ {
		seed[fmt.Sprintf("a/side%d/x.txt", i)] = fmt.Sprintf("side %d", i)
	}
	f.commit(seed)
	db := f.pushes.db
	rows := func() [3]int {
		var out [3]int
		for i, table := range []string{"trees", "file_contents", "content_chunks"} {
			require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&out[i]))
		}
		return out
	}

	var counter *countingDBTX
	f.pushes.wrapTx = func(inner sqlcSqlite.DBTX) sqlcSqlite.DBTX {
		counter = &countingDBTX{inner: inner}
		return counter
	}
	before := rows()
	f.commit(map[string]string{"a/b/leaf/f07.txt": "changed"})
	after := rows()
	// chunk lookup, contents lookup, content insert, content chunk list,
	// tree resolve, tree insert, commit, path change rows, path index marker,
	// branch head. The old layout sent 11 (chunk lookup, 4 node levels,
	// files, links, commit, path change rows, marker, head) and wrote 9
	// tree_nodes, 63 files and 63 file_chunks rows, for the revert too.
	require.Equal(t, int64(10), counter.statements.Load())
	require.Equal(t, [3]int{before[0] + 4, before[1] + 1, before[2] + 1}, after,
		"root, a, b and leaf; one content and its one chunk link")

	// Changing the file back to stored content writes no content and no tree
	// (every rebuilt directory is the seed's): no content insert, chunk list
	// or tree insert.
	f.commit(map[string]string{"a/b/leaf/f07.txt": "seed 7"})
	require.Equal(t, int64(7), counter.statements.Load())
	require.Equal(t, [3]int{after[0], after[1], after[2]}, rows(), "every tree of the old content is stored: nothing new")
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

// TestFileReads_FolderOfFoldersCostDoesNotGrowWithPushes pins the cost of
// reading the files of a directory that has none (only subdirectories) and
// that many pushes elsewhere in the tree kept. With immutable trees every
// commit lists the same trees row for it (the old layout wrote one more
// reference row per push, which reads then had to resolve by hash), and a
// read is one primary-key statement for the listings plus one for chunk
// lists, so it costs the same after 150 pushes as after one.
func TestFileReads_FolderOfFoldersCostDoesNotGrowWithPushes(t *testing.T) {
	f := newPathHistoryFixture(t)
	f.commit(map[string]string{"top/a/f.txt": "a", "top/b/g.txt": "b", "other/x.txt": "seed"})
	const later = 150
	for i := 0; i < later; i++ {
		f.commit(map[string]string{"other/x.txt": fmt.Sprintf("change %d", i)})
	}
	db := f.pushes.db
	head := mustCommit(t, f)
	top := mustChild(t, f, head.TreeID, "top")
	leaf := mustChild(t, f, top.ID, "a")
	var trees, topRows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM trees`).Scan(&trees))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM trees WHERE hash = ?`, top.Hash.Bytes()).Scan(&topRows))
	require.Equal(t, 1, topRows, "every push kept top as the same row")
	// The first commit stores root, top, a, b and other; each later push
	// stores a new root and a new other.
	require.Equal(t, 5+2*later, trees)

	f.counter.statements.Store(0)
	byTrees, err := f.repo.ListFilesByTrees(f.ctx, []int64{top.ID, head.TreeID, leaf.ID})
	require.NoError(t, err)
	require.NotContains(t, byTrees, top.ID, "top holds folders only")
	require.NotContains(t, byTrees, head.TreeID, "the root holds folders only")
	require.Len(t, byTrees[leaf.ID], 1)
	require.Len(t, byTrees[leaf.ID][0].Chunks, 1)
	require.Equal(t, int64(2), f.counter.statements.Load(), "listings, then chunk lists")

	f.counter.statements.Store(0)
	files, err := f.repo.ListFilesByTree(f.ctx, top.ID)
	require.NoError(t, err)
	require.Empty(t, files)
	require.Equal(t, int64(1), f.counter.statements.Load(), "no files, no chunk statement")
}
