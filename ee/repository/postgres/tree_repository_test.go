package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/repository/treestore/treetest"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// --- reads -----------------------------------------------------------------

func (s *BranchRepositorySuite) TestTreeReads() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	rootID, rootHash := seedFxTree(s.T(), s.db, 1, &fxDir{
		files: []fxFile{
			{name: "b.txt", chunks: []string{"b"}},
			{name: "a.bin", mode: 0o755, binary: true, encoding: "zstd", chunks: []string{"a0", "a1"}},
			{name: "empty.txt"},
		},
		dirs: []*fxDir{
			{name: "b-dir", files: []fxFile{{name: "x", chunks: []string{"x"}}}},
			{name: "a-dir", mode: 0o555, files: []fxFile{{name: "y", chunks: []string{"y"}}}},
		},
	})

	root, err := repo.GetTreeNode(ctx, rootID)
	s.Require().NoError(err)
	s.Equal(&domain.TreeNode{ID: rootID, Hash: rootHash, Name: "root", Mode: 0o444}, root)
	_, err = repo.GetTreeNode(ctx, rootID+100000)
	requireRecordNotFound(s.T(), err)

	children, err := repo.ListTreeChildren(ctx, rootID)
	s.Require().NoError(err)
	s.Require().Len(children, 2)
	s.Equal("a-dir", children[0].Name)
	s.Equal(0o555, children[0].Mode)
	s.Nil(children[0].ParentID, "a tree is shared by its parents and knows none")
	s.Equal("b-dir", children[1].Name)

	child, err := repo.GetTreeChildByName(ctx, rootID, "b-dir")
	s.Require().NoError(err)
	s.Equal(children[1], child)
	_, err = repo.GetTreeChildByName(ctx, rootID, "a.bin")
	requireRecordNotFound(s.T(), err)
	_, err = repo.GetTreeChildByName(ctx, rootID, "missing")
	requireRecordNotFound(s.T(), err)
	_, err = repo.GetTreeChildByName(ctx, rootID+100000, "b-dir")
	requireRecordNotFound(s.T(), err)

	files, err := repo.ListFilesByTree(ctx, rootID)
	s.Require().NoError(err)
	s.Require().Len(files, 3)
	s.Equal([]string{"a.bin", "b.txt", "empty.txt"}, []string{files[0].Name, files[1].Name, files[2].Name})
	a := files[0]
	s.Equal(0o755, a.Mode)
	s.True(a.IsBinary)
	s.Equal("zstd", a.Encoding)
	s.Equal(int64(4), a.SizeBytes)
	s.Equal(rootID, a.TreeID)
	s.Require().Len(a.Chunks, 2)
	s.Equal(treehash.FileHash([]domain.Hash{a.Chunks[0].Hash, a.Chunks[1].Hash}), a.Hash, "chunks in chunk-index order")
	s.Equal(int64(2), a.Chunks[0].SizeBytes)
	s.Empty(files[2].Chunks)
	s.Zero(files[2].SizeBytes)

	meta, err := repo.ListFileMetaByTree(ctx, rootID)
	s.Require().NoError(err)
	s.Require().Len(meta, 3)
	s.Nil(meta[0].Chunks)
	s.Equal(a.ID, meta[0].ID)

	leaf := children[0].ID
	leafChildren, err := repo.ListTreeChildren(ctx, leaf)
	s.Require().NoError(err)
	s.NotNil(leafChildren)
	s.Empty(leafChildren)
	missing, err := repo.ListFilesByTree(ctx, rootID+100000)
	s.Require().NoError(err)
	s.Empty(missing)
}

// TestTreeReads_SameContentTwoNames: two names of one directory listing one
// content each come back, with their own File values and chunk slices.
func (s *BranchRepositorySuite) TestTreeReads_SameContentTwoNames() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	rootID, _ := seedFxTree(s.T(), s.db, 1, &fxDir{files: []fxFile{
		{name: "one.bin", chunks: []string{"c0", "c1"}},
		{name: "two.bin", mode: 0o755, chunks: []string{"c0", "c1"}},
	}})
	var contents int
	s.Require().NoError(s.db.QueryRow(`SELECT COUNT(*) FROM file_contents`).Scan(&contents))
	s.Equal(1, contents)

	for _, read := range []func() []*domain.File{
		func() []*domain.File {
			files, err := repo.ListFilesByTree(ctx, rootID)
			s.Require().NoError(err)
			return files
		},
		func() []*domain.File {
			files, err := repo.ListFilesByTrees(ctx, []int64{rootID})
			s.Require().NoError(err)
			return files[rootID]
		},
	} {
		files := read()
		s.Require().Len(files, 2)
		s.Equal("one.bin", files[0].Name)
		s.Equal("two.bin", files[1].Name)
		s.Equal(0o755, files[1].Mode)
		s.Equal(files[0].ID, files[1].ID, "one content id")
		s.Require().Len(files[0].Chunks, 2)
		s.Require().Len(files[1].Chunks, 2)
		want := files[1].Chunks[0]
		files[0].Chunks[0] = domain.Chunk{ID: -1}
		s.Equal(want, files[1].Chunks[0], "each name has its own chunk slice")
	}

	meta, err := repo.ListFileMetaByTree(ctx, rootID)
	s.Require().NoError(err)
	chunks, err := repo.ListChunksByFiles(ctx, []int64{meta[0].ID, meta[1].ID})
	s.Require().NoError(err)
	s.Len(chunks, 1)
	s.Len(chunks[meta[0].ID], 2)
}

// TestTreeReads_SameTreeTwoParents: one directory content under two parents
// (and at two depths) is one row, listed by both.
func (s *BranchRepositorySuite) TestTreeReads_SameTreeTwoParents() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	shared := func(name string) *fxDir {
		return &fxDir{name: name, files: []fxFile{{name: "s.txt", chunks: []string{"shared"}}}}
	}
	rootID, _ := seedFxTree(s.T(), s.db, 1, &fxDir{dirs: []*fxDir{
		{name: "left", dirs: []*fxDir{shared("lib")}},
		{name: "right", files: []fxFile{{name: "r.txt", chunks: []string{"r"}}}, dirs: []*fxDir{shared("lib"), {name: "deeper", dirs: []*fxDir{shared("vendored")}}}},
	}})
	left, err := repo.GetTreeChildByName(ctx, rootID, "left")
	s.Require().NoError(err)
	right, err := repo.GetTreeChildByName(ctx, rootID, "right")
	s.Require().NoError(err)
	byParent, err := repo.ListTreeChildrenByTrees(ctx, []int64{left.ID, right.ID})
	s.Require().NoError(err)
	s.Require().Len(byParent[left.ID], 1)
	s.Require().Len(byParent[right.ID], 2)
	lib := byParent[left.ID][0]
	s.Equal(lib.ID, byParent[right.ID][1].ID, "one tree row under both parents")
	s.Equal(lib.Hash, byParent[right.ID][1].Hash)
	deeper := byParent[right.ID][0]
	vendored, err := repo.GetTreeChildByName(ctx, deeper.ID, "vendored")
	s.Require().NoError(err)
	s.Equal(lib.ID, vendored.ID, "and at another depth under another name")

	files, err := repo.ListFilesByTrees(ctx, []int64{lib.ID, right.ID})
	s.Require().NoError(err)
	s.Require().Len(files[lib.ID], 1)
	s.Equal(lib.ID, files[lib.ID][0].TreeID)
	s.Equal(right.ID, files[right.ID][0].TreeID)
}

func (s *BranchRepositorySuite) TestTreeReads_DeepTree() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	const depth = 40
	leaf := &fxDir{name: "d39", files: []fxFile{{name: "bottom.txt", chunks: []string{"bottom"}}}}
	cur := leaf
	for i := depth - 2; i >= 0; i-- {
		cur = &fxDir{name: fmt.Sprintf("d%02d", i), dirs: []*fxDir{cur}, files: []fxFile{{name: "level.txt", chunks: []string{fmt.Sprintf("level %d", i)}}}}
	}
	rootID, _ := seedFxTree(s.T(), s.db, 1, &fxDir{dirs: []*fxDir{cur}})
	id := rootID
	for i := 0; i < depth; i++ {
		child, err := repo.GetTreeChildByName(ctx, id, fmt.Sprintf("d%02d", i))
		s.Require().NoError(err, "depth %d", i)
		id = child.ID
	}
	files, err := repo.ListFilesByTree(ctx, id)
	s.Require().NoError(err)
	s.Require().Len(files, 1)
	s.Equal("bottom.txt", files[0].Name)
}

// TestTreeReads_EmptyTree: the empty tree is an ordinary row (the root of a
// commit that removed everything, or an empty directory) with an empty
// listing and the hash of no entries.
func (s *BranchRepositorySuite) TestTreeReads_EmptyTree() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	rootID, rootHash := seedFxTree(s.T(), s.db, 1, &fxDir{})
	s.Equal(treestore.EmptyTreeHash, rootHash)
	var entries []byte
	s.Require().NoError(s.db.QueryRow(`SELECT entries FROM trees WHERE id = $1`, rootID).Scan(&entries))
	s.Equal(treestore.EmptyListing, entries)

	root, err := repo.GetTreeNode(ctx, rootID)
	s.Require().NoError(err)
	s.Equal(treestore.EmptyTreeHash, root.Hash)
	children, err := repo.ListTreeChildren(ctx, rootID)
	s.Require().NoError(err)
	s.Empty(children)
	files, err := repo.ListFilesByTree(ctx, rootID)
	s.Require().NoError(err)
	s.Empty(files)
	byTrees, err := repo.ListFilesByTrees(ctx, []int64{rootID})
	s.Require().NoError(err)
	s.Empty(byTrees)
	dirs, err := repo.ListTreeChildrenByTrees(ctx, []int64{rootID})
	s.Require().NoError(err)
	s.Empty(dirs)

	parentID, _ := seedFxTree(s.T(), s.db, 1, &fxDir{dirs: []*fxDir{{name: "nothing"}}})
	empty, err := repo.GetTreeChildByName(ctx, parentID, "nothing")
	s.Require().NoError(err)
	s.Equal(rootID, empty.ID, "the project's one empty tree")
}

// TestTreeReads_WideDirectory reads a directory of 10,000 entries: a lookup
// by name decodes one restart group, the listing round-trips in full.
func (s *BranchRepositorySuite) TestTreeReads_WideDirectory() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	wide := &fxDir{}
	for i := 0; i < 9990; i++ {
		wide.files = append(wide.files, fxFile{name: fmt.Sprintf("f%05d.txt", i), chunks: []string{fmt.Sprintf("c%d", i%50)}})
	}
	for i := 0; i < 10; i++ {
		wide.dirs = append(wide.dirs, &fxDir{name: fmt.Sprintf("g%02d", i), files: []fxFile{{name: "x", chunks: []string{fmt.Sprintf("g%d", i)}}}})
	}
	rootID, _ := seedFxTree(s.T(), s.db, 1, wide)
	files, err := repo.ListFilesByTree(ctx, rootID)
	s.Require().NoError(err)
	s.Require().Len(files, 9990)
	for i, f := range files {
		s.Require().Equal(fmt.Sprintf("f%05d.txt", i), f.Name)
		s.Require().Len(f.Chunks, 1)
	}
	for _, name := range []string{"g00", "g05", "g09"} {
		child, err := repo.GetTreeChildByName(ctx, rootID, name)
		s.Require().NoError(err)
		s.Equal(name, child.Name)
	}
	_, err = repo.GetTreeChildByName(ctx, rootID, "f05000.txt")
	requireRecordNotFound(s.T(), err)
	children, err := repo.ListTreeChildren(ctx, rootID)
	s.Require().NoError(err)
	s.Len(children, 10)
}

func (s *BranchRepositorySuite) TestTreeReads_CorruptListing() {
	ctx := context.Background()
	repo := NewBranchRepository(s.db)
	rootID, _ := seedFxTree(s.T(), s.db, 1, &fxDir{files: []fxFile{{name: "a", chunks: []string{"a"}}}, dirs: []*fxDir{{name: "d", files: []fxFile{{name: "b", chunks: []string{"b"}}}}}})
	_, err := s.db.Exec(`UPDATE trees SET entries = '\x01ff' WHERE id = $1`, rootID)
	s.Require().NoError(err)
	_, err = repo.ListTreeChildren(ctx, rootID)
	s.Require().Error(err)
	_, err = repo.ListFilesByTrees(ctx, []int64{rootID})
	s.Require().Error(err)
	_, err = repo.GetTreeChildByName(ctx, rootID, "d")
	s.Require().Error(err)
	_, err = s.db.Exec(`UPDATE trees SET entries = '\x09' WHERE id = $1`, rootID)
	s.Require().NoError(err)
	_, err = repo.GetTreeChildByName(ctx, rootID, "d")
	requireInternal(s.T(), err, "unsupported listing version")
}

// requireInternal checks the internal message of a domain error.
func requireInternal(t *testing.T, err error, contains string) {
	t.Helper()
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Contains(t, domErr.InternalMessage, contains)
}

// --- writes ----------------------------------------------------------------

// pushReq builds a request for project/branch on top of parent (nil for a
// root commit) from nodes and files, hashing the rebuilt nodes.
func pushReq(projectID, branchID snow.ID, commit int64, parent *snow.ID, message string, nodes []treetest.Node, files []treetest.File) usecase.ApplyPushRequest {

	return usecase.ApplyPushRequest{
		ProjectID:  projectID,
		BranchID:   branchID,
		CommitID:   snow.ID(commit),
		CommitHash: treehash.CommitHash(nodes[0].Hash, nil, message),
		ParentID:   parent,
		UserID:     snow.ID(1),
		Message:    message,
		Dirs:       treetest.Dirs(nodes, files),
	}
}

func (s *PushRepositorySuite) pushChunks(projectID snow.ID, data ...string) []domain.Hash {
	var refs []usecase.ChunkRef
	var hashes []domain.Hash
	for _, d := range data {
		h, size, _ := chunkRow(s.T(), d)
		refs = append(refs, usecase.ChunkRef{Hash: h, SizeBytes: size})
		hashes = append(hashes, h)
	}
	s.Require().NoError(NewPushRepository(s.db).InsertChunksIfNotExist(context.Background(), projectID, refs))
	return hashes
}

func fileRow(name string, tree int64, size int64, chunks ...domain.Hash) treetest.File {
	return treetest.File{Name: name, Mode: 0o644, SizeBytes: size, Encoding: "raw", Hash: treehash.FileHash(chunks), TreeID: tree, ChunkHashes: chunks}
}

func (s *PushRepositorySuite) commitTree(branchRepo *BranchRepository, commit int64) int64 {
	c, err := branchRepo.GetCommit(context.Background(), snow.ID(commit))
	s.Require().NoError(err)
	return c.TreeID
}

// TestApplyPush_KeptDirectoryIsReused: a directory the change does not touch
// is carried over from the rebuilt parent's base listing and costs no row; a
// base the project does not store is an internal error, never a silent
// re-create.
func (s *PushRepositorySuite) TestApplyPush_KeptDirectoryIsReused() {
	ctx := context.Background()
	repo, branchRepo, projectID, branchID := s.newPushTestEnv()
	c := s.pushChunks(projectID, "lib", "app", "app 2")
	root := treetest.Node{ID: 1, Name: "root", Mode: 0o444}
	nodes := []treetest.Node{root,
		{ID: 2, Name: "lib", Mode: 0o444, ParentID: ptr(int64(1))},
		{ID: 3, Name: "app", Mode: 0o444, ParentID: ptr(int64(1))}}
	s.Require().NoError(repo.ApplyPush(ctx, pushReq(projectID, branchID, 1, nil, "one", nodes,
		[]treetest.File{fileRow("l.txt", 2, 3, c[0]), fileRow("a.txt", 3, 3, c[1])})))
	first := s.commitTree(branchRepo, 1)
	lib, err := branchRepo.GetTreeChildByName(ctx, first, "lib")
	s.Require().NoError(err)
	app, err := branchRepo.GetTreeChildByName(ctx, first, "app")
	s.Require().NoError(err)

	var before int
	s.Require().NoError(s.db.QueryRow(`SELECT COUNT(*) FROM trees`).Scan(&before))
	changed := fileRow("a.txt", 3, 5, c[2])
	appHash := treehash.TreeHash([]treehash.FileEntry{{Name: "a.txt", Mode: 0o644, Hash: changed.Hash}}, nil)
	rootHash := treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "app", Hash: appHash}, {Name: "lib", Hash: lib.Hash}})
	kept := []treetest.Node{{ID: 1, Name: "root", Mode: 0o444, Base: first, Hash: rootHash},
		{ID: 3, Name: "app", Mode: 0o444, ParentID: ptr(int64(1)), Base: app.ID, Hash: appHash}}
	s.Require().NoError(repo.ApplyPush(ctx, pushReq(projectID, branchID, 2, ptr(snow.ID(1)), "two", kept, []treetest.File{changed})))
	var after int
	s.Require().NoError(s.db.QueryRow(`SELECT COUNT(*) FROM trees`).Scan(&after))
	s.Equal(before+2, after, "a new root and app; lib is reused")
	second := s.commitTree(branchRepo, 2)
	lib2, err := branchRepo.GetTreeChildByName(ctx, second, "lib")
	s.Require().NoError(err)
	s.Equal(lib.ID, lib2.ID)

	// A base the project does not store.
	missing := []treetest.Node{{ID: 1, Name: "root", Mode: 0o444, Base: 999999, Hash: domain.Hash{7}}}
	err = repo.ApplyPush(ctx, pushReq(projectID, branchID, 3, ptr(snow.ID(2)), "three", missing, nil))
	requireInternal(s.T(), err, "base tree 999999")
	s.Equal(snow.ID(2), *getBranch(s.T(), branchRepo, projectID, branchID).CommitID)

	// A base of another project is not this project's either.
	other := seedProject(s.T(), s.q, 1, "other")
	otherBranch := seedBranch(s.T(), s.db, other, "main", sql.NullInt64{})
	s.pushChunks(other, "app 2")
	err = repo.ApplyPush(ctx, pushReq(other, otherBranch, 4, nil, "foreign", kept, []treetest.File{changed}))
	requireInternal(s.T(), err, "not stored in the project")
}

// TestApplyPush_RejectsAMislabelledTree: a rebuilt directory is stored under
// the hash of what it lists, never under a hash the request claims.
func (s *PushRepositorySuite) TestApplyPush_RejectsAMislabelledTree() {
	ctx := context.Background()
	repo, _, projectID, branchID := s.newPushTestEnv()
	c := s.pushChunks(projectID, "x")
	req := pushReq(projectID, branchID, 1, nil, "bad", []treetest.Node{{ID: 1, Name: "root", Mode: 0o444}},
		[]treetest.File{fileRow("x", 1, 1, c[0])})
	req.Dirs[0].Hash = domain.Hash{1}
	requireInternal(s.T(), repo.ApplyPush(ctx, req), "hashes to")

	for _, broken := range [][]treetest.Node{
		nil,
		{{ID: 1, Name: "root", ParentID: ptr(int64(9))}},
		{{ID: 1, Name: "root"}, {ID: 1, Name: "dup", ParentID: ptr(int64(1))}},
		{{ID: 1, Name: "root"}, {ID: 2, Name: "a", ParentID: ptr(int64(9))}},
		{{ID: 1, Name: "root"}, {ID: 2, Name: "b"}},
		{{ID: 1, Name: "root"}, {ID: 2, Name: "c", ParentID: ptr(int64(3))}, {ID: 3, Name: "d", ParentID: ptr(int64(2))}},
	} {
		req := usecase.ApplyPushRequest{ProjectID: projectID, BranchID: branchID, CommitID: 2, UserID: 1, Dirs: treetest.Dirs(broken, nil)}
		s.Require().Error(repo.ApplyPush(ctx, req))
	}
	removesNothing := usecase.ApplyPushRequest{ProjectID: projectID, CommitID: 3, UserID: 1,
		Dirs: treetest.Dirs([]treetest.Node{{ID: 1, Name: "root", Removed: []string{"x"}}}, nil)}
	requireInternal(s.T(), repo.ApplyPush(ctx, removesNothing), `deleted "x" is not in the listing`)
}

// TestApplyPush_FirstStoredWins: a content keeps the size it was first stored
// with; a tree hash keeps the listing first stored under it, whatever later
// pushes claim for what the hash does not cover.
func (s *PushRepositorySuite) TestApplyPush_FirstStoredWins() {
	ctx := context.Background()
	repo, branchRepo, projectID, branchID := s.newPushTestEnv()
	c := s.pushChunks(projectID, "payload")
	rootOnly := []treetest.Node{{ID: 1, Name: "root", Mode: 0o444}}
	f := fileRow("p.bin", 1, 7, c[0])
	f.IsBinary, f.Encoding = false, "raw"
	s.Require().NoError(repo.ApplyPush(ctx, pushReq(projectID, branchID, 1, nil, "one", rootOnly, []treetest.File{f})))

	// Same tree hash (name, mode class, file hash), other uncovered attributes.
	g := f
	g.Mode, g.SizeBytes, g.IsBinary, g.Encoding = 0, 99, true, "zstd"
	s.Require().NoError(repo.ApplyPush(ctx, pushReq(projectID, branchID, 2, ptr(snow.ID(1)), "two", rootOnly, []treetest.File{g})))
	s.Equal(s.commitTree(branchRepo, 1), s.commitTree(branchRepo, 2), "one tree")
	files := getFilesByTree(s.T(), branchRepo, s.commitTree(branchRepo, 2))
	s.Require().Len(files, 1)
	s.Equal(0o644, files[0].Mode)
	s.Equal(int64(7), files[0].SizeBytes)
	s.False(files[0].IsBinary)
	s.Equal("raw", files[0].Encoding)

	// A new tree listing the stored content: its own entry attributes, the
	// content's stored size.
	h := g
	h.Name = "copy.bin"
	s.Require().NoError(repo.ApplyPush(ctx, pushReq(projectID, branchID, 3, ptr(snow.ID(2)), "three", rootOnly, []treetest.File{f, h})))
	files = getFilesByTree(s.T(), branchRepo, s.commitTree(branchRepo, 3))
	s.Require().Len(files, 2)
	s.Equal("copy.bin", files[0].Name)
	s.Equal(int64(7), files[0].SizeBytes)
	s.True(files[0].IsBinary)
	s.Equal("zstd", files[0].Encoding)
	s.Equal(0, files[0].Mode)
	var contents, links int
	s.Require().NoError(s.db.QueryRow(`SELECT COUNT(*) FROM file_contents`).Scan(&contents))
	s.Require().NoError(s.db.QueryRow(`SELECT COUNT(*) FROM content_chunks`).Scan(&links))
	s.Equal(1, contents)
	s.Equal(1, links, "chunk rows only for the content that was new")
}

// TestApplyPushAll_LaterCommitRepeatsEarlierTree: a rebase writes its commits
// together, each built on the target head, and a later one may store a
// directory an earlier one stores: it is stored once.
func (s *PushRepositorySuite) TestApplyPushAll_LaterCommitRepeatsEarlierTree() {
	ctx := context.Background()
	repo, branchRepo, projectID, branchID := s.newPushTestEnv()
	c := s.pushChunks(projectID, "lib", "app", "new", "more")
	s.Require().NoError(repo.ApplyPush(ctx, pushReq(projectID, branchID, 1, nil, "seed", []treetest.Node{{ID: 1, Name: "root", Mode: 0o444},
		{ID: 2, Name: "lib", Mode: 0o444, ParentID: ptr(int64(1))}},
		[]treetest.File{fileRow("l", 2, 3, c[0]), fileRow("a", 1, 3, c[1])})))
	head := s.commitTree(branchRepo, 1)
	lib, err := branchRepo.GetTreeChildByName(ctx, head, "lib")
	s.Require().NoError(err)
	appFile := fileRow("a", 1, 3, c[1])

	// Both commits add new/ (the same tree) on the head; the second also
	// adds a root file.
	newFile := fileRow("n", 2, 3, c[2])
	newHash := treehash.TreeHash([]treehash.FileEntry{{Name: "n", Mode: 0o644, Hash: newFile.Hash}}, nil)
	more := fileRow("m", 1, 4, c[3])
	rootOne := treehash.TreeHash([]treehash.FileEntry{{Name: "a", Mode: 0o644, Hash: appFile.Hash}},
		[]treehash.TreeEntry{{Name: "lib", Hash: lib.Hash}, {Name: "new", Hash: newHash}})
	rootTwo := treehash.TreeHash([]treehash.FileEntry{{Name: "a", Mode: 0o644, Hash: appFile.Hash}, {Name: "m", Mode: 0o644, Hash: more.Hash}},
		[]treehash.TreeEntry{{Name: "lib", Hash: lib.Hash}, {Name: "new", Hash: newHash}})
	one := pushReq(projectID, 0, 2, ptr(snow.ID(1)), "one", []treetest.Node{{ID: 1, Name: "root", Mode: 0o444, Base: head, Hash: rootOne},
		{ID: 2, Name: "new", Mode: 0o444, ParentID: ptr(int64(1))}}, []treetest.File{newFile})
	two := pushReq(projectID, branchID, 3, ptr(snow.ID(2)), "two", []treetest.Node{{ID: 1, Name: "root", Mode: 0o444, Base: head, Hash: rootTwo},
		{ID: 2, Name: "new", Mode: 0o444, ParentID: ptr(int64(1))}}, []treetest.File{newFile, more})
	var before int
	s.Require().NoError(s.db.QueryRow(`SELECT COUNT(*) FROM trees`).Scan(&before))
	s.Require().NoError(repo.ApplyPushAll(ctx, []usecase.ApplyPushRequest{one, two}))
	var after int
	s.Require().NoError(s.db.QueryRow(`SELECT COUNT(*) FROM trees`).Scan(&after))
	s.Equal(before+3, after, "two roots and new/ once")
	s.Equal(snow.ID(3), *getBranch(s.T(), branchRepo, projectID, branchID).CommitID)
	new1, err := branchRepo.GetTreeChildByName(ctx, s.commitTree(branchRepo, 2), "new")
	s.Require().NoError(err)
	new2, err := branchRepo.GetTreeChildByName(ctx, s.commitTree(branchRepo, 3), "new")
	s.Require().NoError(err)
	s.Equal(new1.ID, new2.ID)
	lib2, err := branchRepo.GetTreeChildByName(ctx, s.commitTree(branchRepo, 3), "lib")
	s.Require().NoError(err)
	s.Equal(lib.ID, lib2.ID, "lib is carried over from the head")

	other := seedProject(s.T(), s.q, 1, "other")
	mixed := one
	mixed.ProjectID = other
	requireInternal(s.T(), repo.ApplyPushAll(ctx, []usecase.ApplyPushRequest{two, mixed}), "several projects")
}

// TestApplyPush_EmptyRoot: a commit that removes everything stores the empty
// tree as its root.
func (s *PushRepositorySuite) TestApplyPush_EmptyRoot() {
	ctx := context.Background()
	repo, branchRepo, projectID, branchID := s.newPushTestEnv()
	s.Require().NoError(repo.ApplyPush(ctx, pushReq(projectID, branchID, 1, nil, "empty", []treetest.Node{{ID: 1, Name: "root", Mode: 0o444}}, nil)))
	root := getTreeNode(s.T(), branchRepo, s.commitTree(branchRepo, 1))
	s.Equal(treestore.EmptyTreeHash, root.Hash)
	s.Empty(getFilesByTree(s.T(), branchRepo, root.ID))
}

// --- concurrency -----------------------------------------------------------

// barrierDBTX holds every transaction that reaches a statement starting with
// prefix until parties transactions have reached it (first attempt only), so
// their inserts of the same keys really overlap.
type barrierDBTX struct {
	inner   sqlcPostgres.DBTX
	prefix  string
	barrier *sync.WaitGroup
	once    *sync.Once
}

func (b *barrierDBTX) wait(query string) {
	if !strings.Contains(query, b.prefix) {
		return
	}
	b.once.Do(func() {
		b.barrier.Done()
		done := make(chan struct{})
		go func() { b.barrier.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
	})
}

func (b *barrierDBTX) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	b.wait(query)
	return b.inner.ExecContext(ctx, query, args...)
}

func (b *barrierDBTX) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return b.inner.PrepareContext(ctx, query)
}

func (b *barrierDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	b.wait(query)
	return b.inner.QueryContext(ctx, query, args...)
}

func (b *barrierDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	b.wait(query)
	return b.inner.QueryRowContext(ctx, query, args...)
}

// TestApplyPush_ConcurrentPushesStoreOneTree: pushes on separate connections
// that create the same new contents and trees at the same moment (held at
// the statement by a barrier) all succeed, and every hash is stored once.
func (s *PushRepositorySuite) TestApplyPush_ConcurrentPushesStoreOneTree() {
	for _, prefix := range []string{"-- name: FileContentUpsertMany", "-- name: TreeInsertMany", "-- name: TreeResolveOrAllocate", "-- name: TreeListingsForProject"} {
		s.Run(prefix, func() {
			db, q := newTestDB(s.T())
			ctx := context.Background()
			const pushers = 4
			projectID := seedProject(s.T(), q, 1, "race")
			seedUser(s.T(), q, "pusher", "pusher@example.com", sql.NullString{})
			var refs []usecase.ChunkRef
			var hashes []domain.Hash
			for _, d := range []string{"shared a", "shared b", "lib"} {
				h, size, _ := chunkRow(s.T(), d)
				refs = append(refs, usecase.ChunkRef{Hash: h, SizeBytes: size})
				hashes = append(hashes, h)
			}
			s.Require().NoError(NewPushRepository(db).InsertChunksIfNotExist(ctx, projectID, refs))
			// Held at the base listing read, every push changes one stored
			// root holding seed.
			var base int64
			seed := fileRow("seed", 1, 8, hashes[1])
			if prefix == "-- name: TreeListingsForProject" {
				seedBranchID := seedBranch(s.T(), db, projectID, "seed", sql.NullInt64{})
				s.Require().NoError(NewPushRepository(db).ApplyPush(ctx, pushReq(projectID, seedBranchID, 99, nil, "seed",
					[]treetest.Node{{ID: 1, Name: "root", Mode: 0o444}}, []treetest.File{seed})))
				commit, err := NewBranchRepository(db).GetCommit(ctx, 99)
				s.Require().NoError(err)
				base = commit.TreeID
			}

			var barrier sync.WaitGroup
			barrier.Add(pushers)
			var attempts atomic.Int64
			errs := make(chan error, pushers)
			for i := 0; i < pushers; i++ {
				branch := seedBranch(s.T(), db, projectID, fmt.Sprintf("b%d", i), sql.NullInt64{})
				repo := NewPushRepository(db)
				once := &sync.Once{}
				repo.wrapTx = func(inner sqlcPostgres.DBTX) sqlcPostgres.DBTX {
					attempts.Add(1)
					return &barrierDBTX{inner: inner, prefix: prefix, barrier: &barrier, once: once}
				}
				// Every push stores the same lib/ and shared/ trees and
				// contents, plus a root of its own.
				nodes := []treetest.Node{{ID: 1, Name: "root", Mode: 0o444},
					{ID: 2, Name: "shared", Mode: 0o444, ParentID: ptr(int64(1))},
					{ID: 3, Name: "lib", Mode: 0o444, ParentID: ptr(int64(2))}}
				files := []treetest.File{fileRow("a", 2, 8, hashes[0]), fileRow("b", 2, 8, hashes[1]), fileRow("l", 3, 3, hashes[2]),
					fileRow(fmt.Sprintf("own%d", i), 1, 8, hashes[0])}
				if base != 0 {
					// The root keeps seed from its base listing.
					own := files[3]
					lib := treehash.TreeHash([]treehash.FileEntry{{Name: "l", Mode: 0o644, Hash: files[2].Hash}}, nil)
					shared := treehash.TreeHash([]treehash.FileEntry{{Name: "a", Mode: 0o644, Hash: files[0].Hash}, {Name: "b", Mode: 0o644, Hash: files[1].Hash}},
						[]treehash.TreeEntry{{Name: "lib", Hash: lib}})
					nodes[0].Base = base
					nodes[0].Hash = treehash.TreeHash([]treehash.FileEntry{{Name: own.Name, Mode: 0o644, Hash: own.Hash}, {Name: "seed", Mode: 0o644, Hash: seed.Hash}},
						[]treehash.TreeEntry{{Name: "shared", Hash: shared}})
				}
				req := pushReq(projectID, branch, int64(100+i), nil, fmt.Sprintf("push %d", i), nodes, files)
				go func() { errs <- repo.ApplyPush(ctx, req) }()
			}
			for i := 0; i < pushers; i++ {
				s.Require().NoError(<-errs)
			}
			var trees, contents, links int
			s.Require().NoError(db.QueryRow(`SELECT COUNT(*) FROM trees`).Scan(&trees))
			s.Require().NoError(db.QueryRow(`SELECT COUNT(*) FROM file_contents`).Scan(&contents))
			s.Require().NoError(db.QueryRow(`SELECT COUNT(*) FROM content_chunks`).Scan(&links))
			seeded := 0
			if base != 0 {
				seeded = 1
			}
			s.Equal(2+pushers+seeded, trees, "shared, lib and one root per push (and the seed root)")
			s.Equal(3, contents)
			s.Equal(3, links)
			branchRepo := NewBranchRepository(db)
			var libID int64
			for i := 0; i < pushers; i++ {
				commit, err := branchRepo.GetCommit(ctx, snow.ID(100+i))
				s.Require().NoError(err)
				shared, err := branchRepo.GetTreeChildByName(ctx, commit.TreeID, "shared")
				s.Require().NoError(err)
				lib, err := branchRepo.GetTreeChildByName(ctx, shared.ID, "lib")
				s.Require().NoError(err)
				if libID == 0 {
					libID = lib.ID
				}
				s.Equal(libID, lib.ID)
				files, err := branchRepo.ListFilesByTree(ctx, lib.ID)
				s.Require().NoError(err)
				s.Require().Len(files, 1)
				s.Require().Len(files[0].Chunks, 1)
			}
			s.T().Logf("%s: %d transaction attempts for %d pushes", prefix, attempts.Load(), pushers)
		})
	}
}

// TestApplyPush_ConcurrentTreeRetriesAreBounded: a push that keeps losing the
// race is refused with a conflict instead of retrying forever.
func (s *PushRepositorySuite) TestApplyPush_ConcurrentTreeRetriesAreBounded() {
	ctx := context.Background()
	repo, _, projectID, branchID := s.newPushTestEnv()
	c := s.pushChunks(projectID, "x")
	req := pushReq(projectID, branchID, 1, nil, "lose", []treetest.Node{{ID: 1, Name: "root", Mode: 0o444}}, []treetest.File{fileRow("x", 1, 1, c[0])})
	attempts := 0
	repo.wrapTx = func(inner sqlcPostgres.DBTX) sqlcPostgres.DBTX {
		attempts++
		return &losingDBTX{DBTX: inner}
	}
	err := repo.ApplyPush(ctx, req)
	s.Require().True(domain.IsErrorConflict(err), "got %v", err)
	s.Equal(maxTreeWriteAttempts, attempts)

	imp := req
	imp.Origin = "git:abc"
	attempts = 0
	_, err = repo.ApplyImport(ctx, imp)
	s.Require().True(domain.IsErrorConflict(err), "got %v", err)
	s.False(errors.Is(err, treestore.ErrConcurrentTree))
	s.Equal(maxTreeWriteAttempts, attempts)

	repo.wrapTx = nil
	commit, err := repo.ApplyImport(ctx, imp)
	s.Require().NoError(err)
	s.Equal(snow.ID(1), commit.ID)
}

// losingDBTX answers every tree insert with "nothing inserted", as if another
// transaction always stored the trees first.
type losingDBTX struct{ sqlcPostgres.DBTX }

func (l *losingDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "-- name: TreeInsertMany") {
		return l.DBTX.QueryContext(ctx, "SELECT 1::bigint WHERE false")
	}
	return l.DBTX.QueryContext(ctx, query, args...)
}
