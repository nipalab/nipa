package domain

import (
	"encoding/json"
	"time"

	"github.com/nipalab/nipa/internal/snow"
)

type Organization struct {
	ID              snow.ID    `json:"id"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	Deleted         bool       `json:"deleted"`
	DeletedAt       *time.Time `json:"deleted_at,omitempty"`
	Name            string     `json:"name"`
	Slug            string     `json:"slug"`
	CreatedByUserID snow.ID    `json:"created_by_user_id"`
}

type Project struct {
	ID          snow.ID         `json:"id"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	Deleted     bool            `json:"deleted"`
	DeletedAt   *time.Time      `json:"deleted_at,omitempty"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Slug        string          `json:"slug"`
	OrgID       snow.ID         `json:"org_id"`
	Settings    ProjectSettings `json:"settings"`
}

// LockScope says whether file locks are shared by the whole project or kept
// per branch.
type LockScope string

const (
	// LockScopeGlobal makes every lock project-global (the default).
	LockScopeGlobal LockScope = "global"
	// LockScopeBranch scopes locks taken off the default branch to that branch.
	LockScopeBranch LockScope = "branch"
)

// ProjectSettingLockScope is the settings key of ProjectSettings.LockScope.
const ProjectSettingLockScope = "lock_scope"

// ProjectSettingKeys is the allow-list of keys SetProjectSetting may write.
var ProjectSettingKeys = map[string]struct{}{ProjectSettingLockScope: {}}

// ProjectSettings is the typed view of the projects.settings JSON object. A
// missing key means the default.
type ProjectSettings struct {
	LockScope LockScope `json:"lock_scope,omitempty"`
}

// EffectiveLockScope maps an unset scope to the default (global).
func (s ProjectSettings) EffectiveLockScope() LockScope {
	if s.LockScope == "" {
		return LockScopeGlobal
	}
	return s.LockScope
}

// Validate rejects unknown setting values.
func (s ProjectSettings) Validate() error {
	switch s.LockScope {
	case "", LockScopeGlobal, LockScopeBranch:
		return nil
	}
	return NewErrorUser("lock_scope must be \"global\" or \"branch\"")
}

// ParseProjectSettings decodes the stored JSON, ignoring unknown keys. Empty
// input yields the defaults.
func ParseProjectSettings(raw []byte) (ProjectSettings, error) {
	var s ProjectSettings
	if len(raw) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return ProjectSettings{}, err
	}
	return s, nil
}
