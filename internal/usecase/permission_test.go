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

func permissionCtx(userID snow.ID, opts ...func(*domain.Claims)) context.Context {
	claims := domain.Claims{UserID: userID}
	for _, opt := range opts {
		opt(&claims)
	}
	return domain.ContextWithClaim(context.Background(), claims)
}

func withSuperAdmin() func(*domain.Claims) {
	return func(claims *domain.Claims) { claims.IsSuperAdmin = true }
}

func withAdmin() func(*domain.Claims) {
	return func(claims *domain.Claims) { claims.IsAdmin = true }
}

func newTestPermission(t *testing.T, rules []*domain.PBACRule, defaults []*domain.ProjectPathPermission) *Permission {
	t.Helper()
	return newTestPermissionAs(t, rules, defaults, false)
}

func newTestPermissionAs(t *testing.T, rules []*domain.PBACRule, defaults []*domain.ProjectPathPermission, orgOwner bool) *Permission {
	t.Helper()

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)
	repo.EXPECT().ProjectOrgID(gomock.Any(), gomock.Any()).Return(snow.ID(1), nil).AnyTimes()
	repo.EXPECT().ListEffectiveRules(gomock.Any(), gomock.Any(), gomock.Any()).Return(rules, nil).AnyTimes()
	repo.EXPECT().ListPathPermissions(gomock.Any(), gomock.Any()).Return(defaults, nil).AnyTimes()
	users := NewMockuserLookup(ctrl)
	users.EXPECT().GetByID(gomock.Any(), gomock.Any()).Return(&domain.User{}, nil).AnyTimes()
	groups := NewMockgroupLookup(ctrl)
	groups.EXPECT().GetByID(gomock.Any(), gomock.Any()).Return(&domain.Group{OrgID: 1}, nil).AnyTimes()
	orgs := NewMockorgAuthorizer(ctrl)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), gomock.Any()).Return(orgOwner, nil).AnyTimes()
	return NewPermission(repo, users, groups, orgs)
}

func newAllowAllPerm(ctrl *gomock.Controller) *MockpermissionUsecase {
	perm := NewMockpermissionUsecase(ctrl)
	perm.EXPECT().
		CompileFilter(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(AllowAllFilter(), nil).
		AnyTimes()
	perm.EXPECT().
		HasPathAccess(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(true).
		AnyTimes()
	return perm
}

func restrictedPerm(ctrl *gomock.Controller, rules []*domain.PBACRule, defaults []*domain.ProjectPathPermission) *MockpermissionUsecase {
	perm := NewMockpermissionUsecase(ctrl)
	perm.EXPECT().
		CompileFilter(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&PathFilter{
			set:        &permissionSet{rules: rules, defaults: defaults},
			permission: domain.PermissionRead,
		}, nil).
		AnyTimes()
	return perm
}

func TestPermission_HasProjectAccess(t *testing.T) {
	const projectID snow.ID = 1
	const userID snow.ID = 42

	tests := []struct {
		name    string
		ctx     context.Context
		rules   []*domain.PBACRule
		defs    []*domain.ProjectPathPermission
		wantBit domain.Permission
		want    bool
	}{
		{
			name: "no claim",
			ctx:  context.Background(),
			want: false,
		},
		{
			name: "super admin",
			ctx:  permissionCtx(userID, withSuperAdmin()),
			want: true,
		},
		{
			name: "admin",
			ctx:  permissionCtx(userID, withAdmin()),
			want: true,
		},
		{
			name: "regular user without rules",
			ctx:  permissionCtx(userID),
			want: false,
		},
		{
			name:    "regular user with read rule",
			ctx:     permissionCtx(userID),
			rules:   []*domain.PBACRule{{PathPrefix: "assets", Permission: domain.PermissionRead}},
			wantBit: domain.PermissionRead,
			want:    true,
		},
		{
			name:    "regular user with read rule asking write",
			ctx:     permissionCtx(userID),
			rules:   []*domain.PBACRule{{PathPrefix: "assets", Permission: domain.PermissionRead}},
			wantBit: domain.PermissionWrite,
			want:    false,
		},
		{
			name:    "regular user with default permission",
			ctx:     permissionCtx(userID),
			defs:    []*domain.ProjectPathPermission{{PathPrefix: "", Permission: domain.PermissionRead}},
			wantBit: domain.PermissionRead,
			want:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			perm := newTestPermission(t, tt.rules, tt.defs)
			require.Equal(t, tt.want, perm.HasProjectAccess(tt.ctx, projectID, tt.wantBit))
		})
	}
}

func TestPermission_HasPathAccess(t *testing.T) {
	const projectID snow.ID = 1
	const userID snow.ID = 42
	ctx := permissionCtx(userID)

	rules := []*domain.PBACRule{
		{PathPrefix: "", Permission: domain.PermissionWrite},
		{PathPrefix: "assets", Permission: domain.PermissionRead | domain.PermissionWrite},
	}
	defs := []*domain.ProjectPathPermission{
		{PathPrefix: "assets", Permission: domain.PermissionRead},
		{PathPrefix: "assets/secret", Permission: 0},
	}

	tests := []struct {
		name string
		path string
		bit  domain.Permission
		want bool
	}{
		{name: "root write rule read denied", path: "src/main.go", bit: domain.PermissionRead, want: false},
		{name: "root write rule write allowed", path: "src/main.go", bit: domain.PermissionWrite, want: true},
		{name: "prefix rule read allowed", path: "assets/logo.png", bit: domain.PermissionRead, want: true},
		{name: "prefix rule write allowed", path: "assets/logo.png", bit: domain.PermissionWrite, want: true},
		{name: "prefix covers deep file", path: "assets/textures/wood.png", bit: domain.PermissionRead, want: true},
		{name: "fallback deny ignored when rule matches", path: "assets/secret/key.bin", bit: domain.PermissionRead, want: true},
		{name: "sibling prefix not covered", path: "assets2/logo.png", bit: domain.PermissionRead, want: false},
		{name: "exact path match", path: "assets", bit: domain.PermissionRead, want: true},
	}

	perm := newTestPermission(t, rules, defs)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, perm.HasPathAccess(ctx, projectID, tt.path, tt.bit))
		})
	}
}

func TestPermission_HasPathAccess_FallbackDenyWithoutRule(t *testing.T) {
	const projectID snow.ID = 1
	const userID snow.ID = 42
	ctx := permissionCtx(userID)

	defs := []*domain.ProjectPathPermission{
		{PathPrefix: "", Permission: domain.PermissionRead},
		{PathPrefix: "assets/secret", Permission: 0},
	}
	perm := newTestPermission(t, nil, defs)

	require.True(t, perm.HasPathAccess(ctx, projectID, "docs/readme.md", domain.PermissionRead))
	require.True(t, perm.HasPathAccess(ctx, projectID, "assets/logo.png", domain.PermissionRead))
	require.False(t, perm.HasPathAccess(ctx, projectID, "assets/secret/key.bin", domain.PermissionRead))
	require.False(t, perm.HasPathAccess(ctx, projectID, "assets/secret", domain.PermissionRead))
}

func TestPermission_Effective_Admin(t *testing.T) {
	perm := newTestPermission(t, nil, nil)
	require.Equal(t, domain.PermissionAll, perm.Effective(permissionCtx(42, withAdmin()), 1, "any/path"))
}

func TestPermission_Effective_NoClaim(t *testing.T) {
	perm := newTestPermission(t, nil, nil)
	require.Equal(t, domain.Permission(0), perm.Effective(context.Background(), 1, "any/path"))
}

func TestPermission_CompileFilter(t *testing.T) {
	const projectID snow.ID = 1
	const userID snow.ID = 42

	rules := []*domain.PBACRule{
		{PathPrefix: "assets/textures", Permission: domain.PermissionRead},
	}
	perm := newTestPermission(t, rules, nil)

	filter, err := perm.CompileFilter(permissionCtx(userID), projectID, domain.PermissionRead)
	require.NoError(t, err)
	require.False(t, filter.All())
	require.True(t, filter.Allow("assets/textures/wood.png"))
	require.False(t, filter.Allow("assets/logo.png"))
	require.True(t, filter.CanDescend(""))
	require.True(t, filter.CanDescend("assets"))
	require.True(t, filter.CanDescend("assets/textures"))
	require.False(t, filter.CanDescend("src"))
}

func TestPermission_CompileFilter_Defaults(t *testing.T) {
	defs := []*domain.ProjectPathPermission{
		{PathPrefix: "assets", Permission: domain.PermissionRead},
	}
	perm := newTestPermission(t, nil, defs)

	filter, err := perm.CompileFilter(permissionCtx(42), 1, domain.PermissionRead)
	require.NoError(t, err)
	require.True(t, filter.Allow("assets/logo.png"))
	require.False(t, filter.Allow("src/main.go"))
	require.True(t, filter.CanDescend("assets"))
	require.False(t, filter.CanDescend("src"))
}

func TestPermission_CompileFilter_Admin(t *testing.T) {
	perm := newTestPermission(t, nil, nil)

	filter, err := perm.CompileFilter(permissionCtx(42, withAdmin()), 1, domain.PermissionRead)
	require.NoError(t, err)
	require.True(t, filter.All())
	require.True(t, filter.Allow("any/path"))
	require.True(t, filter.CanDescend("any"))
}

func TestPermission_CompileFilter_NoClaim(t *testing.T) {
	perm := newTestPermission(t, nil, nil)

	filter, err := perm.CompileFilter(context.Background(), 1, domain.PermissionRead)
	require.True(t, domain.IsErrorNoPermission(err))
	require.Nil(t, filter)
}

func TestAllowAllFilter(t *testing.T) {
	filter := AllowAllFilter()
	require.True(t, filter.All())
	require.True(t, filter.Allow("any/path"))
	require.True(t, filter.CanDescend("any"))
}

func TestPermission_AdminGates(t *testing.T) {
	projectID := snow.ID(1)
	userID := snow.ID(42)

	perm := newTestPermission(t, nil, nil)
	_, err := perm.ListRules(permissionCtx(userID), projectID)
	require.True(t, domain.IsErrorNoPermission(err))
	require.True(t, domain.IsErrorNoPermission(perm.DeleteRule(permissionCtx(userID), projectID, 7)))
	_, err = perm.ListPathPermissions(permissionCtx(userID), projectID)
	require.True(t, domain.IsErrorNoPermission(err))
	_, err = perm.SetPathPermission(permissionCtx(userID), projectID, "assets", domain.PermissionRead)
	require.True(t, domain.IsErrorNoPermission(err))
	require.True(t, domain.IsErrorNoPermission(perm.DeletePathPermission(permissionCtx(userID), projectID, "assets")))
}

func TestPermission_ProjectAdminRuleAllowsManagement(t *testing.T) {
	projectID := snow.ID(1)
	userID := snow.ID(42)
	adminRule := []*domain.PBACRule{{PathPrefix: "", Permission: domain.PermissionAdmin}}

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)
	repo.EXPECT().ProjectOrgID(gomock.Any(), projectID).Return(snow.ID(1), nil).AnyTimes()
	repo.EXPECT().ListEffectiveRules(gomock.Any(), projectID, userID).Return(adminRule, nil)
	repo.EXPECT().ListPathPermissions(gomock.Any(), projectID).Return(nil, nil)
	repo.EXPECT().ListRulesByProject(gomock.Any(), projectID).Return(adminRule, nil)
	repo.EXPECT().GetRuleForProject(gomock.Any(), projectID, int64(7)).Return(&domain.PBACRule{
		ID: 7, OrgID: 1, ProjectID: projectIDPtr(projectID),
	}, nil)
	repo.EXPECT().DeleteRuleForProject(gomock.Any(), projectID, int64(7)).Return(nil)

	orgs := NewMockorgAuthorizer(ctrl)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), gomock.Any()).Return(false, nil).AnyTimes()
	perm := NewPermission(repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), orgs)
	ctx := permissionCtx(userID)

	rules, err := perm.ListRules(ctx, projectID)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	require.NoError(t, perm.DeleteRule(ctx, projectID, 7))
}

func TestPermission_DeleteRule_ProjectScoped(t *testing.T) {
	projectID := snow.ID(1)

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)
	repo.EXPECT().GetRuleForProject(gomock.Any(), projectID, int64(7)).Return(&domain.PBACRule{
		ID: 7, OrgID: 1, ProjectID: projectIDPtr(projectID),
	}, nil)
	repo.EXPECT().DeleteRuleForProject(gomock.Any(), projectID, int64(7)).Return(domain.NewErrorRecordNotFound())

	perm := NewPermission(repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), NewMockorgAuthorizer(ctrl))
	err := perm.DeleteRule(permissionCtx(42, withAdmin()), projectID, 7)
	require.True(t, domain.IsErrorNotFound(err))
}

func TestPermission_DeleteRule_OrgWideNeedsOrgAdmin(t *testing.T) {
	projectID := snow.ID(1)
	userID := snow.ID(42)

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)
	repo.EXPECT().ProjectOrgID(gomock.Any(), projectID).Return(snow.ID(1), nil).AnyTimes()
	repo.EXPECT().ListEffectiveRules(gomock.Any(), projectID, userID).Return([]*domain.PBACRule{
		{PathPrefix: "", Permission: domain.PermissionAdmin},
	}, nil)
	repo.EXPECT().ListPathPermissions(gomock.Any(), projectID).Return(nil, nil)
	repo.EXPECT().GetRuleForProject(gomock.Any(), projectID, int64(7)).Return(&domain.PBACRule{ID: 7, OrgID: 1}, nil)
	orgs := NewMockorgAuthorizer(ctrl)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), gomock.Any()).Return(false, nil).AnyTimes()

	perm := NewPermission(repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), orgs)
	err := perm.DeleteRule(permissionCtx(userID), projectID, 7)
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestPermission_DeleteRule_OrgWideByOrgAdmin(t *testing.T) {
	projectID := snow.ID(1)

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)
	repo.EXPECT().GetRuleForProject(gomock.Any(), projectID, int64(7)).Return(&domain.PBACRule{ID: 7, OrgID: 1}, nil)
	repo.EXPECT().DeleteRuleForProject(gomock.Any(), projectID, int64(7)).Return(nil)

	perm := NewPermission(repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), NewMockorgAuthorizer(ctrl))
	require.NoError(t, perm.DeleteRule(permissionCtx(42, withAdmin()), projectID, 7))
}

func TestPermission_MyPermissions(t *testing.T) {
	projectID := snow.ID(1)
	userID := snow.ID(42)

	t.Run("admin", func(t *testing.T) {
		perm := newTestPermission(t, nil, []*domain.ProjectPathPermission{
			{PathPrefix: "assets", Permission: domain.PermissionRead},
		})
		mask, rules, defaults, err := perm.MyPermissions(permissionCtx(userID, withAdmin()), projectID)
		require.NoError(t, err)
		require.Equal(t, domain.PermissionAll, mask)
		require.Empty(t, rules)
		require.Len(t, defaults, 1)
	})

	t.Run("regular user", func(t *testing.T) {
		perm := newTestPermission(t, []*domain.PBACRule{
			{PathPrefix: "assets", Permission: domain.PermissionRead | domain.PermissionWrite},
		}, []*domain.ProjectPathPermission{
			{PathPrefix: "", Permission: domain.PermissionRead},
		})
		mask, rules, defaults, err := perm.MyPermissions(permissionCtx(userID), projectID)
		require.NoError(t, err)
		require.Equal(t, domain.PermissionRead|domain.PermissionWrite, mask)
		require.Len(t, rules, 1)
		require.Len(t, defaults, 1)
	})

	t.Run("no claim", func(t *testing.T) {
		perm := newTestPermission(t, nil, nil)
		_, _, _, err := perm.MyPermissions(context.Background(), projectID)
		require.True(t, domain.IsErrorNoPermission(err))
	})
}

func TestPermission_CreateRule_Validation(t *testing.T) {
	perm := newTestPermission(t, nil, nil)
	ctx := permissionCtx(42, withAdmin())
	userID := snow.ID(42)
	groupID := snow.ID(7)

	_, err := perm.CreateRule(ctx, domain.PBACRule{
		UserID: &userID, GroupID: &groupID, OrgID: 1,
		PathPrefix: "", Permission: domain.PermissionRead,
	})
	requireUserError(t, err)

	_, err = perm.CreateRule(ctx, domain.PBACRule{
		OrgID: 1, PathPrefix: "", Permission: domain.PermissionRead,
	})
	requireUserError(t, err)

	_, err = perm.CreateRule(ctx, domain.PBACRule{
		UserID: &userID, OrgID: 1, PathPrefix: "", Permission: 0,
	})
	requireUserError(t, err)

	_, err = perm.CreateRule(ctx, domain.PBACRule{
		UserID: &userID, OrgID: 1, PathPrefix: "", Permission: domain.PermissionRead | 1<<20,
	})
	requireUserError(t, err)

	_, err = perm.CreateRule(ctx, domain.PBACRule{
		UserID: &userID, OrgID: 1, PathPrefix: "../etc", Permission: domain.PermissionRead,
	})
	requireUserError(t, err)
}

func TestPermission_CreateRule_NormalizesAndInvalidatesCache(t *testing.T) {
	projectID := snow.ID(1)
	userID := snow.ID(42)
	ctx := permissionCtx(userID)

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)
	repo.EXPECT().ProjectOrgID(gomock.Any(), projectID).Return(snow.ID(1), nil).AnyTimes()

	gomock.InOrder(
		repo.EXPECT().ListEffectiveRules(gomock.Any(), projectID, userID).Return([]*domain.PBACRule{
			{PathPrefix: "", Permission: domain.PermissionAdmin},
		}, nil),
		repo.EXPECT().ListPathPermissions(gomock.Any(), projectID).Return(nil, nil),
	)
	users := NewMockuserLookup(ctrl)
	users.EXPECT().GetByID(gomock.Any(), userID).Return(&domain.User{ID: userID}, nil)
	repo.EXPECT().CreateRule(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rule domain.PBACRule) (*domain.PBACRule, error) {
			require.Equal(t, "assets/textures", rule.PathPrefix)
			rule.ID = 7
			return &rule, nil
		},
	)
	gomock.InOrder(
		repo.EXPECT().ListEffectiveRules(gomock.Any(), projectID, userID).Return([]*domain.PBACRule{
			{PathPrefix: "", Permission: domain.PermissionAdmin},
			{PathPrefix: "assets/textures", Permission: domain.PermissionRead},
		}, nil),
		repo.EXPECT().ListPathPermissions(gomock.Any(), projectID).Return(nil, nil),
	)

	orgs := NewMockorgAuthorizer(ctrl)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), gomock.Any()).Return(false, nil).AnyTimes()
	perm := NewPermission(repo, users, NewMockgroupLookup(ctrl), orgs)

	require.False(t, perm.HasPathAccess(ctx, projectID, "assets/textures/wood.png", domain.PermissionRead))

	created, err := perm.CreateRule(ctx, domain.PBACRule{
		UserID: &userID, OrgID: 1, ProjectID: projectIDPtr(projectID),
		PathPrefix: "assets/textures/", Permission: domain.PermissionRead,
	})
	require.NoError(t, err)
	require.Equal(t, int64(7), created.ID)

	require.True(t, perm.HasPathAccess(ctx, projectID, "assets/textures/wood.png", domain.PermissionRead))
}

func TestPermission_Cache_ServesRepeatedReads(t *testing.T) {
	const projectID snow.ID = 1
	const userID snow.ID = 42
	ctx := permissionCtx(userID)

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)

	repo.EXPECT().ProjectOrgID(gomock.Any(), projectID).Return(snow.ID(1), nil).Times(1)
	repo.EXPECT().ListEffectiveRules(gomock.Any(), projectID, userID).Return([]*domain.PBACRule{
		{PathPrefix: "", Permission: domain.PermissionRead},
	}, nil).Times(1)
	repo.EXPECT().ListPathPermissions(gomock.Any(), projectID).Return(nil, nil).Times(1)

	orgs := NewMockorgAuthorizer(ctrl)
	orgs.EXPECT().IsOrgOwner(gomock.Any(), gomock.Any()).Return(false, nil).AnyTimes()
	perm := NewPermission(repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), orgs)
	require.True(t, perm.HasPathAccess(ctx, projectID, "a.txt", domain.PermissionRead))
	require.True(t, perm.HasPathAccess(ctx, projectID, "b.txt", domain.PermissionRead))
	require.True(t, perm.HasProjectAccess(ctx, projectID, domain.PermissionRead))
}

func TestPermission_OrgOwnerHasFullAccess(t *testing.T) {
	const projectID snow.ID = 1
	const userID snow.ID = 42
	ctx := permissionCtx(userID)

	perm := newTestPermissionAs(t, []*domain.PBACRule{
		{PathPrefix: "assets", Permission: domain.PermissionRead},
	}, nil, true)

	require.True(t, perm.HasProjectAccess(ctx, projectID, domain.PermissionRead))
	require.True(t, perm.HasProjectAccess(ctx, projectID, domain.PermissionWrite))
	require.True(t, perm.HasProjectAccess(ctx, projectID, domain.PermissionAdmin))
	require.Equal(t, domain.PermissionAll, perm.Effective(ctx, projectID, "any/path"))
	require.True(t, perm.HasPathAccess(ctx, projectID, "src/main.go", domain.PermissionWrite))
	require.True(t, perm.AdminHasProject(ctx, projectID))

	filter, err := perm.CompileFilter(ctx, projectID, domain.PermissionRead)
	require.NoError(t, err)
	require.True(t, filter.All())
	require.True(t, filter.Allow("any/path"))
	require.True(t, filter.CanDescend("src"))

	mask, _, _, err := perm.MyPermissions(ctx, projectID)
	require.NoError(t, err)
	require.Equal(t, domain.PermissionAll, mask)
}

func TestPermission_PathPermissionCRUD(t *testing.T) {
	const projectID snow.ID = 1

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)

	repo.EXPECT().UpsertPathPermission(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, perm domain.ProjectPathPermission) (*domain.ProjectPathPermission, error) {
			require.Equal(t, "", perm.PathPrefix)
			require.Equal(t, domain.PermissionRead, perm.Permission)
			return &perm, nil
		},
	)
	repo.EXPECT().DeletePathPermission(gomock.Any(), projectID, "").Return(nil)
	repo.EXPECT().ListPathPermissions(gomock.Any(), projectID).Return(nil, nil)

	perm := NewPermission(repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), NewMockorgAuthorizer(ctrl))
	ctx := permissionCtx(42, withAdmin())

	_, err := perm.SetPathPermission(ctx, projectID, "/", domain.PermissionRead)
	require.NoError(t, err)

	_, err = perm.SetPathPermission(ctx, projectID, "../etc", domain.PermissionRead)
	requireUserError(t, err)

	_, err = perm.SetPathPermission(ctx, projectID, "assets", domain.PermissionRead|1<<20)
	requireUserError(t, err)

	require.NoError(t, perm.DeletePathPermission(ctx, projectID, "/"))

	_, err = perm.ListPathPermissions(ctx, projectID)
	require.NoError(t, err)
}

func TestPermission_CreateRule_SubjectValidation(t *testing.T) {
	projectID := snow.ID(1)
	userID := snow.ID(42)
	groupID := snow.ID(7)
	ctx := permissionCtx(userID, withAdmin())
	base := domain.PBACRule{OrgID: 1, ProjectID: &projectID, Permission: domain.PermissionRead}

	t.Run("unknown user", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		users := NewMockuserLookup(ctrl)
		users.EXPECT().GetByID(gomock.Any(), userID).Return(nil, domain.NewErrorRecordNotFound())

		perm := NewPermission(NewMockpbacRepository(ctrl), users, NewMockgroupLookup(ctrl), NewMockorgAuthorizer(ctrl))
		rule := base
		rule.UserID = &userID
		_, err := perm.CreateRule(ctx, rule)
		requireUserError(t, err)
	})

	t.Run("unknown group", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		groups := NewMockgroupLookup(ctrl)
		groups.EXPECT().GetByID(gomock.Any(), groupID).Return(nil, domain.NewErrorRecordNotFound())

		perm := NewPermission(NewMockpbacRepository(ctrl), NewMockuserLookup(ctrl), groups, NewMockorgAuthorizer(ctrl))
		rule := base
		rule.GroupID = &groupID
		_, err := perm.CreateRule(ctx, rule)
		requireUserError(t, err)
	})

	t.Run("group from another org", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		groups := NewMockgroupLookup(ctrl)
		groups.EXPECT().GetByID(gomock.Any(), groupID).Return(&domain.Group{ID: groupID, OrgID: 2}, nil)

		perm := NewPermission(NewMockpbacRepository(ctrl), NewMockuserLookup(ctrl), groups, NewMockorgAuthorizer(ctrl))
		rule := base
		rule.GroupID = &groupID
		_, err := perm.CreateRule(ctx, rule)
		requireUserError(t, err)
	})

	t.Run("lookup failure", func(t *testing.T) {
		wantErr := errors.New("db down")
		ctrl := gomock.NewController(t)
		users := NewMockuserLookup(ctrl)
		users.EXPECT().GetByID(gomock.Any(), userID).Return(nil, wantErr)

		perm := NewPermission(NewMockpbacRepository(ctrl), users, NewMockgroupLookup(ctrl), NewMockorgAuthorizer(ctrl))
		rule := base
		rule.UserID = &userID
		_, err := perm.CreateRule(ctx, rule)
		require.ErrorIs(t, err, wantErr)
	})
}

func projectIDPtr(id snow.ID) *snow.ID {
	return &id
}

func requireUserError(t *testing.T, err error) {
	t.Helper()

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
}

func TestPermission_AdminHasProject(t *testing.T) {
	admin := newTestPermission(t, []*domain.PBACRule{{PathPrefix: "", Permission: domain.PermissionAdmin}}, nil)
	require.True(t, admin.AdminHasProject(permissionCtx(42), snow.ID(1)))

	reader := newTestPermission(t, []*domain.PBACRule{{PathPrefix: "", Permission: domain.PermissionRead}}, nil)
	require.False(t, reader.AdminHasProject(permissionCtx(42), snow.ID(1)))
}

func TestPathFilter_CanDescendIgnoresRulesWithoutThePermissionBit(t *testing.T) {
	filter := &PathFilter{
		set: &permissionSet{
			rules:    []*domain.PBACRule{{PathPrefix: "docs", Permission: domain.PermissionWrite}},
			defaults: []*domain.ProjectPathPermission{{PathPrefix: "secret", Permission: 0}},
		},
		permission: domain.PermissionRead,
	}

	require.False(t, filter.CanDescend("secret/x"), "a deny default must not open the directory")
	require.False(t, filter.CanDescend("docs"), "a write-only rule does not grant read")

	filter.set.rules = append(filter.set.rules, &domain.PBACRule{PathPrefix: "docs", Permission: domain.PermissionRead})
	require.True(t, filter.CanDescend("docs"))
}

func TestPermission_UserHasProjectAccess(t *testing.T) {
	read := []*domain.PBACRule{{PathPrefix: "", Permission: domain.PermissionRead}}

	build := func(t *testing.T, user *domain.User, userErr error, rules []*domain.PBACRule, rulesErr error, orgOwner bool) *Permission {
		ctrl := gomock.NewController(t)
		repo := NewMockpbacRepository(ctrl)
		repo.EXPECT().ListEffectiveRules(gomock.Any(), gomock.Any(), gomock.Any()).Return(rules, rulesErr).AnyTimes()
		repo.EXPECT().ListPathPermissions(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		repo.EXPECT().ProjectOrgID(gomock.Any(), gomock.Any()).Return(snow.ID(1), nil).AnyTimes()
		users := NewMockuserLookup(ctrl)
		users.EXPECT().GetByID(gomock.Any(), gomock.Any()).Return(user, userErr).AnyTimes()
		orgs := NewMockorgAuthorizer(ctrl)
		orgs.EXPECT().IsOrgOwner(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ snow.ID) (bool, error) {
				claim, _ := domain.ClaimFromContext(ctx)
				require.Equal(t, snow.ID(9), claim.UserID, "the owner check must run as the target account")
				return orgOwner, nil
			}).AnyTimes()
		return NewPermission(repo, users, NewMockgroupLookup(ctrl), orgs)
	}
	ctx := permissionCtx(1)

	t.Run("rule grants access", func(t *testing.T) {
		p := build(t, &domain.User{ID: 9}, nil, read, nil, false)
		require.True(t, p.UserHasProjectAccess(ctx, 1, 9, domain.PermissionRead))
		require.False(t, p.UserHasProjectAccess(ctx, 1, 9, domain.PermissionWrite))
	})

	t.Run("no rules means no access", func(t *testing.T) {
		p := build(t, &domain.User{ID: 9}, nil, nil, nil, false)
		require.False(t, p.UserHasProjectAccess(ctx, 1, 9, domain.PermissionRead))
	})

	t.Run("global admins always have access", func(t *testing.T) {
		require.True(t, build(t, &domain.User{ID: 9, IsAdmin: true}, nil, nil, nil, false).
			UserHasProjectAccess(ctx, 1, 9, domain.PermissionRead))
		require.True(t, build(t, &domain.User{ID: 9, IsSuperAdmin: true}, nil, nil, nil, false).
			UserHasProjectAccess(ctx, 1, 9, domain.PermissionRead))
	})

	t.Run("org owners have access", func(t *testing.T) {
		p := build(t, &domain.User{ID: 9}, nil, nil, nil, true)
		require.True(t, p.UserHasProjectAccess(ctx, 1, 9, domain.PermissionRead))
	})

	t.Run("lookup failures deny", func(t *testing.T) {
		require.False(t, build(t, nil, errors.New("boom"), read, nil, false).
			UserHasProjectAccess(ctx, 1, 9, domain.PermissionRead))
		require.False(t, build(t, &domain.User{ID: 9}, nil, nil, errors.New("boom"), false).
			UserHasProjectAccess(ctx, 1, 9, domain.PermissionRead))
	})
}

type accountFilterDeps struct {
	perm *Permission
	repo *MockpbacRepository
	orgs *MockorgAuthorizer
}

func newAccountFilterDeps(t *testing.T, defaults ...*domain.ProjectPathPermission) accountFilterDeps {
	ctrl := gomock.NewController(t)
	d := accountFilterDeps{repo: NewMockpbacRepository(ctrl), orgs: NewMockorgAuthorizer(ctrl)}
	d.perm = NewPermission(d.repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), d.orgs)
	// Once: project data must not be read again per account.
	d.repo.EXPECT().ListPathPermissions(gomock.Any(), snow.ID(1)).Return(defaults, nil).Times(1)
	d.repo.EXPECT().ProjectOrgID(gomock.Any(), snow.ID(1)).Return(snow.ID(5), nil).Times(1)
	return d
}

func TestPermission_AccountFiltersIgnoreTheCaller(t *testing.T) {
	d := newAccountFilterDeps(t)
	d.repo.EXPECT().ListEffectiveRules(gomock.Any(), snow.ID(1), snow.ID(9)).Return(nil, nil)
	d.repo.EXPECT().ListEffectiveRules(gomock.Any(), snow.ID(1), snow.ID(8)).
		Return([]*domain.PBACRule{{PathPrefix: "art", Permission: domain.PermissionRead}}, nil)
	d.orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(5)).DoAndReturn(func(ctx context.Context, _ snow.ID) (bool, error) {
		claim, ok := domain.ClaimFromContext(ctx)
		require.True(t, ok)
		require.Equal(t, domain.Claims{UserID: claim.UserID}, claim, "nothing of the caller's claim is left")
		require.NotEqual(t, snow.ID(42), claim.UserID)
		return false, nil
	}).Times(2)

	ctx := permissionCtx(42, withAdmin())
	filterFor, err := d.perm.AccountFilters(ctx, 1, domain.PermissionRead)
	require.NoError(t, err)

	removed, err := filterFor(ctx, &domain.User{ID: 9})
	require.NoError(t, err)
	require.False(t, removed.AllowsAny())
	require.False(t, removed.Allow("art/a.psd"))

	partial, err := filterFor(ctx, &domain.User{ID: 8})
	require.NoError(t, err)
	require.True(t, partial.AllowsAny())
	require.True(t, partial.Allow("art/a.psd"))
	require.False(t, partial.Allow("src/a.go"))

	claim, _ := domain.ClaimFromContext(ctx)
	require.Equal(t, snow.ID(42), claim.UserID)
	require.Empty(t, d.perm.cache, "answers for others never reach the callers' cache")
}

func TestPermission_AccountFiltersSkipNeedlessQueries(t *testing.T) {
	ctx := permissionCtx(42)
	allows := func(t *testing.T, d accountFilterDeps, users ...*domain.User) {
		t.Helper()
		filterFor, err := d.perm.AccountFilters(ctx, 1, domain.PermissionRead)
		require.NoError(t, err)
		for _, user := range users {
			filter, err := filterFor(ctx, user)
			require.NoError(t, err)
			require.True(t, filter.Allow("any/file"))
		}
	}
	// The mocks fail on any query without an expectation.
	allows(t, newAccountFilterDeps(t), &domain.User{ID: 9, IsAdmin: true}, &domain.User{ID: 8, IsSuperAdmin: true})
	allows(t, newAccountFilterDeps(t, &domain.ProjectPathPermission{Permission: domain.PermissionRead}), &domain.User{ID: 9})

	d := newAccountFilterDeps(t)
	d.repo.EXPECT().ListEffectiveRules(gomock.Any(), snow.ID(1), snow.ID(9)).
		Return([]*domain.PBACRule{{Permission: domain.PermissionRead}}, nil)
	allows(t, d, &domain.User{ID: 9})

	d = newAccountFilterDeps(t)
	d.repo.EXPECT().ListEffectiveRules(gomock.Any(), snow.ID(1), snow.ID(9)).Return(nil, nil)
	d.orgs.EXPECT().IsOrgOwner(gomock.Any(), snow.ID(5)).Return(true, nil)
	allows(t, d, &domain.User{ID: 9})
}

func TestPermission_AccountFiltersFailClosed(t *testing.T) {
	ctx := permissionCtx(42, withAdmin())
	boom := errors.New("boom")

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)
	perm := NewPermission(repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), NewMockorgAuthorizer(ctrl))
	repo.EXPECT().ListPathPermissions(gomock.Any(), gomock.Any()).Return(nil, boom)
	_, err := perm.AccountFilters(ctx, 1, domain.PermissionRead)
	require.ErrorIs(t, err, boom)
	repo.EXPECT().ListPathPermissions(gomock.Any(), gomock.Any()).Return(nil, nil).Times(2)
	repo.EXPECT().ProjectOrgID(gomock.Any(), gomock.Any()).Return(snow.ID(0), boom)
	_, err = perm.AccountFilters(ctx, 1, domain.PermissionRead)
	require.ErrorIs(t, err, boom)

	repo.EXPECT().ProjectOrgID(gomock.Any(), gomock.Any()).Return(snow.ID(0), domain.NewErrorNotFound("project"))
	filterFor, err := perm.AccountFilters(ctx, 1, domain.PermissionRead)
	require.NoError(t, err)
	repo.EXPECT().ListEffectiveRules(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
	filter, err := filterFor(ctx, &domain.User{ID: 9})
	require.NoError(t, err)
	require.False(t, filter.AllowsAny(), "no organization, no owner")

	d := newAccountFilterDeps(t)
	filterFor, err = d.perm.AccountFilters(ctx, 1, domain.PermissionRead)
	require.NoError(t, err)
	d.repo.EXPECT().ListEffectiveRules(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, boom)
	filter, err = filterFor(ctx, &domain.User{ID: 9})
	require.ErrorIs(t, err, boom)
	require.False(t, filter.AllowsAny())
	d.repo.EXPECT().ListEffectiveRules(gomock.Any(), gomock.Any(), gomock.Any()).
		Return([]*domain.PBACRule{{PathPrefix: "art", Permission: domain.PermissionRead}}, nil)
	d.orgs.EXPECT().IsOrgOwner(gomock.Any(), gomock.Any()).Return(false, boom)
	filter, err = filterFor(ctx, &domain.User{ID: 9})
	require.ErrorIs(t, err, boom)
	require.False(t, filter.AllowsAny())
}

func TestPermission_CreateRule_SeatGate(t *testing.T) {
	userID := snow.ID(9)
	groupID := snow.ID(7)
	ctx := permissionCtx(42, withAdmin())

	setup := func(t *testing.T) (*Permission, *MockpbacRepository, *MockSeatGate) {
		ctrl := gomock.NewController(t)
		repo := NewMockpbacRepository(ctrl)
		users := NewMockuserLookup(ctrl)
		users.EXPECT().GetByID(gomock.Any(), userID).Return(&domain.User{ID: userID}, nil).AnyTimes()
		groups := NewMockgroupLookup(ctrl)
		groups.EXPECT().GetByID(gomock.Any(), groupID).Return(&domain.Group{ID: groupID, OrgID: 1}, nil).AnyTimes()
		gate := NewMockSeatGate(ctrl)
		perm := NewPermission(repo, users, groups, NewMockorgAuthorizer(ctrl)).WithSeatGate(gate)
		return perm, repo, gate
	}

	t.Run("refuses user rule", func(t *testing.T) {
		perm, _, gate := setup(t)
		wantErr := domain.NewErrorQuotaExceeded("seat limit reached")
		gate.EXPECT().Admit(gomock.Any(), snow.ID(1), userID, gomock.Any()).Return(wantErr)

		_, err := perm.CreateRule(ctx, domain.PBACRule{UserID: &userID, OrgID: 1, Permission: domain.PermissionRead})
		require.ErrorIs(t, err, wantErr)
	})

	t.Run("admits user rule", func(t *testing.T) {
		perm, repo, gate := setup(t)
		gate.EXPECT().Admit(gomock.Any(), snow.ID(1), userID, gomock.Any()).DoAndReturn(
			func(ctx context.Context, _, _ snow.ID, insert func(context.Context) error) error {
				return insert(ctx)
			})
		repo.EXPECT().CreateRule(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, rule domain.PBACRule) (*domain.PBACRule, error) {
				rule.ID = 3
				return &rule, nil
			})

		created, err := perm.CreateRule(ctx, domain.PBACRule{UserID: &userID, OrgID: 1, Permission: domain.PermissionRead})
		require.NoError(t, err)
		require.Equal(t, int64(3), created.ID)
	})

	t.Run("group rule bypasses the gate", func(t *testing.T) {
		perm, repo, _ := setup(t)
		repo.EXPECT().CreateRule(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, rule domain.PBACRule) (*domain.PBACRule, error) {
				return &rule, nil
			})

		_, err := perm.CreateRule(ctx, domain.PBACRule{GroupID: &groupID, OrgID: 1, Permission: domain.PermissionRead})
		require.NoError(t, err)
	})

	t.Run("insert failure inside the gate", func(t *testing.T) {
		perm, repo, gate := setup(t)
		wantErr := errors.New("db down")
		gate.EXPECT().Admit(gomock.Any(), snow.ID(1), userID, gomock.Any()).DoAndReturn(
			func(ctx context.Context, _, _ snow.ID, insert func(context.Context) error) error {
				return insert(ctx)
			})
		repo.EXPECT().CreateRule(gomock.Any(), gomock.Any()).Return(nil, wantErr)

		_, err := perm.CreateRule(ctx, domain.PBACRule{UserID: &userID, OrgID: 1, Permission: domain.PermissionRead})
		require.ErrorIs(t, err, wantErr)
	})
}

func newMemberPermission(t *testing.T, defaults []*domain.ProjectPathPermission) (*Permission, *MockpbacRepository) {
	t.Helper()

	ctrl := gomock.NewController(t)
	repo := NewMockpbacRepository(ctrl)
	repo.EXPECT().ListPathPermissions(gomock.Any(), gomock.Any()).Return(defaults, nil).AnyTimes()
	return NewPermission(repo, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), NewMockorgAuthorizer(ctrl)), repo
}

func TestPermission_ListProjectMembers_ReturnsTheRepositoryReaders(t *testing.T) {
	perm, repo := newMemberPermission(t, nil)
	want := []*domain.ProjectMember{{ID: 1, Name: "Ada"}, {ID: 3, Name: "Cy"}}
	repo.EXPECT().ListMemberCandidates(gomock.Any(), snow.ID(7), "a", 10, false).Return(want, nil).Times(1)

	members, err := perm.ListProjectMembers(permissionCtx(9, withAdmin()), 7, " a ", 10)

	require.NoError(t, err)
	require.Equal(t, want, members)
}

func TestPermission_ListProjectMembers_DefaultThatGrantsReadReachesEveryone(t *testing.T) {
	cases := map[string]struct {
		defaults []*domain.ProjectPathPermission
		everyone bool
	}{
		"read default": {[]*domain.ProjectPathPermission{{PathPrefix: "", Permission: domain.PermissionRead}}, true},
		"write only":   {[]*domain.ProjectPathPermission{{PathPrefix: "", Permission: domain.PermissionWrite}}, false},
		"no defaults":  {nil, false},
		"nested read":  {[]*domain.ProjectPathPermission{{PathPrefix: "a", Permission: domain.PermissionWrite}, {PathPrefix: "b", Permission: domain.PermissionRead | domain.PermissionWrite}}, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			perm, repo := newMemberPermission(t, tc.defaults)
			repo.EXPECT().ListMemberCandidates(gomock.Any(), gomock.Any(), "", defaultProjectMemberLimit, tc.everyone).Return(nil, nil).Times(1)

			_, err := perm.ListProjectMembers(permissionCtx(9, withAdmin()), 7, "", 0)

			require.NoError(t, err)
		})
	}
}

func TestPermission_ListProjectMembers_ClampsTheLimit(t *testing.T) {
	perm, repo := newMemberPermission(t, nil)
	repo.EXPECT().ListMemberCandidates(gomock.Any(), gomock.Any(), "bo", maxProjectMemberLimit, false).Return(nil, nil).Times(1)

	_, err := perm.ListProjectMembers(permissionCtx(9, withAdmin()), 7, "bo", 100000)

	require.NoError(t, err)
}

func TestPermission_ListProjectMembers_RequiresRead(t *testing.T) {
	perm, repo := newMemberPermission(t, nil)
	repo.EXPECT().ListEffectiveRules(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	repo.EXPECT().ProjectOrgID(gomock.Any(), gomock.Any()).Return(snow.ID(1), nil).AnyTimes()
	perm.orgs.(*MockorgAuthorizer).EXPECT().IsOrgOwner(gomock.Any(), gomock.Any()).Return(false, nil).AnyTimes()

	_, err := perm.ListProjectMembers(permissionCtx(9), 7, "", 10)
	require.True(t, domain.IsErrorNoPermission(err))

	_, err = perm.ListProjectMembers(context.Background(), 7, "", 10)
	require.True(t, domain.IsErrorNoPermission(err))
}

func TestPermission_ListProjectMembers_Errors(t *testing.T) {
	boom := errors.New("boom")
	perm, repo := newMemberPermission(t, nil)
	repo.EXPECT().ListMemberCandidates(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, boom).Times(1)
	_, err := perm.ListProjectMembers(permissionCtx(9, withAdmin()), 7, "", 10)
	require.ErrorIs(t, err, boom)

	ctrl := gomock.NewController(t)
	failing := NewMockpbacRepository(ctrl)
	failing.EXPECT().ListPathPermissions(gomock.Any(), gomock.Any()).Return(nil, boom).Times(1)
	perm = NewPermission(failing, NewMockuserLookup(ctrl), NewMockgroupLookup(ctrl), NewMockorgAuthorizer(ctrl))
	_, err = perm.ListProjectMembers(permissionCtx(9, withAdmin()), 7, "", 10)
	require.ErrorIs(t, err, boom)
}
