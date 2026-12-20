package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
)

func newTestBranchNode(t *testing.T) snow.Node {
	t.Helper()
	node, err := snow.NewNode(1)
	require.NoError(t, err)
	return node
}

func TestNewBranch(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	require.NotNil(t, uc)
}

func TestBranch_ListBranches_NoPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(false)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.ListBranches(context.Background(), snow.ID(1), 10, nil, 0)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestBranch_ListBranches_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	want := []*domain.Branch{
		{ID: 1, ProjectID: 1, Name: "main"},
		{ID: 2, ProjectID: 1, Name: "develop"},
	}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	after := time.Now().Add(-time.Hour)
	lastID := snow.ID(0)
	repo.EXPECT().
		ListBranches(gomock.Any(), snow.ID(1), 10, &after, lastID).
		Return(want, nil)
	repo.EXPECT().RequiredReviewersByBranches(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	repo.EXPECT().RequiredChecksByBranches(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.ListBranches(context.Background(), snow.ID(1), 10, &after, lastID)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestBranch_ListBranches_RepositoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		ListBranches(gomock.Any(), snow.ID(1), 10, gomock.Nil(), snow.ID(0)).
		Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.ListBranches(context.Background(), snow.ID(1), 10, nil, 0)
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_ListBranches_Empty(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		ListBranches(gomock.Any(), snow.ID(1), 10, gomock.Nil(), snow.ID(0)).
		Return([]*domain.Branch{}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.ListBranches(context.Background(), snow.ID(1), 10, nil, 0)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestBranch_GetByProjectIDAndID_NoPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(false)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetByProjectIDAndID(context.Background(), snow.ID(1), snow.ID(2))
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestBranch_GetByProjectIDAndID_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	want := &domain.Branch{ID: 2, ProjectID: 1, Name: "main"}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetByProjectIDAndID(gomock.Any(), snow.ID(1), snow.ID(2)).
		Return(want, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetByProjectIDAndID(context.Background(), snow.ID(1), snow.ID(2))
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestBranch_GetByProjectIDAndID_RepositoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetByProjectIDAndID(gomock.Any(), snow.ID(1), snow.ID(2)).
		Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetByProjectIDAndID(context.Background(), snow.ID(1), snow.ID(2))
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetByProjectIDAndID_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetByProjectIDAndID(gomock.Any(), snow.ID(1), snow.ID(2)).
		Return(nil, domain.NewErrorRecordNotFound())

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetByProjectIDAndID(context.Background(), snow.ID(1), snow.ID(2))
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestBranch_GetDefault_NoPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(false)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetDefault(context.Background(), snow.ID(1))
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestBranch_GetDefault_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	want := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", IsDefault: true}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetDefaultBranch(gomock.Any(), snow.ID(1)).
		Return(want, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetDefault(context.Background(), snow.ID(1))
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestBranch_GetDefault_RepositoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetDefaultBranch(gomock.Any(), snow.ID(1)).
		Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetDefault(context.Background(), snow.ID(1))
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetTreeManifest_NoPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(false)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestBranch_GetTreeManifest_BranchNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(nil, domain.NewErrorRecordNotFound())

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `branch "main" not found`, domErr.Message)
}

func TestBranch_GetCommitTreeManifest_NoPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(false)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitTreeManifest(context.Background(), snow.ID(1), snow.ID(9), nil, true)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestBranch_GetCommitTreeManifest_CommitNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetCommit(gomock.Any(), snow.ID(9)).
		Return(nil, domain.NewErrorRecordNotFound())

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitTreeManifest(context.Background(), snow.ID(1), snow.ID(9), nil, true)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, "commit "+snow.ID(9).Base36()+" not found", domErr.Message)
}

func TestBranch_GetCommitTreeManifest_OtherProject(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetCommit(gomock.Any(), snow.ID(9)).
		Return(&domain.Commit{ID: 9, ProjectID: 2, TreeID: 100}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitTreeManifest(context.Background(), snow.ID(1), snow.ID(9), nil, true)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestBranch_GetCommitTreeManifest_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commitID := snow.ID(9)
	root := &domain.TreeNode{ID: 100, Name: "root"}
	rootFiles := []*domain.File{{ID: 1, Name: "a.txt"}}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetCommit(gomock.Any(), commitID).
		Return(&domain.Commit{ID: commitID, ProjectID: projectID, TreeID: 100}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: rootFiles}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetCommitTreeManifest(context.Background(), projectID, commitID, nil, true)
	require.NoError(t, err)
	require.Equal(t, root, got)
	require.Equal(t, rootFiles, got.FileChildren)
}

func TestBranch_GetCommitTreeManifest_SparsePathNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commitID := snow.ID(9)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetCommit(gomock.Any(), commitID).
		Return(&domain.Commit{ID: commitID, ProjectID: projectID, TreeID: 100}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	repo.EXPECT().
		GetTreeChildByName(gomock.Any(), int64(100), "missing").
		Return(nil, domain.NewErrorRecordNotFound())

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitTreeManifest(context.Background(), projectID, commitID, []string{"missing"}, true)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `path "missing" not found in commit `+commitID.Base36(), domErr.Message)
}

func TestBranch_GetTreeManifest_NoCommit(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 1, ProjectID: 1, Name: "main"}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestBranch_GetTreeManifest_NoCommit_PathNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 1, ProjectID: 1, Name: "main"}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", []string{"sedotan"}, "", false)
	require.Error(t, err)
	require.True(t, domain.IsErrorNotFound(err))
	require.Equal(t, `path "sedotan" not found in branch "main"`, err.Error())
}

func TestBranch_GetTreeManifest_Recursive(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	rootFiles := []*domain.File{{ID: 1, Name: "a.txt"}}
	child := &domain.TreeNode{ID: 200, Name: "assets"}
	childFiles := []*domain.File{{ID: 2, Name: "b.png"}}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: rootFiles}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {child}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.File{200: childFiles}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{200}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.NoError(t, err)
	require.Equal(t, root, got)
	require.Equal(t, rootFiles, got.FileChildren)
	require.Len(t, got.TreeChildren, 1)
	require.Equal(t, child, got.TreeChildren[0])
	require.Equal(t, childFiles, got.TreeChildren[0].FileChildren)
}

func TestBranch_GetTreeManifest_SkipsEmptyDirectories(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(&domain.Commit{ID: commitID, TreeID: 100}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {{ID: 1, Name: "a.txt"}}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).
		Return(map[int64][]*domain.TreeNode{100: {{ID: 200, Name: "left-over", Hash: emptyTreeHash}}}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.NoError(t, err)
	require.Len(t, got.FileChildren, 1)
	require.Empty(t, got.TreeChildren, "an empty directory is neither queried nor listed")
}

func TestBranch_GetTreeManifest_NotRecursive(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	rootFiles := []*domain.File{{ID: 1, Name: "a.txt"}}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: rootFiles}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", false)
	require.NoError(t, err)
	require.Equal(t, rootFiles, got.FileChildren)
	require.Empty(t, got.TreeChildren)
}

func TestBranch_GetTreeManifest_WithPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	assets := &domain.TreeNode{ID: 200, Name: "assets"}
	shaders := &domain.TreeNode{ID: 300, Name: "shaders"}
	shaderFile := &domain.File{ID: 1, Name: "water.glsl", TreeID: 300}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(100), "assets").Return(assets, nil)
	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(200), "shaders").Return(shaders, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {{ID: 2, Name: "README.md", TreeID: 100}}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {assets}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{200}).Return(nil, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.TreeNode{200: {shaders}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{300}).Return(map[int64][]*domain.File{300: {shaderFile}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{300}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", []string{"assets/shaders"}, "", true)
	require.NoError(t, err)
	require.Equal(t, root, got)
	require.Empty(t, got.FileChildren, "root files are outside the sparse paths")
	require.Len(t, got.TreeChildren, 1)

	gotAssets := got.TreeChildren[0]
	require.Equal(t, assets, gotAssets)
	require.Empty(t, gotAssets.FileChildren)
	require.Len(t, gotAssets.TreeChildren, 1)

	gotShaders := gotAssets.TreeChildren[0]
	require.Equal(t, shaders, gotShaders)
	require.Equal(t, []*domain.File{shaderFile}, gotShaders.FileChildren)
}

func TestBranch_GetTreeManifest_SparseKeepsRootTeamFiles(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	ignoreFile := &domain.File{ID: 1, Name: ".nipaignore", TreeID: 100}
	readmeFile := &domain.File{ID: 2, Name: "README.md", TreeID: 100}
	budgetFile := &domain.File{ID: 4, Name: ".nipaassets.yml", TreeID: 100}
	provenanceFile := &domain.File{ID: 5, Name: ".nipaprovenance.yml", TreeID: 100}
	docs := &domain.TreeNode{ID: 200, Name: "docs"}
	docsFile := &domain.File{ID: 3, Name: "guide.md", TreeID: 200}
	src := &domain.TreeNode{ID: 300, Name: "src"}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(100), "docs").Return(docs, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {ignoreFile, readmeFile, budgetFile, provenanceFile}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {docs, src}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.File{200: {docsFile}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{200}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", []string{"docs"}, "", true)
	require.NoError(t, err)
	require.Equal(t, []*domain.File{ignoreFile, budgetFile, provenanceFile}, got.FileChildren, "sparse manifests keep the root team files")
	require.Len(t, got.TreeChildren, 1)
	require.Equal(t, docs, got.TreeChildren[0])
	require.Equal(t, []*domain.File{docsFile}, got.TreeChildren[0].FileChildren)
}

func TestBranch_GetTreeManifest_SparseRootIgnoreFileRespectsFilter(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := restrictedPerm(ctrl, []*domain.PBACRule{
		{PathPrefix: "docs", Permission: domain.PermissionRead},
	}, nil)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	ignoreFile := &domain.File{ID: 1, Name: ".nipaignore", TreeID: 100}
	docs := &domain.TreeNode{ID: 200, Name: "docs"}
	docsFile := &domain.File{ID: 2, Name: "guide.md", TreeID: 200}

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(100), "docs").Return(docs, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {ignoreFile}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {docs}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.File{200: {docsFile}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{200}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", []string{"docs"}, "", true)
	require.NoError(t, err)
	require.Empty(t, got.FileChildren, "the root ignore file must not bypass the read filter")
	require.Len(t, got.TreeChildren, 1)
	require.Equal(t, []*domain.File{docsFile}, got.TreeChildren[0].FileChildren)
}

func TestBranch_GetTreeManifest_PrunesHiddenPaths(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := restrictedPerm(ctrl, []*domain.PBACRule{
		{PathPrefix: "assets/textures", Permission: domain.PermissionRead},
	}, nil)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	assets := &domain.TreeNode{ID: 200, Name: "assets"}
	textures := &domain.TreeNode{ID: 300, Name: "textures"}
	secret := &domain.TreeNode{ID: 500, Name: "secret"}
	src := &domain.TreeNode{ID: 400, Name: "src"}
	wood := &domain.File{ID: 1, Name: "wood.png", TreeID: 300}

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {{ID: 2, Name: "README.md", TreeID: 100}}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {assets, src}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.File{200: {{ID: 3, Name: "logo.png", TreeID: 200}}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.TreeNode{200: {textures, secret}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{300}).Return(map[int64][]*domain.File{300: {wood}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{300}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.NoError(t, err)
	require.Empty(t, got.FileChildren, "README.md is not granted")
	require.Len(t, got.TreeChildren, 1)

	gotAssets := got.TreeChildren[0]
	require.Equal(t, "assets", gotAssets.Name)
	require.Empty(t, gotAssets.FileChildren, "logo.png is not granted")
	require.Len(t, gotAssets.TreeChildren, 1)

	gotTextures := gotAssets.TreeChildren[0]
	require.Equal(t, "textures", gotTextures.Name)
	require.Equal(t, []*domain.File{wood}, gotTextures.FileChildren)
}

func TestBranch_GetTreeManifest_HiddenPathNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := restrictedPerm(ctrl, []*domain.PBACRule{
		{PathPrefix: "assets", Permission: domain.PermissionRead},
	}, nil)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", []string{"src"}, "", true)
	require.Error(t, err)
	require.True(t, domain.IsErrorNotFound(err))
	require.Equal(t, `path "src" not found in branch "main"`, err.Error())
}

func TestBranch_GetTreeManifest_RehashesFilteredTree(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	realRootHash := domain.Hash{0xaa}
	root := &domain.TreeNode{ID: 100, Name: "root", Hash: realRootHash}
	assets := &domain.TreeNode{ID: 200, Name: "assets"}
	logo := &domain.File{ID: 1, Name: "logo.png", TreeID: 200, Hash: domain.Hash{0xcc}}

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(100), "assets").Return(assets, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {{ID: 2, Name: "README.md", TreeID: 100}}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {assets}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.File{200: {logo}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{200}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", []string{"assets"}, "", true)
	require.NoError(t, err)

	wantAssetsHash := treehash.TreeHash([]treehash.FileEntry{{Name: "logo.png", Hash: logo.Hash}}, nil)
	wantRootHash := treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "assets", Hash: wantAssetsHash}})
	require.Equal(t, wantAssetsHash, got.TreeChildren[0].Hash)
	require.Equal(t, wantRootHash, got.Hash)
	require.NotEqual(t, realRootHash, got.Hash)
}

func TestBranch_VisibleChunks(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := restrictedPerm(ctrl, []*domain.PBACRule{
		{PathPrefix: "assets", Permission: domain.PermissionRead},
	}, nil)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(7)
	visible := domain.Hash{0x01}
	shared := domain.Hash{0x02}

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(&domain.Commit{ID: commitID, ProjectID: 1, TreeID: 100}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	// README.md is outside the rules: its chunks are never read.
	repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{
		100: {{ID: 1, Name: "README.md", TreeID: 100}},
	}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {{ID: 200, Name: "assets"}}}, nil)
	repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.File{
		200: {{ID: 2, Name: "wood.png", TreeID: 200}},
	}, nil)
	repo.EXPECT().ListChunksByFiles(gomock.Any(), []int64{2}).Return(map[int64][]domain.Chunk{2: {{Hash: visible}, {Hash: shared}}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{200}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.VisibleChunks(context.Background(), snow.ID(1), []string{commitID.Base36()}, nil)
	require.NoError(t, err)
	require.Equal(t, []domain.Hash{visible, shared}, got)
}

func TestBranch_VisibleChunks_SparseKeepsRootIgnoreFile(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(7)
	ignoreHash := domain.Hash{0x01}
	assetHash := domain.Hash{0x03}

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(&domain.Commit{ID: commitID, ProjectID: 1, TreeID: 100}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	// README.md is outside the sparse prefixes: its chunks are never read.
	repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{
		100: {{ID: 1, Name: ".nipaignore", TreeID: 100}, {ID: 2, Name: "README.md", TreeID: 100}},
	}, nil)
	repo.EXPECT().ListChunksByFiles(gomock.Any(), []int64{1}).Return(map[int64][]domain.Chunk{1: {{Hash: ignoreHash}}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {{ID: 200, Name: "assets"}}}, nil)
	repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{200}).Return(map[int64][]*domain.File{
		200: {{ID: 3, Name: "wood.png", TreeID: 200}},
	}, nil)
	repo.EXPECT().ListChunksByFiles(gomock.Any(), []int64{3}).Return(map[int64][]domain.Chunk{3: {{Hash: assetHash}}}, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{200}).Return(nil, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.VisibleChunks(context.Background(), snow.ID(1), []string{commitID.Base36()}, []string{"assets"})
	require.NoError(t, err)
	require.Equal(t, []domain.Hash{ignoreHash, assetHash}, got, "the ignore file's chunks stay downloadable")
}

func TestBranch_VisibleChunks_InvalidCommit(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.VisibleChunks(context.Background(), snow.ID(1), []string{"!!"}, nil)
	requireUserError(t, err)
}

func TestBranch_GetTreeManifest_PathNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(100), "missing").
		Return(nil, domain.NewErrorRecordNotFound())

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", []string{"missing"}, "", false)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `path "missing" not found in branch "main"`, domErr.Message)
}

func TestBranch_GetTreeManifest_TreeHashMatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	var hash domain.Hash
	hash[0] = 1
	root := &domain.TreeNode{ID: 100, Name: "root", Hash: hash}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, hash.String(), true)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestBranch_GetBranchByName_NoPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(false)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetBranchByName(context.Background(), snow.ID(1), "main")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestBranch_GetBranchByName_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	want := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", IsDefault: true}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(want, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetBranchByName(context.Background(), snow.ID(1), "main")
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestBranch_GetBranchByName_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(nil, domain.NewErrorRecordNotFound())

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetBranchByName(context.Background(), snow.ID(1), "main")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `branch "main" not found`, domErr.Message)
}

func TestBranch_GetBranchByName_RepositoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().
		GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetBranchByName(context.Background(), snow.ID(1), "main")
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetTreeManifest_BranchRepoError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetTreeManifest_GetCommitError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetTreeManifest_GetTreeNodeError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetTreeManifest_PathRepoError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(100), "assets").Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", []string{"assets"}, "", true)
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetTreeManifest_ListFilesByTreeError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetTreeManifest_ListTreeChildrenError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(nil, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_GetTreeManifest_ChildLoadError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(9)
	branch := &domain.Branch{ID: 1, ProjectID: 1, Name: "main", CommitID: &commitID}
	commit := &domain.Commit{ID: commitID, TreeID: 100}
	root := &domain.TreeNode{ID: 100, Name: "root"}
	child := &domain.TreeNode{ID: 200, Name: "assets"}
	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(true)

	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(branch, nil)
	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(commit, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(root, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{100}).Return(nil, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {child}}, nil)
	repo.EXPECT().ListFilesByTrees(gomock.Any(), []int64{200}).Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetTreeManifest(context.Background(), snow.ID(1), "main", nil, "", true)
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_CreateBranch_NoPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(false)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{BranchName: "main"})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestBranch_CreateBranch_EmptyName(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "   ", BranchForkPoint{BranchName: "main"})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Equal(t, "branch name must not be empty", domErr.Message)
}

func TestBranch_CreateBranch_InvalidName(t *testing.T) {
	for _, name := range []string{"feat/ure", "..", ".", "feat ure"} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			perm := newAllowAllPerm(ctrl)
			repo := NewMockbranchRepository(ctrl)

			perm.EXPECT().
				HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
				Return(true)

			uc := NewBranch(perm, repo, newTestBranchNode(t))
			_, err := uc.CreateBranch(context.Background(), snow.ID(1), name, BranchForkPoint{BranchName: "main"})

			var domErr *domain.Error
			require.ErrorAs(t, err, &domErr)
			require.Equal(t, 400, domErr.Code)
		})
	}
}

func TestBranch_CreateBranch_AlreadyExists(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	repo.EXPECT().
		GetBranchByName(gomock.Any(), snow.ID(1), "feature").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "feature"}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{BranchName: "main"})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Equal(t, `branch "feature" already exists`, domErr.Message)
}

func TestBranch_CreateBranch_FromBranchByCommit(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(99)
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &commitID}, nil),
	)
	repo.EXPECT().ListBranches(gomock.Any(), snow.ID(1), 1, nil, snow.ID(0)).
		Return([]*domain.Branch{{ID: 2, ProjectID: 1, Name: "main", CommitID: &commitID}}, nil)

	var captured domain.Branch
	repo.EXPECT().
		CreateBranch(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, b domain.Branch) (*domain.Branch, error) {
			captured = b
			return &b, nil
		})

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	created, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{BranchName: "main"})
	require.NoError(t, err)
	require.Equal(t, "feature", created.Name)
	require.Equal(t, snow.ID(1), created.ProjectID)
	require.NotZero(t, captured.ID)
	require.Equal(t, "feature", captured.Name)
	require.Equal(t, snow.ID(1), captured.ProjectID)
	require.NotNil(t, captured.CommitID)
	require.Equal(t, commitID, *captured.CommitID)
	require.False(t, captured.IsDefault)
	require.False(t, captured.IsProtected)
}

func TestBranch_CreateBranch_FromBranchNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(nil, domain.NewErrorRecordNotFound()),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{BranchName: "main"})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `branch "main" not found`, domErr.Message)
}

func TestBranch_CreateBranch_FromEmptyBranch(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main"}, nil),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{BranchName: "main"})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Equal(t, `cannot create branch from empty branch "main"`, domErr.Message)
}

func TestBranch_CreateBranch_FromDefaultBranch(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	commitID := snow.ID(7)
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetDefaultBranch(gomock.Any(), snow.ID(1)).
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &commitID}, nil),
	)
	repo.EXPECT().ListBranches(gomock.Any(), snow.ID(1), 1, nil, snow.ID(0)).
		Return([]*domain.Branch{{ID: 2, ProjectID: 1, Name: "main"}}, nil)

	var captured domain.Branch
	repo.EXPECT().
		CreateBranch(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, b domain.Branch) (*domain.Branch, error) {
			captured = b
			return &b, nil
		})

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	created, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{})
	require.NoError(t, err)
	require.Equal(t, "feature", created.Name)
	require.NotNil(t, captured.CommitID)
	require.Equal(t, commitID, *captured.CommitID)
}

func TestBranch_CreateBranch_DefaultBranchNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetDefaultBranch(gomock.Any(), snow.ID(1)).
			Return(nil, domain.NewErrorRecordNotFound()),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, "default branch not found", domErr.Message)
}

func TestBranch_CreateBranch_FromEmptyDefaultBranch(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetDefaultBranch(gomock.Any(), snow.ID(1)).
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main"}, nil),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Equal(t, `cannot create branch from empty branch "main"`, domErr.Message)
}

func TestBranch_CreateBranch_ListBranchesError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("db down")
	commitID := snow.ID(3)
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetDefaultBranch(gomock.Any(), snow.ID(1)).
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &commitID}, nil),
		repo.EXPECT().
			ListBranches(gomock.Any(), snow.ID(1), 1, nil, snow.ID(0)).
			Return(nil, wantErr),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{})
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_CreateBranch_UniquenessCheckError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("db down")
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	repo.EXPECT().
		GetBranchByName(gomock.Any(), snow.ID(1), "feature").
		Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{BranchName: "main"})
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_CreateBranch_RepositoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("tx failed")
	commitID := snow.ID(3)
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &commitID}, nil),
		repo.EXPECT().
			ListBranches(gomock.Any(), snow.ID(1), 1, nil, snow.ID(0)).
			Return([]*domain.Branch{{ID: 2, ProjectID: 1, Name: "main"}}, nil),
		repo.EXPECT().
			CreateBranch(gomock.Any(), gomock.Any()).
			Return(nil, wantErr),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{BranchName: "main"})
	require.ErrorIs(t, err, wantErr)
}

func TestBranch_CreateBranch_FromCommitID(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commit := &domain.Commit{ID: snow.ID(99), ProjectID: projectID}
	forkID := commit.ID

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), projectID, "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetCommit(gomock.Any(), forkID).
			Return(commit, nil),
	)
	repo.EXPECT().ListBranches(gomock.Any(), projectID, 1, nil, snow.ID(0)).
		Return([]*domain.Branch{{ID: 2, ProjectID: projectID, Name: "main"}}, nil)

	var captured domain.Branch
	repo.EXPECT().
		CreateBranch(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, b domain.Branch) (*domain.Branch, error) {
			captured = b
			return &b, nil
		})

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	created, err := uc.CreateBranch(context.Background(), projectID, "feature", BranchForkPoint{CommitID: &forkID, BranchName: "main"})
	require.NoError(t, err)
	require.Equal(t, "feature", created.Name)
	require.NotNil(t, captured.CommitID)
	require.Equal(t, commit.ID, *captured.CommitID, "an explicit commit ID must win over the branch name")
}

func TestBranch_CreateBranch_FromCommitID_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	missing := snow.ID(404)
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetCommit(gomock.Any(), missing).
			Return(nil, domain.NewErrorRecordNotFound()),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{CommitID: &missing})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestBranch_CreateBranch_FromCommitID_OtherProject(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	forkID := snow.ID(99)
	otherProjectCommit := &domain.Commit{ID: forkID, ProjectID: snow.ID(2)}
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetCommit(gomock.Any(), forkID).
			Return(otherProjectCommit, nil),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{CommitID: &forkID})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestBranch_CreateBranch_FromCommitHash(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commit := &domain.Commit{ID: snow.ID(99), ProjectID: projectID}
	hash := commitHashFromBytes([]byte{0xbe, 0xef})
	forkHash := hash

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), projectID, "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetCommitByHash(gomock.Any(), gomock.Any(), forkHash).
			Return(commit, nil),
	)
	repo.EXPECT().ListBranches(gomock.Any(), projectID, 1, nil, snow.ID(0)).
		Return([]*domain.Branch{{ID: 2, ProjectID: projectID, Name: "main"}}, nil)

	var captured domain.Branch
	repo.EXPECT().
		CreateBranch(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, b domain.Branch) (*domain.Branch, error) {
			captured = b
			return &b, nil
		})

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	created, err := uc.CreateBranch(context.Background(), projectID, "feature", BranchForkPoint{CommitHash: &forkHash, BranchName: "main"})
	require.NoError(t, err)
	require.Equal(t, "feature", created.Name)
	require.NotNil(t, captured.CommitID)
	require.Equal(t, commit.ID, *captured.CommitID, "a commit hash must win over the branch name")
}

func TestBranch_CreateBranch_FromCommitHash_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	missing := commitHashFromBytes([]byte{0xde, 0xad, 0xbe, 0xef})
	forkHash := missing
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetCommitByHash(gomock.Any(), gomock.Any(), forkHash).
			Return(nil, domain.NewErrorRecordNotFound()),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{CommitHash: &forkHash})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestBranch_CreateBranch_FromCommitHash_OtherProject(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	hash := commitHashFromBytes([]byte{0xf0, 0x0d})
	forkHash := hash
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetCommitByHash(gomock.Any(), snow.ID(1), forkHash).
			Return(nil, domain.NewErrorRecordNotFound()),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{CommitHash: &forkHash})

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
}

func TestBranch_CreateBranch_CommitLookupError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	wantErr := errors.New("db down")
	forkID := snow.ID(99)
	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).
		Return(true)

	gomock.InOrder(
		repo.EXPECT().
			GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(nil, domain.NewErrorRecordNotFound()),
		repo.EXPECT().
			GetCommit(gomock.Any(), forkID).
			Return(nil, wantErr),
	)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.CreateBranch(context.Background(), snow.ID(1), "feature", BranchForkPoint{CommitID: &forkID})
	require.ErrorIs(t, err, wantErr)
}

func commitHashFromBytes(b []byte) domain.Hash {
	var h domain.Hash
	copy(h[:], b)
	return h
}

func TestBranch_GetCommitLog_NoPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).
		Return(false)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitLog(context.Background(), snow.ID(1), "main", nil, 10)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 403, domErr.Code)
}

func TestBranch_GetCommitLog_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commitID := snow.ID(99)
	startID := snow.ID(88)
	want := []*domain.CommitLogEntry{
		{Commit: domain.Commit{ID: 99, Message: "latest"}, AuthorName: "Alice"},
		{Commit: domain.Commit{ID: 88, Message: "older"}, AuthorName: "Bob"},
	}

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).
		Return(true)
	repo.EXPECT().
		GetBranchByName(gomock.Any(), projectID, "main").
		Return(&domain.Branch{ID: 2, ProjectID: projectID, Name: "main", CommitID: &commitID}, nil)
	repo.EXPECT().
		CommitLog(gomock.Any(), projectID, startID, 10).
		Return(want, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetCommitLog(context.Background(), projectID, "main", &startID, 10)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestBranch_GetCommitLog_StartsAtBranchHead(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commitID := snow.ID(99)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).
		Return(true)
	repo.EXPECT().
		GetBranchByName(gomock.Any(), projectID, "main").
		Return(&domain.Branch{ID: 2, ProjectID: projectID, Name: "main", CommitID: &commitID}, nil)
	repo.EXPECT().
		CommitLog(gomock.Any(), projectID, commitID, 50).
		Return([]*domain.CommitLogEntry{}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetCommitLog(context.Background(), projectID, "main", nil, 0)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestBranch_GetCommitLog_CapsPage(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commitID := snow.ID(99)
	perm.EXPECT().HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).Return(true)
	repo.EXPECT().
		GetBranchByName(gomock.Any(), projectID, "main").
		Return(&domain.Branch{ID: 2, ProjectID: projectID, Name: "main", CommitID: &commitID}, nil)
	// The walk is bounded by the page, so an oversized request must not reach
	// the query: it would read that many commits in one statement.
	repo.EXPECT().
		CommitLog(gomock.Any(), projectID, commitID, maxCommitLogPage).
		Return([]*domain.CommitLogEntry{}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitLog(context.Background(), projectID, "main", nil, 1_000_000)
	require.NoError(t, err)
}

func TestBranch_GetCommitLog_DefaultBranch(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commitID := snow.ID(99)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).
		Return(true)
	repo.EXPECT().
		GetDefaultBranch(gomock.Any(), projectID).
		Return(&domain.Branch{ID: 2, ProjectID: projectID, Name: "main", CommitID: &commitID}, nil)
	repo.EXPECT().
		CommitLog(gomock.Any(), projectID, commitID, 10).
		Return([]*domain.CommitLogEntry{}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitLog(context.Background(), projectID, "", nil, 10)
	require.NoError(t, err)
}

func TestBranch_GetCommitLog_EmptyBranch(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).
		Return(true)
	repo.EXPECT().
		GetBranchByName(gomock.Any(), projectID, "empty").
		Return(&domain.Branch{ID: 3, ProjectID: projectID, Name: "empty", CommitID: nil}, nil)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	got, err := uc.GetCommitLog(context.Background(), projectID, "empty", nil, 10)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestBranch_GetCommitLog_BranchNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).
		Return(true)
	repo.EXPECT().
		GetBranchByName(gomock.Any(), projectID, "nope").
		Return(nil, domain.NewErrorRecordNotFound())

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitLog(context.Background(), projectID, "nope", nil, 10)
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, `branch "nope" not found`, domErr.Message)
}

func TestBranch_GetCommitLog_RepositoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := newAllowAllPerm(ctrl)
	repo := NewMockbranchRepository(ctrl)

	projectID := snow.ID(1)
	commitID := snow.ID(99)
	wantErr := errors.New("db down")

	perm.EXPECT().
		HasProjectAccess(gomock.Any(), projectID, domain.PermissionRead).
		Return(true)
	repo.EXPECT().
		GetBranchByName(gomock.Any(), projectID, "main").
		Return(&domain.Branch{ID: 2, ProjectID: projectID, Name: "main", CommitID: &commitID}, nil)
	repo.EXPECT().
		CommitLog(gomock.Any(), projectID, commitID, 10).
		Return(nil, wantErr)

	uc := NewBranch(perm, repo, newTestBranchNode(t))
	_, err := uc.GetCommitLog(context.Background(), projectID, "main", nil, 10)
	require.ErrorIs(t, err, wantErr)
}
