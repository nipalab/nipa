package usecase

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
)

func newPushFixture(t *testing.T) (*Push, *MockpermissionUsecase, *MockbranchRepository, *MockpushRepository, context.Context) {
	t.Helper()
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)
	pushRepo := NewMockpushRepository(ctrl)

	node, err := snow.NewNode(1)
	require.NoError(t, err)
	uc := NewPush(perm, repo, pushRepo, node)
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: snow.ID(7)})
	return uc, perm, repo, pushRepo, ctx
}

func chunkAndFileHash(t *testing.T, data string) (domain.Hash, domain.Hash) {
	t.Helper()
	c := chunker.Sum([]byte(data))
	return c, treehash.FileHash([]domain.Hash{c})
}

func TestPush_NoPermission(t *testing.T) {
	uc, perm, _, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(false)

	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", nil, nil, "", "")
	require.Error(t, err)
	var dErr *domain.Error
	require.ErrorAs(t, err, &dErr)
	require.Equal(t, 403, dErr.Code)
}

func TestPush_MissingMessage(t *testing.T) {
	uc, perm, _, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	_, err := uc.Push(ctx, snow.ID(1), "main", "", "  ", nil, nil, "", "")
	require400(t, err, "commit message is required")
}

func TestPush_PathWriteDenied(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	pushRepo := NewMockpushRepository(ctrl)

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	perm.EXPECT().HasPathAccess(gomock.Any(), snow.ID(1), "assets/logo.png", domain.PermissionWrite).Return(true)
	perm.EXPECT().HasPathAccess(gomock.Any(), snow.ID(1), "src/main.go", domain.PermissionWrite).Return(false)

	chunkHash, fileHash := chunkAndFileHash(t, "logo")
	files := []*domain.PushFile{
		{Path: "assets/logo.png", Mode: 0o644, SizeBytes: 5, FileHash: fileHash, ChunkHashes: []domain.Hash{chunkHash}},
		{Path: "src/main.go", Mode: 0o644, SizeBytes: 5, FileHash: fileHash, ChunkHashes: []domain.Hash{chunkHash}},
	}

	node, err := snow.NewNode(1)
	require.NoError(t, err)
	uc := NewPush(perm, repo, pushRepo, node)
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: snow.ID(7)})

	_, err = uc.Push(ctx, snow.ID(1), "main", "", "msg", files, nil, "", "")
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestPush_RemovedPathWriteDenied(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	pushRepo := NewMockpushRepository(ctrl)

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	perm.EXPECT().HasPathAccess(gomock.Any(), snow.ID(1), "src/main.go", domain.PermissionWrite).Return(false)

	node, err := snow.NewNode(1)
	require.NoError(t, err)
	uc := NewPush(perm, repo, pushRepo, node)
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: snow.ID(7)})

	_, err = uc.Push(ctx, snow.ID(1), "main", "", "msg", nil, []string{"src/main.go"}, "", "")
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestPush_InvalidPath(t *testing.T) {
	uc, perm, _, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	ch, _ := chunkAndFileHash(t, "x")
	file := &domain.PushFile{Path: "../escape", Mode: 0o644, FileHash: ch, ChunkHashes: []domain.Hash{ch}}
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", []*domain.PushFile{file}, nil, "", "")
	require400(t, err, "invalid file path")
}

func TestPush_MetadataDirRejected(t *testing.T) {
	for _, p := range []string{".nipa/config", ".NIPA/config", "assets/.Nipa/objects/x", "NIPA~1/config", ".nipa./config"} {
		t.Run(p, func(t *testing.T) {
			uc, perm, _, _, ctx := newPushFixture(t)
			perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

			ch, fh := chunkAndFileHash(t, "x")
			file := &domain.PushFile{Path: p, Mode: 0o644, SizeBytes: 1, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
			_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", []*domain.PushFile{file}, nil, "", "")
			require400(t, err, "reserved for clone metadata")
		})
	}
}

func TestValidateRemovedFiles_AllowsMetadataCleanup(t *testing.T) {
	require.NoError(t, validateRemovedFiles([]string{".nipa/config", "a/.NIPA/x"}, nil))
	require400(t, validateRemovedFiles([]string{"../x"}, nil), "invalid file path")
}

func TestPush_InvalidEncoding(t *testing.T) {
	uc, perm, _, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	ch, fh := chunkAndFileHash(t, "x")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 1, Encoding: "bogus", FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", []*domain.PushFile{file}, nil, "", "")
	require400(t, err, "invalid encoding")
}

func TestPush_MissingEncodingIsRaw(t *testing.T) {
	ch, fh := chunkAndFileHash(t, "x")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 1, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	require.NoError(t, validatePushFiles([]*domain.PushFile{file}))
	require.Equal(t, chunker.EncodingRaw, file.Encoding)
}

func TestPush_EmptyFileAllowed(t *testing.T) {
	file := &domain.PushFile{Path: "empty.txt", Mode: 0o644, FileHash: treehash.FileHash(nil)}
	require.NoError(t, validatePushFiles([]*domain.PushFile{file}))
	require.Equal(t, chunker.EncodingRaw, file.Encoding)
	require.Empty(t, file.ChunkHashes)
}

func TestPush_NonEmptyFileWithoutChunks(t *testing.T) {
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 3, FileHash: treehash.FileHash(nil)}
	err := validatePushFiles([]*domain.PushFile{file})
	require400(t, err, "has no chunks")
}

func TestPush_NegativeSizeRejected(t *testing.T) {
	ch, fh := chunkAndFileHash(t, "x")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: -1, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	err := validatePushFiles([]*domain.PushFile{file})
	require400(t, err, "invalid size")
}

func TestPush_ZeroSizeWithChunksRejected(t *testing.T) {
	ch, fh := chunkAndFileHash(t, "x")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 0, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	err := validatePushFiles([]*domain.PushFile{file})
	require400(t, err, "zero size")
}

func TestPush_FileHashMismatch(t *testing.T) {
	uc, perm, _, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	ch, _ := chunkAndFileHash(t, "x")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 1, FileHash: domain.Hash{9}, ChunkHashes: []domain.Hash{ch}}
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", []*domain.PushFile{file}, nil, "", "")
	require400(t, err, "file hash mismatch")
}

func TestPush_SamePathPushedAndRemoved(t *testing.T) {
	uc, perm, _, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	ch, fh := chunkAndFileHash(t, "x")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 1, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", []*domain.PushFile{file}, []string{"a.txt"}, "", "")
	require400(t, err, "both pushed and removed")
}

func TestPush_BranchNotFound(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(nil, domain.NewErrorRecordNotFound())

	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", nil, nil, "", "")
	require.Error(t, err)
	require.True(t, domain.IsErrorNotFound(err))
}

func TestPush_ProtectedBranch_NoPermission(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", IsProtected: true}, nil)

	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", nil, nil, "", "")
	require.Error(t, err)
	require.True(t, domain.IsErrorNoPermission(err))
	require.Contains(t, err.Error(), "merge request")
}

func TestPush_StaleBaseConflict(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	headHash := domain.Hash{1}
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: headHash}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).
		Return(&domain.TreeNode{ID: 100, Hash: domain.Hash{2}, Name: "root"}, nil)

	_, err := uc.Push(ctx, snow.ID(1), "main", "basehash", "msg", nil, nil, "", "")
	require.Error(t, err)
	require.True(t, domain.IsErrorConflict(err))
}

func TestPush_PersistsKeptDirs(t *testing.T) {
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	dHash := domain.Hash{4}
	oldRootHash := treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "d", Hash: dHash}})
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).
		Return(&domain.TreeNode{ID: 100, Hash: oldRootHash, Name: "root"}, nil).
		Times(2)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(100)).Return(entriesOf(nil, []*domain.TreeNode{{ID: 101, Name: "d", Hash: dHash}}), nil)

	var got ApplyPushRequest
	pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req ApplyPushRequest) error {
			got = req
			return nil
		})

	ch, fh := chunkAndFileHash(t, "hello")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 5, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	_, err := uc.Push(ctx, snow.ID(1), "main", oldRootHash.String(), "msg", []*domain.PushFile{file}, nil, "", "")
	require.NoError(t, err)

	require.Len(t, got.Dirs, 1, "the untouched directory is carried over from the base listing, not sent")
	root := got.Dirs[0]
	require.Equal(t, int64(100), root.BaseTreeID)
	require.Empty(t, root.Removed)
	require.Len(t, root.Files, 1)
	require.Equal(t, "a.txt", root.Files[0].Name)
	require.Equal(t, treehash.TreeHash([]treehash.FileEntry{{Name: "a.txt", Mode: 0o644, Hash: fh}}, []treehash.TreeEntry{{Name: "d", Hash: dHash}}), root.Hash)
}

func TestPush_PrunesDirectoriesLeftEmpty(t *testing.T) {
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	keep := treehash.FileEntry{Name: "keep.txt", Mode: 0o644, Hash: domain.Hash{3}}
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).
		Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(100)).Return(entriesOf([]*domain.File{{Name: "keep.txt", Hash: domain.Hash{3}, Mode: 0o644}}, []*domain.TreeNode{
		{ID: 101, Name: "a", Hash: domain.Hash{6}},
		{ID: 103, Name: "legacy-empty", Hash: emptyTreeHash},
	}), nil)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(101)).Return(entriesOf(nil, []*domain.TreeNode{{ID: 102, Name: "b", Hash: domain.Hash{7}}}), nil)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(102)).Return(entriesOf([]*domain.File{{Name: "only.txt", Hash: domain.Hash{8}, Mode: 0o644}}, nil), nil)

	var got ApplyPushRequest
	pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req ApplyPushRequest) error {
			got = req
			return nil
		})

	result, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", nil, []string{"a/b/only.txt"}, "", idPtr(snow.ID(9)).Base36())
	require.NoError(t, err)
	require.Len(t, got.Dirs, 1, "a/b emptied, a with it, and the stored empty directory is dropped")
	require.Equal(t, "root", got.Dirs[0].Name)
	require.Empty(t, got.Dirs[0].Files, "keep.txt is carried over")
	require.Equal(t, []string{"a", "legacy-empty"}, got.Dirs[0].Removed)
	require.Equal(t, treehash.TreeHash([]treehash.FileEntry{keep}, nil), result.TreeHash)
}

func TestPush_BaseCommitIDMatch(t *testing.T) {
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	headID := snow.ID(9)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: &headID}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), headID).
		Return(&domain.Commit{ID: headID, TreeID: 100, Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).
		Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(100)).Return(entriesOf(nil, nil), nil)
	pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).Return(nil)

	ch, fh := chunkAndFileHash(t, "aaa")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 3, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	_, err := uc.Push(ctx, snow.ID(1), "main", "filtered-hash-is-ignored", "msg",
		[]*domain.PushFile{file}, nil, "", headID.Base36())
	require.NoError(t, err)
}

func TestPush_BaseCommitIDMismatch(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	headID := snow.ID(9)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: &headID}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), headID).
		Return(&domain.Commit{ID: headID, TreeID: 100, Hash: domain.Hash{5}}, nil)

	ch, fh := chunkAndFileHash(t, "aaa")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 3, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	_, err := uc.Push(ctx, snow.ID(1), "main", "filtered-hash", "msg",
		[]*domain.PushFile{file}, nil, "", snow.ID(8).Base36())
	require.True(t, domain.IsErrorConflict(err))
}

func TestPush_BaseCommitIDInvalid(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main"}, nil)

	ch, fh := chunkAndFileHash(t, "aaa")
	file := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 3, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg",
		[]*domain.PushFile{file}, nil, "", "!!")
	require400(t, err, "invalid base commit id")
}

func TestPush_FirstCommitSuccess(t *testing.T) {
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main"}, nil)

	chA, fhA := chunkAndFileHash(t, "aaa")
	chB, fhB := chunkAndFileHash(t, "bbb")
	fileA := &domain.PushFile{Path: "a.txt", Mode: 0o644, SizeBytes: 3, FileHash: fhA, ChunkHashes: []domain.Hash{chA}}
	fileB := &domain.PushFile{Path: "dir/b.bin", Mode: 0o755, SizeBytes: 3, IsBinary: true, FileHash: fhB, ChunkHashes: []domain.Hash{chB}}

	dirHash := treehash.TreeHash([]treehash.FileEntry{{Name: "b.bin", Mode: 0o755, Hash: fhB}}, nil)
	rootHash := treehash.TreeHash(
		[]treehash.FileEntry{{Name: "a.txt", Mode: 0o644, Hash: fhA}},
		[]treehash.TreeEntry{{Name: "dir", Hash: dirHash}})
	wantCommitHash := treehash.CommitHash(rootHash, nil, "msg")

	var got ApplyPushRequest
	pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req ApplyPushRequest) error {
			got = req
			return nil
		})

	result, err := uc.Push(ctx, snow.ID(1), "main", "", "msg",
		[]*domain.PushFile{fileB, fileA},
		nil, "", "")
	require.NoError(t, err)
	require.Equal(t, result.TreeHash, rootHash)
	require.Equal(t, result.CommitHash, wantCommitHash)
	require.NotZero(t, result.CommitID)

	require.Equal(t, snow.ID(5), got.BranchID)
	require.Equal(t, snow.ID(1), got.ProjectID)
	require.Equal(t, snow.ID(7), got.UserID)
	require.Equal(t, "msg", got.Message)
	require.Equal(t, wantCommitHash, got.CommitHash)
	require.Nil(t, got.ParentID)

	require.Len(t, got.Dirs, 2)
	require.Equal(t, "root", got.Dirs[0].Name)
	require.Equal(t, rootHash, got.Dirs[0].Hash)
	require.Nil(t, got.Dirs[0].ParentID)
	require.Zero(t, got.Dirs[0].BaseTreeID, "a root commit has no base")
	require.Equal(t, "dir", got.Dirs[1].Name)
	require.Equal(t, dirHash, got.Dirs[1].Hash)
	require.Equal(t, int64(1), *got.Dirs[1].ParentID)
	require.Zero(t, got.Dirs[1].BaseTreeID)

	require.Len(t, got.Dirs[0].Files, 1)
	require.Len(t, got.Dirs[1].Files, 1)
	a, b := got.Dirs[0].Files[0], got.Dirs[1].Files[0]
	require.Equal(t, "a.txt", a.Name)
	require.Equal(t, fileA.FileHash, a.Hash)
	require.Equal(t, []domain.Hash{chA}, a.ChunkHashes)
	require.Equal(t, "b.bin", b.Name)
	require.Equal(t, fileB.FileHash, b.Hash)
	require.Equal(t, 0o755, b.Mode)
	require.True(t, b.IsBinary)
}

func TestPush_IncrementalWithRemoval(t *testing.T) {
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	oldRootHash := treehash.TreeHash(
		[]treehash.FileEntry{{Name: "keep.txt", Mode: 0o644, Hash: domain.Hash{3}}},
		[]treehash.TreeEntry{{Name: "d", Hash: domain.Hash{4}}})
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).
		Return(&domain.TreeNode{ID: 100, Hash: oldRootHash, Name: "root"}, nil).
		Times(2)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(100)).Return(entriesOf([]*domain.File{{Name: "keep.txt", Hash: domain.Hash{3}, Mode: 0o644}}, []*domain.TreeNode{{ID: 101, Name: "d", Hash: domain.Hash{4}}}), nil)

	chY, fhY := chunkAndFileHash(t, "y")
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(101)).Return(entriesOf([]*domain.File{{Name: "x.txt", Hash: domain.Hash{7}, Mode: 0o644, Chunks: []domain.Chunk{{Hash: domain.Hash{8}}}}}, nil), nil)

	newDHash := treehash.TreeHash(
		[]treehash.FileEntry{{Name: "x.txt", Mode: 0o644, Hash: domain.Hash{7}},
			{Name: "y.txt", Mode: 0o644, Hash: fhY}}, nil)
	newRootHash := treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "d", Hash: newDHash}})
	wantCommit := treehash.CommitHash(newRootHash, []domain.Hash{{5}}, "msg")

	var got ApplyPushRequest
	pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req ApplyPushRequest) error {
			got = req
			return nil
		})

	fileY := &domain.PushFile{Path: "d/y.txt", Mode: 0o644, SizeBytes: 1, FileHash: fhY, ChunkHashes: []domain.Hash{chY}}
	result, err := uc.Push(ctx, snow.ID(1), "main", oldRootHash.String(), "msg",
		[]*domain.PushFile{fileY},
		[]string{"keep.txt"}, "", "")
	require.NoError(t, err)
	require.Equal(t, newRootHash, result.TreeHash)
	require.Equal(t, wantCommit, result.CommitHash)
	require.NotNil(t, got.ParentID)
	require.Equal(t, snow.ID(9), *got.ParentID)

	require.Len(t, got.Dirs, 2) // root + d rebuilt
	root, d := got.Dirs[0], got.Dirs[1]
	require.Equal(t, int64(100), root.BaseTreeID)
	require.Equal(t, []string{"keep.txt"}, root.Removed, "keep.txt dropped from root")
	require.Empty(t, root.Files)
	require.Equal(t, int64(101), d.BaseTreeID)
	require.Empty(t, d.Removed)
	require.Len(t, d.Files, 1, "x.txt is carried over from the base listing; only y.txt is sent")
	require.Equal(t, "y.txt", d.Files[0].Name)
	require.Equal(t, []domain.Hash{chY}, d.Files[0].ChunkHashes)
	require.Equal(t, newDHash, d.Hash)
}

func TestPush_StaleBaseSkipsApply(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).
		Return(&domain.TreeNode{ID: 100, Hash: domain.Hash{6}, Name: "root"}, nil)

	ch, fh := chunkAndFileHash(t, "unwanted")
	_, err := uc.Push(ctx, snow.ID(1), "main", "wrong-base", "msg",
		[]*domain.PushFile{{Path: "a.txt", Mode: 0o644, SizeBytes: 1, FileHash: fh, ChunkHashes: []domain.Hash{ch}}},
		nil, "", "")
	require.True(t, domain.IsErrorConflict(err))
}

func require400(t *testing.T, err error, msg string) {
	t.Helper()
	require.Error(t, err)
	var dErr *domain.Error
	require.ErrorAs(t, err, &dErr)
	require.Equal(t, 400, dErr.Code)
	require.Contains(t, dErr.Message, msg)
}

func idPtr(id snow.ID) *snow.ID { return &id }

func TestPush_MergeWithParent2(t *testing.T) {
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	headHash := domain.Hash{5}
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: headHash, ProjectID: 1}, nil)

	parent2ID := snow.ID(12)
	parent2Hash := domain.Hash{6}
	repo.EXPECT().GetCommitByHash(gomock.Any(), gomock.Any(), parent2Hash).
		Return(&domain.Commit{ID: parent2ID, TreeID: 200, Hash: parent2Hash, ProjectID: 1}, nil)

	ch, fh := chunkAndFileHash(t, "a")
	baseRootHash := treehash.TreeHash(nil, nil)
	newRootHash := treehash.TreeHash(
		[]treehash.FileEntry{{Name: "a.txt", Mode: 0o644, Hash: fh}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).
		Return(&domain.TreeNode{ID: 100, Hash: baseRootHash, Name: "root"}, nil).
		Times(2)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(100)).Return(entriesOf(nil, nil), nil)

	wantCommitHash := treehash.CommitHash(newRootHash, []domain.Hash{headHash, parent2Hash}, "merge msg")

	var got ApplyPushRequest
	pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req ApplyPushRequest) error {
			got = req
			return nil
		})

	result, err := uc.Push(ctx, snow.ID(1), "main", baseRootHash.String(), "merge msg",
		[]*domain.PushFile{{Path: "a.txt", Mode: 0o644, SizeBytes: 1, FileHash: fh, ChunkHashes: []domain.Hash{ch}}},
		nil, parent2Hash.String(), "")
	require.NoError(t, err)
	require.Equal(t, newRootHash, result.TreeHash)
	require.Equal(t, wantCommitHash, result.CommitHash)
	require.Equal(t, wantCommitHash, got.CommitHash)
	require.NotNil(t, got.ParentID)
	require.Equal(t, snow.ID(9), *got.ParentID)
	require.NotNil(t, got.ParentID2)
	require.Equal(t, parent2ID, *got.ParentID2)
}

func TestPush_MergeParent2NotFound(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}, ProjectID: 1}, nil)

	repo.EXPECT().GetCommitByHash(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, domain.NewErrorRecordNotFound())

	_, err := uc.Push(ctx, snow.ID(1), "main", "", "merge msg", nil, nil, domain.Hash{9}.String(), "")
	require.Error(t, err)
	require.True(t, domain.IsErrorNotFound(err))
	require.Contains(t, err.Error(), "not found")
}

func TestPush_MergeParent2InvalidHash(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}, ProjectID: 1}, nil)

	_, err := uc.Push(ctx, snow.ID(1), "main", "", "merge msg", nil, nil, "not-a-hash", "")
	require400(t, err, "invalid parent_2 commit hash")
}

func TestPush_MergeParent2LookupScopedToProject(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}, ProjectID: 1}, nil)

	parent2Hash := domain.Hash{6}
	repo.EXPECT().GetCommitByHash(gomock.Any(), snow.ID(1), parent2Hash).
		Return(nil, domain.NewErrorRecordNotFound())

	_, err := uc.Push(ctx, snow.ID(1), "main", "", "merge msg", nil, nil, parent2Hash.String(), "")
	require.Error(t, err)
	require.True(t, domain.IsErrorNotFound(err))
}

func TestSubdirIndex(t *testing.T) {
	index := subdirIndex(map[string]bool{
		"": true, "b": true, "a": true, "a/y": true, "a/x": true, "a/x/deep": true, "ab": true,
	})
	require.Equal(t, map[string][]string{
		"":    {"a", "ab", "b"},
		"a":   {"x", "y"},
		"a/x": {"deep"},
	}, index)
	require.Empty(t, subdirIndex(map[string]bool{"": true}))
}
