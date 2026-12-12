package domain

import "time"

// FileLock is an exclusive claim on a binary path held by one user.
type FileLock struct {
	ID                 string
	Path               string
	Branch             string
	Global             bool
	HeldBy             string
	HeldByName         string
	MergeRequestNumber *int64
	AcquiredAt         time.Time
	ExpiresAt          *time.Time
	// Requests are the release requests teammates made for this lock.
	Requests []FileLockRequest
	// Warning reports a local follow-up (pinning, capturing the old version)
	// that failed after the server granted the lock.
	Warning string
	// LockScope is the project's lock scope this lock was granted under
	// ("global" or "branch"); empty when it was not determined.
	LockScope string
	// BranchIgnored is set when the caller asked for a branch but the project
	// uses the global lock scope, where the branch plays no role.
	BranchIgnored bool
}

// Lock scopes of a project. Global locks apply on every branch; branch scope
// is the legacy rule where default-branch locks guard only the default branch
// and other locks only their own branch.
const (
	LockScopeGlobal = "global"
	LockScopeBranch = "branch"
)

// NormalizeLockScope maps the wire value to a known scope. An empty value comes
// from an old server, which behaves branch-scoped.
func NormalizeLockScope(scope string) string {
	if scope == LockScopeGlobal {
		return LockScopeGlobal
	}
	return LockScopeBranch
}

// FileLockList is the project's locks plus the lock scope they live under.
type FileLockList struct {
	Locks     []*FileLock
	LockScope string
}

// Global reports whether the project uses the global lock scope.
func (l *FileLockList) Global() bool {
	return l != nil && NormalizeLockScope(l.LockScope) == LockScopeGlobal
}

// Scope returns the normalized lock scope (never empty).
func (l *FileLockList) Scope() string {
	if l == nil {
		return LockScopeBranch
	}
	return NormalizeLockScope(l.LockScope)
}

// LockApplies reports whether lock guards the given branch. In global scope
// every lock applies everywhere; in branch scope a global (mainline) lock
// guards only the default branch and other locks only their own branch.
func LockApplies(scope string, lock *FileLock, branch string, defaultBranch bool) bool {
	if lock == nil {
		return false
	}
	if NormalizeLockScope(scope) == LockScopeGlobal {
		return true
	}
	if defaultBranch {
		return lock.Global
	}
	return !lock.Global && lock.Branch == branch
}

// FileLockRequest is a teammate's request to release a lock. RequestedAt is
// the last time the holder was notified.
type FileLockRequest struct {
	ID            string
	RequesterID   string
	RequesterName string
	Message       string
	RequestedAt   time.Time
}
