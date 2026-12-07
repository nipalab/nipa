package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
)

// nopSink accepts every entry; failAt fails the call with that number.
type nopSink struct {
	calls  int
	failAt int
}

func (s *nopSink) step() error {
	s.calls++
	if s.calls == s.failAt {
		return errors.New("client gone")
	}
	return nil
}

func (s *nopSink) Dir(int32, string, domain.Hash) error { return s.step() }
func (s *nopSink) File(*domain.File) error              { return s.step() }

func streamFixture(t *testing.T) (*Branch, *MockpermissionUsecase, *MockbranchRepository) {
	t.Helper()
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	return NewBranch(perm, repo, newTestBranchNode(t)), perm, repo
}

// oneFileRoot is a stored root holding a.txt, its hash sound.
func oneFileRoot() (*domain.TreeNode, *domain.File) {
	f := &domain.File{ID: 7, Name: "a.txt", Mode: 0o644, Hash: domain.Hash{1}}
	hash := treehash.TreeHash([]treehash.FileEntry{{Name: f.Name, Hash: f.Hash, Mode: f.Mode}}, nil)
	return &domain.TreeNode{ID: 100, Name: "root", Hash: hash}, f
}

func TestManifestStreamEntryPoints(t *testing.T) {
	ctx := context.Background()
	project, commitID := snow.ID(42), snow.ID(9)
	boom := errors.New("db down")

	t.Run("no read access", func(t *testing.T) {
		b, perm, _ := streamFixture(t)
		perm.EXPECT().HasProjectAccess(gomock.Any(), project, domain.PermissionRead).Return(false).Times(3)
		_, err := b.GetTreeManifestStream(ctx, project, "main", nil, "", true)
		require.True(t, domain.IsErrorNoPermission(err))
		_, err = b.GetCommitTreeManifestStream(ctx, project, commitID, nil, true)
		require.True(t, domain.IsErrorNoPermission(err))
		_, _, err = b.GetCommitStream(ctx, project, commitID)
		require.True(t, domain.IsErrorNoPermission(err))
	})

	t.Run("bad sparse paths", func(t *testing.T) {
		b, perm, _ := streamFixture(t)
		perm.EXPECT().HasProjectAccess(gomock.Any(), project, domain.PermissionRead).Return(true).Times(2)
		_, err := b.GetTreeManifestStream(ctx, project, "main", []string{"../x"}, "", true)
		require.Error(t, err)
		_, err = b.GetCommitTreeManifestStream(ctx, project, commitID, []string{"../x"}, true)
		require.Error(t, err)
	})

	t.Run("branch lookups", func(t *testing.T) {
		b, perm, repo := streamFixture(t)
		perm.EXPECT().HasProjectAccess(gomock.Any(), project, domain.PermissionRead).Return(true).AnyTimes()
		repo.EXPECT().GetBranchByName(gomock.Any(), project, "gone").Return(nil, domain.NewErrorRecordNotFound())
		_, err := b.GetTreeManifestStream(ctx, project, "gone", nil, "", true)
		require.True(t, domain.IsErrorNotFound(err))

		repo.EXPECT().GetBranchByName(gomock.Any(), project, "broken").Return(nil, boom)
		_, err = b.GetTreeManifestStream(ctx, project, "broken", nil, "", true)
		require.ErrorIs(t, err, boom)

		repo.EXPECT().GetBranchByName(gomock.Any(), project, "empty").Return(&domain.Branch{Name: "empty"}, nil).Times(2)
		stream, err := b.GetTreeManifestStream(ctx, project, "empty", nil, "", true)
		require.NoError(t, err)
		require.Nil(t, stream, "an empty branch has no tree")
		_, err = b.GetTreeManifestStream(ctx, project, "empty", []string{"src"}, "", true)
		require.True(t, domain.IsErrorNotFound(err))

		repo.EXPECT().GetBranchByName(gomock.Any(), project, "main").Return(&domain.Branch{Name: "main", CommitID: &commitID}, nil)
		repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(nil, boom)
		_, err = b.GetTreeManifestStream(ctx, project, "main", nil, "", true)
		require.ErrorIs(t, err, boom)
	})

	t.Run("unchanged tree hash", func(t *testing.T) {
		b, perm, repo := streamFixture(t)
		root, file := oneFileRoot()
		perm.EXPECT().HasProjectAccess(gomock.Any(), project, domain.PermissionRead).Return(true).AnyTimes()
		repo.EXPECT().GetBranchByName(gomock.Any(), project, "main").Return(&domain.Branch{Name: "main", CommitID: &commitID}, nil).AnyTimes()
		repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(&domain.Commit{ID: commitID, ProjectID: project, TreeID: 100}, nil).AnyTimes()
		repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).DoAndReturn(func(context.Context, int64) (*domain.TreeNode, error) {
			clone := *root
			return &clone, nil
		}).AnyTimes()

		// Unfiltered: the stored root hash answers without a read.
		perm.EXPECT().CompileFilter(gomock.Any(), project, domain.PermissionRead).Return(AllowAllFilter(), nil)
		stream, err := b.GetTreeManifestStream(ctx, project, "main", nil, root.Hash.String(), true)
		require.NoError(t, err)
		require.Nil(t, stream)

		// Filtered: the manifest hash is compared after planning.
		filter := &PathFilter{set: &permissionSet{defaults: []*domain.ProjectPathPermission{{PathPrefix: "", Permission: domain.PermissionRead}}}, permission: domain.PermissionRead}
		perm.EXPECT().CompileFilter(gomock.Any(), project, domain.PermissionRead).Return(filter, nil).Times(2)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {file}}, nil).Times(2)
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(nil, nil).Times(2)
		stream, err = b.GetTreeManifestStream(ctx, project, "main", nil, root.Hash.String(), true)
		require.NoError(t, err)
		require.Nil(t, stream)
		stream, err = b.GetTreeManifestStream(ctx, project, "main", nil, "", true)
		require.NoError(t, err)
		require.Equal(t, root.Hash, stream.RootHash())
	})

	t.Run("commit lookups", func(t *testing.T) {
		b, perm, repo := streamFixture(t)
		perm.EXPECT().HasProjectAccess(gomock.Any(), project, domain.PermissionRead).Return(true).AnyTimes()
		repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(&domain.Commit{ID: commitID, ProjectID: 1, TreeID: 100}, nil).Times(2)
		_, err := b.GetCommitTreeManifestStream(ctx, project, commitID, nil, true)
		require.True(t, domain.IsErrorNotFound(err), "a commit of another project")
		_, _, err = b.GetCommitStream(ctx, project, commitID)
		require.True(t, domain.IsErrorNotFound(err))

		other := snow.ID(10)
		repo.EXPECT().GetCommit(gomock.Any(), other).Return(&domain.Commit{ID: other, ProjectID: project, TreeID: 200}, nil).Times(4)
		repo.EXPECT().GetTreeNode(gomock.Any(), int64(200)).Return(nil, boom)
		_, err = b.GetCommitTreeManifestStream(ctx, project, other, nil, true)
		require.ErrorIs(t, err, boom)
		repo.EXPECT().GetTreeNode(gomock.Any(), int64(200)).Return(nil, boom)
		_, _, err = b.GetCommitStream(ctx, project, other)
		require.ErrorIs(t, err, boom)
		repo.EXPECT().GetTreeNode(gomock.Any(), int64(200)).Return(&domain.TreeNode{ID: 200, Hash: emptyTreeHash}, nil)
		perm.EXPECT().CompileFilter(gomock.Any(), project, domain.PermissionRead).Return(nil, boom)
		_, _, err = b.GetCommitStream(ctx, project, other)
		require.ErrorIs(t, err, boom)

		// An empty root is a manifest of one directory and no read.
		repo.EXPECT().GetTreeNode(gomock.Any(), int64(200)).Return(&domain.TreeNode{ID: 200, Name: "root", Hash: emptyTreeHash}, nil)
		perm.EXPECT().CompileFilter(gomock.Any(), project, domain.PermissionRead).Return(AllowAllFilter(), nil)
		commit, stream, err := b.GetCommitStream(ctx, project, other)
		require.NoError(t, err)
		require.Equal(t, other, commit.ID)
		require.Equal(t, emptyTreeHash, stream.RootHash())
		sink := &nopSink{}
		require.NoError(t, stream.Send(ctx, sink))
		require.Equal(t, 1, sink.calls)
	})
}

func TestManifestStreamReadFailures(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("db down")
	root, file := oneFileRoot()
	plan := func(t *testing.T, repo *MockbranchRepository, b *Branch, filter *PathFilter) (*ManifestStream, error) {
		t.Helper()
		node := *root
		return b.planManifest(ctx, &node, "", true, filter, nil)
	}

	t.Run("file metadata", func(t *testing.T) {
		b, _, repo := streamFixture(t)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(nil, boom)
		_, err := plan(t, repo, b, AllowAllFilter())
		require.ErrorIs(t, err, boom)
	})
	t.Run("children", func(t *testing.T) {
		b, _, repo := streamFixture(t)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {file}}, nil)
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(nil, boom)
		_, err := plan(t, repo, b, AllowAllFilter())
		require.ErrorIs(t, err, boom)
	})
	t.Run("dropped files read again for a rehash", func(t *testing.T) {
		SetManifestStreamBudgets(t, 500, 100000, 20000, 0)
		b, _, repo := streamFixture(t)
		// The root is sound but its child is not stored as listed, so the
		// root's hash has to be recomputed from its dropped files.
		child := &domain.TreeNode{ID: 101, Name: "sub", Hash: domain.Hash{9}}
		hash := treehash.TreeHash([]treehash.FileEntry{{Name: file.Name, Hash: file.Hash, Mode: file.Mode}}, []treehash.TreeEntry{{Name: "sub", Hash: child.Hash}})
		node := &domain.TreeNode{ID: 100, Name: "root", Hash: hash}
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {file}}, nil)
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {child}}, nil)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{101}).Return(nil, nil)
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{101}).Return(nil, nil)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(nil, boom)
		_, err := b.planManifest(ctx, node, "", true, AllowAllFilter(), nil)
		require.ErrorIs(t, err, boom)
	})
	t.Run("sending", func(t *testing.T) {
		SetManifestStreamBudgets(t, 500, 100000, 20000, 0)
		b, _, repo := streamFixture(t)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {file}}, nil)
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(nil, nil)
		stream, err := plan(t, repo, b, AllowAllFilter())
		require.NoError(t, err)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(nil, boom)
		require.ErrorIs(t, stream.Send(ctx, &nopSink{}), boom, "the dropped files are read again")

		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.File{100: {file}}, nil).AnyTimes()
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(nil, nil)
		stream, err = plan(t, repo, b, AllowAllFilter())
		require.NoError(t, err)
		repo.EXPECT().ListChunksByFiles(gomock.Any(), []int64{7}).Return(nil, boom)
		require.ErrorIs(t, stream.Send(ctx, &nopSink{}), boom)
	})
	t.Run("sink", func(t *testing.T) {
		b, _, repo := streamFixture(t)
		repo.EXPECT().ListFileMetaByTrees(gomock.Any(), gomock.Any()).Return(map[int64][]*domain.File{100: {file}, 101: {file}}, nil).AnyTimes()
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{100}).Return(map[int64][]*domain.TreeNode{100: {{ID: 101, Name: "sub", Hash: domain.Hash{3}}}}, nil).AnyTimes()
		repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), []int64{101}).Return(nil, nil).AnyTimes()
		repo.EXPECT().ListChunksByFiles(gomock.Any(), gomock.Any()).Return(map[int64][]domain.Chunk{7: {{Hash: domain.Hash{4}, SizeBytes: 3}}}, nil).AnyTimes()
		for _, budgets := range [][4]int{{500, 100000, 20000, 100000}, {500, 100000, 1, 100000}} {
			SetManifestStreamBudgets(t, budgets[0], budgets[1], budgets[2], budgets[3])
			// Root, a.txt, sub, sub/a.txt: fail at each.
			for failAt := 1; failAt <= 4; failAt++ {
				stream, err := plan(t, repo, b, AllowAllFilter())
				require.NoError(t, err)
				require.EqualError(t, stream.Send(ctx, &nopSink{failAt: failAt}), "client gone")
			}
		}
	})
}

func TestManifestStream_PlanBatchFollowsWidth(t *testing.T) {
	SetManifestStreamBudgets(t, 500, 1000, 20000, 100000)
	s := &ManifestStream{}
	require.Equal(t, 500, s.planBatch(), "nothing read yet")
	s.planDirs, s.planSeen = 10, 10
	require.Equal(t, 500, s.planBatch(), "narrow directories")
	s.planDirs, s.planSeen = 10, 100*10
	require.Equal(t, 10, s.planBatch(), "100 files a directory: 1000 files a read")
	s.planDirs, s.planSeen = 1, 1000000
	require.Equal(t, 1, s.planBatch(), "one directory at a time, at least")
}
