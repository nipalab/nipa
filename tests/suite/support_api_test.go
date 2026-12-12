package suite_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type apiClient struct {
	baseURL string
	token   string
	http    *http.Client
}

func newAPIClient(baseURL, email, password string) *apiClient {
	c := &apiClient{
		baseURL: baseURL,
		http:    &http.Client{Timeout: 30 * time.Second},
	}
	c.token = c.login(email, password)
	return c
}

func (c *apiClient) login(email, password string) string {
	var resp struct {
		AccessToken string `json:"access_token"`
	}
	c.do(http.MethodPost, "/auth/login", map[string]string{
		"email":    email,
		"password": password,
	}, &resp, false)
	Expect(resp.AccessToken).NotTo(BeEmpty(), "login returned no access token")
	return resp.AccessToken
}

func (c *apiClient) createOrg(name, slug string) {
	c.do(http.MethodPost, "/orgs", map[string]string{
		"name": name,
		"slug": slug,
	}, nil, true)
}

// setProjectLockScope switches a project's file-lock scope ("global" or
// "branch") as a project admin.
func (c *apiClient) setProjectLockScope(org, project, scope string) {
	c.do(http.MethodPatch, "/orgs/"+org+"/projects/"+project, map[string]string{"lock_scope": scope}, nil, true)
}

func (c *apiClient) createProject(org, name, slug string) {
	c.do(http.MethodPost, "/orgs/"+org+"/projects", map[string]string{
		"name": name,
		"slug": slug,
	}, nil, true)
}

func (c *apiClient) createUser(name, email, password string) string {
	var resp struct {
		ID string `json:"id"`
	}
	c.do(http.MethodPost, "/users", map[string]string{
		"name":     name,
		"email":    email,
		"password": password,
	}, &resp, true)
	Expect(resp.ID).NotTo(BeEmpty(), "user creation returned no id")
	return resp.ID
}

// inviteOrgMember invites an email address to an organization.
func (c *apiClient) inviteOrgMember(org, email, role string) {
	c.do(http.MethodPost, "/orgs/"+org+"/invitations", map[string]string{
		"email": email,
		"role":  role,
	}, nil, true)
}

// acceptInvitation accepts the caller's live invitation to org.
func (c *apiClient) acceptInvitation(org string) {
	var mine []struct {
		ID      string `json:"id"`
		OrgSlug string `json:"org_slug"`
	}
	c.do(http.MethodGet, "/me/invitations", nil, &mine, true)
	for _, inv := range mine {
		if inv.OrgSlug == org {
			c.do(http.MethodPost, "/me/invitations/"+inv.ID+"/accept", nil, nil, true)
			return
		}
	}
	Fail("no pending invitation for " + org)
}

// createPathRule grants a user a path prefix permission; permission is the
// PBAC bitmask (1 read, 2 write, 4 lock).
func (c *apiClient) createPathRule(org, project, userID, pathPrefix string, permission uint64) {
	c.do(http.MethodPost, fmt.Sprintf("/orgs/%s/projects/%s/permissions/rules", org, project), map[string]any{
		"user_id":     userID,
		"path_prefix": pathPrefix,
		"permission":  permission,
	}, nil, true)
}

func (c *apiClient) setAdmin(userID string) {
	c.do(http.MethodPatch, "/users/"+userID+"/admin", map[string]bool{"is_admin": true}, nil, true)
}

type webhookJSON struct {
	ID          string   `json:"id"`
	ProjectID   string   `json:"project_id"`
	Name        string   `json:"name"`
	URL         string   `json:"url"`
	Events      []string `json:"events"`
	PathPrefix  string   `json:"path_prefix"`
	IsActive    bool     `json:"is_active"`
	InsecureTLS bool     `json:"insecure_tls"`
	Secret      string   `json:"secret"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

type webhookDeliveryJSON struct {
	ID             string  `json:"id"`
	WebhookID      string  `json:"webhook_id"`
	EventType      string  `json:"event_type"`
	State          string  `json:"state"`
	Attempt        int64   `json:"attempt"`
	ResponseStatus *int64  `json:"response_status"`
	LastError      string  `json:"last_error"`
	DeliveredAt    *string `json:"delivered_at"`
}

func (c *apiClient) createWebhook(org, project string, body map[string]any) webhookJSON {
	var out webhookJSON
	c.do(http.MethodPost, "/orgs/"+org+"/projects/"+project+"/webhooks", body, &out, true)
	return out
}

func (c *apiClient) updateWebhook(org, project, id string, patch map[string]any) webhookJSON {
	var out webhookJSON
	c.do(http.MethodPatch, "/orgs/"+org+"/projects/"+project+"/webhooks/"+id, patch, &out, true)
	return out
}

func (c *apiClient) rotateWebhookSecret(org, project, id string) webhookJSON {
	var out webhookJSON
	c.do(http.MethodPost, "/orgs/"+org+"/projects/"+project+"/webhooks/"+id+"/rotate-secret", nil, &out, true)
	return out
}

func (c *apiClient) testWebhook(org, project, id string) webhookDeliveryJSON {
	var out webhookDeliveryJSON
	c.do(http.MethodPost, "/orgs/"+org+"/projects/"+project+"/webhooks/"+id+"/test", nil, &out, true)
	return out
}

func (c *apiClient) listWebhookDeliveries(org, project, id string) []webhookDeliveryJSON {
	var out []webhookDeliveryJSON
	c.do(http.MethodGet, "/orgs/"+org+"/projects/"+project+"/webhooks/"+id+"/deliveries?limit=50", nil, &out, true)
	return out
}

func (c *apiClient) redeliverWebhook(org, project, id, deliveryID string) webhookDeliveryJSON {
	var out webhookDeliveryJSON
	c.do(http.MethodPost, "/orgs/"+org+"/projects/"+project+"/webhooks/"+id+"/deliveries/"+deliveryID+"/redeliver", nil, &out, true)
	return out
}

func (c *apiClient) reopenMergeRequest(org, project string, number int64) {
	c.do(http.MethodPost, fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/reopen", org, project, number), nil, nil, true)
}

type branchProtectionJSON struct {
	IsProtected           bool  `json:"is_protected"`
	RequiredApprovals     int64 `json:"required_approvals"`
	DismissStaleApprovals bool  `json:"dismiss_stale_approvals"`
	RequireStatusChecks   bool  `json:"require_status_checks"`
	RequiredReviewers     []struct {
		UserID string `json:"user_id"`
		Name   string `json:"name"`
	} `json:"required_reviewers"`
	RequiredChecks []string `json:"required_checks"`
}

type branchProtectionOptions struct {
	Protected             bool
	RequiredApprovals     *int64
	DismissStaleApprovals *bool
	RequireStatusChecks   *bool
	RequiredReviewers     []string
	RequiredChecks        []string
}

func (c *apiClient) setBranchProtectionFull(org, project, branch string, opts branchProtectionOptions) branchProtectionJSON {
	body := map[string]any{"protected": opts.Protected}
	if opts.RequiredApprovals != nil {
		body["required_approvals"] = *opts.RequiredApprovals
	}
	if opts.DismissStaleApprovals != nil {
		body["dismiss_stale_approvals"] = *opts.DismissStaleApprovals
	}
	if opts.RequireStatusChecks != nil {
		body["require_status_checks"] = *opts.RequireStatusChecks
	}
	if opts.RequiredReviewers != nil {
		body["required_reviewers"] = opts.RequiredReviewers
	}
	if opts.RequiredChecks != nil {
		body["required_checks"] = opts.RequiredChecks
	}
	var out branchProtectionJSON
	c.do(http.MethodPut, fmt.Sprintf("/orgs/%s/projects/%s/branches/%s/protection", org, project, branch), body, &out, true)
	return out
}

func (c *apiClient) setBranchProtection(org, project, branch string, protected bool, requiredApprovals *int64, dismissStaleApprovals *bool) branchProtectionJSON {
	return c.setBranchProtectionFull(org, project, branch, branchProtectionOptions{
		Protected:             protected,
		RequiredApprovals:     requiredApprovals,
		DismissStaleApprovals: dismissStaleApprovals,
	})
}

// setMergeRequestAssignees replaces the assignees over the REST API.
func (c *apiClient) setMergeRequestAssignees(org, project string, number int64, userIDs []string) {
	c.do(http.MethodPost, fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/assignees", org, project, number), map[string]any{
		"user_ids": userIDs,
	}, nil, true)
}

// reportMergeRequestCheck records a status check result over the REST API.
func (c *apiClient) reportMergeRequestCheck(org, project string, number int64, name, state, detailsURL string) {
	c.do(http.MethodPost, fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/checks", org, project, number), map[string]any{
		"name":           name,
		"state":          state,
		"details_url":    detailsURL,
		"head_commit_id": c.checkMergeRequest(org, project, number).SourceCommitID,
	}, nil, true)
}

type mergeabilityJSON struct {
	Status         string `json:"status"`
	BlockedBy      string `json:"blocked_by"`
	SourceCommitID string `json:"source_commit_id"`
}

func (c *apiClient) checkMergeRequest(org, project string, number int64) mergeabilityJSON {
	var out mergeabilityJSON
	c.do(http.MethodGet, fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/check", org, project, number), nil, &out, true)
	return out
}

type mergedRequestJSON struct {
	Number int64  `json:"number"`
	Status string `json:"status"`
}

// mergeMergeRequest lands a request over the REST API with an explicit
// strategy and delete-source option.
func (c *apiClient) mergeMergeRequest(org, project string, number int64, strategy string, deleteSource bool) mergedRequestJSON {
	body := map[string]any{}
	if strategy != "" {
		body["strategy"] = strategy
	}
	if deleteSource {
		body["delete_source"] = true
	}
	var out mergedRequestJSON
	c.do(http.MethodPost, fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/merge", org, project, number), body, &out, true)
	return out
}

func (c *apiClient) submitMergeRequestReview(org, project string, number int64, state, body string) string {
	var out struct {
		ID string `json:"id"`
	}
	c.do(http.MethodPost, fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/reviews", org, project, number),
		map[string]string{"state": state, "body": body}, &out, true)
	return out.ID
}

// submitMergeRequestReviewWithComment posts a review decision carrying one
// inline comment and returns the review id.
func (c *apiClient) submitMergeRequestReviewWithComment(org, project string, number int64, state, body, filePath string, newLine int64) string {
	var out struct {
		ID string `json:"id"`
	}
	c.do(http.MethodPost, fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/reviews", org, project, number),
		map[string]any{
			"state": state,
			"body":  body,
			"comments": []map[string]any{
				{"file_path": filePath, "new_line": newLine, "body": "inline review note"},
			},
		}, &out, true)
	return out.ID
}

func (c *apiClient) dismissMergeRequestReview(org, project string, number int64, reviewID string) {
	c.do(http.MethodPost,
		fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/reviews/%s/dismiss", org, project, number, reviewID),
		map[string]string{}, nil, true)
}

func (c *apiClient) withdrawMergeRequestReview(org, project string, number int64, reviewID string) {
	c.do(http.MethodDelete,
		fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/reviews/%s", org, project, number, reviewID),
		nil, nil, true)
}

func (c *apiClient) updateMergeRequestComment(org, project string, number int64, threadID, commentID, body string) {
	c.do(http.MethodPatch,
		fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/threads/%s/comments/%s", org, project, number, threadID, commentID),
		map[string]string{"body": body}, nil, true)
}

func (c *apiClient) deleteMergeRequestComment(org, project string, number int64, threadID, commentID string) {
	c.do(http.MethodDelete,
		fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/threads/%s/comments/%s", org, project, number, threadID, commentID),
		nil, nil, true)
}

func (c *apiClient) deleteMergeRequestThread(org, project string, number int64, threadID string) {
	c.do(http.MethodDelete,
		fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/threads/%s", org, project, number, threadID),
		nil, nil, true)
}

func (c *apiClient) addMergeRequestComment(org, project string, number int64, filePath, body string) {
	c.do(http.MethodPost, fmt.Sprintf("/orgs/%s/projects/%s/merge-requests/%d/threads", org, project, number),
		map[string]string{"file_path": filePath, "body": body}, nil, true)
}

func (c *apiClient) do(method, path string, body any, out any, auth bool) int {
	var reader io.Reader
	hasBody := body != nil
	if body != nil {
		data, err := json.Marshal(body)
		Expect(err).NotTo(HaveOccurred())
		reader = bytes.NewReader(data)
	} else if method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut {
		// The REST services consume JSON, so body-less mutations still need an
		// application/json payload.
		reader = bytes.NewReader([]byte("{}"))
		hasBody = true
	}

	req, err := http.NewRequest(method, c.baseURL+path, reader)
	Expect(err).NotTo(HaveOccurred())
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.http.Do(req)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	Expect(err).NotTo(HaveOccurred())
	Expect(resp.StatusCode).To(BeNumerically(">=", 200), "%s %s: %s", method, path, data)
	Expect(resp.StatusCode).To(BeNumerically("<", 300), "%s %s: %s", method, path, data)

	if out != nil {
		Expect(json.Unmarshal(data, out)).To(Succeed())
	}
	return resp.StatusCode
}

// doRaw performs an authenticated request and returns the status code and body
// without asserting success, for specs that expect failures.
func (c *apiClient) doRaw(method, path string, body any) (int, []byte) {
	var reader io.Reader
	hasBody := body != nil
	if body != nil {
		data, err := json.Marshal(body)
		Expect(err).NotTo(HaveOccurred())
		reader = bytes.NewReader(data)
	} else if method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut {
		reader = bytes.NewReader([]byte("{}"))
		hasBody = true
	}

	req, err := http.NewRequest(method, c.baseURL+path, reader)
	Expect(err).NotTo(HaveOccurred())
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.http.Do(req)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	Expect(err).NotTo(HaveOccurred())
	return resp.StatusCode, data
}

// doAnonRaw performs an unauthenticated request and returns the status code
// and body without asserting success, for the public onboarding endpoints
// (registration, verification, login attempts before confirmation).
func (c *apiClient) doAnonRaw(method, path string, body any) (int, []byte) {
	var reader io.Reader
	hasBody := body != nil
	if body != nil {
		data, err := json.Marshal(body)
		Expect(err).NotTo(HaveOccurred())
		reader = bytes.NewReader(data)
	} else if method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut {
		reader = bytes.NewReader([]byte("{}"))
		hasBody = true
	}

	req, err := http.NewRequest(method, c.baseURL+path, reader)
	Expect(err).NotTo(HaveOccurred())
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	Expect(err).NotTo(HaveOccurred())
	return resp.StatusCode, data
}

// newAPIClientWithToken builds an apiClient around an existing access token,
// e.g. the one a freshly verified account received.
func newAPIClientWithToken(baseURL, token string) *apiClient {
	return &apiClient{
		baseURL: baseURL,
		token:   token,
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

// me returns the authenticated user's id.
func (c *apiClient) me() string {
	var out struct {
		ID string `json:"id"`
	}
	c.do(http.MethodGet, "/me", nil, &out, true)
	return out.ID
}

type orgStorageJSON struct {
	UsedBytes  int64  `json:"used_bytes"`
	QuotaBytes *int64 `json:"quota_bytes"`
	OwnerID    string `json:"owner_id"`
	Projects   []struct {
		ID        string `json:"id"`
		Slug      string `json:"slug"`
		UsedBytes int64  `json:"used_bytes"`
	} `json:"projects"`
}

type ownerStorageJSON struct {
	UserID     string `json:"user_id"`
	UsedBytes  int64  `json:"used_bytes"`
	QuotaBytes *int64 `json:"quota_bytes"`
	Orgs       []struct {
		ID        string `json:"id"`
		Slug      string `json:"slug"`
		UsedBytes int64  `json:"used_bytes"`
	} `json:"orgs"`
}

func (c *apiClient) getOrgStorage(org string) (int, orgStorageJSON) {
	status, data := c.doRaw(http.MethodGet, "/orgs/"+org+"/storage", nil)
	var out orgStorageJSON
	if status >= 200 && status < 300 {
		Expect(json.Unmarshal(data, &out)).To(Succeed())
	}
	return status, out
}

// setOwnerQuota sets or clears (nil) an owner's quota over the admin API.
func (c *apiClient) setOwnerQuota(userID string, quota *int64) (int, ownerStorageJSON) {
	status, data := c.doRaw(http.MethodPut, "/admin/billing/owners/"+userID+"/quota", map[string]any{
		"quota_bytes": quota,
	})
	var out ownerStorageJSON
	if status >= 200 && status < 300 {
		Expect(json.Unmarshal(data, &out)).To(Succeed())
	}
	return status, out
}

func (c *apiClient) getMyBilling() ownerStorageJSON {
	var out ownerStorageJSON
	c.do(http.MethodGet, "/billing/me", nil, &out, true)
	return out
}

// setOrgBillingOwner transfers an organization over the admin API.
func (c *apiClient) setOrgBillingOwner(org, userID string) (int, orgStorageJSON) {
	status, data := c.doRaw(http.MethodPut, "/admin/orgs/"+org+"/billing-owner", map[string]any{
		"user_id": userID,
	})
	var out orgStorageJSON
	if status >= 200 && status < 300 {
		Expect(json.Unmarshal(data, &out)).To(Succeed())
	}
	return status, out
}

// recountOrgStorage rebuilds one organization's ledger over the admin API.
func (c *apiClient) recountOrgStorage(org string) (int, orgStorageJSON) {
	status, data := c.doRaw(http.MethodPost, "/admin/orgs/"+org+"/storage/recount", nil)
	var out orgStorageJSON
	if status >= 200 && status < 300 {
		Expect(json.Unmarshal(data, &out)).To(Succeed())
	}
	return status, out
}

type emailDeliveryJSON struct {
	ID        string    `json:"id"`
	Event     string    `json:"event"`
	UserID    string    `json:"user_id"`
	Email     string    `json:"email"`
	Subject   string    `json:"subject"`
	State     string    `json:"state"`
	Attempts  int64     `json:"attempts"`
	LastError string    `json:"last_error"`
	CreatedAt time.Time `json:"created_at"`
}

type emailDeliveryListJSON struct {
	Deliveries []emailDeliveryJSON `json:"deliveries"`
	NextCursor string              `json:"next_cursor"`
}

func (c *apiClient) listEmailDeliveries(org, project, state string) emailDeliveryListJSON {
	var out emailDeliveryListJSON
	path := fmt.Sprintf("/orgs/%s/projects/%s/emails/deliveries", org, project)
	if state != "" {
		path += "?state=" + state
	}
	c.do(http.MethodGet, path, nil, &out, true)
	return out
}

func (c *apiClient) redeliverEmailDelivery(org, project, id string) emailDeliveryJSON {
	var out emailDeliveryJSON
	c.do(http.MethodPost,
		fmt.Sprintf("/orgs/%s/projects/%s/emails/deliveries/%s/redeliver", org, project, id),
		nil, &out, true)
	return out
}

type sshKeyJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	KeyType     string `json:"key_type"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
	CreatedAt   string `json:"created_at"`
}

func (c *apiClient) addSSHKey(name, publicKey string) sshKeyJSON {
	var out sshKeyJSON
	c.do(http.MethodPost, "/keys", map[string]string{
		"name":       name,
		"public_key": publicKey,
	}, &out, true)
	return out
}

func (c *apiClient) listSSHKeys() []sshKeyJSON {
	var out []sshKeyJSON
	c.do(http.MethodGet, "/keys", nil, &out, true)
	return out
}

func (c *apiClient) removeSSHKey(id string) {
	c.do(http.MethodDelete, "/keys/"+id, nil, nil, true)
}
