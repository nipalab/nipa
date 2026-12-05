# Cloud storage quota

Status: **implemented**. The free seam (`internal/usecase/storage_ledger.go`)
ships in the free server with a nil ledger; the enterprise implementation
(`ee/storageusage/`) is wired by `ee/cmd/nipad` when `STORAGE_LEDGER=cloud`.
Nothing here belongs in `internal/`: the free version ships no quota and no
usage tracking.

## Model

- The **billing unit is a user** ("owner"). A user can create any number of
  organizations; every org is billed to exactly one owner user, so the owner's
  quota covers all of their orgs.
- The owner is the admin of their own billing: they can see usage and buy
  additional storage. Platform super admins can override quotas and reassign an
  org's billing owner.
- **Metric**: stored (post-compression) chunk bytes, measured server-side.
  Chunks are charged per project on first link; identical content is charged
  again for another project of the same owner (per-project breakdown stays
  cheap). Owner usage = sum of the usage counters of the owner's orgs.
- **History counts**: chunks are never pruned, so a live project's usage only
  grows. Deleting a project releases its bytes immediately
  (`ReleaseProject`, see "Releasing a deleted project"); physical deletion of
  history and chunk content is planned in `docs/plans/STORAGE_RECLAIM.md`.
- No quota row or a NULL quota means unlimited; the free version always runs
  unlimited because it wires no ledger at all.

## Seam (free side)

`internal/usecase/storage_ledger.go`:

```go
type LedgerChunk struct {
    Hash      domain.Hash
    SizeBytes int64 // server-measured stored size
}

type StorageLedger interface {
    // Sizes of hashes already linked to the project (absent = not linked).
    AttributedSizes(ctx context.Context, projectID snow.ID, hashes []domain.Hash) (map[domain.Hash]int64, error)
    // Reject with a quota error when the projected new bytes do not fit.
    Headroom(ctx context.Context, org *domain.Organization, project *domain.Project, projectedNewBytes int64) error
    // Link chunks to the project and update counters in one transaction.
    Attribute(ctx context.Context, org *domain.Organization, project *domain.Project, chunks []LedgerChunk) error
    // Attribute server-generated content (merge output), project id only.
    AttributeProjectChunks(ctx context.Context, projectID snow.ID, chunks []LedgerChunk) error
    // Drop a deleted project's links and give its bytes back; returns them.
    ReleaseProject(ctx context.Context, projectID snow.ID) (int64, error)
}
```

- `usecase.Chunk.WithStorageLedger` attaches it; nil (free default) skips all
  accounting. `Chunk.AttributeProjectChunks` delegates to the ledger, so the
  merge strategies (`internal/usecase/merge_strategies.go`) can attribute the
  diff3 text chunks they store through the one-caller `chunkUploader` seam.
- Call sites: `usecase.Chunk.checkHeadroom` (from `PresignUploadURLs`, before
  any upload URL is signed), `ConfirmUploads` (after each present chunk's
  metadata row was recorded, one `Attribute` call per confirm batch) and
  `MergeForMergeRequest` (after the permission checks, before the commit
  lands).
- Quota failures use `domain.NewErrorQuotaExceeded` (HTTP 402); gRPC maps it to
  `codes.ResourceExhausted` and the client maps that back to a 402 domain error,
  so `nipa push` shows the message.
- `organizations.created_by_user_id` (base schema) records who created an org;
  it seeds the owner mapping lazily on first use.

## Package layout

```
ee/storageusage/
  ledger.go              # implements usecase.StorageLedger over postgres
  owner.go               # owner resolution / lazy seeding
  recount.go             # rebuild the counters for one org from its chunk rows
  api.go                 # REST routes on the shared /api/v1 WebService
```

SQL lives in `ee/repository/postgres/queries/storage_usage.sql` (generated into
`ee/repository/postgres/sqlc`), so `make sqlc` keeps one postgres config.

## Schema (postgres)

The five tables are part of the consolidated `000001_init_schema` migration
(development-phase policy: no new migration pair yet):

> **Update (per-project chunks, chunk protocol 2):** `project_chunks` below
> was dropped by postgres `000020_per_project_chunks`. Chunks now belong to
> one project (`chunks.project_id`, `UNIQUE (project_id, hash)`), so the
> chunk row is the project's link and the ledger charges a project for its
> own rows: `Attribute` counts the chunks without a row under the owner lock
> and the confirm inserts the rows in the same transaction; release zeroes
> the counter, restore and recount sum the rows. See
> `docs/internals/saas.md` and `docs/internals/protocol.md`.

```sql
CREATE TABLE org_billing_owner (
    org_id     BIGINT PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE owner_quota (
    user_id        BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    quota_bytes    BIGINT,            -- computed quota; NULL/0 = unlimited
    override_bytes BIGINT,            -- admin override; NULL = none, 0 = unlimited
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE project_chunks (
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    chunk_id   BIGINT NOT NULL REFERENCES chunks(id),
    size_bytes BIGINT NOT NULL,
    PRIMARY KEY (project_id, chunk_id)
);
CREATE TABLE project_usage (
    project_id BIGINT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    used_bytes BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE org_usage (
    org_id     BIGINT PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    used_bytes BIGINT NOT NULL DEFAULT 0
);
```

Counters are caches derived from `project_chunks`; the link insert and the
counter updates happen in the same transaction, so they cannot drift except
through external interference. `recount` rewrites both.

## Owner resolution

`billingOwner(orgID)`:

1. `SELECT user_id FROM org_billing_owner WHERE org_id = $1` → done.
2. Seed lazily from `organizations.created_by_user_id` through
   `EnsureBillingOwner`, whose `ON CONFLICT DO UPDATE SET user_id =
   org_billing_owner.user_id` never overwrites a concurrent transfer.
3. Transfer (super admin) writes `org_billing_owner`; usage moves with the
   org because org counters are the source of the owner aggregate, so no
   recount is needed.

## Enforcement

`Attribute` (confirm batch and merge output; the usecase links the project
through `project_chunk_uploads` only after it succeeds, so a quota failure
leaves no link), one transaction:

```
owner, quota := ownerQuota(orgID)        -- default quota when no row; 0/NULL = unlimited
used         := SELECT COALESCE(SUM(u.used_bytes), 0) ...
newBytes     := 0
for each chunk:
    chunkID  := SELECT id FROM chunks WHERE hash = $1
    inserted := INSERT INTO project_chunks (...) ON CONFLICT DO NOTHING
                RETURNING size_bytes        -- no row = already linked
    newBytes += inserted
if newBytes > 0 && quota > 0 && used+newBytes > quota:
    ROLLBACK; return domain.NewErrorQuotaExceeded(...)
UPDATE project_usage / org_usage (+= newBytes)
COMMIT
```

- All-or-nothing per batch. The retry after a quota raise reuses the
  already-stored bytes (`AlreadyStored`), so no re-upload.
- `Headroom` (presign) is the advisory early gate: `used + projectedNewBytes`
  against the same quota; it protects upload bandwidth, `Attribute` is
  authoritative (concurrent pushes can race past presign).
- The free `chunks` metadata row is inserted before `Attribute`; a crash in
  between leaves a recorded but unattributed chunk, which `recount` repairs.
  Rejected content stays in the store unrecorded until a chunk GC exists; it is
  not billed.
- `AttributedSizes` is a per-hash lookup (`project_chunks JOIN chunks`); the
  presign page is small (page size <= `CHUNK_MAX_PAGE_SIZE`).

## Releasing a deleted project

`Project.Delete` (attached through `Project.WithStorageLedger` by
`serverapp.BuildUsecases`, only when a ledger exists) soft-deletes the project
and calls `ReleaseProject` inside the same audited write, so the delete, the
release and the `project.deleted` audit entry (with `released_bytes`) commit
together:

```
orgID  := SELECT org_id FROM projects WHERE id = $1   -- unknown project: 404
owner  := billingOwner(orgID); pg_advisory_xact_lock(owner)
used   := project_usage.used_bytes (0 when no row)
DELETE FROM project_chunks WHERE project_id = $1
project_usage := 0; org_usage -= used
```

- Shared content: a chunk linked to another project of the same owner stays
  charged to that project; only this project's links go.
- Idempotent: a second release returns 0.
- Race with a confirm or merge: `Attribute` checks under the same owner lock
  that the project is not deleted and returns 404 otherwise; a confirm that
  committed before the release took the lock is released with the rest.
- Recount bills only live projects: `ListProjectIDsByOrg` and
  `SetOrgUsageFromProjects` filter `deleted = false`, and
  `ListUnbilledProjectIDsByOrg` (deleted or BYO) zeroes their usage.
  `OrgStorage` lists a deleted project with `deleted: true` and 0 bytes.
- Restore (`Project.Restore`) calls `RestoreProject` in the same transaction:
  under the owner lock it recomputes the project's counter from its chunk
  rows, adds the difference to the org counter and fails
  with 402, changing nothing, when the bytes no longer fit. Own-storage
  projects are never charged. After the retention
  (`STORAGE_PURGE_RETENTION_DAYS`) `nipad-ee` purges the project for good; see
  `docs/plans/STORAGE_RECLAIM.md`. There is no org delete yet.

## Buying additional storage

Storage is bought through the SaaS billing module (`ee/billing`, Paddle); see
`docs/BILLING.md` for the plans, flows and webhooks. Billing never adds seam
methods: it writes the computed quota to `owner_quota.quota_bytes`, which
presign/confirm/merge read on every operation.

SaaS self-registration seeds every new account with the free-tier baseline
(`SAAS_FREE_QUOTA_BYTES`, default 15 GiB) through the same `owner_quota` row;
see docs/SAAS_ONBOARDING.md. In SaaS mode the ledger's missing-row default is
also `SAAS_FREE_QUOTA_BYTES` (not `STORAGE_LEDGER_DEFAULT_QUOTA_BYTES`), and at
startup `billing.Service.ReconcileQuotas` rewrites every stored
`quota_bytes` that differs from the current entitlement, so a raised free tier
or changed seat/pack sizes reach existing owners (see docs/BILLING.md).

### Admin override (`override_bytes`)

`owner_quota` has two quota columns:

- `quota_bytes`: the computed quota, written by the billing module
  (`Ledger.SetComputedQuota`) or seeded at registration. NULL or 0 is
  unlimited.
- `override_bytes`: the super-admin override. NULL means no override; any
  value, including 0 (unlimited), wins over `quota_bytes`.

The effective quota is `COALESCE(override_bytes, quota_bytes)`; a missing row
falls back to `STORAGE_LEDGER_DEFAULT_QUOTA_BYTES` (`SAAS_FREE_QUOTA_BYTES`
in SaaS mode). `PUT
/api/v1/admin/billing/owners/{user}/quota` sets the override (a null
`quota_bytes` overrides to unlimited) and `DELETE` on the same path clears it,
so the computed quota applies again. Billing never touches the override, and
the override never changes what billing computes.

## REST API

`ee/storageusage.RegisterRoutes` is attached to the authenticated `/api/v1`
WebService through `serverapp.WithRoutes` (go-restful rejects a second
WebService with the same root path, so extensions share the main one). With the
ledger disabled the routes are not registered and answer 404, so clients can
feature-detect the capability.

| Route | Guard | Purpose |
|---|---|---|
| `GET /api/v1/orgs/{org}/storage` | org owner or global admin | usage, quota, per-project breakdown for one org |
| `GET /api/v1/billing/me` | authenticated | owner quota, aggregate usage, per-org breakdown |
| `PUT /api/v1/admin/billing/owners/{user}/quota` | super admin | set an owner's quota override (`quota_bytes` null = unlimited) |
| `DELETE /api/v1/admin/billing/owners/{user}/quota` | super admin | clear the override so the computed quota applies |
| `PUT /api/v1/admin/orgs/{org}/billing-owner` | super admin | transfer an org's billing owner |
| `POST /api/v1/admin/orgs/{org}/storage/recount` | super admin | rebuild ledger + counters for one org (live projects only) |

## Config and wiring (`ee/cmd/nipad`)

- `internal/config`: `StorageLedger` (`STORAGE_LEDGER`, empty = off, `cloud`
  enables the ledger) and `StorageLedgerDefaultQuotaBytes`
  (`STORAGE_LEDGER_DEFAULT_QUOTA_BYTES`, default 15 GiB, 0 = unlimited).
- `SAAS_MODE=1` implies `STORAGE_LEDGER=cloud` in `ee/cmd/nipad`
  (`createStorageLedger` falls back to the cloud ledger when the setting is
  empty): registration seeds an `owner_quota`, so the ledger must exist for
  that quota to be enforced and visible.
- The free `cmd/nipad` ignores `STORAGE_LEDGER` (it wires no ledger), so a free
  server started with the setting still runs unlimited and the storage routes
  answer 404.
- `ee/cmd/nipad` builds the ledger after `eedb.MigrateUp`, attaches it with
  `chunkUsecase.WithStorageLedger(ledger)` and registers the routes with
  `serverapp.WithRoutes` only when the ledger is enabled.
- The ledger is a thin object over `*sql.DB` built with `dbtx.New`, so every
  query resolves the transaction carried in the context and `Attribute` is one
  atomic transaction.

## Web UI

- `web/src/api/endpoints.ts`: `getOrgStorage` (returns null on 404 for feature
  detection), `getMyBilling`, `setOwnerQuota`, `clearOwnerQuota`,
  `setOrgBillingOwner`, `recountOrgStorage`.
- `OrgSettingsPage`: storage card (used/quota progress, per-project table,
  super-admin recount and billing-owner transfer), hidden when the API 404s.
- `/settings/billing`: the owner's aggregate usage, per-org table and quota,
  plus a super-admin quota override editor (set, set unlimited, remove), and
  the plan and checkout controls when billing is on (`docs/BILLING.md`). The page is always linked from the header
  and the profile settings nav (no feature detection); when the server has no
  ledger it shows the "Storage billing is not enabled on this server." empty
  state.

## Recount / backfill

Required once when enabling the ledger on an existing deployment and useful for
repair. `RecountOrg` rebuilds one organization's counters in a single
transaction under the owner's advisory lock: every billed project's counter
becomes the sum of its own `chunks` rows (`SetProjectUsage`; the chunk row is
the project's link since per-project chunks), deleted and own-storage projects
are zeroed (`ListUnbilledProjectIDsByOrg`, `ResetProjectUsage`), and the org
counter is derived from the projects (`SetOrgUsageFromProjects`). It walks no
history or tree rows. It is exposed as the super-admin REST route.

## Testing

- `ee/storageusage`: postgres testcontainers suite for every method — lazy
  owner seeding, link idempotency and exactly-once counter increments, quota
  rejection rollback (no links, no counter changes), unlimited paths, shared
  quota across an owner's orgs, transfer moving the aggregate, recount
  repairing drift, release of a deleted project (shared content, idempotency,
  joining the caller's transaction, deleted projects rejected by `Attribute`
  and skipped by recount).
- `internal/usecase`: the seam is covered with a gomock ledger (presign
  headroom, confirm attribution, merge chunk attribution).
- `ee/e2e`: real-ledger integration through `Chunk` — a push over quota fails
  with 402, the retry after raising the quota succeeds; deleting a pushed
  project through `uc.Project.Delete` releases exactly its bytes, audits
  `released_bytes`, and a recount agrees.
- Ginkgo client suite (`tests/`): ee runs enable `STORAGE_LEDGER=cloud`
  (`NIPA_TEST_STORAGE_LEDGER`, default cloud); the storage spec trips the
  quota, raises it over the admin API, verifies the retry and checks the
  storage/billing endpoints, while the free run asserts the routes 404.

## Open questions

1. Should owners be able to lower their own quota, or only buy above the
   current value? (Recommendation: purchase-only; admins can set anything.)
2. Do soft-deleted projects keep billing? Settled: no, a delete releases the
   project's bytes immediately (see "Releasing a deleted project").
3. Rejected/unreferenced content is never billed; `nipad-ee`'s chunk GC
   (`CHUNK_GC_MODE`, see `docs/internals/protocol.md`) deletes it from the
   bucket once nothing references it.

## Acceptance criteria

- With `STORAGE_LEDGER=cloud`, an owner's orgs share one quota; another owner's
  orgs are unaffected.
- A push that would exceed the quota fails with a 402 whose message names used,
  quota and needed bytes; no chunks are linked; the retry after a quota change
  succeeds without re-uploading.
- `GET /api/v1/billing/me` and `GET /api/v1/orgs/{org}/storage` report numbers
  that match the ledger after a recount.
- `recount` on a database pushed before the ledger existed reconstructs the
  same usage the online path would have produced.
- With the ledger disabled the free behavior is byte-for-byte unchanged (no ee
  tables, no extra queries, no endpoints).
