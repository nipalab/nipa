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

Externals boundary (`checkExternals` in `usecase/push_externals.go`,
docs/EXTERNALS.md 4.9.1): after `buildNewTree`, before the write, pushes and
the merge/squash/rebase strategies (not git import: replayed foreign history
must stay importable) parse the new root's `.nipaexternals` and refuse a
malformed or over-64-KiB pushed file (400, the parser's
`.nipaexternals:<line>: <msg>`) and any written path at or below a declared
external, compared ignoring case (`domain.FoldPath`, `strings.EqualFold`
semantics with simple Unicode folding, so `Vendor/Ext/x` is inside
`vendor/ext` and `vendor/extfoo` is not; the set is keyed by the fold, still
one lookup per ancestor, no statement) (400 `path "<p>" is inside external
"<ext>" declared in .nipaexternals`, `<ext>` as declared; merges reword both
as a 409 `cannot merge: ...`).
Removals pass. The root build notes the root listing's `.nipaexternals`
entry and whether the change writes or removes it (`externalsRoot`), so a
tree without the file costs nothing more; the base file costs one
`ListChunksByFiles` plus its chunk reads (only when the push writes
something), a pushed one only its chunk reads through the pack-aware
`ProjectChunkReader` (`Push.WithContentReader`). A text-merged file is not
recorded yet when the merge checks it, so `mergeState.texts` keeps its
bytes. A stored file that does not parse or is oversized declares nothing.
The matching is one set lookup per ancestor of each written path. A push
that writes or removes the file also fills `PushEvent.Externals`, the
webhook's `externals_changed` (`diffExternals` over the old and new file).

Externals in the browser (`usecase/browser_externals.go`, docs/EXTERNALS.md
4.9.2): `Branch.TreeListing` (REST tree listing; `TreeAt` keeps its old
reads for gRPC) adds the externals declared in the listed folder and
`Inside` for a path at or below one (200 instead of 404).
`Branch.ExternalsChanges` turns the `.nipaexternals` change of a computed
diff (commit or MR) into `externals_changed` with the target resolved and,
for a readable commit-to-commit bump, up to 50 commits (`CommitLogUntil`).
Targets resolve through `WithExternalProjects` (the `Common` usecase) and
`HasProjectAccess(read)` on the target; absolute URLs count as this server
for the request's host and `Config.PublicHosts` (`WithServerHosts`).
Parsed files are cached per process by content hash (`externalsCache`, 256
entries, cleared when full). Without the file, a listing sends the same
statements as `TreeAt` (`TestTreeListing_ExternalsCost`).

Tree invariant (`treeBuilder.build` in `usecase/push.go`): a directory never
holds a name both as a file and as a subdirectory. `buildNewTree` is the only
producer of a tree to store (push, the merge/squash/rebase strategies, git
import; fast-forward, tags, branches and revert-as-push store no tree of their
own, there is no REST write path and shelves are client-side), so the check
sits where a rebuilt directory's pushed files meet its subdirectories
(rebuilt `Children` and the base listing's untouched entries, `keptDirs`):
one map lookup per pushed name and per rebuilt subdirectory while the base
listing is walked once anyway, no query, nothing for untouched
directories. Any clash refuses the whole change before `ApplyPush` with a 400
(`newTreeClashError`, cause `*treeClashError`) that names each path and how it
clashes (file written over a folder that keeps files, files written below a
file that stays, both written at once, or already both in the base commit) and
says to stage the deletions too. It is refused, not repaired: dropping the
folder would delete files nobody asked to delete. The merge strategies reword
it as a 409 conflict (`mergeTreeClash`: "merge conflicts in <paths>: one branch
has the path as a file, the other as a folder"); `merge.ThreeWay` itself still
has no file/folder conflict, so the mergeability check does not predict it.
A subdirectory built twice is an internal error. A commit stored before the
check (`files f JOIN tree_nodes t ON t.parent_tree_id = f.tree_id AND t.name =
f.name` found them; a listing cannot hold one, so the conversion refused
them) blocks only pushes that rebuild the damaged directory without deleting
the file or the folder's content (`noteDamagedBase`); the deletion repairs
it. Tests: `usecase/push_tree_clash_test.go`,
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

Windows names: `noteNameCollisions` also records the new names Windows cannot
store (`domain.UnportableReason`: `<>:"|?*` or a control character, a trailing
dot or space, a device name) in `treeBuilder.unportable`. Only `Push` refuses
them (`refuseUnportableNames`, a 400 starting with
`domain.UnportableNameMessage`), so a stored name can still be edited, added to
and deleted. Server-side merges and git import let them through, since they
bring names that are stored already; the import dry run warns
(`gitimport.WarnWindowsName`). A client on Windows leaves a stored one out of
its working copy (`client.md`, "Names Windows cannot store"). Tests: `usecase/push_portable_test.go`,
`e2e/push_name_collision_test.go`.

Branch creation (`usecase.Branch.CreateBranch`) always forks from a commit:
an explicit `CommitID`/`CommitHash`, a named base branch's head, or the default
branch's head. A base branch with no commits is refused with a 409
(`cannot create branch from empty branch "<name>"`), and a project without a
default branch with a 404, so a new project's first commit lands by pushing
directly to its default branch before branching.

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
`hint`, comma-joined `scopes` `read`/`contents:read`/`checks:write`/`webhooks:write`,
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
required. `contents:read` (separate from the metadata-only `read`, neither
implies the other) covers REST `GET .../tree` and `.../blob` and the gRPC
path: `Interceptor.WithServiceTokens` (wired in `serverapp/run.go` and the
`internal/e2e` harness) sends a `Bearer nipa_st_...` to
`ServiceToken.Authenticate` only for the `serviceTokenRPCs` allowlist
(`internal/grpc/server/interceptor_service_token.go`, method → scope; every
listed method is a maintenance `read` class, checked by a test), with the
org/project of the request's `ProjectContext` (missing → PermissionDenied).
Any other RPC with a service token is PermissionDenied before anything is
authenticated; Authenticate's 403 maps to PermissionDenied, other client
errors to Unauthenticated, server errors to Internal. Unary calls authenticate
from `req`. The allowlisted server-streaming RPC (`StreamTreeManifest`) has no
request in the interceptor, so `serviceTokenStream` reads the single request
message itself (`newRequest` factory per method; client-streaming methods are
never allowlisted), authenticates it and only then calls the downstream
interceptors and the handler with the claims in the context; `prereadStream`
hands the buffered message to the handler's first `RecvMsg` (proto reset +
merge, type checked) and later reads go to the real stream. The maintenance
stream wrapper and the rate limiter therefore see an authenticated stream; the
gRPC rate limiter keys service tokens by `token:<id>` like REST. JWT
authentication is unchanged. The client side (`NIPA_SERVICE_TOKEN`) is in
`docs/internals/auth.md`.

Organization service tokens: `org_service_tokens` (sqlite `000036`, postgres
`000027`) mirrors the project table with `org_id`; same `nipa_st_` prefix and
`domain.ServiceToken` (`OrgID` set, `ProjectID` zero, `IsOrgToken`).
`CreateForOrg`/`ListForOrg`/`RevokeForOrg` need an org owner (`LockOrg`, 50
active per org, audited with the org id) over `GET/POST
/orgs/{org}/service-tokens` and `DELETE .../{id}`. `Authenticate` looks the
hash up in the project table, then the org table; an org token needs the
request's project to belong to its org and the creator to still be an org
owner (checked uncached; project admin is not enough). An empty `projectSlug`
means an org-level request, refused for project tokens: a `serviceTokenRoutes`
entry without `{project}` (only `GET /orgs/{org}/projects`, scope `read`) is
therefore org-token only. gRPC always requires a project.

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
commits in batches of `STORAGE_PURGE_BATCH_SIZE`, then the project's trees
and file contents by `project_id` (a content's delete cascades to its
`content_chunks`); `project_chunk_uploads` markers and the project's chunk rows
in batches (rows no `content_chunks` row lists any more; chunks belong to one
project); its objects with one prefix delete of `p/<project>/` in the
server's own store (`Purger.WithStore`, a `storage.ProjectDeleter`; skipped
for own-storage projects, whose bucket is never touched; a failed delete
stops before the project row and the next run retries); `ReleaseProject`
(for projects deleted before deletes released); finally the
project row (cascading the rest) with the `project.purged` audit entry. Trees,
contents and chunk rows are per project, so a purge never changes what
another project reads (`TestPurgeExpired_RemovesTheProjectForGood`,
`ee/treeconvert` `TestPurge_OnConvertedTrees`). Postgres `000017_project_purge` adds
the indexes the commit deletes need (every foreign key into `commits(id)`,
`commits(project_id)`).

Flow for binary file locks (`nipa lock <path> [--branch]`, `nipa unlock <path>`,
`nipa lock list`): binary changes are mandatory-lock gated. `FileLock.Acquire`
resolves the scope from the project's `lock_scope` setting
(`projects.settings` JSON, read once per call through the project repository;
a missing key = `global`, the default). In `global` scope every lock is
project-global (`file_locks.branch_id NULL`), the request's branch is ignored,
`EnsureLocks` checks every lock whatever the target branch, merge-request
locks are global too, and `ReleaseLanded` only releases when the change lands
on the default branch (a push to another branch keeps the pusher's locks);
a merge request that merges into the default branch also releases the author's
own exact-path non-request locks on the landed paths
(`FileLock.ReleaseMergedRequest`, replaces `ReleaseForMergeRequest` on the
merge path; close keeps using the latter). In `branch` scope (opt-in) the
default branch is a project-global lock and any other branch a lock of that
branch, and any push releases the pusher's locks. Either way `Acquire`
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
both lists in the target scope; `Project.SetLockScope` (REST `PATCH
/orgs/{org}/projects/{project}` with `lock_scope`, project admin or org owner)
calls `FileLock.SetLockScope`, which runs in the same serialized section as
`Acquire`: branch to global converts branch-scoped locks
(`ClearBranchScope`) and refuses with a 409 naming the paths when any would
collide (equal paths, or overlapping paths held by different users), global to
branch changes no lock; the change is audited as `project.lock_scope_changed`.
Settings writes are per key (`SetSetting`, allow-listed in
`domain.ProjectSettingKeys`; `json_set`/`jsonb_set`) so unknown keys survive.
Migrations `000035`/`000026_project_settings` add the column and convert
existing branch locks (colliding ones are deleted first). After `ApplyPush`, `ReleaseLanded` drops the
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
`notify_email` and skipping a holder who can no longer read the path), emails
the holder; failures only log. `FileLock.List` fills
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
shared history (`rebaseCommitLimit`); a replay whose tree equals the previous
landed tree (e.g. that merge commit) lands no commit instead of an empty one.
`merge` and `squash` likewise land nothing when the merged tree already equals
the target's (both sides made the same change). Squash uses the request title
and creator as author;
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

Diff contents (`Branch.diffChanges`, `internal/usecase/diff_contents.go`, used
by `diffRoots` for `TreeDiffBetween`/`CommitDiff`): after `diff.Compare` it
preloads every distinct non-binary changed side once (keyed by file hash +
encoding), after one `chunkPrefetcher.Prefetch` of all their chunks, with a
16-worker pool; chunks shared by several sides (old/new of a modified file)
are read once (`sharedChunks`). Each side is capped by `diff.LoadContentLimit`
at `DefaultBudget.MaxBytes` (limit+1 bytes, so every renderer still marks it
too large, with approximate counts); a capped side scores renames by chunk
overlap only. A failed side is unavailable; only a cancelled ctx fails the
request. Output equals `diff.TreeDiffEntries` otherwise
(`TestDiffChanges_MatchesTreeDiffEntries`).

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
folders of 66 leaves), postgres capped at 4 CPUs. The findings up to "Tree
storage on postgres" were measured on the old tree layout (`tree_nodes` /
`files` / `file_chunks`, dropped since; "Upgrading from before the tree
redesign" below) and are kept as the record of why the layout changed; the
tables after them measure the current one. Every figure up to and including
"Tree cache" was measured while the harness's `nipa log` read the full
history (then the CLI default) unless it says `log -n 50`; "Default `nipa
log`" at the end measures the CLI's 100-commit default:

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
  the branch only matters to a full-history `nipa log` (then the CLI
  default, now `--all`), which pages through the whole first-parent chain (500 commits, ~2.2 ms of database time and ~1 ms
  of server CPU per page): 25 ms at 3,000 commits, 220 ms at 29,000, and then
  50-80% of all database time of the mix. The number of pushes made the
  folder file reads above grow until they were fixed. Concurrency raised
  postgres CPU per loop by 30-60% from 8 to 32 clients at the same work.
- **Left as decisions** (not changed): planning is 15-35% of database time,
  because the `= ANY($1::bigint[])` tree reads are re-planned on every call
  (the generic plan's estimate of 10 array elements loses to the custom plan
  for 1-3 ids); `plan_cache_mode=force_generic_plan` on the pool removed it
  (32 clients: 35 -> 22 ms database time and 45 -> 32 ms postgres CPU per
  loop) but applies to every statement. (`nipa log` reading the full history
  by default was one of them; the CLI now shows the latest 100 commits
  unless `-n`/`--all` asks otherwise.) Every RPC reads the user, the organisation and the project
  (3 of ~6 statements of a small RPC). A push rewrites every file row and
  chunk link of each directory it rebuilds (63 files and links for a
  one-file push into a 63-file leaf, ~2.2 ms) and a node row per kept
  sibling directory, which is what grows `tree_nodes` by ~92 rows per push;
  sharing unchanged rows needs a schema change. A sparse working copy
  re-fetches its manifest after every push.

**Tree storage on postgres (immutable trees, "Tree storage" below).** Same
harness, `files=100000 history=3000`, the commit before and after, each on a
fresh database of one postgres 17 container (4 CPUs, `pg_stat_statements`):

| | old layout | trees |
| --- | --- | --- |
| tree rows after seed + 3,000 one-file pushes | 277,584 `tree_nodes` + 281,771 `files` | 10,673 `trees` + 102,999 `file_contents` |
| alone, db ms per op: manifest / switch / push / clone | 1.40 / 1.52 / 6.05 / 2.23 | 0.34 / 0.29 / 2.38 / 1.02 |
| alone, statements per push | 60 | 59 |
| 8 clients: loops/s, db time per loop, planning share | 42.7, 33.2 ms, 25.1% | 46.3, 21.3 ms, 5.8% |
| 32 clients: loops/s, db time per loop | 48.5, 50.5 ms | 51.0, 32.3 ms |
| 32 clients p50: push / clone / switch / manifest | 152 / 143 / 72 / 16.5 ms | 139 / 136 / 69 / 9.5 ms |

The hash-resolving reads (`TreeNodeListChildrenByTrees`, `FileListByTrees`,
`ChunkListByContentTrees`, ~33% of database time with their re-planning) are
gone; a listing read is a primary-key lookup (0.045 ms, 7 buffers). Full
`nipa log` (`CommitLog`) is now 63% of the mix's database time. Then a push
still upserted every file content of each rebuilt directory
(`FileContentUpsertMany`, 63 rows and ~0.65 ms for a one-file push into a
63-file leaf) because the request did not say which files were unchanged.

**Pushes send only the change ("Tree storage", "Writes").** Same harness and
container, `files=100000 history=3000`, the commit before and after, each on
a fresh database:

| | full rebuilt directories | changed entries only |
| --- | --- | --- |
| alone, db ms per op: manifest / switch / push / clone | 0.35 / 0.33 / 2.38 / 1.14 | 0.39 / 0.34 / 1.69 / 1.14 |
| alone, statements per push op (with its locks and manifest) | 59 | 56 |
| seed history: 2,999 one-file commits on main | 70.8 s | 40.2 s |
| 8 clients: loops/s, db time per loop, planning share | 44.4, 22.5 ms, 6.1% | 44.6, 20.9 ms, 6.8% |
| 32 clients: loops/s, db time per loop | 45.6, 33.0 ms | 49.3, 30.1 ms |
| 32 clients p50: push / clone / switch / manifest | 156 / 146 / 73 / 11.3 ms | 140 / 141 / 71 / 10.4 ms |

The push transaction's content upsert went from 63 rows (0.40 ms) to 1
(0.18 ms), its chunk lookup from 63 hashes to 1, its tree resolve from 92
hashes (rebuilt plus kept directories) to 3, and the usecase no longer reads
the leaf's 63 chunk lists (`ContentChunkListByContents` 2 -> 1 call per push
op; the one left is the sparse working copy's manifest after the push). The
new base listing read (`TreeListingsForProject`) is a primary-key read of
the rebuilt directories. The other operations are unchanged within noise.

**Tree cache ("Tree cache" below).** Same harness, `files=100000
history=3000`, one postgres 17 container (4 CPUs, `pg_stat_statements`), a
fresh database per run, back to back: the commit before, this one
(`TREE_CACHE_BYTES` default, 256 MiB) and this one with the cache off
(`NIPA_TEST_TREE_CACHE_BYTES=0`); then the same three with `nipa log -n 50`
(`NIPA_BENCH_LOG_LIMIT=50`), where the full history read no longer hides the
rest:

| | before | cache | cache off |
| --- | --- | --- | --- |
| alone, db ms per op: manifest / switch / push / clone | 0.39 / 0.48 / 1.84 / 1.33 | 0.03 / 0.11 / 0.96 / 0.55 | 0.37 / 0.30 / 1.53 / 1.07 |
| alone, statements per op: manifest / switch / push / clone | 15 / 22.5 / 56 / 24 | 5 / 12 / 36 / 14 | 15 / 22.5 / 56 / 24 |
| statements per loop (32 clients) | 201 | 140 | 201 |
| 8 clients: loops/s, db ms per loop, postgres CPU per loop | 40.8, 22.8, 34.7 ms | 47.5, 18.7, 26.7 ms | 43.9, 21.3, 32.4 ms |
| 32 clients: loops/s, db ms per loop, postgres CPU per loop | 48.5, 32.5, 43.4 ms | 50.7, 27.6, 35.7 ms | 47.4, 32.5, 43.9 ms |
| `log -n 50`, 8 clients: loops/s, db ms per loop | 50.4, 7.4 | 56.5, 4.3 | 49.3, 6.9 |
| `log -n 50`, 32 clients: loops/s, db ms, postgres CPU per loop | 55.7, 9.9, 20.3 ms | 59.7, 5.5, 12.9 ms | 57.2, 9.6, 20.4 ms |
| cache at the end (32 clients) | - | 24,694 entries, 112 MiB | - |

Every tree read of the mix is a hit (0 tree misses over a run: the seed push
and every later push cache what they write); chunk lists miss once per new
content (~5,000 misses against 560,000 hits). `TreeListingsByIDs`,
`TreeListingGet`, `TreeRootGet` and `TreeListingsForProject` are gone from
the statements, `ContentChunkListByContents` drops to the one new content a
loop reads, and planning falls from 7.5% to 3.3-4.4% of database time. The
full-history `nipa log` (`CommitLog`, 77% of the database time with the
cache; the harness's log setting then) and
the clients' own CPU (7.2 of the 16 cores at 32 clients, the harness runs
them in process) bound the throughput, so database time per loop falls by
15-45% while loops/s rise by 4-16%; runs of one configuration differ by
about 5%. What is left of a commit lookup is `CommitGet`, 0.7% (2.9% with
`-n 50`) of database time, so commit -> root tree is not cached. The whole
100,000-file tree is ~62 MiB of cache.

**Default `nipa log` (latest 100 commits).** `nipa log` shows the latest 100
commits unless `-n`/`--all` asks otherwise, and the harness now uses the
same default (`NIPA_BENCH_LOG_LIMIT`, `all` for the full history). Same
harness, `files=100000 history=3000`, one postgres 17 container (4 CPUs,
`pg_stat_statements`), tree cache on (default), a fresh database per run,
back to back: the CLI default and the full history:

| | `log` = latest 100 (CLI default) | `log` = full history (`--all`) |
| --- | --- | --- |
| alone, `log`: db ms, statements, postgres CPU per op | 0.62, 5, 0.88 ms | 9.77, 35, 11.4 ms |
| alone, `log -n 50`: db ms per op | 0.38 | 0.45 |
| 8 clients: loops/s, db ms per loop, postgres CPU per loop | 57.4, 4.0, 9.9 ms | 46.2, 17.5, 25.6 ms |
| 32 clients: loops/s, db ms per loop, postgres CPU per loop | 63.6, 5.3, 12.5 ms | 51.9, 25.4, 33.9 ms |
| statements per loop (32 clients) | 110 | 140 |
| `CommitLog` share of database time (8 / 32 clients) | 21.7% / 17.7% | 78.6% / 75.2% |
| planning share of database time (8 / 32 clients) | 11.8% / 13.5% | 2.9% / 4.9% |
| 32 clients p50: log / push / clone / switch | 2.8 / 126 / 111 / 60 ms | 61.5 / 132 / 122 / 63 ms |

The full-history column reproduces the "cache" column above within run
noise. With the CLI default, `CommitLog` is one 100-row page per loop
(0.9 ms) instead of ~7 pages of ~440 rows, database time per loop falls by
~4-5x, postgres stays under 0.8 of its 4 cores at 32 clients, and the mix is
bound by the clients' own CPU (6.9 of the 16 cores at 32 clients, run in
process with the server). The largest statements left are `CommitLog`
(18-22%) and `ProjectChunkRecords` (16-18%, alone almost all of it in the
sparse clone: 0.45 of its 0.61 ms); `CommitGet` is 2.8-3.0% of database time, so commit -> root
tree is still not cached. Planning is a larger share (12-14%) only because
the rest shrank.

## Tree storage

Both servers store trees as immutable per-project rows (postgres migration
`000024_tree_listings`, sqlite `000033_tree_listings`; the old tree tables
are dropped by postgres `000025` / sqlite `000034`, see "Upgrading from
before the tree redesign" below). The writes and the reads' decoding are
dialect-neutral (`internal/repository/treestore`); each dialect only provides
statements (`ee/repository/postgres/tree_store.go`,
`internal/repository/sqlite/tree_store.go`).

- **Tables.** `trees(id, project_id, hash, entries)`: one row per distinct
  directory content of a project, `UNIQUE (project_id, hash)`, `entries` a
  `treelisting` v1 listing (below), on postgres stored `STORAGE EXTERNAL`
  (hashes defeat pglz; large listings still go out of line, uncompressed, so a
  root read of `id, hash` never touches them). `file_contents(id, project_id, hash,
  size_bytes)`: one row per distinct file content, `UNIQUE (project_id,
  hash)`. `content_chunks(content_id, chunk_index, chunk_id)`: the content's
  chunk list (PK `(content_id, chunk_index)`, index on `chunk_id`;
  `chunk_id` references `chunks` without cascade, so a listed chunk row can
  never be deleted; sqlite has the table `WITHOUT ROWID`). Rows are never
  updated. `commits.tree_id` is the root's `trees.id`: on postgres under the
  foreign key `commits_tree_id_fkey` to `trees`; on sqlite declared
  `REFERENCES trees(id)` but, like every `REFERENCES` clause there, not
  enforced (the server opens the database without `PRAGMA foreign_keys`,
  `db.OpenSQLite`).
- **Ids.** A tree id names one directory content wherever it appears (several
  paths, parents and commits), so `TreeNode.ParentID` is nil on every read
  and `GetTreeNode` (only ever called with a commit root) reports the name
  `root` and mode `0o444`. `File.ID` is the content id, `File.TreeID` the tree
  whose listing holds the entry; two names listing one content each come
  back with their own `File` and chunk slice (`treestore.AttachChunks`).
  Listings sort names bytewise (the old postgres reads followed the database
  collation; sqlite was always bytewise).
- **Reads** (`branch_repository.go` of both dialects, through
  `treestore.Reader` over each dialect's `treeSource`; with a tree cache,
  "Tree cache" below, a cached listing or chunk list sends no statement and
  what follows is the cost of a miss): a level is one `TreeListingsByIDs`
  (`SELECT id, hash, entries FROM trees WHERE id IN (...)`, 500 ids per
  statement) for children, files and file metadata alike, plus one
  `ContentChunkListByContents` (50,000 content ids per statement; sqlite
  passes them as one JSON array, since binding tens of thousands of
  parameters cost the driver more than the read) only where
  chunks are asked for (`ListFilesByTree(s)`, `ListChunksByFiles`). A child by
  name is one `TreeListingGet` and `treelisting.Listing.Find` (one restart
  group decoded). A root is `TreeRootGet` (`id, hash`). Unknown ids have no
  entry; a listing that does not decode is a database error.
- **Writes** (`treestore.WritePushes` over each dialect's `TreeStore`). Pushes,
  merges (merge, squash, rebase) and imports hand the repository an
  `ApplyPushRequest` whose `Dirs` are only the directories the commit
  rebuilds (the touched paths' directories and their ancestors, parents
  first), each a change against its stored base listing
  (`usecase.PushDir`): `BaseTreeID` (the tree the directory had in the base
  commit, zero for a new directory or a root commit's root), `Files` (the
  files written: new names or replacements of the base entry of that name,
  with their chunk lists), the rebuilt sub-directories (the `Dirs` whose
  `ParentID` is this one) and `Removed` (base names dropped: removed files,
  sub-directories emptied or stored empty). Every other base entry, file or
  sub-directory, is carried over as stored: the request names nothing per
  unchanged sibling, and the repository looks up, upserts or resolves
  nothing for it. The usecase (`buildNewTree`, the one producer of trees for
  push, merges and import) reads each rebuilt directory's base listing once
  without chunk lists (`ListTreeEntries`, one `TreeListingGet`) to hash the
  new directory and to run the clash and name collision checks; the base
  of every directory of every caller is a stored tree of the project (a
  rebase builds every replayed commit on the target head). With a tree
  cache both base reads, the usecase's and the transaction's, are usually
  hits (the listing the previous push wrote; "Tree cache" below).
  Inside the push transaction the repository works through the distinct
  written contents in hash order, 10,000 at a time (`contentBatch`): it
  resolves the chunk ids of the batch's chunk lists
  (`ChunkListByHashesForProject`, 500 hashes a statement), upserts the batch's
  contents (postgres `FileContentUpsertMany`: `INSERT ... ON
  CONFLICT (project_id, hash) DO NOTHING` returning the new rows, unioned
  with the stored ones; a content a concurrent push committed meanwhile is
  read again by `FileContentsByHashes`; sqlite inserts first, the rows
  `RETURNING` names are the new ones, and reads back only the ones that were
  stored) and inserts chunk lists only for contents it created
  (`ContentChunkInsertMany`, 20,000 rows a statement). A missing chunk fails
  the push with the first missing hash in file order (only then is every
  chunk of the push looked up at once). It then resolves every rebuilt directory's hash in one
  statement that also takes sequence ids for the hashes not stored
  (`TreeResolveOrAllocate`), reads the base listings of the directories
  that are not stored yet in one statement (`TreeListingsForProject`, scoped
  to the project; a base it does not find is an internal error), merges each
  base listing with its change (`treelisting.Listing.Merge`: one decode and
  one pass; a removed name that is not in the base, or a name put and
  removed, is an internal error), checks that the merged entries hash to the
  hash the request carries (`treestore.HashEntries`, so a listing is stored
  only under the hash of what it lists), and inserts the new trees in hash
  order (`TreeInsertMany ... ON CONFLICT DO NOTHING`), building and encoding
  the listings one insert batch (1,000) at a time.

  *Memory of a big push.* The first push of a big tree writes every file, so
  its request is as big as the tree; what the write adds on top is bounded
  or compact: chunk ids are held one content batch at a time (sorted arrays,
  `pushbatch.ChunkIDs`, 40 bytes a chunk, indexed by the first two hash
  bytes from 16,384 chunks), the distinct contents are one sorted array
  (`contentSet`, 64 bytes each, no maps), encoded listings exist one insert
  batch at a time, and the listings collected for the cache stop at a
  quarter of its budget (below). The usecase hands its built rows
  (`pushTreeNode.Files`, `usecase.PushFileRow`) to the request instead of
  copying them, and `validateRemovedFiles` builds no path set for a push
  that removes nothing. Before, a lookup of the whole push held a map of
  every chunk hash, a slice of copies of them and a map of their ids (about
  160 bytes a chunk), plus maps of every content and every encoded listing:
  the 1,000,000-file load test peaked at 3.1 GB at the commit. Measured with
  `TestServerMemory_FullManifestAndFirstPush` (`operations.md`), without
  the tree cache: 200,000 files 610 -> 277 MiB above the starting heap,
  500,000 files 1,433 -> 643 MiB. What stays proportional is the received
  file list (`domain.PushFile`, about 140 bytes plus 32 per chunk hash, the
  bulk of what is left), the request rows built from it (about 110 bytes a
  file, sharing the chunk hash slices) and the content array. A directory whose new
  hash is stored already needs no base read. A wide directory's listing is
  still read and rewritten as one blob; nothing else costs anything per
  unchanged entry. A one-file push is 10 statements on both dialects
  whatever the tree's width or depth (with the commit row, its path change
  rows, the path index marker and the branch head), writes one content, its
  chunk list and one tree per rebuilt directory, and carries one hash in its
  chunk lookup and content upsert (before: 9 statements on postgres and 10 on
  sqlite, but every content of each rebuilt directory went through the
  lookup and the upsert, and the usecase read every rebuilt directory's
  chunk lists; the old layout: 10 statements and a row per rebuilt
  directory, kept sibling, file of each rebuilt directory and chunk link).
  `TestApplyPush_OneFilePushCost` and
  `TestApplyPush_OneFilePushIntoAWideDirectory` (10,000 files in one
  directory) pin the statements, their arguments and the rows written on
  both dialects; a push back to stored content is 8 statements on sqlite
  and 7 on postgres (no tree to insert, no base to read). Sqlite sends the
  rows as JSON documents (`json_each`). Its `TreeResolveOrAllocate`
  allocates fresh ids as `MAX(stored id, ids this write allocated) +
  position` inside the write transaction, which is immediate
  (`_txlock=immediate`), so no other writer allocates or stores a tree in
  between. Several requests (a rebase) are written together, and a later
  commit may store a tree an earlier one stores (stored once).
  Cost (`BenchmarkPush_OneFile` and `BenchmarkImport_History` in
  `internal/repository/sqlite`, usecase plus repository on sqlite, the
  commit before and after): a one-file push into a 63-file leaf 1.80 ->
  1.21 ms, 2,990 -> 907 allocations; into a flat directory of 10,000 files
  142 -> 22 ms, 312,000 -> 750 allocations, 68.7 -> 15.2 MB; an imported
  commit changing 5 files of a 4,000-file tree 6.7 -> 3.1 ms. The tree hash
  (`internal/treehash`) now sizes its buffer once and skips sorting a copy
  of input that is already in name order (the listings and the builder's
  merged entries are), so hashing a 10,000-entry directory takes half the
  time and one allocation; the hash is unchanged.
- **First stored wins.** A content keeps the `size_bytes` it was first stored
  with, and the listing of a new tree takes that size; a tree hash keeps the
  listing first stored under it, so what the hash does not cover (sizes,
  binary flags, encodings, raw modes) is whatever the first push stored. Old
  reads behaved the same way (every node resolved to the oldest content node
  of its hash).
- **Concurrency.** Contents and trees are inserted in hash order in single
  statements, contents before trees before commits and branch heads, so
  concurrent pushes of one project lock unique keys in one order and cannot
  deadlock. When another transaction stores a tree hash between this push's
  resolve and insert, the insert skips it and the ids this push allocated
  (and listed in parents) are not the stored ones: `treestore.ErrConcurrentTree`
  rolls the transaction back and `ApplyPushAll` / `ApplyImport` run it again
  (up to 5 attempts, then a 409). Pushes take no project lock (imports take
  their own import lock); `TestApplyPush_ConcurrentPushesStoreOneTree` holds
  four postgres pushes on separate connections at the upsert, resolve and
  insert statements and checks every hash is stored once. On sqlite the
  immediate write transactions serialize pushes, so the race cannot happen;
  the sqlite repository keeps the same bounded retry (tested by answering
  every tree insert with nothing inserted), and its concurrency test checks
  that four simultaneous pushes store every hash once without a retry.
- **Empty tree.** The directory without entries is an ordinary row (hash
  `treehash.TreeHash(nil, nil)`, listing `0x01 0x00`), stored per project the
  first time a commit removes everything or a listing names an empty
  directory.
- **Chunk GC and purge** (enterprise; the free server collects no chunks
  and purges no projects). A chunk is referenced when a `content_chunks` row
  lists it (`MarkUnreferencedChunks`, `LockSweepableChunks`,
  `CountSweepableChunks`, `PurgeProjectChunkRows`). The collector refuses to
  mark while `file_chunks` exists (`OldTreeTablesDropped`, `to_regclass`):
  on a schema below the drop of the old tables, references may still live
  there alone; it needs no conversion state. The purge deletes commits, then
  the project's trees, then its file contents (which cascade to their chunk
  lists), then its chunk rows, each in batches by `project_id`.
- **No tree hash backfill.** Every stored tree hash is in the current
  (mode-aware) format: pushes store nothing else, and the conversion
  recomputed the old ones. A client that still sends a pre-mode base tree
  hash (without `base_commit_id`) is refused as if the branch had moved and
  pushes again after `nipa update`
  (`TestEndToEnd_ModelessRootHashIsAnOutdatedBase`).

### Tree cache

`internal/repository/treecache` keeps decoded listings (tree id ->
`treecache.Tree`) and content chunk lists (content id ->
`treecache.ChunkList`) in process memory under one byte budget,
`TREE_CACHE_BYTES` (default 256 MiB; 0 or less disables it and every path
reads the tables as before). Both dialects use it through the same code:
`treestore.Reader` (all tree reads of `BranchRepository`) and
`treestore.WritePushesCached` (the push transaction), wired by
`BranchRepository.WithTreeCache` and `PushRepository.WithTreeCache`;
`serverapp.NewTreeCache` builds it in both mains and registers its metrics.
Repositories built without it (tests, the conversion's verifier) read the
tables only.

- **Why no invalidation.** A `trees` row and a content's `content_chunks`
  rows are never updated, so an id always means the same listing or chunk
  list. What a chunk list returns (chunk id, hash, size, `created_at`) is
  fixed too: on postgres a chunk row a `content_chunks` row lists cannot be
  deleted (`content_chunks.chunk_id` references `chunks` without cascade,
  and the collector only marks unreferenced chunks), sqlite deletes no
  chunk rows at all, and `ChunkRelocate` changes only
  `pack_id`/`pack_offset`, which the chunk-list read does not return. So
  several `nipad-ee` instances each keep their own cache with nothing to
  notify.
- **Ids are never reused for another listing** (evidence):
  postgres allocates tree ids from the `trees` identity sequence
  (`nextval` in `TreeResolveOrAllocate`), which never hands a value out
  twice, rolled back or not; `file_contents` ids are a sequence too. Rows
  are deleted only by the project purge, never re-inserted under their
  ids. Sqlite allocates `MAX(id) + n` inside the write transaction (and
  `file_contents` uses the rowid, also `MAX + 1`), so a rolled-back write's
  ids **are** allocated again by the next write for other listings
  (`TestTreeCache_RolledBackPushLeavesNoEntry` shows the reuse); rows are
  never deleted there (the free server purges nothing), so only uncommitted
  ids repeat. Hence the one rule the cache depends on: **it only ever holds
  committed rows.** Migrating down past `000024`/`000033` (possible only
  without commits) and up again restarts the ids, which needs every server
  stopped, and so an empty cache.
- **Filling.** Reads fill on a miss, but only when the context carries no
  transaction (`dbtx.InTx`): a read inside one may see that transaction's
  uncommitted rows (no transaction writes trees through the context today:
  the push and import repositories and the conversion use their own; the
  rule does not depend on it). Reads inside a transaction still use the
  cache. The push writes nothing into the cache itself: `WritePushesCached`
  returns the listings it inserted (merged entries, names compacted into
  one string; at most a quarter of the cache's budget of them, in hash
  order, the commits' roots always, so a first push of a big tree does not
  hold every listing until its commit) and the base listings it read from
  the table (`WriteResult.Cacheable`), and `applyPushAll` / `applyImport` put them in
  the cache only after `tx.Commit()` returned nil. A rolled-back attempt
  (an error, or `ErrConcurrentTree` before its retry) never reaches that
  line; a commit error caches nothing (a missing entry is only a miss).
  Pinned on both dialects by `TestTreeCache_RolledBackPushLeavesNoEntry`
  and `TestTreeCache_ConcurrentTreeRetryCachesTheCommittedAttempt`, which
  compare every cached entry with the tables. Chunk lists are filled on read
  only (the write does not know the chunk rows' sizes and times); an empty
  result is not cached (it cannot tell an empty content from an unknown id).
- **Bulk reads fill sparingly.** A full recursive manifest (a clone:
  `StreamTreeManifest` / `GetCommit` without sparse prefixes,
  `usecase.ManifestStream`) reads every listing and chunk list of the commit
  once. At real sizes (1 M files, 7 M chunks) that is many times the budget,
  so the LRU gets nothing back from it and it evicts what pushes, folder and
  sparse manifests, deltas, switches and MR diffs reuse. The plan reads each
  batch's listings once (`ListFileMetaAndChildrenByTrees`: files and
  sub-directories from one read, since the second of two calls would miss the
  cache); only the send pass re-reads the files of the few directories it
  dropped past `manifestKeepFiles`, a memory bound. Its plan and send
  reads carry a `domain.BulkRead` in the context (`ContextWithBulkRead`):
  `treestore.Reader` still serves them from every hit, but caches the
  listings they miss only until that manifest admitted
  budget/`BulkListingShare` (1/16, 16 MiB by default) of them, which the
  level-by-level plan spends on the top levels, and never caches the chunk
  lists they miss. Everything else fills as before, concurrent requests
  included (the option is per request, not a switch). Folder and sparse
  manifests, delta manifests and pushes are unchanged: they read what the
  change or the folder needs, which is what the next request reuses. The
  push's own rule (listings it wrote up to a quarter of the budget, below) is
  independent: it bounds what one push adds, this bounds what one clone
  adds. Pinned by `TestReader_BulkReadUsesTheCacheButFillsItSparingly` and
  `TestManifestStream_FullManifestLeavesTheTreeCacheAlone`; measured in
  `operations.md` (server memory harness).
- **Inside the push transaction** a cached base listing is used without the
  `TreeListingsForProject` read, but only when it is the push's project's
  (`Tree.ProjectID`; `TreeListingGet`/`TreeListingsByIDs` and
  `ContentChunkListByContents` return `project_id` for this): otherwise the
  read stays scoped to the project as before. A listing read before the
  transaction is as good as one read in it, the row being immutable.
- **Cached form: decoded entries**, not the encoded bytes. Measured per hit
  (`BenchmarkCachedForm` in `treecache`): building the domain values of a
  63-entry leaf 4.2 us from decoded entries vs 28 us from bytes (decode +
  build), `ListTreeEntries` 2.4 vs 11 us, a child by name 28 ns vs 1.4 us
  (`Open` + `Find`); 10,000 entries 1.4 vs 2.6 ms; at 2.5x the memory:
  ~120 bytes per entry against ~48 encoded (a 100,000-file flat folder
  ~12 MB). A child-by-name miss still searches the encoded listing in place
  (one restart group) when the decoded listing would not be admitted.
- **Accounting.** An entry costs the decoded slice (by capacity), its names
  (one string), encodings spelled out, the value struct and the cache's own
  node and map slot (`entryOverhead`); a chunk list its `domain.Chunk`
  slice. `TestCache_AccountingMatchesTheHeap` compares it with the heap
  growth: 0.94-1.02 for listings of 8, 63 and 10,000 entries.
- **Eviction.** 16 shards, each an LRU list under its own mutex, sharing a
  global byte count. A shard keeps itself within budget/16 by evicting its
  least recently used entries when it admits one; an entry bigger than that
  share still goes in (it empties its shard first) and, if such entries push
  the total over the budget, the other shards evict their oldest entries in
  turn until it fits. An entry bigger than budget/8 (32 MiB by default, a
  flat folder of ~270,000 files) is not cached at all (`rejected`), so a
  few huge directories never flush everything else; a lookup of it reads
  the table every time. The budget holds after every put
  (`TestCache_BudgetNeverExceededUnderRandomSizes`, under `-race` with 48
  goroutines in `TestCache_ConcurrentAccess`).
- **Concurrency.** A hit takes one shard lock (moves the entry to the front)
  and returns the shared immutable value; counters live in the shard under
  the same lock. 4,096 warm ids (`BenchmarkCache_ParallelHits`, 16 cores):
  1 shard 280 ns per hit at 32 and 64 goroutines, 4 shards 73-97 ns, 16
  shards 26 ns, 64 shards 16-19 ns; with 10% puts that evict, 170 / 43 / 33
  ns for 1 / 16 / 64 shards. 16 keeps the LRU close to global for 10 ns that
  are lost in the microseconds of building the caller's values. Concurrent
  misses of one id are not collapsed (no singleflight): in the everyday mix
  every listing a client reads was cached by the push that wrote it (0
  tree misses over a run, below), so there was nothing to collapse; after a
  restart each id costs at most one read per concurrent reader, once.
- **No aliasing.** Nothing returned shares mutable memory with the cache:
  `Tree.Domain` builds fresh `File`/`TreeNode` values (every name its own,
  as before), `TreeEntries` a fresh slice, `Find` a copy, `Merge` a new
  slice; chunk lists are copied per file (`AttachChunks`) or per call
  (`Reader.Chunks`). Strings are shared, being immutable. Tested by changing
  every returned value, concurrently under `-race`
  (`TestTree_ReadsNeverAlias`, `TestReader_ConcurrentReadersShareTheCache`,
  `TestReader_WarmCacheSendsNoRead`).
- **Purge.** `projectpurge.Purger.WithTreeCache` drops the purged
  project's entries from the purging instance's cache once its trees are
  deleted (`DropProject`, one pass over the shards). It frees memory early
  and nothing more: the purged ids are never reused and no remaining commit
  names them, so on the other instances the entries are unreachable and age
  out by LRU.
- **Commit -> root tree: not cached.** With the listing cache, a cached
  root answers `GetTreeNode` (`TreeRootGet` is gone from the mix); what is
  left of a commit lookup is `CommitGet`, 0.7% of the everyday mix's
  database time (2.9% with `nipa log -n 50`), and callers need the whole
  commit row anyway.
- **Metrics**: `nipa_tree_cache_*` (`docs/OBSERVABILITY.md`).

### Upgrading from before the tree redesign

Until sqlite `000033_tree_listings` / postgres `000024_tree_listings` trees
lived in `tree_nodes` / `files` / `file_chunks` (a push rewrote every file
row of each changed directory and resolved unchanged ones by hash). sqlite
`000034_drop_old_tree_tables` / postgres `000025_drop_old_tree_tables` drop
them, the retired tree hash backfill tables (`tree_hash_backfill`,
`tree_hash_legacy`, `tree_hash_rewrites`) and the conversion state
(`tree_conversion`, `tree_conversion_projects`, `tree_conversion_commits`:
the last only maps commits to dropped roots, the others only drive the
conversion, and "done" is implied by the drop being applied). On sqlite the
drop also rebuilds `commits` with `tree_id REFERENCES trees(id)` the
documented way (create, copy, drop, rename the new table into place,
recreate its two indexes; never rename the old table away, which would
rewrite the ten `REFERENCES commits` clauses); it refuses unless
`foreign_keys` is off, since with enforcement the `DROP TABLE commits` would
delete every commit and cascade. `TestDropMigration_RebuildsCommitsIdentically`
(`db`) compares `sqlite_master`, `table_xinfo`, `foreign_key_list`,
`index_list`/`index_xinfo` and every row before and after: only the
reference differs (and the quoting `ALTER TABLE ... RENAME` puts on the
table name, `CREATE TABLE "commits"`).

- **Order** (`internal/treeupgrade`, shared; `sqlite.MigrateUp` with
  `db.MigrateUpGated`, `ee/db.MigrateUp` with `ee/treeconvert.Upgrade`):
  migrate up to the tree listings version (never further), run the gate
  (`treeconvert.Gate`: convert, then verify; any mismatch is an error), and
  only then `Up` the rest. Past the drop version it is a plain migrate up
  and the gate never runs. Each migration runs in one transaction on both
  dialects; golang-migrate marks a version dirty before running it, so a
  crash or a refusal can leave the drop version dirty: `Prepare` counts the
  dropped tables, all present means it did not apply (forced back to the
  listings version), none means it did (forced clean), anything else or any
  other dirty version is refused as before. The drop migration itself
  refuses unless `tree_conversion.done_at` is set (postgres also checks
  `commits_tree_id_fkey` points at `trees`), for anyone applying the files
  by hand. Postgres holds the conversion's session advisory lock (key
  "NIPTREE", `ee/treeconvert.Lock`) for the whole sequence, migrator opened
  under it, so instances starting together upgrade once and a waiting one
  never verifies tables another is dropping. `db.MigrateUp` (no conversion:
  tests, `dbtest`) refuses with `ErrUnconvertedCommits` at the listings
  version when the database has commits. `TestMigrateUp_*` /
  `TestDropMigration_*` (`internal/treeconvert`) and `TestUpgrade_*`
  (`ee/treeconvert`, including three concurrent instances) cover an
  old-layout history, no commits, a new database, a converted database, a
  crash mid-conversion, a crash between conversion and drop, a dirty drop
  before and after it applied, a verifier mismatch, the drop's own refusal
  and the sqlite foreign key guard; each ends in the same final schema
  (`requireFinalSchema`) and reads exactly what the converted tables held
  before the drop.
- **By hand.** `cmd/migrate` / `ee/cmd/migrate`: `-action convert-trees`
  (`db.MigrateToTreeListings` / `ee/db.ConvertTrees`: up to the listings
  version at most, then convert), `-action verify-trees`, `-action up`;
  once the tables are dropped, convert and verify report nothing to do.
- **Down.** The drop's down migration cannot bring the rows back: with
  commits it refuses (restore the backup taken before the upgrade); without
  commits it recreates the empty old tables and the conversion state marked
  done, exactly as the listings migration left them (`db`
  `TestDropMigration_DownOnAnEmptyDatabase`, `ee/db` `TestDropOldTreeTables`
  compare the schemas), so down/up round trips of the test helpers work.
  `000024`/`000033`'s own down migration (moving converted commits back to
  their old roots) only matters below the drop.
- **What the conversion stores** (`internal/treeconvert.Convert`, dialect
  statements by hand in `internal/repository/sqlite/tree_conversion.go` and
  `ee/treeconvert`, kept in step: the sqlc schema no longer has the old
  tables). Every `tree_nodes` row is resolved the way the old readers
  resolved it: the lowest id with the same hash that owns files or child
  rows, in any project; a hash without such a node read as an empty
  directory and becomes the project's empty tree. The resolved node's file
  rows give names, raw modes, sizes, binary flags and encodings; their chunk
  lists are mapped by hash onto the chunk rows of the project being
  converted (a chunk the project holds no row for fails the conversion
  naming project and hash). Tree hashes are recomputed from the converted
  listings (children first); a stored hash that differs is counted as
  `rehashed`. Commit hashes are kept. A directory held as both a file and a
  folder of one name fails the conversion naming the node.
- **Cost.** Per project: the commits' roots, the directory graph level by
  level (hash resolution memoised), then every distinct content node once in
  batches of 500 by height. The verifier walks each distinct (old directory,
  new tree) pair once and reads commit roots in batches, so it is linear in
  distinct directories plus file rows, not in commits. `TestUpgradeScale`
  (`NIPA_BENCH_FILES=100000`, sqlite, 25 x 66 leaf directories, 21 commits:
  3,516 `tree_nodes`, 101,216 `files` rows): convert 2.4 s, verify 1.2 s
  (1,736 directory pairs), the gated migrate up (verify again, drop) 1.2 s.
- **Resumable and idempotent.** Every batch is its own transaction and
  re-running finds rows by `(project_id, hash)`; a project's commits are
  rewritten, their old roots saved and the project marked in one final
  transaction; when none is left, postgres adds `commits_tree_id_fkey` and
  `tree_conversion.done_at` is set. A second sqlite converter running anyway
  fails a batch on the trees the first stored.
- **Tests.** The conversion tests build old-layout histories through the push
  usecase on a database stopped before the tree tables
  (`dbtest.SQLiteAtVersion`, one template per version; postgres migrates its
  test schema to `000023`) with the old write path kept as test support
  (`internal/treeconvert/oldlayout`: `Rows` expands each request into the
  rows the old layout stored, `InsertNodes`/`InsertFiles` run the old bulk
  statements, `Dirs` reads single old directories through the verifier's
  readers). They convert, verify, re-run, interrupt and resume, refuse
  broken old rows, break rows for the verifier to report, run the chunk GC
  and the purge on the upgraded result, and upgrade to the final schema.
  That no server path touches the old tables needs no tracing any more: they
  do not exist. `dbtest`'s template, the `internal/e2e` and `ee/e2e`
  `TestMain`s check the final schema has none of the dropped tables before
  their suites run.

## Directory listing format

`internal/repository/treelisting` is the binary encoding of one directory's
entries, the content of `trees.entries` (one immutable row per distinct
directory content, shared ids: a sub-directory entry carries the child tree
id, a file entry a content id). The repositories of both dialects store
trees in it (above). It is pure (imports `internal/domain` only) so both
dialects share it.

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
- **Cost** (`go test -bench . ./internal/repository/treelisting`, on the entry
  mix measured with a prototype before the redesign):
  ~51 bytes per entry, of which ~0.6 is the restart index; encode ~3 us /
  0.4 ms / 3.9 ms and decode ~6 us / 0.85 ms / 6.3 ms for 70 / 10,000 /
  100,000 entries; `Find` 0.5 / 1.0 / 1.4 us against 6 us / 0.8 ms / 7 ms for
  a full decode and search.
