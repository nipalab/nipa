import { apiFetch, apiJson, errorFromResponse, establishSession } from './client'
import type {
  AuditListFilters,
  AuditListResponse,
  BillingCheckoutRequest,
  BillingItemsRequest,
  BillingSummary,
  BlobResponse,
  BranchResponse,
  CommitContainsResponse,
  CommitDiffResponse,
  CreateServiceTokenInput,
  CreateStorageServerInput,
  CommitResponse,
  CreateWebhookInput,
  FileLockRequestResponse,
  FileLockResponse,
  GroupResponse,
  IdentityResponse,
  MFAStatusResponse,
  RecoveryCodesResponse,
  TOTPEnrollmentResponse,
  MergeRequestCheckResponse,
  MergeRequestDiffResponse,
  MergeRequestListResponse,
  MergeRequestResponse,
  OnboardingCapabilities,
  OrgStorageResponse,
  OrgStorageServerResponse,
  OwnerStorageResponse,
  ProjectStorageLocationResponse,
  StorageServerResponse,
  StorageServerTestResponse,
  UpdateStorageServerInput,
  ReviewRequestResponse,
  ReviewResponse,
  ReviewStateResponse,
  SSHKeyResponse,
  ServiceTokenResponse,
  MessageResponse,
  TokenResponse,
  OrgMemberResponse,
  OrgResponse,
  PBACRuleResponse,
  PermissionEntry,
  ProjectMemberResponse,
  ProjectPermissionResponse,
  ProjectResponse,
  LockScope,
  DeletedProjectResponse,
  RegisterResponse,
  SubmitReviewRequest,
  TagResponse,
  TermsStatusResponse,
  ThreadCommentInput,
  ThreadResponse,
  CommentResponse,
  TimelineItemResponse,
  TreeResponse,
  UpdateWebhookInput,
  UserResponse,
  WebhookDeliveryResponse,
  EmailDeliveryListResponse,
  EmailDeliveryResponse,
  WebhookResponse,
  AdminMaintenanceResponse,
  MaintenanceStatusResponse,
  MaintenanceWindow,
  OrgMaintenanceResponse,
  ProjectMaintenanceResponse,
  SetMaintenanceInput,
  IssueLinksResponse,
  IssueListResponse,
  IssueSearchResponse,
  IssueTrackerInput,
  IssueTrackerJobListResponse,
  IssueTrackerJobResponse,
  IssueTrackerResponse,
  IssueTrackerTestResponse,
  ProjectIssueTrackerInput,
  ProjectIssueTrackerResponse,
} from './models'

function projectBase(org: string, project: string): string {
  return `/api/v1/orgs/${encodeURIComponent(org)}/projects/${encodeURIComponent(project)}`
}

export function getMe(): Promise<UserResponse> {
  return apiJson('/api/v1/me')
}

// getOnboardingCapabilities returns null when the server does not run in SaaS
// mode (the routes are not registered and answer 404), so the UI can hide the
// registration and social login entry points.
export async function getOnboardingCapabilities(): Promise<OnboardingCapabilities | null> {
  const res = await apiFetch('/api/v1/auth/capabilities')
  if (res.status === 404) return null
  if (!res.ok) throw await errorFromResponse(res)
  return (await res.json()) as OnboardingCapabilities
}

export function registerAccount(input: {
  name: string
  email: string
  accept_terms?: boolean
}): Promise<RegisterResponse> {
  return apiJson('/api/v1/auth/register', {
    method: 'POST',
    body: JSON.stringify(input),
  })
}

export function resendVerification(email: string): Promise<MessageResponse> {
  return apiJson('/api/v1/auth/register/resend', {
    method: 'POST',
    body: JSON.stringify({ email }),
  })
}

export function oauthStartURL(provider: string, redirect: string, acceptTerms = false): string {
  const url = `/api/v1/auth/oauth/${encodeURIComponent(provider)}/start?redirect=${encodeURIComponent(redirect)}`
  return acceptTerms ? `${url}&accept_terms=1` : url
}

// getTermsStatus returns null when the server does not ask for terms
// acceptance (free edition: the route answers 404).
export async function getTermsStatus(): Promise<TermsStatusResponse | null> {
  const res = await apiFetch('/api/v1/me/terms')
  if (res.status === 404) return null
  if (!res.ok) throw await errorFromResponse(res)
  return (await res.json()) as TermsStatusResponse
}

export function acceptTerms(version: string): Promise<TermsStatusResponse> {
  return apiJson('/api/v1/me/terms', {
    method: 'POST',
    body: JSON.stringify({ version }),
  })
}

// listIdentities returns null when the server has no social login support
// (404), so the profile card can hide itself.
export async function listIdentities(): Promise<IdentityResponse[] | null> {
  const res = await apiFetch('/api/v1/me/identities')
  if (res.status === 404) return null
  if (!res.ok) throw await errorFromResponse(res)
  return (await res.json()) as IdentityResponse[]
}

export function startIdentityLink(provider: string, redirect: string): Promise<{ url: string }> {
  return apiJson(`/api/v1/me/identities/${encodeURIComponent(provider)}/start?redirect=${encodeURIComponent(redirect)}`)
}

export function disconnectIdentity(id: string): Promise<MessageResponse> {
  return apiJson(`/api/v1/me/identities/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export function updateMyProfile(name: string, photoUrl: string, notifyEmail: boolean): Promise<UserResponse> {
  return apiJson('/api/v1/me', {
    method: 'PATCH',
    body: JSON.stringify({ name, photo_url: photoUrl, notify_email: notifyEmail }),
  })
}

// changeMyPassword revokes every session of the account; the server answers
// with a fresh one for this browser, which replaces the current session.
export function changeMyPassword(oldPassword: string, newPassword: string): Promise<TokenResponse> {
  return establishSession('/api/v1/me/password', { old_password: oldPassword, new_password: newPassword })
}

export function getMyMFA(): Promise<MFAStatusResponse> {
  return apiJson('/api/v1/me/mfa')
}

export function startMyTOTP(password: string): Promise<TOTPEnrollmentResponse> {
  return apiJson('/api/v1/me/mfa/totp', { method: 'POST', body: JSON.stringify({ password }) })
}

export function confirmMyTOTP(code: string): Promise<RecoveryCodesResponse> {
  return apiJson('/api/v1/me/mfa/totp/confirm', { method: 'POST', body: JSON.stringify({ code }) })
}

export function disableMyTOTP(code: string): Promise<MessageResponse> {
  return apiJson('/api/v1/me/mfa/totp', { method: 'DELETE', body: JSON.stringify({ code }) })
}

export function regenerateMyRecoveryCodes(code: string): Promise<RecoveryCodesResponse> {
  return apiJson('/api/v1/me/mfa/recovery-codes', { method: 'POST', body: JSON.stringify({ code }) })
}

export function listMySSHKeys(): Promise<SSHKeyResponse[]> {
  return apiJson('/api/v1/keys')
}

export function addMySSHKey(name: string, publicKey: string): Promise<SSHKeyResponse> {
  return apiJson('/api/v1/keys', {
    method: 'POST',
    body: JSON.stringify({ name, public_key: publicKey }),
  })
}

export function removeMySSHKey(id: string): Promise<MessageResponse> {
  return apiJson(`/api/v1/keys/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export function listOrgs(): Promise<OrgResponse[]> {
  return apiJson('/api/v1/orgs')
}

export function createOrg(name: string, slug: string): Promise<OrgResponse> {
  return apiJson('/api/v1/orgs', {
    method: 'POST',
    body: JSON.stringify({ name, slug }),
  })
}

export function listProjects(org: string): Promise<ProjectResponse[]> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/projects`)
}

export function getProject(org: string, project: string): Promise<ProjectResponse> {
  return apiJson(projectBase(org, project))
}

export function createProject(
  org: string,
  name: string,
  description: string,
  slug: string,
  storageServerID?: string,
): Promise<ProjectResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/projects`, {
    method: 'POST',
    body: JSON.stringify(
      storageServerID ? { name, description, slug, storage_server_id: storageServerID } : { name, description, slug },
    ),
  })
}

export function updateProject(org: string, project: string, name: string, description: string): Promise<ProjectResponse> {
  return apiJson(projectBase(org, project), {
    method: 'PATCH',
    body: JSON.stringify({ name, description }),
  })
}

export function updateProjectLockScope(org: string, project: string, lockScope: LockScope): Promise<ProjectResponse> {
  return apiJson(projectBase(org, project), {
    method: 'PATCH',
    body: JSON.stringify({ lock_scope: lockScope }),
  })
}

export function deleteProject(org: string, project: string): Promise<MessageResponse> {
  return apiJson(projectBase(org, project), { method: 'DELETE' })
}

export function listDeletedProjects(org: string): Promise<DeletedProjectResponse[]> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/deleted-projects`)
}

export function restoreProject(org: string, id: string): Promise<ProjectResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/deleted-projects/${encodeURIComponent(id)}/restore`, {
    method: 'POST',
  })
}

export function getTree(
  org: string,
  project: string,
  rev: string,
  path: string,
  options: { history?: boolean; recursive?: boolean } = {},
): Promise<TreeResponse> {
  const params = new URLSearchParams()
  if (rev) params.set('rev', rev)
  if (path) params.set('path', path)
  if (options.history) params.set('history', '1')
  if (options.recursive) params.set('recursive', '1')
  const query = params.toString()
  return apiJson(`${projectBase(org, project)}/tree${query ? `?${query}` : ''}`)
}

export async function fetchBlob(
  org: string,
  project: string,
  rev: string,
  path: string,
): Promise<BlobResponse> {
  const params = new URLSearchParams({ path })
  if (rev) params.set('rev', rev)
  const res = await apiFetch(`${projectBase(org, project)}/blob?${params.toString()}`)
  if (!res.ok) {
    throw await errorFromResponse(res)
  }
  const blob = await res.blob()
  const contentType = res.headers.get('Content-Type') ?? 'application/octet-stream'
  return {
    blob,
    contentType,
    size: blob.size,
    isBinary: !contentType.startsWith('text/') && !contentType.includes('json'),
  }
}

export function listBranches(
  org: string,
  project: string,
  options: { limit?: number; after?: Pick<BranchResponse, 'id' | 'updated_at'> } = {},
): Promise<BranchResponse[]> {
  const params = new URLSearchParams()
  if (options.limit) params.set('limit', String(options.limit))
  if (options.after) {
    params.set('last_id', options.after.id)
    params.set('last_updated_at', options.after.updated_at)
  }
  const query = params.toString()
  return apiJson(`${projectBase(org, project)}/branches${query ? `?${query}` : ''}`)
}

export function createBranch(org: string, project: string, name: string, from: string): Promise<BranchResponse> {
  return apiJson(`${projectBase(org, project)}/branches`, {
    method: 'POST',
    body: JSON.stringify({ name, from }),
  })
}

export function renameBranch(org: string, project: string, name: string, newName: string): Promise<BranchResponse> {
  return apiJson(`${projectBase(org, project)}/branches/${encodeURIComponent(name)}`, {
    method: 'PATCH',
    body: JSON.stringify({ name: newName }),
  })
}

export function deleteBranch(org: string, project: string, name: string): Promise<MessageResponse> {
  return apiJson(`${projectBase(org, project)}/branches/${encodeURIComponent(name)}`, { method: 'DELETE' })
}

export function setDefaultBranch(org: string, project: string, name: string): Promise<BranchResponse> {
  return apiJson(`${projectBase(org, project)}/branches/${encodeURIComponent(name)}/default`, {
    method: 'POST',
    body: JSON.stringify({}),
  })
}

export function setBranchProtection(
  org: string,
  project: string,
  name: string,
  protectedBranch: boolean,
  requiredApprovals?: number,
  dismissStaleApprovals?: boolean,
  requireStatusChecks?: boolean,
  requiredReviewers?: string[],
  requiredChecks?: string[],
): Promise<BranchResponse> {
  const body: {
    protected: boolean
    required_approvals?: number
    dismiss_stale_approvals?: boolean
    require_status_checks?: boolean
    required_reviewers?: string[]
    required_checks?: string[]
  } = { protected: protectedBranch }
  if (requiredApprovals !== undefined) body.required_approvals = requiredApprovals
  if (dismissStaleApprovals !== undefined) body.dismiss_stale_approvals = dismissStaleApprovals
  if (requireStatusChecks !== undefined) body.require_status_checks = requireStatusChecks
  if (requiredReviewers !== undefined) body.required_reviewers = requiredReviewers
  if (requiredChecks !== undefined) body.required_checks = requiredChecks
  return apiJson(`${projectBase(org, project)}/branches/${encodeURIComponent(name)}/protection`, {
    method: 'PUT',
    body: JSON.stringify(body),
  })
}

export function listTags(
  org: string,
  project: string,
  options: { limit?: number; after?: Pick<TagResponse, 'id' | 'created_at'> } = {},
): Promise<TagResponse[]> {
  const params = new URLSearchParams()
  if (options.limit) params.set('limit', String(options.limit))
  if (options.after) {
    params.set('last_id', options.after.id)
    params.set('last_created_at', options.after.created_at)
  }
  const query = params.toString()
  return apiJson(`${projectBase(org, project)}/tags${query ? `?${query}` : ''}`)
}

export function getTag(org: string, project: string, name: string): Promise<TagResponse> {
  return apiJson(`${projectBase(org, project)}/tags/${encodeURIComponent(name)}`)
}

export function createTag(org: string, project: string, name: string, from: string, message = ''): Promise<TagResponse> {
  return apiJson(`${projectBase(org, project)}/tags`, {
    method: 'POST',
    body: JSON.stringify({ name, from, message }),
  })
}

export function deleteTag(org: string, project: string, name: string): Promise<MessageResponse> {
  return apiJson(`${projectBase(org, project)}/tags/${encodeURIComponent(name)}`, { method: 'DELETE' })
}

export function listCommits(
  org: string,
  project: string,
  branch: string,
  path = '',
  options: { start?: string; limit?: number } = {},
): Promise<CommitResponse[]> {
  const params = new URLSearchParams()
  if (branch) params.set('branch', branch)
  if (path) params.set('path', path)
  if (options.start) params.set('start', options.start)
  if (options.limit) params.set('limit', String(options.limit))
  const query = params.toString()
  return apiJson(`${projectBase(org, project)}/commits${query ? `?${query}` : ''}`)
}

export function getCommitDiff(
  org: string,
  project: string,
  commit: string,
  base?: string,
): Promise<CommitDiffResponse> {
  const query = base ? `?base=${encodeURIComponent(base)}` : ''
  return apiJson(`${projectBase(org, project)}/commits/${encodeURIComponent(commit)}/diff${query}`)
}

export function listMergeRequests(
  org: string,
  project: string,
  params: {
    status?: string
    author?: string
    source?: string
    target?: string
    draft?: boolean
    search?: string
    assignee?: string
    after?: string
    limit?: number
  } = {},
): Promise<MergeRequestListResponse> {
  const query = new URLSearchParams()
  if (params.status) query.set('status', params.status)
  if (params.author) query.set('author', params.author)
  if (params.source) query.set('source', params.source)
  if (params.target) query.set('target', params.target)
  if (params.draft !== undefined) query.set('draft', String(params.draft))
  if (params.search) query.set('search', params.search)
  if (params.assignee) query.set('assignee', params.assignee)
  if (params.after) query.set('after', params.after)
  if (params.limit) query.set('limit', String(params.limit))
  const qs = query.toString()
  return apiJson(`${projectBase(org, project)}/merge-requests${qs ? `?${qs}` : ''}`)
}

export function createMergeRequest(
  org: string,
  project: string,
  title: string,
  description: string,
  sourceBranch: string,
  targetBranch: string,
  draft = false,
  participants: { reviewerIds?: string[]; assigneeIds?: string[] } = {},
): Promise<MergeRequestResponse> {
  const body: Record<string, unknown> = { title, description, source_branch: sourceBranch, target_branch: targetBranch, draft }
  if (participants.reviewerIds?.length) body.reviewer_ids = participants.reviewerIds
  if (participants.assigneeIds?.length) body.assignee_ids = participants.assigneeIds
  return apiJson(`${projectBase(org, project)}/merge-requests`, {
    method: 'POST',
    body: JSON.stringify(body),
  })
}

export function getMergeRequest(org: string, project: string, id: string): Promise<MergeRequestResponse> {
  return apiJson(`${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}`)
}

export function setMergeRequestAssignees(
  org: string,
  project: string,
  id: string,
  userIds: string[],
): Promise<MergeRequestResponse> {
  return apiJson(`${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}/assignees`, {
    method: 'POST',
    body: JSON.stringify({ user_ids: userIds }),
  })
}

export function updateMergeRequest(
  org: string,
  project: string,
  id: string,
  title: string,
  description: string,
  draft?: boolean,
): Promise<MergeRequestResponse> {
  const body: { title: string; description: string; draft?: boolean } = { title, description }
  if (draft !== undefined) body.draft = draft
  return apiJson(`${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(body),
  })
}

export function mergeMergeRequest(
  org: string,
  project: string,
  id: string,
  strategy = '',
  deleteSource = false,
): Promise<MergeRequestResponse> {
  return apiJson(`${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}/merge`, {
    method: 'POST',
    body: JSON.stringify({ strategy, delete_source: deleteSource }),
  })
}

export function closeMergeRequest(org: string, project: string, id: string): Promise<MergeRequestResponse> {
  return apiJson(`${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}/close`, {
    method: 'POST',
    body: JSON.stringify({}),
  })
}

export function reopenMergeRequest(org: string, project: string, id: string): Promise<MergeRequestResponse> {
  return apiJson(`${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}/reopen`, {
    method: 'POST',
    body: JSON.stringify({}),
  })
}

export function getMergeRequestDiff(org: string, project: string, id: string): Promise<MergeRequestDiffResponse> {
  return apiJson(`${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}/diff`)
}

export function listMergeRequestChecks(
  org: string,
  project: string,
  id: string,
): Promise<MergeRequestCheckResponse[]> {
  return apiJson(`${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}/checks`)
}

function mergeRequestBase(org: string, project: string, id: string): string {
  return `${projectBase(org, project)}/merge-requests/${encodeURIComponent(id)}`
}

export function listMergeRequestCommits(org: string, project: string, id: string): Promise<CommitResponse[]> {
  return apiJson(`${mergeRequestBase(org, project, id)}/commits`)
}

export function listMergeRequestReviews(org: string, project: string, id: string): Promise<ReviewResponse[]> {
  return apiJson(`${mergeRequestBase(org, project, id)}/reviews`)
}

export function getMergeRequestReviewState(org: string, project: string, id: string): Promise<ReviewStateResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/review-state`)
}

export function submitMergeRequestReview(
  org: string,
  project: string,
  id: string,
  payload: SubmitReviewRequest,
): Promise<ReviewResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/reviews`, {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export function withdrawMergeRequestReview(
  org: string,
  project: string,
  id: string,
  reviewId: string,
): Promise<MessageResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/reviews/${encodeURIComponent(reviewId)}`, { method: 'DELETE' })
}

export function dismissMergeRequestReview(
  org: string,
  project: string,
  id: string,
  reviewId: string,
): Promise<ReviewResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/reviews/${encodeURIComponent(reviewId)}/dismiss`, {
    method: 'POST',
    body: '{}',
  })
}

export function listMergeRequestThreads(
  org: string,
  project: string,
  id: string,
  resolved?: boolean,
): Promise<ThreadResponse[]> {
  const query = resolved === undefined ? '' : `?resolved=${resolved ? 'true' : 'false'}`
  return apiJson(`${mergeRequestBase(org, project, id)}/threads${query}`)
}

export function addMergeRequestComment(
  org: string,
  project: string,
  id: string,
  input: ThreadCommentInput,
): Promise<ThreadResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/threads`, {
    method: 'POST',
    body: JSON.stringify(input),
  })
}

export function replyMergeRequestThread(
  org: string,
  project: string,
  id: string,
  threadId: string,
  body: string,
): Promise<CommentResponse> {
  return apiJson(
    `${mergeRequestBase(org, project, id)}/threads/${encodeURIComponent(threadId)}/comments`,
    { method: 'POST', body: JSON.stringify({ body }) },
  )
}

export function updateMergeRequestComment(
  org: string,
  project: string,
  id: string,
  threadId: string,
  commentId: string,
  body: string,
): Promise<CommentResponse> {
  return apiJson(
    `${mergeRequestBase(org, project, id)}/threads/${encodeURIComponent(threadId)}/comments/${encodeURIComponent(commentId)}`,
    { method: 'PATCH', body: JSON.stringify({ body }) },
  )
}

export function deleteMergeRequestComment(
  org: string,
  project: string,
  id: string,
  threadId: string,
  commentId: string,
): Promise<MessageResponse> {
  return apiJson(
    `${mergeRequestBase(org, project, id)}/threads/${encodeURIComponent(threadId)}/comments/${encodeURIComponent(commentId)}`,
    { method: 'DELETE' },
  )
}

export function resolveMergeRequestThread(
  org: string,
  project: string,
  id: string,
  threadId: string,
  resolved: boolean,
): Promise<ThreadResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/threads/${encodeURIComponent(threadId)}/resolve`, {
    method: 'POST',
    body: JSON.stringify({ resolved }),
  })
}

export function deleteMergeRequestThread(
  org: string,
  project: string,
  id: string,
  threadId: string,
): Promise<MessageResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/threads/${encodeURIComponent(threadId)}`, {
    method: 'DELETE',
  })
}

export function listMergeRequestReviewRequests(
  org: string,
  project: string,
  id: string,
): Promise<ReviewRequestResponse[]> {
  return apiJson(`${mergeRequestBase(org, project, id)}/review-requests`)
}

export function requestMergeRequestReview(
  org: string,
  project: string,
  id: string,
  userId: string,
): Promise<ReviewRequestResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/review-requests`, {
    method: 'POST',
    body: JSON.stringify({ user_id: userId }),
  })
}

export function removeMergeRequestReviewRequest(
  org: string,
  project: string,
  id: string,
  userId: string,
): Promise<MessageResponse> {
  return apiJson(`${mergeRequestBase(org, project, id)}/review-requests`, {
    method: 'DELETE',
    body: JSON.stringify({ user_id: userId }),
  })
}

export function getMergeRequestTimeline(
  org: string,
  project: string,
  id: string,
): Promise<TimelineItemResponse[]> {
  return apiJson(`${mergeRequestBase(org, project, id)}/timeline`)
}

export function listFileLocks(org: string, project: string): Promise<FileLockResponse[]> {
  return apiJson(`${projectBase(org, project)}/locks`)
}

export function lockFile(
  org: string,
  project: string,
  path: string,
  branch: string,
  ttlSeconds?: number,
): Promise<FileLockResponse> {
  return apiJson(`${projectBase(org, project)}/locks`, {
    method: 'POST',
    body: JSON.stringify(ttlSeconds === undefined ? { path, branch } : { path, branch, ttl_seconds: ttlSeconds }),
  })
}

export function unlockFile(org: string, project: string, path: string, branch: string): Promise<unknown> {
  return apiJson(`${projectBase(org, project)}/locks/release`, {
    method: 'POST',
    body: JSON.stringify({ path, branch }),
  })
}

export function requestLockRelease(
  org: string,
  project: string,
  lockId: string,
  message: string,
): Promise<FileLockRequestResponse> {
  return apiJson(`${projectBase(org, project)}/locks/${encodeURIComponent(lockId)}/requests`, {
    method: 'POST',
    body: JSON.stringify({ message }),
  })
}

export function getMyProjectPermissions(org: string, project: string): Promise<ProjectPermissionResponse> {
  return apiJson(`${projectBase(org, project)}/permissions/me`)
}

export function listProjectMembers(
  org: string,
  project: string,
  query = '',
  limit?: number,
): Promise<ProjectMemberResponse[]> {
  const params = new URLSearchParams()
  if (query) params.set('q', query)
  if (limit) params.set('limit', String(limit))
  const suffix = params.toString()
  return apiJson(`${projectBase(org, project)}/members${suffix ? `?${suffix}` : ''}`)
}

export function listProjectRules(org: string, project: string): Promise<PBACRuleResponse[]> {
  return apiJson(`${projectBase(org, project)}/permissions/rules`)
}

export function createProjectRule(
  org: string,
  project: string,
  userID: string,
  groupID: string,
  pathPrefix: string,
  permission: number,
): Promise<PBACRuleResponse> {
  return apiJson(`${projectBase(org, project)}/permissions/rules`, {
    method: 'POST',
    body: JSON.stringify({ user_id: userID, group_id: groupID, path_prefix: pathPrefix, permission }),
  })
}

export function deleteProjectRule(org: string, project: string, id: number): Promise<MessageResponse> {
  return apiJson(`${projectBase(org, project)}/permissions/rules/${id}`, { method: 'DELETE' })
}

export function listProjectDefaults(org: string, project: string): Promise<PermissionEntry[]> {
  return apiJson(`${projectBase(org, project)}/permissions/defaults`)
}

export function setProjectDefault(
  org: string,
  project: string,
  pathPrefix: string,
  permission: number,
): Promise<PermissionEntry> {
  return apiJson(`${projectBase(org, project)}/permissions/defaults`, {
    method: 'PUT',
    body: JSON.stringify({ path_prefix: pathPrefix, permission }),
  })
}

export function deleteProjectDefault(org: string, project: string, pathPrefix: string): Promise<MessageResponse> {
  const params = new URLSearchParams({ path: pathPrefix })
  return apiJson(`${projectBase(org, project)}/permissions/defaults?${params.toString()}`, { method: 'DELETE' })
}

export function listOrgMembers(org: string): Promise<OrgMemberResponse[]> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/members`)
}

export function addOrgMember(
  org: string,
  identifier: string,
  role: string,
): Promise<OrgMemberResponse> {
  const body = identifier.includes('@') ? { email: identifier, role } : { user_id: identifier, role }
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/members`, {
    method: 'POST',
    body: JSON.stringify(body),
  })
}

export function updateOrgMember(org: string, userID: string, role: string): Promise<OrgMemberResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/members/${encodeURIComponent(userID)}`, {
    method: 'PATCH',
    body: JSON.stringify({ role }),
  })
}

export function removeOrgMember(org: string, userID: string): Promise<MessageResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/members/${encodeURIComponent(userID)}`, {
    method: 'DELETE',
  })
}

export function listGroups(org: string): Promise<GroupResponse[]> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/groups`)
}

export function createGroup(org: string, name: string, description: string): Promise<GroupResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/groups`, {
    method: 'POST',
    body: JSON.stringify({ name, description }),
  })
}

export function getGroup(org: string, id: string): Promise<GroupResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/groups/${encodeURIComponent(id)}`)
}

export function addGroupMember(org: string, groupID: string, userID: string): Promise<MessageResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/groups/${encodeURIComponent(groupID)}/members`, {
    method: 'POST',
    body: JSON.stringify({ user_id: userID }),
  })
}

export function removeGroupMember(org: string, groupID: string, userID: string): Promise<MessageResponse> {
  return apiJson(
    `/api/v1/orgs/${encodeURIComponent(org)}/groups/${encodeURIComponent(groupID)}/members/${encodeURIComponent(userID)}`,
    { method: 'DELETE' },
  )
}

export function listUsers(): Promise<UserResponse[]> {
  return apiJson('/api/v1/users')
}

export function createUser(name: string, email: string, password: string): Promise<UserResponse> {
  return apiJson('/api/v1/users', { method: 'POST', body: JSON.stringify({ name, email, password }) })
}

export function updateUserEmail(userID: string, email: string): Promise<UserResponse> {
  return apiJson(`/api/v1/users/${encodeURIComponent(userID)}`, {
    method: 'PATCH',
    body: JSON.stringify({ email }),
  })
}

export function deactivateUser(userID: string): Promise<MessageResponse> {
  return apiJson(`/api/v1/users/${encodeURIComponent(userID)}`, { method: 'DELETE' })
}

export function resetUserMFA(userID: string): Promise<MessageResponse> {
  return apiJson(`/api/v1/users/${encodeURIComponent(userID)}/mfa`, { method: 'DELETE' })
}

export function resetUserPassword(userID: string, password: string): Promise<MessageResponse> {
  return apiJson(`/api/v1/users/${encodeURIComponent(userID)}/password`, {
    method: 'POST',
    body: JSON.stringify({ password }),
  })
}

export function updateUserFlags(
  userID: string,
  isAdmin: boolean,
  isSuperAdmin: boolean,
): Promise<UserResponse> {
  return apiJson(`/api/v1/users/${encodeURIComponent(userID)}/admin`, {
    method: 'PATCH',
    body: JSON.stringify({ is_admin: isAdmin, is_super_admin: isSuperAdmin }),
  })
}

export function listServiceTokens(org: string, project: string): Promise<ServiceTokenResponse[]> {
  return apiJson(`${projectBase(org, project)}/service-tokens`)
}

export function createServiceToken(
  org: string,
  project: string,
  input: CreateServiceTokenInput,
): Promise<ServiceTokenResponse> {
  return apiJson(`${projectBase(org, project)}/service-tokens`, {
    method: 'POST',
    body: JSON.stringify(input),
  })
}

export function revokeServiceToken(org: string, project: string, id: string): Promise<ServiceTokenResponse> {
  return apiJson(`${projectBase(org, project)}/service-tokens/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

function orgServiceTokens(org: string): string {
  return `/api/v1/orgs/${encodeURIComponent(org)}/service-tokens`
}

export function listOrgServiceTokens(org: string): Promise<ServiceTokenResponse[]> {
  return apiJson(orgServiceTokens(org))
}

export function createOrgServiceToken(org: string, input: CreateServiceTokenInput): Promise<ServiceTokenResponse> {
  return apiJson(orgServiceTokens(org), { method: 'POST', body: JSON.stringify(input) })
}

export function revokeOrgServiceToken(org: string, id: string): Promise<ServiceTokenResponse> {
  return apiJson(`${orgServiceTokens(org)}/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export function getCommitContains(
  org: string,
  project: string,
  commit: string,
  ref: string,
): Promise<CommitContainsResponse> {
  const params = new URLSearchParams({ ref })
  return apiJson(`${projectBase(org, project)}/commits/${encodeURIComponent(commit)}/contains?${params.toString()}`)
}

function webhookBase(org: string, project: string, id: string): string {
  return `${projectBase(org, project)}/webhooks/${encodeURIComponent(id)}`
}

export function listWebhooks(org: string, project: string): Promise<WebhookResponse[]> {
  return apiJson(`${projectBase(org, project)}/webhooks`)
}

export function createWebhook(
  org: string,
  project: string,
  input: CreateWebhookInput,
): Promise<WebhookResponse> {
  return apiJson(`${projectBase(org, project)}/webhooks`, {
    method: 'POST',
    body: JSON.stringify(input),
  })
}

export function updateWebhook(
  org: string,
  project: string,
  id: string,
  input: UpdateWebhookInput,
): Promise<WebhookResponse> {
  return apiJson(webhookBase(org, project, id), {
    method: 'PATCH',
    body: JSON.stringify(input),
  })
}

export function deleteWebhook(org: string, project: string, id: string): Promise<MessageResponse> {
  return apiJson(webhookBase(org, project, id), { method: 'DELETE' })
}

export function rotateWebhookSecret(org: string, project: string, id: string): Promise<WebhookResponse> {
  return apiJson(`${webhookBase(org, project, id)}/rotate-secret`, {
    method: 'POST',
    body: JSON.stringify({}),
  })
}

export function testWebhook(org: string, project: string, id: string): Promise<WebhookDeliveryResponse> {
  return apiJson(`${webhookBase(org, project, id)}/test`, {
    method: 'POST',
    body: JSON.stringify({}),
  })
}

export function listWebhookDeliveries(
  org: string,
  project: string,
  id: string,
  limit = 50,
  offset = 0,
): Promise<WebhookDeliveryResponse[]> {
  const params = new URLSearchParams({ limit: String(limit), offset: String(offset) })
  return apiJson(`${webhookBase(org, project, id)}/deliveries?${params.toString()}`)
}

export function redeliverWebhookDelivery(
  org: string,
  project: string,
  id: string,
  deliveryID: string,
): Promise<WebhookDeliveryResponse> {
  return apiJson(
    `${webhookBase(org, project, id)}/deliveries/${encodeURIComponent(deliveryID)}/redeliver`,
    { method: 'POST', body: JSON.stringify({}) },
  )
}

export function listEmailDeliveries(
  org: string,
  project: string,
  state = '',
  after = '',
  limit = 50,
): Promise<EmailDeliveryListResponse> {
  const params = new URLSearchParams({ limit: String(limit) })
  if (state) params.set('state', state)
  if (after) params.set('after', after)
  return apiJson(`${projectBase(org, project)}/emails/deliveries?${params.toString()}`)
}

export function redeliverEmailDelivery(
  org: string,
  project: string,
  id: string,
): Promise<EmailDeliveryResponse> {
  return apiJson(
    `${projectBase(org, project)}/emails/deliveries/${encodeURIComponent(id)}/redeliver`,
    { method: 'POST', body: JSON.stringify({}) },
  )
}

// getOrgStorage returns null when the server runs without the storage ledger
// (the routes are not registered and answer 404), so the UI can hide itself.
export async function getOrgStorage(org: string): Promise<OrgStorageResponse | null> {
  const res = await apiFetch(`/api/v1/orgs/${encodeURIComponent(org)}/storage`)
  if (res.status === 404) return null
  if (!res.ok) throw await errorFromResponse(res)
  return (await res.json()) as OrgStorageResponse
}

// getMyBilling returns null when the server runs without the storage ledger
// (the routes are not registered and answer 404), so the UI can hide itself.
export async function getMyBilling(): Promise<OwnerStorageResponse | null> {
  const res = await apiFetch('/api/v1/billing/me')
  if (res.status === 404) return null
  if (!res.ok) throw await errorFromResponse(res)
  return (await res.json()) as OwnerStorageResponse
}

export function createCheckout(request: BillingCheckoutRequest): Promise<{ transaction_id: string }> {
  return apiJson('/api/v1/billing/checkout', { method: 'POST', body: JSON.stringify(request) })
}

export function updateSubscription(items: BillingItemsRequest): Promise<BillingSummary> {
  return apiJson('/api/v1/billing/subscription', { method: 'PATCH', body: JSON.stringify(items) })
}

export function openBillingPortal(): Promise<{ url: string }> {
  return apiJson('/api/v1/billing/portal', { method: 'POST', body: JSON.stringify({}) })
}

export function setOwnerQuota(userId: string, quotaBytes: number | null): Promise<OwnerStorageResponse> {
  return apiJson(`/api/v1/admin/billing/owners/${encodeURIComponent(userId)}/quota`, {
    method: 'PUT',
    body: JSON.stringify({ quota_bytes: quotaBytes }),
  })
}

export function clearOwnerQuota(userId: string): Promise<OwnerStorageResponse> {
  return apiJson(`/api/v1/admin/billing/owners/${encodeURIComponent(userId)}/quota`, { method: 'DELETE' })
}

export function setOrgBillingOwner(org: string, userId: string): Promise<OrgStorageResponse> {
  return apiJson(`/api/v1/admin/orgs/${encodeURIComponent(org)}/billing-owner`, {
    method: 'PUT',
    body: JSON.stringify({ user_id: userId }),
  })
}

export function recountOrgStorage(org: string): Promise<OrgStorageResponse> {
  return apiJson(`/api/v1/admin/orgs/${encodeURIComponent(org)}/storage/recount`, {
    method: 'POST',
    body: JSON.stringify({}),
  })
}

// Storage servers (bring-your-own S3). The routes exist only while
// capabilities.byo_storage is set.
function storageServerPath(id: string): string {
  return `/api/v1/me/storage-servers/${encodeURIComponent(id)}`
}

export async function listStorageServers(): Promise<StorageServerResponse[]> {
  const body = await apiJson<{ servers: StorageServerResponse[] }>('/api/v1/me/storage-servers')
  return body.servers
}

export function getStorageServer(id: string): Promise<StorageServerResponse> {
  return apiJson(storageServerPath(id))
}

export function createStorageServer(input: CreateStorageServerInput): Promise<StorageServerResponse> {
  return apiJson('/api/v1/me/storage-servers', { method: 'POST', body: JSON.stringify(input) })
}

export function updateStorageServer(id: string, input: UpdateStorageServerInput): Promise<StorageServerResponse> {
  return apiJson(storageServerPath(id), { method: 'PATCH', body: JSON.stringify(input) })
}

export function deleteStorageServer(id: string): Promise<void> {
  return apiJson(storageServerPath(id), { method: 'DELETE' })
}

export function testStorageServer(id: string): Promise<StorageServerTestResponse> {
  return apiJson(`${storageServerPath(id)}/test`, { method: 'POST', body: JSON.stringify({}) })
}

export function getOrgStorageServer(org: string): Promise<OrgStorageServerResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/storage-server`)
}

export function setOrgStorageServer(org: string, storageServerID: string): Promise<OrgStorageServerResponse> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/storage-server`, {
    method: 'PUT',
    body: JSON.stringify({ storage_server_id: storageServerID }),
  })
}

export function clearOrgStorageServer(org: string): Promise<void> {
  return apiJson(`/api/v1/orgs/${encodeURIComponent(org)}/storage-server`, { method: 'DELETE' })
}

export function getProjectStorage(org: string, project: string): Promise<ProjectStorageLocationResponse> {
  return apiJson(`${projectBase(org, project)}/storage`)
}

export function listAuditEntries(filters: AuditListFilters = {}): Promise<AuditListResponse> {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(filters)) {
    if (value !== undefined && value !== '') params.set(key, String(value))
  }
  const query = params.toString()
  return apiJson(`/api/v1/admin/audit${query ? `?${query}` : ''}`)
}

export async function getMaintenance(): Promise<MaintenanceStatusResponse> {
  const res = await fetch('/api/maintenance', { credentials: 'same-origin' })
  if (!res.ok) throw await errorFromResponse(res)
  return (await res.json()) as MaintenanceStatusResponse
}

function orgMaintenancePath(org: string): string {
  return `/api/v1/orgs/${encodeURIComponent(org)}/maintenance`
}

export function getAdminMaintenance(): Promise<AdminMaintenanceResponse> {
  return apiJson('/api/v1/admin/maintenance')
}

export function setServerMaintenance(input: SetMaintenanceInput): Promise<MaintenanceWindow> {
  return apiJson('/api/v1/admin/maintenance', { method: 'PUT', body: JSON.stringify(input) })
}

export function endServerMaintenance(): Promise<void> {
  return apiJson('/api/v1/admin/maintenance', { method: 'DELETE' })
}

export function getOrgMaintenance(org: string): Promise<OrgMaintenanceResponse> {
  return apiJson(orgMaintenancePath(org))
}

export function setOrgMaintenance(org: string, input: SetMaintenanceInput): Promise<MaintenanceWindow> {
  return apiJson(orgMaintenancePath(org), { method: 'PUT', body: JSON.stringify(input) })
}

export function endOrgMaintenance(org: string): Promise<void> {
  return apiJson(orgMaintenancePath(org), { method: 'DELETE' })
}

export function getProjectMaintenance(org: string, project: string): Promise<ProjectMaintenanceResponse> {
  return apiJson(`${projectBase(org, project)}/maintenance`)
}

export function setProjectMaintenance(org: string, project: string, input: SetMaintenanceInput): Promise<MaintenanceWindow> {
  return apiJson(`${projectBase(org, project)}/maintenance`, { method: 'PUT', body: JSON.stringify(input) })
}

export function endProjectMaintenance(org: string, project: string): Promise<void> {
  return apiJson(`${projectBase(org, project)}/maintenance`, { method: 'DELETE' })
}

function issueTrackerPath(org: string): string {
  return `/api/v1/orgs/${encodeURIComponent(org)}/issue-tracker`
}

export function getIssueTracker(org: string): Promise<IssueTrackerResponse> {
  return apiJson(issueTrackerPath(org))
}

// putIssueTracker creates or replaces the org's connection; an omitted token
// keeps the stored one. A failed probe is a 400 whose body names the check.
export function putIssueTracker(org: string, input: IssueTrackerInput): Promise<IssueTrackerResponse> {
  return apiJson(issueTrackerPath(org), { method: 'PUT', body: JSON.stringify(input) })
}

export function deleteIssueTracker(org: string): Promise<void> {
  return apiJson(issueTrackerPath(org), { method: 'DELETE' })
}

export function testIssueTracker(org: string): Promise<IssueTrackerTestResponse> {
  return apiJson(`${issueTrackerPath(org)}/test`, { method: 'POST', body: JSON.stringify({}) })
}

export function getProjectIssueTracker(org: string, project: string): Promise<ProjectIssueTrackerResponse> {
  return apiJson(`${projectBase(org, project)}/issue-tracker`)
}

export function putProjectIssueTracker(
  org: string,
  project: string,
  input: ProjectIssueTrackerInput,
): Promise<ProjectIssueTrackerResponse> {
  return apiJson(`${projectBase(org, project)}/issue-tracker`, { method: 'PUT', body: JSON.stringify(input) })
}

export function deleteProjectIssueTracker(org: string, project: string): Promise<void> {
  return apiJson(`${projectBase(org, project)}/issue-tracker`, { method: 'DELETE' })
}

export function listIssueTrackerJobs(
  org: string,
  project: string,
  state = '',
  after = '',
  limit = 50,
): Promise<IssueTrackerJobListResponse> {
  const params = new URLSearchParams({ limit: String(limit) })
  if (state) params.set('state', state)
  if (after) params.set('after', after)
  return apiJson(`${projectBase(org, project)}/issue-tracker/jobs?${params.toString()}`)
}

// retryIssueTrackerJob queues a delivered or failed job again.
export function retryIssueTrackerJob(org: string, project: string, id: string): Promise<IssueTrackerJobResponse> {
  return apiJson(`${projectBase(org, project)}/issue-tracker/jobs/${encodeURIComponent(id)}/retry`, {
    method: 'POST',
    body: JSON.stringify({}),
  })
}

// resolveIssues looks up title and status of up to 50 issue keys; keys
// outside the project's configured keys are left out.
export function resolveIssues(org: string, project: string, keys: string[]): Promise<IssueListResponse> {
  return apiJson(`${projectBase(org, project)}/issues?${new URLSearchParams({ keys: keys.join(',') })}`)
}

export function searchIssues(org: string, project: string, q: string, limit?: number): Promise<IssueSearchResponse> {
  const params = new URLSearchParams({ q })
  if (limit) params.set('limit', String(limit))
  return apiJson(`${projectBase(org, project)}/issues/search?${params}`)
}

export function listIssueLinks(org: string, project: string, key: string, after?: string): Promise<IssueLinksResponse> {
  const query = after ? `?${new URLSearchParams({ after })}` : ''
  return apiJson(`${projectBase(org, project)}/issues/${encodeURIComponent(key)}/links${query}`)
}
