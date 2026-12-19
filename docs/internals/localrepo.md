# Client localrepo internals

Agent-oriented implementation notes (moved from AGENTS.md). User-facing design docs live one level up in `docs/`.

## Client localrepo design (`internal/client/localrepo`)

- Linked metadata is refused: `Init` (`checkMetadataDirs`, `metadir.go`)
  Lstats `.nipa` and, when present, `.nipa/objects`, `.nipa/writes` and
  `.nipa/shelves` (O(1), at most four Lstats, nothing per object) and fails
  with a 400 `refusing to use ".nipa[/x]": it is a symbolic link` (or
  `junction or reparse point`, `domain.LinkKind`) before creating or opening
  anything; the clone root itself may be reached through a link. No supported
  workflow shares or links `.nipa` or its object store (each clone owns its
  cache). The destructive paths also act only through the real folder:
  `openRealDir` opens it as an `os.Root`, then checks the path still Lstats
  as a non-link folder that `os.SameFile`s the opened one, so a link swapped
  in after `Init` is refused too. `PruneObjects` lists and deletes through
  the objects root (a symlinked fan-out folder is skipped as a non-directory
  entry, and a fan-out swapped mid-prune cannot lead out of the objects
  folder), `BeginWorkingWrite` reads, probes and removes stale markers
  through the writes root, and `NewShelfWriter`'s temp sweep and
  `DropShelf` through the shelves root (`NewShelfWriter` fails when it cannot
  open it). Object and marker *creation* stays path-based below the folders
  `Init` verified.
- `.nipa/` inside the clone target: `config` (json `{url, branch, sparse?,
  head?, root?}`; `head` is the detached marker `{"kind":"tag","name":"v1.0.0"}` and
  is absent while on a branch; `root` is a display copy of the `working_root`
  row, see below) written
  atomically via `atomicWrite`, `nipa.db` (SQLite, `modernc.org/sqlite`,
  `_pragma=foreign_keys(ON)` in the DSN — cascades silently don't fire otherwise),
  `objects/` with Git-style loose chunk objects, and `shelves/` (one folder
  per local shelf, outside the object cache).
- Schema (in `schema/schema.sql`, embedded via `//go:embed`, also the sqlc
  source; it always describes the current format version, see "Format
  version and upgrades" below):
  - `tree_nodes(path TEXT PRIMARY KEY, parent_path, hash BLOB, mode)`
  - `files(id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, tree_path
    FK->tree_nodes ON DELETE CASCADE, hash, size_bytes, mode, is_binary,
    encoding, chunks BLOB)` — `chunks` is
    the concatenated 32-byte hashes of the file's chunks (metadata only, no
    content); `encoding` is `raw` or `zstd` and refers to the stored chunk bytes.
    `id` is an explicit `INTEGER PRIMARY KEY` (the rowid alias, so it costs
    nothing and `VACUUM` cannot renumber it) because `file_chunks` refers to
    it; an upsert keeps it, a delete plus insert (a rename) gets a new one.
  - `file_chunks(chunk_key BLOB, file_id, chunk_pos, PRIMARY KEY (chunk_key,
    file_id, chunk_pos)) WITHOUT ROWID` — the chunk-to-file index: one row per
    position of every `files.chunks` list, `chunk_key` the first 8 bytes of
    the hash (`chunkKeySize`), `file_id` the `files.id`, `chunk_pos` the
    position (a chunk listed twice is two rows, never a key conflict). Only
    the three triggers on `files` write it (`file_chunks_after_insert`,
    `file_chunks_after_update` on `id`/`chunks` when they change,
    `file_chunks_after_delete`), so every writer of `files` maintains it in
    the same statement and transaction, including the deletes `ON DELETE
    CASCADE` makes from `tree_nodes` and any query added later (or an older
    nipa writing an upgraded clone). Triggers rather than explicit writes
    because they cannot be bypassed: an explicit write would have to be
    repeated at every writer and the cascade deletes have no Go call site at
    all, and a missed writer makes prune delete an object a file still
    lists. The writers today are `FileUpsert` (SaveTree/`syncRows` for clone,
    update, switch, a fetched manifest; `ApplyPush`; `ApplyTreeDelta`),
    `FileDelete` (`syncRows`, `ApplyPush`), `FileDeleteInRange`
    (`ApplyTreeDelta`) and the cascades of `TreeNodeDelete` /
    `TreeNodeDeleteInRange`; `SaveTree(nil)` is `syncRows` deleting every row.
    The trigger bodies split the blob with `json_each` over
    `length(chunks) / 32` positions (CTEs are not allowed in triggers), cast
    the blob so a TEXT value is split by bytes, and their inserts carry the
    position because a trigger's `OR IGNORE` gives way to the conflict policy
    of an outer statement with its own `ON CONFLICT` (the upsert). A
    `REPLACE` conflict resolution on `files` would delete rows without
    firing the delete trigger (recursive triggers are off): never write
    `files` with `INSERT OR REPLACE`/`REPLACE INTO`. Cost on a synthetic
    300,000-file clone with 1.43 M chunk references
    (`TestChunkIndexScale`, `NIPA_INDEX_SCALE_FILES=300000`): database
    +15% (188 → 216 MiB), the clone's bulk `SaveTree` ~19 s against ~10 s
    without the index (~27 s for the code before the statement cache, see
    `stmtCache`), a 20-file update +2–3 ms, the upgrade of such a database
    ~5–7 s.
  - `meta(key PK, value)` — stores `tree_hash`, the pinned `commit_id` /
    `commit_hash`, the pending `merge_state` / `revert_state` /
    `shelf_state` JSON, `externals_state` (what the last externals sync
    applied per mount path: `{"entries":{"<path>":{"url","commit","tag",
    "branch","float","root","sparse","optional","checked_out","applied_at",
    "error","no_access"}}}`, `SaveExternalsState`/`LoadExternalsState`,
    `localrepo/externals.go`; no entries deletes the row; each nested copy
    keeps its own for its own externals), and `synced_tree`
    (`{"commit":"<base36 id>","sparse":["a","b"],"view":"<base64>"}`, sparse
    sorted and deduped, `[]` for a full checkout, `view` left out when the
    manifest came without a token): which commit's tree the stored rows hold,
    the sparse set it was fetched with and the server's view token of that
    manifest, or of the push response when a push was applied locally
    (`synced.go`, `ApplyPush` below). The token names the view (read rules, sparse set,
    recursive flag), never the commit; it is what a delta manifest request
    sends as `base_view` (`docs/internals/protocol.md`).
  - `staged_files(path PK, staged_at)`.
  - `pinned_paths(path PK, pinned_at)` — lock pins (`PinPaths`/`UnpinPaths`/
    `ListPins`), stored normalized like snapshot paths
    (`NormalizePathPrefix`: slash separated, no leading slash, root not
    pinnable); a pin covers its exact path or a directory prefix
    (`domain.PrefixCovers`, so `a/b` never covers `a/bc`).
  - `stat_cache(path PK, size_bytes, mtime_ns, mode, hash, cached_at)` — working
    file fingerprints whose `hash` was validated when the content was last hashed;
    `cached_at` (unix nano) must be newer than `mtime_ns` for the row to be trusted.
- Content lives in `.nipa/objects/<hash[:2]>/<hash[2:]>` (content-addressed loose
  objects, written temp+rename (`.tmp-*` in the object's directory) so `nipa
  update` can skip unchanged content). `StoreChunks`/`StoreChunk` write objects; `OpenChunk`/`LoadChunk` read
  them; `MissingChunks` stats them, after one listing of the 256 fan-out
  directories when it is asked about 16 hashes or more (`objectFanout`): a
  hash whose `<hash[:2]>` directory does not exist is missing without a
  probe, so a fresh clone (empty store) stats nothing. Update/switch download only the chunks of
  files they rewrite and store only those of cached files (zstd text, pinned
  raw content, raw files without known chunk sizes): raw unpinned chunks go
  straight into the working file and never touch `.nipa/objects`, so there is
  no temporary 2× disk peak. Merge/revert cache materialized content, and `Push`
  caches the chunks it uploads before sending them except raw chunks of
  unpinned paths (the upload windows carry the bytes in memory). The DB holds metadata only; file→chunk hashes are stored as
  the `files.chunks` blob (no chunk catalog table; `file_chunks` above only
  indexes it), which is what lets `nipa diff` rebuild the old side offline.
- `StoreChunkFrom(hash, reader)` stores an object from a stream without
  holding it in memory: a `.tmp-*` file in the object's directory, hashed
  while written, renamed only when the hash matches. `StatEntries(paths)`
  reads `stat_cache` rows by path (`StatCacheListByPaths`, `pathBatch` = 500
  paths per query) for callers that touch a few files. `.nipa/writes/` holds the working-copy write markers
  (`BeginWorkingWrite` / `MarkInterruptedWrite`, `writemark.go`): one locked
  file per running write, so an unlocked one identifies a killed write.
  Explicit `Chmod`s (objects, config) pass through `fsperm.Mask`.
- Object GC: `PruneObjects(keep)` deletes every object not in `keep` plus
  `.tmp-*` files older than an hour; a push that knows which objects it can
  have orphaned deletes just those instead (`usecase.pruneAfterPush`,
  `docs/internals/client.md`). `usecase.pruneCache` (`gc.go`) keeps the
  chunks of the `Snapshot()` files `cachedInPristine` accepts (zstd text, or
  raw content covered by a pin), so binaries are not kept twice, and it is a
  no-op while `merge_state`,
  `revert_state` or `shelf_state` is pending. It runs after a successful clone, update, switch,
  tag switch, `Push.Run` and `WorkingCopy.Restore`. `Diff.Run`/`ReadBlob`
  never prune mid-flow, because callers such as `aicontext` (`--generate`),
  `assetscan.BlobLoader` and the MCP asset tools read blobs after `Run`;
  `Diff.PruneCache` runs at the boundary instead: the end of `nipa diff` and
  the MCP per-call `UseCases.Close` (no-op when no clone was opened). The
  daemon's `cachePruner` (`daemon/prune.go`) prunes a root once no operation
  was admitted for `Options.PruneQuiet`, default 30 s, after a diff, blob,
  preview or restore call (deferred `pruneAfterSuccess`: skipped for repos
  without `PruneObjects`, failures only `slog.Warn`, never fail the operation),
  and on demand through `nipa gc` (`usecase.GC`), which prints the objects and
  bytes freed, or the daemon's `GC` RPC (the desktop "Clean up" button),
  which takes the root's exclusive coordinator slot (queued, never beside an
  operation or the idle pruner, which only fires when that slot is free) and
  settles the pruner's pending request after a run that was not skipped. Processes coordinate through `.nipa/lock` (`localrepo/lock.go`,
  `flock` on Unix, `LockFileEx` on Windows, a fresh handle per acquisition so
  holders in one process conflict like separate processes): clone, update,
  switch, tag switch, push (and `Plan`), merge, revert, restore, diff and
  `ReadBlob` hold it shared for the whole call (`lockShared` right after
  `Init`; the daemon gets it per operation through the same usecases, never
  per watched root), and prune takes it exclusive without waiting, returning
  `Skipped` with `repository busy` (`nipa gc` prints `skipped: repository
  busy`). The automatic prune runs after the operation released its shared
  lock (defer order), so it never upgrades in place.
- `SaveTree` semantics (see `store.go`): one transaction. The wanted tree is
  flattened (nodes parent-first) and diffed in memory against the stored
  `tree_nodes`/`files` rows (`syncRows`): parent, hash, mode, size, binary flag,
  encoding and the chunk blob are all compared, never the tree hash alone,
  because sparse, filtered and locally built trees do not guarantee that equal
  hashes mean equal rows. Only new or differing rows are upserted and rows that
  left the tree are deleted one by one, so saving a 10k-file clone with 5
  changes reads the stored rows and writes ~5 files plus their ancestor nodes
  (~20 ms), not the whole table. `Snapshot()` returns every `files` row. The same transaction drops `stat_cache` rows whose path left `files`.
  `meta_tree_hash` is re-set each save. `SaveTree(nil)` deletes every row.
  `SaveSyncedTreeView(root, commitID, sparse, view)` is `SaveTree` plus the
  `synced_tree` record in the same transaction (`SaveSyncedTree` is the same
  without a token, for manifests fetched through a client that returns none);
  plain `SaveTree` (and an empty `commitID`) deletes the record, so it can
  only ever describe the rows it was written with. `ClearSyncedTree` deletes only the record (rows stay); a sync calls it
  before writing to the working copy. `LoadSyncedTree` returns nil for a missing or unreadable record, which
  `Update` reads as "unknown, do the full sync" (`docs/internals/client.md`).
  Cached objects are never touched by `SaveTree`; only the GC above removes them.
- `SaveSyncedTreeRows(commitID, sparse, view, rows)` (`synced.go`) is
  `SaveSyncedTreeView` for a tree that is never held whole (the streamed
  clone feeds it from its manifest spool): one transaction deletes every
  `files` and `tree_nodes` row (`FileDeleteInRange`/`TreeNodeDeleteInRange`
  over `["", "0")`, which is every stored path), upserts the rows `rows`
  delivers as they come (a directory before its files and subdirectories,
  so the files' foreign key holds), then sets `tree_hash`, sweeps
  `stat_cache` and writes (or, for an empty `commitID`, deletes) the record.
  The rows equal `SaveSyncedTreeView`'s for the same tree
  (`TestSaveSyncedTreeRows_EqualsSaveSyncedTreeView`); a failure part way
  rolls everything back.
- Paged reads (`walk.go`), for callers that must not hold every row:
  `WalkSnapshotHeads(fn)` (status: path, hash, size, mode, binary flag and
  encoding, no `chunks` column, encoding labels shared), `WalkSnapshot(fn)`
  (the prune sweep: with chunk lists) and `WalkStatCache(fn)`, each in path
  order, `walkPageRows` (4,096) rows a query by keyset (`path > :after ORDER
  BY path LIMIT :n`: `SnapshotHeadPage`, `SnapshotFilePage`,
  `StatCachePage`). Pages are separate reads, like `Snapshot()` and
  `LoadStatCache()` are.
- `ApplyPush(clientDomain.PushApply)` (`push_apply.go`) turns the stored tree
  into the tree of the commit a push created, from the pushed files and
  removed paths instead of a manifest, in one transaction. Base check first
  (`clientDomain.ErrPushApplyBase`): the checkout is full, and the
  `synced_tree` record names `BaseCommitID` with an empty sparse set, or, for
  a push onto an empty branch (`BaseCommitID` empty), there is no record and
  no root row. Then `planPushApply` mirrors the server's `buildNewTree`: every
  directory from a touched path up to the root is rebuilt from its stored
  files (`FileHashesByTree`: path, hash, mode, no chunk blobs) and child
  directories (`TreeNodeChildHashes`); an untouched child keeps its stored
  hash and rows, a rebuilt directory left without files and children is
  dropped (the root never is), and so is an untouched child whose hash is the
  empty tree hash. A path left as a file and as a directory is refused with
  `clientDomain.PushApplyClashError` (nothing written), like the server does. Hashes come from `treehash.TreeHash`; the tracked mode
  class (1/2/3) is mapped back to the server's stored mode
  (`hashModeOfClass`) first, because `treehash` classifies stored modes and
  would read class 1 as an executable permission. Reads are three indexed
  queries per rebuilt directory, writes one row per pushed file, removed
  file and rebuilt directory, never the whole tree. If the computed root is
  not `TreeHash` it returns `*clientDomain.PushApplyMismatchError`
  (expected, computed) before any write. On a match it writes rows identical
  to what `SaveSyncedTreeView` writes from the new head's manifest
  (`pushedFileRow`, built one at a time when the plan is written, so a push
  of a whole tree does not hold every row and chunk blob next to the pushed
  files: mode as `domain.ClassifyPerm` class, binary forced for
  `chunker.IsLockablePath`, `chunker.NormalizeEncoding`, directory mode 0),
  deletes the `stat_cache` rows of the removed paths (`StatCacheDelete`, not
  the full sweep), and sets `tree_hash` and the `synced_tree` record
  (commit = the pushed commit, `[]`, and the view token `pushApplyView`
  picks). A token may only sit next to rows that are exactly the manifest of
  the commit in that view, because a delta against it is applied to those
  rows and "unchanged" keeps whatever they hold. The root hash check proved
  the rows are the new commit's whole stored tree, so what remains is whether
  the view hides any of it. `PushApply.View` (the push response's
  `serverDomain.PushView`, `docs/internals/protocol.md`) decides: no token in
  the response (an older server) keeps the base record's token as before; a
  pushed path the pusher cannot read (`HidesPushed`) records none (the rows
  hold a file the manifest hides; a delta would keep it for good when its
  directory never changes again, `TestEndToEnd_PushOfUnreadablePathDropsDeltaBase`);
  an unrestricted view records the response's token whatever the base held
  (none after an empty clone, a plain `SaveSyncedTree` or a refetch through a
  token-less client, or one from older rules); a restricted view records it
  only when the base rows were that view already: a push onto an empty branch
  (no rows) or a base recorded with the same token. Any other restricted base
  records none, which costs what keeping a stale token would: the server
  would decline it, so the next move fetches the full manifest. The decision
  is in memory, no extra query.
  (`TestApplyPush_RecordsTheViewThePushVouchesFor`.)
- `PlanTreeDelta(clientDomain.TreeDeltaApply)` / `ApplyTreeDelta(in, planned)`
  (`tree_delta.go`) apply a delta manifest (`treedelta.Delta`, the answer of
  `GetTreeManifestDelta`) to the stored rows instead of saving the target's
  manifest. Both run `planTreeDelta` in a transaction; the plan only reads,
  the apply also writes, so the caller can sync the working copy in between
  (rows are saved after the working copy, as in the full sync).
  - *Base check* (`checkDeltaBase`, `clientDomain.ErrTreeDeltaBase`): the
    `synced_tree` record names `BaseCommitID` with the same sparse set.
    `ApplyTreeDelta` with a `planned` result also accepts a missing record
    (the sync between plan and apply drops it, `ClearSyncedTree`) and then
    relies on `tree_hash` still being `planned.BaseTreeHash` and on the
    changes leading to `planned.TreeHash` again; any tree saved in between
    changes `tree_hash`. With `planned == nil` the record alone decides.
  - *Plan* (`treeDeltaPlan.dir`, recursive over the changed directories
    only): reads the directory's row, its files (`FileHashesByTree`: path,
    hash, mode) and its children's hashes (`TreeNodeChildHashes`). A file
    listed `unchanged` must be held (else `ErrTreeDeltaBase`: the base was
    not the stored tree); a file listed in full becomes a row
    (`deltaFileRow`, the row `flattenTree` writes); held files not listed are
    deleted. A directory listed `unchanged` keeps its stored hash and rows,
    or stays absent when the tree does not hold it ("keep what you hold, if
    anything"), or is removed when it is held with the empty-tree hash; a
    changed one recurses; held directories not listed leave with their whole
    subtree (range delete on the path prefix, `FileDeleteInRange` /
    `TreeNodeDeleteInRange`). Hashes are recomputed bottom-up with
    `treehash.TreeHash` over mode classes mapped by `treedelta.HashMode`; a
    changed directory that ends up without entries is dropped (the root never
    is). An `unchanged` root changes no row and no `tree_hash`.
  - *Verification*: when the delta carries `RootHash` the computed root must
    equal it, and with `planned` it must equal `planned.TreeHash`; otherwise
    `*clientDomain.TreeDeltaMismatchError` (expected, computed) and nothing
    is written. A delta without a root hash (a filtered or sparse view, an
    unprovable tree) is applied unverified: the computed hashes are the only
    ones, exactly as `treedelta.Apply` documents.
  - *Result* (`clientDomain.TreeDeltaChanges`): `Written` (path, the
    manifest file, and the stored row it replaces or nil when added; a file
    sent in full that equals the stored row costs no write and is not
    listed), `Removed` (the stored rows that leave, read by path, or by range
    for a subtree), `BaseTreeHash` and `TreeHash`. These are the only files a
    caller has to materialize or delete.
  - *Writes*: subtree range deletes, then the node upserts (parents first),
    file upserts, file deletes and node deletes; `stat_cache` rows of the
    removed paths (`StatCacheDelete`); `tree_hash`; the `synced_tree` record
    with the answer's view token. The result equals what
    `SaveSyncedTreeView` writes for the target's manifest (unit test
    `TestApplyTreeDelta_EqualsSavingTheManifest`, end to end
    `TestEndToEnd_DeltaUpdateProperty`). Reads and writes follow the changed
    directories, never the tree (`TestApplyTreeDelta_CostFollowsTheChange`).
- `stat_cache` is what keeps `nipa status`/`nipa diff` cheap on big binaries: a
  tracked file whose `(size, mtime)` match a fresh fingerprint (`mtime < cached_at`)
  is trusted without reading, while misses are rehashed (bounded worker pool in
  `Status`) and written back in one `SaveStatEntries` transaction. Fingerprints are
  recorded only when content is known — files materialized by `syncWorkingCopy` /
  `applyThreeWay` and files scanned by `Push`; update's no-op skip path is
  deliberately left alone because it never verified the file, so a dirty file is
  hash-detected once by `status`. Paths are working-copy relative (no leading
  slash) and the sweep strips `files.path`'s leading slash. `status --no-cache` /
  `diff --no-cache` force a full rehash (and refresh the cache). Accepted blind
  spot, same as SVN/Git: an edit that preserves size and mtime is invisible until
  the mtime changes.
- `ListDir(dir)` reads one level of the snapshot (`TreeNodeChildren` by
  `tree_nodes.parent_path`, `FileListByTree` by `files.tree_path`, both
  indexed; stored paths carry a leading slash, the root is `""`) and
  `SnapshotFile(path)` one row (`FileGet`), so per-directory callers never load
  the whole snapshot.
- Scoped reads (`scoped.go`), for commands whose cost must follow the change
  and not the repository (`usecase.trackedScope`, `Push.stagedBase`, the
  post-push prune): `SnapshotFiles(paths)` returns the tracked rows among the
  given paths (`FileListByPaths`, `IN (sqlc.slice)`, `pathBatch` paths per
  query; untracked and empty paths are absent; the map is sized by the rows
  found, since a first push asks for every path and finds none, and
  `StatEntries` likewise); `SnapshotFilesUnder(dir)` the
  rows below a directory at any depth, sorted, and `TracksUnder(dir)` whether
  there is one (`FileListInRange`/`FileFirstInRange`: a range of the `files`
  primary key from `/<dir>/` up to `/<dir>0`, the next byte after the slash,
  so there is no `LIKE`: `%` and `_` in names are plain bytes and `a` never
  matches `ab`); `SnapshotTreeHash()` the `tree_hash` meta row, what
  `Snapshot().TreeHash` holds. `FilesWithAnyChunk(hashes)` (`chunkset.go`)
  returns the tracked files whose chunk list holds at least one of the
  hashes, each once, sorted by path (`FilesWithChunk(hash)` is the same for
  one hash): the distinct 8-byte keys go to `FileListByChunkKeys` in batches
  of `pathBatch` (`id IN (SELECT file_id FROM file_chunks WHERE chunk_key IN
  (...))`, a key seek plus a rowid seek per match, pinned by
  `TestFilesWithAnyChunk_UsesTheIndex` through `EXPLAIN QUERY PLAN`), and a
  candidate is kept only when a wanted hash sits on a 32-byte boundary of
  its chunk list (`listsAny`), so a shared key or bytes straddling two
  hashes never match, exactly as the scan it replaced
  (`scanFilesWithAnyChunk` in the tests is that reference). There is no
  whole-table read for any number of hashes: ~0.2 ms for 1 hash, ~0.3 ms for
  16 and ~15 ms for 1,000 on the 300,000-file clone above, against ~130–150
  ms for the scan. A row whose blob is not a whole number of hashes is an
  error when it matches, as before. `RemoveObjects(hashes)`
  deletes named objects through the objects root (`openRealDir`), skipping
  missing ones and linked fan-out folders, and returns the count and bytes
  freed.
- Format version and upgrades (`upgrade.go`). The schema version lives in
  `PRAGMA user_version` (`schemaVersion`, now 2): an integer in the database
  header, written in the same transaction as the schema change, readable
  before any table exists, and out of reach of the `meta` key/value code. A
  database with tables and version 0 has the pre-versioning schema (frozen
  in `upgrades/v0.sql`, also the fixture the upgrade tests build old clones
  from). `Init` runs `ensureSchema` after opening (pragmas unchanged:
  `foreign_keys(ON)`, `busy_timeout`, WAL, plus a 64 MiB page cache): it
  reads the version (two cheap reads, no lock, when the clone is current);
  a newer version is refused with a 400 client error ("newer than this nipa
  supports", action "upgrade nipa") and the database is never used; a file
  without tables is created at the current version straight from
  `schema.sql`; an older one is upgraded by `upgradeSteps[v]` (version v to
  v+1), one step per `BEGIN IMMEDIATE` transaction that re-reads the version
  first, runs the step and sets `user_version`. Concurrent openers (the
  daemon, a CLI command, an editor plugin; goroutines or processes) race
  for the write lock: one upgrades, the others wait (busy timeout, then
  retry; after the first timeout they print "Waiting for another nipa
  process to finish upgrading the local repository...") and find the
  version current. A crash or error inside a step rolls its transaction
  back and leaves the previous version; the next open retries. Every
  command upgrades, read-only ones included (`nipa status` on an old clone
  upgrades it). Each step prints one line through the notice hook
  (`SetUpgradeNotice`; `cmd/nipa` prints it on stderr, default `slog.Info`):
  "Upgrading local repository format to version N (name)...". Steps run as
  SQL inside SQLite (`INSERT ... SELECT`), never loading a table into Go.
  Step 1 ("chunk-to-file index") rebuilds `files` with `id` (rename, create,
  copy in path order, drop), creates `file_chunks`, fills it with one sorted
  `INSERT ... SELECT` and creates the triggers. An old nipa can still open
  an upgraded clone (its `CREATE ... IF NOT EXISTS` are no-ops, its queries
  name columns, and the triggers keep the index on its writes).
  Step 2 ("working root") creates `working_root`, see below; a version-1
  nipa refuses an upgraded clone as newer, which is what a re-rooted clone
  needs (an old client would read its server paths as disk paths).
  *Adding a step*: append an `upgradeStep` (frozen SQL; never edit a step
  that shipped), bump `schemaVersion`, change `schema.sql` to the result and
  run `make sqlc`; `TestUpgrade_FreshSchemaEqualsUpgradedSchema` fails until
  a fresh database and an upgraded one have the same `sqlite_master`, and
  `TestUpgrade_*` cover the old-data, idempotence, concurrency, crash and
  newer-version cases. Old clones are never re-cloned.
- Working root (format version 2, `working_root.go`, docs/EXTERNALS.md
  4.2.1). `working_root(id INTEGER PRIMARY KEY CHECK (id = 1), prefix TEXT
  NOT NULL)` holds at most one row: the project folder a re-rooted clone
  (`nipa clone --root src`) shows as its working-copy folder. No row is the
  identity, every clone without `--root`. The database is authoritative;
  `SaveConfig` writes the prefix into `.nipa/config` `root` as a display
  copy and `LoadConfig` overrides `root` from the database when it is open.
  `WorkingRoot()` reads it (`WorkingRootGet`); `SetWorkingRoot(root)`
  writes it (`WorkingRootSet`, upsert) and is a no-op for the same root, but
  refuses with a user error ("the working copy root is fixed when cloning")
  a different root once one is stored, or any root on a clone that already
  has tracked rows. `Init` reads the row after `ensureSchema` and registers
  it with `clientDomain.SetWorkingRoot(target, root)`, the process-wide map
  the usecases ask through `clientDomain.WorkingRootOf(dir)` (a malformed
  row fails the open). Every other table keeps server paths: `files`,
  `tree_nodes`, `staged`, `stat_cache`, `pins`, shelves, the synced tree and
  its sparse prefixes (a re-rooted clone's sparse set is `[root]` or
  `root/<prefix>`).
- `stmtCache` (`stmtcache.go`): `saveTree`, `ApplyPush` and `ApplyTreeDelta`
  run their queries through statements prepared once per transaction.
  Preparing a `files` write compiles the three triggers with it, which costs
  more than the row; with a prepare per row a clone's `SaveTree` took ~27 s
  on 300,000 files before the index and ~64 s with it.
- The `localRepo` interface (used by `usecase.Repo.Clone`): `Init(target)` /
  `SaveConfig(domain.Config)` / `LoadConfig` / `SaveTree(*serverDomain.TreeNode)`,
  plus the content cache methods `MissingChunks` / `StoreChunks` / `OpenChunk` /
  `LoadChunk`, the working-copy fingerprints `SaveStatEntries` (`LoadStatCache` on the
  status/diff interfaces), staging (`StageAdd` / `StageRemove` / `ListStaged` /
  `ClearStaged`), the head pin (`SaveCommit` / `LoadCommit`) and the
  pending-operation state (`Save/Load/ClearMergeState`,
  `Save/Load/ClearRevertState`). `Push.Run` reads both pending states: merge state
  wins for the base tree/second parent (plus `TargetCommitID`), otherwise
  `RevertState.CurrentTreeHash`/`CurrentCommitID` is the base, and when neither is
  pending the pinned head commit (`LoadCommit`) is sent as `base_commit_id`; both
  states are cleared only after a successful push, and a multi-target revert
  sequence blocks `Push.Run` until `--continue`/`--abort`.
- `clientDomain.Snapshot` files carry the file-level hash (`files.hash`, derived
  from the server manifest by `client/grpc.toServerFile` as `chunker.FileHash` of the
  chunk hashes) plus the `Chunks` hash list decoded from `files.chunks`; content
  itself stays in the loose object store.

