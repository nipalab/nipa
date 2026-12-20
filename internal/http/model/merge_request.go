package model

import "time"

type MergeabilityResponse struct {
	Status            string `json:"status"`
	SourceCommitID    string `json:"source_commit_id,omitempty"`
	TargetCommitID    string `json:"target_commit_id,omitempty"`
	MergeBaseCommitID string `json:"merge_base_commit_id,omitempty"`
	BlockedBy         string `json:"blocked_by,omitempty"`
}

type MergeRequestResponse struct {
	ID                string                `json:"id"`
	Number            int64                 `json:"number"`
	ProjectID         string                `json:"project_id"`
	SourceBranch      string                `json:"source_branch"`
	TargetBranch      string                `json:"target_branch"`
	Title             string                `json:"title"`
	Description       string                `json:"description"`
	Status            string                `json:"status"`
	Draft             bool                  `json:"draft"`
	MergeCommitID     string                `json:"merge_commit_id,omitempty"`
	MergeBaseCommitID string                `json:"merge_base_commit_id,omitempty"`
	CreatedBy         string                `json:"created_by"`
	CreatedAt         time.Time             `json:"created_at"`
	UpdatedAt         time.Time             `json:"updated_at"`
	Assignees         []ReviewActorResponse `json:"assignees,omitempty"`
	Mergeability      *MergeabilityResponse `json:"mergeability,omitempty"`
	Review            *ReviewStateResponse  `json:"review,omitempty"`
	IssueKeys         []IssueKeyResponse    `json:"issue_keys,omitempty"`
}

type MergeRequestListResponse struct {
	MergeRequests []MergeRequestResponse `json:"merge_requests"`
	// NextCursor is set when the page was full; pass it as the after query
	// parameter to fetch the next page.
	NextCursor string `json:"next_cursor,omitempty"`
}

type CreateMergeRequestRequest struct {
	Title        string `json:"title"`
	Description  string `json:"description"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	Draft        bool   `json:"draft"`
	// ReviewerIDs and AssigneeIDs are base36 user ids; either needs project write.
	ReviewerIDs []string `json:"reviewer_ids,omitempty"`
	AssigneeIDs []string `json:"assignee_ids,omitempty"`
}

type UpdateMergeRequestRequest struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	// Draft is optional: absent leaves the draft state untouched.
	Draft *bool `json:"draft,omitempty"`
}

type MergeMergeRequestRequest struct {
	// Strategy is ff (default), merge, squash or rebase.
	Strategy     string `json:"strategy"`
	DeleteSource bool   `json:"delete_source"`
}

type SetAssigneesRequest struct {
	// UserIDs are base36 snow IDs; the set replaces the current assignees.
	UserIDs []string `json:"user_ids"`
}

type MergeRequestCheckResponse struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	State      string              `json:"state"`
	DetailsURL string              `json:"details_url,omitempty"`
	Reporter   ReviewActorResponse `json:"reporter"`
	CreatedAt  time.Time           `json:"created_at"`
	UpdatedAt  time.Time           `json:"updated_at"`
}

type ReportMergeRequestCheckRequest struct {
	Name         string `json:"name"`
	State        string `json:"state"`
	DetailsURL   string `json:"details_url"`
	HeadCommitID string `json:"head_commit_id"`
}

type MergeRequestDiffResponse struct {
	BaseID string             `json:"base_id,omitempty"`
	Files  []DiffFileResponse `json:"files"`
	// ExternalsChanged is set when the diff changes the root .nipaexternals.
	ExternalsChanged []ExternalChangeResponse `json:"externals_changed,omitempty"`
}
