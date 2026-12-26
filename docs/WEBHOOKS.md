# Webhooks, service tokens and commit ancestry

Integrations such as issue trackers (BugBase) and CI connect to a project with
three pieces: webhooks for events, a project service token for REST calls (and,
with `contents:read`, read-only `nipa clone`/`update` from CI), and the commit
ancestry endpoint to ask whether a release contains a fix.

## Webhooks

Project admins manage webhooks under **Settings → Webhooks** or
`/api/v1/orgs/{org}/projects/{project}/webhooks`. The web UI lists one compact
row per webhook (name, URL, event summary, path filter, an active toggle) with
Edit, Send test, Recent deliveries, Rotate secret and Delete in its ⋯ menu; the
add/edit dialog offers the Pushes only / Everything / Pick events presets, with
per-group select-all in the picker. The signing secret is returned
once, on create and on rotate. Deliveries are queued, retried with backoff and
can be redelivered; consumers must be idempotent (a redelivery, or the overlap
of two server colors during a deploy, delivers the same payload again).

Destinations are checked on the address actually dialed (no redirects, no
proxy). Public addresses are always allowed; `WEBHOOK_EGRESS_ALLOWLIST` only
adds destinations on top, so a receiver on `127.0.0.1` or a private network
needs its hostname, IP or CIDR range listed. Listing a private host never
restricts public receivers.

### Request

`POST <url>` with `Content-Type: application/json`, `User-Agent: Nipa/1.0` and:

| Header | Value |
| --- | --- |
| `X-Nipa-Event` | event name, e.g. `push` |
| `X-Nipa-Delivery` | delivery id (base36); stays the same on redelivery, use it to deduplicate |
| `X-Nipa-Hook-Id` | webhook id |
| `X-Nipa-Signature` | `sha256=` + hex HMAC-SHA256 of the exact body, keyed with the webhook secret |

Verify the signature over the raw body with a constant-time comparison before
parsing it. Any 2xx response marks the delivery delivered; redirects are not
followed.

### Envelope

Every payload starts with:

```json
{
  "event": "push",
  "timestamp": "2026-11-08T12:00:00Z",
  "actor": {"id": "k3j2", "username": "alice"},
  "organization": {"slug": "acme"},
  "project": {"slug": "rocket", "default_branch": "main"},
  "webhook_id": "k9x1"
}
```

### Events used by issue trackers

`push` — one entry per push; a push is one commit, `after` is its id and
`message` its message. `created`/`deleted` mark branch creation and deletion.

```json
{"changes": [{"branch": "main", "branch_id": "b1", "created": false, "deleted": false,
  "forced": false, "before": "c1", "after": "c2", "message": "fix crash, fixes #1",
  "files": [{"path": "src/a.c", "op": "modified", "binary": false, "size_bytes": 120}]}]}
```

A push that writes or removes the root `.nipaexternals` (`docs/EXTERNALS.md`)
also carries `externals_changed`, so CI can react to a bump without parsing
the file: one entry per external that was added, removed, re-pinned or
pointed at another URL, in path order. `old` is empty for an added external,
`new` for a removed one; each is the entry's commit pin, or `tag=<name>`
(follows a tag), `branch=<name>` (floating) or `head` (no option). `url` is
the URL as written (the new one, the old one for a removal). The field is
absent for every other push, and for a push whose file change moved no
external (comments, `optional`, `sparse=`).

```json
{"changes": [{"branch": "main", "...": "...",
  "files": [{"path": ".nipaexternals", "op": "modified", "binary": false, "size_bytes": 96}],
  "externals_changed": [
    {"path": "third_party/engine", "url": "/acme/engine", "old": "4fz1k9q2ab", "new": "9kk20xq1zz"},
    {"path": "vendor/ui", "url": "../ui-kit", "old": "", "new": "tag=v2.1.0"}]}]}
```

A Git import (`nipa import git`, `docs/GIT_IMPORT.md`) sends one `push` per
branch it creates or fast-forwards, after all refs are set; branches left
unchanged, diverged or protected send nothing. The change has the usual shape
but `files` is always `[]` (the import may cover thousands of commits, so no
file list is built), `before` is the previous head (empty with `created: true`
for a new branch), `after` the imported commit the branch now points at, and
`message` that commit's Git message. With no paths to match, a webhook with a
path filter still receives it. Each new tag sends one `tag.created`; the
actor is the importer.

`tag.created` / `tag.deleted`:

```json
{"tag": {"id": "t1", "name": "v0.2", "commit_id": "c2", "message": "", "created_by": "u1"}}
```

`lock.release_requested` (someone asked the holder of a file lock to release
it; sent when a request is first made and again only after 24 hours, a repeat
inside that window just updates the message):

```json
{"lock": {"id": "l1", "path": "art/hero.psd", "branch": "", "held_by": "u2",
  "held_by_name": "bob", "requester_id": "u1", "requester_name": "alice",
  "message": "need it for the trailer"}}
```

`mr.created`, `mr.updated` (title, description, draft or target changed),
`mr.synchronized` (new commits on the source branch), `mr.merged`,
`mr.closed`, `mr.reopened`, `mr.ready_for_review` and the review/check events
share one shape. `state` is `open`, `merged` or `closed`; `merge_commit_id` is
set once merged. Merging does not emit a `push`.

```json
{"merge_request": {"id": "m1", "number": 3, "title": "Fix crash", "description": "Fixes #2",
  "state": "open", "source_branch": "fix", "target_branch": "main", "author_id": "u1",
  "merge_commit_id": "", "created_at": "...", "updated_at": "..."}}
```

The payload carries no commit list: fetch it with
`GET .../merge-requests/{number}/commits`, and the source head (needed to
report a check) with `GET .../commits?branch=<source_branch>&limit=1`.

`ping` is only sent by the **Send test** menu item / `POST .../webhooks/{id}/test`.

## Project service tokens

Project admins create tokens under **Settings → Service tokens** or
`POST /api/v1/orgs/{org}/projects/{project}/service-tokens`:

```json
{"name": "BugBase", "scopes": ["read", "checks:write", "webhooks:write"], "expires_at": "2027-01-01T00:00:00Z"}
{"name": "Jenkins", "scopes": ["contents:read", "checks:write"]}
```

The response carries the plaintext `token` (`nipa_st_...`) once; only its
SHA-256 is stored, plus a short `hint`. `GET .../service-tokens` lists tokens
with `last_used_at`, `expires_at` and `revoked_at`; `DELETE
.../service-tokens/{id}` revokes one. Creating and revoking are audited
(`service_token.created`, `service_token.revoked`).

Send it as `Authorization: Bearer nipa_st_...`. A token acts as the admin who
created it, but only on its own project and only on these routes (everything
else answers 403):

| Scope | Routes under `/api/v1/orgs/{org}/projects/{project}` |
| --- | --- |
| `read` | `GET` the project, `/branches`, `/commits`, `/commits/{commit}/diff`, `/commits/{commit}/contains`, `/tags`, `/tags/{name}`, `/merge-requests`, `/merge-requests/{id}`, `/merge-requests/{id}/commits`, `/merge-requests/{id}/checks` |
| `contents:read` | `GET /tree`, `GET /blob`, plus the read-only gRPC calls of the `nipa` CLI (clone, update, switch, log; see below) |
| `checks:write` | `POST /merge-requests/{id}/checks` |
| `webhooks:write` | `GET`/`POST /webhooks`, `GET`/`PATCH`/`DELETE /webhooks/{id}`, `POST /webhooks/{id}/test`, `GET /webhooks/{id}/deliveries`, `POST /webhooks/{id}/deliveries/{deliveryId}/redeliver` |

Unknown, revoked or expired tokens, and tokens whose creator was deleted or is
unverified, answer 401. A token stops working (403) as soon as its creator is
no longer a project admin. Checks reported with it name the creator as
reporter; unlike the creator's own session, a token may report checks on the
creator's merge requests even when the target requires them. Audit entries
written through a token carry its id (`service_token_id`), and each token has
its own per-user rate-limit bucket. A project has at most 50 active tokens.

`read` stays metadata-only: it never exposes file contents. `contents:read` is
separate and does not imply `read`; give a CI token both when it also calls the
metadata routes.

### Organization service tokens

An organization owner can create one token for every project of the
organization, including projects created later, under **Organization settings →
Service tokens** or `POST /api/v1/orgs/{org}/service-tokens` (same body and
response, with `org_id` instead of `project_id`). `GET
/api/v1/orgs/{org}/service-tokens` lists the organization's own tokens and
`DELETE /api/v1/orgs/{org}/service-tokens/{id}` revokes one. At most 50 may be
active per organization, apart from the per-project limit.

Scopes, routes and the CLI allowlist are the same as for project tokens, plus
one route only organization tokens may call: `GET /api/v1/orgs/{org}/projects`
(scope `read`), to discover the projects. Organization administration
(members, groups, settings, creating projects, tokens) stays closed.

The token acts as the owner who created it. It answers 403 as soon as that
person is no longer an owner of the organization, even if they are still an
admin of some of its projects, and 401 once their account is deleted. Before an
owner leaves, have another owner create a replacement. Prefer a project token
when an integration needs a single project: a leaked organization token
exposes all of them.

### Cloning with a service token (CI)

A `contents:read` token lets the `nipa` CLI clone and update its project
without a user login. The gRPC server accepts `Bearer nipa_st_...` only on this
allowlist (`serviceTokenRPCs` in `internal/grpc/server`), and only when the
request's `ProjectContext` names the token's project (or, for an organization
token, any project of its organization):

`GetDefaultBranch`, `GetBranchByName`, `GetBranch`, `GetListBranch`,
`ListTags`, `GetTagByName`, `GetTreeManifest`, `StreamTreeManifest`,
`GetCommitLog`, `GetCommit`, `WalkCommits`, `GetMergeBase`,
`GetChunkDownloadUrls`.

Every other RPC (push, branch/tag/lock writes, merge requests, PBAC, chunk
uploads, `ReportCorruptChunks`, ...) answers `PermissionDenied` ("service
tokens are read-only and cannot call ..."). Chunk bytes come from the presigned
`/api/chunks` URLs `GetChunkDownloadUrls` returns and need no token. The
creator's path permissions (PBAC) still apply, so the token sees exactly what
its creator may read.

The CLI takes the token from `NIPA_SERVICE_TOKEN` (it must start with
`nipa_st_`). While it is set, every call sends it as the bearer; `nipa` never
logs in, prompts, refreshes or writes the keyring, and a rejected token fails
with "the server rejected NIPA_SERVICE_TOKEN". `nipa status` is local and works
as usual; `nipa push` fails with the server's read-only error.

```sh
export NIPA_SERVICE_TOKEN=nipa_st_...   # project or organization token with contents:read
nipa clone https://nipa.example.com/acme/game game
cd game && nipa update                  # later builds
nipa switch --tag v1.2.0                # build a release
```

With the Nipa Jenkins plugin, `nipaCheckout()` does this for you (CLI tool
installer, token from the configured project, masked, pinned to the webhook's
commit); see [JENKINS.md](JENKINS.md#check-out-nipacheckout). Without the
plugin (declarative pipeline; the token is a *Secret text* credential
`nipa-game-token`, the `nipa` binary is on the agent's `PATH`):

```groovy
pipeline {
  agent any
  environment { NIPA_SERVICE_TOKEN = credentials('nipa-game-token') }
  stages {
    stage('Checkout') {
      steps {
        sh '''
          if [ -d game/.nipa ]; then
            cd game && nipa update
          else
            nipa clone https://nipa.example.com/acme/game game
          fi
        '''
      }
    }
    stage('Test') {
      steps { sh 'godot --headless --path game -s res://tests/run_tests.gd' }
    }
  }
}
```

Use a token with `contents:read` and `checks:write` to also report the result
back with `POST .../merge-requests/{id}/checks`.

## Commit ancestry

`GET /api/v1/orgs/{org}/projects/{project}/commits/{commit}/contains?ref=<ref>`
answers whether `commit` is the commit `ref` points at or one of its
ancestors. `ref` is resolved as a tag name, a branch name, a base36 commit id
or a commit hash, in that order. Read permission (or the `read` scope) is
required. The walk stops after 10000 commits and answers 400 rather than guess.

```json
{"commit": "c1", "ref": "v0.2", "ref_commit": "c2", "contains": true}
```
