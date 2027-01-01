# Client daemon internals

Agent-oriented implementation notes (moved from AGENTS.md). User-facing design docs live one level up in `docs/`.

Flow for `nipa serve` (client daemon, design in `docs/DAEMON.md`):
`cmd/nipa/serve.go` builds `daemon.NewServer` (proto
`internal/client/grpc/proto/daemon.proto`, generated
`internal/client/grpc/daemonpb`) and publishes `~/.config/nipa/daemon.json`
(`{pid, port, token, version}`, 0600, atomic write); every RPC must carry the
`x-nipa-daemon-token` metadata (constant-time compare), and `Shutdown`/SIGTERM
drain in-flight operations before removing the file. `Serve` refuses to start
only when the recorded daemon answers a `Ping` with the recorded token
(`running.go`): a live pid proves nothing, since the system reuses the pid of a
killed daemon. A dead pid is not asked, a refused connection or token means
stale, and a daemon that accepts the connection but is slow gets 5 s
(`runningPingTimeout`). The record is read again after each unanswered ping, so
a daemon published meanwhile is asked too; two starts that both read before
either writes can still both win, as there is no lock. `WatchRepo(root)` resolves
any path inside a clone to its root (up to 32 parents), validates
`.nipa/config` and pins a per-root entry: cached `localrepo` handle +
`usecase.WorkingCopy`, watcher/reconciler, coordinator and a `RepoOps` graph
(`serveRepoOps` builds one usecase set and one gRPC client per root, since the
client transport binds one host at a time). `Status`/`Stage` are read-through
`WorkingCopy` calls under the shared coordinator slot (`Stage` with
`check_line_endings` adds `AddOptions.CheckEndings` and answers
`StatusResponse.line_endings`; a push's report reaches `PushResult` through
`progressAdapter.LineEndings`; `DiffFile.line_endings` is
`diff.EndingsChange`; `Status` reports the
configured branch and the detached `head` marker); `RestoreLines`
(`daemon/restore_lines.go`, exclusive slot, `WorkingCopy.RestoreLines` over
`diff.RestoreLines`) recomputes the diff with the same budget and no
whitespace options as `DiffFiles`, so its line numbers match, and refuses when
the working file's hash is not the one sent or the file is saved meanwhile; the
replaced content stays in `repo.lineUndo` for `UndoRestoreLines`; `RestoreProperty`
shares all of that and edits through `preview.RestoreProperty`, which swaps the
original text of the property (never the displayed value), refuses what cannot
go back alone (shared lines, a container that is gone, references to removed
objects, lists of scene objects) and re-parses its result; `IgnorePaths`
(`daemon/ignore.go`, exclusive slot) validates every target with
`ignore.RuleFor` before writing, then appends the anchored rules with
`ignore.AppendRules` (`.nipaignore`) or `ignore.AppendLocalRules`
(`.nipa/ignore` when `local` is set) and publishes a refresh-everything
change notice only when at least one rule was new; `Update`/`Switch`/
`Push`/`Merge`/`Revert` take the exclusive slot (FIFO, queued exclusive blocks
later shared waits) and stream `OpEvent`s (queued/started/progress/result/
failure; cancelling the stream always terminates it with a failure event).
`Switch` detaches at a tag when its request carries `tag`
(`UpdateRunner.SwitchTag`), otherwise switches branch.
`Diff` streams rendered patch/stat/name output (64 KiB chunks, file-by-file for
patches) under the shared slot (`show` + one revision diffs a commit against
its first parent, `DiffOptions.Show`); `DiffFiles` runs the same request but streams
one structured `DiffFile` per path (status, `internal/preview` viewer kind,
side metadata, counts, `greet.DiffHunkDetail` hunks capped at 1 MiB per file)
for the desktop GUI. Each file is diffed under `diff.DefaultBudget`
(`FileHunksBudget`): a file over it is not diffed at all and comes back with
`hunks_omitted` and `counts_approximate` (estimated counts), so one huge text
asset in a commit listing cannot exhaust the daemon. `DiffFiles` also sets
`DiffOptions.MaxTextBytes` to the budget's `MaxBytes`, so such a side is not
even loaded whole (counts are estimated from its first 16 MiB); `Diff` passes
0 and renders full patches. `ReadBlob` streams one file version (working copy,
offline `snapshot`, or a `revision` whose chunks are downloaded first) through
`usecase.Diff.ReadBlob`, and `Preview` decodes old/new images with
`internal/preview` into downscaled PNG chunks plus pixel-diff stats (415 for
non-image or unsupported formats). `SerialDiff` serializes one repository's
`Run`/`ReadBlob` calls (one shared localrepo handle), so `Preview` only reads
each side's bytes inside the `ReadBlob` callback and decodes
(`decodeImageAt`/`decodeThumbnail`, test seams, snapshotted per request into
`decoders`), downscales and compares after it returns, outside the lock. The
two sides run in an `errgroup` (`decodePreviewJobs`): reads stay chained in
request order (old, then new), each side decodes and renders in its own
goroutine as soon as its read is done, so the old side decodes while the new
one is read and the decodes overlap (never more than two). The first error
cancels the other side and is the one reported (same 415/400/404 mapping); a
cancelled call returns its `ctx` error and sends nothing further. With two
sides the compare runs once at full resolution
(`preview.SummarizeDiff`), then the full-resolution pixels are dropped before
anything is sent; events keep the old order (old preview, new preview,
diff). Non-thumbnail previews use an in-memory `previewCache`
(`previewcache.go`, byte-bounded LRU, `Options.PreviewCacheBytes`, default
256 MiB, negative disables, an entry above half the budget is not kept). It
holds no pixels: each side's rendering (`renderedSide`) per identity +
level/face + max_size, the pair's `preview.DiffSummary` (per-delta counts and
bounds, ~10 KiB, answers any threshold) per both identities + level/face, and
the raw bytes of textures with several levels or faces (DDS/KTX2) per
identity, so a level/face switch decodes again without reading. The identity
is `blobIdentity` from `StatBlob` (the thumbnail key without version/tail);
results are stored only when the read matched the stat (`readStillCurrent`)
and never for errors. Concurrent decodes of the same side surface share one
`singleflight` decode; a follower whose leader was cancelled decodes again.
A thumbnail
(`thumbnail.go`: one side and `max_size` <= `maxThumbnailSize` 256) first
resolves the side with `DiffRunner.StatBlob` (`usecase.Diff.StatBlob`: a plain
stat for working files, which `SerialDiff` runs without its lock; the tree,
snapshot or shelf entry for stored versions, no chunk download) and looks the
rendering up in the on-disk `internal/client/thumbcache` (opened lazily at
`Options.ThumbnailCacheDir`, default `$NIPA_THUMBNAIL_CACHE_DIR` or
`<user cache>/nipa/thumbs`, shared by every repo and daemon, 256 MiB, oldest
mtime evicted, a hit touches the entry). The key is
`thumbnailFormatVersion` + content hash + extension + size for stored
versions, or absolute path + size + mtime_ns for working files, plus
max_size/level/face; bump `thumbnailFormatVersion` when a decoder, the
downscale or the record changes. A hit replays the stored `ImagePreview`
(side relabelled) and PNG without reading, decoding or taking a slot. A miss
takes one of `thumbnailDecodeSlots` (2, ctx-aware), re-checks the cache,
reads and decodes (`decodeImageForSize` seam: DDS/KTX2 from the smallest
covering mip), and stores the rendering only if the read matches the stat
(size and hash, and a working file re-stats the same); write errors are
ignored and failures are never cached. Two-sided and larger previews skip
the disk cache and slots and use `previewCache` instead. `WatchChanges` streams coalesced change
notices per root (watcher batch paths after the stat refresh; empty = refresh
all after ops and stage/restore) for the GUI, and `Status` reports `added`
(staged paths the snapshot does not track) and `root` (the project folder of a
re-rooted clone, `nipa clone --root`; every path the daemon returns or takes
is then relative to it, and the handlers that read localrepo rows or forward
lock paths map them: `ListFiles`, `SearchFiles`, `LockStatus` (`Path` and
`LockPath`), `ProxyLockFile`/`ProxyUnlockFile`, `SyncPlan`, and the sparse
prefixes of `RepoInfo`/`DiskUsage` (what `SetSparse` takes back) and the
`DiskUsage` pinned paths; see client.md "Re-rooted
working copies"). Watcher paths are disk paths; `RefreshStatEntries` maps
them to server. An fsnotify watcher debounces events into
dirty batches and a background reconciler refreshes `stat_cache` through
`WorkingCopy.RefreshStatEntries`; watcher failure or event loss is harmless
(read-through status still stat-detects). The fsnotify source never watches a
parent boundary (`boundary.Set.WalkDir` in `addRecursive`: declared externals
and nested working copies) and `outsideParent` drops events with a nested
`.nipa` segment or inside a boundary (dropping that folder's watches, for a
working copy created below the root after the watch started); an event on
`.nipaexternals` reloads the declared paths. `Proxy*` RPCs forward `greet.*`
messages verbatim over `Client.ServiceClient()`, filling the clone's
org/project context from `.nipa/config` (`ProxyCommitLog` fills a missing or
non-positive `limit` with `defaultProxyCommitLogLimit` = 100, so a caller
never gets the whole history in one go; desktop, Unity and Godot pass their
own page size); server-scoped `AccountStatus`/`Login`/`LoginSSH`/`ListProjects`/
`RemoteBranches`/`RemoteTree`/`RemoteTags`/`RemoteCommits` run on a fresh
connection per call (`withRemote`; `RemoteTree` sets `has_externals` from
the listing, the tag/commit calls refuse a request without a project
context)
(`Options.Accounts`, wired in `cmd/nipa/serve.go`; the daemon never prompts),
`ProxyTagList`/`ProxyTagCreate`/`ProxyTagDelete` forward the tag RPCs,
`ProxyResolveIssues`/`ProxySearchIssues` forward the issue tracker reads
(`proxy_issue.go`; commit, branch and merge request payloads already carry
`issue_keys`),
`ProxyMergeRequestUpdate`/`Commits`/`Checks`/`Timeline`/`AddComment`/`Reply`/
`Resolve` complete the merge-request surface, `WatchEvents` polls the server per root (branch log vs the pinned commit,
lock list, open merge requests' review requests) and streams `RepoActivity`
with teammate `pushed`/`lock_released`/`review_requested` events,
`Conflicts`/`ResolveConflict`
(`usecase.Conflicts` over the merge/revert state's `conflict_kinds`,
`conflict_binary` and `resolved` fields, filled by `applyThreeWay`) list and
settle conflicted files for the GUI, `Status`
reports a waiting merge/revert as `pending` (+ `pending_remaining`) and
`Status.Warnings` as `warnings` (e.g. a malformed `.nipaexternals`; desktop
and the plugins do not show it yet),
`Clone` streams `OpEvent`s outside any repo slot and `SetSparse` stores the
prefixes then updates under the exclusive slot; `LockStatus` joins the lock list,
the project `lock_scope` (new `LockStatusResponse.lock_scope`; global: every lock applies on every branch; branch: default branch = mainline locks, empty from an old server = branch), admin rights and the
caller id (`Client.UserID`, the access token's JWT `sub`) with the status into
per-file `mine`/`theirs`/`needed`/`free` states for changed binaries; `UnwatchRepo` waits for in-flight refs
before closing handles.

JSON bridge (design in `docs/DAEMON.md`): `Server` also binds a second loopback
listener (`--json-port` / `NIPA_DAEMON_JSON_PORT`, published as `json_port` in
`daemon.json`) served by `jsonbridge.go`, a reflection-driven HTTP/1.1 adapter
for engine plugins that cannot speak gRPC (Unity first): `POST /v1/<Method>` protojson-decodes the body
and invokes the daemon's own gRPC listener with the forwarded
`x-nipa-daemon-token` (unary = JSON, server streams = NDJSON, errors mapped to
HTTP statuses, non-loopback `Host`/`Origin` refused). `MetaWarnings`
(`daemon/metawarnings.go` over `internal/unitymeta` / `internal/godotmeta`,
`engine` = `unity|godot`, empty detects `project.godot` then
`ProjectSettings/ProjectVersion.txt`) is the sidecar lint RPC the desktop
service and engine plugins call. `PushPlan` (`daemon/pushplan.go`, shared
slot) returns the push plan's changes with `assetscan.PushReport`'s
`asset_violations` and `asset_impact` (broken, newly_unused, truncated);
budget/impact failures become `warnings`, never an RPC error. It runs over
`RepoOps.PushCheck` (`NewPushChecker`: its own `Push` + `Diff` usecases,
serialized). `Generate` (`daemon/generate.go`, `kind` = `commit|mr`,
optional `source`/`target`) gathers the `aicontext` input under the shared
slot over `RepoOps.Generate` (`SerialGenerator` around `serveGenerator`: a
`generate.Generator` with its own `Diff`/`Repo` usecases and the root's
client as `Connector`), then asks the model outside the slot and answers
`{title, text, model, source, target}` without the trailer; the model is
resolved per call (no restart after a settings change) and a missing
endpoint/model is `FailedPrecondition`. `DiskUsage` (`daemon/storage.go`,
shared slot) answers `localrepo.DiskUsage`: snapshot file count and bytes
from one `SnapshotUsage` aggregate query (no working-tree walk), one pass over
`.nipa/objects` for cache bytes and object count, the lock pins and the
sparse prefixes. `GC` runs `usecase.PruneCache` on the root's cached handle
under the exclusive slot (queued like an operation) and returns `{objects,
bytes, skipped, skip_reason}`; a completed run settles the `cachePruner`'s
pending request. `ListFiles` (`daemon/files.go`,
shared slot) lists one directory: `localrepo.ListDir` rows merged with a
status cached per root (`repo.cachedStatus`: reused while the change hub's
generation is unchanged and younger than 5 s; the `Status` RPC refreshes it)
plus untracked/added files and on-disk-only folders; no lock data and no
server call. `RestoreRevision` (exclusive slot, `OpEvent` stream, result
`restore`) runs `RepoOps.Restore` (`usecase.RevisionRestore`: commit-scoped
download of one file of a commit, raw content streamed into place and text
through the cache and `materializeFile`, nothing staged; refuses pending
merge/revert/shelf apply, unsafe paths, paths outside the sparse set,
folders, unknown commits or paths; details in `client.md`). `AssetRefs`, `Provenance` and
`SetProvenance` (`daemon/assetrefs.go`, `daemon/provenance.go`, shared slot)
serve the desktop where-used and origin panels; see the asset references and
provenance flows. `Blame` (`daemon/blame.go`, shared slot, `SerialBlame`
over `RepoOps.Blame` = `usecase.Blame`) streams `progress` per version read
and then the `result` (lines with `commit_id`/`uncommitted`, the commits
they point at, `truncated`). `LoginSSH` takes an optional `key_path` +
`passphrase` (exactly that key, no fallback, never logged). Shelves
(`daemon/shelve.go` over `usecase.Shelve`, flow below): `ShelveCreate`/
`ShelveApply` (exclusive slot, `OpEvent`, results `shelve`/`shelve_apply`,
`abort` on apply), `ShelveList`/`ShelveDrop`/`ShelveFiles` (shared slot);
`SyncPlan` (shared slot) answers `usecase.OverwrittenPaths` over
`Update.TargetTree` (`UpdateRunner.TargetTree`) and a fresh status.

Externals (`daemon/externals.go`, design in `docs/DAEMON.md` "Externals"
and `docs/EXTERNALS.md` 4.8.1): `Options.Externals` (`ExternalsRunner`, the
`usecase.Externals` from `serveExternals` in `cmd/nipa/serve.go` over the
shared `cmd/nipa/externals.go` factory: one fresh client and non-prompting
`Auth` per external server and run) is one per daemon, not per root.
`ListExternals` runs `List` under the shared slot; `SyncExternals`/
`AddExternal`/`EditExternal`/`BumpExternals` go through `runOp` (exclusive, phase
`externals`) and `runExternals`, which plugs the `progressAdapter` in as
download progress, `progressAdapter.external` as `Report` (announces the
`externals` phase on the first result, then an `OpEvent.external` per
external, dropped like progress when the buffer is full) and collects
`Warn`; `buildOutcome` turns an `*usecase.ExternalsSyncError` into
`ExternalsOutcome.error` + per-result `error`/`failed`, any other error
fails the call (`wholeFailure` marks an `add` or `edit` that declared
nothing; `EditExternal` keeps the request's mode default, unlike
`AddExternal`'s `all`).
`RemoveExternal`/`PinExternals` are unary under the exclusive slot.
`Update`/`Switch`/`Clone` validate `externals` (`usecase.ParseExternalsMode`)
before the parent op and run `externalsStep` after it (never failing it;
outcome in `SyncResult.externals`, nil when empty). `Switch` takes one of
branch/tag/commit (`UpdateRunner.SwitchCommit`). `Status` adds
`statusExternals` (one `os.Stat` of `.nipaexternals`, then a cheap `List`,
not-ok entries, list warnings merged without duplicates, a list error is a
warning). The mutating externals calls (`SyncExternals`, `AddExternal`,
`EditExternal`,
`BumpExternals`, `RemoveExternal`, `externalsStep`) hold the parent's slot
and then `holdNested`: the exclusive slots of the watched roots below it,
taken in `registry.list()` root order (an ancestor sorts first, so holders
never wait on each other), released with a refresh notice each;
`PinExternals` only reads nested copies and skips it. The JSON bridge derives its routes
from the descriptor, so the new RPCs need no registration.

