package webhook

import "time"

// Push file operation values.
const (
	PushFileAdded    = "added"
	PushFileModified = "modified"
	PushFileDeleted  = "deleted"
)

// PushPayload is the body of a push event.
type PushPayload struct {
	Envelope
	Changes []PushChange `json:"changes"`
}

type PushChange struct {
	Branch         string     `json:"branch"`
	BranchID       string     `json:"branch_id"`
	Created        bool       `json:"created"`
	Deleted        bool       `json:"deleted"`
	Forced         bool       `json:"forced"`
	Before         string     `json:"before"`
	After          string     `json:"after"`
	Message        string     `json:"message,omitempty"`
	Files          []PushFile `json:"files"`
	FilesTruncated bool       `json:"files_truncated,omitempty"`
	// ExternalsChanged lists the externals a push adds, removes, re-pins or
	// re-points; present only when it changed the root .nipaexternals.
	ExternalsChanged []ExternalChange `json:"externals_changed,omitempty"`
}

// ExternalChange is one entry of externals_changed: Old is empty for an added
// external, New for a removed one; each is the commit pin, or tag=<name>,
// branch=<name> (floating) or head for an unpinned entry.
type ExternalChange struct {
	Path string `json:"path"`
	URL  string `json:"url"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

type PushFile struct {
	Path      string `json:"path"`
	Operation string `json:"op"`
	Binary    bool   `json:"binary"`
	SizeBytes int64  `json:"size_bytes"`
}

// MergeRequestPayload is the body of an mr.* event.
type MergeRequestPayload struct {
	Envelope
	MergeRequest MergeRequestInfo `json:"merge_request"`
}

type MergeRequestInfo struct {
	ID            string    `json:"id"`
	Number        int64     `json:"number"`
	Title         string    `json:"title"`
	Description   string    `json:"description,omitempty"`
	State         string    `json:"state"`
	SourceBranch  string    `json:"source_branch"`
	TargetBranch  string    `json:"target_branch"`
	AuthorID      string    `json:"author_id"`
	MergeCommitID string    `json:"merge_commit_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// BranchPayload is the body of a branch.* event.
type BranchPayload struct {
	Envelope
	Branch BranchInfo `json:"branch"`
}

type BranchInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	CommitID string `json:"commit_id,omitempty"`
	Default  bool   `json:"default"`
}

// TagPayload is the body of a tag.* event.
type TagPayload struct {
	Envelope
	Tag TagInfo `json:"tag"`
}

type TagInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CommitID  string `json:"commit_id"`
	Message   string `json:"message,omitempty"`
	CreatedBy string `json:"created_by"`
}

// LockPayload is the body of a lock.* event.
type LockPayload struct {
	Envelope
	Lock LockInfo `json:"lock"`
}

type LockInfo struct {
	ID            string `json:"id"`
	Path          string `json:"path"`
	Branch        string `json:"branch,omitempty"`
	HeldBy        string `json:"held_by"`
	HeldByName    string `json:"held_by_name,omitempty"`
	RequesterID   string `json:"requester_id"`
	RequesterName string `json:"requester_name,omitempty"`
	Message       string `json:"message,omitempty"`
}
