package output

import (
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
)

type Locks struct {
	// LockScope is the project's lock scope: "global" or "branch".
	LockScope string `json:"lock_scope"`
	Locks     []Lock `json:"locks"`
}

type Lock struct {
	Path               string        `json:"path"`
	Scope              string        `json:"scope"`
	Branch             string        `json:"branch,omitempty"`
	HeldBy             string        `json:"held_by"`
	HeldByName         string        `json:"held_by_name,omitempty"`
	MergeRequestNumber *int64        `json:"merge_request_number,omitempty"`
	AcquiredAt         string        `json:"acquired_at"`
	ExpiresAt          string        `json:"expires_at,omitempty"`
	Warning            string        `json:"warning,omitempty"`
	Requests           []LockRequest `json:"requests,omitempty"`
}

type LockRequest struct {
	Requester string `json:"requester"`
	Message   string `json:"message,omitempty"`
	At        string `json:"at,omitempty"`
}

// NewLock maps a freshly acquired lock under the project scope it was granted in.
func NewLock(lock *clientDomain.FileLock) Lock {
	if lock == nil {
		return Lock{}
	}
	return NewLockScoped(lock, lock.LockScope)
}

// NewLockScoped maps a lock under the project's lock scope: in the global
// scope every lock is labelled "global", in branch scope default-branch locks
// are "mainline".
func NewLockScoped(lock *clientDomain.FileLock, lockScope string) Lock {
	if lock == nil {
		return Lock{}
	}
	scope := "branch"
	if clientDomain.NormalizeLockScope(lockScope) == clientDomain.LockScopeGlobal {
		scope = clientDomain.LockScopeGlobal
	} else if lock.Global {
		scope = "mainline"
	}
	out := Lock{
		Path:               lock.Path,
		Scope:              scope,
		Branch:             lock.Branch,
		HeldBy:             lock.HeldBy,
		HeldByName:         lock.HeldByName,
		MergeRequestNumber: lock.MergeRequestNumber,
		AcquiredAt:         formatTime(lock.AcquiredAt),
		Warning:            lock.Warning,
	}
	if lock.ExpiresAt != nil {
		out.ExpiresAt = formatTime(*lock.ExpiresAt)
	}
	for _, r := range lock.Requests {
		requester := r.RequesterName
		if requester == "" {
			requester = r.RequesterID
		}
		out.Requests = append(out.Requests, LockRequest{Requester: requester, Message: r.Message, At: formatTime(r.RequestedAt)})
	}
	return out
}

func NewLocks(list *clientDomain.FileLockList) Locks {
	out := Locks{LockScope: list.Scope(), Locks: []Lock{}}
	if list == nil {
		return out
	}
	for _, lock := range list.Locks {
		if lock == nil {
			continue
		}
		out.Locks = append(out.Locks, NewLockScoped(lock, out.LockScope))
	}
	return out
}
