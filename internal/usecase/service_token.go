package usecase

//go:generate go run go.uber.org/mock/mockgen -source=$GOFILE -destination=service_token_mock_test.go -package=usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

const (
	serviceTokenBytes        = 32
	serviceTokenHintLen      = len(domain.ServiceTokenPrefix) + 4
	maxServiceTokenNameRunes = 100
	maxServiceTokensActive   = 50
	serviceTokenTouchEvery   = time.Minute
)

type serviceTokenRepository interface {
	Create(ctx context.Context, token domain.ServiceToken) (*domain.ServiceToken, error)
	Get(ctx context.Context, projectID, id snow.ID) (*domain.ServiceToken, error)
	GetByHash(ctx context.Context, hash string) (*domain.ServiceToken, error)
	ListByProject(ctx context.Context, projectID snow.ID) ([]*domain.ServiceToken, error)
	LockProject(ctx context.Context, projectID snow.ID) error
	Revoke(ctx context.Context, projectID, id snow.ID, at time.Time) (*domain.ServiceToken, error)
	TouchLastUsed(ctx context.Context, id snow.ID, at time.Time) error

	CreateForOrg(ctx context.Context, token domain.ServiceToken) (*domain.ServiceToken, error)
	GetOrgTokenByHash(ctx context.Context, hash string) (*domain.ServiceToken, error)
	ListByOrg(ctx context.Context, orgID snow.ID) ([]*domain.ServiceToken, error)
	LockOrg(ctx context.Context, orgID snow.ID) error
	RevokeForOrg(ctx context.Context, orgID, id snow.ID, at time.Time) (*domain.ServiceToken, error)
	TouchOrgLastUsed(ctx context.Context, id snow.ID, at time.Time) error
}

type serviceTokenProjectResolver interface {
	ResolveOrg(ctx context.Context, orgSlug string) (*domain.Organization, error)
	ResolveBySlug(ctx context.Context, orgSlug, projectSlug string) (*domain.Organization, *domain.Project, error)
}

// ServiceTokenInput describes a new service token.
type ServiceTokenInput struct {
	Name      string
	Scopes    []string
	ExpiresAt *time.Time
}

// ServiceToken manages project and organization service tokens and
// authenticates requests that carry one. A project token acts as the project
// admin who created it, limited to its project and scopes; an organization
// token acts as the org owner who created it, on every project of the
// organization (including later ones), limited to its scopes.
type ServiceToken struct {
	repo     serviceTokenRepository
	perm     permissionUsecase
	orgs     orgAuthorizer
	users    userLookup
	projects serviceTokenProjectResolver
	snowNode snow.Node
	audit    AuditRecorder
	now      func() time.Time
	paused   func() bool
}

func NewServiceToken(repo serviceTokenRepository, perm permissionUsecase, orgs orgAuthorizer, users userLookup, projects serviceTokenProjectResolver, snowNode snow.Node) *ServiceToken {
	return &ServiceToken{
		repo:     repo,
		perm:     perm,
		orgs:     orgs,
		users:    users,
		projects: projects,
		snowNode: snowNode,
		now:      time.Now,
	}
}

// WithAudit records token creation and revocation. The token is never recorded.
func (s *ServiceToken) WithAudit(rec AuditRecorder) *ServiceToken {
	s.audit = rec
	return s
}

// WithPause skips the last_used_at touch while paused reports true (a frozen
// database).
func (s *ServiceToken) WithPause(paused func() bool) *ServiceToken {
	s.paused = paused
	return s
}

// serviceTokenOwner is what a new token belongs to: a project or an
// organization.
type serviceTokenOwner struct {
	noun   string
	lock   func(ctx context.Context) error
	list   func(ctx context.Context) ([]*domain.ServiceToken, error)
	create func(ctx context.Context, token domain.ServiceToken) (*domain.ServiceToken, error)
	audit  func(targetID string, metadata map[string]any) *domain.AuditEntry
}

// Create mints a project token and returns it with the plaintext, which is
// shown once.
func (s *ServiceToken) Create(ctx context.Context, projectID snow.ID, input ServiceTokenInput) (*domain.ServiceToken, string, error) {
	claim, ok := domain.ClaimFromContext(ctx)
	if !ok || !s.perm.AdminHasProject(ctx, projectID) {
		return nil, "", domain.NewErrorNoPermission()
	}
	return s.mint(ctx, claim.UserID, input, serviceTokenOwner{
		noun: "project",
		lock: func(ctx context.Context) error { return s.repo.LockProject(ctx, projectID) },
		list: func(ctx context.Context) ([]*domain.ServiceToken, error) { return s.repo.ListByProject(ctx, projectID) },
		create: func(ctx context.Context, token domain.ServiceToken) (*domain.ServiceToken, error) {
			token.ProjectID = projectID
			return s.repo.Create(ctx, token)
		},
		audit: func(targetID string, metadata map[string]any) *domain.AuditEntry {
			return projectAudit(domain.AuditServiceTokenCreated, projectID, domain.AuditTargetServiceToken, targetID, metadata)
		},
	})
}

// CreateForOrg mints an organization token (org owner) and returns it with the
// plaintext, which is shown once.
func (s *ServiceToken) CreateForOrg(ctx context.Context, orgID snow.ID, input ServiceTokenInput) (*domain.ServiceToken, string, error) {
	claim, ok := domain.ClaimFromContext(ctx)
	if !ok {
		return nil, "", domain.NewErrorNoPermission()
	}
	if err := s.requireOrgOwner(ctx, orgID); err != nil {
		return nil, "", err
	}
	return s.mint(ctx, claim.UserID, input, serviceTokenOwner{
		noun: "organization",
		lock: func(ctx context.Context) error { return s.repo.LockOrg(ctx, orgID) },
		list: func(ctx context.Context) ([]*domain.ServiceToken, error) { return s.repo.ListByOrg(ctx, orgID) },
		create: func(ctx context.Context, token domain.ServiceToken) (*domain.ServiceToken, error) {
			token.OrgID = orgID
			return s.repo.CreateForOrg(ctx, token)
		},
		audit: func(targetID string, metadata map[string]any) *domain.AuditEntry {
			return orgAudit(domain.AuditServiceTokenCreated, orgID, domain.AuditTargetServiceToken, targetID, metadata)
		},
	})
}

func (s *ServiceToken) requireOrgOwner(ctx context.Context, orgID snow.ID) error {
	owner, err := s.orgs.IsOrgOwner(ctx, orgID)
	if err != nil {
		return err
	}
	if !owner {
		return domain.NewErrorNoPermission()
	}
	return nil
}

func (s *ServiceToken) mint(ctx context.Context, createdBy snow.ID, input ServiceTokenInput, owner serviceTokenOwner) (*domain.ServiceToken, string, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, "", domain.NewErrorUser("a token name is required")
	}
	if utf8.RuneCountInString(name) > maxServiceTokenNameRunes {
		return nil, "", domain.NewErrorUser(fmt.Sprintf("token name must be at most %d characters", maxServiceTokenNameRunes))
	}
	scopes, err := normalizeServiceTokenScopes(input.Scopes)
	if err != nil {
		return nil, "", err
	}
	if input.ExpiresAt != nil && !input.ExpiresAt.After(s.now()) {
		return nil, "", domain.NewErrorUser("expires_at must be in the future")
	}
	plaintext, err := generateServiceToken()
	if err != nil {
		return nil, "", domain.NewErrorInternalServer("generate service token: " + err.Error())
	}
	var created *domain.ServiceToken
	err = auditedWrite(ctx, s.audit, func(ctx context.Context) error {
		if err := owner.lock(ctx); err != nil {
			return err
		}
		existing, err := owner.list(ctx)
		if err != nil {
			return err
		}
		active := 0
		for _, token := range existing {
			if token.Active(s.now()) {
				active++
			}
		}
		if active >= maxServiceTokensActive {
			return domain.NewErrorUser(fmt.Sprintf("at most %d active service tokens are allowed per %s", maxServiceTokensActive, owner.noun))
		}
		created, err = owner.create(ctx, domain.ServiceToken{
			ID:        s.snowNode.Generate(),
			Name:      name,
			TokenHash: hashServiceToken(plaintext),
			Hint:      plaintext[:serviceTokenHintLen],
			Scopes:    scopes,
			CreatedBy: createdBy,
			ExpiresAt: input.ExpiresAt,
		})
		return err
	}, func() *domain.AuditEntry {
		metadata := serviceTokenAuditValue(created)
		if created.ExpiresAt != nil {
			metadata["expires_at"] = created.ExpiresAt.UTC().Format(time.RFC3339)
		}
		return owner.audit(created.ID.Base36(), metadata)
	})
	if err != nil {
		return nil, "", err
	}
	return created, plaintext, nil
}

func (s *ServiceToken) List(ctx context.Context, projectID snow.ID) ([]*domain.ServiceToken, error) {
	if !s.perm.AdminHasProject(ctx, projectID) {
		return nil, domain.NewErrorNoPermission()
	}
	return s.repo.ListByProject(ctx, projectID)
}

// ListForOrg lists the organization's own tokens, not those of its projects.
func (s *ServiceToken) ListForOrg(ctx context.Context, orgID snow.ID) ([]*domain.ServiceToken, error) {
	if err := s.requireOrgOwner(ctx, orgID); err != nil {
		return nil, err
	}
	return s.repo.ListByOrg(ctx, orgID)
}

// Revoke disables a project token for good. Revoking an already revoked token is a 404.
func (s *ServiceToken) Revoke(ctx context.Context, projectID, id snow.ID) (*domain.ServiceToken, error) {
	if !s.perm.AdminHasProject(ctx, projectID) {
		return nil, domain.NewErrorNoPermission()
	}
	return s.revoke(ctx, func(ctx context.Context) (*domain.ServiceToken, error) {
		return s.repo.Revoke(ctx, projectID, id, s.now())
	}, func(targetID string, metadata map[string]any) *domain.AuditEntry {
		return projectAudit(domain.AuditServiceTokenRevoked, projectID, domain.AuditTargetServiceToken, targetID, metadata)
	})
}

// RevokeForOrg disables an organization token for good. Revoking an already
// revoked token is a 404.
func (s *ServiceToken) RevokeForOrg(ctx context.Context, orgID, id snow.ID) (*domain.ServiceToken, error) {
	if err := s.requireOrgOwner(ctx, orgID); err != nil {
		return nil, err
	}
	return s.revoke(ctx, func(ctx context.Context) (*domain.ServiceToken, error) {
		return s.repo.RevokeForOrg(ctx, orgID, id, s.now())
	}, func(targetID string, metadata map[string]any) *domain.AuditEntry {
		return orgAudit(domain.AuditServiceTokenRevoked, orgID, domain.AuditTargetServiceToken, targetID, metadata)
	})
}

func (s *ServiceToken) revoke(ctx context.Context, write func(ctx context.Context) (*domain.ServiceToken, error), audit func(targetID string, metadata map[string]any) *domain.AuditEntry) (*domain.ServiceToken, error) {
	var revoked *domain.ServiceToken
	err := auditedWrite(ctx, s.audit, func(ctx context.Context) error {
		var err error
		revoked, err = write(ctx)
		if domain.IsErrorNotFound(err) {
			return domain.NewErrorNotFound("service token not found")
		}
		return err
	}, func() *domain.AuditEntry {
		return audit(revoked.ID.Base36(), serviceTokenAuditValue(revoked))
	})
	if err != nil {
		return nil, err
	}
	return revoked, nil
}

// Authenticate resolves a service token for a request on the project named by
// orgSlug/projectSlug that needs scope. An empty projectSlug is a request on
// the organization itself, which only organization tokens may make. It returns
// the claims of the user who created the token, tagged with the token id.
// Unknown, revoked or expired tokens and inactive creators are 401; a token
// used outside its project, organization or scopes, or whose creator is no
// longer a project admin (project token) or org owner (organization token), is
// 403.
func (s *ServiceToken) Authenticate(ctx context.Context, plaintext, orgSlug, projectSlug, scope string) (*domain.Claims, error) {
	unauthorized := domain.NewErrorUnauthorized("unauthorized access, token not valid")
	if !strings.HasPrefix(plaintext, domain.ServiceTokenPrefix) {
		return nil, unauthorized
	}
	token, err := s.findByHash(ctx, hashServiceToken(plaintext))
	if err != nil {
		if domain.IsErrorNotFound(err) {
			return nil, unauthorized
		}
		return nil, err
	}
	now := s.now()
	if !token.Active(now) {
		return nil, unauthorized
	}
	if err := s.checkTarget(ctx, token, orgSlug, projectSlug); err != nil {
		return nil, err
	}
	if !token.HasScope(scope) {
		return nil, domain.NewErrorForbidden(fmt.Sprintf("service token lacks the %q scope", scope))
	}
	user, err := s.users.GetByID(ctx, token.CreatedBy)
	if err != nil {
		if domain.IsErrorNotFound(err) {
			return nil, unauthorized
		}
		return nil, err
	}
	if user.Deleted || !user.EmailVerified {
		return nil, unauthorized
	}
	claims := domain.Claims{
		UserID:         user.ID,
		IsSuperAdmin:   user.IsSuperAdmin,
		IsAdmin:        user.IsAdmin,
		OrgID:          []snow.ID{},
		ServiceTokenID: token.ID,
	}
	if err := s.checkCreator(domain.ContextWithClaim(ctx, claims), token); err != nil {
		return nil, err
	}
	if (s.paused == nil || !s.paused()) && (token.LastUsedAt == nil || now.Sub(*token.LastUsedAt) >= serviceTokenTouchEvery) {
		if token.IsOrgToken() {
			_ = s.repo.TouchOrgLastUsed(ctx, token.ID, now)
		} else {
			_ = s.repo.TouchLastUsed(ctx, token.ID, now)
		}
	}
	return &claims, nil
}

// findByHash looks the token up among the project tokens, then the
// organization tokens.
func (s *ServiceToken) findByHash(ctx context.Context, hash string) (*domain.ServiceToken, error) {
	token, err := s.repo.GetByHash(ctx, hash)
	if domain.IsErrorNotFound(err) {
		return s.repo.GetOrgTokenByHash(ctx, hash)
	}
	return token, err
}

// checkTarget refuses a request outside the token's project or organization.
// A missing target gets the same answer as a foreign one, so a token cannot
// probe for names.
func (s *ServiceToken) checkTarget(ctx context.Context, token *domain.ServiceToken, orgSlug, projectSlug string) error {
	refused := domain.NewErrorForbidden("service token is not valid for this project")
	var org *domain.Organization
	var project *domain.Project
	var err error
	if projectSlug == "" {
		refused = domain.NewErrorForbidden("service token is not valid for this organization")
		if !token.IsOrgToken() {
			return refused
		}
		org, err = s.projects.ResolveOrg(ctx, orgSlug)
	} else {
		org, project, err = s.projects.ResolveBySlug(ctx, orgSlug, projectSlug)
	}
	if err != nil {
		if domain.IsErrorNotFound(err) {
			return refused
		}
		return err
	}
	if token.IsOrgToken() {
		if org.ID != token.OrgID {
			return refused
		}
		return nil
	}
	if project.ID != token.ProjectID {
		return refused
	}
	return nil
}

// checkCreator requires the creator, whose claims ctx carries, to still hold
// the role that let them create the token.
func (s *ServiceToken) checkCreator(ctx context.Context, token *domain.ServiceToken) error {
	if !token.IsOrgToken() {
		if !s.perm.AdminHasProject(ctx, token.ProjectID) {
			return domain.NewErrorForbidden("the service token creator is no longer a project admin")
		}
		return nil
	}
	owner, err := s.orgs.IsOrgOwner(ctx, token.OrgID)
	if err != nil {
		return err
	}
	if !owner {
		return domain.NewErrorForbidden("the service token creator is no longer an organization owner")
	}
	return nil
}

func normalizeServiceTokenScopes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, domain.NewErrorUser("at least one scope is required")
	}
	seen := map[string]bool{}
	for _, entry := range raw {
		scope := strings.TrimSpace(entry)
		if !domain.IsValidServiceTokenScope(scope) {
			return nil, domain.NewErrorUser(fmt.Sprintf("unknown scope %q", scope))
		}
		seen[scope] = true
	}
	scopes := make([]string, 0, len(seen))
	for _, scope := range domain.ServiceTokenScopes {
		if seen[scope] {
			scopes = append(scopes, scope)
		}
	}
	return scopes, nil
}

func serviceTokenAuditValue(token *domain.ServiceToken) map[string]any {
	return map[string]any{
		"name":   token.Name,
		"scopes": token.Scopes,
		"hint":   token.Hint,
	}
}

func generateServiceToken() (string, error) {
	buf := make([]byte, serviceTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return domain.ServiceTokenPrefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

func hashServiceToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}
