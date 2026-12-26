# Web UI

The SPA in `web/` is built with Vite + React 18 + Primer React and is embedded
into the `nipad` binary (`make web` → `web/server/dist` → `webui.Handler`).
It talks to the REST API under `/api/v1` (same-origin; the Vite dev server
proxies `/api` and `/docs` to `NIPA_SERVER_URL`).

In SaaS mode the marketing site is a separate Astro deployment (the `nipa-web`
repo on Netlify) served on `nipalab.com`; the deploy Caddyfile proxies its
pages and assets (`/`, `/_astro/*`, `/screenshots/*`, `/pricing` and the root
assets) from the Netlify origin (`MARKETING_UPSTREAM`), and marketing links
stay on `nipalab.com`. The same binary also carries an optional embedded
fallback (`ee/web/marketing`, built under base path `/web` with
`make marketing-dist`) that serves `/` and `/web/...` when no Caddy proxy is
configured. Either way the SPA keeps every other non-API path, so organizations
and projects live at `/{org}` and `/{org}/{project}/...` exactly as in the free
edition.

## Auth

- Access token lives in memory only; the refresh token is an `HttpOnly` cookie
  (`web/src/api/client.ts`). `AuthProvider` silently refreshes on load, keeps
  `/me` in context, and reacts to cross-tab login/logout events. Refresh
  rotates the session in place: a cookie rotated by another tab within 30 s
  answers 404 and is kept, an older one revokes the whole session (401, cookie
  cleared, `auth.refresh_token.reuse_detected`), and a session ends 90 days
  after sign-in at the latest.
- Access tokens die with the account's `token_version` (password, email or
  admin flag change, deactivation): the next request answers 401 and the
  refresh path decides. `POST /me/password` revokes every session and answers
  with a fresh `LoginResponse` + refresh cookie, which `changeMyPassword`
  installs through `establishSession`, so the current tab stays signed in.
- Password forms (verify, profile change, admin create/reset) share
  `passwordLengthProblem` in `components/PasswordFields.tsx`: at least 8
  characters and at most 72 UTF-8 bytes (`TextEncoder`, the bcrypt limit the
  server enforces), so accented letters and emoji count as several.
- `RequireAuth` guards every route except `/`, `/login`, `/register`, `/verify`
  and `/oauth/callback` and redirects back after sign-in.
- `/` is an entry redirect: anonymous visitors go to `/login`, signed-in users
  to `/dashboard`. On SaaS the server mirrors the marketing site at `/`, so the
  SPA redirect only applies to the free edition.

## Routes

| Route | Page | Notes |
|---|---|---|
| `/` | entry redirect | anonymous → `/login`, signed in → `/dashboard`; SaaS mirrors the marketing landing from `nipalab.com` instead |
| `/login` | sign in | password form, "Create an account" link and social buttons when the server reports them; an `mfa_required` answer switches to the "Authentication code" step (TOTP or recovery code → `POST /auth/mfa/verify`), back to the password with a notice after an expired challenge or five wrong codes |
| `/register` | sign up | SaaS only (`/api/v1/auth/capabilities`); emails a confirmation link, then offers a resend |
| `/verify` | email confirmation | consumes `?token=` from the confirmation email and starts the session |
| `/oauth/callback` | social login handoff | exchanges `?code=` for a session (same-origin, carrying the binding cookie), returns to the `?from=` destination, shows `email_conflict`/`email_required` guidance and a "start again from this browser" message when `complete` answers 404; an `mfa_required` answer shows the same code step as `/login` |
| `/onboarding` | first-run setup | names the first workspace and its URL slug (skipped when the user already has an organization) |
| `/dashboard` | repositories | organizations the caller belongs to; "New organization" dialog |
| `/:org` | repositories | project list filtered by PBAC read; org owners also get a Repositories / Settings tab bar |
| `/:org/new` | new repository | org owners only; name + slug + description, plus a Storage select when own storage is enabled and the caller has servers (sent as `storage_server_id`) |
| `/:org/:project` | tree browser | default branch root; legacy `?rev=&path=` links redirect |
| `/:org/:project/tree/:rev/*` | tree browser | branch/commit + directory; per-file last commit, README, go-to-file |
| `/:org/:project/tree` | tree browser | rev-less form of the tree route (`?path=`) |
| `/:org/:project/blob`, `/blob/:rev/*` | file viewer | line numbers + syntax highlighting, image preview, raw/copy/download; binary files get a Lock/Unlock button (holder, branch scope and covering directory locks are shown); in the default `global` lock scope it works on any revision (sends `branch: ''`), in `branch` scope only on the default branch or an existing branch |
| `/:org/:project/commits[/:commit]` | history + diff | commit diff against its parent, in the same `ChangesView` as merge request File changes (file sidebar as a folder tree or list, filter, diffstat, Unified/Split; an empty commit says "No file changes."); `?path=` filters by file/dir; "Load more" pages 50 commits at a time (`start`/`limit`) |
| `/:org/:project/compare` | compare | `?base=&head=` take branches, tags or commit ids; renders the diff of `head` against `base` (`GET …/commits/{commit}/diff?base=`) |
| `/:org/:project/branches` | branches | "Load more" paging (keyset cursor); default/protect/rename/delete for project admins, delete and unprotect ask for confirmation; links to Compare; issue chips from `issue_keys` |
| `/:org/:project/branches/new` | new branch | name + optional fork point (branch or commit id) |
| `/:org/:project/tags` | tags | list with "Load more" paging, create (name, target branch/commit, message) and delete (confirmed) for writers |
| `/:org/:project/merges[/new]` | merge requests | list with status/author/source/target/assignee filters plus free-text search (status includes a `draft` pseudo-filter) and "Load more" pagination; dedicated create page with a "create as draft" checkbox, reviewer/assignee pickers (org members, sent as `reviewer_ids`/`assignee_ids`) and, when the project uses an issue tracker, a "Reference issue" picker under the description |
| `/:org/:project/merges/:id` | merge request detail | GitHub-style conversation (description, timeline, comments, reviewers/participants sidebar, merge box) plus Commits and File changes tabs; author/admin can edit title/description (the edit dialog has the same "Reference issue" picker) |
| `/:org/:project/issues/:key` | issue | work linked to one issue of the project's tracker (`listIssueLinks`: merge requests with state, commits, branches; `Closes` marks closing references; "Load more" pages with the `after` cursor), the issue's title/status/type/assignee through `resolveIssues` and an "Open in issue tracker" button; 404 = "does not use an issue tracker", 503 = "integration is off". Reached from the issue chips |
| `/:org/:project/locks` | file locks | list binary asset locks, lock/unlock (branch labels and the dialog's branch picker only appear when the project's lock scope is `branch`); "Ask to release" on someone else's lock (optional message) and a release-request count with the requesters on each lock |
| `/:org/:project/settings` | project settings | tabs via `?tab=`: General (rename, description, delete for org owners; read-only Storage card when own storage is enabled), Access (ACL rules/defaults), Branches (protection), Webhooks, Service tokens (compact rows with scope labels, last use and expiry, "Expires soon" within 7 days, revoked/expired tokens folded behind a toggle; create with scope cards and a 7/30/60/90 days/custom/never expiry picker, token shown once, revoke), Email deliveries, Issue tracker (`?tab=issues`: Jira project keys, link/comment toggles, opened/merged statuses, active, with the visibility notes, and once the project uses the tracker a Jobs table of the outbox with a state filter and Retry; 503 shows an "integration is off" banner), Maintenance (org owners and super admins: the project window form plus the server and org windows that cover it) |
| `/:org/settings` | organization settings | tabs via `?tab=`: Members, Groups, Storage (Default storage card when own storage is enabled; usage, quota, per-project breakdown with own-storage projects marked "External storage"; the tab is hidden when the server has neither), Deleted projects (`?tab=deleted`: restorable deleted projects with deletion time and purge date, or "Kept until restored" when the server never purges; Restore confirms, then refreshes the list and the storage usage; a 402 shows the quota error), Service tokens (`?tab=tokens`: organization tokens, the same card as in project settings), Issue tracker (`?tab=issues`: the Jira connection form with a write-only token, Test, Delete) and Maintenance (org owners and super admins: the org window form and the org's project windows); org owner or global admin |
| `/admin/users` | user administration | list with filter, avatar/role labels and row actions: make/remove admin, edit email, reset password (dialog), reset two-factor (confirmed, `DELETE /users/{id}/mfa`; offered for users the admin can manage), deactivate (confirmed) |
| `/admin/users/new` | new user | dedicated create page (name, email, password) |
| `/admin/maintenance` | maintenance | super admins (user menu "Maintenance"): server window form (frozen included, locked while `MAINTENANCE_FILE` controls it or the server is frozen) plus the org and project windows; reachable while the server is closed |
| `/settings/profile` | account settings | tabs via `?tab=`: Public profile, Password, Security (`?tab=security`, linked from the MFA notice emails: the "Two-factor authentication" card), Connected accounts (link/unlink; hidden when the server has no social login) SSH keys (list/add/remove) and Storage servers (own storage only); Billing shares the same sidebar |
| `/settings/billing` | billing | account settings tab: the caller's billing-owner aggregate usage, quota and per-org breakdown; super admins can set an owner quota override, set it to unlimited or remove it; when capabilities carries `billing`, also the plan card (plan, status, interval, renewal/cancel date, seats used/limit, storage packs, "Own storage add-on" when active, past-due warning) and the plan editor (seat and storage-pack steppers, the Own storage checkbox when offered, monthly/yearly toggle, Paddle.js price preview, Upgrade → checkout overlay on the free plan, Update plan + Manage billing on a paid plan); linked from the header and profile settings, shows an empty state when the server has no ledger |

## Maintenance

`web/src/maintenance.ts` keeps the known windows (server, per org, per
project) in a small store: `GET /api/maintenance` every 60 s, plus the org or
project maintenance route of the current page when signed in, and every 503
carrying a `maintenance` body (`errorFromResponse`) records its window right
away. The app shell shows one banner per covering window: scheduled (info,
dismissible per window, kept in `localStorage` `nipa.maintenance.dismissed`),
read-only (warning) and closed or frozen (critical), with the message and the
start and estimated end in local time. An active `full` window replaces the
routed page with the maintenance page ("Check again", "Manage maintenance"
for whoever can end it), except `/admin/maintenance` and the org and project
settings Maintenance tabs of org and project windows. `frozen` keeps the
pages open while the session works; once a refresh is refused (including
`bootstrap()` at load) the maintenance page shows instead of the login page,
and the session is restored when the window ends. `FormDialog` and the login
page render maintenance refusals with their scope, message and estimate. In
any active window "New merge request" and the merge button are disabled with
a note; other writes rely on the server's 503. The window forms (mode,
message ≤ 500, start, estimated end, an "Email ..." checkbox) report whether
the announcement email was queued (`notified`).

## Reserved slugs

Organization and project slugs cannot use paths the router already owns.
Organizations reject `admin, api, assets, auth, dashboard, debug, docs,
healthz, login, metrics, oauth, onboarding, pricing, readyz, register,
screenshots, settings, verify, version and web`; projects reject `new` and `settings`. The check lives in
`internal/usecase/reserved.go` and is mirrored in `web/src/slug.ts`, so the
forms reject a reserved slug before the request reaches the server.

## Browse API

`GET …/tree` lists one directory. `?history=1` adds `latest_commit` (the newest
commit that touched the directory) and `last_commit` on every entry;
`?recursive=1` flattens every readable file under `?path=` with repo-relative
paths (used for "go to file" search). History walks at most 50 first-parent
commits, comparing subtree hashes, and stops once every entry is resolved.
Externals declared in the root `.nipaexternals` appear in the folder that
holds them as entries of `type: "external"` with an `external` object (URL,
pin, and `project`/`rev`/`target_path` when the target is a project here the
caller can read; the row then links to that project's tree). Listing a path
inside an external answers 200 with a top-level `external` (`sub_path` is the
rest of the path) and the page shows a banner pointing to the target. Commit
and merge request diffs carry `externals_changed` when `.nipaexternals`
changed: `{path, url, old, new}` plus `project`, `old_commit`/`new_commit`
(the pins as commit ids of that project, used for links) and up to 50 `commits`
(`commits_truncated`) when the caller can read the target and both pins are
commits; the pages show them in an "Externals" box above the file changes
(docs/EXTERNALS.md 4.9.2).

`GET …/commits?path=` keeps only the commits that touched a file or directory
(read from the path change index over at most 10,000 first-parent commits).
`start` (inclusive commit id) and `limit` page the
list, and `GET …/commits/{commit}/diff?base=` diffs against any base commit
(the compare view). Hidden paths return 404, like the tree and blob
endpoints.

## Tags API

Release tags are exposed at `GET/POST …/tags` and `GET/DELETE …/tags/{name}`
(`internal/http/api/tag.go`). The SPA Tags page (`/:org/:project/tags`) uses
`listTags` (keyset cursor `last_id` + `last_created_at`; the page over-fetches
one row to know whether a next page exists), `createTag` and `deleteTag` in
`web/src/api/endpoints.ts`; `getTag` is available for a single tag. The tree,
blob and compare ref pickers have a Tags tab that loads the first 100 tags when
opened. The server resolves tree/blob/diff revisions as branch names or commit
ids, so choosing a tag navigates with the tag's commit id and the picker shows
the tag name while that commit is selected.

## UI conventions

Pages share a small set of building blocks (`web/src/components/` and
`web/src/hooks.ts`) instead of hand-rolled markup:

- `Page` / `RepoPageShell` (Primer `PageHeader`, breadcrumbs), `SectionHeading`,
  `SettingsCard` / `SettingsRow` / `SettingsLayout` (sidebar + `?tab=`),
  `FormCard`, `RowList` / `Row`, `DataTable` (loading/empty states included),
  `EmptyState` (Blankslate), `NoPermission`, `ErrorBanner`, `Loading`,
  `LoadMore`.
- Dialogs: `FormDialog` (errors inside the dialog; return `false` from
  `onSubmit` to stay open) and `useConfirmAction()` for destructive actions;
  nothing uses `window.prompt`/`confirm`.
- Data: `useAsync`, `usePaged` + `sliceCursorPage` (first page + load more),
  `useAction` (busy/error/reload), `useOrgRole`, `useOrgMembers` (shared
  30 s cache cleared on sign-out), `useClipboard`.
- Display: `Timestamp`, `StateBadge`, `ActorAvatar`; `formatBytes` uses binary
  units.
- Design tokens: `main.tsx` imports the base size/typography and functional
  radius/typography stylesheets next to `dark.css`; `src/test/tokens.test.ts`
  fails when a component uses a size/typography token that is not loaded (an
  undefined `var()` invalidates the whole declaration, e.g. margin `auto`).

## SSH keys API

SSH public keys of the authenticated user are exposed at `GET/POST /api/v1/keys`
and `DELETE /api/v1/keys/{id}` (`internal/http/api/ssh_key.go`), with
`listMySSHKeys`/`addMySSHKey`/`removeMySSHKey` helpers in
`web/src/api/endpoints.ts`. A key carries an optional `name` (falls back to the
OpenSSH key comment when omitted) so users can identify it. Keys are the
credential for the SSH-key login flow; the profile page's "SSH keys" card
(`web/src/components/SSHKeysCard.tsx`) lists, adds and removes them.

## Two-factor authentication API

Routes and rules are in `docs/MFA.md`. `login` and `startSession` (password
and OAuth `complete`) in `web/src/api/client.ts` install the session or
return the `{mfa_required, mfa_challenge, expires_in}` challenge;
`verifyMFA` posts `/auth/mfa/verify` and installs the session.
`components/MFACodeStep.tsx` is the shared code step: it counts wrong codes
and the challenge lifetime locally, since the server answers every failure
with `invalid code`. `getMyMFA`, `startMyTOTP`, `confirmMyTOTP`,
`disableMyTOTP`, `regenerateMyRecoveryCodes` and `resetUserMFA` live in
`endpoints.ts`. The Security tab (`components/TwoFactorCard.tsx`) shows a note
instead of the card when `GET /me/mfa` answers `available: false`; enrollment
asks the current password (empty for passwordless accounts within 10 minutes
of signing in), renders the QR code locally with the `qrcode` package from the
`otpauth://` URI plus the secret for manual entry, confirms the first code and
shows the ten recovery codes once (`components/RecoveryCodes.tsx`: Copy,
Download `.txt` as `nipa-recovery-codes.txt`, and a required "I saved these
codes" checkbox before the dialog closes). Disable and regenerate ask a TOTP
or recovery code; regenerate shows the new codes the same way.

## Organizations API

`GET /api/v1/orgs` lists the caller's memberships; `POST /api/v1/orgs` creates
an organization (name + slug; the API derives it from the name when omitted) and
makes the caller its owner. The home page offers the "New organization" dialog
(`web/src/components/CreateOrgDialog.tsx`, `createOrg` in
`web/src/api/endpoints.ts`). The onboarding page and the dialog require a valid
slug, auto-derive it from the name until the user edits it and show a taken-slug
409 at the field (same for project creation on the new repository page). Member
and group management lives on the organization settings page (`/:org/settings`).

## Onboarding API

The SaaS registration and social login surface (`GET /auth/capabilities`,
`POST /auth/register`, `POST /auth/register/resend`, `POST /auth/verify`,
`GET /auth/oauth/{provider}/start`, the provider callback,
`POST /auth/oauth/complete`, plus the authenticated `/me/identities` routes)
is documented in `docs/SAAS_ONBOARDING.md`. The SPA helpers
(`registerAccount`, `resendVerification`, `oauthStartURL`,
`getOnboardingCapabilities`, `listIdentities`, `startIdentityLink`,
`disconnectIdentity`) live in `web/src/api/endpoints.ts`; capabilities returns
null on 404, so the login/register pages hide the entry points on servers
without SaaS mode.

## Storage API

The enterprise storage ledger exposes `GET /orgs/{org}/storage`,
`GET /billing/me`, `PUT /admin/billing/owners/{user}/quota`,
`PUT /admin/orgs/{org}/billing-owner` and
`POST /admin/orgs/{org}/storage/recount` (see
`docs/CLOUD_STORAGE_QUOTA.md`). `getOrgStorage` returns null on 404, so the org
settings storage card hides itself when the server runs without a ledger; the
`/settings/billing` page shows the owner aggregate and the super-admin quota
editor, and is always linked (header + profile settings) — on servers without a
ledger it explains that storage billing is not enabled. `clearOwnerQuota`
(`DELETE /admin/billing/owners/{user}/quota`) removes the override.

## Own storage servers

Shown only when `GET /auth/capabilities` carries `byo_storage`
(`components/storage/storage.tsx` `useByoStorage`). The account settings
"Storage servers" tab (`StorageServersCard`) lists `/me/storage-servers`
(never a secret), adds and edits through `StorageServerDialog` (bucket and
prefix read-only once saved, an empty secret keeps the stored one, PATCH sends
only changed fields), tests a server (`POST .../test`) and deletes after a
confirmation (409 = still used by a repository or an org default). A failed
probe (400 `storage server check <name> failed`, or `{ok:false, check}` from a
test) is shown with a per-check explanation (`checkInfo`), and a 402 own storage
answer renders `OwnStorageBanner` linking to `/settings/billing`. The org
`OrgDefaultStorageCard` reads `/orgs/{org}/storage-server` and, with
`can_manage`, PUTs or DELETEs the default (new repositories only). The new
repository page preselects the org default when it is one of the caller's
servers; otherwise the empty choice is "Nipa storage" or "Organization default
(name)", since omitting `storage_server_id` falls back to the org default.
`ProjectStorageCard` shows `/projects/{p}/storage` in project settings.

## Issue tracker API

`endpoints.ts` wraps the routes (`components/IssueTrackerSettings.tsx` holds
the org and project settings tabs):
`getIssueTracker`/`putIssueTracker`/`deleteIssueTracker`/`testIssueTracker`
on `/orgs/{org}/issue-tracker` (GET for org members returns kind, name and
base URL only, non-members get 404; `can_manage` marks the owner view; the token is write-only and
an omitted one keeps the stored token unless the base URL changes; a failed
probe is a 400 `{error, check}` with `check` = `auth`, `reach` or `tls`;
DELETE is a 409 while a project uses the connection) and
`getProjectIssueTracker`/`putProjectIssueTracker`/`deleteProjectIssueTracker`
on `/orgs/{org}/projects/{project}/issue-tracker` (project admin).
`listIssueTrackerJobs` (`GET .../issue-tracker/jobs?state=&after=&limit=`,
`{jobs, next_cursor}`, newest first) and `retryIssueTrackerJob` (`POST
.../issue-tracker/jobs/{id}/retry`, delivered or failed jobs only, 409
otherwise) back `components/IssueTrackerJobs.tsx`, the Jobs section under the
project form (issue, action (Link, Unlink, Comment, Transition), link title or
target status, state, attempts,
last error, Retry), mirroring the Email deliveries tab. Every route answers 503
when the server has no `INTEGRATIONS_ENCRYPTION_KEY`.

Commit, branch and merge request payloads carry `issue_keys: [{key, url}]`
when the project has active settings. `components/repo/IssueChips.tsx`
renders them (key + status label linking to the issue page
`/:org/:project/issues/:key`, plus an external-link icon that opens the
tracker in a new tab with `rel="noopener noreferrer"`) on commit rows, the
commit page, branch rows, merge request rows and the merge request header;
`useIssues` resolves the statuses of a page through `resolveIssues` (`GET
.../issues?keys=`, batches of 50, only keys it has not asked for yet,
failures leave plain key links). `pages/IssuePage.tsx` pages
`listIssueLinks` (`.../issues/{key}/links`, `after` = `next_cursor`).
`components/repo/IssuePicker.tsx` backs the "Reference issue" button under
the merge request description (create page and edit dialog):
`useIssueTrackerEnabled` asks `resolveIssues` with no keys (200 without a
tracker call when the project has active settings, 404/503 otherwise) and
hides the button unless it answers; the picker calls `searchIssues`
(`.../issues/search?q=&limit=20`) 250 ms after the last keystroke from two
characters on, shows "not answering" for `unavailable: true` or a failed
call, removes itself when `supported: false`, and inserts the chosen key at
the caret the description had when it lost focus (else at the end), spaced
from neighbouring words.

## Billing API

With `BILLING_PROVIDER=paddle` (`docs/BILLING.md`), `GET /auth/capabilities`
adds `billing: {provider, environment, client_token, prices}` (typed as
`OnboardingCapabilities.billing`) and `GET /billing/me` adds the
`BillingSummary` fields (`plan`, `status`, `interval`, `seats`, `seats_used`,
`seat_limit`, `storage_packs`, `own_storage`, `current_period_end`,
`cancel_at_period_end`). `prices.own_storage` is null when the Own storage
add-on is not offered; the plan editor then sends no `own_storage`, otherwise
checkout and `PATCH /billing/subscription` always carry the checkbox value.
The SPA helpers are `createCheckout` (`POST /billing/checkout` →
`{transaction_id}`), `updateSubscription` (`PATCH /billing/subscription` →
summary) and `openBillingPortal` (`POST /billing/portal` → `{url}`). The
super-admin `POST /admin/billing/owners/{user}/sync` and
`POST /admin/billing/events/{id}/replay` routes have no SPA helper or UI.

The billing page shows plan controls only when capabilities carries `billing`
and `/billing/me` carries `plan`. Paddle.js is loaded on demand by
`web/src/billing/paddle.ts` (`loadPaddle`, once per page, sandbox through
`Paddle.Environment.set`; `subscribePaddleEvents`; `previewPrices` over
`Paddle.PricePreview`); tests mock that module. The upgrade flow is
`createCheckout` → `Paddle.Checkout.open({ transactionId })` → on
`checkout.completed`, poll `/billing/me` until the plan leaves `free`. Server
409s are shown inline.

A 402 whose message names the seat limit (adding an org member, a group member
or a user access rule) is rendered by `FormDialog` as `SeatLimitBanner`
("Seat limit reached", link to `/settings/billing`) instead of the generic
error banner.

## Merge request reviews

The merge request detail page is tabbed like GitHub, driven by `?tab=`:
**Conversation** (GitHub-style header with state and branch info, description
card, interleaved timeline events/reviews/comments — including inline code
threads with a diff snippet of the commented code, their `file:line` context
and a "View on file" link — the opening description labelled as such, comment
composer, and a sidebar with reviewers, participants and the merge box with
merge/close/reopen; the merge box picks the merge strategy (fast-forward, merge
commit, squash, rebase) and whether to delete the source branch, and with a
non-fast-forward strategy a diverged source stays mergeable),
**Commits** (GitHub-style timeline of the source-branch commits, oldest first,
with author, timestamp, copy-hash and browse-at-commit actions), and
**File changes** (GitHub-style: file sidebar as a collapsible folder tree,
single-child folder chains compressed into one row, or a flat list through
its Tree/List toggle, remembered in `localStorage` `nipa.changesFileList`;
a filter opens collapsed folders; with status/counters, filter box, diffstat and Unified/Split toggle, per-file
collapse and Viewed checkboxes, diff with inline comments). The conversation
composer can attach inline comments (file/line drafts) to a review decision,
and the merge box explains review blocks (`blocked_by` = `draft`,
`changes_requested`, `insufficient_approvals`, `required_reviewers` or
`status_checks`) and disables merging until they clear. Draft requests show a
"Draft" marker in the list and header; the
author/admin can mark one ready from the header or the edit dialog, which also
carries the draft toggle. The sidebar shows the
reported status checks (state + details link) and the assignees with a picker.
The project settings branch card exposes
`dismiss_stale_approvals`, `require_status_checks` with required check names,
and a required-reviewers picker next to the approvals input. Posting
inline comments or reviews refreshes the shared thread list, so both tabs and
the overview stay in sync.

The diff renderer (`web/src/components/repo/DiffView.tsx`) renders hunks
**side by side by default** (unified on phones) with a Unified/Split toggle,
and is shared with the commit detail and compare pages. Code is monospace 13px
on a 20px line, the same as the blob viewer; the two split halves are always
equal and long lines wrap. Known languages get syntax colours once Prism has
loaded, except in very large files, which stay plain. Each file's header stays
at the top while its diff scrolls, and ticking **Viewed** also collapses the
file (unticking expands it). The button to comment on a line appears on hover
or keyboard focus, and always on touch screens. Review comments float directly under their anchored
line: each thread card (`web/src/components/repo/ThreadCard.tsx`) supports
inline reply, resolve/reopen and edit/delete of your own comments, and a new
comment opens a composer in place. Files can be filtered to the lines that
carry open threads. Comment threads anchored to a line the source head no
longer shows are marked outdated; a new push starts a new review round and
dismisses previous decisions (`dismissed_reason = new_commits`), keeping the
history.

The REST endpoints behind it: `GET/POST .../reviews`,
`GET .../review-state`, `DELETE .../reviews/{reviewId}`,
`POST .../reviews/{reviewId}/dismiss`, `GET/POST .../threads`,
`POST .../threads/{threadId}/comments`,
`PATCH/DELETE .../comments/{commentId}`,
`POST .../threads/{threadId}/resolve`, `DELETE .../threads/{threadId}`,
`GET/POST/DELETE .../review-requests`, `GET .../commits`, and `GET .../timeline`
(see `internal/http/api/merge_request_review.go` and
`internal/http/api/merge_request.go`).

## Permission gating

`GET /api/v1/orgs/{org}/projects/{project}/members?q=&limit=` lists the users
who can read the project (org members and access-rule subjects, matched on
name, ordered by name; `{id, name, photo_url}` only) for reviewer and assignee
pickers (`listProjectMembers` in `endpoints.ts`); callers need read access.

`GET /api/v1/orgs/{org}/projects/{project}/permissions/me` supplies the
capability mask. The UI hides controls the caller cannot use (`write` for
branch creation, `admin` for settings/ACL, org `owner` or global admin for
org settings); organization owners receive the full project mask on every
project in their org, while plain members need PBAC rules. Every request is
re-authorized server-side: hidden paths return 404 and denied mutations
return 403.
