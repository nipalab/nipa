package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

func newTestProject(t *testing.T) (*Project, *MockprojectRepository, *MockprojectAccess, *MockorgAuthorizer) {
	t.Helper()

	ctrl := gomock.NewController(t)
	repo := NewMockprojectRepository(ctrl)
	perm := NewMockprojectAccess(ctrl)
	orgs := NewMockorgAuthorizer(ctrl)
	node, err := snow.NewNode(1)
	require.NoError(t, err)
	return NewProject(repo, node, perm, orgs), repo, perm, orgs
}

func TestProject_List_FiltersHiddenProjects(t *testing.T) {
	project, repo, perm, _ := newTestProject(t)
	ctx := permissionCtx(42)

	repo.EXPECT().ListByOrgID(gomock.Any(), snow.ID(1)).Return([]domain.Project{
		{ID: 10, OrgID: 1, Name: "visible"},
		{ID: 11, OrgID: 1, Name: "hidden"},
	}, nil)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(10), domain.PermissionRead).Return(true)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(11), domain.PermissionRead).Return(false)

	projects, err := project.List(ctx, snow.ID(1))
	require.NoError(t, err)
	require.Len(t, projects, 1)
	require.Equal(t, "visible", projects[0].Name)
}

func TestProject_List_RepoError(t *testing.T) {
	wantErr := errors.New("db down")
	project, repo, _, _ := newTestProject(t)

	repo.EXPECT().ListByOrgID(gomock.Any(), snow.ID(1)).Return(nil, wantErr)

	_, err := project.List(permissionCtx(42), snow.ID(1))
	require.ErrorIs(t, err, wantErr)
}

func TestProject_Get(t *testing.T) {
	project, repo, perm, _ := newTestProject(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(10), domain.PermissionRead).Return(true)
	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, Name: "game"}, nil)

	got, err := project.Get(permissionCtx(42), snow.ID(10))
	require.NoError(t, err)
	require.Equal(t, "game", got.Name)
}

func TestProject_Get_HiddenIsNotFound(t *testing.T) {
	project, _, perm, _ := newTestProject(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(10), domain.PermissionRead).Return(false)

	_, err := project.Get(permissionCtx(42), snow.ID(10))
	require.True(t, domain.IsErrorNotFound(err))
}

func TestProject_Create_GlobalAdmin(t *testing.T) {
	project, repo, _, _ := newTestProject(t)
	ctx := permissionCtx(42, withAdmin())

	repo.EXPECT().GetByOrgIDAndSlug(gomock.Any(), snow.ID(1), "my-game").
		Return(nil, domain.NewErrorRecordNotFound())
	repo.EXPECT().CreateWithDefaultBranch(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, created domain.Project, branch domain.Branch) (*domain.Project, error) {
			require.NotZero(t, created.ID)
			require.Equal(t, snow.ID(1), created.OrgID)
			require.Equal(t, "My Game", created.Name)
			require.Equal(t, "my-game", created.Slug)
			require.Equal(t, "fun", created.Description)
			require.NotZero(t, branch.ID)
			require.Equal(t, created.ID, branch.ProjectID)
			require.Equal(t, "main", branch.Name)
			require.True(t, branch.IsDefault)
			require.Nil(t, branch.CommitID)
			return &created, nil
		},
	)

	got, err := project.Create(ctx, snow.ID(1), " My Game ", " fun ", "", nil)
	require.NoError(t, err)
	require.Equal(t, "my-game", got.Slug)
}

func TestProject_Create_OrgOwner(t *testing.T) {
	project, repo, _, orgs := newTestProject(t)
	ctx := permissionCtx(42)

	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(true, nil)
	repo.EXPECT().GetByOrgIDAndSlug(gomock.Any(), snow.ID(1), "assets").Return(nil, domain.NewErrorRecordNotFound())
	repo.EXPECT().CreateWithDefaultBranch(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, created domain.Project, _ domain.Branch) (*domain.Project, error) {
			return &created, nil
		},
	)

	_, err := project.Create(ctx, snow.ID(1), "Assets", "", "assets", nil)
	require.NoError(t, err)
}

func TestProject_Create_NoPermission(t *testing.T) {
	project, _, _, orgs := newTestProject(t)

	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(false, nil)

	_, err := project.Create(permissionCtx(42), snow.ID(1), "Assets", "", "", nil)
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestProject_Create_Validation(t *testing.T) {
	project, _, _, _ := newTestProject(t)
	ctx := permissionCtx(42, withAdmin())

	_, err := project.Create(ctx, snow.ID(1), "  ", "", "", nil)
	requireUserError(t, err)

	_, err = project.Create(ctx, snow.ID(1), "Assets", "", "Bad Slug", nil)
	requireUserError(t, err)

	_, err = project.Create(ctx, snow.ID(1), "!!!", "", "", nil)
	requireUserError(t, err)
}

func TestProject_Create_ReservedSlug(t *testing.T) {
	project, _, _, _ := newTestProject(t)
	ctx := permissionCtx(42, withAdmin())

	for _, slug := range []string{"new", "settings"} {
		_, err := project.Create(ctx, snow.ID(1), "Assets", "", slug, nil)
		require.Error(t, err, "slug %q must be reserved", slug)
		requireUserError(t, err)
	}

	_, err := project.Create(ctx, snow.ID(1), "Settings", "", "", nil)
	requireUserError(t, err)
}

func TestProject_Create_DuplicateSlug(t *testing.T) {
	project, repo, _, _ := newTestProject(t)

	repo.EXPECT().GetByOrgIDAndSlug(gomock.Any(), snow.ID(1), "assets").
		Return(&domain.Project{ID: 9, Slug: "assets"}, nil)

	_, err := project.Create(permissionCtx(42, withAdmin()), snow.ID(1), "Assets", "", "assets", nil)
	require.True(t, domain.IsErrorConflict(err))
}

func TestProject_Create_SlugCheckError(t *testing.T) {
	wantErr := errors.New("db down")
	project, repo, _, _ := newTestProject(t)

	repo.EXPECT().GetByOrgIDAndSlug(gomock.Any(), snow.ID(1), "assets").Return(nil, wantErr)

	_, err := project.Create(permissionCtx(42, withAdmin()), snow.ID(1), "Assets", "", "assets", nil)
	require.ErrorIs(t, err, wantErr)
}

func TestProject_Create_RepositoryError(t *testing.T) {
	wantErr := errors.New("db down")
	project, repo, _, _ := newTestProject(t)

	repo.EXPECT().GetByOrgIDAndSlug(gomock.Any(), snow.ID(1), "assets").
		Return(nil, domain.NewErrorRecordNotFound())
	repo.EXPECT().CreateWithDefaultBranch(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, wantErr)

	_, err := project.Create(permissionCtx(42, withAdmin()), snow.ID(1), "Assets", "", "assets", nil)
	require.ErrorIs(t, err, wantErr)
}

func TestProject_Create_StorageAssigner(t *testing.T) {
	project, repo, _, _ := newTestProject(t)
	assigner := NewMockProjectStorageAssigner(gomock.NewController(t))
	project.WithStorageAssigner(assigner)
	server := snow.ID(77)

	repo.EXPECT().GetByOrgIDAndSlug(gomock.Any(), snow.ID(1), "assets").Return(nil, domain.NewErrorRecordNotFound())
	repo.EXPECT().CreateWithDefaultBranch(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, created domain.Project, _ domain.Branch) (*domain.Project, error) {
			return &created, nil
		},
	)
	var assigned snow.ID
	assigner.EXPECT().Assign(gomock.Any(), snow.ID(1), gomock.Any(), &server).DoAndReturn(
		func(_ context.Context, _, projectID snow.ID, _ *snow.ID) error {
			assigned = projectID
			return nil
		},
	)

	got, err := project.Create(permissionCtx(42, withAdmin()), snow.ID(1), "Assets", "", "assets", &server)
	require.NoError(t, err)
	require.Equal(t, got.ID, assigned)
}

func TestProject_Create_StorageAssignerWithoutRequest(t *testing.T) {
	project, repo, _, _ := newTestProject(t)
	assigner := NewMockProjectStorageAssigner(gomock.NewController(t))
	project.WithStorageAssigner(assigner)

	repo.EXPECT().GetByOrgIDAndSlug(gomock.Any(), snow.ID(1), "assets").Return(nil, domain.NewErrorRecordNotFound())
	repo.EXPECT().CreateWithDefaultBranch(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, created domain.Project, _ domain.Branch) (*domain.Project, error) {
			return &created, nil
		},
	)
	assigner.EXPECT().Assign(gomock.Any(), snow.ID(1), gomock.Any(), nil).Return(nil)

	_, err := project.Create(permissionCtx(42, withAdmin()), snow.ID(1), "Assets", "", "assets", nil)
	require.NoError(t, err)
}

func TestProject_Create_StorageAssignerRefuses(t *testing.T) {
	project, repo, _, _ := newTestProject(t)
	assigner := NewMockProjectStorageAssigner(gomock.NewController(t))
	rec := &captureRecorder{}
	project.WithStorageAssigner(assigner).WithAudit(rec)
	server := snow.ID(77)

	repo.EXPECT().GetByOrgIDAndSlug(gomock.Any(), snow.ID(1), "assets").Return(nil, domain.NewErrorRecordNotFound())
	repo.EXPECT().CreateWithDefaultBranch(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, created domain.Project, _ domain.Branch) (*domain.Project, error) {
			return &created, nil
		},
	)
	assigner.EXPECT().Assign(gomock.Any(), snow.ID(1), gomock.Any(), &server).Return(domain.NewErrorNoPermission())

	_, err := project.Create(permissionCtx(42, withAdmin()), snow.ID(1), "Assets", "", "assets", &server)
	require.True(t, domain.IsErrorNoPermission(err))
	require.Empty(t, rec.entries)
}

func TestProject_Create_StorageServerWithoutAssigner(t *testing.T) {
	project, _, _, _ := newTestProject(t)
	server := snow.ID(77)

	_, err := project.Create(permissionCtx(42, withAdmin()), snow.ID(1), "Assets", "", "assets", &server)
	requireUserError(t, err)
	require.Contains(t, err.Error(), "storage servers are not available")
}

func TestProject_Update_ProjectAdmin(t *testing.T) {
	project, repo, perm, _ := newTestProject(t)
	ctx := permissionCtx(42)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(10)).Return(true)
	repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, updated domain.Project) (*domain.Project, error) {
			require.Equal(t, "Renamed", updated.Name)
			require.Equal(t, "new description", updated.Description)
			return &updated, nil
		},
	)

	got, err := project.Update(ctx, snow.ID(10), " Renamed ", " new description ")
	require.NoError(t, err)
	require.Equal(t, "Renamed", got.Name)
}

func TestProject_Update_OrgOwner(t *testing.T) {
	project, repo, perm, orgs := newTestProject(t)
	ctx := permissionCtx(42)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(10)).Return(false)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(true, nil)
	repo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(&domain.Project{ID: 10, Name: "Renamed"}, nil)

	_, err := project.Update(ctx, snow.ID(10), "Renamed", "")
	require.NoError(t, err)
}

func TestProject_Update_NoPermission(t *testing.T) {
	project, repo, perm, orgs := newTestProject(t)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(10)).Return(false)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(false, nil)

	_, err := project.Update(permissionCtx(42), snow.ID(10), "Renamed", "")
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestProject_Update_EmptyName(t *testing.T) {
	project, repo, perm, _ := newTestProject(t)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(10)).Return(true)

	_, err := project.Update(permissionCtx(42), snow.ID(10), "  ", "")
	requireUserError(t, err)
}

func TestProject_Update_NotFound(t *testing.T) {
	project, repo, _, _ := newTestProject(t)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(nil, domain.NewErrorRecordNotFound())

	_, err := project.Update(permissionCtx(42), snow.ID(10), "Renamed", "")
	require.True(t, domain.IsErrorNotFound(err))
}

func TestProject_Delete_OrgOwner(t *testing.T) {
	project, repo, _, orgs := newTestProject(t)
	ctx := permissionCtx(42)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(true, nil)
	repo.EXPECT().Delete(gomock.Any(), snow.ID(10)).Return(nil)

	require.NoError(t, project.Delete(ctx, snow.ID(10)))
}

func TestProject_Delete_ReleasesStorage(t *testing.T) {
	project, repo, _, orgs := newTestProject(t)
	ledger := NewMockStorageLedger(gomock.NewController(t))
	rec := &captureRecorder{}
	project.WithStorageLedger(ledger).WithAudit(rec)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1, Name: "Game", Slug: "game"}, nil)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(true, nil)
	gomock.InOrder(
		repo.EXPECT().Delete(gomock.Any(), snow.ID(10)).Return(nil),
		ledger.EXPECT().ReleaseProject(gomock.Any(), snow.ID(10)).Return(int64(4096), nil),
	)

	require.NoError(t, project.Delete(permissionCtx(42), snow.ID(10)))
	require.Equal(t, 1, rec.txs, "delete, release and audit share one transaction")
	entry := rec.only(t)
	require.Equal(t, domain.AuditProjectDeleted, entry.Action)
	require.Equal(t, int64(4096), entry.Metadata["released_bytes"])
	require.Equal(t, "game", entry.Metadata["slug"])
}

func TestProject_Delete_ReleaseErrorFailsTheDelete(t *testing.T) {
	project, repo, _, orgs := newTestProject(t)
	ledger := NewMockStorageLedger(gomock.NewController(t))
	rec := &captureRecorder{}
	project.WithStorageLedger(ledger).WithAudit(rec)
	errRelease := domain.NewErrorDatabase("boom")

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(true, nil)
	repo.EXPECT().Delete(gomock.Any(), snow.ID(10)).Return(nil)
	ledger.EXPECT().ReleaseProject(gomock.Any(), snow.ID(10)).Return(int64(0), errRelease)

	require.ErrorIs(t, project.Delete(permissionCtx(42), snow.ID(10)), errRelease)
	require.Empty(t, rec.entries, "nothing is audited when the transaction fails")
}

func TestProject_Delete_RepoErrorSkipsRelease(t *testing.T) {
	project, repo, _, orgs := newTestProject(t)
	ledger := NewMockStorageLedger(gomock.NewController(t))
	project.WithStorageLedger(ledger)
	errDelete := domain.NewErrorDatabase("boom")

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(true, nil)
	repo.EXPECT().Delete(gomock.Any(), snow.ID(10)).Return(errDelete)

	require.ErrorIs(t, project.Delete(permissionCtx(42), snow.ID(10)), errDelete)
}

func TestProject_Delete_WithoutLedgerAuditsNoReleasedBytes(t *testing.T) {
	project, repo, _, orgs := newTestProject(t)
	rec := &captureRecorder{}
	project.WithAudit(rec)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(true, nil)
	repo.EXPECT().Delete(gomock.Any(), snow.ID(10)).Return(nil)

	require.NoError(t, project.Delete(permissionCtx(42), snow.ID(10)))
	require.NotContains(t, rec.entries[0].Metadata, "released_bytes", "the free server tracks no usage")
}

func TestProject_Delete_NoPermission(t *testing.T) {
	project, repo, _, orgs := newTestProject(t)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(&domain.Project{ID: 10, OrgID: 1}, nil)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(1)).Return(false, nil)

	err := project.Delete(permissionCtx(42), snow.ID(10))
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestProject_Delete_NotFound(t *testing.T) {
	project, repo, _, _ := newTestProject(t)

	repo.EXPECT().Get(gomock.Any(), snow.ID(10)).Return(nil, domain.NewErrorRecordNotFound())

	err := project.Delete(permissionCtx(42), snow.ID(10))
	require.True(t, domain.IsErrorNotFound(err))
}

func TestProject_SetLockScope(t *testing.T) {
	ctx := permissionCtx(42)
	existing := &domain.Project{ID: 5, OrgID: 2, Name: "Game"}

	newUC := func(t *testing.T) (*Project, *MockprojectRepository, *MockprojectAccess, *MockorgAuthorizer, *MockprojectLockScopeSwitcher) {
		project, repo, perm, orgs := newTestProject(t)
		switcher := NewMockprojectLockScopeSwitcher(gomock.NewController(t))
		project.WithLockScopeSwitcher(switcher)
		return project, repo, perm, orgs, switcher
	}

	t.Run("project admin switches and gets the project back", func(t *testing.T) {
		project, repo, perm, _, switcher := newUC(t)
		updated := &domain.Project{ID: 5, Settings: domain.ProjectSettings{LockScope: domain.LockScopeBranch}}
		gomock.InOrder(
			repo.EXPECT().Get(gomock.Any(), snow.ID(5)).Return(existing, nil),
			perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(5)).Return(true),
			switcher.EXPECT().SetLockScope(gomock.Any(), snow.ID(5), domain.LockScopeBranch).Return(nil),
			repo.EXPECT().Get(gomock.Any(), snow.ID(5)).Return(updated, nil),
		)
		got, err := project.SetLockScope(ctx, 5, "branch")
		require.NoError(t, err)
		require.Equal(t, domain.LockScopeBranch, got.Settings.LockScope)
	})

	t.Run("org owner may switch", func(t *testing.T) {
		project, repo, perm, orgs, switcher := newUC(t)
		repo.EXPECT().Get(gomock.Any(), snow.ID(5)).Return(existing, nil).Times(2)
		perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(5)).Return(false)
		orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(2)).Return(true, nil)
		switcher.EXPECT().SetLockScope(gomock.Any(), snow.ID(5), domain.LockScopeGlobal).Return(nil)
		_, err := project.SetLockScope(ctx, 5, "global")
		require.NoError(t, err)
	})

	t.Run("others are refused", func(t *testing.T) {
		project, repo, perm, orgs, _ := newUC(t)
		repo.EXPECT().Get(gomock.Any(), snow.ID(5)).Return(existing, nil)
		perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(5)).Return(false)
		orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(2)).Return(false, nil)
		_, err := project.SetLockScope(ctx, 5, "branch")
		require.True(t, domain.IsErrorNoPermission(err))
	})

	t.Run("invalid value", func(t *testing.T) {
		project, repo, perm, _, _ := newUC(t)
		repo.EXPECT().Get(gomock.Any(), snow.ID(5)).Return(existing, nil).Times(2)
		perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(5)).Return(true).Times(2)
		for _, scope := range []string{"", "nope"} {
			_, err := project.SetLockScope(ctx, 5, scope)
			var domErr *domain.Error
			require.ErrorAs(t, err, &domErr)
			require.Equal(t, 400, domErr.Code)
		}
	})

	t.Run("lookup, switch and reload failures", func(t *testing.T) {
		wantErr := errors.New("boom")
		project, repo, _, _, _ := newUC(t)
		repo.EXPECT().Get(gomock.Any(), snow.ID(5)).Return(nil, wantErr)
		_, err := project.SetLockScope(ctx, 5, "branch")
		require.ErrorIs(t, err, wantErr)

		project, repo, perm, _, switcher := newUC(t)
		repo.EXPECT().Get(gomock.Any(), snow.ID(5)).Return(existing, nil)
		perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(5)).Return(true)
		switcher.EXPECT().SetLockScope(gomock.Any(), snow.ID(5), domain.LockScopeBranch).Return(wantErr)
		_, err = project.SetLockScope(ctx, 5, "branch")
		require.ErrorIs(t, err, wantErr)
	})

	t.Run("without a lock usecase the scope is fixed", func(t *testing.T) {
		project, repo, perm, _ := newTestProject(t)
		repo.EXPECT().Get(gomock.Any(), snow.ID(5)).Return(existing, nil)
		perm.EXPECT().AdminHasProject(gomock.Any(), snow.ID(5)).Return(true)
		_, err := project.SetLockScope(ctx, 5, "branch")
		require.Error(t, err)
	})
}
