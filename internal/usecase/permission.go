package usecase

import (
	"cmp"
	"context"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

const permissionCacheTTL = 30 * time.Second

const (
	defaultProjectMemberLimit = 50
	maxProjectMemberLimit     = 200
)

//go:generate go run go.uber.org/mock/mockgen -source=$GOFILE -destination=permission_mock_test.go -package=usecase
type pbacRepository interface {
	ProjectOrgID(ctx context.Context, projectID snow.ID) (snow.ID, error)
	ListEffectiveRules(ctx context.Context, projectID snow.ID, userID snow.ID) ([]*domain.PBACRule, error)
	ListRulesByProject(ctx context.Context, projectID snow.ID) ([]*domain.PBACRule, error)
	ListMemberCandidates(ctx context.Context, projectID snow.ID, search string, limit int, everyone bool) ([]*domain.ProjectMember, error)
	CreateRule(ctx context.Context, rule domain.PBACRule) (*domain.PBACRule, error)
	GetRuleForProject(ctx context.Context, projectID snow.ID, ruleID int64) (*domain.PBACRule, error)
	DeleteRuleForProject(ctx context.Context, projectID snow.ID, ruleID int64) error
	ListPathPermissions(ctx context.Context, projectID snow.ID) ([]*domain.ProjectPathPermission, error)
	UpsertPathPermission(ctx context.Context, perm domain.ProjectPathPermission) (*domain.ProjectPathPermission, error)
	DeletePathPermission(ctx context.Context, projectID snow.ID, pathPrefix string) error
}

type userLookup interface {
	GetByID(ctx context.Context, id snow.ID) (*domain.User, error)
}

type groupLookup interface {
	GetByID(ctx context.Context, id snow.ID) (*domain.Group, error)
}

type permissionCacheKey struct {
	projectID snow.ID
	userID    snow.ID
}

type permissionCacheEntry struct {
	expires time.Time
	version uint64
	set     *permissionSet
}

type permissionSet struct {
	rules    []*domain.PBACRule
	defaults []*domain.ProjectPathPermission
	orgOwner bool
}

type Permission struct {
	repo   pbacRepository
	users  userLookup
	groups groupLookup
	orgs   orgAuthorizer
	seats  SeatGate
	audit  AuditRecorder

	mu       sync.Mutex
	cache    map[permissionCacheKey]permissionCacheEntry
	versions map[snow.ID]uint64
}

func NewPermission(repo pbacRepository, users userLookup, groups groupLookup, orgs orgAuthorizer) *Permission {
	return &Permission{
		repo:     repo,
		users:    users,
		groups:   groups,
		orgs:     orgs,
		cache:    map[permissionCacheKey]permissionCacheEntry{},
		versions: map[snow.ID]uint64{},
	}
}

// WithSeatGate gates user-subject rules on the org owner's seat limit.
func (p *Permission) WithSeatGate(gate SeatGate) *Permission {
	p.seats = gate
	return p
}

// WithAudit records access rule and path permission changes.
func (p *Permission) WithAudit(rec AuditRecorder) *Permission {
	p.audit = rec
	return p
}

// HasProjectAccess reports whether the caller holds permission on any path of
// the project. It gates project-wide operations such as listing branches.
func (p *Permission) HasProjectAccess(ctx context.Context, projectID snow.ID, permission domain.Permission) bool {
	claim, ok := domain.ClaimFromContext(ctx)
	if !ok {
		return false
	}
	if claim.IsSuperAdmin || claim.IsAdmin {
		return true
	}
	set, err := p.load(ctx, projectID, claim.UserID)
	if err != nil {
		return false
	}
	return set.grantsAnywhere(permission)
}

// UserHasProjectAccess reports whether another account holds permission on any
// path of the project. It is used to keep notifications and review requests
// from reaching accounts that could not open the project.
func (p *Permission) UserHasProjectAccess(ctx context.Context, projectID, userID snow.ID, permission domain.Permission) bool {
	user, err := p.users.GetByID(ctx, userID)
	if err != nil {
		return false
	}
	filterFor, err := p.AccountFilters(ctx, projectID, permission)
	if err != nil {
		return false
	}
	filter, err := filterFor(ctx, user)
	return err == nil && filter.AllowsAny()
}

// AccountFilter compiles the path filter of one account other than the caller.
type AccountFilter func(ctx context.Context, user *domain.User) (*PathFilter, error)

// AccountFilters prepares CompileFilter for accounts other than the caller, to
// decide who may be told about something in the project. The caller's claim
// plays no part in the answers. Rules are read from the repository rather than
// the cache, because what is sent on an answer cannot be taken back: another
// instance may have revoked them within the cache's lifetime. What the project
// itself defines is read once, here.
func (p *Permission) AccountFilters(ctx context.Context, projectID snow.ID, permission domain.Permission) (AccountFilter, error) {
	defaults, err := p.repo.ListPathPermissions(ctx, projectID)
	if err != nil {
		return nil, err
	}
	orgID, err := p.repo.ProjectOrgID(ctx, projectID)
	if err != nil && !domain.IsErrorNotFound(err) {
		return nil, err
	}
	hasOrg := err == nil
	return func(ctx context.Context, user *domain.User) (*PathFilter, error) {
		if user.IsAdmin || user.IsSuperAdmin {
			return AllowAllFilter(), nil
		}
		filter := &PathFilter{set: &permissionSet{defaults: defaults}, permission: permission}
		if filter.Unrestricted() {
			return filter, nil
		}
		rules, err := p.repo.ListEffectiveRules(ctx, projectID, user.ID)
		if err != nil {
			return nil, err
		}
		filter.set.rules = rules
		if !hasOrg || filter.Unrestricted() {
			return filter, nil
		}
		// IsOrgOwner answers for the claim in its context: hand it one that
		// holds this account and nothing of the caller's.
		asAccount := domain.ContextWithClaim(ctx, domain.Claims{UserID: user.ID})
		if filter.set.orgOwner, err = p.orgs.IsOrgOwner(asAccount, orgID); err != nil {
			return nil, err
		}
		return filter, nil
	}, nil
}

// Effective resolves the permission mask for a single path.
func (p *Permission) Effective(ctx context.Context, projectID snow.ID, path string) domain.Permission {
	claim, ok := domain.ClaimFromContext(ctx)
	if !ok {
		return 0
	}
	if claim.IsSuperAdmin || claim.IsAdmin {
		return domain.PermissionAll
	}
	set, err := p.load(ctx, projectID, claim.UserID)
	if err != nil {
		return 0
	}
	return set.effective(path)
}

// HasPathAccess reports whether the caller holds every bit of permission on path.
func (p *Permission) HasPathAccess(ctx context.Context, projectID snow.ID, path string, permission domain.Permission) bool {
	return p.Effective(ctx, projectID, path).Has(permission)
}

func (p *Permission) requireAdmin(ctx context.Context, projectID snow.ID) error {
	claim, ok := domain.ClaimFromContext(ctx)
	if !ok {
		return domain.NewErrorNoPermission()
	}
	if claim.IsSuperAdmin || claim.IsAdmin {
		return nil
	}
	if p.Effective(ctx, projectID, "").Has(domain.PermissionAdmin) {
		return nil
	}
	return domain.NewErrorNoPermission()
}

func (p *Permission) requireOrgAdmin(ctx context.Context, orgID snow.ID) error {
	claim, ok := domain.ClaimFromContext(ctx)
	if !ok {
		return domain.NewErrorNoPermission()
	}
	if claim.IsSuperAdmin || claim.IsAdmin {
		return nil
	}
	owner, err := p.orgs.IsOrgOwner(ctx, orgID)
	if err != nil {
		return err
	}
	if !owner {
		return domain.NewErrorNoPermission()
	}
	return nil
}

// CompileFilter resolves the caller's rules once so a manifest walk can prune
// directories without a repository round-trip per path.
func (p *Permission) CompileFilter(ctx context.Context, projectID snow.ID, permission domain.Permission) (*PathFilter, error) {
	claim, ok := domain.ClaimFromContext(ctx)
	if !ok {
		return nil, domain.NewErrorNoPermission()
	}
	if claim.IsSuperAdmin || claim.IsAdmin {
		return AllowAllFilter(), nil
	}
	set, err := p.load(ctx, projectID, claim.UserID)
	if err != nil {
		return nil, err
	}
	return &PathFilter{set: set, permission: permission}, nil
}

// PathFilter answers path visibility questions from a compiled rule set.
type PathFilter struct {
	all        bool
	set        *permissionSet
	permission domain.Permission
}

// AllowAllFilter returns a filter that permits every path.
func AllowAllFilter() *PathFilter {
	return &PathFilter{all: true}
}

// All reports whether the filter permits every path.
func (f *PathFilter) All() bool {
	if f == nil {
		return false
	}
	return f.all || (f.set != nil && f.set.orgOwner)
}

// Unrestricted reports whether the filter's permission is held on every path
// of the project, now and for any path added later: an allow-all filter, a
// rule on the project root (rules only add), or a root path default with no
// default anywhere that withholds the permission (the deepest default wins,
// so one denying default below the root hides its folder). It errs on the
// side of false: a caller it reports false for is treated as path-restricted.
func (f *PathFilter) Unrestricted() bool {
	if f == nil {
		return false
	}
	if f.All() {
		return true
	}
	if f.set == nil || f.permission == 0 {
		return false
	}
	for _, rule := range f.set.rules {
		if rule.PathPrefix == "" && rule.Permission.Has(f.permission) {
			return true
		}
	}
	root := false
	for _, def := range f.set.defaults {
		if !def.Permission.Has(f.permission) {
			return false
		}
		if def.PathPrefix == "" {
			root = true
		}
	}
	return root
}

// Allow reports whether path carries every bit of the filter's permission.
func (f *PathFilter) Allow(path string) bool {
	if f == nil {
		return false
	}
	if f.all {
		return true
	}
	return f.set.effective(path).Has(f.permission)
}

// AllowsAny reports whether the filter's permission is held on any path, the
// rule HasProjectAccess applies to the caller.
func (f *PathFilter) AllowsAny() bool {
	if f == nil {
		return false
	}
	return f.all || f.set.grantsAnywhere(f.permission)
}

// CanDescend reports whether any path below dir could be allowed.
func (f *PathFilter) CanDescend(dir string) bool {
	if f == nil {
		return false
	}
	if f.all {
		return true
	}
	if f.set.orgOwner {
		return true
	}
	for _, rule := range f.set.rules {
		if rule.Permission.Has(f.permission) && domain.PrefixCanDescend(rule.PathPrefix, dir) {
			return true
		}
	}
	for _, def := range f.set.defaults {
		if def.Permission.Has(f.permission) && domain.PrefixCanDescend(def.PathPrefix, dir) {
			return true
		}
	}
	return false
}

// appendFingerprint appends a canonical encoding of everything Allow and
// CanDescend depend on, so two filters with equal encodings let exactly the
// same paths through. It holds no ids, names or timestamps: only the
// permission asked for and, per rule and path default, the prefix and the
// bits of that permission it grants. It reports false for a filter it cannot
// describe (a nil filter).
//
// Every filter that allows everything (admins, org owners) encodes the same.
// Rules that grant none of the bits never matter and are left out; path
// defaults are all kept, because a default without the bits shadows the
// shallower ones. Entries are sorted, so the order the repository returned
// them in does not show (defaults sharing a prefix keep theirs: the first one
// wins in effective).
func (f *PathFilter) appendFingerprint(buf []byte) ([]byte, bool) {
	if f == nil {
		return buf, false
	}
	if f.All() {
		return append(buf, 'A'), true
	}
	if f.set == nil {
		return buf, false
	}
	type entry struct {
		prefix string
		bits   domain.Permission
	}
	appendEntries := func(kind byte, entries []entry) {
		buf = append(buf, kind)
		buf = binary.AppendUvarint(buf, uint64(len(entries)))
		for _, e := range entries {
			buf = binary.AppendUvarint(buf, uint64(len(e.prefix)))
			buf = append(buf, e.prefix...)
			buf = binary.AppendUvarint(buf, uint64(e.bits))
		}
	}
	buf = append(buf, 'R')
	buf = binary.AppendUvarint(buf, uint64(f.permission))

	rules := make([]entry, 0, len(f.set.rules))
	for _, rule := range f.set.rules {
		if bits := rule.Permission & f.permission; bits != 0 {
			rules = append(rules, entry{rule.PathPrefix, bits})
		}
	}
	slices.SortFunc(rules, func(a, b entry) int {
		return cmp.Or(strings.Compare(a.prefix, b.prefix), cmp.Compare(a.bits, b.bits))
	})
	appendEntries('r', slices.Compact(rules))

	defaults := make([]entry, 0, len(f.set.defaults))
	for _, def := range f.set.defaults {
		defaults = append(defaults, entry{def.PathPrefix, def.Permission & f.permission})
	}
	slices.SortStableFunc(defaults, func(a, b entry) int { return strings.Compare(a.prefix, b.prefix) })
	appendEntries('d', defaults)
	return buf, true
}

func (p *Permission) CreateRule(ctx context.Context, rule domain.PBACRule) (*domain.PBACRule, error) {
	if rule.ProjectID != nil {
		if err := p.requireAdmin(ctx, *rule.ProjectID); err != nil {
			return nil, err
		}
	} else if err := p.requireOrgAdmin(ctx, rule.OrgID); err != nil {
		return nil, err
	}
	if (rule.UserID == nil) == (rule.GroupID == nil) {
		return nil, domain.NewErrorUser("rule must target exactly one user or group")
	}
	if rule.Permission == 0 {
		return nil, domain.NewErrorUser("rule permission must not be empty")
	}
	if !rule.Permission.IsValid() {
		return nil, domain.NewErrorUser("invalid rule permission")
	}
	prefix, err := domain.NormalizePathPrefix(rule.PathPrefix)
	if err != nil {
		return nil, domain.NewErrorUser(err.Error())
	}
	rule.PathPrefix = prefix

	if rule.UserID != nil {
		if _, err := p.users.GetByID(ctx, *rule.UserID); err != nil {
			if domain.IsErrorNotFound(err) {
				return nil, domain.NewErrorUser("user not found")
			}
			return nil, err
		}
	}
	if rule.GroupID != nil {
		group, err := p.groups.GetByID(ctx, *rule.GroupID)
		if err != nil {
			if domain.IsErrorNotFound(err) {
				return nil, domain.NewErrorUser("group not found")
			}
			return nil, err
		}
		if group.OrgID != rule.OrgID {
			return nil, domain.NewErrorUser("group not found")
		}
	}

	var created *domain.PBACRule
	insert := func(ctx context.Context) error {
		var err error
		created, err = p.repo.CreateRule(ctx, rule)
		return err
	}
	err = auditedWrite(ctx, p.audit, func(ctx context.Context) error {
		if rule.UserID != nil {
			return admitSeat(ctx, p.seats, rule.OrgID, *rule.UserID, insert)
		}
		return insert(ctx)
	}, func() *domain.AuditEntry {
		return ruleAudit(domain.AuditAccessRuleCreated, created)
	})
	if err != nil {
		return nil, err
	}
	p.invalidateAll()
	return created, nil
}

func (p *Permission) DeleteRule(ctx context.Context, projectID snow.ID, ruleID int64) error {
	if err := p.requireAdmin(ctx, projectID); err != nil {
		return err
	}
	rule, err := p.repo.GetRuleForProject(ctx, projectID, ruleID)
	if err != nil {
		return err
	}
	if rule.ProjectID == nil {
		if err := p.requireOrgAdmin(ctx, rule.OrgID); err != nil {
			return err
		}
	}
	if err := auditedWrite(ctx, p.audit, func(ctx context.Context) error {
		return p.repo.DeleteRuleForProject(ctx, projectID, ruleID)
	}, func() *domain.AuditEntry {
		return ruleAudit(domain.AuditAccessRuleDeleted, rule)
	}); err != nil {
		return err
	}
	p.invalidateAll()
	return nil
}

func (p *Permission) ListRules(ctx context.Context, projectID snow.ID) ([]*domain.PBACRule, error) {
	if err := p.requireAdmin(ctx, projectID); err != nil {
		return nil, err
	}
	return p.repo.ListRulesByProject(ctx, projectID)
}

func (p *Permission) ListPathPermissions(ctx context.Context, projectID snow.ID) ([]*domain.ProjectPathPermission, error) {
	if err := p.requireAdmin(ctx, projectID); err != nil {
		return nil, err
	}
	return p.repo.ListPathPermissions(ctx, projectID)
}

// MyPermissions returns the caller's effective project mask plus the rules and
// defaults that produced it.
func (p *Permission) MyPermissions(ctx context.Context, projectID snow.ID) (domain.Permission, []*domain.PBACRule, []*domain.ProjectPathPermission, error) {
	claim, ok := domain.ClaimFromContext(ctx)
	if !ok {
		return 0, nil, nil, domain.NewErrorNoPermission()
	}
	if claim.IsSuperAdmin || claim.IsAdmin {
		defaults, err := p.repo.ListPathPermissions(ctx, projectID)
		if err != nil {
			return 0, nil, nil, err
		}
		return domain.PermissionAll, nil, defaults, nil
	}
	set, err := p.load(ctx, projectID, claim.UserID)
	if err != nil {
		return 0, nil, nil, err
	}
	if set.orgOwner {
		return domain.PermissionAll, set.rules, set.defaults, nil
	}
	var mask domain.Permission
	for _, rule := range set.rules {
		mask |= rule.Permission
	}
	for _, def := range set.defaults {
		mask |= def.Permission
	}
	return mask, set.rules, set.defaults, nil
}

func (p *Permission) AdminHasProject(ctx context.Context, projectID snow.ID) bool {
	return p.requireAdmin(ctx, projectID) == nil
}

// InvalidateAll drops cached rule sets after changes made outside this usecase.
func (p *Permission) InvalidateAll() {
	p.invalidateAll()
}

func (p *Permission) SetPathPermission(ctx context.Context, projectID snow.ID, pathPrefix string, permission domain.Permission) (*domain.ProjectPathPermission, error) {
	if err := p.requireAdmin(ctx, projectID); err != nil {
		return nil, err
	}
	if !permission.IsValid() {
		return nil, domain.NewErrorUser("invalid permission")
	}
	prefix, err := domain.NormalizePathPrefix(pathPrefix)
	if err != nil {
		return nil, domain.NewErrorUser(err.Error())
	}
	old, err := p.auditedPathPermission(ctx, projectID, prefix)
	if err != nil {
		return nil, err
	}
	var perm *domain.ProjectPathPermission
	err = auditedWrite(ctx, p.audit, func(ctx context.Context) error {
		var err error
		perm, err = p.repo.UpsertPathPermission(ctx, domain.ProjectPathPermission{
			ProjectID:  projectID,
			PathPrefix: prefix,
			Permission: permission,
		})
		return err
	}, func() *domain.AuditEntry {
		metadata := map[string]any{"path_prefix": prefix, "new_permission": int64(permission)}
		if old != nil {
			metadata["old_permission"] = int64(old.Permission)
		}
		return projectAudit(domain.AuditAccessPathPermissionSet, projectID, domain.AuditTargetPathPermission, prefix, metadata)
	})
	if err != nil {
		return nil, err
	}
	p.invalidateAll()
	return perm, nil
}

func (p *Permission) DeletePathPermission(ctx context.Context, projectID snow.ID, pathPrefix string) error {
	if err := p.requireAdmin(ctx, projectID); err != nil {
		return err
	}
	prefix, err := domain.NormalizePathPrefix(pathPrefix)
	if err != nil {
		return domain.NewErrorUser(err.Error())
	}
	old, err := p.auditedPathPermission(ctx, projectID, prefix)
	if err != nil {
		return err
	}
	if err := auditedWrite(ctx, p.audit, func(ctx context.Context) error {
		return p.repo.DeletePathPermission(ctx, projectID, prefix)
	}, func() *domain.AuditEntry {
		metadata := map[string]any{"path_prefix": prefix}
		if old != nil {
			metadata["old_permission"] = int64(old.Permission)
		}
		return projectAudit(domain.AuditAccessPathPermissionDeleted, projectID, domain.AuditTargetPathPermission, prefix, metadata)
	}); err != nil {
		return err
	}
	p.invalidateAll()
	return nil
}

func (p *Permission) load(ctx context.Context, projectID snow.ID, userID snow.ID) (*permissionSet, error) {
	key := permissionCacheKey{projectID: projectID, userID: userID}
	now := time.Now()

	p.mu.Lock()
	version, ok := p.versions[projectID]
	if !ok {
		p.versions[projectID] = 0
	}
	if entry, ok := p.cache[key]; ok && entry.version == version && now.Before(entry.expires) {
		set := entry.set
		p.mu.Unlock()
		return set, nil
	}
	p.mu.Unlock()

	rules, err := p.repo.ListEffectiveRules(ctx, projectID, userID)
	if err != nil {
		return nil, err
	}
	defaults, err := p.repo.ListPathPermissions(ctx, projectID)
	if err != nil {
		return nil, err
	}

	set := &permissionSet{rules: rules, defaults: defaults}
	orgID, err := p.repo.ProjectOrgID(ctx, projectID)
	if err != nil {
		if !domain.IsErrorNotFound(err) {
			return nil, err
		}
	} else {
		owner, err := p.orgs.IsOrgOwner(ctx, orgID)
		if err != nil {
			return nil, err
		}
		set.orgOwner = owner
	}

	p.mu.Lock()
	if p.versions[projectID] == version {
		p.cache[key] = permissionCacheEntry{
			expires: now.Add(permissionCacheTTL),
			version: version,
			set:     set,
		}
	}
	p.mu.Unlock()
	return set, nil
}

func (p *Permission) invalidateAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for projectID := range p.versions {
		p.versions[projectID]++
	}
	p.cache = map[permissionCacheKey]permissionCacheEntry{}
}

func (s *permissionSet) grantsAnywhere(permission domain.Permission) bool {
	if permission == 0 {
		return false
	}
	if s.orgOwner {
		return true
	}
	for _, rule := range s.rules {
		if rule.Permission&permission != 0 {
			return true
		}
	}
	for _, def := range s.defaults {
		if def.Permission&permission != 0 {
			return true
		}
	}
	return false
}

func (s *permissionSet) effective(path string) domain.Permission {
	if s.orgOwner {
		return domain.PermissionAll
	}
	var mask domain.Permission
	for _, rule := range s.rules {
		if domain.PrefixCovers(rule.PathPrefix, path) {
			mask |= rule.Permission
		}
	}

	var deepest *domain.ProjectPathPermission
	for _, def := range s.defaults {
		if !domain.PrefixCovers(def.PathPrefix, path) {
			continue
		}
		if deepest == nil || len(def.PathPrefix) > len(deepest.PathPrefix) {
			deepest = def
		}
	}
	if deepest != nil {
		mask |= deepest.Permission
	}
	return mask
}

// auditedPathPermission returns the current default for prefix, or nil when
// none is set or auditing is off.
func (p *Permission) auditedPathPermission(ctx context.Context, projectID snow.ID, prefix string) (*domain.ProjectPathPermission, error) {
	if p.audit == nil {
		return nil, nil
	}
	perms, err := p.repo.ListPathPermissions(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, perm := range perms {
		if perm.PathPrefix == prefix {
			return perm, nil
		}
	}
	return nil, nil
}

func ruleAudit(action string, rule *domain.PBACRule) *domain.AuditEntry {
	metadata := map[string]any{
		"rule_id":     rule.ID,
		"path_prefix": rule.PathPrefix,
		"permission":  int64(rule.Permission),
	}
	if rule.UserID != nil {
		metadata["user_id"] = *rule.UserID
	}
	if rule.GroupID != nil {
		metadata["group_id"] = *rule.GroupID
	}
	entry := orgAudit(action, rule.OrgID, domain.AuditTargetAccessRule, strconv.FormatInt(rule.ID, 10), metadata)
	if rule.ProjectID != nil {
		entry.ProjectID = domain.IDPtr(*rule.ProjectID)
	}
	return entry
}

// ListProjectMembers lists the users who can read the project and so can be
// asked to review or be assigned: org owners and the subjects of rules that
// grant read, or every org member and rule subject when a project default
// grants read to all. Matched on name, ordered by name, readers only.
func (p *Permission) ListProjectMembers(ctx context.Context, projectID snow.ID, query string, limit int) ([]*domain.ProjectMember, error) {
	if !p.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return nil, domain.NewErrorNoPermission()
	}
	if limit <= 0 {
		limit = defaultProjectMemberLimit
	}
	if limit > maxProjectMemberLimit {
		limit = maxProjectMemberLimit
	}
	defaults, err := p.repo.ListPathPermissions(ctx, projectID)
	if err != nil {
		return nil, err
	}
	everyone := false
	for _, def := range defaults {
		if def.Permission&domain.PermissionRead != 0 {
			everyone = true
			break
		}
	}
	return p.repo.ListMemberCandidates(ctx, projectID, strings.TrimSpace(query), limit, everyone)
}
