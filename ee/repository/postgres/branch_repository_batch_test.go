package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/usecase"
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

func (s *BranchRepositorySuite) TestBatchTreeReadersMatchSingle() {
	repo := NewBranchRepository(s.db)

	ids, alpha, beta := seedBatchTree(s.T(), s.db)
	_, files := assertBatchMatchesSingle(s.T(), repo, ids)
	assertBatchResultsNotAliased(s.T(), files, alpha, beta)
}

func (s *BranchRepositorySuite) TestBatchTreeReaders_NoIDs() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	seedFxTree(s.T(), s.db, 1, &fxDir{files: []fxFile{{name: "a.txt", chunks: []string{"a"}}}})

	for _, ids := range [][]int64{nil, {}} {
		children, err := repo.ListTreeChildrenByTrees(ctx, ids)
		s.Require().NoError(err)
		s.Empty(children)
		files, err := repo.ListFilesByTrees(ctx, ids)
		s.Require().NoError(err)
		s.Empty(files)
	}
}

func (s *BranchRepositorySuite) TestBatchTreeReaders_Errors() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	root, _ := seedFxTree(s.T(), s.db, 1, &fxDir{files: []fxFile{{name: "a.txt", chunks: []string{"a"}}}})

	_, err := s.db.ExecContext(ctx, `DROP TABLE content_chunks CASCADE`)
	s.Require().NoError(err)
	_, err = repo.ListFilesByTrees(ctx, []int64{root})
	s.Require().Error(err)
	_, err = repo.ListTreeChildrenByTrees(ctx, []int64{root})
	s.Require().NoError(err, "children do not read chunk lists")

	_, err = s.db.ExecContext(ctx, `DROP TABLE trees CASCADE`)
	s.Require().NoError(err)
	_, err = repo.ListFilesByTrees(ctx, []int64{root})
	s.Require().Error(err)
	_, err = repo.ListTreeChildrenByTrees(ctx, []int64{root})
	s.Require().Error(err)
}

// allowAllPermissions lets the manifest scale harness drive the real Branch
// usecase without PBAC rows.
type allowAllPermissions struct{}

func (allowAllPermissions) HasProjectAccess(context.Context, snow.ID, domain.Permission) bool {
	return true
}

func (allowAllPermissions) HasPathAccess(context.Context, snow.ID, string, domain.Permission) bool {
	return true
}

func (allowAllPermissions) CompileFilter(context.Context, snow.ID, domain.Permission) (*usecase.PathFilter, error) {
	return usecase.AllowAllFilter(), nil
}

func (allowAllPermissions) AdminHasProject(context.Context, snow.ID) bool { return true }

// perDirectoryManifest is the per-directory walk loadTreeManifest used before
// it loaded whole levels: two repository calls (three statements) per directory.
func perDirectoryManifest(ctx context.Context, repo *BranchRepository, node *domain.TreeNode, calls *int) error {
	files, err := repo.ListFilesByTree(ctx, node.ID)
	if err != nil {
		return err
	}
	children, err := repo.ListTreeChildren(ctx, node.ID)
	if err != nil {
		return err
	}
	*calls += 2
	node.FileChildren = files
	for _, child := range children {
		if err := perDirectoryManifest(ctx, repo, child, calls); err != nil {
			return err
		}
		node.TreeChildren = append(node.TreeChildren, child)
	}
	return nil
}

func countManifestFiles(node *domain.TreeNode) int {
	n := len(node.FileChildren)
	for _, child := range node.TreeChildren {
		n += countManifestFiles(child)
	}
	return n
}

// TestManifestLoadScale times one full manifest on postgres with the old
// per-directory walk and with the level-batched loader, on a tree of 8*5*N leaf
// directories holding 61 single-chunk files each (N=40: 1,649 directories and
// 97,600 files, the size class of the 100k-file load test). It is skipped
// unless NIPA_BENCH_TREE_LEAVES is set.
func (s *BranchRepositorySuite) TestManifestLoadScale() {
	leaves, err := strconv.Atoi(os.Getenv("NIPA_BENCH_TREE_LEAVES"))
	if err != nil || leaves <= 0 {
		s.T().Skip("set NIPA_BENCH_TREE_LEAVES=<leaf directories per middle directory> to run the manifest harness")
	}
	const top, mid, filesPerLeaf = 8, 5, 61
	t := s.T()
	ctx := context.Background()
	repo := NewBranchRepository(s.db)

	rootDir := &fxDir{name: "root"}
	dirs := 1
	for i := 0; i < top; i++ {
		topDir := &fxDir{name: fmt.Sprintf("t%03d", i)}
		for j := 0; j < mid; j++ {
			midDir := &fxDir{name: fmt.Sprintf("m%03d", j)}
			for k := 0; k < leaves; k++ {
				leaf := &fxDir{name: fmt.Sprintf("l%03d", k)}
				for g := 1; g <= filesPerLeaf; g++ {
					leaf.files = append(leaf.files, fxFile{name: fmt.Sprintf("f%04d.bin", g),
						chunks: []string{fmt.Sprintf("%d/%d/%d/%d", i, j, k, g)}})
				}
				midDir.dirs = append(midDir.dirs, leaf)
			}
			topDir.dirs = append(topDir.dirs, midDir)
			dirs += leaves
		}
		rootDir.dirs = append(rootDir.dirs, topDir)
		dirs += 1 + mid
	}
	root, _ := seedFxTree(t, s.db, 1, rootDir)
	_, err = s.db.ExecContext(ctx, `ANALYZE`)
	require.NoError(t, err)
	files := top * mid * leaves * filesPerLeaf
	t.Logf("tree: %d directories, %d files", dirs, files)

	projectID := seedProject(t, s.q, 1, "manifest-scale")
	commitID := seedCommit(t, s.db, s.q, projectID, root)
	uc := usecase.NewBranch(allowAllPermissions{}, repo, newTestNode(t))

	best := func(label string, fn func()) {
		var fastest time.Duration
		for i := 0; i < 3; i++ {
			start := time.Now()
			fn()
			if elapsed := time.Since(start); fastest == 0 || elapsed < fastest {
				fastest = elapsed
			}
		}
		t.Logf("%-28s %s (best of 3)", label, fastest.Round(time.Millisecond))
	}
	best("per-directory manifest", func() {
		node, err := repo.GetTreeNode(ctx, root)
		require.NoError(t, err)
		calls := 0
		require.NoError(t, perDirectoryManifest(ctx, repo, node, &calls))
		require.Equal(t, 2*dirs, calls)
		require.Equal(t, files, countManifestFiles(node))
	})
	best("level-batched manifest", func() {
		_, node, err := uc.GetCommit(ctx, projectID, commitID)
		require.NoError(t, err)
		require.Equal(t, files, countManifestFiles(node))
	})
}
