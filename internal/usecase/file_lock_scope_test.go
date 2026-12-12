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
)

func TestFileLock_GlobalScope_Acquire(t *testing.T) {
	t.Run("ignores the branch and takes a project-wide lock", func(t *testing.T) {
		uc, repo, _, perm := newScopedTestFileLock(t, domain.LockScopeGlobal)
		perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
		// no branchRepo expectation: the branch is never resolved
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(nil, nil)
		repo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, lock domain.FileLock) (*domain.FileLock, error) {
				require.Nil(t, lock.BranchID)
				return &lock, nil
			})

		lock, err := uc.Acquire(permissionCtx(7), 1, "ghost-branch", "a.png")
		require.NoError(t, err)
		require.Nil(t, lock.BranchID)
		require.Empty(t, lock.Branch)
	})

	t.Run("a lock on any branch row conflicts", func(t *testing.T) {
		uc, repo, _, perm := newScopedTestFileLock(t, domain.LockScopeGlobal)
		perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(
			[]*domain.FileLock{{ID: 5, Path: "a.png", HeldBy: 8, BranchID: snowPtr(3)}}, nil)

		_, err := uc.Acquire(permissionCtx(7), 1, "main", "a.png")
		var domErr *domain.Error
		require.ErrorAs(t, err, &domErr)
		require.Equal(t, 409, domErr.Code)
	})

	t.Run("project lookup failure", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		perm := NewMockpermissionUsecase(ctrl)
		perm.EXPECT().HasProjectAccess(gomock.Any(), gomock.Any(), domain.PermissionWrite).Return(true)
		perm.EXPECT().HasPathAccess(gomock.Any(), gomock.Any(), gomock.Any(), domain.PermissionWrite).Return(true)
		projects := NewMockfileLockProjects(ctrl)
		projects.EXPECT().Get(gomock.Any(), snow.ID(1)).Return(nil, errors.New("db down"))
		node, err := snow.NewNode(1)
		require.NoError(t, err)
		uc := NewFileLock(NewMockfileLockRepository(ctrl), NewMockbranchRepository(ctrl), projects, perm, node)

		_, err = uc.Acquire(permissionCtx(7), 1, "", "a.png")
		require.EqualError(t, err, "db down")
	})
}

func TestFileLock_GlobalScope_Release(t *testing.T) {
	uc, repo, _, perm := newScopedTestFileLock(t, domain.LockScopeGlobal)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().Get(gomock.Any(), snow.ID(1), "a.png", nil, gomock.Any()).Return(&domain.FileLock{ID: 9, HeldBy: 7}, nil)
	repo.EXPECT().Delete(gomock.Any(), snow.ID(9)).Return(nil)
	require.NoError(t, uc.Release(permissionCtx(7), 1, "whatever", "a.png"))

	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().Get(gomock.Any(), snow.ID(1), "b.png", nil, gomock.Any()).Return(nil, domain.NewErrorNotFound("x"))
	err := uc.Release(permissionCtx(7), 1, "", "b.png")
	require.True(t, domain.IsErrorNotFound(err))
	require.Contains(t, err.Error(), "the project")
}

func TestFileLock_GlobalScope_EnsureLocks(t *testing.T) {
	uc, repo, _, _ := newScopedTestFileLock(t, domain.LockScopeGlobal)
	repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(
		[]*domain.FileLock{{ID: 5, Path: "a.png", HeldBy: 8, BranchID: snowPtr(3)}}, nil).Times(2)

	err := uc.EnsureLocks(permissionCtx(7), 1, devBranchFixture(), []string{"a.png"}, nil, 7)
	require.Error(t, err, "someone else's lock blocks a push to any branch")
	err = uc.EnsureLocks(permissionCtx(7), 1, devBranchFixture(), nil, []string{"a.png"}, 7)
	require.Error(t, err)
}

func TestFileLock_GlobalScope_ReleaseLanded(t *testing.T) {
	t.Run("a push to a non-default branch keeps the locks", func(t *testing.T) {
		uc, _, _, _ := newScopedTestFileLock(t, domain.LockScopeGlobal)
		require.NoError(t, uc.ReleaseLanded(permissionCtx(7), 1, devBranchFixture(), []string{"a.png"}, 7))
	})

	t.Run("a landing on the default branch releases the holder's exact locks", func(t *testing.T) {
		uc, repo, _, _ := newScopedTestFileLock(t, domain.LockScopeGlobal)
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return([]*domain.FileLock{
			{ID: 1, Path: "a.png", HeldBy: 7},
			{ID: 2, Path: "b.png", HeldBy: 8},
			{ID: 3, Path: "c.png", HeldBy: 7, MergeRequestID: snowPtr(4)},
		}, nil)
		repo.EXPECT().Delete(gomock.Any(), snow.ID(1)).Return(nil)
		require.NoError(t, uc.ReleaseLanded(permissionCtx(7), 1, defaultBranchFixture(), []string{"a.png", "b.png", "c.png"}, 7))
	})

	t.Run("project lookup failure", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		projects := NewMockfileLockProjects(ctrl)
		projects.EXPECT().Get(gomock.Any(), snow.ID(1)).Return(nil, errors.New("db down")).Times(3)
		repo := NewMockfileLockRepository(ctrl)
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(nil, nil)
		repo.EXPECT().DeleteByMergeRequest(gomock.Any(), snow.ID(1), snow.ID(5)).Return(nil)
		uc := NewFileLock(repo, NewMockbranchRepository(ctrl), projects, NewMockpermissionUsecase(ctrl), nil)
		require.EqualError(t, uc.ReleaseLanded(permissionCtx(7), 1, defaultBranchFixture(), []string{"a.png"}, 7), "db down")
		require.EqualError(t, uc.EnsureLocks(permissionCtx(7), 1, defaultBranchFixture(), []string{"a.png"}, nil, 7), "db down")
		require.EqualError(t, uc.ReleaseMergedRequest(permissionCtx(7), 1, 5, defaultBranchFixture(), []string{"a.png"}, 7), "db down")
	})
}

func TestFileLock_ReleaseMergedRequest(t *testing.T) {
	authorLocks := []*domain.FileLock{
		{ID: 1, Path: "a.png", HeldBy: 7},
		{ID: 2, Path: "dir", HeldBy: 7},
		{ID: 3, Path: "b.png", HeldBy: 8},
	}

	t.Run("global scope into the default branch releases the author's locks", func(t *testing.T) {
		uc, repo, _, _ := newScopedTestFileLock(t, domain.LockScopeGlobal)
		gomock.InOrder(
			repo.EXPECT().DeleteByMergeRequest(gomock.Any(), snow.ID(1), snow.ID(5)).Return(nil),
			repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(authorLocks, nil),
			repo.EXPECT().Delete(gomock.Any(), snow.ID(1)).Return(nil),
		)
		require.NoError(t, uc.ReleaseMergedRequest(permissionCtx(9), 1, 5, defaultBranchFixture(), []string{"a.png", "b.png"}, 7))
	})

	t.Run("global scope into another branch only drops the request's locks", func(t *testing.T) {
		uc, repo, _, _ := newScopedTestFileLock(t, domain.LockScopeGlobal)
		repo.EXPECT().DeleteByMergeRequest(gomock.Any(), snow.ID(1), snow.ID(5)).Return(nil)
		require.NoError(t, uc.ReleaseMergedRequest(permissionCtx(9), 1, 5, devBranchFixture(), []string{"a.png"}, 7))
	})

	t.Run("branch scope keeps the author's own locks", func(t *testing.T) {
		uc, repo, _, _ := newScopedTestFileLock(t, domain.LockScopeBranch)
		repo.EXPECT().DeleteByMergeRequest(gomock.Any(), snow.ID(1), snow.ID(5)).Return(nil)
		require.NoError(t, uc.ReleaseMergedRequest(permissionCtx(9), 1, 5, defaultBranchFixture(), []string{"a.png"}, 7))
	})

	t.Run("no landed paths", func(t *testing.T) {
		uc, repo, _, _ := newScopedTestFileLock(t, domain.LockScopeGlobal)
		repo.EXPECT().DeleteByMergeRequest(gomock.Any(), snow.ID(1), snow.ID(5)).Return(nil)
		require.NoError(t, uc.ReleaseMergedRequest(permissionCtx(9), 1, 5, defaultBranchFixture(), nil, 7))
	})

	t.Run("delete failure", func(t *testing.T) {
		uc, repo, _, _ := newScopedTestFileLock(t, domain.LockScopeGlobal)
		repo.EXPECT().DeleteByMergeRequest(gomock.Any(), snow.ID(1), snow.ID(5)).Return(errors.New("boom"))
		require.EqualError(t, uc.ReleaseMergedRequest(permissionCtx(9), 1, 5, defaultBranchFixture(), []string{"a.png"}, 7), "boom")
	})
}

func newSwitchFileLock(t *testing.T, current domain.LockScope) (*FileLock, *MockfileLockRepository, *MockfileLockProjects, *captureRecorder) {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo := NewMockfileLockRepository(ctrl)
	projects := NewMockfileLockProjects(ctrl)
	projects.EXPECT().Get(gomock.Any(), snow.ID(1)).Return(
		&domain.Project{ID: 1, Settings: domain.ProjectSettings{LockScope: current}}, nil).AnyTimes()
	rec := &captureRecorder{}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	uc := NewFileLock(repo, NewMockbranchRepository(ctrl), projects, NewMockpermissionUsecase(ctrl), nil).
		WithClock(func() time.Time { return now }).WithAudit(rec)
	return uc, repo, projects, rec
}

func TestFileLock_SetLockScope(t *testing.T) {
	ctx := permissionCtx(7)

	t.Run("rejects unknown values", func(t *testing.T) {
		uc, _, _, _ := newSwitchFileLock(t, "")
		for _, scope := range []domain.LockScope{"", "weird"} {
			err := uc.SetLockScope(ctx, 1, scope)
			var domErr *domain.Error
			require.ErrorAs(t, err, &domErr)
			require.Equal(t, 400, domErr.Code)
		}
	})

	t.Run("unchanged scope is a no-op", func(t *testing.T) {
		uc, _, _, rec := newSwitchFileLock(t, "")
		require.NoError(t, uc.SetLockScope(ctx, 1, domain.LockScopeGlobal))
		require.Empty(t, rec.entries)
	})

	t.Run("global to branch changes no lock and is audited", func(t *testing.T) {
		uc, _, projects, rec := newSwitchFileLock(t, domain.LockScopeGlobal)
		projects.EXPECT().SetSetting(gomock.Any(), snow.ID(1), "lock_scope", "branch").Return(nil)
		require.NoError(t, uc.SetLockScope(ctx, 1, domain.LockScopeBranch))
		entry := rec.only(t)
		requireActor(t, entry, domain.AuditProjectLockScopeChanged)
		require.Equal(t, map[string]any{"from": "global", "to": "branch"}, entry.Metadata)
		require.Equal(t, snow.ID(1), *entry.ProjectID)
	})

	t.Run("branch to global converts the branch locks", func(t *testing.T) {
		uc, repo, projects, rec := newSwitchFileLock(t, domain.LockScopeBranch)
		repo.EXPECT().DeleteExpired(gomock.Any(), snow.ID(1), gomock.Any()).Return(nil)
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return([]*domain.FileLock{
			{ID: 1, Path: "a.png", HeldBy: 7, BranchID: snowPtr(3)},
			{ID: 2, Path: "dir", HeldBy: 7, BranchID: snowPtr(3)},
			{ID: 3, Path: "dir/x.png", HeldBy: 7, BranchID: snowPtr(4)}, // same holder may overlap
			{ID: 4, Path: "g.png", HeldBy: 8},
		}, nil)
		gomock.InOrder(
			repo.EXPECT().ClearBranchScope(gomock.Any(), snow.ID(1)).Return(nil),
			projects.EXPECT().SetSetting(gomock.Any(), snow.ID(1), "lock_scope", "global").Return(nil),
		)
		require.NoError(t, uc.SetLockScope(ctx, 1, domain.LockScopeGlobal))
		require.Equal(t, map[string]any{"from": "branch", "to": "global"}, rec.only(t).Metadata)
	})

	t.Run("clashing locks refuse the switch and change nothing", func(t *testing.T) {
		uc, repo, _, rec := newSwitchFileLock(t, domain.LockScopeBranch)
		var locks []*domain.FileLock
		for i := 0; i < 12; i++ {
			path := string(rune('a'+i)) + ".png"
			locks = append(locks,
				&domain.FileLock{ID: snow.ID(100 + i), Path: path, HeldBy: 7, BranchID: snowPtr(3)},
				&domain.FileLock{ID: snow.ID(200 + i), Path: path, HeldBy: 7})
		}
		locks = append(locks,
			&domain.FileLock{ID: 1, Path: "dir/p.png", HeldBy: 7, BranchID: snowPtr(3)},
			&domain.FileLock{ID: 2, Path: "dir", HeldBy: 8})
		repo.EXPECT().DeleteExpired(gomock.Any(), snow.ID(1), gomock.Any()).Return(nil)
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(locks, nil)

		err := uc.SetLockScope(ctx, 1, domain.LockScopeGlobal)
		var domErr *domain.Error
		require.ErrorAs(t, err, &domErr)
		require.Equal(t, 409, domErr.Code)
		require.Contains(t, domErr.Message, `"a.png"`)
		require.Contains(t, domErr.Message, `"dir"`)
		require.Contains(t, domErr.Message, "(and 4 more)")
		require.Empty(t, rec.entries)
	})

	t.Run("failures", func(t *testing.T) {
		wantErr := errors.New("boom")
		uc, repo, _, _ := newSwitchFileLock(t, domain.LockScopeBranch)
		repo.EXPECT().DeleteExpired(gomock.Any(), snow.ID(1), gomock.Any()).Return(wantErr)
		require.ErrorIs(t, uc.SetLockScope(ctx, 1, domain.LockScopeGlobal), wantErr)

		uc, repo, _, _ = newSwitchFileLock(t, domain.LockScopeBranch)
		repo.EXPECT().DeleteExpired(gomock.Any(), snow.ID(1), gomock.Any()).Return(nil)
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(nil, wantErr)
		require.ErrorIs(t, uc.SetLockScope(ctx, 1, domain.LockScopeGlobal), wantErr)

		uc, repo, _, _ = newSwitchFileLock(t, domain.LockScopeBranch)
		repo.EXPECT().DeleteExpired(gomock.Any(), snow.ID(1), gomock.Any()).Return(nil)
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(nil, nil)
		repo.EXPECT().ClearBranchScope(gomock.Any(), snow.ID(1)).Return(wantErr)
		require.ErrorIs(t, uc.SetLockScope(ctx, 1, domain.LockScopeGlobal), wantErr)

		uc, _, projects, _ := newSwitchFileLock(t, domain.LockScopeGlobal)
		projects.EXPECT().SetSetting(gomock.Any(), snow.ID(1), "lock_scope", "branch").Return(wantErr)
		require.ErrorIs(t, uc.SetLockScope(ctx, 1, domain.LockScopeBranch), wantErr)
	})

	t.Run("project lookup failure", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		projects := NewMockfileLockProjects(ctrl)
		projects.EXPECT().Get(gomock.Any(), snow.ID(1)).Return(nil, errors.New("db down"))
		uc := NewFileLock(NewMockfileLockRepository(ctrl), NewMockbranchRepository(ctrl), projects, NewMockpermissionUsecase(ctrl), nil)
		require.EqualError(t, uc.SetLockScope(ctx, 1, domain.LockScopeBranch), "db down")
	})
}

func TestFileLock_GlobalScope_MergeRequestLocks(t *testing.T) {
	uc, repo, _, _ := newScopedTestFileLock(t, domain.LockScopeGlobal)
	repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return(
		[]*domain.FileLock{{ID: 5, Path: "taken.png", HeldBy: 8, BranchID: snowPtr(3)}}, nil).Times(2)
	repo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, lock domain.FileLock) (*domain.FileLock, error) {
			require.Nil(t, lock.BranchID, "merge-request locks are project-global")
			return &lock, nil
		})

	require.NoError(t, uc.EnsureMergeRequestLocks(permissionCtx(7), 1, 5, devBranchFixture(), []string{"free.png"}, 7, 7))
	require.Error(t, uc.EnsureMergeRequestLocks(permissionCtx(7), 1, 5, devBranchFixture(), []string{"taken.png"}, 7, 7))
}

// EnsureLocks must list the locks before reading the project scope, so a
// concurrent branch->global switch can never leave a filter laxer than the rows.
func TestFileLock_EnsureLocks_ListsBeforeScope(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo := NewMockfileLockRepository(ctrl)
	projects := NewMockfileLockProjects(ctrl)
	node, err := snow.NewNode(1)
	require.NoError(t, err)
	uc := NewFileLock(repo, NewMockbranchRepository(ctrl), projects, NewMockpermissionUsecase(ctrl), node)

	featureID := snow.ID(3)
	other := &domain.FileLock{ID: 9, Path: "new.png", HeldBy: 3, BranchID: &featureID}
	gomock.InOrder(
		repo.EXPECT().ListProject(gomock.Any(), snow.ID(1), gomock.Any()).Return([]*domain.FileLock{other}, nil),
		projects.EXPECT().Get(gomock.Any(), snow.ID(1)).Return(
			&domain.Project{ID: 1, Settings: domain.ProjectSettings{LockScope: domain.LockScopeGlobal}}, nil),
	)
	pushBranch := &domain.Branch{ID: 4, ProjectID: 1, Name: "other"}
	err = uc.EnsureLocks(context.Background(), 1, pushBranch, nil, []string{"new.png"}, 7)
	require.Error(t, err)
	require.True(t, domain.IsErrorConflict(err), "got %v", err)
}
