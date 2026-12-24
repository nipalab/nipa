# Proto, gRPC and chunk transfer internals

Agent-oriented implementation notes (moved from AGENTS.md). User-facing design docs live one level up in `docs/`.

## Proto / gRPC

- Source is `internal/grpc/proto/server.proto`; service `NipaService` with
  `LoginWithUsernamePassword`, `LoginWithRefreshToken`; branch RPCs
  `GetListBranch`, `GetBranch`, `GetBranchByName`, `GetDefaultBranch`,
  `CreateBranch`, `RenameBranch`, `DeleteBranch`, `SetDefaultBranch`,
  `SetBranchProtection`; tag RPCs `ListTags`, `GetTagByName`, `CreateTag`,
  `DeleteTag`; history/tree RPCs `GetTreeManifest`, `GetCommitLog`,
  `GetCommit`, `WalkCommits`, `GetMergeBase`, `MergeFastForward`; merge-request
  RPCs `CreateMergeRequest`, `UpdateMergeRequest`, `ListMergeRequests`,
  `GetMergeRequest`, `MergeMergeRequest`, `CloseMergeRequest`,
  `ReopenMergeRequest`, `CheckMergeRequest`, `ListMergeRequestCommits`,
  `GetMergeRequestDiff`; review RPCs
  `SubmitMergeRequestReview`, `ListMergeRequestReviews`,
  `GetMergeRequestReviewState`, `WithdrawMergeRequestReview`,
  `DismissMergeRequestReview`, `ListMergeRequestThreads`,
  `AddMergeRequestComment`, `ReplyMergeRequestThread`,
  `UpdateMergeRequestComment`, `DeleteMergeRequestComment`,
  `ResolveMergeRequestThread`, `DeleteMergeRequestThread`,
  `ListMergeRequestReviewRequests`, `RequestMergeRequestReview`,
  `RemoveMergeRequestReviewRequest`, `ListMergeRequestTimeline`, `StreamMergeRequestDiff`; transfer RPCs `Push`, `PushStream`, `StreamTreeManifest`,
  `GetChunkUploadUrls`, `GetChunkDownloadUrls`, `ConfirmChunkUploads`,
  `ReportCorruptChunks`; file-lock
  RPCs `LockFile`, `UnlockFile`, `ListFileLocks`; browsing RPCs
  `ListMyProjects` (readable projects of the caller's orgs) and
  `ListDirectory` (one directory of a branch or commit, via `Branch.TreeAt`),
  `ListProjectMembers` (reviewer/assignee candidates who can read the project);
  import RPCs `ImportLookup`, `ImportStream` (bidirectional) and
  `ImportSetRefs` (see the Git import flow);
  PBAC
  RPCs `GetMyPermissions`, `CreatePBACRule`, `ListPBACRules`, `DeletePBACRule`,
  `ListProjectPathPermissions`, `SetProjectPathPermission`,
  `DeleteProjectPathPermission`; group RPCs `CreateGroup`, `ListGroups`,
  `AddGroupMember`, `RemoveGroupMember`.
  `rpc` `GetTreeManifest` takes
  `{context{org,project}, branch, path, tree_hash?, recursive, paths,
  commit_id?}` (`paths` = directory prefixes to include, empty = whole tree;
  when `commit_id` is set the manifest is built from that commit's tree — the
  commit must belong to the project, and `tree_hash` is then ignored) and
  returns
  `{branch, root_tree}`. `TreeManifest` carries `tree_hash`, `path`, `sub_trees`,
  `files` (`path, mode, size_bytes, is_binary, chunk_hashes, encoding,
  chunk_sizes`; `chunk_sizes` parallels `chunk_hashes` and is filled by
  `domainFileToPB` from the chunk rows `ListFilesByTree` already joins, so it
  costs no query, and left empty unless every chunk has a size). File `mode`
  is the `pb.FileMode` class, classified from the Unix permission by one rule,
  `domain.ClassifyPerm` (any exec bit → EXECUTABLE, else no write bit →
  READ_ONLY, else READ_WRITE; only `0o777` counts), shared by client status
  (`serverModeFromPerm`) and the push transport (`intToPBFileMode`). A tracked
  file's permission is read through `trackedModeFromPerm`/`pushPerm`, which
  ignore a lock guard's removed write bit and, on Windows (`diskHasExecBit`),
  the executable bit the disk cannot hold: a file tracked as executable stays
  so, a file new to the snapshot is always read-write or read-only there, and
  the executable bit cannot be added or removed from Windows. The server
  stores 0o755/0o444/0o644. Tree hashes include the mode class
  (`internal/treehash`): a file's serialized kind byte is 0 for read-write
  (exactly the pre-mode format, so read-write-only trees kept their hashes), 2
  for executable and 3 for read-only, classified by
  `domain.ClassifyStoredMode` (canonical values, legacy decimal 444/755, zero as
  read-write, anything else by `ClassifyPerm`), the same rule
  `domainFileModeToPB` uses. A mode-only push therefore gets a new tree hash
  and a real commit, and trees shared by hash (one `trees` row per distinct
  directory content) only ever share listings whose modes match. Every
  stored tree hash is in this format: pushes store nothing but hashes of
  what they list, and the tree conversion of a database upgrading from
  before the tree redesign (`server.md` "Upgrading from before the tree
  redesign") recomputed the old ones, so the server runs no hash backfill. A
  client sending the mode-less root hash an older server reported as its
  base tree hash (without a `base_commit_id`) is told the branch moved and
  pushes again after `nipa update`
  (`TestEndToEnd_ModelessRootHashIsAnOutdatedBase`). `GetBranch` takes
  `branch_id` (base36) and `GetBranchByName` takes `name`; both return the branch
  with its head `commit_id`. `CreateBranch` takes `from_branch` and/or
  `from_commit_id`/`from_commit_hash` (exact fork point, base36/hex).
  `GetCommitLog` takes `{context, branch, start_commit_id?, limit, path?}`
  (`path` switches to `Branch.PathCommitLog`: only commits that changed that
  file or folder, read from the path change index over at most 10,000
  first-parent commits, see `server.md`); `ListTags` defaults a missing
  limit to 100.
  `GetCommit` takes
  `{context, commit_id}` (base36; **ID only**, no hash alias) and returns the
  commit detail plus its recursive tree manifest; `WalkCommits` takes
  `{context, start_commit_id, stop_commit_id?, limit}` and returns
  `CommitWalkEntry`s newest-first, both-parents, stop-exclusive. `GetMergeBase`
  takes branch names and/or optional `target_commit_id`/`source_commit_id`
  (base36, take precedence) so a merge base can be resolved for commit pairs;
  `omit_tree` (`Branch.GetMergeBaseCommits`) leaves `merge_base_tree` empty,
  and `client/grpc.GetMergeBase` always sets it and streams the tree, so the
  answer never carries a whole tree (absent = the old inline tree).
  All are project-scoped in the usecase because `CommitGet`/`CommitGetByHash`
  have no project filter, and commit IDs are server-local (snow) identifiers.
- **Chunk transfer is presigned HTTP, not gRPC streaming.** `GetChunkUploadUrls`
  (project write; refs carry `hash` + exact `size_bytes`) and
  `GetChunkDownloadUrls` (`commit_ids` + optional `paths` prefixes + `hashes`;
  the handler makes one `Branch.DownloadableChunks` call, which compiles the
  read filter once and returns the allowed hashes plus the `ChunkReadScope`.
  Commits (non-empty, base36, of the project) and prefixes are validated for
  every caller. A caller whose read right covers every path
  (`PathFilter.Unrestricted`, the same callers who get whole pack URLs) is
  checked against the project's chunk rows only
  (`ProjectChunkRecords`, wired with `Branch.WithChunkRows(repos.Push)`): one
  indexed lookup per page, no walk, no cache, so it does not grow with the
  repository. A chunk uploaded but not yet committed is therefore downloadable by
  such a caller who knows its hash; they can read every commit anyway. A
  path-restricted caller gets the visible set: the union of the referenced
  commit trees narrowed by the rules and the prefixes —
  `Branch.VisibleChunks(projectID, commitIDs, paths)`. The walk
  (`collectVisibleChunks`) goes level by level over all commits at once with
  `ListFileMetaByTrees`, `ListChunksByFiles` (readable files only) and
  `ListTreeChildrenByTrees`, so it costs about three statements per tree level,
  not per directory. It is cached in `visibleChunkCache` (2 min idle TTL,
  `CHUNK_VISIBILITY_CACHE_HASHES` hashes, default 2M, one walk for concurrent
  misses, compute bounded by `CHUNK_VISIBILITY_TIMEOUT_SECONDS`, default 30) so
  a clone's download windows walk the trees once. An answer bigger than the
  whole cache cannot be kept and is recomputed per window. The server logs that
  once per key and TTL and counts it as
  `nipa_visible_chunks_cache_total{result="oversize"}`; a compute timeout is
  logged as well. The key (`visibleChunksKey`) is project, commits, paths and
  the SHA-256 of the caller's read filter fingerprint
  (`PathFilter.appendFingerprint`, the encoding of manifest view tokens) and
  holds no caller id: the filter is compiled on every call (one
  `Permission.load`, a map lookup while the 30 s rule cache is warm), so an
  answer is a pure function of its key, callers with equal rules share an
  entry, and a grant or revoke changes the key instead of needing an
  invalidation (the old entry just idles out; a filter without a fingerprint
  is not cached). Never add an input to the walk without adding it to the key.
  Chunk visibility is therefore exactly as fresh as `Permission.load`: at once
  on the instance that served the rule/group/org-member change, at most
  `permissionCacheTTL` (30 s) later on the other `nipad-ee` instances. URLs
  already signed keep working until they expire (`CHUNK_PRESIGN_TTL_SECONDS`).
  Project access is checked on every call — and requested hashes are filtered first) return one
  page of signed paths built by `internal/chunkurl` (downloads:
  `/api/chunks/{org}/{project}/{hash}?op=get&exp=&sig=`; uploads go in bundles,
  below), HMAC-SHA256 with `CHUNK_URL_SIGNING_KEY`,
  constant-time verify, TTL `CHUNK_PRESIGN_TTL_SECONDS` default 3600s) — or
  absolute backend presigned URLs when the store implements
  `storage.DirectTransferStore` (S3). The
  client then PUTs/GETs bytes directly over HTTP through adaptive transfer
  limiters (`internal/client/grpc/transfer.go`), one per kind of transfer
  (`Client.uploads` for direct presigned chunk PUTs, `Client.bundleUploads`
  for bundle PUTs, `Client.downloads`; each a `transferPool` of limiter +
  tuner): direct uploads start at 16 within [8, 64], bundle uploads at 16
  within [16, 64], downloads at 64 within [4, 256]. The floors differ on
  purpose: a direct upload goes to an object store that answers overload with
  503 SlowDown, so halving to 8 is still a back-off, while a bundle upload
  goes to the Nipa server (proxy mode, and always on the free `nipad`), which
  queues bundle bodies behind its proxy buffer and store-write slots instead
  of failing them, so fewer than 16 bundles in flight only idles the link (a
  load test on R2 sat at 4 in flight and 69 MiB/s against 110 MiB/s pinned at
  16). Pin them with `NIPA_UPLOAD_WORKERS` / `uploadWorkers` (both upload
  pools, any value up to 64, floors do not apply to a pin) and
  `NIPA_DOWNLOAD_WORKERS` / `downloadWorkers` in `~/.config/nipa/config.json`
  (env > config > default; pinning disables that direction's tuners only).
  The tuner hill-climbs on throughput measured over windows of >= 64 MiB and
  >= 2 s (or 30 s on a slow link), counting both bytes and objects (chunks:
  one per direct PUT or plain GET, a bundle's entries, a ranged GET's parts):
  a window > 5% above the best recent bytes/s adds an eighth of the limit (at
  least 4, so a low limit climbs back in measurable steps); a flat window
  holds it (every 8 flat windows it probes one step up and undoes the step if
  nothing improves); a window whose bytes/s **and** objects/s are both below
  70% of their best recent values cuts a quarter. bytes/s falling alone is a
  shift to smaller objects (the small-file part of a dataset, where request
  latency dominates), not congestion, and counts as flat: cutting on it used
  to walk a push to the minimum. Every retryable failed attempt (network
  error, stall including an early stall restart, 5xx, 408, 429, reported from
  `retryTransfer`) halves the limit, at most once per 2 s. A cut clears the
  references so the next window is the new baseline, followed by a probe up;
  both bests decay by 10% per flat window so an old burst cannot hold the
  limit down. Every change is logged with `slog.Debug` ("transfer concurrency
  changed", pool, from, to, reason; shown with `NIPA_LOG_LEVEL=debug`) and
  added as a `transfer.limit` event to the active span (`NIPA_TRACING`).
  Completed jobs feed the tuner from `runChunks`; cancellations and final
  non-retryable failures do not. `defaultHTTPClient` pools 256 connections per host (the
  larger maximum), so the transport never caps a limit the tuner chose.
  The limiter counts issued slots (free tokens plus held ones) under its
  mutex, never "held" after the token left the channel: that count missed
  workers between the receive and the increment, so a raise admitted every
  waiting worker at once and the tuner measured the flood, then a drop.
  **Chunk protocol and per-project scope.** Dedup is per project: a chunk
  belongs to exactly one project (`chunks.project_id`, `UNIQUE (project_id,
  hash)`), two projects holding the same bytes store them twice, and the
  project's chunk row is its link to the content (no possession proofs, no
  challenges, no claim round) for a caller who may read every path; a
  path-restricted caller is answered only from the chunks granted to them
  (**Path-restricted uploaders** below). The chunk RPCs (the three transfer RPCs and
  `ReportCorruptChunks`) carry `chunk_protocol`
  (`chunkproof.Protocol`, 4: per-project scope, bundle uploads with v2
  receipts, chunk packs with ranged download URLs) on request and response: the server answers an
  older or missing version with `FailedPrecondition` and an "upgrade nipa"
  hint (`internal/grpc/server/chunk.go` `checkChunkProtocol`), and the client
  refuses a response without the current version (an older server) with a
  409 and the hint "upgrade the nipa server" (`checkServerChunkProtocol`).
  **Presign** (`PresignUploadURLs`) looks up the page's hashes in the
  project's rows (one batched `ProjectChunkRecords`: size, location and pack
  state): no row = needs upload, no store check (B4: a fresh push makes no
  existence checks); a loose row and the object present (`Exists`, through a
  server-wide limit of 64 concurrent checks, `presignExistsLimit`) =
  `already_stored`, no URL; a packed row is answered from its pack's state
  (`stored`/`retired` = present) with no store request (with a GC guard the
  protected rows are read again after `Protect`, so a row a sweep removed
  meanwhile reads as missing); a row but the
  object (or pack) lost = needs upload again; presign first protects the recorded
  chunks from the GC (clears marks). A chunk that needs an upload gets a
  direct presigned URL (direct mode, see below) or, when the store takes
  uploads through the server, no URL: the page's response carries one
  `bundle_url` with `bundle_max_bytes`/`bundle_max_chunks` instead
  (`UploadPresign`). **Confirm**
  (`ConfirmUploads`) protects the batch from the GC, trusts hashes the
  project already has a row for (size from the row), and verifies the rest:
  a valid receipt (`ConfirmChunkUploadsRequest.receipts`, `ChunkReceipt{hash,
  receipt}`, see below) means the server hashed the bytes itself, so its
  signed size is used with no store read; anything else (direct uploads, an
  invalid, expired or other-project receipt) is read back from the project's
  own key, streamed (`storage.ChunkOpener.Open`, which `LocalStore` and the
  S3 store implement; other stores fall back to `Get`) through
  `io.LimitReader(MaxChunkSize+1)` into `chunkproof.Verifier`, which computes
  the plain BLAKE3 hash; an object larger than `chunker.MaxChunkSize()` or
  not matching its hash counts as missing and is deleted from a
  `DirectTransferStore` (garbage at a create-only key would block the real
  content). `CHUNK_VERIFY_MODE` (`readback` default | `head`, validated at
  config load, `Chunk.WithVerifyMode`; an unknown mode keeps `readback`)
  can replace that read-back with a metadata-only check (`Chunk.headCheck`):
  `ChunkStore.Size` on the raw store (a `StatObject`/HEAD on S3, a stat on
  disk; confirm unwraps the pack-aware reader first, so a row never answers
  for the object), missing = reported missing, size `<= 0` or over
  `chunker.MaxChunkSize()` = treated as a failed read-back
  (`nipa_chunk_verify_failures_total{stage="confirm"}`, deleted from a
  `DirectTransferStore`, reported missing), otherwise present with the
  store-measured size. Every `ChunkStore` has `Size`, so there is no store
  for which head mode could skip the check altogether. The trade-off: in
  `head` mode nothing on the server checks that directly uploaded bytes match
  their hash; a bad object stays at its create-only key with a row saying it
  is stored, the damage is limited to that one project (chunks are per
  project), and clients detect it on download by the hash mismatch and
  report it (**Corrupt chunk reports**, below), which removes it.
  Receipted chunks are unaffected by the mode. All confirms share one
  server-wide semaphore of `CHUNK_VERIFY_CONCURRENCY` read-backs or size
  checks (default 64, `<= 0` = default, `Chunk.WithVerifyLimit` via
  `UsecaseDeps.Config`). Then, in one
  transaction (`Chunk.WithTransactor`, the `dbtx` transactor), the ledger
  attributes the new rows (`ledger.Attribute`, quota, S5) and the project's
  rows are inserted (`InsertChunkRows`: chunk rows with their location,
  `pack_id`/`pack_offset` from the receipt or NULL for a loose object, plus
  their `project_chunk_uploads` markers, `pushbatch` JSON statements, deduplicated,
  sorted by hash so concurrent postgres confirms take index locks in the same
  order, 1000 rows per statement, `ON CONFLICT DO NOTHING`), so no row is
  visible before the quota accepted it and a refused quota leaves none. An
  existing row keeps its location (a retried bundle or a concurrent push of
  the same content: the new copy is dead bytes in its pack), except a row
  whose content is lost (`Chunk.lostRows`): its pack is not readable (pack
  state, no store request) or, for a loose row a packed receipt names new
  bytes for, its object is missing (one `Exists`, only in that case, the
  presign B4 found it missing too). Those rows move to the receipt's
  location in the same transaction (`RelocateChunks`, one compare-and-set
  `UPDATE ... WHERE pack_id/pack_offset IS NOT DISTINCT FROM` the old
  location per row, so a concurrent move wins); only server-signed locations
  reach it. The
  recorded size is always measured by the server. A client runs at most
  `maxConcurrentConfirms` (3) confirms at once across its upload windows
  (`Client.confirmSlots`; a waiter gives up when its context ends), so one
  window's read-back overlaps the others' PUTs while the server's
  verification load per client stays bounded (SQLite servers rely on
  `_txlock=immediate` + `busy_timeout`). `UploadChunks` presigns, PUTs and
  confirms a window in batches of `uploadBatch` (1000) chunks, one confirm per
  attempt (already-stored chunks are not confirmed: presign protected them and
  a confirm would read them back); chunks reported missing are presigned and sent again (up to
  `maxUploadAttempts`, 3). A 412 on a create-only PUT means the object was
  stored meanwhile; the confirm reads it back.
  **Path-restricted uploaders (no existence oracle).** Everything above is
  what a caller whose read right covers every path gets
  (`usecase.WholeProjectUploader`). The handlers build a
  `usecase.ChunkUploader` (`Branch.ChunkUploader`: claim user +
  `ChunkReadScope`, from the rule set `EnsureProjectAccess` just cached, so no
  statement) and call `Chunk.PresignUploadURLsAs` / `ConfirmUploadsAs`; the
  plain `PresignUploadURLs` / `ConfirmUploads` are the whole-project form.
  For any other caller the project's rows would tell whether content exists in
  folders they cannot read, so they are answered only from the rows known to
  them (`Chunk.knownChunks`): granted, or visible to them under the download
  rule in the request's `commit_ids` (added to `GetChunkUploadUrlsRequest`
  and `ConfirmChunkUploadsRequest`, field 6; no protocol bump, an absent list
  means grants only). The client sends its base commit and a merge's second
  parent (`ChunkScope.CommitIDs`, `pushStagedEffect`'s `uploadCommits`).
  `Branch.ChunkUploader(ctx, project, commitIDs)` validates them for a
  restricted caller only, the way downloads do (`resolveVisibleCommits`: each
  a commit of the project, one `GetCommit` each, every call, so a bad id fails
  whatever the page holds; no project read access = grants only), and keeps
  the read filter; the visible set comes from `visibleChunksUnder` (the
  shared `visibleChunkCache`, warm after the clone or update of the same
  commit) and is asked for only when some row of the page is not granted. A
  known row is not hidden for the quota checks either. Grants live in
  `chunk_grants` (sqlite
  `000032`, postgres `000023`: `(chunk_id, user_id)` PK, `chunk_id` FK to
  `chunks` `ON DELETE CASCADE`, so a grant dies with its row and, ids never
  being reused, never vouches for a later row; `ChunkGrantRepository` on the
  push repositories, `GrantChunks` = one `INSERT ... SELECT ... ON CONFLICT DO
  NOTHING` per 1000 hashes joining the project's rows, `GrantedChunks` = one
  `SELECT` per 500): the chunks they proved to hold. Presign drops the rows
  not known to them right after `ProjectChunkRecords` (one batched
  `GrantedChunks` per page, only when the page found rows), so those read as
  "no row" (needs upload, no `Exists`, not protected), and `checkHeadroom`
  counts their attributed bytes as new (one more lookup over the attributed
  refs). Their needs-upload chunks always go in bundles (`directUploads`
  returns false for them unless the project is `External`): a create-only
  direct PUT would answer 412 for a hidden object and prove nothing about
  their bytes. Confirm (`uploadAccess`): in bundle mode a chunk of theirs is
  present only with a valid receipt or when known (the store is not read for
  the others, so an object another user left at the key never vouches for them);
  on own storage (direct, no receipts) a chunk is present when it reads back
  but only a row the confirm creates is granted. A present row not known
  to them is not recorded or charged again (one row, one loose object: the
  bundle rewrote the same key), but the quota is asked `Headroom(new + hidden
  bytes)` first, so a refusal is the one new content would get. The answer is
  the same `missing` list as for fresh content. What they sent (receipted, or
  a new row) is granted in the confirm's transaction, after the rows
  (`recordChunks`' `grant`). `Push.checkChunkAccess` (`WithChunkAccess(repos.Push,
  branch)`, after the base check, before the tree is built) then refuses a file
  of theirs naming a chunk neither granted to them nor visible to them in the
  head or second parent (`Branch.visibleChunksUnder` = the download rule, from
  `visibleChunkCache`, only for the hashes not granted), with
  `missing chunk data for <hash>` (first in file order), the error a chunk
  without a row gets, so a hidden hash learnt elsewhere is not a read.
  Whole-project callers return after the cached filter check: no statement.
  Costs for restricted callers, per presign page: `ProjectChunkRecords` (as
  before), one `GetCommit` per named commit, one grant lookup when the page
  found rows, the visible set when one of those rows is not granted (a cache
  hit, or a walk of about three statements per tree level), +1 grant lookup
  for the quota projection when a ledger is attached. Confirm: the same
  commit lookups, one grant lookup when rows exist, one grant write. Push: one
  grant lookup, the visible set only for non-granted hashes. They re-upload a
  chunk only when it exists solely in paths hidden from them (or, with no
  commits named, any chunk they did not send themselves). Residual: timing (the extra
  lookup when a page has rows; re-upload work), pack mode stores a
  re-uploaded hidden chunk again as unreferenced bytes in the new pack (no
  row, no quota; avoiding it would need `StoreBundle` to read rows and a
  receipt naming the old location, which the client can decode), own-storage
  projects keep direct PUTs whose 412 still shows existence, and on own
  storage a confirm racing another user's direct upload of the same new hash
  can be granted it. Tests: `internal/usecase/chunk_grants_test.go`,
  `push_chunk_access_test.go`, `internal/e2e/chunk_oracle_test.go` (incl. the
  cost pin `TestEndToEnd_ChunkGrantCost`), `ee/e2e/chunk_oracle_test.go`.
  **Corrupt chunk reports** (`ReportCorruptChunks`, `Chunk.ReportCorruptChunks`
  in `internal/usecase/chunk_report.go`; it adds an RPC but does not change
  the chunk wire contract, so `chunkproof.Protocol` stays 4). A client whose
  downloaded chunk fails its hash or length check reports the hash; the
  server never trusts the report. Request: project context, the download's
  `commit_ids`/`paths` and at most `MaxCorruptChunkReport` (100) hashes (more
  = 400, checked before anything else); authorization is exactly the
  download's: `Branch.DownloadableChunks` (project read, then the per-path
  visibility filter or the chunk rows for an unrestricted reader) filters the
  hashes first, and invisible ones get no result. Per visible hash: no row
  = `MISSING`; a packed row = `SKIPPED` (not read, nothing deleted: a pack's
  bytes were hashed by the server when it wrote them and packs are never
  rewritten; pack bit rot surfaces as the pack-aware reader's hash error);
  a loose row is read back from the raw store with the confirm read-back's
  check (`hashStored`: streamed plain BLAKE3, `MaxChunkSize`+1 limit, through
  `verifySlots`) whatever `CHUNK_VERIFY_MODE` says: missing = `MISSING`,
  matching = `INTACT`, otherwise `nipa_chunk_verify_failures_total{stage="report"}`,
  a warning log (project, hash) and `dropInvalidChunk` (`REMOVED`), or
  `DAMAGED` when the store cannot delete (no `DirectTransferStore`: the free
  local store, whose bundle writes would also skip an existing file) or the
  project is read-only. Rows are never deleted or changed: presign finds the
  loose row's object missing and issues the upload again, and confirm
  verifies the new bytes like any non-receipted chunk (in `head` mode, again
  only by size). Maintenance class write; no audit entry, no rate-limit
  bucket of its own (the per-user gRPC bucket applies). No GC guard is taken:
  the report records nothing, and a sweep removing the same row or object
  is harmless. Reports of the same hash on one instance serialize on one of
  64 locks (`Chunk.reportLock`), so two reports cannot both read the bad
  bytes and the second delete a correct re-upload. Remaining windows: (1)
  across `nipad-ee` instances that lock does not hold, so instance B reading
  the bad object, A deleting it, a client presigning, uploading and
  confirming the correct bytes, then B deleting them, all inside B's
  read-to-delete gap, deletes good bytes; (2) on one instance, a proxy-mode
  bundle `Overwrite` (unconditional) of the correct bytes landing between the
  report's read and its delete is deleted too (the client presigned while the
  key was empty, before the bad object arrived). Both leave a row whose
  object is missing (downloads 404, the next presign uploads again), never
  wrong bytes. Known edge: the kept row keeps the size measured from the bad
  object (head mode records the store's size) and confirm keeps a recorded
  row's size, so a re-upload of a different length leaves the row and the
  ledger charge at the bad size; with packs on, a packed receipt then
  relocates that row (`lostRows`) and pack reads use the wrong length.
  Fixing it needs a size update query (SQL), so it is left open. **Client**:
  every downloaded chunk check (`downloadChunksStream`'s buffered hash check,
  the direct-write `receiveTarget` length/hash check, the object-cache
  `LocalRepo.StoreChunkFrom` and the transport's oversized body) returns a
  `domain.CorruptChunkError`; `downloadChunksStream` (all downloads go
  through it) reports it through `grpc.Client.ReportCorruptChunks` (once per
  org/project/hash per `Client`, answers remembered, failures too; a
  15 s timeout on a context detached from cancellation) and returns a
  `domain.ReportedChunkError` that wraps the mismatch unchanged and appends
  the outcome and what to do. A failed or unimplemented report only changes
  that advice. There is no re-upload command: a push presigns only the
  chunks of staged files, `nipa add` skips a file whose stat fingerprint
  still matches the snapshot, so whoever has the content must stage it again
  (touch or rewrite it, then add) and push; that push uploads the missing
  chunk even when the content is unchanged (`ee/e2e`
  `TestEnterpriseCorruptChunkReportRepairs`).
  **Upload mode, bundles and receipts.** `CHUNK_UPLOAD_MODE` (`direct`
  default | `proxy`, validated at config load, `Chunk.WithUploadMode`) decides
  where a client uploads to a `DirectTransferStore`: `direct` hands out the
  store's create-only presigned URLs, one PUT per chunk; `proxy` makes presign
  (`Chunk.directUploads`) hand out a signed bundle URL instead. It applies to
  the server's own store only: an own-storage project (`ProjectStore.External`)
  always uploads direct, and a store without direct transfers (free `nipad`,
  local) always uses bundles. There is no single-chunk upload route (deleted
  with protocol 3). **Bundle URL**: `chunkurl.BundlePath`,
  `/api/chunk-bundles/{org}/{project}?size=&count=&exp=&sig=`, HMAC-SHA256
  (hex) under `CHUNK_URL_SIGNING_KEY` over the domain label
  `nipa-chunk-bundle:v1`, org, project, `size` (largest body,
  `CHUNK_BUNDLE_MAX_MIB`, default 64, `<= 0` = default, never below one
  largest chunk, `Chunk.WithBundleMax`), `count` (the page's chunks that need
  an upload) and the expiry; one URL serves any number of bundles until it
  expires. **Body** (`internal/chunkbundle`): entries of `hash (32) |
  length (u32 big-endian) | bytes`, nothing between or after; the client's
  `Encoder` streams it from memory without copying, the server's `Decoder`
  reads it into one arena of the body's size and BLAKE3-checks every entry as
  it arrives (fuzzed: `FuzzDecode`). **Handler** `ChunkHandler.PutBundle`
  (not behind the bearer filter, the signature is the capability; maintenance
  class write; rate limited in the chunk bucket with `/api/chunks/`): verify
  the signature, require a `Content-Length` in `1..size`, resolve the project,
  reserve that many bytes from the server-wide budget (`CHUNK_PROXY_BUFFER_MIB`,
  default 256, `<= 0` = default, `Chunk.WithProxyBuffer`/`ReserveUploadBuffer`,
  a weighted semaphore; a body larger than the budget takes all of it, a
  request cancelled while waiting gets 503), read through `MaxBytesReader`,
  then `Chunk.StoreBundle`: decode and verify every entry before any write
  (bad hash, length 0 or over `chunker.MaxChunkSize()`, truncation, trailing
  bytes, more than `count` entries = 400 and nothing written), drop repeated
  hashes (first wins), then store them through `Chunk.storeChunks`
  (`internal/usecase/chunk_writer.go`), the one place server-side chunk bytes
  reach a project's store: it clears the GC marks of the batch
  (`ChunkGCGuard.Protect(project, hashes)`, so a sweep cannot remove an
  object between the write and the confirm that trusts the receipt), then
  writes either one pack (packs on, see **Packs** below) or each chunk as its
  own (loose) object, concurrently through a server-wide limit of
  `CHUNK_STORE_WRITE_CONCURRENCY` writes (default 64, `<= 0` = default,
  `Chunk.WithStoreWriteLimit`, the `fanOut` helper presign and confirm use;
  the first failure cancels the others): a store implementing
  `storage.ChunkOverwriter` (S3) gets an unconditional single-part
  `Overwrite` with no `Exists` first (it replaces garbage an earlier direct
  upload left at the key), other stores `Put` (which skips content they
  hold). minio-go signs that PUT with `UNSIGNED-PAYLOAD` over https and with
  the streaming payload signature over plain http
  (`TestStore_PutPayloadSigning`). No row or quota is touched at upload. The
  200 answer is JSON `[{hash, receipt}]`, one per stored chunk. **Receipts**
  (`chunkproof.NewReceipt`/`VerifyReceipt`, stateless): base64url(expiry ‖
  size ‖ location) "." base64url(HMAC-SHA256 under `CHUNK_URL_SIGNING_KEY`
  over the domain label `nipa-chunk-receipt:v2`, project id, hash and the
  whole payload); the location is a kind byte plus the kind's fields:
  `LocationLoose` (1, no fields) or `LocationPack` (2, pack id u64 + offset
  u64; the length is the receipt's size), so a client cannot make confirm
  record a location that points at other bytes; expiry is the
  presign TTL and both blue/green colours share the key. v1 receipts are
  refused. A receipt no longer proves possession (nothing to prove within one
  project); it spares the read-back and carries the server-measured size
  (and location) to confirm. **Client** (`uploadAttempt`,
  `internal/client/grpc/bundles.go`): presign, then the page's chunks without
  a URL are split by `splitBundles` into bundles within the signed size and
  count (one per 32 MiB window in practice), each PUT through the upload
  transfer pool as one limiter slot with an exact `Content-Length`, the body
  streamed from memory and watched by the stall guard; transient failures are
  retried by `retryTransfer` (the whole bundle), a bundle still failing with a
  retryable error is reported to the tuner (`retryLater`, which does not stop
  the other transfers) and left out of the confirm, so the next attempt sends
  it again whole (up to `maxUploadAttempts`, then "upload incomplete" with the
  cause). Receipts are kept only from a relative (server) bundle URL and only
  for the bundle's own hashes, and go into `ConfirmChunkUploadsRequest.receipts`.
  Direct mode keeps one PUT per chunk to the store's URL.
  Receipts never skip the rows, the ledger or the quota. Server-generated
  merge content is stored with `Chunk.StoreChunks` (the same `storeChunks`,
  object only, hashes checked first, returning each chunk's location) and
  recorded by `RecordStoredChunks` (ledger, then rows at those locations,
  plus `lostRows` relocations of existing rows whose content was lost,
  one transaction) before `ApplyPushAll`.
  **Packs** (`CHUNK_PACKS`, `off` default; `on` requires
  `CHUNK_UPLOAD_MODE=proxy` and a `storage.PackStore` default store, checked
  at `nipad-ee` startup by `validateChunkPacks`; free `nipad` ignores it,
  its local store has no packs). `storeChunks` packs when the project is on
  the server's own store (not `External`), the store implements
  `storage.PackStore` (`ee/storage/s3`: `PutPack` single-part exact length,
  `GetRange` = one ranged GET, `PresignPackDownload`, `DeletePack`) and
  `Chunk.WithPacks(node)` is set: every chunk of the call (a bundle, a
  merged file; large chunks too) goes into one object
  `packs/<project base36>/<pack id base36>` (`storage.PackKey`, under the
  store prefix): insert a `chunk_packs` row (`state = 'pending'`, snow id,
  `size_bytes`, `chunk_count`), one `PutPack` (the body streams from the
  decoded bundle's memory, `pack.Pack.Reader` seeks for retries), set
  `stored`, return `(pack_id, offset)` per chunk for the receipts. A
  failure after the insert leaves a pending row for the GC; no receipt names
  it. Format (`internal/storage/pack`, fuzzed `FuzzReadIndex`): `"NPK1"`,
  the chunks back to back (offsets from the object start), an index of
  `hash 32 | offset u64 | length u32` per chunk, then `index offset u64 |
  "NPK1"`; the index makes a pack self-describing. Schema (sqlite 000030,
  postgres 000021, sqlite only for parity): `chunk_packs (id, project_id
  cascade, size_bytes, chunk_count, state pending|stored|retired,
  created_at, gc_marked_at)`, `chunks.pack_id` (FK) + `pack_offset` (both
  NULL = loose), partial indexes on `chunks.pack_id` and
  `chunk_packs.gc_marked_at`. **Reads**: `serverapp.BuildUsecases` wraps the
  stores in `usecase.PackedReads(stores, repos.Push)`: for a project on a
  `PackStore` (not `External`) `ForProject` returns a `packedStore` whose
  `Get`/`Open` look up the chunk's row (`ProjectChunkRecords`, an LRU of
  100k `(project, hash)` locations; `ProjectChunkReader.Prefetch` resolves a
  merged file's chunks in one query) and read the pack range or the loose
  key; every read is BLAKE3-checked (a mismatch is an error, never wrong
  content), and a cached location that fails (404 or mismatch, e.g. after a
  future compaction) is looked up once more. `Exists` of a packed row is the
  pack state; `Size` the row's size. Browser, diff, blame and merges read
  through `ProjectChunkReader`/`Chunk.Download` unchanged; presign, confirm
  and writes use the raw store (`unwrapStore`). **Downloads**:
  `PresignedChunkUrl.offset`/`length` (protocol 4): a loose chunk gets its
  own URL with 0/0 (the local store's signed server path is always loose); a
  packed chunk depends on the caller's read scope
  (`Branch.ChunkReadScope` -> `usecase.ChunkReadScope`, passed to
  `Chunk.PresignDownloadURLs`), because a pack holds the chunks of every
  path of the bundle that wrote it and its presigned GET authorizes the
  whole object (SigV4 signs `host` only; the `Range` is the client's
  choice). A caller who may read every path (`PathFilter.Unrestricted`:
  admin, org owner, a rule on the project root, or a root path default that
  no deeper default withholds; `ChunkReadProject`) gets the pack's presigned
  GET (signed once per pack per page) with the chunk's offset and length. A
  path-restricted caller (`ChunkReadPaths`, the zero value) never gets a
  pack URL: each packed chunk gets the server's signed single-chunk path
  (`chunkurl.DownloadPath`, `/api/chunks/{org}/{project}/{hash}`, HMAC over
  op, org, project, hash and expiry) with 0/0, so the answer names no pack,
  offset or pack size, and `ChunkHandler.GetChunk` -> `Chunk.Download` ->
  `packedStore` reads exactly that chunk's range (one `GetRange`,
  BLAKE3-checked; presign leaves the row's location in the location cache).
  This needs no wire or client change (the client already takes relative
  loose URLs from free servers), so the chunk protocol stays 4. Cost, for
  restricted readers only: one GET per packed chunk through the server (no
  range merging, bytes proxied, `chunk_ip` rate limit) instead of a few
  ranged GETs to the store; measured on loopback MinIO, 3040 files / 52 MiB:
  0.42 s in 8 GETs for a whole-project reader, 1.0 s in 3067 GETs for a
  restricted one. Never hand `PresignPackDownload` output to a caller that
  is not `ChunkReadProject`. A possible follow-up that keeps restricted
  readers on the store: presign each visible range with `Range` as a signed
  header (`PresignHeader`; MinIO then answers 403/400 to any other or no
  `Range`, AWS SigV4 specifies the same; not verified on R2), which needs
  the client to send the server's header verbatim (protocol bump). The client (`internal/client/grpc/ranges.go`)
  validates the range, then `planDownloads` groups a window's packed jobs by
  URL, sorts by offset and merges neighbours while the gap is
  `<= maxRangeGap` (1 MiB) and the span `<= maxRangeSpan` (32 MiB); each
  merged range is one `Range: bytes=a-b` GET through the download pool (one
  limiter slot, stall guard, `openGET`), split chunk by chunk on the way in
  (only one chunk in memory; a wanted chunk streams into `ChunkStream.Write`,
  the rest go to the callback, which verifies BLAKE3 as before). A transfer
  that breaks is retried as a unit from the first chunk not yet delivered
  (no chunk is delivered twice); a consumer failure is final; a server that
  ignores `Range` (200) is read from the start. Loose jobs keep the
  whole-object path. **GC**: a packed row's sweep deletes only the row;
  `chunk_packs` rows with no chunk row pointing at them, or still `pending`,
  are marked (marks of packs that gained rows are cleared) and, once marked
  longer than the grace and still unreferenced or pending, locked (`SKIP
  LOCKED`), their object deleted, then the row (a failed delete rolls back).
  Receipts expire after the presign TTL (`<= grace / 2`), so a swept pack
  can never gain a row again. No bucket listing is needed for packs.
  Purge deletes the project's pack rows after its chunk rows, and
  `DeleteProject` removes both `p/<project>/` and `packs/<project>/`.
  Compaction and locality repack are not implemented yet.
  The client pushes through the client-streaming `PushStream` only (the unary
  `Push` stays for older clients; an older server answers `Unimplemented`,
  reported with an upgrade hint): `PushStreamHeader` first, then
  `PushStreamFiles`/`PushStreamRemoved` batches of about 1 MiB
  (`internal/client/grpc/push.go`, raw 32-byte hashes) and `PushStreamChunks`
  continuations that append to the last file when its chunk list does not fit
  one part. The stream carries its own bearer token, refresh and rate-limit
  retry (`Client.callAuthed`, no unary interceptor). The server
  (`internal/grpc/server/push_stream.go`) runs `usecase.Push.CheckTarget`
  (write access, message, branch, protection, `base_commit_id`) on the header
  before reading the file list, caps files plus removed paths at
  `PUSH_MAX_FILES` (default 2000000, `Push.WithMaxFiles`, also applied to the
  unary `Push`) and the encoded manifest at 1 GiB, and applies the push only
  after the client closed the stream. Paths are relative (`a/b`; a leading
  slash is `InvalidArgument`), and a push whose result would hold a name as a
  file and as a directory in one parent is `InvalidArgument` naming the paths,
  before anything is written (`buildNewTree`, see `server.md`); a server-side
  merge hitting the same is `FailedPrecondition`. The maintenance stream interceptor checks
  the first message of a client stream for its org/project. The header carries
  `base_commit_id` (base36; preferred over
  `base_tree_hash`, so sparse/permission-filtered clones push deltas against the
  full server tree) and `parent_2_commit_hash` for merge commits. The
  `PushResponse` (unary and stream alike) carries `commit_id`, `commit_hash`,
  `tree_hash` and the pusher's view (`usecase.Push.pushView`, see "Delta
  manifests" below): `view`, `view_unrestricted`, `view_hides_pushed`. The
  daemon
  loopback (`daemon.MaxMessageBytes`, 256 MiB) applies to the daemon server,
  the JSON bridge client and the desktop connector. `Transport.Connect` adds a
  `MaxRecvMessageBytes` (64 MiB) default `MaxCallRecvMsgSize` so remaining
  unary answers (`WalkCommits`, `ListFileLocks`, ...) are not cut at gRPC's
  4 MiB default (caller dial options still override it); the server limits
  are unchanged. Manifests come the same
  way: the client reads every tree through the server-streaming
  `StreamTreeManifest` (`GetTreeManifestRequest` in, `TreeManifestPart`s
  out; `internal/grpc/server/manifest_stream.go` writes about 1 MiB parts,
  `internal/client/grpc/manifest.go` rebuilds a `pb.TreeManifest`):
  entries are depth first, a `TreeManifestDir` (depth 0 = root, its parent is
  the last directory one level up) followed by its own `TreeManifestFile`s,
  `TreeManifestChunks` continue the last file's chunk hashes and sizes, no
  entry means no tree. The first part carries the branch and, for a recursive
  request of a whole commit (no paths), the `CommitDetail` from
  `Branch.GetCommit`, so the client's `GetCommit` is one streamed call. The
  daemon's `ProxyTreeManifest`/`ProxyCommitGet` stream through the optional
  `manifestStreamer` method of the `ProxyConn` (`withProxyConn`). The unary
  `GetTreeManifest`/`GetCommit` stay for older clients (and keep building the
  whole tree in memory); the maintenance stream interceptor checks a server
  stream's request like a unary one.
- **Manifests are streamed from the tables** (`StreamTreeManifest` full
  manifests, `usecase.ManifestStream` in `internal/usecase/manifest_stream.go`,
  through `Branch.GetTreeManifestStream` / `GetCommitTreeManifestStream` /
  `GetCommitStream`; the delta path is unchanged). The server never holds the
  whole manifest: before, a clone of 1,000,000 files took `nipad-ee` from
  0.9 to 3.6 GB for the seconds it built the tree with every chunk list. Two
  passes, both over immutable rows, so no transaction is held:
  - *Plan*: the level-by-level walk of `loadTreeManifest` (same filtering,
    sparse prefixes, root team files, empty-tree skip, empty directories
    dropped bottom up), but each level is read in batches of up to 500
    directories (fewer once directories average more than 200 files: about
    100,000 files a read), each one `ListFileMetaByTrees` (no chunk lists)
    and one `ListTreeChildrenByTrees`. It keeps a skeleton of the kept
    directories (about 200 bytes each) and the file metadata of at most
    100,000 files (`manifestKeepFiles`; a small manifest is read once). The
    directory hashes come out here, so the first part can carry the root
    hash and the `CommitDetail`: a directory is *clean* when its listing
    hashes to its stored hash and the view hides or skips none of its
    entries, and a subtree of clean directories has its stored hash, the one
    `rehashTree` would compute. Only the others (on the boundary of a read
    rule or sparse prefix, above an empty-tree child or an unsound stored
    hash) are rehashed, from the visible files they keep (those always keep
    their files; a directory that is clean itself but has such a descendant
    reads its files again if they were dropped).
  - *Send*: the kept directories depth first, in windows of up to 500
    directories and 20,000 files (`manifestSendFiles`): per window at most one
    `ListFileMetaByTrees` (directories whose files were dropped, normally
    tree cache hits) and one `ListChunksByFiles`, then the window's entries
    go to the `manifestWriter` (the `ManifestSink`), and its files and chunk
    lists are released. One directory wider than a window is a window alone,
    its chunk lists read 20,000 files at a time.
  - *Wire*: unchanged (same entries, order, parts and first-part fields). A
    read failing after the first part was sent ends the stream with the
    mapped status, as any failure did before; the client fails the call.
    The clone reads it without a tree as well (`StreamTreeManifestTo`
    below): it relies on the depth-first order (a directory, its files,
    then its subdirectories) to check file/folder clashes holding only the
    open directories.
  - *Cost*: a manifest within the batches costs one `ListFileMetaByTrees`
    and one `ListTreeChildrenByTrees` per level and one `ListChunksByFiles`
    (the in-memory load: one `ListFilesByTrees`, chunks included, and one
    children read per level), so sparse and small manifests send no more
    statements. Memory follows the batches and the directory count, not the
    file or chunk count: `TestServerMemory_FullManifestAndFirstPush`
    (`operations.md`) measures the peak above the starting heap, without the
    tree cache, at 86 MiB for 200,000 files and 75 MiB for 500,000 (423 and
    1,085 MiB before). A full manifest (recursive, no sparse prefix) reads
    through the tree cache as a bulk read (`server.md` "Tree cache"): it
    uses every cached listing and chunk list but adds no chunk list and at
    most 1/16 of the budget of listings, so a clone neither grows the
    server's heap by the cache budget nor evicts what everyday requests
    reuse. Folder and sparse manifests fill the cache as any read does.
  - *Tests*: `TestManifestStream_MatchesLoadedManifest` compares the stream
    with `loadTreeManifest` + `rehashTree` over the matrix of the load test
    (three roots, one with unsound stored hashes, five starts, eight filters,
    eight sparse sets, recursive or not) with the default batches and with
    batches of one or two; `TestManifestStream_SendsWhileReading` is the
    regression guard (the first file reaches the sink after the first of
    seven chunk reads, every read within its batch, and the default batches
    cost the reads above); `TestManifestStream_WideDirectoryIsSentInSlices`;
    `TestManifestStream_FullManifestLeavesTheTreeCacheAlone` (a full
    manifest hits the cache but adds no chunk list, folder manifests and
    chunk reads after it still fill).
  Pushes never store an empty directory: a rebuilt directory left without
  files or subdirectories is dropped (cascading to its parents) and a kept
  child with the empty-tree hash is not carried over, and
  `Branch.loadTreeManifest` skips nodes with the empty-tree hash without a
  query, since the content-node lookup of an empty hash scans every row
  sharing it.
- **Delta manifests** (`StreamTreeManifest` only; server side
  `Branch.GetTreeManifestDelta` in `internal/usecase/manifest_delta.go`, wire
  in `manifest_stream.go`, client transport `Client.GetTreeManifestDelta`,
  shared types and `Apply` in `internal/treedelta`). A client that holds the
  recursive manifest of a commit BASE asks for the manifest of a TARGET
  (branch head or `commit_id`) relative to it, so both sides work in
  proportion to the change. `nipa update` (branch head and detached),
  `nipa switch` (branch and tag) ask for one whenever the stored tree is
  recorded with a view token (`Update.syncTo`, `docs/internals/client.md`)
  and apply it to the stored rows (`localrepo.ApplyTreeDelta`,
  `docs/internals/localrepo.md`); clone and the post-push refetch use the
  same call without a base, to get the token with the full manifest. The
  client always asks by `commit_id` once it knows one (the branch head is
  resolved first), so a manifest is never saved under the id of a commit it
  does not belong to when the branch moves meanwhile.
  - *Request*: `base_commit_id` (base36), `base_view` (the view token the
    server returned with the manifest the client holds) and optionally
    `base_tree_hash` (raw root hash of that manifest). Without
    `base_commit_id` the answer is the full manifest as before.
  - *First part*: `view` is set on every manifest, full or delta: the token
    of the view the answer was built for. `delta = true` says the entries are
    a delta against `base_commit_id`; false on a request that named a base
    means the server declined and a full manifest follows.
    `target_commit_id` (delta only) names the commit the delta leads to. For
    a whole-commit request the `CommitDetail` is sent as usual, with
    `tree_hash` set only when the delta has a root hash.
  - *Encoding* (same depth-first entry stream): a `TreeManifestDir` with
    `unchanged` is the base's subtree, nothing follows for it. Any other
    directory is a changed directory and lists all its entries: each file
    either in full (added/modified: hash, mode class, binary flag, encoding or
    size differs) or as `TreeManifestFile.unchanged` with only the name, each
    child directory unchanged or changed, recursively. What the client holds
    in a changed directory and is not listed was removed; a new directory is
    a changed directory with every file in full. No directory of a delta
    carries a `tree_hash` except, when provable, the root.
  - *"Unchanged" means "keep what you hold, if anything"*. Two directories
    at the same path with the same stored hash give the same manifest subtree
    in any fixed view, but whether that subtree shows anything in a filtered
    or sparse view is only known by reading it, which the walk never does. So
    an unchanged directory may be one the client does not hold, and a changed
    directory may end up empty once its unchanged entries are resolved:
    `treedelta.Apply` drops those (root excepted) exactly as
    `loadTreeManifest` drops empty directories. A directory whose stored hash
    differs but whose visible entries do not (only hidden files changed) is
    detected for the directories the walk reads (`deltaPair.same`) and sent
    as unchanged, up to the root.
  - *View token* (`Branch.ManifestView` / `manifestView`): SHA-256 of a
    version label, `PathFilter.appendFingerprint`, the sorted de-duplicated
    sparse prefixes and the recursive flag. The filter fingerprint is one
    byte for every allow-all filter (admins, org owners), otherwise the read
    permission and, sorted, each rule and each path default as (prefix, the
    read bits it grants); rules that grant no read are left out, defaults
    that grant none are kept because they shadow shallower ones. It holds no
    ids, names or times, so it is the same on every instance and across
    restarts, and it changes when a rule or default that affects reading
    does. A nil filter has no fingerprint and never gets a delta. Bump
    `manifestViewVersion` when manifest filtering itself changes (e.g. a new
    always-kept root team file).
  - *View token in the push response* (`Push.pushView`, `PushResult.View`,
    `PushResponse.view`/`view_unrestricted`/`view_hides_pushed`). A client
    that applies its push locally (`localrepo.ApplyPush`) never fetches the
    new commit's manifest, so before this a clone that had never fetched one
    (an empty-project clone) had no token and its first update or switch was
    a full sync (`make bench-small-update files=100000`, "first switch after
    an empty-clone push", 5 files apart: 2.62 s full before, 76 ms delta
    after; a load test saw 8.08 s against 0.54-0.71 s). The
    push now answers with the token `GetTreeManifest` hands the same caller
    for a full checkout: `manifestView(CompileFilter(read), no paths,
    recursive)`, the view the client applies pushes to (only full checkouts
    apply locally; sparse ones refetch and get the token with that manifest).
    Two flags say what the token is worth for the pushed tree:
    `view_unrestricted` (`PathFilter.Unrestricted`: the view hides no path of
    any commit, so a tree whose root equals `tree_hash` is that view of the
    commit) and `view_hides_pushed` (a pushed path fails `filter.Allow`: the
    pusher wrote a path they cannot read, so the pushed tree is not their
    view). The client decides with its base record (`pushApplyView`,
    `docs/internals/localrepo.md`); an empty `view` (an older server) keeps
    the old behaviour. The base root-hash check of a delta does not protect
    against a wrong token here: the client's root equals the stored base root
    exactly when it holds the whole tree, hidden file included, and the delta
    then reports the hidden file's directory unchanged, so it would stay. Cost
    per push: `CompileFilter` reuses the rule set the write check just loaded
    (`Permission.load` caches it per project and user), then the
    fingerprint, one SHA-256 and, for a path-restricted reader, one `Allow`
    per pushed file (the same order as the per-file write check
    `checkPushContent` already does); no repository call. Measured with
    `BenchmarkPush_View`: 0.76 µs for an allow-all caller, 9 µs for 50 rules
    and 5 files, 8.8 ms for 50 rules and 10,000 files. End to end at
    100,000 files the push is unchanged within noise: one-file push in
    `TestEndToEnd_WideTreeScale` median of 5, 330 ms before and 332 ms after;
    the 5-file pushes of `TestEndToEnd_SmallUpdateScale` median of 26,
    104.8 ms before and 106.9 ms after. A failed
    `CompileFilter` fails the push before anything is written.
  - *Declining* is never an error; the handler then runs the ordinary full
    manifest path, so its answer (including every error) is the one a client
    without the new fields gets. The server declines when: the request is
    not recursive; `base_commit_id` does not parse, is unknown or belongs to
    another project; `base_view` is empty or is not the current token (read
    rules or sparse set changed, or the base was fetched non-recursively);
    the caller has no read access; the target is unknown, not in the
    project, an empty branch, or lacks a requested sparse path. Only
    server-side failures (repository errors) fail the call.
  - *Cost*: the two trees are walked together level by level over the
    changed directories only. Each level is one `ListFileMetaByTrees` and one
    `ListTreeChildrenByTrees` over the changed directories of both sides, and
    one `ListChunksByFiles` at the end loads chunk lists for added/modified
    files only (`ContentChunkListByContents` over the distinct content ids;
    `ListFileMetaByTrees` decodes the same listings as `ListFilesByTrees`
    without reading chunks). BASE == TARGET (same
    stored root hash) reads the two commits and their root rows, nothing
    else.
  - *Root hash*: manifests carry rehashed directories, which equal the stored
    hashes only when the view hides nothing and the stored hashes are sound
    (no listing whose entries no longer hash to its stored hash, no empty
    directory entries). The server
    vouches for the target's root hash only when it can prove that without
    reading unchanged directories: the client's `base_tree_hash` must equal
    the stored base root, and every directory the walk reads, on both sides,
    must hash to its stored hash from the entries the manifest lists
    (`deltaWalk.prove`). Otherwise the root `tree_hash` is empty. In every
    case the client recomputes the hashes of changed directories from its own
    rows (`treedelta.Apply` does it for whole trees and fails with
    `ErrRootHashMismatch` when a sent root hash does not match).
  - *Tests*: `internal/e2e/manifest_delta_test.go` is the property test
    (random push histories, six read-rule sets, five sparse sets, every
    commit pair, through the real server and the gRPC codec:
    `Apply(full(BASE), delta) == full(TARGET)`), plus the decline cases;
    `internal/usecase/manifest_delta_test.go` covers hand-built shapes,
    unsound stored hashes and the query cost.
- **Manifest loading is level by level** (`Branch.loadTreeManifest` /
  `loadManifestLevel`, used by every in-memory manifest caller:
  `manifestForCommit` (the unary `GetTreeManifest`), `GetCommit`, merge base
  trees (`GetMergeBase` RPC), the restricted web browse paths;
  `StreamTreeManifest` plans the same walk without chunk lists, see
  "Manifests are streamed from the tables" above). Each tree level costs one `ListFilesByTrees` and, when recursive,
  one `ListTreeChildrenByTrees` call for all its directories, so repository
  calls follow the tree depth, not the directory count (a 1,649-directory
  tree: 8 calls / 19 statements instead of 3,298 calls / 4,899 statements).
  The repositories split the ids into `treeBatchSize` (500) slices and read
  the trees' listings (`TreeListingsByIDs`, one statement for files and
  children of a level) and the chunk lists of the listed contents
  (`ContentChunkListByContents`, 50,000 content ids per statement, one JSON
  array on sqlite); a tree id is shared by every
  path holding that content, and files come in name order, chunks in
  chunk-index order per content. (The 3,298-call figure is the
  per-directory walk this replaced, measured on the old tree layout.)
  file. Permission (`filter.Allow`/`CanDescend`) and sparse filtering happen
  before a directory joins the next level, so pruned subtrees are never
  queried; directories left without files and subdirectories are dropped in a
  bottom-up pass after the walk. One node id can sit at several paths of a
  level (identical directories share content rows, so they list the same child
  ids): the id is queried once and every further occurrence gets cloned
  `File`/`TreeNode` values, because filtering and `rehashTree` are per path.
  The single-directory `ListFilesByTree`/`ListTreeChildren` stay for the
  shallow browse and push paths; tree comparisons (diffs, merges) use the
  batched `compareTrees` walk (`docs/internals/server.md`). The reference per-directory
  loader lives in `internal/usecase/export_test.go`;
  `manifest_load_test.go` checks the two produce deeply equal trees on a real
  SQLite database.
  `Push.pushStaged` scans into 32MB windows (`uploadWindowBytes`; a client
  override `NIPA_UPLOAD_WINDOW_MIB` / `uploadWindowMiB`, clamped to 4..256 MiB,
  reaches the uploader through `Client.UploadWindowBytes`) handed to four
  uploader goroutines (queue depth 2), so hashing overlaps with the network;
  window chunks are cached locally before upload (text and pinned raw files
  only) and the scanner only blocks
  when the bounded queue is full. Chunk sizes are content-aware
  (`internal/chunker/profile.go`): text and in-place-edited formats (`.blend`,
  `.psd`, `.mb`, `.sqlite`, ...) keep the 64KB default, packed assets (textures,
  audio, video, models, archives) use 4MB average chunks, unknown binaries 1MB;
  the server accepts refs up to `chunker.MaxChunkSize()` (16MB). Text is
  zstd-compressed per file (`chunker.Encode`): files up to 8MB raw become one
  compressed chunk (≤4MB), larger text falls back to CDC chunks of the plaintext
  (256KB avg) compressed individually. Every file carries an `encoding` column
  (`internal/chunker.EncodingRaw`/`EncodingZstd`, proto `FileNode.encoding`,
  `files.encoding` on both server and localrepo); hashes always refer to the
  stored bytes, and every client hashing path (push, add/status, diff,
  merge/revert materialization, guarded remove) must go through
  `chunker.Encode`/`chunker.ConfigForFile`, passing the tracked encoding for
  stored files (`storedEncoding`), so file hashes stay consistent; decode at
  assembly points with `chunker.Decode` (client materialization,
  `diff.LoadContent`, merge's `loadFileContent`). Decoding is per chunk: the
  shared zstd decoder caps one chunk's plaintext at
  `chunker.MaxDecodedChunkSize` (8MB single-blob max + 1MB headroom), so a
  decompression bomb fails with `zstd.ErrDecoderSizeExceeded` before its output
  is allocated; `DecodeAppend` decodes into `dst`'s spare capacity because the
  library counts `dst`'s length against the cap, and the server merge
  (`loadMergedContent`) appends chunk by chunk instead of decoding the joined
  file. The signed routes live in their own webServices, `/api/chunks`
  (downloads) and `/api/chunk-bundles` (bundle uploads), built by
  `API.chunkWebServices` (go-restful `os.Exit`s on duplicate root paths so
  they cannot share `/api/v1`), and are NOT behind the Bearer filter — the
  signature is the capability. A bundle PUT pins its exact size
  (Content-Length within the signed limit + `MaxBytesReader` + BLAKE3 of every
  entry) and only writes content (`Chunk.StoreBundle`, no DB writes, avoiding
  SQLite lock contention from concurrent uploads); the project's chunk rows
  are written at confirm time. `ApplyPush` (both repositories) gets the
  push as the directories it rebuilds, each a change against its stored base
  listing (`usecase.PushDir`: the files written, the rebuilt sub-directories,
  the base names dropped; everything else is carried over from the base
  listing, `server.md` "Tree storage"). It resolves the chunks of the
  written files against the project's own chunk rows, one batch of 10,000
  distinct contents at a time right before that batch is upserted (a chunk
  the project has no row for fails the push, its transaction rolled back,
  with `missing chunk data for <hash>`, the first such hash in file order),
  so an unchanged sibling's chunks are never looked up again. It then
  writes the immutable tree tables through
  `internal/repository/treestore`: the written contents with their chunk
  lists, one statement that resolves every rebuilt directory's hash and
  allocates ids for the new ones, one read of the base listings of the new
  directories, and one insert of the new listings, so a push costs the same
  statements at any width or depth and a kept directory costs no row. Sqlite
  passes the rows as one JSON document per batch (expanded by `json_each`;
  postgres binds arrays). `TestApplyPush_StatementCountFollowsDepthNotWidth`
  pins the push transaction for 4 and for 40 top-level directories at 10
  statements on both dialects; `TestApplyPush_OneFilePushCost` (both) pins a
  one-file push into a 63-file leaf three levels deep at 10 statements, 4
  trees, 1 content and 1 chunk-list row, each statement carrying one hash or
  the four directories, and `TestApplyPush_OneFilePushIntoAWideDirectory`
  (both) a one-file push into a flat directory of 10,000 files at 10
  statements, 2 trees, 1 content and 1 chunk-list row (the old tree layout,
  dropped since: 11 statements and 9 tree_nodes, 63 files and 63
  file_chunks rows for the 63-file leaf). Both repositories resolve chunks
  through `internal/repository/pushbatch` (`ResolveChunks`); the old
  layout's bulk node/file/link inserts live on only as test support of the
  conversion tests (`internal/treeconvert/oldlayout`).
  `DownloadChunksStream` is `DownloadChunks` plus an optional
  `domain.ChunkStream`: a chunk its `Wants` picks is not buffered, the
  response body (capped at `chunker.MaxChunkSize()`) is handed to `Write`,
  which verifies and places it and runs concurrently on the transfer workers.
  An attempt whose body read failed is retried and calls `Write` again for the
  same chunk; an error of `Write` itself is final. `treeManifest` (every
  `Get*TreeManifest`) assembles the stream directly into the domain tree
  (`treeAssembler`), with no protobuf/hex copy; `StreamTreeManifest` still
  returns the protobuf tree for the daemon proxy and `GetCommit`.
  `StreamTreeManifestTo` (the clone, `docs/internals/client.md` "Streamed
  clone") assembles nothing: its `streamAssembler` makes the same checks and
  hands each directory (with its path) and each complete file (chunk
  continuations joined, file hash sealed, sizes dropped unless every part
  had them) to a `domain.ManifestSink` as it arrives, holding only the open
  file and the stack of directory names; a retried attempt calls
  `Restart` first, and a delta answer is malformed (no base is named). The
  wire is unchanged.
  Chunk transfer URLs go through `transferURL`: a session whose server
  address is `https://` refuses an `http://` chunk URL (upload and download)
  unless `NIPA_ALLOW_INSECURE_CHUNK_URLS=1`, and the default HTTP client
  follows at most 3 redirects and none from https to http
  (`checkTransferRedirect`). The stall guard (`stall.go`, `stallGuard`) only
  counts time a transfer waits for the network: from the request until the
  response arrives, and while a read of the body is blocked (time the
  consumer spends writing to disk is not silence). A download is cancelled
  and retried when one such wait lasts `Client.stallTimeout` (60 s) or,
  earlier, `Client.peerStallTimeout` (8 s, `NIPA_DOWNLOAD_STALL_SECONDS` /
  `downloadStallSeconds`) unless the pool shows a pause of the whole link.
  After the 8 s the download restarts when (a) other downloads of the pool
  received bytes at least 4 s after its wait began (`transferPool.progress`,
  stamped by every body read; `stallPeers`), or else (b) no other in-flight
  download of the pool (`transferPool.inFlight`, the guards with the early
  restart) has itself been waiting for at least 4 s (`stallLone`: a single
  download, or the tail of a batch whose other transfers finished). When
  other in-flight downloads are silent too and nobody received anything,
  the link is in doubt: a VPN pause or a dropped Wi-Fi (a restart does not
  fix that), or several requests hung at once on a live link (the tail of a
  batch where only the hung GETs are left). The guard then asks the pool's
  `linkProber` (`probe.go`, downloads only) to probe the storage host of
  that download: a `GET` of the download's own presigned URL with
  `Range: bytes=0-0`, on a fresh connection (`probeClient`: the transfer
  transport cloned with keep-alives off, redirects not followed), bounded
  by half the threshold (4 s). Any HTTP answer, whatever its status (206 on
  R2/S3, 200 with the whole chunk on the server's `/api/chunks` route, which
  ignores Range, 403 for an expired signature, 429), proves the path to that
  host works; the body is not read and the connection is dropped. The answer
  is recorded per host (scheme and host:port, so an R2 probe says nothing
  about the gRPC server) with the stamp the probe was sent, all guards of
  the pool are woken (`transferPool.wakeGuards`), and each silent download
  of that host whose wait began at least 4 s before the probe restarts
  (`stallProbed`); this check runs before the "peers received" one, so
  siblings restarted by the same probe do not turn it into a `stallPeers`
  that cuts concurrency. No answer keeps the 60 s limit, as before. Probes are
  rate-limited per pool: one in flight, and at most one started per
  threshold of the asking guard (8 s, or 16 s after a restart), so a 60 s
  paused link costs about 7 unanswered connection attempts and no restart;
  a probe moves no chunk bytes, never stamps `transferPool.progress` and
  never reaches the tuner. When the link comes back, a probe can answer
  before the in-flight connections recover from TCP backoff and restart
  them; that is the same early restart `stallPeers` would make once others
  receive again. A request hung inside the store for one object would hang
  its probe too (same URL), and then keeps the 60 s limit. The rule is
  re-evaluated every 2 s (a quarter of the threshold) after the 8 s, and
  right away when a probe is answered, so a wait that began among receiving
  peers and became the last one in flight (the R2 load test: one GET hung
  among the last of 29,679 objects and the clone idled 80 s) is restarted
  at the next check. These early restarts (`earlyStall`) have their own
  budget in `retryTransfer` (2 per transfer, the threshold doubling: 8 s,
  16 s, then only the 60 s limit, and no probe either) and do not spend the
  3-attempt failure budget, so a lone restart on a really paused link costs
  one fresh request and at most a partial body, and an unevenly starved slow
  link cannot fail a transfer through them. A `stallPeers` restart reaches
  the tuner like every stall (its halving gives starved connections a
  larger share); `stallLone` and `stallProbed` ones do not, as nothing was
  moving and there is no contention to relieve. The early restart, probe
  included, is off when the threshold is at or above the absolute timeout
  (`downloadStallSeconds` >= 60). 8 s also holds for a lone first byte:
  R2/S3 and the server's `/api/chunks` route answer within a second or two
  normally, and a restart before headers loses nothing, the second attempt
  waiting 16 s. Expected cost of one or several hung downloads: about 8 s
  (plus the probe's round trip when several hang together) and a 0.3 s
  backoff and the refetch of their partial bodies, whether peers are
  receiving, it is alone, or several are the tail of a batch; 60 s only
  while the link is really silent (the probe gets no answer); a request
  that always hangs fails after about 8 + 16 + 3 x 60 s with `chunk transfer
  stalled: no data for 1m0s`. The
  cancelled attempt's partial body is dropped (a range keeps the chunks it
  delivered and resumes at the next one) and its connection closed: the
  default transport is pinned to HTTP/1.1 (`Protocols`), so a retry never
  rides the hung connection as it would on HTTP/2. The transport also bounds
  the wait for response headers to 2 minutes. Hedging (a second request
  racing a slow one) is deliberately absent: the guard already bounds a
  hang to seconds, and hedging would need deduplicated delivery for streams
  and ranges plus separate tuner accounting. An upload has only the absolute
  guard on its request body (`putChunkOnce`, `stallGuard.setUploadBody`):
  the transport
  asks the body for more only after it wrote what it had, so no body read
  for `stallTimeout` means the connection stopped taking bytes, and the PUT
  is cancelled with `errTransferStalled` and retried like any transient
  failure. The guard is disarmed by the `httptrace` `WroteRequest` hook, once
  the whole request is written and flushed, so a slow answer is left to the
  response-header timeout; `Content-Length` is unchanged and `GetBody`
  returns a fresh guarded reader (starting a new wait) for redirects and
  retried connections. Uploads get no early restart: body reads only show
  the socket buffer taking bytes, which is bursty (a full send buffer drains
  for seconds on a slow link while other PUTs proceed), and a bundle PUT's
  answer legitimately waits for the server to store and verify it.
  `internal/client/grpc/chunks.go`'s `UploadChunks`/`DownloadChunks` take the
  `ChunkScope{Org, Project, CommitIDs, Paths}` that scopes download visibility;
  download callbacks are
  serialized under a mutex because transfers run concurrently (the client
  usecase's `downloadChunks` hands each delivered chunk to a worker pool that
  verifies its hash and passes it to a sink: `StoreChunks`, a direct
  `WriteAt` into working-file temp files, or both). Downloads request
  signed URLs in windows of 1000 hashes (the server's default page size) and
  prefetch the next window while the current one transfers, so URLs never wait
  behind a long clone past their TTL and the worker pool is fed continuously
  (`runChunks`). A transient per-chunk failure (network error, truncated body,
  5xx, 408, 429) is retried up to 3 attempts with a 250 ms doubling backoff plus
  jitter (uploads too: PUTs are content-addressed and idempotent); a 429 has its
  own budget (10 retries honouring `Retry-After`, capped at 30 s) and halves the
  transfer concurrency, and unary RPCs rejected by the server rate limiter are
  repeated the same way (`internal/client/grpc/retry.go`); 4xx answers (expired or unknown URL) fail immediately, a GET body (or
  `Content-Length`) over `chunker.MaxChunkSize()` fails immediately without a
  retry (`fetchChunk`/`readChunkBody` read at most that many bytes and
  preallocate from a valid `Content-Length`), and a chunk
  reaches the callback only after a complete read, so a retry never delivers it
  twice. The server only
  returns relative paths: the client connects with the address from
  `domain.NipaUrl.Origin` (`scheme://host[:port]`; a bare host keeps cleartext
  h2c, `https://` dials TLS with system roots) and `Client.httpURL` prefixes
  `http://` when the target has no scheme. Tokens are still keyed by the bare
  host (`domain.HostForAddress`); `Auth`/`Session` normalize any address they
  receive so the transport may carry a scheme while `securestorage` never does.
- **Chunk content backends**: `internal/storage.ChunkStore` (Put/Get/Size/
  Exists/Close, keyed by project and BLAKE3 hash, idempotent Put; every
  method takes the project id) is the single seam. Every backend lays chunks
  out as `p/<project base36>/<hash[:2]>/<hash[2:]>` below its root or prefix
  (`storage.ChunkKey`/`ParseChunkKey`/`ProjectPrefix`), so a project's
  content is one prefix; the old global layout (`<hash[:2]>/<hash[2:]>`) is
  not read (deploys wipe it, `docs/DEPLOY.md`). `storage.ProjectDeleter`
  (`DeleteProject`, local `RemoveAll` of the project directory, S3 listing +
  batched `RemoveObjects` of `p/<project>/`) serves the purge.
  Usecases reach it per project through `usecase.ChunkStores`
  (`chunk_stores.go`, `ForProject` → `ProjectStore{Store, External,
  ReadOnly}`; `UsecaseDeps.ChunkStores`, nil = `StaticStores(ChunkStore)`):
  `Chunk` resolves once per presign/confirm/store/download, `Branch` reads
  through `ProjectChunkReader` and stores merge output with
  `Chunk.StoreForProject`, and `/api/chunks` resolves the project from the
  signed slugs. `External` skips the storage ledger (chunk rows are still
  written); `ReadOnly` refuses upload presign/confirm/store with 402 `own
  storage requires the Own storage add-on`, and the same
  `Chunk.RequireWritable` gate (`WithStorageGate`) refuses
  `Push.CheckTarget`/`Push.Push` and every branch landing (`fastForward`,
  `MergeForMergeRequest`); reads stay open.
  `storage.NewLocalStore` (`CHUNK_STORAGE=local`, `CHUNK_STORAGE_DIR`) is the
  free `cmd/nipad`'s only backend — `CHUNK_STORAGE=s3` there fails with a hint
  to use `nipad-ee`. The enterprise `ee/cmd/nipad` is S3-only: empty or `s3`
  selects `ee/storage/s3` (`CHUNK_S3_*`), anything else is a startup error. The
  S3 store keys objects `<prefix>/p/<project>/<hash[:2]>/<hash[2:]>` (BYO
  stores the same under their own prefix) and probes the bucket at startup
  (`Config.SkipProbe` skips it; `Config.Transport` carries every request).
  `Store.Probe` checks every capability below on a throwaway
  `<prefix>/.nipa-probe-<rand>` object and returns a `*ProbeError` naming the
  failed check. `internal/` must never import `ee/` — only `ee/cmd/*` does (the
  free `cmd/nipad` links no ee package). A store implementing
  `storage.DirectTransferStore` (the S3 store does) hands clients absolute
  presigned backend URLs for the project's key: downloads via
  `PresignedGetObject`; `usecase.Chunk` type-switches on the capability,
  `PresignedChunkUrl` carries `method`/`form_data`, and the client POSTs
  multipart with the file part last (`Client.httpURL` passes absolute URLs
  through). Direct uploads are presigned PUTs (not POST policies, which
  Cloudflare R2 does not implement) to the project's key, signed with
  `If-None-Match: *` and the exact `Content-Length`: the backend refuses (412)
  a write when the object exists, even when a target is replayed, so a stored
  chunk can never be overwritten (S4). The client sends the target's
  `headers` and treats a 412 as "stored meanwhile". Because direct writes
  bypass the server, `ConfirmChunkUploads` hashes whatever it reads from the
  project's key for chunks without a row: an object that does not match its
  hash is deleted and reported missing, and the client presigns and uploads
  that chunk again (up to three attempts). The existence check stays because
  a project member could otherwise confirm a chunk nobody uploaded, which
  would commit a reference to missing content. Backends must support
  conditional create on presigned PUT (AWS S3, MinIO, R2);
  `TestIntegration_S3CreateOnlyUploads` verifies it against a real backend when
  the `NIPA_S3_TEST_*` variables are set (R2: endpoint
  `https://<account>.r2.cloudflarestorage.com`, region `auto`).
- **Chunk GC seam (`usecase.ChunkGCGuard`).** `Chunk.WithGCGuard` (nil in the
  free server; `UsecaseDeps.ChunkGCGuard`, set by `nipad-ee` unless
  `CHUNK_GC_MODE=off`) runs `Protect(project, hashes)` at the start of
  `ConfirmChunkUploads` (the whole batch) and in `storeChunks` (bundle
  uploads and merge output, the whole batch) before any write. The ee guard
  (`ee/chunkgc.Guard`) clears `chunks.gc_marked_at` of the project's rows;
  that update waits for a sweep holding the row, so content a sweep removed
  reads as missing and the client re-uploads it (the three-attempt retry
  above) instead of a row being recorded for gone content. Every row insert
  happens after one of those calls. The collector itself
  (`ee/chunkgc.Collector`, every 6 h, one instance via
  `pg_try_advisory_lock`): mark chunk rows nothing in their own project
  references (no `content_chunks` row and no `project_chunk_uploads` marker
  of the row's project; the collector refuses to mark while the old
  `file_chunks` table exists, i.e. below the drop of the old tree tables) in
  id ranges; adopt bucket objects older than the grace
  that have no row for their `(project, hash)` (`s3.Store.ListChunks` parses
  `p/<project>/...` keys, `CHUNK_GC_ORPHAN_SCAN`; objects of a project that
  no longer exists are left alone) as marked rows; sweep rows marked longer
  than `CHUNK_GC_GRACE_HOURS` (`FOR UPDATE SKIP LOCKED`, 100 per transaction:
  delete the project's objects, then the rows; a failed object delete rolls
  the batch back). `CHUNK_GC_MODE=dry-run` (default) marks and reports
  (`nipa_chunk_gc_*{phase="dry_run"}`) but deletes and adopts nothing.
  Own-storage (BYO) buckets are never touched. Packed rows and packs: see
  **Packs** above. Project purge deletes the
  project's rows and its `p/<project>/` and `packs/<project>/` prefixes (`ee/projectpurge`,
  `Purger.WithStore`). Plan and race analysis:
  `docs/plans/STORAGE_RECLAIM.md` (written for global chunks; the reference
  checks are now per project).
- **Storage accounting seam (free vs cloud).** `usecase.Chunk.WithStorageLedger`
  accepts an optional `StorageLedger` (`internal/usecase/storage_ledger.go`:
  `AttributedSizes`/`Headroom`/`Attribute`). The free version wires none (nil):
  presign/confirm skip all accounting and no quota applies. Cloud builds inject
  an `ee/` implementation at `ee/cmd/nipad` (same import pattern as `ee/storage/s3`);
  it charges each project for its own chunk rows (new rows only, checked
  under the owner lock in the confirm's transaction), keeps
  per-project/org/owner counters and enforces
  the owner's quota at both `GetChunkUploadUrls` (projected new bytes) and
  `ConfirmChunkUploads` (authoritative). Quota failures use
  `domain.NewErrorQuotaExceeded` (HTTP 402) and cross gRPC as
  `ResourceExhausted`, which the client maps back to a 402 domain error so
  `nipa push` reports it. The cloud implementation (ee tables, per-user quota,
  purchase, recount) is planned in `docs/CLOUD_STORAGE_QUOTA.md`.
- `Parsec`/`ParseNipaUrl` (`internal/client/domain/url.go`): `/org/project[/path]`.
  `path` is threaded through to the manifest request so a missing subpath returns a
  404, and cloning a repo with an empty (no-commit) branch returns an empty tree,
  not an error (branch root only).

