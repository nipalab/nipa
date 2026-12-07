package usecase_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/db/dbtest"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/usecase"
)

// recordSink records a streamed manifest one line per entry, with every
// field the manifest stream carries.
type recordSink struct {
	lines []string
	// onFile runs before a file is recorded (the order checks of the
	// streaming test hook in here).
	onFile func()
}

func (r *recordSink) Dir(depth int32, name string, hash domain.Hash) error {
	r.lines = append(r.lines, fmt.Sprintf("dir %d %s %s", depth, name, hash))
	return nil
}

func (r *recordSink) File(f *domain.File) error {
	if r.onFile != nil {
		r.onFile()
	}
	r.lines = append(r.lines, describeManifestFile(f))
	return nil
}

func describeManifestFile(f *domain.File) string {
	chunks := ""
	for _, c := range f.Chunks {
		chunks += fmt.Sprintf(" %s/%d", c.Hash, c.SizeBytes)
	}
	return fmt.Sprintf("file %s mode=%o size=%d binary=%t enc=%s hash=%s chunks:%s", f.Name, f.Mode, f.SizeBytes, f.IsBinary, f.Encoding, f.Hash, chunks)
}

// manifestLines renders a loaded (and rehashed) tree the way the stream
// sends it: depth first, a directory followed by its files.
func manifestLines(node *domain.TreeNode, depth int32, out []string) []string {
	out = append(out, fmt.Sprintf("dir %d %s %s", depth, node.Name, node.Hash))
	for _, f := range node.FileChildren {
		out = append(out, describeManifestFile(f))
	}
	for _, child := range node.TreeChildren {
		out = manifestLines(child, depth+1, out)
	}
	return out
}

// TestManifestStream_MatchesLoadedManifest checks the streamed manifest
// against the in-memory one (loadTreeManifest + rehashTree) over the
// matrix of TestLoadTreeManifest_MatchesRecursiveReference, plus a tree
// whose stored hashes are unsound, with the default batches and with
// batches so small that every path of the stream runs: several planning
// batches per level, file metadata dropped and read again while sending or
// for a rehash, one window per directory and a directory sent in slices.
func TestManifestStream_MatchesLoadedManifest(t *testing.T) {
	ctx := context.Background()
	db := dbtest.SQLite(t)
	repo := sqlite.NewBranchRepository(db)
	uc := usecase.NewBranch(nil, repo, mustSnowNode(t))

	var fullRoot, refRoot, unsoundRoot int64
	seedTrees(t, db, func(s *treeSeeder) {
		first := equivalenceTree("v1")
		s.ref(first.dirs[0], sql.NullInt64{})
		fullRoot = s.content(first, sql.NullInt64{})
		refRoot = s.shallow(equivalenceTree("v2"))
		// A listing stored under a hash its entries do not hash to, and so
		// its parent's listing too.
		unsound := equivalenceTree("v3")
		unsound.dirs[3].hash = domain.Hash{0xba, 0xd}
		unsoundRoot = s.content(unsound, sql.NullInt64{})
	})

	filters := []struct {
		name   string
		filter *usecase.PathFilter
	}{
		{"allow all", usecase.AllowAllFilter()},
		{"deny files", usecase.NewTestPathFilter(nil, readDefaults("assets/secret/key.txt", "copy1/x.txt", "README.md", ".nipaignore"))},
		{"deny subtrees", usecase.NewTestPathFilter(nil, readDefaults("assets/textures", "copy2/sub/deeper", "hollow/inner/deep"))},
		{"deny every file of a directory", usecase.NewTestPathFilter(nil, readDefaults("docs/guide.md", "src/main.go"))},
		{"allow nested prefix only", usecase.NewTestPathFilter(readRules("src/lib"), nil)},
		{"allow several prefixes", usecase.NewTestPathFilter(readRules("assets/textures/hd", "copy1"), nil)},
		{"allow nothing", usecase.NewTestPathFilter(nil, nil)},
		{"nil filter", nil},
	}
	sparses := [][]string{
		nil,
		{"assets"},
		{"assets/textures/hd"},
		{"src", "docs", "copy2/sub"},
		{"copy1/sub/deeper", "copy2/sub/deeper/z.txt"},
		{"hollow/inner"},
		{"copy1/x.txt"},
		{"nope"},
	}
	starts := [][]string{nil, {"assets"}, {"copy2"}, {"hollow", "inner"}, {"emptydir"}}
	roots := []struct {
		name string
		id   int64
	}{{"content tree", fullRoot}, {"ref tree", refRoot}, {"unsound tree", unsoundRoot}}
	budgets := []struct {
		name                                   string
		batchDirs, planFiles, sendFiles, keepF int
	}{
		{"default batches", 500, 100000, 20000, 100000},
		{"tiny batches", 2, 3, 2, 1},
		{"nothing kept", 1, 1, 1, 0},
	}

	cases := 0
	for _, budget := range budgets {
		usecase.SetManifestStreamBudgets(t, budget.batchDirs, budget.planFiles, budget.sendFiles, budget.keepF)
		for _, root := range roots {
			for _, start := range starts {
				startID := childID(t, repo, root.id, start...)
				startPath := ""
				for _, segment := range start {
					startPath = joinPath(startPath, segment)
				}
				for _, f := range filters {
					for _, prefixes := range sparses {
						for _, recursive := range []bool{true, false} {
							name := fmt.Sprintf("%s/%s/%v/%s/%v/recursive=%t", budget.name, root.name, start, f.name, prefixes, recursive)
							sparse := mustPrefixSet(t, prefixes...)

							want, err := repo.GetTreeNode(ctx, startID)
							require.NoError(t, err, name)
							require.NoError(t, uc.LoadTreeManifest(ctx, want, startPath, recursive, f.filter, sparse), name)
							wantHash := usecase.RehashTree(want)

							node, err := repo.GetTreeNode(ctx, startID)
							require.NoError(t, err, name)
							stream, err := uc.PlanTreeManifest(ctx, node, startPath, recursive, f.filter, sparse)
							require.NoError(t, err, name)
							require.Equal(t, wantHash, stream.RootHash(), name)
							sink := &recordSink{}
							require.NoError(t, stream.Send(ctx, sink), name)
							require.Equal(t, manifestLines(want, 0, nil), sink.lines, name)
							cases++
						}
					}
				}
			}
		}
	}
	require.Equal(t, len(budgets)*len(roots)*len(starts)*len(filters)*len(sparses)*2, cases)
}

// streamCountingRepo records the reads of a streamed manifest in order,
// with the number of ids each one asked for.
type streamCountingRepo struct {
	*sqlite.BranchRepository
	events []string
	meta   []int
	dirs   []int
	chunks []int
}

func (r *streamCountingRepo) ListFileMetaByTrees(ctx context.Context, ids []int64) (map[int64][]*domain.File, error) {
	r.events = append(r.events, "meta")
	r.meta = append(r.meta, len(ids))
	return r.BranchRepository.ListFileMetaByTrees(ctx, ids)
}

func (r *streamCountingRepo) ListTreeChildrenByTrees(ctx context.Context, ids []int64) (map[int64][]*domain.TreeNode, error) {
	r.events = append(r.events, "children")
	r.dirs = append(r.dirs, len(ids))
	return r.BranchRepository.ListTreeChildrenByTrees(ctx, ids)
}

func (r *streamCountingRepo) ListFileMetaAndChildrenByTrees(ctx context.Context, ids []int64) (map[int64][]*domain.File, map[int64][]*domain.TreeNode, error) {
	r.events = append(r.events, "meta+children")
	r.meta = append(r.meta, len(ids))
	r.dirs = append(r.dirs, len(ids))
	return r.BranchRepository.ListFileMetaAndChildrenByTrees(ctx, ids)
}

func (r *streamCountingRepo) ListChunksByFiles(ctx context.Context, ids []int64) (map[int64][]domain.Chunk, error) {
	r.events = append(r.events, "chunks")
	r.chunks = append(r.chunks, len(ids))
	return r.BranchRepository.ListChunksByFiles(ctx, ids)
}

func (r *streamCountingRepo) ListFilesByTrees(context.Context, []int64) (map[int64][]*domain.File, error) {
	panic("the streamed manifest never reads whole levels with their chunk lists")
}

// streamTree is a root with files and dirs sub-directories of files files
// each, every file distinct.
func streamTree(dirs, files int) *manifestDir {
	root := dir("root", []manifestFile{file("a.txt", 1), file("b.txt", 2)})
	for d := 0; d < dirs; d++ {
		sub := dir(fmt.Sprintf("d%02d", d), nil)
		for f := 0; f < files; f++ {
			sub.files = append(sub.files, manifestFile{name: fmt.Sprintf("f%02d.bin", f), chunks: 1 + f%3, salt: sub.name})
		}
		root.dirs = append(root.dirs, sub)
	}
	root.computeHash()
	return root
}

// TestManifestStream_SendsWhileReading is the regression test of the
// streamed manifest: the sink gets entries while the tree is still being
// read (the first file arrives before the last chunk read), no read asks for
// more than one batch, and the reads follow the batches: a planning read per
// manifestBatchDirs directories of a level, one chunk read per window of
// manifestSendFiles files. A manifest that is built whole before it is sent
// fails it.
func TestManifestStream_SendsWhileReading(t *testing.T) {
	ctx := context.Background()
	db := dbtest.SQLite(t)
	var rootID int64
	tree := streamTree(12, 5)
	seedTrees(t, db, func(s *treeSeeder) { rootID = s.content(tree, sql.NullInt64{}) })

	const batchDirs, sendFiles = 4, 10
	usecase.SetManifestStreamBudgets(t, batchDirs, 1000, sendFiles, 0)
	repo := &streamCountingRepo{BranchRepository: sqlite.NewBranchRepository(db)}
	uc := usecase.NewBranch(nil, repo, mustSnowNode(t))
	root, err := repo.GetTreeNode(ctx, rootID)
	require.NoError(t, err)

	stream, err := uc.PlanTreeManifest(ctx, root, "", true, usecase.AllowAllFilter(), nil)
	require.NoError(t, err)
	require.Equal(t, tree.hash, stream.RootHash(), "a sound, unfiltered tree keeps its stored hash")
	planned := len(repo.events)
	// Level 0: the root; level 1: 12 directories in batches of 4.
	require.Equal(t, []int{1, 4, 4, 4}, repo.meta)
	require.Equal(t, []int{1, 4, 4, 4}, repo.dirs)
	require.Empty(t, repo.chunks, "planning reads no chunk list")

	sink := &recordSink{}
	chunkReadsAtFirstFile := -1
	sink.onFile = func() {
		if chunkReadsAtFirstFile < 0 {
			chunkReadsAtFirstFile = len(repo.chunks)
		}
	}
	require.NoError(t, stream.Send(ctx, sink))
	require.Equal(t, 1, chunkReadsAtFirstFile, "the first file is sent after the first chunk read")
	// Windows: the root (2 files) with d00 (7 files), then two directories
	// (10 files) at a time and d11 alone: 7 windows, one chunk read and, no
	// file metadata being kept, one metadata read each.
	require.Len(t, repo.chunks, 7)
	for _, n := range repo.chunks {
		require.LessOrEqual(t, n, sendFiles)
	}
	sendReads := repo.events[planned:]
	require.Equal(t, "chunks", sendReads[len(sendReads)-1])
	for _, n := range repo.meta[4:] {
		require.LessOrEqual(t, n, batchDirs)
	}
	require.Len(t, sink.lines, 1+12+2+12*5)

	// The same tree with the default batches costs one read of each kind
	// per level and a single chunk read: no more than the in-memory load,
	// which reads chunk lists once per level.
	usecase.SetManifestStreamBudgets(t, 500, 100000, 20000, 100000)
	repo.events, repo.meta, repo.dirs, repo.chunks = nil, nil, nil, nil
	stream, err = uc.PlanTreeManifest(ctx, root, "", true, usecase.AllowAllFilter(), nil)
	require.NoError(t, err)
	require.NoError(t, stream.Send(ctx, &recordSink{}))
	require.Equal(t, []string{"meta+children", "meta+children", "chunks"}, repo.events)
}

// TestManifestStream_WideDirectoryIsSentInSlices checks that one directory
// with more files than manifestSendFiles has its chunk lists read in slices.
func TestManifestStream_WideDirectoryIsSentInSlices(t *testing.T) {
	ctx := context.Background()
	db := dbtest.SQLite(t)
	var rootID int64
	tree := streamTree(1, 25)
	seedTrees(t, db, func(s *treeSeeder) { rootID = s.content(tree, sql.NullInt64{}) })

	usecase.SetManifestStreamBudgets(t, 500, 100000, 10, 100000)
	repo := &streamCountingRepo{BranchRepository: sqlite.NewBranchRepository(db)}
	uc := usecase.NewBranch(nil, repo, mustSnowNode(t))
	root, err := repo.GetTreeNode(ctx, rootID)
	require.NoError(t, err)
	stream, err := uc.PlanTreeManifest(ctx, root, "", true, usecase.AllowAllFilter(), nil)
	require.NoError(t, err)
	sink := &recordSink{}
	require.NoError(t, stream.Send(ctx, sink))
	require.Equal(t, []int{2, 10, 10, 5}, repo.chunks, "the root's window, then d00 in slices of 10")
	require.Len(t, sink.lines, 2+2+25)
}

// TestManifestStream_FullManifestLeavesTheTreeCacheAlone: a full recursive
// manifest (a clone) is served from the tree cache's hits but adds no chunk
// list to it, only listings; folder manifests, everyday reads, keep filling
// it with both.
func TestManifestStream_FullManifestLeavesTheTreeCacheAlone(t *testing.T) {
	ctx := context.Background()
	db := dbtest.SQLite(t)
	var rootID int64
	tree := streamTree(12, 5)
	seedTrees(t, db, func(s *treeSeeder) { rootID = s.content(tree, sql.NullInt64{}) })

	cold := sqlite.NewBranchRepository(db)
	children, err := cold.ListTreeChildrenByTrees(ctx, []int64{rootID})
	require.NoError(t, err)
	dirIDs := map[string]int64{}
	var ids []int64
	for _, c := range children[rootID] {
		dirIDs[c.Name] = c.ID
		ids = append(ids, c.ID)
	}
	files, err := cold.ListFileMetaByTrees(ctx, ids)
	require.NoError(t, err)
	contents := func(dir string) []int64 {
		var out []int64
		for _, f := range files[dirIDs[dir]] {
			out = append(out, f.ID)
		}
		return out
	}
	cachedChunkLists := func(cache *treecache.Cache) int {
		n := 0
		for _, list := range files {
			for _, f := range list {
				if _, ok := cache.ChunkList(f.ID); ok {
					n++
				}
			}
		}
		return n
	}

	cache := treecache.New(64 << 20)
	repo := sqlite.NewBranchRepository(db).WithTreeCache(cache)
	uc := usecase.NewBranch(nil, repo, mustSnowNode(t))
	manifest := func(sparse ...string) []string {
		t.Helper()
		root, err := repo.GetTreeNode(ctx, rootID)
		require.NoError(t, err)
		stream, err := uc.PlanTreeManifest(ctx, root, "", true, usecase.AllowAllFilter(), mustPrefixSet(t, sparse...))
		require.NoError(t, err)
		sink := &recordSink{}
		require.NoError(t, stream.Send(ctx, sink))
		return sink.lines
	}

	// A folder manifest fills the cache with its listings and chunk lists.
	manifest("d03")
	require.Equal(t, 5, cachedChunkLists(cache))
	before := cache.Stats()
	require.GreaterOrEqual(t, before.Entries, int64(2+5))

	// The full manifest: d03's chunk lists are hits, the others are read and
	// not cached; it may add listings (the other 11 directories' here).
	got := manifest()
	after := cache.Stats()
	require.Equal(t, before.Kinds[1].Hits+5, after.Kinds[1].Hits, "d03's chunk lists come from the cache")
	require.Equal(t, before.Kinds[1].Misses+57, after.Kinds[1].Misses, "the root's 2 files and 55 of the directories'")
	require.LessOrEqual(t, after.Entries-before.Entries, int64(11), "listings only")
	require.Equal(t, 5, cachedChunkLists(cache), "no chunk list added")

	// Same manifest as without a cache.
	plain := usecase.NewBranch(nil, cold, mustSnowNode(t))
	root, err := cold.GetTreeNode(ctx, rootID)
	require.NoError(t, err)
	stream, err := plain.PlanTreeManifest(ctx, root, "", true, usecase.AllowAllFilter(), nil)
	require.NoError(t, err)
	want := &recordSink{}
	require.NoError(t, stream.Send(ctx, want))
	require.Equal(t, want.lines, got)

	// Everyday reads after it still fill: another folder manifest, and the
	// chunk lists a push reads for its base.
	manifest("d07")
	require.Equal(t, 10, cachedChunkLists(cache))
	_, err = repo.ListChunksByFiles(ctx, contents("d09"))
	require.NoError(t, err)
	require.Equal(t, 15, cachedChunkLists(cache))
}
