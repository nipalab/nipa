package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/merge"
	"github.com/nipalab/nipa/internal/snow"
)

func newStrategyBranch(t *testing.T) (*Branch, *MockpermissionUsecase, *MockbranchRepository) {
	t.Helper()
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	return NewBranch(perm, repo, newTestBranchNode(t)), perm, repo
}

func TestMergeForMergeRequest_InvalidStrategy(t *testing.T) {
	uc, _, _ := newStrategyBranch(t)
	_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: "octopus"})
	requireUserError(t, err)
}

func TestMergeForMergeRequest_NoPermission(t *testing.T) {
	uc, perm, _ := newStrategyBranch(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(false)

	_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyMerge})
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestMergeForMergeRequest_MissingBranches(t *testing.T) {
	t.Run("target not found", func(t *testing.T) {
		uc, perm, repo := newStrategyBranch(t)
		perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(nil, domain.NewErrorRecordNotFound())

		_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyMerge})
		require.True(t, domain.IsErrorNotFound(err))
	})

	t.Run("source not found", func(t *testing.T) {
		uc, perm, repo := newStrategyBranch(t)
		head := snow.ID(11)
		perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &head}, nil)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").Return(nil, domain.NewErrorRecordNotFound())

		_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyMerge})
		require.True(t, domain.IsErrorNotFound(err))
	})
}

func TestMergeForMergeRequest_ProtectedTargetRequiresAdmin(t *testing.T) {
	uc, perm, repo := newStrategyBranch(t)
	targetHead := snow.ID(10)
	sourceHead := snow.ID(11)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead, IsProtected: true}, nil)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
		Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &sourceHead}, nil)
	perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(1)).Return(false)

	_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyMerge})
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestMergeForMergeRequest_EmptyAndEqualBranches(t *testing.T) {
	t.Run("source has no commits", func(t *testing.T) {
		uc, perm, repo := newStrategyBranch(t)
		targetHead := snow.ID(10)
		perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature"}, nil)

		_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyMerge})
		require.True(t, domain.IsErrorConflict(err))
		require.Contains(t, err.Error(), "no commits")
	})

	t.Run("target has no commits", func(t *testing.T) {
		uc, perm, repo := newStrategyBranch(t)
		sourceHead := snow.ID(11)
		perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main"}, nil)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &sourceHead}, nil)

		_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyMerge})
		require.True(t, domain.IsErrorConflict(err))
		require.Contains(t, err.Error(), "empty branch")
	})

	t.Run("same head", func(t *testing.T) {
		uc, perm, repo := newStrategyBranch(t)
		head := snow.ID(11)
		perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &head}, nil)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &head}, nil)

		_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyMerge})
		require.True(t, domain.IsErrorConflict(err))
		require.Contains(t, err.Error(), "up to date")
	})
}

func TestMergeForMergeRequest_NotConfigured(t *testing.T) {
	uc, perm, repo := newStrategyBranch(t)
	targetHead := snow.ID(10)
	sourceHead := snow.ID(11)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
		Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &sourceHead}, nil)

	_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategySquash})
	requireInternalServerError(t, err)
}

func requireInternalServerError(t *testing.T, err error) {
	t.Helper()
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 500, domErr.Code)
}

func commitChain(repo *MockbranchRepository, commits ...*domain.Commit) {
	for _, c := range commits {
		repo.EXPECT().GetCommit(gomock.Any(), c.ID).Return(c, nil).AnyTimes()
	}
}

func chainCommit(id, parent snow.ID, message string) *domain.Commit {
	return &domain.Commit{ID: id, ProjectID: 1, Parent1ID: &parent, Message: message}
}

func TestBranch_RebaseCommits(t *testing.T) {
	t.Run("linear stops at the base", func(t *testing.T) {
		uc, _, repo := newStrategyBranch(t)
		c1 := &domain.Commit{ID: 1, ProjectID: 1, Parent1ID: nil}
		c2 := chainCommit(2, 1, "two")
		c3 := chainCommit(3, 2, "three")
		commitChain(repo, c1, c2, c3)
		base := snow.ID(1)

		out, err := uc.rebaseCommits(context.Background(), snow.ID(1), 3, &base)
		require.NoError(t, err)
		require.Len(t, out, 2)
		require.Equal(t, snow.ID(2), out[0].ID)
		require.Equal(t, snow.ID(3), out[1].ID)
	})

	t.Run("base off the first-parent chain", func(t *testing.T) {
		uc, _, repo := newStrategyBranch(t)
		a := &domain.Commit{ID: 1, ProjectID: 1}
		b := chainCommit(12, 1, "main")
		s1 := chainCommit(11, 1, "s1")
		m := &domain.Commit{ID: 10, ProjectID: 1, Parent1ID: ptr(snow.ID(11)), Parent2ID: ptr(snow.ID(12))}
		commitChain(repo, a, b, s1, m)
		base := snow.ID(12)

		out, err := uc.rebaseCommits(context.Background(), snow.ID(1), 10, &base)
		require.NoError(t, err)
		require.Len(t, out, 2)
		require.Equal(t, snow.ID(11), out[0].ID)
		require.Equal(t, snow.ID(10), out[1].ID)
	})

	t.Run("nil base replays to the root", func(t *testing.T) {
		uc, _, repo := newStrategyBranch(t)
		c1 := &domain.Commit{ID: 1, ProjectID: 1}
		c2 := chainCommit(2, 1, "two")
		commitChain(repo, c1, c2)

		out, err := uc.rebaseCommits(context.Background(), snow.ID(1), 2, nil)
		require.NoError(t, err)
		require.Len(t, out, 2)
		require.Equal(t, snow.ID(1), out[0].ID)
	})

	t.Run("limit is enforced", func(t *testing.T) {
		uc, _, repo := newStrategyBranch(t)
		commits := make([]*domain.Commit, 0, rebaseCommitLimit+2)
		for i := 0; i <= rebaseCommitLimit+1; i++ {
			commits = append(commits, &domain.Commit{ID: snow.ID(i + 1), ProjectID: 1})
		}
		for i := 0; i < len(commits)-1; i++ {
			commits[i].Parent1ID = ptr(commits[i+1].ID)
		}
		commitChain(repo, commits...)

		_, err := uc.rebaseCommits(context.Background(), snow.ID(1), snow.ID(1), nil)
		requireUserError(t, err)
		require.Contains(t, err.Error(), "cannot rebase more than")
	})

	t.Run("cycle is rejected", func(t *testing.T) {
		uc, _, repo := newStrategyBranch(t)
		a := chainCommit(1, 2, "a")
		b := chainCommit(2, 1, "b")
		commitChain(repo, a, b)

		_, err := uc.rebaseCommits(context.Background(), snow.ID(1), 1, nil)
		requireInternalServerError(t, err)
	})

	t.Run("commit lookup error propagates", func(t *testing.T) {
		uc, _, repo := newStrategyBranch(t)
		wantErr := errors.New("boom")
		repo.EXPECT().GetCommit(gomock.Any(), snow.ID(7)).Return(nil, wantErr)

		_, err := uc.rebaseCommits(context.Background(), snow.ID(1), 7, nil)
		require.ErrorIs(t, err, wantErr)
	})
}

func TestBranch_ReachableFrom(t *testing.T) {
	t.Run("nil start", func(t *testing.T) {
		uc, _, _ := newStrategyBranch(t)
		reached, err := uc.reachableFrom(context.Background(), snow.ID(1), nil)
		require.NoError(t, err)
		require.Empty(t, reached)
	})

	t.Run("follows both parents", func(t *testing.T) {
		uc, _, repo := newStrategyBranch(t)
		root := &domain.Commit{ID: 4, ProjectID: 1}
		left := chainCommit(2, 4, "left")
		right := chainCommit(3, 4, "right")
		top := &domain.Commit{ID: 1, ProjectID: 1, Parent1ID: ptr(snow.ID(2)), Parent2ID: ptr(snow.ID(3))}
		commitChain(repo, root, left, right, top)
		start := snow.ID(1)

		reached, err := uc.reachableFrom(context.Background(), snow.ID(1), &start)
		require.NoError(t, err)
		require.Len(t, reached, 4)
		for _, id := range []snow.ID{1, 2, 3, 4} {
			require.True(t, reached[id])
		}
	})
}

func TestMergeDelta(t *testing.T) {
	unchanged := merge.File{Path: "same.txt", Mode: 1, Hash: domain.Hash{1}}
	changed := merge.File{Path: "changed.txt", Mode: 1, Hash: domain.Hash{2}}
	added := merge.File{Path: "added.txt", Mode: 1, Hash: domain.Hash{3}}
	removed := merge.File{Path: "removed.txt", Mode: 1, Hash: domain.Hash{4}}

	files, dropped := mergeDelta(
		map[string]merge.File{
			"same.txt":    unchanged,
			"changed.txt": {Path: "changed.txt", Mode: 1, Hash: domain.Hash{9}},
			"removed.txt": removed,
		},
		map[string]merge.File{
			"same.txt":    unchanged,
			"changed.txt": changed,
			"added.txt":   added,
		},
	)
	require.Len(t, files, 2)
	paths := []string{files[0].Path, files[1].Path}
	require.ElementsMatch(t, []string{"changed.txt", "added.txt"}, paths)
	require.Equal(t, []string{"removed.txt"}, dropped)
}

func TestEnsureMergedWrites(t *testing.T) {
	target := map[string]merge.File{"keep.txt": {Path: "keep.txt", Mode: 1, Hash: domain.Hash{1}}}
	merged := map[string]merge.File{"new.txt": {Path: "new.txt", Mode: 1, Hash: domain.Hash{2}}}

	t.Run("denied changed path", func(t *testing.T) {
		uc, perm, _ := newStrategyBranch(t)
		perm.EXPECT().HasPathAccess(gomock.Any(), snow.ID(1), "new.txt", domain.PermissionWrite).Return(false)
		require.True(t, domain.IsErrorNoPermission(uc.ensureMergedWrites(context.Background(), snow.ID(1), target, merged)))
	})

	t.Run("denied removal", func(t *testing.T) {
		uc, perm, _ := newStrategyBranch(t)
		perm.EXPECT().HasPathAccess(gomock.Any(), snow.ID(1), "new.txt", domain.PermissionWrite).Return(true)
		perm.EXPECT().HasPathAccess(gomock.Any(), snow.ID(1), "keep.txt", domain.PermissionWrite).Return(false)
		require.True(t, domain.IsErrorNoPermission(uc.ensureMergedWrites(context.Background(), snow.ID(1), target, merged)))
	})

	t.Run("unchanged paths are skipped", func(t *testing.T) {
		uc, perm, _ := newStrategyBranch(t)
		require.NoError(t, uc.ensureMergedWrites(context.Background(), snow.ID(1), target, target))
		_ = perm
	})
}

func TestConflictError(t *testing.T) {
	paths := make([]string, mergeConflictLimit+2)
	for i := range paths {
		paths[i] = fmt.Sprintf("f%02d.txt", i)
	}
	err := conflictError(paths, "commit abcde")
	require.True(t, domain.IsErrorConflict(err))
	require.Contains(t, err.Error(), "commit abcde: merge conflicts in")
	require.Contains(t, err.Error(), "(+2 more)")
	require.True(t, strings.HasPrefix(err.Error(), "commit abcde: "))

	plain := conflictError([]string{"b.txt", "a.txt"}, "")
	require.Contains(t, plain.Error(), "a.txt, b.txt")
}

type stubMergeCommitter struct{}

func (stubMergeCommitter) ApplyPushAll(context.Context, []ApplyPushRequest) error { return nil }

type stubChunkUploader struct {
	err     error
	attrErr error
}

func (u stubChunkUploader) StoreChunks(_ context.Context, _ snow.ID, chunks []ChunkContent) ([]ChunkRow, error) {
	if u.err != nil {
		return nil, u.err
	}
	rows := make([]ChunkRow, 0, len(chunks))
	for _, chunk := range chunks {
		rows = append(rows, ChunkRow{Hash: chunk.Hash, SizeBytes: int64(len(chunk.Data))})
	}
	return rows, nil
}

func (u stubChunkUploader) RecordStoredChunks(context.Context, snow.ID, []ChunkRow) error {
	return u.attrErr
}

func TestMergeForMergeRequest_RebaseEmptyReplayIsNoOp(t *testing.T) {
	uc, perm, repo := newStrategyBranch(t)
	uc.WithMergeCommitter(stubMergeCommitter{}).WithChunkUploader(stubChunkUploader{})
	uc.chunks = &stubChunkReader{err: errors.New("no chunks")}

	targetHead := snow.ID(10)
	sourceHead := snow.ID(11)
	targetCommit := &domain.Commit{ID: targetHead, ProjectID: 1, TreeID: 5, Parent1ID: &sourceHead}
	sourceCommit := &domain.Commit{ID: sourceHead, ProjectID: 1, TreeID: 6}

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true).AnyTimes()
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
		Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &sourceHead}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id snow.ID) (*domain.Commit, error) {
		switch id {
		case targetHead:
			return targetCommit, nil
		case sourceHead:
			return sourceCommit, nil
		}
		return nil, domain.NewErrorRecordNotFound()
	}).AnyTimes()
	// Nothing to replay reads no tree at all.
	repo.EXPECT().GetByProjectIDAndID(gomock.Any(), snow.ID(1), snow.ID(2)).
		Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil)

	branch, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyRebase})
	require.NoError(t, err)
	require.Equal(t, snow.ID(2), branch.ID)
	require.Equal(t, &targetHead, branch.CommitID)
}

func TestMergeStep_NoBase(t *testing.T) {
	uc, _, repo := newStrategyBranch(t)
	theirsID, targetID := snow.ID(11), snow.ID(10)
	repo.EXPECT().GetCommit(gomock.Any(), theirsID).Return(&domain.Commit{ID: theirsID, ProjectID: 1, TreeID: 5}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), targetID).Return(&domain.Commit{ID: targetID, ProjectID: 1, TreeID: 6}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(5)).Return(&domain.TreeNode{ID: 5, Name: "root", Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(6)).Return(&domain.TreeNode{ID: 6, Name: "root", Hash: domain.Hash{6}}, nil)
	// No base: the walk reads the target and theirs roots, base first.
	repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{6, 5}).Return(nil, nil)
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{6, 5}).Return(nil, nil)

	state := newMergeState()
	state.current["keep.txt"] = merge.File{Path: "keep.txt", Mode: 1, Hash: domain.Hash{1}}
	stored, err := uc.mergeStep(context.Background(), snow.ID(1), state, nil, targetID, theirsID, "")
	require.NoError(t, err)
	require.Empty(t, stored)
	require.Len(t, state.current, 1)
	require.Contains(t, state.current, "keep.txt")
}

func TestMergeInputs_Errors(t *testing.T) {
	wantErr := errors.New("boom")
	base := snow.ID(9)
	commits := map[snow.ID]*domain.Commit{
		9:  {ID: 9, ProjectID: 1, TreeID: 7},
		10: {ID: 10, ProjectID: 1, TreeID: 5},
		11: {ID: 11, ProjectID: 1, TreeID: 6},
	}
	setup := func(t *testing.T, failCommit snow.ID, failTree int64) (*Branch, *MockbranchRepository) {
		uc, _, repo := newStrategyBranch(t)
		repo.EXPECT().GetCommit(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id snow.ID) (*domain.Commit, error) {
			if id == failCommit {
				return nil, wantErr
			}
			return commits[id], nil
		}).AnyTimes()
		repo.EXPECT().GetTreeNode(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64) (*domain.TreeNode, error) {
			if id == failTree {
				return nil, wantErr
			}
			return &domain.TreeNode{ID: id, Hash: domain.Hash{byte(id)}}, nil
		}).AnyTimes()
		return uc, repo
	}

	for name, fail := range map[string]struct {
		commit snow.ID
		tree   int64
	}{
		"base commit":   {commit: 9},
		"theirs commit": {commit: 11},
		"target commit": {commit: 10},
		"base tree":     {tree: 7},
		"theirs tree":   {tree: 6},
		"target tree":   {tree: 5},
	} {
		t.Run(name, func(t *testing.T) {
			uc, _ := setup(t, fail.commit, fail.tree)
			_, err := uc.mergeInputs(context.Background(), snow.ID(1), &base, 10, 11)
			require.ErrorIs(t, err, wantErr)
		})
	}

	t.Run("files", func(t *testing.T) {
		uc, repo := setup(t, 0, 0)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{7, 5, 6}).Return(nil, wantErr)
		_, err := uc.mergeInputs(context.Background(), snow.ID(1), &base, 10, 11)
		require.ErrorIs(t, err, wantErr)
	})

	t.Run("children", func(t *testing.T) {
		uc, repo := setup(t, 0, 0)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{7, 5, 6}).Return(nil, nil)
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{7, 5, 6}).Return(nil, wantErr)
		_, err := uc.mergeInputs(context.Background(), snow.ID(1), &base, 10, 11)
		require.ErrorIs(t, err, wantErr)
	})

	t.Run("chunks", func(t *testing.T) {
		uc, repo := setup(t, 0, 0)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{7, 5, 6}).
			Return(map[int64][]*domain.File{6: {{ID: 60, Name: "new.txt", Hash: domain.Hash{6}}}}, nil)
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{7, 5, 6}).Return(nil, nil)
		repo.EXPECT().ListChunksByFiles(gomock.Any(), []int64{60}).Return(nil, wantErr)
		_, err := uc.mergeInputs(context.Background(), snow.ID(1), &base, 10, 11)
		require.ErrorIs(t, err, wantErr)
	})

	t.Run("step", func(t *testing.T) {
		uc, repo := setup(t, 0, 0)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), gomock.Any()).Return(nil, wantErr)
		_, err := uc.mergeStep(context.Background(), snow.ID(1), newMergeState(), &base, 10, 11, "")
		require.ErrorIs(t, err, wantErr)
	})
}

func TestMergeForMergeRequest_RebaseAttributionError(t *testing.T) {
	uc, perm, repo := newStrategyBranch(t)
	wantErr := errors.New("quota exceeded")
	uc.WithMergeCommitter(stubMergeCommitter{}).WithChunkUploader(stubChunkUploader{attrErr: wantErr})
	uc.chunks = &stubChunkReader{}

	base := snow.ID(9)
	targetHead := snow.ID(10)
	sourceHead := snow.ID(11)
	commits := map[snow.ID]*domain.Commit{
		base:       {ID: base, ProjectID: 1, TreeID: 7},
		targetHead: {ID: targetHead, ProjectID: 1, TreeID: 5, Parent1ID: &base},
		sourceHead: {ID: sourceHead, ProjectID: 1, TreeID: 6, Parent1ID: &base},
	}

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true).AnyTimes()
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
		Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &sourceHead}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id snow.ID) (*domain.Commit, error) {
		commit, ok := commits[id]
		if !ok {
			return nil, domain.NewErrorRecordNotFound()
		}
		return commit, nil
	}).AnyTimes()
	repo.EXPECT().GetTreeNode(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64) (*domain.TreeNode, error) {
		return &domain.TreeNode{ID: id}, nil
	}).AnyTimes()
	repo.EXPECT().ListFileMetaByTrees(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	repo.EXPECT().ListTreeEntries(gomock.Any(), gomock.Any()).Return(entriesOf(nil, nil), nil).AnyTimes()
	repo.EXPECT().ListFileMetaByTree(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()

	_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: domain.MergeStrategyRebase})
	require.ErrorIs(t, err, wantErr, "attribution failure must abort the merge before it lands")
}

type recordingMergeCommitter struct {
	calls [][]ApplyPushRequest
}

func (r *recordingMergeCommitter) ApplyPushAll(_ context.Context, reqs []ApplyPushRequest) error {
	r.calls = append(r.calls, reqs)
	return nil
}

func TestMergeForMergeRequest_EmptyLandingLandsNothing(t *testing.T) {
	for _, strategy := range []string{domain.MergeStrategyMerge, domain.MergeStrategySquash, domain.MergeStrategyRebase} {
		t.Run(strategy, func(t *testing.T) {
			uc, perm, repo := newStrategyBranch(t)
			committer := &recordingMergeCommitter{}
			uc.WithMergeCommitter(committer).WithChunkUploader(stubChunkUploader{})
			uc.chunks = &stubChunkReader{}

			base := snow.ID(9)
			targetHead := snow.ID(10)
			sourceHead := snow.ID(11)
			commits := map[snow.ID]*domain.Commit{
				base:       {ID: base, ProjectID: 1, TreeID: 7},
				targetHead: {ID: targetHead, ProjectID: 1, TreeID: 5, Parent1ID: &base},
				sourceHead: {ID: sourceHead, ProjectID: 1, TreeID: 6, Parent1ID: &base},
			}

			perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true).AnyTimes()
			repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
				Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil)
			repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
				Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &sourceHead}, nil)
			repo.EXPECT().GetCommit(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id snow.ID) (*domain.Commit, error) {
				commit, ok := commits[id]
				if !ok {
					return nil, domain.NewErrorRecordNotFound()
				}
				return commit, nil
			}).AnyTimes()
			repo.EXPECT().GetTreeNode(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64) (*domain.TreeNode, error) {
				return &domain.TreeNode{ID: id}, nil
			}).AnyTimes()
			repo.EXPECT().ListFileMetaByTrees(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			repo.EXPECT().ListTreeEntries(gomock.Any(), gomock.Any()).Return(entriesOf(nil, nil), nil).AnyTimes()
			repo.EXPECT().ListFileMetaByTree(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			repo.EXPECT().GetByProjectIDAndID(gomock.Any(), snow.ID(1), snow.ID(2)).
				Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil)

			branch, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature", MergeCommitOptions{Strategy: strategy})
			require.NoError(t, err)
			require.Equal(t, &targetHead, branch.CommitID)
			require.Empty(t, committer.calls, "a no-op %s landing must not create an empty commit", strategy)
		})
	}
}

func TestMaterialize_ContentErrors(t *testing.T) {
	baseHash := domain.Hash{1}
	oursHash := domain.Hash{2}
	theirsHash := domain.Hash{3}
	entry := merge.Entry{
		Decision: merge.TextMerge,
		Base:     merge.File{Path: "a.txt", Encoding: chunker.EncodingRaw, ChunkHashes: []domain.Hash{baseHash}},
		Ours:     merge.File{Path: "a.txt", Encoding: chunker.EncodingRaw, ChunkHashes: []domain.Hash{oursHash}},
		Theirs:   merge.File{Path: "a.txt", Encoding: chunker.EncodingRaw, ChunkHashes: []domain.Hash{theirsHash}},
	}
	result := &merge.Result{Entries: map[string]merge.Entry{"a.txt": entry}}

	uc, _, _ := newStrategyBranch(t)
	uc.chunks = &stubChunkReader{err: errors.New("chunk gone")}
	_, _, err := uc.materialize(context.Background(), snow.ID(1), result, map[string]merge.File{}, nil)
	require.Error(t, err, "base content error")

	uc.chunks = &stubChunkReader{data: map[domain.Hash][]byte{baseHash: []byte("one\n"), theirsHash: []byte("two\n")}}
	_, _, err = uc.materialize(context.Background(), snow.ID(1), result, map[string]merge.File{}, nil)
	require.Error(t, err, "ours content error")

	uc.chunks = &stubChunkReader{data: map[domain.Hash][]byte{baseHash: []byte("one\n"), oursHash: []byte("one\n")}}
	_, _, err = uc.materialize(context.Background(), snow.ID(1), result, map[string]merge.File{}, nil)
	require.Error(t, err, "theirs content error")

	uc.chunks = &stubChunkReader{data: map[domain.Hash][]byte{
		baseHash:   []byte("one\n"),
		oursHash:   []byte("one\n"),
		theirsHash: []byte("two\n"),
	}}
	uc.WithChunkUploader(stubChunkUploader{err: errors.New("upload failed")})
	_, _, err = uc.materialize(context.Background(), snow.ID(1), result, map[string]merge.File{}, nil)
	require.Error(t, err, "stored content error")
}

func TestMaterialize_ReturnsStoredChunks(t *testing.T) {
	chunkHash := domain.Hash{1}
	entry := merge.Entry{
		Decision: merge.TextMerge,
		Base:     merge.File{Path: "a.txt", Encoding: chunker.EncodingRaw, ChunkHashes: []domain.Hash{chunkHash}},
		Ours:     merge.File{Path: "a.txt", Encoding: chunker.EncodingRaw, ChunkHashes: []domain.Hash{chunkHash}},
		Theirs:   merge.File{Path: "a.txt", Encoding: chunker.EncodingRaw, ChunkHashes: []domain.Hash{chunkHash}},
	}

	uc, _, _ := newStrategyBranch(t)
	uc.chunks = &stubChunkReader{data: map[domain.Hash][]byte{chunkHash: []byte("one\n")}}
	uc.WithChunkUploader(stubChunkUploader{})

	merged, stored, err := uc.materialize(context.Background(), snow.ID(1), &merge.Result{Entries: map[string]merge.Entry{"a.txt": entry}}, map[string]merge.File{}, nil)
	require.NoError(t, err)
	require.Len(t, merged, 1)
	require.NotEmpty(t, stored)
	for _, chunk := range stored {
		require.Positive(t, chunk.SizeBytes)
	}
}

func TestMaterialize_FlippedEndingsMergeCleanly(t *testing.T) {
	content := map[domain.Hash][]byte{
		{1}: []byte("a\nb\nc\n"),
		{2}: []byte("a\r\nb\r\nc\r\n"),
		{3}: []byte("a\nX\nc\nd\n"),
	}
	file := func(h byte) merge.File {
		return merge.File{Path: "a.txt", Encoding: chunker.EncodingRaw, ChunkHashes: []domain.Hash{{h}}, Hash: domain.Hash{h}}
	}
	want := "a\r\nX\r\nc\r\nd\r\n"
	_, chunks, err := chunker.EncodeBytes([]byte(want), "a.txt", false, "")
	require.NoError(t, err)

	uc, _, _ := newStrategyBranch(t)
	uc.chunks = &stubChunkReader{data: content}
	uc.WithChunkUploader(stubChunkUploader{})
	for _, sides := range [][2]byte{{2, 3}, {3, 2}} {
		files := func(h byte) map[string]merge.File { return map[string]merge.File{"a.txt": file(h)} }
		res := merge.ThreeWay(files(1), files(sides[0]), files(sides[1]))
		merged, _, err := uc.materialize(context.Background(), snow.ID(1), res, map[string]merge.File{}, nil)
		require.NoError(t, err)
		require.Equal(t, []domain.Hash{chunks[0].Hash}, merged["a.txt"].ChunkHashes)
	}
}

func TestSettleAddAdds(t *testing.T) {
	reader := &stubChunkReader{data: map[domain.Hash][]byte{
		{1}: []byte("a\nb\n"), {2}: []byte("a\r\nb\r\n"), {3}: []byte("a\r\nB\r\n"),
	}}
	uc, _, _ := newStrategyBranch(t)
	uc.chunks = reader
	file := func(h byte) merge.File {
		return merge.File{SizeBytes: int64(len(reader.data[domain.Hash{h}])), Encoding: chunker.EncodingRaw, ChunkHashes: []domain.Hash{{h}}, Hash: domain.Hash{h}}
	}
	settle := func(ours, theirs map[string]merge.File) ([]string, error) {
		res := merge.ThreeWay(nil, ours, theirs)
		err := uc.settleAddAdds(context.Background(), snow.ID(1), res)
		return conflictPaths(res), err
	}

	left, err := settle(map[string]merge.File{"a": file(1)}, map[string]merge.File{"a": file(2)})
	require.NoError(t, err)
	require.Empty(t, left)

	left, err = settle(map[string]merge.File{"a": file(1), "b": file(1)}, map[string]merge.File{"a": file(2), "b": file(3)})
	require.NoError(t, err)
	require.Equal(t, []string{"b"}, left)

	// Another conflict refuses the merge anyway, so nothing is read.
	binary := file(2)
	binary.IsBinary = true
	uc.chunks = &stubChunkReader{err: errors.New("must not be read")}
	left, err = settle(map[string]merge.File{"a": file(1), "b": file(1)}, map[string]merge.File{"a": file(2), "b": binary})
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b"}, left)

	_, err = settle(map[string]merge.File{"a": file(1)}, map[string]merge.File{"a": file(2)})
	require.Error(t, err, "ours content error")
	uc.chunks = &stubChunkReader{data: map[domain.Hash][]byte{{1}: []byte("a\nb\n")}}
	_, err = settle(map[string]merge.File{"a": file(1)}, map[string]merge.File{"a": file(2)})
	require.Error(t, err, "theirs content error")
}

func TestStoreMergedContent_UploadError(t *testing.T) {
	uc, _, _ := newStrategyBranch(t)
	wantErr := errors.New("upload failed")
	uc.WithChunkUploader(stubChunkUploader{err: wantErr})

	_, _, err := uc.storeMergedContent(context.Background(), snow.ID(1), "a.txt", 1, []byte("hello\n"))
	require.ErrorIs(t, err, wantErr)
}

func ptr[T any](v T) *T { return &v }

func TestMergeForMergeRequest_RejectsMovedSourceHead(t *testing.T) {
	uc, perm, repo := newStrategyBranch(t)
	targetHead, sourceHead, checked := snow.ID(10), snow.ID(12), snow.ID(11)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
		Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &sourceHead}, nil)

	_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature",
		MergeCommitOptions{Strategy: domain.MergeStrategyFastForward, SourceCommitID: &checked})
	require.True(t, domain.IsErrorConflict(err))
	require.Contains(t, err.Error(), "changed since")
}

func TestMergeForMergeRequest_FastForwardRechecksThePinnedSource(t *testing.T) {
	uc, perm, repo := newStrategyBranch(t)
	targetHead, pinned, pushedLater := snow.ID(10), snow.ID(11), snow.ID(12)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true).Times(2)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 2, ProjectID: 1, Name: "main", CommitID: &targetHead}, nil).Times(2)
	gomock.InOrder(
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &pinned}, nil),
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "feature").
			Return(&domain.Branch{ID: 3, ProjectID: 1, Name: "feature", CommitID: &pushedLater}, nil),
	)

	_, err := uc.MergeForMergeRequest(context.Background(), snow.ID(1), "main", "feature",
		MergeCommitOptions{Strategy: domain.MergeStrategyFastForward, SourceCommitID: &pinned})

	require.True(t, domain.IsErrorConflict(err))
	require.Contains(t, err.Error(), "changed since")
}
