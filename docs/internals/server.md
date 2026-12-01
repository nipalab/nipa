# Server feature internals

Agent-oriented implementation notes (moved from AGENTS.md). User-facing design docs live one level up in `docs/`.

Push path validation (`checkPushContent`, shared by push and git import):
`domain.ValidateRepoPath` rejects empty/`.`/`..` segments, `\`, NUL and any
segment that resolves to the client metadata directory (`.nipa` in any case,
with trailing dots/spaces or HFS-ignorable code points, or `NIPA~1`;
`domain.IsMetadataSegment`), so a pushed `.nipa/config` cannot overwrite a
clone's metadata. Removed paths use `ValidateRemovedRepoPath`, which still
allows such a segment so a push can delete one stored before the check;
`gitimport` reports metadata paths as `InvalidPathsError` like other invalid
paths. A leading slash is refused too (`/a/f`): it used to be trimmed for the
check only, while `buildNewTree` keys directories by the path as written, so
the file was dropped from the tree and, next to `a/g`, the directory `a` was
built twice.

Tree invariant (`treeBuilder.build` in `usecase/push.go`): a directory never
holds a name both as a file and as a subdirectory. `buildNewTree` is the only
producer of a tree to store (push, the merge/squash/rebase strategies, git
import; fast-forward, tags, branches and revert-as-push store no tree of their
own, there is no REST write path and shelves are client-side), so the check
sits where a rebuilt directory's files (`byName`) meet its subdirectories
(rebuilt `Children` and untouched `KeepDirs`): one map lookup per subdirectory
of a directory that is rebuilt anyway, no query, nothing for untouched
directories. Any clash refuses the whole change before `ApplyPush` with a 400
(`newTreeClashError`, cause `*treeClashError`) that names each path and how it
clashes (file written over a folder that keeps files, files written below a
file that stays, both written at once, or already both in the base commit) and
says to stage the deletions too. It is refused, not repaired: dropping the
folder would delete files nobody asked to delete. The merge strategies reword
it as a 409 conflict (`mergeTreeClash`: "merge conflicts in <paths>: one branch
has the path as a file, the other as a folder"); `merge.ThreeWay` itself still
has no file/folder conflict, so the mergeability check does not predict it.
Sorted `Children` with the same name twice are an internal error. A commit
stored before the check (`files f JOIN tree_nodes t ON t.parent_tree_id =
f.tree_id AND t.name = f.name` finds them) blocks only pushes that rebuild the
damaged directory without deleting the file or the folder's content; the
deletion repairs it. Tests: `usecase/push_tree_clash_test.go`,
`e2e/push_tree_clash_test.go` (raw pushes, merge requests, a stored damaged
commit), `tests/suite/push_test.go`.

Name rule (same choke point, `treeBuilder.noteNameCollisions`): no directory
may hold two entries, files and subdirectories together, that are equal under
`domain.NameFoldKey` (NFC, `cases.Fold`, NFC again; ASCII fast path), because
Windows and default macOS cannot check out both (`Foo.png`/`foo.png`, a file
`foo` next to a folder `Foo`, precomposed `é` next to `e` + U+0301). Only a
collision a *new* name takes part in is refused: a name the rebuilt
directory's base did not hold (a pushed file not in the base files or
subdirectories, a rebuilt child not in the base children). A directory that
gains no new name computes no key; one that does keys every entry it already
has in memory, so no extra query. Consequences: a case-only rename in one push
(delete `Foo.png`, add `foo.png`) lands because the check sees the resulting
directory; a collision stored before the rule does not block edits or
unrelated additions in its directory, deleting one side repairs it, and a
third spelling is refused. The 400 (`newNameCollisionError`, cause
`*nameCollisionError`, capped at 20 groups) starts with
`domain.NameCollisionMessage` ("names in one folder must differ by more than
letter case or Unicode composition, or the tree cannot be checked out on
Windows and macOS") and lists each group with `domain.DescribeNameCollision`
(`"a/Foo.png" and "a/foo.png"`; names that print the same are quoted with
escapes). A file/folder clash in the same change is reported first. The merge
strategies reword it as a plain 400 (`mergeTreeClash`: "cannot merge: ...
rename or delete one of them on its branch and merge again"), not a conflict
type; the mergeability check does not predict it. Git import gets the push
error for the commit (the converter has no own check, so `--dry-run` does not
report it). Both editions share it (usecase only; no schema change). Tests:
`usecase/push_tree_case_test.go`, `e2e/push_name_collision_test.go` (raw
pushes, a stored collision, merge requests, client add/push, revert),
`tests/suite/push_test.go`.

Flow for release tags (`nipa tag`, `nipa tag -c <name> [-m msg] [--branch <b> |
--commit <id|hash>]`, `nipa tag -d <name>`, `nipa switch --tag <name>`): a tag
is an immutable project-scoped name pointing at one commit, with an optional
annotation message (`tags` table, hard `UNIQUE(project_id, key)`; deleting frees
the name). Server `usecase.Tag` resolves the target
`commit_id > commit_hash > branch head > default branch head`, read-gates
list/get, write-gates create/delete (409 on a live duplicate) and emits
`tag.created` / `tag.deleted` webhooks. `nipa tag` lists (keyset cursor followed
across pages); `-c` defaults to the locally pinned HEAD commit (offline-safe)
and `--commit` accepts a base36 id or hex hash. `nipa switch --tag` is a
Perforce-style detached checkout: resolve the tag, fetch the tagged commit's
manifest with `GetCommitTreeManifest` (`GetTreeManifest` + `commit_id`, sparse
and read-filtered, project-scoped), sync the working copy, pin the tag commit
and record `{"head":{"kind":"tag","name":...}}` in `.nipa/config` — the branch
identity stays configured. While detached, `nipa update` re-syncs the pinned
commit (so sparse-checkout edits keep the checkout), `nipa status` prints
`HEAD detached at tag "x"`, `nipa log` walks from the pinned commit, `nipa diff`
accepts tag names as revisions, and push/merge/revert refuse with a
`nipa switch <branch>` hint; switching to any branch clears the marker (and
`branch -c` forks from the pinned commit and re-attaches). The `/tags` REST
routes (`internal/http/api/tag.go`, handlers/DTOs in
`internal/http/{handler,model}/tag.go`) mirror list/create/get/delete, and the
web API client (`web/src/api/endpoints.ts`) already exposes
`listTags`/`createTag`/`deleteTag`/`getTag`; the SPA Tags page is `/:org/:project/tags`.

Flow for project service tokens and commit ancestry (payloads and scopes in
`docs/WEBHOOKS.md`): `project_service_tokens` rows (name, SHA-256 `token_hash`,
`hint`, comma-joined `scopes` `read`/`checks:write`/`webhooks:write`,
`created_by`, optional `expires_at`, `last_used_at`, `revoked_at`) are managed
by `usecase.ServiceToken` (project admin, audited as
`service_token.created`/`revoked`) over `GET/POST
/orgs/{org}/projects/{project}/service-tokens` and `DELETE .../{id}`; the
plaintext `nipa_st_...` is returned once. The REST `AuthFilter` sends
`Bearer nipa_st_...` to `ServiceToken.Authenticate` only for the
`serviceTokenRoutes` allowlist (method + selected route path → scope; every
other route is 403), which checks the token is active, the `{org}/{project}`
path names its project and the scope matches, the creator is active, verified
and still a project admin (else 403), touches `last_used_at` at most once a
minute and returns the creator's claims tagged with `Claims.ServiceTokenID`, so
the usual usecase permission checks still apply; the tag puts the token id in
audit entries (`ActorLabel` `service_token:<id>`), gives the token its own
`api_user` rate-limit bucket (`token:<id>`) and exempts it from the "author
cannot report required checks" rule. Creation counts the 50 active tokens
inside the insert transaction behind `LockProject` (postgres advisory lock,
sqlite immediate tx). `GET .../commits/{commit}/contains?ref=`
(`Branch.Contains`, `WithTags` for tag refs) resolves `ref` as tag, branch,
base36 commit id or hash and walks the ref's parents (no id-order pruning,
capped at 10000 commits, then 400) to answer `{contains}`; read permission
required. Service tokens are REST only.

Flow for the issue tracker integration (plan in `docs/plans/ISSUE_TRACKER.md`;
both editions): the pure
`internal/issuetracker` (`Tracker` + optional `Linker`/`Unlinker`
(`DELETE .../remotelink?globalId=`, a missing link is success)/`Commenter`/
`Transitioner`/`Searcher`, registry, `Extract`/`BranchKey`) with the `jira`
client (`/rest/api/2`, Cloud Basic or Data Center Bearer) and its `jiratest`
fake; outbound requests go through `internal/egress` (shared with webhooks).
Storage (sqlite `000026`, postgres `000015`): `issue_trackers`,
`project_issue_trackers` (`project_keys` comma-joined), `issue_links` and the
`issue_tracker_jobs` outbox; soft/hard deletes of projects and orgs drop
their rows (sqlite triggers, postgres triggers + cascades).
`usecase.IssueTracker` (`issue_tracker.go`, `Repositories.IssueTracker`,
dbtx-aware repos) holds one connection per org, enforced under `LockOrg`
(postgres advisory xact lock, sqlite immediate tx) with a re-read inside the
transaction (409 when it changed since the probe): `Get` (owners: all but the
token; members: kind, name, base URL), `Put` (owner; normalizes the URL, an
omitted token keeps the stored one unless the base URL changes, probes first:
`*IssueTrackerProbeFailure{Check: auth|reach|tls}` = REST 400 `{error,
check}`), `Delete` (409 while a project uses it), `Test` (`{ok, check, error,
site}`), `GetProject`/`PutProject`/`DeleteProject` (project admin; keys via
`issuetracker.NormalizeProjectKeys`, 1..20, `link_commits`
`off|default_branch|all`). Tokens are sealed with `sealbox` (label `nipa
issue tracker secret v1`, AAD `issue_tracker:<id>`) under
`INTEGRATIONS_ENCRYPTION_KEY`; without it every route answers 503. Trackers
are built by `GuardedIssueTrackerFactory(ISSUE_TRACKER_EGRESS_ALLOWLIST)`,
an `egress.Guard` whose list only adds private destinations on top of the
always-allowed public ones, as for webhooks (`WithFactory` in tests); both config keys are validated at startup
(`Config.ValidateIntegrations`). REST: `GET/PUT/DELETE /orgs/{org}/issue-tracker`,
`POST .../issue-tracker/test`, `GET/PUT/DELETE
/orgs/{org}/projects/{project}/issue-tracker`; audited as
`issue_tracker.created|updated|deleted` and
`project.issue_tracker.set|cleared` (never the token).
Links (`issue_links`, written only for active settings and configured keys):
`IssueSync` (`issue_sync.go`) is the `HookEmitter.WithIssueSync` sink (wired
in `BuildUsecases` only when the key is set; `syncIssues` runs before the
webhook fan-out, which returns early without matching hooks; failures only
log). `push` links the one commit a push lands (`PushEvent.AfterID`/`Message`;
`Imported` pushes from `Import.emit` are skipped) and the branch through
`BranchKey`; `branch.created` links the branch; `mr.created`/`mr.updated`
replace the request's link set (title + description + source branch, `closes`
after a closing keyword) inside one transaction, so an edit that drops a key
drops its link; `mr.merged|closed|reopened` change no links. Rows are upserts on the unique key
(relation updated). Reading (`issue_tracker_read.go`): `SubjectIssueKeys`
adds `issue_keys: [{key, url}]` to commit lists (also MR commits), branch
lists and merge request list/detail REST payloads (settings + connection +
one batched `ListIssueLinksBySubjects`; URLs from the tracker's `IssueURL`,
no Jira call; keys outside the configured keys hidden; silent nil when off).
Clients are cached per connection and rebuilt when `updated_at` changes.
`GET .../issues?keys=` (max 50, 400 above; unknown prefixes left out)
resolves through `issueCache` (keyed by tracker id + `updated_at` + key, 60 s
for found and not-found, 10 s for failures, singleflight per key, 5000
entries, 5 s request budget, fan-out 8; states `ok|not_found|unavailable`),
`GET .../issues/search?q=` (`supported: false` without `Searcher`,
`unavailable: true` on failure) and `GET .../issues/{key}/links` (newest
first, `after` cursor, max 100, missing subjects skipped; 400 for a key
outside the project's keys) need project read and answer 404 without active
settings.
gRPC mirrors the reads (`internal/grpc/server/issue.go`, read-class in
`maintenance_classes.go`): `ResolveIssues` (`keys`, max 50 =
InvalidArgument) and `SearchIssues` (`query`, `limit` default 20 max 50;
`supported`/`unavailable`) answer `IssueDetail` (`key`, `url`, `state`,
`title`, `type`, `status`, `status_category`, `assignee`), NotFound without
active settings and FailedPrecondition (503) when the integration is off or
the container has no `IssueTracker`. `CommitLogEntry`, `Branch` and
`MergeRequestDetail` gain `issue_keys` (`IssueKey{key, url}`), filled with
one batched `SubjectIssueKeys` per response on `GetCommitLog`,
`ListMergeRequestCommits`, `GetListBranch`, `ListMergeRequests` and
`GetMergeRequest` (the same payloads as REST; create/update/merge answers and
single-branch lookups leave them empty). The client shows them in `nipa log`
and `nipa mr view`, `nipa branch --issue` resolves through `ResolveIssues`,
the daemon proxies both RPCs and `nipa mcp` exposes them as `nipa_issues`.
Jobs (`issue_jobs.go`, `IssueSync.WithJobs(projects, orgs, users, commits,
baseURL)`; Jira is only called by the dispatcher): the sink queues
`issue_tracker_jobs` rows in the transaction that writes the links. Link ids
are `nipa:<org>/<project>:mr:<number>` and `...:commit:<base36>`, URLs the SPA
pages under `PUBLIC_BASE_URL` (else `EMAIL_BASE_URL`; without either no link
job is queued and startup warns), titles `#N <title>` / the first message
line, never file names or diffs. `push` queues a `link` per key of the commit
when `link_commits` is `all`, or `default_branch` and the branch is the
default one (imported pushes never); `mr.created`/`mr.updated` queue the
request's `link` per key when `link_merge_requests` (off only stops the Jira
links, the rows are still written) plus an `unlink` for each key an edit
dropped, and, with `opened_status` on an open request that is not a draft, a
`transition` (`skip_done`: an issue already in a done category is left alone)
for the keys the event added that are closing refs or the source branch key,
never plain mentions; `mr.ready_for_review` queues the same transition for
every eligible key of the request (a draft moves no issue until it is marked
ready); `mr.merged` queues the resolved `link`, a
`comment` (`comment_on_merge`: "<merger> merged merge request #N "title" in
org/project." + URL) for the linked keys plus the closing keys, and a
`transition` to `merged_status` only for closing refs of the title,
description and the request's commits (`CommitLogUntil` merged source head to
merge base, imported commits skipped); `mr.closed|reopened` re-send the links
(`resolved` = merged or closed). `dedupe_key` is `link:<key>:<link id>` (shared by `link` and `unlink`),
`comment:<key>:<link id>:merged` and
`transition:<key>:<link id>:<opened|merged>:<status>`; comments and
transitions are insert-ignore. A remote link has one row whose action is
`link` or `unlink` (sqlite `000027` / postgres `000016` widen the `action`
CHECK; sqlite rebuilds the table with its indexes and the three cleanup
triggers, no `sqlite_sequence` row since the id is not AUTOINCREMENT): an
enqueue with another action or payload re-arms it (attempt 0, pending,
keeping an in-flight lease), so a pending link of a removed key becomes the
unlink and is never sent, an in-flight link settles as stale and the unlink
runs after it, and adding the key back re-arms the link; edits and retries
never duplicate links or comments.
`usecase.IssueDispatcher` (`issue_dispatch.go`, built by `BuildUsecases` only
when the integration is available, exposed through `Registry.Dispatchers()`,
started by both mains and both e2e harnesses, `Pausable`) claims due rows
under a lease (`IssueJobClaimDue` bumps `attempt` and moves `next_retry_at`
to now + 10 min; postgres `FOR UPDATE SKIP LOCKED` in a CTE, sqlite immediate
transactions), only once the in-memory batch (10) is drained, so two server
colours never send the same job, and settles with `attempt` as the claim
token (`MarkIssueJobDelivered|Failed`, `ScheduleIssueJobRetry`; a job re-armed
in flight is released instead). Clients come from `IssueTracker.JobClient`
(the read path's client cache, rebuilt on `updated_at`; settings removed,
inactive or pointing at another connection, or an unopenable token fail the
job). Calls to one connection are spaced 200 ms apart (a wait over 2 s
postpones the job through `DeferIssueJob` without spending an attempt) and a
`*RateLimited` holds the connection for `Retry-After`. Rate limits,
`ErrUnavailable` and timeouts retry with 30 s x 3^(n-1) backoff (max 6 h, at
least Retry-After) up to 8 attempts; not found, refused credentials, no
transition, blocked egress, bad payloads and missing capabilities (a tracker
without `Unlinker` fails its unlink jobs) fail at once. The sink and job retries kick the dispatcher; frozen maintenance holds
claims, sweeps and calls; delivered and failed rows older than 30 days are
swept hourly. Metrics: `nipa_issue_tracker_requests_total{kind,op=link|unlink|comment|transition,result=ok|retry|failed}`
and the `nipa_issue_tracker_jobs{state}` gauge (recounted every minute).
REST (project admin): `GET .../issue-tracker/jobs` (`state`/`after`/`limit`
keyset, `next_cursor`; `title`/`url`/`status` from the payload, never comment
texts) and `POST .../issue-tracker/jobs/{id}/retry` (delivered or failed
only, resets attempt and error, kicks).

Flow for organization creation (`POST /api/v1/orgs`, "New organization" dialog
on the SPA home page and the `/onboarding` step): any authenticated user creates
an org; `usecase.Org.Create`
trims the name, derives the slug from it when omitted, rejects invalid or
duplicate slugs (409) and calls `OrgRepository.CreateWithOwner`, which in one
transaction inserts the row with `created_by_user_id` and upserts the creator as
an `owner` member — so project creation (`Project.Create` requires org owner)
works immediately, and `usecase.Permission` grants org owners `PermissionAll`
on every project in the org (`load` resolves the project's org through
`pbacRepository.ProjectOrgID` + `orgAuthorizer.IsOrgOwner`), so the creator can
read/write/admin the project without seeding rules; plain org members still
need PBAC rules. `Project.Create` takes an optional storage server id (REST
`storage_server_id`) and runs the nil-able `ProjectStorageAssigner`
(`UsecaseDeps.ProjectStorage`) inside its creation transaction; without one a
requested id is 400 `storage servers are not available`. The free version tracks no storage usage; cloud builds attach
quota to `created_by_user_id` through the `usecase.StorageLedger` seam. The SPA
forms (`OnboardingPage`, `CreateOrgDialog`, `NewProjectPage`) share
`web/src/slug.ts` for `slugify`/`SLUG_PATTERN`, require a valid non-empty slug,
auto-derive it until the user edits it, and surface a taken slug (409,
`ApiError.status`) at the slug field.

Flow for project deletion, restore and purge (plan and findings in
`docs/plans/STORAGE_RECLAIM.md`): `Project.Delete` soft-deletes
(`projects.deleted`/`deleted_at`) and, with a storage ledger, calls
`ReleaseProject` in the same audited write. `UNIQUE(org_id, slug)` has no
`deleted` filter, so a deleted project keeps its slug until it is purged and a
restore never clashes. `GET /api/v1/orgs/{org}/deleted-projects` and `POST
/api/v1/orgs/{org}/deleted-projects/{id}/restore` (org owner or global admin;
by id because the slug is not resolvable while deleted) go through
`Project.ListDeleted`/`Project.Restore`. Both honour `WithRestoreWindow`
(`UsecaseDeps.ProjectRestoreWindow`, set by `nipad-ee` to
`STORAGE_PURGE_RETENTION_DAYS`; zero in the free `nipad`, which never purges):
`ProjectRepository.Restore(id, deletedSince)` is one `UPDATE ... WHERE deleted
AND deleted_at >= deletedSince`, so a restore and the purge agree on the same
cutoff. Restore then calls `StorageLedger.RestoreProject` (402 when the
history no longer fits) and audits `project.restored`. `ee/projectpurge`
(`Job`, hourly, first run a minute after start, paused while frozen) purges up
to 50 projects per run deleted before `now - retention`, each step in its own
transaction that re-locks the project row (`LockPurgeableProject ... FOR
UPDATE`, still deleted and past the cutoff) so a restore wins cleanly and two
instances serialize: file locks, merge requests (cascading checks, reviews,
threads, events), tags and branches; detach commit parents in batches; delete
commits in batches of `STORAGE_PURGE_BATCH_SIZE` with their root trees (each
commit owns its root, whose delete cascades to subtrees, files and
`file_chunks`); `project_chunk_uploads` markers and the project's chunk rows
in batches (rows no `file_chunks` references any more; chunks belong to one
project); its objects with one prefix delete of `p/<project>/` in the
server's own store (`Purger.WithStore`, a `storage.ProjectDeleter`; skipped
for own-storage projects, whose bucket is never touched; a failed delete
stops before the project row and the next run retries); `ReleaseProject`
(for projects deleted before deletes released); finally the
project row (cascading the rest) with the `project.purged` audit entry. Tree
reads resolve a bare (kept) directory node to the oldest content node with the
same hash in any project, but every project also wrote its own content node
for every hash it keeps, so purging one project only moves the lookup to the
next copy (`TestPurgeExpired_RemovesTheProjectForGood`). Postgres `000017_project_purge` adds
the indexes the commit deletes need (every foreign key into `commits(id)`,
`commits(project_id)`).

Flow for binary file locks (`nipa lock <path> [--branch]`, `nipa unlock <path>`,
`nipa lock list`): binary changes are mandatory-lock gated. `FileLock.Acquire`
resolves the scope from the branch — the default branch is a project-global lock
(`file_locks.branch_id NULL`), any other branch a lock of that branch — and
rejects a path already covered (exact or directory prefix, `domain.PrefixCovers`)
by another holder; the same holder is idempotent. `Push.Push` classifies the
touched binaries against the head tree (`headBinaryPaths`): tracked binaries
being modified or removed must be covered by the pusher's lock (409 `binary file
%q requires a lock`), while new binary files only conflict with someone else's
covering lock (409 `%q is locked by <holder>`) — adding a brand-new asset needs
no lock unless a directory or pre-emptive lock guards it. Acquiring needs write on the path itself, and on `nipad-ee` grants run in a
transaction holding a per-project advisory lock (`FileLock.WithSerializer`,
covering both `Acquire` and the merge-request lock path; `dbtx.WithinTx` joins
a caller's transaction) so overlapping server processes cannot grant
overlapping locks. Binary
classification is forced server-side for known asset extensions
(`markLockableBinaries`, the client flag can only add). `EnsureLocks` enforces
both lists in the target scope; after `ApplyPush`, `ReleaseLanded` drops the
pusher's own exact-path, non-request locks while directory locks span the
editing pass and stay. Client side, a lock this client takes is also pinned
locally (`usecase.LockPins`, used by `FileLock.Lock` and the daemon's
`ProxyLockFile` through `RepoOps.Pins`, after the server granted the lock):
the path goes into `pinned_paths` and the raw snapshot files it covers are
captured with `ensureSnapshotContent`, so offline compare and restore keep the
old version while the file is edited; a pin or capture failure is a
`FileLock.Warning` (`nipa lock` prints `warning: ...`, the daemon fills
`ProxyLockFileResponse.warning`) and never undoes the lock. Unlock unpins and
prunes (a local unpin failure is only logged: the server lock is already
gone); a successful push drops the exact-path pins among the pushed and
removed paths (`landedPins`, no DB write without one; directory pins stay,
like `ReleaseLanded`). Pins are a best-effort cache hint keyed by path only,
not by lock scope: the same path locked on two branches (or held by a merge
request) shares one pin, and a push on either branch drops it while the other
lock is still held. Locks taken elsewhere are not pinned either; in both cases
reads use the missing-content fallback (download when online). Merge requests acquire locks for their changed binary
paths at creation (re-checked and topped up at merge — `branchMerger.
BinaryChangesBetween` is the permission-filter-free three-dot enumeration —
accepting locks held by the request owner so an admin can merge on their
behalf), release them on merge/close, and re-acquire on reopen. Creation writes
the request row and its locks in one transaction through
`dbtx.Transactor.WithinTx` (repositories built with `dbtx.New` resolve the
transaction from the context), so a lock failure rolls the row back. Plain
`FastForward` enforces/releases
via `BinaryLockPlan` (required vs checked paths); `Branch.Delete` releases the
branch's scoped locks (soft delete ⇒ no FK cascade). The `/locks` REST routes,
`LockFile`/`UnlockFile`/`ListFileLocks` RPCs and the web Locks page expose
acquire/release/list.
Release requests (`file_lock_requests`: lock, requester, message, `created_at` = last
time the holder was notified; sqlite `000023`, postgres `000008`, unique per
(lock, requester); sqlite drops them through the `file_lock_requests_cleanup`
trigger because the server connection runs without foreign keys, postgres
through `ON DELETE CASCADE`): `FileLock.RequestRelease(projectID, lockID,
message)` needs project read and read on the lock's path (otherwise 404),
refuses the holder (400 `you hold this lock`) and messages over 500
characters, creates the row or updates the message, and only emits when the
row is new or the last notification is at least `LockRequestCooldown` (24 h)
old. `HookEmitter.EmitLockReleaseRequested` queues the `lock.release_requested`
webhook (`webhook.LockPayload`) and, through the optional
`lockRequestNotifier` on the email notifier (`NotifyLockRequest`, honouring
`notify_email`), emails the holder; failures only log. `FileLock.List` fills
`Requests` for the visible locks, so every reader sees them. REST `POST
.../locks/{id}/requests` (`api_user` rate limit like every route), gRPC
`RequestFileLockRelease`, `FileLockDetail.requests`, `nipa lock request <path>
[-m] [--branch]` (`FileLock.RequestRelease` picks the clone branch's lock over
the global one, `lock list --json` carries `requests`), daemon
`ProxyLockRequestRelease` and the `lock_requested` event (`WatchEvents` tracks
`id@requested_at` of the caller's own locks), the desktop "Ask to release" and
the SPA Locks page button.

Locks may expire: `file_locks.expires_at` (NULL = permanent) is set from an
optional TTL (`LockFileRequest.ttl_seconds`, REST `ttl_seconds`, `nipa lock
--ttl 2h`, client `LockOptions{Branch, TTL}`, usecase `LockTTL`/
`LockTTLSeconds`, 1m..7d else 400). `Get`/`ListProject` filter expired rows
with a `now` passed from Go (`FileLock.WithClock` seam), and `Acquire` and
`ensureMergeRequestLocks` purge them (`DeleteExpired`) inside the serialized
section first, since expired rows still occupy the unique indexes. A re-lock
with a TTL by the holder renews it (`SetExpiry`; permanent covering directory
locks and MR locks are left alone), without a TTL the expiry is unchanged; MR
locks never expire and conflict messages name the expiry. Purges are not
audited, and `WatchEvents` reports an expired lock as `lock_released`.

Flow for merge request reviews: a review is one decision per reviewer per source
head round (`approved`/`changes_requested`/`commented`); a review for an older
head is stale and stops counting, and the latest per reviewer+head wins.
Submitting a review can carry inline comments that become anchored threads
(`file_path` empty = top-level conversation; otherwise `old_line`/`new_line`
must be a line the current diff shows; a file over `diff.DefaultBudget` has
no hunks, so a line comment on it is a user error asking for a top-level
comment instead). `POST .../reviews` on your own request
is rejected; a project writer can `POST .../reviews/{id}/dismiss` (kept in
history, `dismissed_reason=new_commits|manual`) while a reviewer can `DELETE`
their own; dismissing leaves comment threads intact (`review_id` FK is
`ON DELETE SET NULL`). A thread anchored to a line the new head no longer shows
is outdated (top-level threads never are). Review requests are answered by that
reviewer's next review and re-requesting keeps the original requester. Every
push to the source branch dismisses decisions for the old head and appends a
`pushed` timeline event: `Push` calls `usecase.Push.WithReviews`, which runs
after the apply succeeded and only logs bookkeeping failures. The timeline
events carry a `subject` actor (e.g. the requested reviewer). REST routes live
in `internal/http/api/merge_request_review.go`, the matching RPCs in
`internal/grpc/server/merge_request_review.go`; MR list/detail responses carry
the live `review` summary and the SPA renders a tabbed MR page (Conversation /
Commits / File changes, `?tab=`). The Commits tab is served by
`MergeRequest.Commits`, a first-parent `CommitLogUntil` walk (stop = live merge
base, authors joined) exposed at `GET .../merge-requests/{id}/commits`. The
diff is side-by-side by default with a Unified/Split toggle and floating inline
thread cards
(`web/src/components/repo/DiffView.tsx` + `ThreadCard.tsx`, reused by the
commit page).

Merge is review-gated: `MergeRequest.WithReview` attaches the review usecase
(the nil seam disables the gate, like file locks/hooks), and `check()` fills
`Mergeability.BlockedBy` — live `changes_requested` always blocks, and a target
branch's `required_approvals` (new `branches.required_approvals` column, set
through `SetBranchProtection` / `PUT .../branches/{name}/protection` with an
optional `required_approvals` that is kept when absent) must be met by live,
non-stale approvals. `Merge` refuses blocked requests with a 409. The same
review seam writes the lifecycle timeline events (`opened` inside the Create
transaction; `merged` with the landed commit id+hash, `closed`, `reopened`
log-only after the change landed), so the SPA's timeline renders them. The MR
usecase's `AppendEvent` path requires the review repository to be
transaction-aware (`dbtx.New`), which is why
`NewMergeRequestReviewRepository` wraps its DB handle. gRPC carries the same
surface: `GetMergeRequest` (detail + mergeability + live review summary),
`ReopenMergeRequest`, `CheckMergeRequest`,
`ListMergeRequestCommits` (reuses `CommitLogEntry`),
`GetMergeRequestDiff` (new `DiffFileDetail`/`DiffHunkDetail`/`DiffLineDetail`
messages mirroring the REST diff model; clients read it through the
server-streaming `StreamMergeRequestDiff`, ~1 MiB `MergeRequestDiffPart`s,
a file whose patch and hunks exceed one part is sent without them and
`too_large`; `diffFileToPB` and the REST `toDiffFileResponse` also set
`too_large` (REST `too_large`) without diffing when a file is over
`diff.DefaultBudget`, with estimated counts flagged `counts_approximate`
(`nipa mr diff` prints `+~N -~M`; the SPA shows a "Diff too large to display"
banner and `~` counts). It is shown as "diff too large to show" by `nipa mr diff`, MCP
`truncated` and the AI prompt; an older server answers `Unimplemented` with an
upgrade hint), `MergeabilityDetail.blocked_by`,
`MergeRequestDetail.review`/`MergeRequestDetail.draft` (populated by
`ListMergeRequests` via `AttachSummaries`), and
`Branch.required_approvals`/`Branch.dismiss_stale_approvals`.

Draft requests: `merge_requests.is_draft` blocks `Merge` through
`check()`'s `blocked_by: "draft"`; `SetDraft` (author or project admin, open
requests only) toggles it, marking ready emits the `ready_for_review` timeline
event plus the `mr.ready_for_review` webhook, and the list takes a `draft`
filter (the CLI's `--status draft` maps to open+draft). A WIP/Draft title
prefix (`wip:`, `draft:`, `[wip]`, ...) auto-drafts on create and on rename,
and removing the prefix from a title-drafted request marks it ready. The SPA
marks drafts in the list, the page header, the edit dialog and the merge box;
the CLI adds `mr create --draft [--reviewer <id>] [--assignee <id>]`, `mr update --draft=false` and
`mr ready <number>`.
`SetBranchProtection` carries `dismiss_stale_approvals` (default on; off
carries live decisions onto the new head through `CarryOverReviews` instead of
dismissing them), `require_status_checks` plus required check names, and named
`required_reviewers` whose live approval the review gate demands
(`blocked_by: "required_reviewers"`). `Branch.Delete` refuses protected
branches (409) until they are unprotected.
The protection lists live in child tables (`branches_required_reviewers`,
`branches_required_checks`) and are not part of a branch row: the repository's
single-branch getters (`GetBranchByName`, `GetByProjectIDAndID`,
`GetDefaultBranch`) never read them, so push/manifest/update branch resolution
pays nothing for them. `Branch.ListBranches` attaches them for the whole page
with `RequiredReviewersByBranches` / `RequiredChecksByBranches` (one statement
each per 500 branch ids, keyed by branch id, same per-branch order as the
single-branch `RequiredReviewers` / `RequiredChecks`), so a listing costs three
statements however many branches it returns; never load them per listed
branch. The single-branch loaders stay for `SetProtection` and the merge gates
(`reviewBlockedBy`, `MergeRequestCheck.BlockedBy`), which read one branch.

Status checks: `merge_request_checks` rows are keyed by (request, head commit,
name) and written by `MergeRequestCheck.Report` (`POST .../checks`, gRPC
`ReportMergeRequestCheck`, `nipa mr check [--commit <id>]`). A report must name
the source head it was started for (`head_commit_id`; the CLI defaults to the
commit the working copy is pinned to, never the server's current head); a moved head is a 409, and the request author cannot report
when the target requires status checks; a target branch with
`require_status_checks` blocks merging (`blocked_by: "status_checks"`) until
every required name succeeded for the current source head — a push starts a
clean slate. `List`/`nipa mr checks` return the head's checks; reporting emits
`mr.check_reported`.

Create takes `usecase.CreateMergeRequestInput`; optional `ReviewerIDs`/
`AssigneeIDs` (REST `reviewer_ids`/`assignee_ids`, gRPC fields 7/8, SPA/desktop
create forms, MCP `reviewers`/`assignees`) need project write, are deduped and
validated like `SetAssignees` (self review rejected, nil review seam = 400) and
are written in the create transaction after the `opened` event (review
requests + `review_requested` events, no separate webhook), so only
`mr.created` fires and they get the "opened" email.

Assignees: `merge_request_assignees` (base-set through
`SetAssignees` / `POST .../assignees` / gRPC `SetMergeRequestAssignees` /
`nipa mr assign`, project-write gated, ids validated) attach to list and get
payloads and drive the list's `assignee` filter; the SPA has a sidebar picker
and a list filter. The list also takes a free-text `search` (title/description
LIKE; CLI `--search`).

Merge strategies: `Merge` takes a `strategy` (`ff` default, `merge`, `squash`,
`rebase`) and `delete_source`. `Branch.MergeForMergeRequest`
(`internal/usecase/merge_strategies.go`) reuses the hoisted `internal/merge`
three-way engine (the former `internal/client/merge`): `replayMerge` runs one
`mergeStep` per landed commit (one for merge/squash, one per replayed commit
for rebase), each reading the unfiltered base, target and source trees only
at the paths where base and source differ (`mergeInputs`, see "Tree
comparisons" below), materializes taken files and diff3 text merges
(new content stored through the `Chunk` usecase via `WithChunkUploader`), and
writes the resulting tree and commit through `PushRepository.ApplyPushAll` —
one transaction for the whole rebase chain (`WithMergeCommitter`). Conflicts
return a 409 naming the paths and nothing lands; `behind_target` only blocks
`ff` and the review gate still applies to it (an objection or missing approval
blocks a diverged source too), while an ancestor source is `up_to_date`; rebase
walks the source first-parent history oldest-first, stopping at any commit the
base already contains, so a source that merged the target does not replay the
shared history (`rebaseCommitLimit`). Squash uses the request title and creator
as author;
rebase keeps each original commit's author and message. The target branch stays
protection-aware (admin required) and merged-source deletion is best-effort
(warn on failure). The SPA merge box picks the strategy plus a delete-source
checkbox; the CLI adds `mr merge --strategy <ff|merge|squash|rebase>
[--delete-source]`.

Tree comparisons (`compareTrees`, `internal/usecase/tree_compare.go`): every
server path that compares commit trees goes through one walk: the merge
request diff and its review anchoring (`TreeDiffBetween`), the commit diff and
compare endpoints (`CommitDiff`), `commitChanges` (fast-forward write checks,
`BinaryChangesBetween`/`BinaryLockPlan` for the merge request lock gate) and
the merge strategies (`mergeInputs`). It takes the root nodes of two or three
trees (nil = empty tree), a `treeView` (read filter + sparse set, applied like
a manifest load) and the deciding trees, and walks them level by level: each
level is one `ListFileMetaByTrees` and one `ListTreeChildrenByTrees` over the
differing directories of every tree (`readTreeLevel`, shared with the delta
manifest walk), a child directory stored with the same non-zero hash on every
deciding tree is skipped unread, and one `ListChunksByFiles` at the end reads
chunk lists for the reported files only. A path is reported when the deciding
trees do not all hold a file there with the same hash and raw mode (the
equality of `diff.Compare` and `merge.ThreeWay`); the other trees ride along
with their file at that path. Skipping by stored hash is exact although a tree
hash covers names, file hashes and mode classes only: reads resolve every node
to the oldest content node of its hash, so a commit that only changes a raw
mode within its class (0o644 -> 0o664) or a binary flag writes a directory
whose rows are never read, the full manifests show no difference either, and
a directory that changed for another reason shows its own rows
(`TestCompareTrees_HashUncoveredFields`). The merge strategies need only the
paths where base and source differ: `merge.ThreeWay` changes nothing and
raises no conflict where theirs equals the base, so `mergeState` holds the
target head's files at those paths only and `mergeDelta`/`ensureMergedWrites`
over it give the full-tree result; a rebase seeds each step's target files
from the walk unless an earlier step already holds the path. The merge request
paths that only need the merge base commit (create, detail, check, commits,
diff, lock re-check, review anchoring) use `GetMergeBaseCommits`; until then
each of them loaded the whole merge base manifest and dropped it, which was
nearly all of a merge request diff's cost. The `GetMergeBase` RPC still
returns the tree for client merges. Old implementations stay as test oracles
(`changedTreeEntriesReference`, `replayMergeReference`); the property tests
are `usecase/tree_compare_property_test.go` (in-memory trees that resolve by
hash like the database, raw-mode and binary-only changes, file/folder swaps,
text merges, unrelated histories) and `e2e/tree_compare_test.go` (deltaGen
histories on the real server, the six read-rule sets, every commit pair, the
merge request diff per filter); `e2e/merge_request_cost_test.go` pins the
reads. Measured with `make bench-mr files=100000` (SQLite, 1,676 directories,
20 files changed, median of 5): MR diff 525 ms -> 11 ms (208k -> 4.4k rows),
check/detail/commits ~500 ms -> ~1 ms (no tree read), create 527 -> 12 ms,
merge/squash/rebase 2.43 s -> 0.13 s (817k -> 13k rows, 1.1 GB -> 20 MB
allocated; the rest is `buildNewTree` and the write), ff 548 -> 23 ms. On
postgres + MinIO (`make bench-mr-ee files=100000`): MR diff 692 -> 56 ms
(the rest is mostly reading the changed text from S3), check/detail 417 -> 4
ms, create 689 -> 32 ms, ff 952 -> 68 ms, merge/squash/rebase 2.46 s -> 0.5 s.

MR lists paginate by number: `GET .../merge-requests` takes
`status/author/source/target/draft/assignee/search/after/limit` and returns
`{merge_requests, next_cursor}` (the cursor is the last number of a full page;
gRPC uses `ListMergeRequestsRequest.after_number`/`ListMergeRequestsResponse.
next_cursor`). The handlers over-fetch one row, so `next_cursor` only appears
when a next page really exists; changing filters resets the cursor. Review
activity is webhook-visible through the same MR-shaped payload as the lifecycle
events: `mr.review_submitted`, `mr.review_dismissed`, `mr.review_requested`,
`mr.review_request_removed`, `mr.comment_created` (new comments only) and
`mr.check_reported`. The
CLI mirrors the surface under `nipa mr`: `create --draft`, `view`, `reopen`,
`ready`, `assign <n> <user-id>...`, `review --approve|--request-changes -m`,
`comments`, `comment [-m]
[--file --new-line/--old-line]`, `reply <number> <thread-id>`, `resolve
<number> <thread-id> [--unresolve]`, `timeline`, `requests`,
`request-review <number> <user-id>`, `unrequest-review`, `diff`, `checks <n>`,
`check <n> --name --state [--url]`,
`merge --strategy/--delete-source`, and `list
--author/--source/--target/--assignee/--search/--after/--status draft`.


## Path change index (per-path history, blame)

`Branch.PathCommitLog` (REST `GET …/commits?path=`, gRPC `GetCommitLog` with
`path`: blame's server step and the web UI file and folder history) lists the
commits of a first-parent walk (at most `maxPathHistoryScan` = 10,000 commits
from the branch head or `start`) that changed a file or folder, newest first.
It used to compare the path's hash between every walked commit and the next
older one (about five tree reads per commit, a whole folder subtree per
commit for folder history); it now reads `commit_path_changes`
(`path_changes.go`, queries in `path_change.sql` of both dialects).

- **Rows.** Per commit, the paths whose state differs from its first parent:
  kind 1 a file appeared, disappeared or changed hash; kind 2 a file kept its
  hash and changed its mode class (changes the folders above it, not the
  file's own history); kind 3 a folder (visible, non-empty) appeared or
  disappeared. Merge commits are compared with their first parent only (as
  the scan did), so a merge commit lists everything the merged branch
  brought. A root commit has no rows: the history lists the walk's root
  commit whenever the walk reaches it, as the scan always did, so the first
  push of a 100,000-file tree writes nothing. A marker row in
  `commit_path_index` says a commit's rows are complete (an empty commit has
  a marker and no rows). Both tables cascade with `commits`, which the
  enterprise project purge deletes in batches.
- **Writers.** `buildNewTree` records, while it rebuilds the touched
  directories, the base and built state of every pushed or removed file and
  the presence of every rebuilt directory (`treeChanges`), with no extra read;
  `buildApplyRequest` turns that into `ApplyPushRequest.PathChanges` with
  `IndexPaths`, and the repositories' `insertCommit` (the only place a commit
  row is inserted, under `ApplyPush`/`ApplyPushAll`/`ApplyImport`) writes rows
  and marker in the commit's transaction. That covers push (incl. pushed
  merge commits and revert, which is a push), git import, and the merge,
  squash and rebase strategies; fast-forward, branches and tags write no
  commit. Every rebase step is built on the target head, so its later commits
  get `root.changes.since(previous step's changes)`: the difference between
  two builds on the same base. A request without `IndexPaths` (a writer that
  did not compute its changes) leaves the commit unmarked, which is safe.
- **Unindexed commits.** Each read first lists the unmarked commits of its
  walk with their walk depth, newest first (`PathChangeUnindexed`, one
  statement), and indexes them from their stored trees (`treePathChanges`:
  the `compareTrees` walk with no filter, which also reports one-sided
  folders, `walkCompare.dirsToggled`) incrementally
  (`indexedPathCommitLog`): in batches of 100, 200, 400 ... capped at 1,600
  commits, one write transaction per batch (`RecordPathChanges` takes a batch
  of `CommitPathChanges` and writes rows and markers idempotently, `ON
  CONFLICT DO NOTHING`, in walk order with each commit's rows sorted, so two
  concurrent first readers store the same rows and take locks in the same
  order). Before each batch the read asks the walk cut at the next unmarked
  commit's depth (`ScanLimit = depth`, every commit in it complete) and
  answers from it when it already yields the page (the restricted path
  included, which filters the cut's candidates); a short page means older
  commits may belong to it, so the batch is indexed and the next cut tried.
  The cut is exact because entries come in walk order and `PathChangeLog`
  lists a "root" only when it has no first parent, never the last commit of a
  window `ScanLimit` truncated. So a page near the head of a 10,000-commit
  pre-index history indexes 100 commits, and only a path that changed rarely
  (or never) indexes deep. Databases from before migration `000031`/`000022`
  (e.g. the load test's) are indexed this way by the history reads over them,
  once per commit; a fully indexed walk costs the one lookup plus the query.
  The equivalence tests drop the index and check the rows a read computes
  equal the rows the writers stored (`TestPathCommitLog_MatchesScan`) and
  that pages answered from a partly indexed walk (fresh, sequential, and
  with a gap) equal the fully indexed pages for an admin and a restricted
  reader, including a rarely changed path that forces indexing deep
  (`TestPathCommitLog_PartialIndexMatchesFull`).
- **Reads.** An unrestricted reader (`PathFilter.Unrestricted`) costs one
  statement (`PathChangeLog`): the recursive first-parent walk keeps a commit
  when it is the root or has a row at the path (other than kind 2) or below it,
  probed as the primary key ranges `path = p` and `[p/, p0)` per walked commit
  (any row for the whole tree). Postgres stores `path` with `COLLATE "C"` so
  the range is bytewise whatever the database collation. A path-restricted
  reader gets the same candidates and then their rows (`PathChangeRows`, in
  batches until the limit is met); a commit counts when a row is visible the
  way a filtered manifest load sees it (`visiblePathChange`: at the path a
  readable file or a folder appearing/disappearing, below it a readable file
  under descendable folders), so hidden paths never surface and a folder
  whose content is hidden still shows appearing, exactly as the scan did.
  `TestPathCommitLog_StatementCountIsConstant` (sqlite and postgres) pins an
  unrestricted read at three statements (branch, unindexed check, log).
- **Oracle.** The scan is kept as test-only `PathCommitLogScan`
  (`path_history_oracle_test.go`); `TestPathCommitLog_MatchesScan` builds
  random histories through the real push and merge usecases (edits, renames,
  deletions and re-adds, folder deletions, file/folder swaps, mode flips,
  reverts, identical re-pushes, side branches landed by merge, squash,
  multi-commit rebase, fast-forward and pushed merge commits) and compares
  every path, several starts and limits, for an admin and two path-restricted
  readers, before and after dropping the index.
- **Behaviour change.** The walk cap went from 500 to 10,000 commits, so a
  history longer than 500 commits now lists older changes and the root commit
  the scan cut off; within 500 commits the output is the scan's. An empty
  directory node stored with the empty-tree hash (which pushes never write)
  counted as present for the scan and is absent for the index.
  `TreeAtWithHistory` (the latest commit per entry of a folder listing) still
  compares trees over its 50-commit window.
- **Cost.** `make bench-blame files=100000` / `make bench-blame-ee
  files=100000` (`TestEndToEnd_BlameScale`, `TestEnterpriseBlameScale`: 500
  one-file commits, the blamed file changed in every 25th) time the file and
  folder history, the first read over an unindexed history, and a 20-file
  push and merge with the rows they wrote. Measured A/B at 100,000 files
  (median of 5, same machine back to back): SQLite blame step 335 -> 12 ms
  (2,501 -> 2 repository statements after resolving the branch), folder
  `d00` 10.0 s -> 22 ms, `d00/s00` 511 -> 13 ms; postgres 358 -> 39 ms, folder
  `d00` 12.2 s -> 38 ms, `d00/s00` 4.1 s -> 38 ms. The first read over 500
  unindexed commits costs 0.56 s (SQLite) / 1.4 s (postgres), once. A 20-file
  push or merge writes 20 rows; its time stayed within run-to-run noise.

## Everyday mix cost (postgres)

`make bench-everyday-ee` (`ee/e2e/bench_everyday_test.go`, see
`operations.md`) drives the load test's everyday mix through the real client
usecases and attributes postgres time to statements and operations with
`pg_stat_statements`. Findings at 100,000 files on 1,676 directories (25 top
folders of 66 leaves), postgres capped at 4 CPUs:

- **File reads of a folder of folders grew with every push.** A push writes a
  `tree_nodes` row for every directory it rebuilds and for every sibling
  directory a rebuilt one keeps (`KeepDirs`), all sharing the kept
  directory's hash. The files reads (`FileListByTree`, `FileListByTrees`,
  `ChunkListByTree`) resolved a node to "the oldest node of its hash that owns
  files", so for a directory with no files of its own (the root, a folder of
  folders) they probed every node of the hash: ~10,000 nodes, 33,600 buffers
  and 32 ms for one top-level folder after ~40,000 pushes, and the read is in
  every manifest, sparse clone, switch and push. They now resolve like the
  children reads, by files or children (same hash, same content, so the
  result is the same) and stop at the oldest node: 55 buffers. Pinned by
  `TestFileReads_FolderOfFoldersCostDoesNotGrowWithPushes` (postgres, buffers
  of the recorded statements under `EXPLAIN (ANALYZE, BUFFERS)`).
- **Tree nodes were one `INSERT` each.** A one-file push into that tree writes
  92 node rows (root, 25 top folders, 66 leaves), a 20-file push ~1,000; now
  one statement per tree level (`pushbatch.InsertNodes`, see `protocol.md`).
  Postgres, one-file push alone: 428 -> 339 statements (the rest are
  foreign-key checks inside the statements), 12.4 -> 8.9 ms postgres CPU.
- **Measured A/B** (same database, back to back, ~42,000-48,000 commits and
  ~4 M tree nodes, `log -n 50`): 32 clients 28.1 -> 54.7 loops/s, postgres
  CPU 3.99 (saturated) -> 2.44 cores, database time per loop 308 -> 35 ms,
  push p50 399 -> 137 ms, clone p50 191 -> 153 ms; 8 clients 37.5 -> 49.8
  loops/s, postgres CPU per loop 88 -> 34 ms. Alone: switch 13.6 -> 1.5 ms and
  sparse clone 14.8 -> 2.3 ms of database time. On a fresh 3,000-commit
  database (full `nipa log`) 32 clients went 41.1 -> 44.8 loops/s and 88 ->
  67 ms postgres CPU per loop; the file read growth had not set in yet.
- **What grows with what.** Table size alone (10x tree nodes and files at the
  same branch depth) left per-operation database time flat. History depth on
  the branch only matters to `nipa log` without `-n`, which pages through the
  whole first-parent chain (500 commits, ~2.2 ms of database time and ~1 ms
  of server CPU per page): 25 ms at 3,000 commits, 220 ms at 29,000, and then
  50-80% of all database time of the mix. The number of pushes made the
  folder file reads above grow until they were fixed. Concurrency raised
  postgres CPU per loop by 30-60% from 8 to 32 clients at the same work.
- **Left as decisions** (not changed): planning is 15-35% of database time,
  because the `= ANY($1::bigint[])` tree reads are re-planned on every call
  (the generic plan's estimate of 10 array elements loses to the custom plan
  for 1-3 ids); `plan_cache_mode=force_generic_plan` on the pool removed it
  (32 clients: 35 -> 22 ms database time and 45 -> 32 ms postgres CPU per
  loop) but applies to every statement. `nipa log` reading the full history
  by default. Every RPC reads the user, the organisation and the project
  (3 of ~6 statements of a small RPC). A push rewrites every file row and
  chunk link of each directory it rebuilds (63 files and links for a
  one-file push into a 63-file leaf, ~2.2 ms) and a node row per kept
  sibling directory, which is what grows `tree_nodes` by ~92 rows per push;
  sharing unchanged rows needs a schema change. A sparse working copy
  re-fetches its manifest after every push.

## Directory listing format (groundwork, not used by storage yet)

`internal/repository/treelisting` is the binary encoding of one directory's
entries, the planned content of a `trees.entries` column (one immutable row
per distinct directory content, shared ids: a sub-directory entry carries the
child tree id, a file entry a content id). Nothing reads or writes it yet;
storage is still `tree_nodes` / `files` / `file_chunks`. It is pure (imports
`internal/domain` only) so both dialects share it.

- **Layout v1** (full byte layout in the package doc): version byte `0x01`,
  uvarint count, entries sorted bytewise by name, then a restart table of
  little-endian uint32 offsets. An entry is a tag byte (kind, binary flag,
  encoding code: `raw` 0, `zstd` 1, other spelled out), a front-coded name
  (shared prefix length + suffix), mode, id, 32-byte hash and, for files,
  size. Every 16th entry restarts the front coding and is indexed, so `Find`
  binary-searches restart names and decodes at most 16 entries.
- **Invariants and strictness.** Names non-empty, no `/`, strictly increasing
  (files and directories together); minimal varints; ids, sizes and modes
  non-negative int64. The encoding is canonical (decode then encode gives the
  same bytes), decode rejects anything else with `ErrCorrupt`, never panics
  and never sizes an allocation from an unchecked length (`FuzzDecode`). An
  unknown version byte is `*UnsupportedVersionError`. The codec owns only
  structure; semantic name rules (`domain.ValidatePathSegment`, case folding)
  stay with push validation, so every tree stored today is representable.
- **Not the tree hash.** `internal/treehash` stays the authority; a listing
  holds everything it covers plus what readers return beyond it (raw mode,
  size, binary flag, encoding).
- **Compatibility.** Version 1 is frozen and pinned by
  `testdata/v1.hex`; a new layout (e.g. paged listings for huge directories)
  is a new version byte.
- **Cost** (prototype mix, `go test -bench . ./internal/repository/treelisting`):
  ~51 bytes per entry, of which ~0.6 is the restart index; encode ~3 us /
  0.4 ms / 3.9 ms and decode ~6 us / 0.85 ms / 6.3 ms for 70 / 10,000 /
  100,000 entries; `Find` 0.5 / 1.0 / 1.4 us against 6 us / 0.8 ms / 7 ms for
  a full decode and search.
