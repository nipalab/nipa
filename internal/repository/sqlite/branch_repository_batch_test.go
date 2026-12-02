package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
)

// seedBatchTree seeds a tree that exercises the batched tree readers: files
// with multi-chunk and empty contents, one content under two names, two
// directories listing one content, an identical directory at two paths, a
// directory of directories, an empty directory and more directories than one
// id batch. It returns every distinct tree id of it (from a walk), and alpha
// and beta: two different trees that list one content.
func seedBatchTree(t *testing.T, db *sql.DB) (ids []int64, alpha, beta int64) {
	t.Helper()
	shared := fxFile{name: "x.bin", chunks: []string{"x0", "x1", "x2"}}
	same := func(name string) *fxDir {
		return &fxDir{name: name, files: []fxFile{shared, {name: "y.txt", chunks: []string{"y"}}},
			dirs: []*fxDir{{name: "deep", files: []fxFile{{name: "z.txt", chunks: []string{"z"}}}}}}
	}
	wide := &fxDir{name: "wide"}
	for i := 0; i < treeBatchSize+50; i++ {
		wide.dirs = append(wide.dirs, &fxDir{name: fmt.Sprintf("w%04d", i),
			files: []fxFile{{name: "w.txt", chunks: []string{fmt.Sprintf("w%d", i)}}}})
	}
	root := &fxDir{name: "root",
		files: []fxFile{
			{name: "a.txt", chunks: []string{"a0", "a1"}},
			{name: "a-copy.txt", chunks: []string{"a0", "a1"}},
			{name: "b.txt"},
		},
		dirs: []*fxDir{
			same("alpha"),
			same("alpha-twin"),
			{name: "beta", files: []fxFile{shared, {name: "other.txt", chunks: []string{"o"}}}},
			{name: "empty"},
			{name: "onlydirs", dirs: []*fxDir{
				{name: "inner", files: []fxFile{{name: "leaf.txt", chunks: []string{"l"}}}},
				{name: "inner-b", files: []fxFile{{name: "leaf-b.txt", chunks: []string{"lb"}}}},
			}},
			wide,
		},
	}
	rootID, _ := seedFxTree(t, db, 1, root)

	repo := NewBranchRepository(db)
	ctx := context.Background()
	seen := map[int64]bool{rootID: true}
	queue := []int64{rootID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		ids = append(ids, id)
		children, err := repo.ListTreeChildren(ctx, id)
		require.NoError(t, err)
		for _, c := range children {
			switch c.Name {
			case "alpha":
				alpha = c.ID
			case "beta":
				beta = c.ID
			}
			if !seen[c.ID] {
				seen[c.ID] = true
				queue = append(queue, c.ID)
			}
		}
	}
	return ids, alpha, beta
}

func assertBatchMatchesSingle(t *testing.T, repo *BranchRepository, ids []int64) (map[int64][]*domain.TreeNode, map[int64][]*domain.File) {
	t.Helper()
	ctx := context.Background()
	const missingID = int64(1) << 40
	// Duplicates and unknown ids must not change the result.
	request := append(append([]int64{missingID}, ids...), ids[:3]...)
	require.Greater(t, len(ids), treeBatchSize, "the tree must span more than one id batch")

	children, err := repo.ListTreeChildrenByTrees(ctx, request)
	require.NoError(t, err)
	files, err := repo.ListFilesByTrees(ctx, request)
	require.NoError(t, err)
	require.NotContains(t, children, missingID)
	require.NotContains(t, files, missingID)

	withChildren, withFiles, withChunks := 0, 0, 0
	for _, id := range ids {
		wantChildren, err := repo.ListTreeChildren(ctx, id)
		require.NoError(t, err)
		if len(wantChildren) == 0 {
			require.NotContains(t, children, id)
		} else {
			withChildren++
			require.Equal(t, wantChildren, children[id], "children of node %d", id)
		}

		wantFiles, err := repo.ListFilesByTree(ctx, id)
		require.NoError(t, err)
		if len(wantFiles) == 0 {
			require.NotContains(t, files, id)
			continue
		}
		withFiles++
		require.Equal(t, wantFiles, files[id], "files of node %d", id)
		for _, file := range wantFiles {
			if len(file.Chunks) > 1 {
				withChunks++
			}
		}
	}
	require.Len(t, children, withChildren)
	require.Len(t, files, withFiles)
	require.Positive(t, withChunks)
	return children, files
}

func assertBatchResultsNotAliased(t *testing.T, files map[int64][]*domain.File, alpha, beta int64) {
	t.Helper()
	require.NotEqual(t, alpha, beta)
	shared := func(id int64) *domain.File {
		for _, f := range files[id] {
			if f.Name == "x.bin" {
				return f
			}
		}
		t.Fatalf("tree %d lists no x.bin", id)
		return nil
	}
	a, b := shared(alpha), shared(beta)
	require.Equal(t, a.ID, b.ID, "one content")
	require.Equal(t, alpha, a.TreeID)
	require.Equal(t, beta, b.TreeID)
	require.Len(t, a.Chunks, 3)
	want := b.Chunks[0]
	a.Chunks[0] = domain.Chunk{ID: -1}
	require.Equal(t, want, b.Chunks[0], "trees listing one content must not share a chunk slice")
}

func TestBranchRepositorySQLite_BatchTreeReadersMatchSingle(t *testing.T) {
	db, _ := newSQLiteTestDB(t)
	repo := NewBranchRepository(db)

	ids, alpha, beta := seedBatchTree(t, db)
	_, files := assertBatchMatchesSingle(t, repo, ids)
	assertBatchResultsNotAliased(t, files, alpha, beta)
}

func TestBranchRepositorySQLite_BatchTreeReaders_NoIDs(t *testing.T) {
	ctx := context.Background()
	db, _ := newSQLiteTestDB(t)
	repo := NewBranchRepository(db)
	seedFxTree(t, db, 1, &fxDir{files: []fxFile{{name: "a.txt", chunks: []string{"a"}}}})

	for _, ids := range [][]int64{nil, {}} {
		children, err := repo.ListTreeChildrenByTrees(ctx, ids)
		require.NoError(t, err)
		require.Empty(t, children)
		files, err := repo.ListFilesByTrees(ctx, ids)
		require.NoError(t, err)
		require.Empty(t, files)
	}
}

func TestBranchRepositorySQLite_BatchTreeReaders_Errors(t *testing.T) {
	ctx := context.Background()
	db, _ := newSQLiteTestDB(t)
	repo := NewBranchRepository(db)
	root, _ := seedFxTree(t, db, 1, &fxDir{files: []fxFile{{name: "a.txt", chunks: []string{"a"}}}})

	_, err := db.ExecContext(ctx, `DROP TABLE content_chunks`)
	require.NoError(t, err)
	_, err = repo.ListFilesByTrees(ctx, []int64{root})
	require.Error(t, err)
	_, err = repo.ListTreeChildrenByTrees(ctx, []int64{root})
	require.NoError(t, err, "children do not read chunk lists")

	_, err = db.ExecContext(ctx, `DROP TABLE trees`)
	require.NoError(t, err)
	_, err = repo.ListFilesByTrees(ctx, []int64{root})
	require.Error(t, err)
	_, err = repo.ListTreeChildrenByTrees(ctx, []int64{root})
	require.Error(t, err)
}
