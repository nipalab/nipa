package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/treestore/treetest"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

func newPushTestEnv(t *testing.T) (*PushRepository, *BranchRepository, *sql.DB, snow.ID, snow.ID) {
	t.Helper()
	db, q := newSQLiteTestDB(t)
	projectID := seedProject(t, q, 1, "push-project")
	branchID := seedBranch(t, db, projectID, "main", sql.NullInt64{})
	seedUser(t, q, "pusher", "pusher@example.com", sql.NullString{})
	return NewPushRepository(db), NewBranchRepository(db), db, projectID, branchID
}

func chunkRow(t *testing.T, data string) (domain.Hash, int64, domain.Hash) {
	t.Helper()
	sum := chunker.Sum([]byte(data))
	fileHash := treehash.FileHash([]domain.Hash{sum})
	return sum, int64(len(data)), fileHash
}

func TestPushRepositorySQLite_FirstPush(t *testing.T) {
	ctx := context.Background()
	repo, branchRepo, _, projectID, branchID := newPushTestEnv(t)

	chunkHash, size, fileHash := chunkRow(t, "hello world")
	// Nodes carry the hashes of their content: reads share rows between nodes
	// of one hash.
	assetsHash := treehash.TreeHash([]treehash.FileEntry{{Name: "logo.bin", Mode: 0o644, Hash: fileHash}}, nil)
	rootHash := treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "assets", Hash: assetsHash}})
	commitID := snow.ID(12345)

	require.NoError(t, repo.InsertChunksIfNotExist(ctx, projectID, []usecase.ChunkRef{{Hash: chunkHash, SizeBytes: size}}))
	err := repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID:  projectID,
		BranchID:   branchID,
		CommitID:   commitID,
		CommitHash: treehash.CommitHash(treehash.TreeHash(nil, nil), nil, "first"),
		UserID:     snow.ID(1),
		Message:    "first commit",
		Dirs: treetest.Dirs([]treetest.Node{
			{ID: 1, Hash: rootHash, Name: "root", Mode: 0o444},
			{ID: 2, Hash: assetsHash, Name: "assets", Mode: 0o444, ParentID: ptr(int64(1))},
		}, []treetest.File{
			{Name: "logo.bin", Mode: 0o644, SizeBytes: size, IsBinary: true, Hash: fileHash, TreeID: 2, ChunkHashes: []domain.Hash{chunkHash}},
		}),
	})
	require.NoError(t, err)

	branch := getBranch(t, branchRepo, projectID, branchID)
	require.NotNil(t, branch.CommitID)
	commit, err := branchRepo.GetCommit(ctx, *branch.CommitID)
	require.NoError(t, err)
	require.Equal(t, commitID, commit.ID)
	require.Equal(t, "first commit", commit.Message)
	require.Nil(t, commit.Parent1ID)

	root := getTreeNode(t, branchRepo, commit.TreeID)
	require.Equal(t, "root", root.Name)
	children := getTreeChildren(t, branchRepo, root.ID)
	require.Len(t, children, 1)
	require.Equal(t, "assets", children[0].Name)
	files := getFilesByTree(t, branchRepo, children[0].ID)
	require.Len(t, files, 1)
	require.Equal(t, "logo.bin", files[0].Name)
	require.Equal(t, fileHash, files[0].Hash)
	require.Len(t, files[0].Chunks, 1)
	require.Equal(t, chunkHash, files[0].Chunks[0].Hash)
	require.True(t, files[0].IsBinary)

	meta, err := branchRepo.ListFileMetaByTree(ctx, children[0].ID)
	require.NoError(t, err)
	require.Len(t, meta, 1)
	require.Equal(t, "logo.bin", meta[0].Name)
	require.Equal(t, fileHash, meta[0].Hash)
	require.True(t, meta[0].IsBinary)
	require.Empty(t, meta[0].Chunks, "the metadata listing must not load chunks")

	entries, err := branchRepo.ListTreeEntries(ctx, root.ID)
	require.NoError(t, err)
	require.Equal(t, []domain.TreeEntry{{Name: "assets", IsDir: true, Mode: 0o444, ID: children[0].ID, Hash: children[0].Hash}}, entries)
	_, err = branchRepo.ListTreeEntries(ctx, 999999)
	require.True(t, domain.IsErrorNotFound(err), "%v", err)

	none, err := branchRepo.ListFileMetaByTree(ctx, 999999)
	require.NoError(t, err)
	require.Empty(t, none)
}

func TestPushRepositorySQLite_IncrementalPushKeepsOldCommitReadable(t *testing.T) {
	ctx := context.Background()
	repo, branchRepo, _, projectID, branchID := newPushTestEnv(t)

	ch1, sz1, fh1 := chunkRow(t, "alpha")
	ch2, sz2, fh2 := chunkRow(t, "beta")
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, projectID, []usecase.ChunkRef{{Hash: ch1, SizeBytes: sz1}}))
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, projectID, []usecase.ChunkRef{{Hash: ch2, SizeBytes: sz2}}))

	d1Hash1 := treehash.TreeHash([]treehash.FileEntry{{Name: "a.txt", Mode: 0o644, Hash: fh1}}, nil)
	d1Hash2 := treehash.TreeHash([]treehash.FileEntry{{Name: "a.txt", Mode: 0o644, Hash: fh2}}, nil)
	d2Hash := treehash.TreeHash([]treehash.FileEntry{{Name: "keep.txt", Mode: 0o644, Hash: fh1}}, nil)
	rootHash1 := treehash.TreeHash(nil, []treehash.TreeEntry{
		{Name: "d1", Hash: d1Hash1},
		{Name: "d2", Hash: d2Hash},
	})
	rootHash2 := treehash.TreeHash(nil, []treehash.TreeEntry{
		{Name: "d1", Hash: d1Hash2},
		{Name: "d2", Hash: d2Hash},
	})

	require.NoError(t, repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID: projectID, BranchID: branchID, CommitID: snow.ID(1), UserID: snow.ID(1), Message: "c1",
		CommitHash: treehash.CommitHash(rootHash1, nil, "c1"),
		Dirs: treetest.Dirs([]treetest.Node{
			{ID: 1, Hash: rootHash1, Name: "root", Mode: 0o444},
			{ID: 2, Hash: d1Hash1, Name: "d1", Mode: 0o444, ParentID: ptr(int64(1))},
			{ID: 3, Hash: d2Hash, Name: "d2", Mode: 0o444, ParentID: ptr(int64(1))},
		}, []treetest.File{
			{Name: "a.txt", Mode: 0o644, SizeBytes: sz1, Hash: fh1, TreeID: 2, ChunkHashes: []domain.Hash{ch1}},
			{Name: "keep.txt", Mode: 0o644, SizeBytes: sz1, IsBinary: true, Hash: fh1, TreeID: 3, ChunkHashes: []domain.Hash{ch1}},
		}),
	}))

	require.NoError(t, repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID: projectID, BranchID: branchID, CommitID: snow.ID(2), UserID: snow.ID(1), Message: "c2",
		CommitHash: treehash.CommitHash(rootHash2, nil, "c2"),
		Dirs: treetest.Dirs([]treetest.Node{
			// d2 is untouched: carried over from commit 1's root listing.
			{ID: 1, Hash: rootHash2, Name: "root", Mode: 0o444, Base: firstRoot(t, branchRepo)},
			{ID: 2, Hash: d1Hash2, Name: "d1", Mode: 0o444, ParentID: ptr(int64(1))},
		}, []treetest.File{
			{Name: "a.txt", Mode: 0o644, SizeBytes: sz2, Hash: fh2, TreeID: 2, ChunkHashes: []domain.Hash{ch2}},
		}),
	}))

	// Old commit must still be readable after the branch moved.
	commit1, err := branchRepo.GetCommit(ctx, snow.ID(1))
	require.NoError(t, err)
	require.Equal(t, "c1", commit1.Message)
	oldRoot := getTreeNode(t, branchRepo, commit1.TreeID)
	oldD1 := getTreeChildByName(t, branchRepo, oldRoot.ID, "d1")
	require.Len(t, getFilesByTree(t, branchRepo, oldD1.ID), 1)

	// New head sees both the rewritten and the retained files.
	branch := getBranch(t, branchRepo, projectID, branchID)
	commit2, err := branchRepo.GetCommit(ctx, *branch.CommitID)
	require.NoError(t, err)
	root := getTreeNode(t, branchRepo, commit2.TreeID)
	d1 := getTreeChildByName(t, branchRepo, root.ID, "d1")
	files := getFilesByTree(t, branchRepo, d1.ID)
	require.Len(t, files, 1)
	require.Equal(t, "a.txt", files[0].Name)
	require.Equal(t, fh2, files[0].Hash)
	d2 := getTreeChildByName(t, branchRepo, root.ID, "d2")
	keep := getFilesByTree(t, branchRepo, d2.ID)
	require.Len(t, keep, 1)
	require.Equal(t, "keep.txt", keep[0].Name)
	require.Equal(t, fh1, keep[0].Hash)
}

// firstRoot is the root tree of commit 1.
func firstRoot(t *testing.T, branchRepo *BranchRepository) int64 {
	t.Helper()
	commit, err := branchRepo.GetCommit(context.Background(), snow.ID(1))
	require.NoError(t, err)
	return commit.TreeID
}

func TestPushRepositorySQLite_RemoveAllFiles(t *testing.T) {
	ctx := context.Background()
	repo, branchRepo, _, projectID, branchID := newPushTestEnv(t)

	ch, sz, fh := chunkRow(t, "gone")
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, projectID, []usecase.ChunkRef{{Hash: ch, SizeBytes: sz}}))
	rootHash1 := treehash.TreeHash([]treehash.FileEntry{{Name: "gone.txt", Mode: 0o644, Hash: fh}}, nil)
	require.NoError(t, repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID: projectID, BranchID: branchID, CommitID: snow.ID(1), UserID: snow.ID(1), Message: "c1",
		CommitHash: treehash.CommitHash(rootHash1, nil, "c1"),
		Dirs: treetest.Dirs([]treetest.Node{
			{ID: 1, Hash: rootHash1, Name: "root", Mode: 0o444},
		}, []treetest.File{{Name: "gone.txt", Mode: 0o644, SizeBytes: sz, Hash: fh, TreeID: 1, ChunkHashes: []domain.Hash{ch}}}),
	}))
	require.NoError(t, repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID: projectID, BranchID: branchID, CommitID: snow.ID(2), UserID: snow.ID(1), Message: "c2",
		CommitHash: treehash.CommitHash(treehash.TreeHash(nil, nil), nil, "c2"),
		Dirs: treetest.Dirs([]treetest.Node{
			{ID: 1, Hash: treehash.TreeHash(nil, nil), Name: "root", Mode: 0o444},
		}, nil),
	}))

	branch := getBranch(t, branchRepo, projectID, branchID)
	commit2, err := branchRepo.GetCommit(ctx, *branch.CommitID)
	require.NoError(t, err)
	root := getTreeNode(t, branchRepo, commit2.TreeID)
	require.Empty(t, getFilesByTree(t, branchRepo, root.ID))
}

func TestPushRepositorySQLite_MissingChunkDataRejected(t *testing.T) {
	ctx := context.Background()
	repo, _, _, projectID, branchID := newPushTestEnv(t)

	chunkHash, _, fh := chunkRow(t, "hello")
	err := repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID:  projectID,
		BranchID:   branchID,
		CommitID:   snow.ID(1),
		CommitHash: treehash.CommitHash(treehash.TreeHash(nil, nil), nil, "first"),
		UserID:     snow.ID(1),
		Message:    "first",
		Dirs: treetest.Dirs([]treetest.Node{
			{ID: 1, Hash: treehash.TreeHash(nil, nil), Name: "root", Mode: 0o444},
		}, []treetest.File{{Name: "x", Mode: 0o644, SizeBytes: 5, Hash: fh, TreeID: 1, ChunkHashes: []domain.Hash{chunkHash}}}),
	})
	require.Error(t, err)
	var dErr *domain.Error
	require.ErrorAs(t, err, &dErr)
	require.Equal(t, 400, dErr.Code)
}

func TestPushRepositorySQLite_MergeCommitWithParent2(t *testing.T) {
	ctx := context.Background()
	repo, branchRepo, _, projectID, branchID := newPushTestEnv(t)

	ch, sz, fh := chunkRow(t, "data")
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, projectID, []usecase.ChunkRef{{Hash: ch, SizeBytes: sz}}))
	rootHashA := treehash.TreeHash([]treehash.FileEntry{{Name: "a.txt", Mode: 0o644, Hash: fh}}, nil)
	rootHashB := treehash.TreeHash([]treehash.FileEntry{{Name: "b.txt", Mode: 0o644, Hash: fh}}, nil)

	require.NoError(t, repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID: projectID, BranchID: branchID, CommitID: snow.ID(1), UserID: snow.ID(1), Message: "A",
		CommitHash: treehash.CommitHash(rootHashA, nil, "A"),
		Dirs:       treetest.Dirs([]treetest.Node{{ID: 1, Hash: rootHashA, Name: "root", Mode: 0o444}}, []treetest.File{{Name: "a.txt", Mode: 0o644, SizeBytes: sz, Hash: fh, TreeID: 1, ChunkHashes: []domain.Hash{ch}}}),
	}))

	require.NoError(t, repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID: projectID, BranchID: branchID, CommitID: snow.ID(2), UserID: snow.ID(1), Message: "B",
		CommitHash: treehash.CommitHash(rootHashB, nil, "B"),
		ParentID:   ptr(snow.ID(1)),
		Dirs:       treetest.Dirs([]treetest.Node{{ID: 1, Hash: rootHashB, Name: "root", Mode: 0o444}}, []treetest.File{{Name: "b.txt", Mode: 0o644, SizeBytes: sz, Hash: fh, TreeID: 1, ChunkHashes: []domain.Hash{ch}}}),
	}))

	require.NoError(t, repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID: projectID, BranchID: branchID, CommitID: snow.ID(3), UserID: snow.ID(1), Message: "merge",
		CommitHash: treehash.CommitHash(treehash.TreeHash(nil, nil), []domain.Hash{{1}, {2}}, "merge"),
		ParentID:   ptr(snow.ID(2)),
		ParentID2:  ptr(snow.ID(1)),
		Dirs:       treetest.Dirs([]treetest.Node{{ID: 1, Hash: treehash.TreeHash(nil, nil), Name: "root", Mode: 0o444}}, nil),
	}))

	branch := getBranch(t, branchRepo, projectID, branchID)
	require.NotNil(t, branch.CommitID)
	merge, err := branchRepo.GetCommit(ctx, *branch.CommitID)
	require.NoError(t, err)
	require.Equal(t, snow.ID(3), merge.ID)
	require.NotNil(t, merge.Parent1ID)
	require.Equal(t, snow.ID(2), *merge.Parent1ID)
	require.NotNil(t, merge.Parent2ID)
	require.Equal(t, snow.ID(1), *merge.Parent2ID)

	parentB, err := branchRepo.GetCommit(ctx, snow.ID(2))
	require.NoError(t, err)
	require.Equal(t, "B", parentB.Message)
	rb := getTreeNode(t, branchRepo, parentB.TreeID)
	require.Equal(t, "b.txt", getFilesByTree(t, branchRepo, rb.ID)[0].Name)

	parentA, err := branchRepo.GetCommit(ctx, snow.ID(1))
	require.NoError(t, err)
	require.Equal(t, "A", parentA.Message)
	ra := getTreeNode(t, branchRepo, parentA.TreeID)
	require.Equal(t, "a.txt", getFilesByTree(t, branchRepo, ra.ID)[0].Name)
}

func ptr[T any](v T) *T { return &v }

func getBranch(t *testing.T, repo *BranchRepository, projectID, branchID snow.ID) *domain.Branch {
	t.Helper()
	b, err := repo.GetByProjectIDAndID(context.Background(), projectID, branchID)
	require.NoError(t, err)
	return b
}

func getTreeNode(t *testing.T, repo *BranchRepository, id int64) *domain.TreeNode {
	t.Helper()
	n, err := repo.GetTreeNode(context.Background(), id)
	require.NoError(t, err)
	return n
}

func getTreeChildren(t *testing.T, repo *BranchRepository, id int64) []*domain.TreeNode {
	t.Helper()
	c, err := repo.ListTreeChildren(context.Background(), id)
	require.NoError(t, err)
	return c
}

func getFilesByTree(t *testing.T, repo *BranchRepository, id int64) []*domain.File {
	t.Helper()
	f, err := repo.ListFilesByTree(context.Background(), id)
	require.NoError(t, err)
	return f
}

func getTreeChildByName(t *testing.T, repo *BranchRepository, parentID int64, name string) *domain.TreeNode {
	t.Helper()
	n, err := repo.GetTreeChildByName(context.Background(), parentID, name)
	require.NoError(t, err)
	return n
}

func TestPushRepositorySQLite_ChunkRowsArePerProject(t *testing.T) {
	ctx := context.Background()
	repo, _, db, projectID, _ := newPushTestEnv(t)
	otherProject := seedProject(t, sqlcSqlite.New(db), 1, "second")

	recorded, recordedSize, _ := chunkRow(t, "recorded")
	other, otherSize, _ := chunkRow(t, "other")
	missing, _, _ := chunkRow(t, "missing")
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, projectID, []usecase.ChunkRef{{Hash: recorded, SizeBytes: recordedSize}}))
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, projectID, []usecase.ChunkRef{{Hash: recorded, SizeBytes: recordedSize}}), "recording twice is idempotent")
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, otherProject, []usecase.ChunkRef{{Hash: other, SizeBytes: otherSize}, {Hash: recorded, SizeBytes: recordedSize}}))

	got, err := repo.ProjectChunkSizes(ctx, projectID, []domain.Hash{recorded, other, missing})
	require.NoError(t, err)
	require.Equal(t, map[domain.Hash]int64{recorded: recordedSize}, got)

	got, err = repo.ProjectChunkSizes(ctx, otherProject, []domain.Hash{recorded, other})
	require.NoError(t, err)
	require.Equal(t, map[domain.Hash]int64{recorded: recordedSize, other: otherSize}, got, "the same hash in another project is its own row")

	var rows, markers int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM chunks WHERE hash = ?`, recorded.Bytes()).Scan(&rows))
	require.Equal(t, 2, rows)
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM project_chunk_uploads WHERE hash = ?`, recorded.Bytes()).Scan(&markers))
	require.Equal(t, 2, markers, "every row gets its project's upload marker")

	got, err = repo.ProjectChunkSizes(ctx, snow.ID(999), []domain.Hash{recorded})
	require.NoError(t, err)
	require.Empty(t, got, "rows are scoped to their project")

	got, err = repo.ProjectChunkSizes(ctx, projectID, nil)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestPushRepositorySQLite_ProjectChunkSizesBatches(t *testing.T) {
	ctx := context.Background()
	repo, _, _, projectID, _ := newPushTestEnv(t)

	total := 2*1000 + 10
	hashes := make([]domain.Hash, 0, total+1)
	want := make(map[domain.Hash]int64, total)
	var rows []usecase.ChunkRef
	for i := 0; i < total; i++ {
		hash, size, _ := chunkRow(t, fmt.Sprintf("chunk-%d-%s", i, strings.Repeat("x", i%7)))
		hashes = append(hashes, hash)
		if i%5 == 0 {
			continue
		}
		rows = append(rows, usecase.ChunkRef{Hash: hash, SizeBytes: size})
		want[hash] = size
	}
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, projectID, rows))
	unknown, _, _ := chunkRow(t, "unknown")
	hashes = append(hashes, unknown)

	got, err := repo.ProjectChunkSizes(ctx, projectID, hashes)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestPushRepositorySQLite_ApplyPushRejectsUnlinkedChunk(t *testing.T) {
	ctx := context.Background()
	repo, _, db, projectID, branchID := newPushTestEnv(t)

	chunkHash, size, fileHash := chunkRow(t, "someone else's content")
	other := seedProject(t, sqlcSqlite.New(db), 1, "owner-of-the-chunk")
	require.NoError(t, repo.InsertChunksIfNotExist(ctx, other, []usecase.ChunkRef{{Hash: chunkHash, SizeBytes: size}}))

	err := repo.ApplyPush(ctx, usecase.ApplyPushRequest{
		ProjectID:  projectID,
		BranchID:   branchID,
		CommitID:   snow.ID(777),
		CommitHash: treehash.CommitHash(treehash.TreeHash(nil, nil), nil, "first"),
		UserID:     snow.ID(1),
		Message:    "first commit",
		Dirs: treetest.Dirs([]treetest.Node{{ID: 1, Hash: treehash.TreeHash(nil, nil), Name: "root", Mode: 0o444}}, []treetest.File{
			{Name: "stolen.bin", Mode: 0o644, SizeBytes: size, IsBinary: true, Hash: fileHash, TreeID: 1, ChunkHashes: []domain.Hash{chunkHash}},
		}),
	})

	require.Error(t, err)
	require.Contains(t, err.Error(), "missing chunk data")
}

func TestPushRepositorySQLite_IdenticalRootCommitInTwoProjects(t *testing.T) {
	ctx := context.Background()
	repo, branchRepo, db, projectA, branchA := newPushTestEnv(t)
	q := sqlcSqlite.New(db)
	projectB := seedProject(t, q, 1, "other-project")
	branchB := seedBranch(t, db, projectB, "main", sql.NullInt64{})

	treeHash := treehash.TreeHash(nil, nil)
	commitHash := treehash.CommitHash(treeHash, nil, "Initial commit")
	push := func(project, branch, commit snow.ID) error {
		return repo.ApplyPush(ctx, usecase.ApplyPushRequest{
			ProjectID:  project,
			BranchID:   branch,
			CommitID:   commit,
			CommitHash: commitHash,
			UserID:     snow.ID(1),
			Message:    "Initial commit",
			Dirs:       treetest.Dirs([]treetest.Node{{ID: 1, Hash: treeHash, Name: "root", Mode: 0o444}}, nil),
		})
	}

	require.NoError(t, push(projectA, branchA, snow.ID(101)))
	require.NoError(t, push(projectB, branchB, snow.ID(102)))

	gotA, err := branchRepo.GetCommitByHash(ctx, projectA, commitHash)
	require.NoError(t, err)
	require.Equal(t, snow.ID(101), gotA.ID)
	gotB, err := branchRepo.GetCommitByHash(ctx, projectB, commitHash)
	require.NoError(t, err)
	require.Equal(t, snow.ID(102), gotB.ID)

	err = push(projectA, branchA, snow.ID(103))
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
}
