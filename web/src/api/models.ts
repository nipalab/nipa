export interface LoginRequest {
  email: string
  password: string
}

export interface TokenResponse {
  access_token: string
  token_type: string
  expires_in: number
}

export interface MFAChallengeResponse {
  mfa_required: true
  mfa_challenge: string
  expires_in: number
}

export interface MFAStatusResponse {
  available: boolean
  totp: { enabled: boolean; confirmed_at?: string }
  recovery_codes_left: number
}

export interface TOTPEnrollmentResponse {
  secret: string
  uri: string
}

export interface RecoveryCodesResponse {
  recovery_codes: string[]
}

export interface UserResponse {
  id: string
  name: string
  email: string
  photo_url: string
  is_admin: boolean
  is_super_admin: boolean
  notify_email: boolean
  deleted: boolean
}

export interface BillingIntervalPrices {
  monthly: string
  yearly: string
}

export interface BillingCapabilities {
  provider: string
  environment: 'sandbox' | 'production'
  client_token: string
  prices: {
    seat: BillingIntervalPrices
    storage: BillingIntervalPrices
    own_storage?: BillingIntervalPrices | null
  }
  free_seats?: number
  free_quota_bytes?: number
  seat_included_bytes?: number
  storage_pack_bytes?: number
}

export interface OnboardingCapabilities {
  registration: boolean
  invite_only?: boolean
  providers: string[]
  billing?: BillingCapabilities
  byo_storage?: boolean
  terms?: { version: string }
}

export interface TermsStatusResponse {
  version: string
  accepted_version?: string
  accepted_at?: string
  required: boolean
}

export interface RegisterResponse {
  status: string
  email: string
}

export interface IdentityResponse {
  id: string
  provider: string
  email: string
  created_at: string
}

export interface SSHKeyResponse {
  id: string
  name: string
  key_type: string
  fingerprint: string
  comment?: string
  created_at: string
}

export interface OrgResponse {
  id: string
  slug: string
  name: string
  role: string
}

export interface OrgMemberResponse {
  user_id: string
  name: string
  email: string
  photo_url: string
  is_admin: boolean
  is_super_admin: boolean
  role: string
  joined_at?: string
}

export interface ProjectResponse {
  id: string
  org_id: string
  slug: string
  name: string
  description: string
  // 'global' (default): locks are project-wide on every branch. 'branch': legacy.
  lock_scope?: LockScope
}

export type LockScope = 'global' | 'branch'

// A deleted project an org owner can still restore. purge_after is when the
// server removes it for good; absent when deleted projects are kept.
export interface DeletedProjectResponse {
  id: string
  org_id: string
  slug: string
  name: string
  deleted_at: string
  purge_after?: string
}

// ExternalResponse is one external declared in the root .nipaexternals
// (docs/EXTERNALS.md 4.9.2). project/rev/target_path are set only when the URL
// names a project of this server the caller can read; sub_path only on
// TreeResponse.external (the listed path below the external's mount).
export interface ExternalResponse {
  path: string
  url: string
  commit?: string
  tag?: string
  branch?: string
  float?: boolean
  root?: string
  optional?: boolean
  project?: string
  rev?: string
  target_path?: string
  sub_path?: string
  // pin_not_found: the commit pin is not a commit of project; nothing to link.
  pin_not_found?: boolean
}

export interface TreeEntryResponse {
  name: string
  path: string
  // 'external' for an external the parent tracks nothing at (kind is then
  // 'external' too); a tracked entry at an external path keeps its type and
  // carries kind/external.
  type: 'tree' | 'file' | 'external'
  mode?: number
  size_bytes?: number
  is_binary?: boolean
  hash?: string
  last_commit?: CommitResponse
  kind?: 'external'
  external?: ExternalResponse
}

export interface TreeResponse {
  path: string
  entries: TreeEntryResponse[]
  latest_commit?: CommitResponse
  external?: ExternalResponse
}

// ExternalChangeResponse is one external a diff adds (old ''), removes (new
// '') or re-pins; old/new are commit pins or tag=<name>, branch=<name>, head.
// commits lists the target's commits from new back to old (newest first, at
// most 50) only when the caller can read the target and new descends from old.
export interface ExternalChangeResponse {
  path: string
  url: string
  old: string
  new: string
  project?: string
  // old_commit/new_commit: the pins as commit ids of project (hex pins
  // resolved; old_commit absent when the external was re-pointed); links use
  // these, never the raw pins.
  old_commit?: string
  new_commit?: string
  commits?: CommitResponse[]
  commits_truncated?: boolean
}

export interface BlobResponse {
  blob: Blob
  contentType: string
  size: number
  isBinary: boolean
}

export interface BranchResponse {
  id: string
  name: string
  is_default: boolean
  is_protected: boolean
  required_approvals: number
  dismiss_stale_approvals: boolean
  require_status_checks: boolean
  required_reviewers?: ReviewActorResponse[]
  required_checks?: string[]
  commit_id?: string
  updated_at: string
  issue_keys?: IssueKeyRef[]
}

export interface TagResponse {
  id: string
  name: string
  commit_id: string
  message?: string
  user_id: string
  created_at: string
}

export interface CommitResponse {
  id: string
  parent_1_id?: string
  parent_2_id?: string
  message: string
  author_name?: string
  author_email?: string
  created_at: string
  origin?: string
  issue_keys?: IssueKeyRef[]
}

export type DiffLineKind = 'context' | 'add' | 'remove'

export interface DiffLineResponse {
  kind: DiffLineKind
  old_line?: number
  new_line?: number
  text: string
  no_newline?: boolean
}

export interface DiffHunkResponse {
  old_start: number
  old_lines: number
  new_start: number
  new_lines: number
  lines: DiffLineResponse[]
}

export interface DiffFileResponse {
  path: string
  old_path?: string
  status: string
  binary: boolean
  additions: number
  deletions: number
  patch?: string[]
  hunks?: DiffHunkResponse[]
  // too_large: the file is too big to diff, so patch and hunks are left out.
  too_large?: boolean
  // counts_approximate: additions/deletions are an upper-bound estimate.
  counts_approximate?: boolean
}

export interface CommitDiffResponse {
  commit_id: string
  base_id?: string
  files: DiffFileResponse[]
  externals_changed?: ExternalChangeResponse[]
}

export interface MergeabilityResponse {
  status: string
  source_commit_id?: string
  target_commit_id?: string
  merge_base_commit_id?: string
  blocked_by?: string
}

export interface MergeRequestResponse {
  id: string
  number: number
  project_id: string
  source_branch: string
  target_branch: string
  title: string
  description: string
  status: string
  draft: boolean
  merge_commit_id?: string
  merge_base_commit_id?: string
  created_by: string
  created_at: string
  updated_at: string
  assignees?: ReviewActorResponse[]
  mergeability?: MergeabilityResponse
  review?: ReviewStateResponse
  issue_keys?: IssueKeyRef[]
}

export interface MergeRequestListResponse {
  merge_requests: MergeRequestResponse[]
  next_cursor?: string
}

export interface MergeRequestCheckResponse {
  id: string
  name: string
  state: string
  details_url?: string
  reporter: ReviewActorResponse
  created_at: string
  updated_at: string
}

export interface MergeRequestDiffResponse {
  base_id?: string
  files: DiffFileResponse[]
  externals_changed?: ExternalChangeResponse[]
}

export type ReviewState = 'commented' | 'approved' | 'changes_requested'

export interface ReviewActorResponse {
  user_id: string
  name: string
  photo_url?: string
}

export interface ReviewStateResponse {
  head_commit_id?: string
  approvals: number
  changes_requested: number
  dismissed_approvals: number
  outstanding_reviewers: string[]
}

export interface ReviewResponse {
  id: string
  merge_request_id: number
  reviewer: ReviewActorResponse
  state: ReviewState
  body: string
  head_commit_id: string
  stale: boolean
  dismissed_at?: string
  dismissed_by?: ReviewActorResponse
  dismissed_reason?: string
  created_at: string
  updated_at: string
}

export interface ThreadCommentInput {
  file_path: string
  old_line?: number
  new_line?: number
  body: string
}

export interface SubmitReviewRequest {
  state: ReviewState
  body: string
  comments: ThreadCommentInput[]
}

export interface CommentResponse {
  id: string
  thread_id: string
  user: ReviewActorResponse
  body: string
  system: boolean
  created_at: string
  updated_at: string
}

export interface ThreadResponse {
  id: string
  merge_request_id: number
  review_id?: string
  file_path?: string
  old_line?: number
  new_line?: number
  side: string
  outdated: boolean
  resolved: boolean
  resolved_by?: ReviewActorResponse
  resolved_at?: string
  created_by: ReviewActorResponse
  created_at: string
  updated_at: string
  comments: CommentResponse[]
}

export interface ReviewRequestResponse {
  id: string
  merge_request_id: number
  reviewer: ReviewActorResponse
  requested_by: ReviewActorResponse
  created_at: string
}

export interface TimelineItemResponse {
  id: string
  kind: string
  actor: ReviewActorResponse
  subject?: ReviewActorResponse
  body?: string
  commit_id?: string
  commit_hash?: string
  created_at: string
}

export interface FileLockResponse {
  id: string
  path: string
  branch?: string
  global: boolean
  held_by: string
  held_by_name: string
  merge_request_number?: number
  acquired_at: string
  expires_at?: string
  requests?: FileLockRequestResponse[]
}

export interface FileLockRequestResponse {
  id: string
  requester_id: string
  requester_name: string
  message: string
  requested_at: string
}

export interface GroupMemberResponse {
  user_id: string
  name: string
  email: string
}

export interface GroupResponse {
  id: string
  org_id: string
  name: string
  description: string
  member_ids?: string[]
  members?: GroupMemberResponse[]
  member_count: number
}

export interface PermissionEntry {
  path_prefix: string
  permission: number
}

export interface ProjectPermissionResponse {
  project_permission: number
  rules: PermissionEntry[]
  defaults: PermissionEntry[]
}

export interface ProjectMemberResponse {
  id: string
  name: string
  photo_url?: string
}

export interface PBACRuleResponse {
  id: number
  user_id?: string
  user_name?: string
  user_email?: string
  group_id?: string
  group_name?: string
  path_prefix: string
  permission: number
}

export interface MessageResponse {
  message: string
}

export interface WebhookResponse {
  id: string
  project_id: string
  name: string
  url: string
  events: string[]
  path_prefix: string
  is_active: boolean
  insecure_tls: boolean
  secret?: string
  created_at: string
  updated_at: string
}

export interface ServiceTokenResponse {
  id: string
  /** Set on project tokens. */
  project_id?: string
  /** Set on organization tokens. */
  org_id?: string
  name: string
  hint: string
  scopes: string[]
  created_by: string
  expires_at?: string
  last_used_at?: string
  revoked_at?: string
  created_at: string
  token?: string
}

export interface CreateServiceTokenInput {
  name: string
  scopes: string[]
  expires_at?: string
}

export interface CommitContainsResponse {
  commit: string
  ref: string
  ref_commit?: string
  contains: boolean
}

export interface CreateWebhookInput {
  name: string
  url: string
  events: string[]
  path_prefix: string
  is_active: boolean
  insecure_tls: boolean
}

export interface UpdateWebhookInput {
  name?: string
  url?: string
  events?: string[]
  path_prefix?: string
  is_active?: boolean
  insecure_tls?: boolean
}

export interface WebhookDeliveryResponse {
  id: string
  webhook_id: string
  event_type: string
  state: string
  attempt: number
  response_status?: number
  last_error?: string
  next_retry_at?: string
  delivered_at?: string
  created_at: string
}

export interface EmailDeliveryResponse {
  id: string
  event: string
  user_id: string
  email: string
  subject: string
  state: string
  attempts: number
  last_error?: string
  next_attempt_at?: string
  delivered_at?: string
  created_at: string
  updated_at: string
}

export interface EmailDeliveryListResponse {
  deliveries: EmailDeliveryResponse[]
  next_cursor?: string
}

export interface AuditEntryResponse {
  id: string
  occurred_at: string
  actor_type: 'user' | 'provider' | 'system'
  actor_user_id?: string
  actor_label?: string
  action: string
  org_id?: string
  project_id?: string
  target_type?: string
  target_id?: string
  metadata: Record<string, unknown>
  request_id?: string
  client_ip?: string
  user_agent?: string
}

export interface AuditListResponse {
  entries: AuditEntryResponse[]
  next_cursor?: string
}

export interface AuditListFilters {
  actor?: string
  org?: string
  project?: string
  action?: string
  target?: string
  since?: string
  until?: string
  after?: string
  limit?: number
}

export interface ProjectStorageResponse {
  id: string
  slug: string
  name: string
  deleted: boolean
  used_bytes: number
  // external projects live on their own storage server and count nothing.
  external?: boolean
}

export interface StorageServerResponse {
  id: string
  name: string
  endpoint: string
  region: string
  bucket: string
  prefix: string
  access_key_id: string
  created_at: string
  updated_at: string
}

export interface CreateStorageServerInput {
  name: string
  endpoint: string
  region?: string
  bucket: string
  prefix?: string
  access_key_id: string
  secret_access_key: string
}

// Bucket and prefix are fixed once saved; the secret is write-only.
export interface UpdateStorageServerInput {
  name?: string
  endpoint?: string
  region?: string
  access_key_id?: string
  secret_access_key?: string
}

export interface StorageServerSummary {
  id: string
  name: string
}

export interface StorageServerTestResponse {
  ok: boolean
  check?: string
  error?: string
}

export interface OrgStorageServerResponse {
  server: StorageServerSummary | null
  can_manage: boolean
}

export interface ProjectStorageLocationResponse {
  external: boolean
  server: StorageServerSummary | null
}

export interface OrgStorageResponse {
  used_bytes: number
  quota_bytes: number | null
  owner_id: string
  projects: ProjectStorageResponse[]
}

export interface OwnerOrgStorageResponse {
  id: string
  slug: string
  name: string
  used_bytes: number
}

export type BillingInterval = 'month' | 'year'

export interface BillingSummary {
  plan: string
  status: string
  interval: BillingInterval | ''
  seats: number
  seats_used: number
  seat_limit: number
  storage_packs: number
  own_storage?: boolean
  current_period_end: string | null
  cancel_at_period_end: boolean
}

export interface OwnerStorageResponse extends Partial<BillingSummary> {
  user_id: string
  used_bytes: number
  quota_bytes: number | null
  orgs: OwnerOrgStorageResponse[]
}

export interface BillingItemsRequest {
  seats: number
  storage_packs: number
  own_storage?: boolean
  interval?: BillingInterval
}

export interface BillingCheckoutRequest extends BillingItemsRequest {
  discount_code?: string
}

export const PERMISSION_READ = 1
export const PERMISSION_WRITE = 2
export const PERMISSION_LOCK = 4
export const PERMISSION_ADMIN = 1 << 16

export function formatPermission(mask: number): string {
  const parts: string[] = []
  if (mask & PERMISSION_READ) parts.push('read')
  if (mask & PERMISSION_WRITE) parts.push('write')
  if (mask & PERMISSION_LOCK) parts.push('lock')
  if (mask & PERMISSION_ADMIN) parts.push('admin')
  return parts.length > 0 ? parts.join(',') : 'none'
}

export type MaintenanceMode = 'read_only' | 'full' | 'frozen'

export interface MaintenanceWindow {
  mode: MaintenanceMode
  active: boolean
  message: string
  starts_at?: string
  ends_at?: string
  org?: string
  project?: string
  notified?: boolean
}

export interface MaintenanceStatusResponse {
  server: MaintenanceWindow | null
  source: string
}

export interface AdminMaintenanceResponse extends MaintenanceStatusResponse {
  orgs: MaintenanceWindow[]
  projects: MaintenanceWindow[]
}

export interface OrgMaintenanceResponse {
  server: MaintenanceWindow | null
  org: MaintenanceWindow | null
  projects?: MaintenanceWindow[]
}

export interface ProjectMaintenanceResponse {
  server: MaintenanceWindow | null
  org: MaintenanceWindow | null
  project: MaintenanceWindow | null
}

export interface SetMaintenanceInput {
  mode: MaintenanceMode
  message: string
  starts_at?: string
  ends_at?: string
  notify: boolean
}

export interface IssueTrackerSite {
  kind: string
  title: string
  version: string
  deployment: string
  account_id: string
  account_name: string
}

export interface IssueTrackerResponse {
  id?: string
  kind: string
  name: string
  base_url: string
  auth_kind?: 'basic' | 'bearer'
  account?: string
  created_by?: string
  created_at?: string
  updated_at?: string
  can_manage: boolean
  site?: IssueTrackerSite
}

export interface IssueTrackerInput {
  kind?: string
  name?: string
  base_url: string
  auth_kind?: 'basic' | 'bearer'
  account?: string
  token?: string
}

export interface IssueTrackerTestResponse {
  ok: boolean
  check?: 'auth' | 'reach' | 'tls'
  error?: string
  site?: IssueTrackerSite
}

export type LinkCommits = 'off' | 'default_branch' | 'all'

export interface ProjectIssueTrackerResponse {
  tracker_id: string
  keys: string[]
  link_merge_requests: boolean
  link_commits: LinkCommits
  comment_on_merge: boolean
  merged_status: string
  opened_status: string
  active: boolean
  set_by: string
  updated_at: string
}

export interface ProjectIssueTrackerInput {
  tracker_id?: string
  keys: string[]
  link_merge_requests?: boolean
  link_commits?: LinkCommits
  comment_on_merge?: boolean
  merged_status?: string
  opened_status?: string
  active?: boolean
}

export type IssueTrackerJobAction = 'link' | 'unlink' | 'comment' | 'transition'
export type IssueTrackerJobState = 'pending' | 'delivered' | 'failed'

// IssueTrackerJobResponse is one outbox job: a remote link (title, url), its
// removal, a merge comment or a transition (status).
export interface IssueTrackerJobResponse {
  id: string
  issue_key: string
  action: IssueTrackerJobAction
  state: IssueTrackerJobState
  attempts: number
  last_error?: string
  title?: string
  url?: string
  status?: string
  next_retry_at?: string
  delivered_at?: string
  created_at: string
}

export interface IssueTrackerJobListResponse {
  jobs: IssueTrackerJobResponse[]
  next_cursor?: string
}

export interface IssueKeyRef {
  key: string
  url: string
}

export type IssueState = 'ok' | 'not_found' | 'unavailable'

export interface IssueResponse {
  key: string
  url: string
  state: IssueState
  title?: string
  type?: string
  status?: string
  status_category?: 'todo' | 'in_progress' | 'done'
  assignee?: string
}

export interface IssueListResponse {
  issues: IssueResponse[]
}

export interface IssueSearchResponse {
  issues: IssueResponse[]
  supported: boolean
  unavailable?: boolean
}

export interface IssueLinkResponse {
  id: string
  kind: 'commit' | 'merge_request' | 'branch'
  relation: 'mentions' | 'closes'
  created_at: string
  commit?: { id: string; title: string; created_at: string }
  merge_request?: { number: number; title: string; state: string }
  branch?: { name: string }
}

export interface IssueLinksResponse {
  key: string
  url: string
  links: IssueLinkResponse[]
  next_cursor?: string
}
