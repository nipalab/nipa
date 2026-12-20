package model

import "time"

type TreeEntryResponse struct {
	Name       string          `json:"name"`
	Path       string          `json:"path"`
	Type       string          `json:"type"`
	Mode       int             `json:"mode,omitempty"`
	SizeBytes  int64           `json:"size_bytes,omitempty"`
	IsBinary   bool            `json:"is_binary,omitempty"`
	Hash       string          `json:"hash,omitempty"`
	LastCommit *CommitResponse `json:"last_commit,omitempty"`
	// Kind is "external" for an external declared in the root
	// .nipaexternals (docs/EXTERNALS.md 4.9.2): Type is then "external"
	// when the parent tracks nothing at the path (the usual case), else the
	// tracked entry's type. External describes it.
	Kind     string            `json:"kind,omitempty"`
	External *ExternalResponse `json:"external,omitempty"`
}

type TreeResponse struct {
	Path         string              `json:"path"`
	Entries      []TreeEntryResponse `json:"entries"`
	LatestCommit *CommitResponse     `json:"latest_commit,omitempty"`
	// External is set when Path is at or below a declared external; its
	// SubPath is the part of Path below the external's mount.
	External *ExternalResponse `json:"external,omitempty"`
}

// ExternalResponse is one external of the root .nipaexternals: its mount
// path, the URL and options as written, and, when the URL names a project of
// this server the caller can read, that project ("org/project") with the
// revision and folder to browse it at.
type ExternalResponse struct {
	Path       string `json:"path"`
	URL        string `json:"url"`
	Commit     string `json:"commit,omitempty"`
	Tag        string `json:"tag,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Float      bool   `json:"float,omitempty"`
	Root       string `json:"root,omitempty"`
	Optional   bool   `json:"optional,omitempty"`
	Project    string `json:"project,omitempty"`
	Rev        string `json:"rev,omitempty"`
	TargetPath string `json:"target_path,omitempty"`
	SubPath    string `json:"sub_path,omitempty"`
	// PinNotFound marks a commit pin that is not a commit of Project: there
	// is no revision to browse (Rev is empty), so clients must not link it.
	PinNotFound bool `json:"pin_not_found,omitempty"`
}

// ExternalChangeResponse is one external a diff adds, removes, re-pins or
// re-points (the push webhook's externals_changed entry): Old is empty when
// added, New when removed; each is the commit pin, or tag=<name>,
// branch=<name> (floating) or head. Project is set when the URL names a
// project of this server the caller can read; OldCommit/NewCommit are then
// the commit ids of commit pins in that project (a hex pin resolved; the old
// one only when the URL did not change), what links should use. Commits lists the
// target's commits from New back to Old (newest first, at most 50,
// CommitsTruncated when there are more) when both are commit pins and New
// descends from Old.
type ExternalChangeResponse struct {
	Path             string           `json:"path"`
	URL              string           `json:"url"`
	Old              string           `json:"old"`
	New              string           `json:"new"`
	Project          string           `json:"project,omitempty"`
	OldCommit        string           `json:"old_commit,omitempty"`
	NewCommit        string           `json:"new_commit,omitempty"`
	Commits          []CommitResponse `json:"commits,omitempty"`
	CommitsTruncated bool             `json:"commits_truncated,omitempty"`
}

type BranchResponse struct {
	ID                    string                `json:"id"`
	Name                  string                `json:"name"`
	IsDefault             bool                  `json:"is_default"`
	IsProtected           bool                  `json:"is_protected"`
	RequiredApprovals     int64                 `json:"required_approvals"`
	DismissStaleApprovals bool                  `json:"dismiss_stale_approvals"`
	RequireStatusChecks   bool                  `json:"require_status_checks"`
	RequiredReviewers     []ReviewActorResponse `json:"required_reviewers,omitempty"`
	RequiredChecks        []string              `json:"required_checks,omitempty"`
	CommitID              string                `json:"commit_id,omitempty"`
	UpdatedAt             time.Time             `json:"updated_at"`
	IssueKeys             []IssueKeyResponse    `json:"issue_keys,omitempty"`
}

type CommitResponse struct {
	ID          string             `json:"id"`
	Parent1ID   string             `json:"parent_1_id,omitempty"`
	Parent2ID   string             `json:"parent_2_id,omitempty"`
	Message     string             `json:"message"`
	AuthorName  string             `json:"author_name,omitempty"`
	AuthorEmail string             `json:"author_email,omitempty"`
	CreatedAt   time.Time          `json:"created_at"`
	Origin      string             `json:"origin,omitempty"`
	IssueKeys   []IssueKeyResponse `json:"issue_keys,omitempty"`
}

type DiffLineResponse struct {
	Kind string `json:"kind"`
	Old  int    `json:"old_line,omitempty"`
	New  int    `json:"new_line,omitempty"`
	Text string `json:"text"`
	// NoNewline marks the last line of a file that has no trailing newline.
	NoNewline bool `json:"no_newline,omitempty"`
}

type DiffHunkResponse struct {
	OldStart int                `json:"old_start"`
	OldLines int                `json:"old_lines"`
	NewStart int                `json:"new_start"`
	NewLines int                `json:"new_lines"`
	Lines    []DiffLineResponse `json:"lines"`
}

type DiffFileResponse struct {
	Path      string             `json:"path"`
	OldPath   string             `json:"old_path,omitempty"`
	Status    string             `json:"status"`
	Binary    bool               `json:"binary"`
	Additions int                `json:"additions"`
	Deletions int                `json:"deletions"`
	Patch     []string           `json:"patch,omitempty"`
	Hunks     []DiffHunkResponse `json:"hunks,omitempty"`
	// TooLarge is set when the file is too big to diff: Patch and Hunks are
	// left out.
	TooLarge bool `json:"too_large,omitempty"`
	// CountsApproximate is set when Additions and Deletions are estimates
	// (an upper bound) because the file was not diffed.
	CountsApproximate bool `json:"counts_approximate,omitempty"`
}

type CommitDiffResponse struct {
	CommitID string             `json:"commit_id"`
	BaseID   string             `json:"base_id,omitempty"`
	Files    []DiffFileResponse `json:"files"`
	// ExternalsChanged is set when the diff changes the root .nipaexternals.
	ExternalsChanged []ExternalChangeResponse `json:"externals_changed,omitempty"`
}

type CreateBranchRequest struct {
	Name string `json:"name"`
	From string `json:"from"`
}

type RenameBranchRequest struct {
	Name string `json:"name"`
}

type SetBranchProtectionRequest struct {
	Protected bool `json:"protected"`
	// RequiredApprovals is optional: absent keeps the current value.
	RequiredApprovals *int64 `json:"required_approvals,omitempty"`
	// DismissStaleApprovals is optional: absent keeps the current value.
	DismissStaleApprovals *bool `json:"dismiss_stale_approvals,omitempty"`
	// RequireStatusChecks is optional: absent keeps the current value.
	RequireStatusChecks *bool `json:"require_status_checks,omitempty"`
	// RequiredReviewers is optional: absent keeps the current set.
	RequiredReviewers *[]string `json:"required_reviewers,omitempty"`
	// RequiredChecks is optional: absent keeps the current set.
	RequiredChecks *[]string `json:"required_checks,omitempty"`
}

type CommitContainsResponse struct {
	Commit    string `json:"commit"`
	Ref       string `json:"ref"`
	RefCommit string `json:"ref_commit,omitempty"`
	Contains  bool   `json:"contains"`
}
