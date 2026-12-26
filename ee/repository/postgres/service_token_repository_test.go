package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	"github.com/nipalab/nipa/internal/snow"
)

type ServiceTokenRepositorySuite struct {
	baseSuite
}

func TestServiceTokenRepositorySuite(t *testing.T) {
	suite.Run(t, new(ServiceTokenRepositorySuite))
}

func (s *ServiceTokenRepositorySuite) TestLifecycle() {
	ctx := context.Background()
	repo := NewServiceTokenRepository(s.db)
	projectID := seedProject(s.T(), s.q, 1, "game")
	otherProjectID := seedProject(s.T(), s.q, 1, "other")
	userID := seedPBACUser(s.T(), s.db, 1001)
	expires := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	created, err := repo.Create(ctx, domain.ServiceToken{
		ID: 10, ProjectID: projectID, Name: "bugbase", TokenHash: "h1", Hint: "nipa_st_abcd",
		Scopes: []string{"read", "checks:write"}, CreatedBy: userID, ExpiresAt: &expires,
	})
	s.Require().NoError(err)
	s.Equal([]string{"read", "checks:write"}, created.Scopes)
	s.True(created.ExpiresAt.Equal(expires))
	s.Nil(created.RevokedAt)

	_, err = repo.Create(ctx, domain.ServiceToken{ID: 11, ProjectID: projectID, Name: "dup", TokenHash: "h1", Scopes: []string{"read"}, CreatedBy: userID})
	var domErr *domain.Error
	s.Require().ErrorAs(err, &domErr)
	s.Equal(409, domErr.Code)
	_, err = repo.Create(ctx, domain.ServiceToken{ID: 12, ProjectID: projectID, Name: "ci", TokenHash: "h2", CreatedBy: userID})
	s.Require().NoError(err)

	got, err := repo.Get(ctx, projectID, 10)
	s.Require().NoError(err)
	s.Equal("bugbase", got.Name)
	_, err = repo.Get(ctx, otherProjectID, 10)
	s.Require().ErrorAs(err, &domErr)
	s.Equal(404, domErr.Code)

	byHash, err := repo.GetByHash(ctx, "h2")
	s.Require().NoError(err)
	s.Equal(snow.ID(12), byHash.ID)
	s.Empty(byHash.Scopes)

	list, err := repo.ListByProject(ctx, projectID)
	s.Require().NoError(err)
	s.Len(list, 2)
	s.Equal(snow.ID(12), list[0].ID)

	used := time.Date(2026, 11, 8, 1, 0, 0, 0, time.UTC)
	s.Require().NoError(repo.TouchLastUsed(ctx, 10, used))
	got, err = repo.Get(ctx, projectID, 10)
	s.Require().NoError(err)
	s.True(got.LastUsedAt.Equal(used))

	revoked, err := repo.Revoke(ctx, projectID, 10, used)
	s.Require().NoError(err)
	s.True(revoked.RevokedAt.Equal(used))
	_, err = repo.Revoke(ctx, projectID, 10, used)
	s.Require().ErrorAs(err, &domErr)
	s.Equal(404, domErr.Code)
}

func (s *ServiceTokenRepositorySuite) TestLockProject_SerializesPerProject() {
	ctx := context.Background()
	repo := NewServiceTokenRepository(s.db)
	transactor := dbtx.NewTransactor(s.db)

	tx, err := s.db.BeginTx(ctx, nil)
	s.Require().NoError(err)
	s.Require().NoError(repo.LockProject(dbtx.WithTx(ctx, tx), 1))

	blocked, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	s.Error(transactor.WithinTx(blocked, func(ctx context.Context) error {
		return repo.LockProject(ctx, 1)
	}), "a second creator waits for the project lock")
	s.NoError(transactor.WithinTx(ctx, func(ctx context.Context) error {
		return repo.LockProject(ctx, 2)
	}), "other projects are not blocked")

	s.Require().NoError(tx.Rollback())
}

func (s *ServiceTokenRepositorySuite) TestOrgLifecycle() {
	ctx := context.Background()
	repo := NewServiceTokenRepository(s.db)
	orgID := seedOrg(s.T(), s.q, "Acme", "acme")
	otherOrgID := seedOrg(s.T(), s.q, "Other", "other")
	userID := seedPBACUser(s.T(), s.db, 1001)
	expires := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	status := func(err error) int {
		var domErr *domain.Error
		s.Require().ErrorAs(err, &domErr)
		return domErr.Code
	}

	created, err := repo.CreateForOrg(ctx, domain.ServiceToken{
		ID: 10, OrgID: orgID, Name: "jenkins", TokenHash: "h1", Hint: "nipa_st_abcd",
		Scopes: []string{"read", "contents:read"}, CreatedBy: userID, ExpiresAt: &expires,
	})
	s.Require().NoError(err)
	s.Equal(orgID, created.OrgID)
	s.Zero(created.ProjectID)
	s.Equal([]string{"read", "contents:read"}, created.Scopes)
	s.True(created.ExpiresAt.Equal(expires))
	_, err = repo.CreateForOrg(ctx, domain.ServiceToken{ID: 11, OrgID: orgID, Name: "dup", TokenHash: "h1", CreatedBy: userID})
	s.Equal(409, status(err))

	used := time.Date(2026, 11, 8, 1, 0, 0, 0, time.UTC)
	s.Require().NoError(repo.TouchOrgLastUsed(ctx, 10, used))
	byHash, err := repo.GetOrgTokenByHash(ctx, "h1")
	s.Require().NoError(err)
	s.Equal(snow.ID(10), byHash.ID)
	s.True(byHash.LastUsedAt.Equal(used))
	_, err = repo.GetOrgTokenByHash(ctx, "missing")
	s.Equal(404, status(err))

	list, err := repo.ListByOrg(ctx, orgID)
	s.Require().NoError(err)
	s.Len(list, 1)

	_, err = repo.RevokeForOrg(ctx, otherOrgID, 10, used)
	s.Equal(404, status(err))
	revoked, err := repo.RevokeForOrg(ctx, orgID, 10, used)
	s.Require().NoError(err)
	s.True(revoked.RevokedAt.Equal(used))
	_, err = repo.RevokeForOrg(ctx, orgID, 10, used)
	s.Equal(404, status(err))
}

func (s *ServiceTokenRepositorySuite) TestLockOrg_SerializesPerOrg() {
	ctx := context.Background()
	repo := NewServiceTokenRepository(s.db)
	tx, err := s.db.BeginTx(ctx, nil)
	s.Require().NoError(err)
	s.Require().NoError(repo.LockOrg(dbtx.WithTx(ctx, tx), 1))

	blocked, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	s.Error(dbtx.NewTransactor(s.db).WithinTx(blocked, func(ctx context.Context) error {
		return repo.LockOrg(ctx, 1)
	}), "a second creator waits for the organization lock")
	s.Require().NoError(tx.Rollback())
}
