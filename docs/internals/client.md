# Client internals

Agent-oriented implementation notes (moved from AGENTS.md). User-facing design docs live one level up in `docs/`.

- **Client** (`internal/client/`): `cli` (cobra commands: login (password or SSH
  key), clone, init (adopt an existing folder), branch
  (`-a` list, `-c` create+switch, `-d` delete), tag (list, `-c` create, `-d`
  delete), add, remove, restore, status, push, update, switch (branch, `--tag` or `--commit`),
  merge, revert, log, diff, blame, assets check, provenance, acl, group, sparse-checkout, mr, lock, unlock, gc, shelve, ignore import, import git, serve, mcp), `usecase`
  (clone/login, push, update/switch (incl. sparse and detached-tag checkout),
  merge, revert, diff, log, blame (`blame.go`: path log via
  `GetPathCommitLog`, at most 500 commits that changed the file, each version through a
  dir-scoped `GetCommitDirManifest` + commit-scoped download, lines
  carried back with `diff.Lines` and attributed newest first until every
  line has an owner; working file vs pinned commit marks `Uncommitted`,
  text ≤ 2 MiB, older binary/large versions end the history like the cap;
  afterwards only the chunks it downloaded are pruned, `pruneCandidates`),
  tag management,
  permission, merge-request orchestration, file locks over small interfaces; `threeway.go`
  holds the shared materialize/stage/delete core), `grpc` (gRPC transport,
  converts pb→server domain types; `Client.ServiceClient()` exposes the typed
  pb client for the daemon proxy), `securestorage` (keyring-backed token store), `config`
  (`~/.config/nipa/config.json`: `diffExternal`, `uploadWorkers`,
  `downloadWorkers`, `downloadStallSeconds` (early restart of a hung
  download, see `docs/internals/protocol.md`),
  `uploadWindowMiB`, `llm`), `difftool`
  (external diff runner), `ignore` (root `.nipaignore` + local `.nipa/ignore`
  pattern matcher for untracked working files), `domain` (client
  config/url/errors/commit/pending state), `localrepo` (`.nipa/` local metadata
  + SQLite),
  `daemon` (the loopback gRPC service behind `nipa serve`, see the flow below),
  `mcp` (the stdio MCP server behind `nipa mcp`), `assetscan` (asset change
  runner), `aiprompt`/`aicontext`/`llm` (generation; flows below).
  `localrepo.FindRepoRoot`
  searches up to 32 parent directories for a `.nipa/config` so every in-repo
  command works from subdirectories.
- **Diff engine** (`internal/diff/`): pure package shared by client and server
  candidates — Myers line diff (`Lines`/`LinesWith` with an equality hook for
  whitespace ignores), tree-state comparison
  (`Entry`/`Change`/`Compare`/`FromTree`/`LoadContent`), rename detection
  (`DetectRenames`), content assembly (`AttachContents`), a server-facing
  tree-vs-tree entry point (`TreeDiff`) and unified/stat/name rendering.
  `internal/merge` (three-way tree decisions + diff3 text merge, shared by the
  client and the server merge strategies) delegates its line diff to
  `diff.Lines`. `MergeText` compares lines without their ending (`text.keys`)
  and picks the ending three-way: `mergedEnding` for the file's style, set on
  every line when there is one, else `keptLine` per line (a mixed file is never
  normalized). Without a CRLF on any side the output is byte-identical to the
  plain diff3 (`endings_ref_test.go` keeps the old algorithm as reference).
  Marker lines follow the file's style, so every marker parser must accept
  `\r\n` (`usecase.hasMarkers`, desktop `lib/conflicts.ts`). `ThreeWay` sees
  hashes only, so both callers settle add/add conflicts that differ in endings
  only (`Result.EndingCandidates`/`KeepOurs`, `settleAddAdds`); the server
  reads nothing when another conflict already refuses the merge.
  `internal/diff/endings.go` classifies styles (`EndingScanner`, streaming) and
  detects ending-only changes (`EndingsChange`). `Options.NoteEndings` renders
  those as one note; only `nipa diff` sets it, so the daemon, server and shelf
  patches keep their hunks. Keep `internal/diff`
  free of client imports: the server merge-request diff reuses it.
  The line diff trims the common prefix/suffix, then runs linear-space Myers
  (divide and conquer on the middle snake): O(lines) memory, O(lines × edits)
  time, removed lines before added ones within a change run.
  `LinesBudget(a, b, eq, maxCost)` gives up (`ok=false`) once the edit
  distance exceeds `maxCost`. `HunksBudget`/`FileHunksBudget` take a
  `Budget{MaxLines, MaxBytes, MaxCost}` (zero field = no limit;
  `DefaultBudget` = 200k lines / 16 MiB per side, 5000 edits; the edit cap
  skips one-block insertions/deletions such as added files) and return a
  `HunkResult` with hunks, exact counts, or `Omitted` + `Approx` counts (lines
  left after trimming, an upper bound) without diffing. Every path that diffs
  content nobody opened (daemon `DiffFiles`, server MR/commit diffs, review
  anchoring) goes through the budget; `Hunks`/`FileHunks`/`FilePatch` stay
  unbudgeted for explicit CLI use. `FilePatchHunks` renders a patch from
  already computed hunks so callers diff once. `FilterIgnored` needs no diff
  (zero edits ⇔ same line count and pairwise equal). `lines_ref_test.go`
  keeps the old stored-trace Myers as a test oracle: the property/fuzz tests
  check the new scripts apply and have the same edit count.

Flow for `nipa log` (`cli/log.go`, `usecase.Repo.OpenLog`): without `-n`
the log shows `defaultLogLimit` = 100 commits; `-n 0` or `--all` reads the
full history, `--all` with a positive `-n` and a negative `-n` are user
errors. `OpenLog` returns a `CommitLogPager` that fetches nothing until
`Next`: each page asks `GetCommitLog` for `min(500, commits still wanted)`
(the default sends one request with `limit=100`), and the next page starts
at the first parent of the last entry, so pages never overlap and a commit
without a parent ends the walk without an extra request. `More()` is true
when the walk stopped at the limit while the last entry still has a parent
(no count query, no limit+1). Only the default limit prints the hint
`Showing the latest 100 commits; use -n <count> or --all to see more.`: on
stderr for plain/`--json` output (stdout stays clean when piped), as the last
pager line in the interactive pager. Plain output streams page by page
(`streamLogPlain`, which ignores SIGPIPE so a closed stdout yields EPIPE); a write that fails with `EPIPE`/`io.ErrClosedPipe` (the
reader went away) stops the walk and returns nil. `--json` collects the
requested commits into one document. The interactive pager
(`runLazyViewportPager`) fetches the first page before taking the screen,
then loads the next page in a goroutine only when the view comes within a
screen of the loaded end (footer shows `of N+` while more may come); quitting
cancels the context of a load in flight. `Repo.Log` (MCP `log`, `aicontext`)
is the collecting form of the same pager, always called with
`WithCommitLogMax`. The server caps one `GetCommitLog` page at
`maxCommitLogPage` = 1000 (default 50).

## Re-rooted working copies (`nipa clone --root`)

A re-rooted clone (docs/EXTERNALS.md 4.2.1) shows one project folder as its
working-copy folder: `nipa clone --root src` puts server `src/solver.cpp` at
`<target>/solver.cpp`. Server paths stay server paths everywhere (localrepo
rows, synced tree, manifests, chunk scopes, pushes, locks, pins, shelves, the
stat cache); only the disk boundary maps them, through one mapper:
`clientDomain.WorkingRoot` (`ToDisk` / `ToServer` / `DiskOrServer` /
`SparseToServer` / `SparseToDisk`, identity for the zero value). The root is
stored in localrepo format v2 (`working_root`, see localrepo.md) and
registered per folder when `LocalRepo.Init` opens the clone
(`clientDomain.SetWorkingRoot`/`WorkingRootOf`, keyed by the cleaned and
absolute folder), so code that has only the root folder asks for it; a
folder with no entry maps with the identity, which keeps every clone without
`--root`, and every stub-based test, exactly as before.

- `CloneRooted` (`Clone` is `CloneRooted` with no root) validates the root
  (`NewWorkingRoot`: no `..`, no `.nipa`, valid local segments), refuses a URL
  path with a root (also in `cli/clone.go`) and a local repo without
  `SetWorkingRoot`, asks the manifest with `SparseToServer(sparse)` (`[root]`
  or `root/<p>`: to the server a re-rooted clone is a sparse checkout), and
  `initClone` stores the root before anything is written.
- Usecase helpers (`usecase/working_root.go`): `diskPath(root, p)` for reads
  and stats (a path outside the root maps below `.nipa/outside-root/`, which
  never exists, so it reads as missing), `diskName` for work-tree writes and
  removals (refuses outside the root and the root folder itself),
  `belowRoot`, `serverRel` (walked or typed path to server), `displayPath(s)`
  (outside the root shown as `/server/path`), `rootTargets` (command targets
  to server), `rootFilters` (diff filters; none means the root),
  `displayDiffs`, `refusePartialCheckout`.
- Applied at: materialize/direct writes and the swap planner (`sync_swap.go`:
  parent-folder loop bounded by `belowRoot`, folder clears and prunes through
  `diskName`), guarded removals in update, every `filepath.Join(root, p)` of a
  tracked path (`diskPath`), the write guard (`checkGuarded`: path checks on
  both spaces, the link guard on the disk path), `statusWalk` and
  `walkWorkingFiles` (walk on disk, report server), the ignore matcher (disk
  paths; exemption lookups server), boundary checks (disk), add/remove/
  restore/revision restore/shelve/resolve targets (typed → server),
  `ReadBlob`/`StatBlob`/blame/provenance hashing (disk join), lock paths
  (`lockServerPath`), `SetSparse` (`SparseToServer`), `RefreshStatEntries`
  (watcher paths → server).
- Public results are disk paths: `WorkingCopy.Status` (wrapping the internal
  server-path `status`; sets `Status.Root`), `Conflicts.List`, `Diff.Run`,
  `Diff.WorkingFiles` (and its sparse set), `Push.Plan`, shelf entries
  (`Create`/`List`/`Show`/`Apply`), `OverwrittenPathsIn`, blob entries. So the
  CLI, daemon and MCP mostly pass paths through unchanged.
- Off in a re-rooted copy: declared externals (`boundary.Load` and
  `syncBoundaries` declare none; nested `.nipa` folders still bound), and
  provenance (`LoadProvenance` returns nil, `SetProvenance` refuses: the
  `.nipaprovenance` file lives at the project root). `nipa merge`/`revert`
  refuse with a message naming the root (`refusePartialCheckout`).
- CLI: `status` prints `Root: src/` (JSON `root`), `sparse-checkout list`
  prints `root: src/ (prefixes are relative to it)` and edits prefixes
  relative to the root (`sparseRootConfig` → `SparseToDisk`), lock output
  shows `disk (server)` or `/server` outside the root (`lockPathLabel`); lock
  JSON keeps server paths.
- Daemon: `StatusResponse.root`; `ListFiles` maps the requested folder to
  server and the rows back; `SearchFiles` (`rootedHits`) and `LockStatus`
  (`rootedLockView`/`displayLockStates`) show disk paths; `ProxyLockFile`/
  `ProxyUnlockFile` map the GUI's path to server (`lockRequestPath`) before
  the server and the pins see it; `SyncPlan` uses `OverwrittenPathsIn`.

Flow for `nipa clone <url> <target>`: `cli/clone.go` parses the URL →
`usecase.Repo.Clone` → ensure empty target → login → resolve default branch (or
`GetBranchByName` when a branch is given) → fetch tree manifest (gRPC
`GetTreeManifest`, recursive, with the URL path) → `localRepo.Init(target)` →
`SaveConfig` (`.nipa/config` json: url + branch + sparse prefixes) →
`syncWorkingCopy` (shared with update/switch: download missing chunks through
the commit-scoped `ChunkScope`, materialize files, record `stat_cache`
fingerprints; raw files no pin covers whose manifest chunk sizes
(`FileNode.chunk_sizes`, mapped by `client/grpc.toServerFile` into
`Chunk.SizeBytes`; older servers send none and take the cache path) add up to
the file size are written directly (`direct.go`): a truncated
`.nipa-materialize-*` temp file per file, chunks already in `.nipa/objects`
copied locally, the rest written by `downloadChunks`' hash-verifying workers
at every offset they occupy, a file is chmodded
(same read-only rule as `materializeFile`) when its last chunk landed, and
the working files are `replaceFile`d (bounded pool) only after the whole
download and `materializeAll` succeeded; any failure removes the unreplaced
temp files, removals still run last; with a client that implements
`DownloadChunksStream` (the gRPC client) a raw chunk no cached file shares is
never buffered: `directPlan.receive` copies the response body into the first
temp-file offset it occupies through a BLAKE3 `chunker.Hasher` and a pooled
256 KiB buffer, checks size and hash, copies it file to file to its other
offsets, and `settle` books it once (`downloadChunksStream` dedups under a
lock, since streamed chunks are booked from the transfer workers), so memory
no longer grows with chunk size or transfer concurrency; nothing a failed or
repeated `receive` wrote is used, because files are swapped in only after
every chunk settled. Temp files are not reopened per chunk: every write,
streamed or buffered, borrows the file's handle from the plan's `tempHandles`
(`usecase/direct_handles.go`) and writes by offset (`WriteAt`), so concurrent
workers share one handle per file. At most `maxOpenTemps` (64) handles stay
open between writes (the least recently used idle one is closed to make
room; handles being written are never closed, so a burst can exceed the
bound by the files in flight), a file's handle is closed when its last chunk
settled, and `finish`/`cleanup` close everything before a temp file is
renamed or removed (Windows refuses both on an open file); a close error of
an evicted handle fails the file when it completes. Chunks the object cache keeps are streamed too
(`syncStreamTarget`): into the cache through `localrepo.StoreChunkFrom`
(temp file, hashed on the way, renamed only when the hash matches), and a
chunk both a cached and a direct file need is stored first and placed from
there; only a repository without `StoreChunkFrom` (test stubs) buffers them.
`downloadMissing` (diff, blob, shelve, merge, the restore cache path) streams
into the cache the same way. Planning walks the tree with `walkTreeFiles` and
copies chunk lists only for the files it rewrites (`treeFileHash` compares an
unchanged file without copying). Removals (`removeLeftFiles`) run on the
`runPool` and trust a fresh `stat_cache` fingerprint before hashing a file,
then remove the folders they emptied; a file that became a folder or a
folder that became a file is freed earlier (file/folder swaps, below).
Every sync and restore brackets its writes with `beginWorkingWrite`
(`usecase/sweep.go`): `localrepo.BeginWorkingWrite` keeps a locked marker in
`.nipa/writes/`, so a marker nobody holds means a write was killed, and the
next write then sweeps `.nipa-materialize-*` files older than itself minus 5 s
from the working copy (younger ones re-arm the marker; nothing is walked on a
clone that was never interrupted; `nipa gc` also removes ones older than an
hour). Modes set by `Chmod` go through `fsperm.Mask`, which drops the group
and other bits the process umask clears. Everything else (zstd text, pinned raw, unknown chunk sizes)
goes through the object cache and `materializeAll`) → `SaveTree` → `SaveCommit` (branch head commit id).

Streamed clone (`usecase/clone_stream.go`, what the gRPC client and
`localrepo` take; test stubs without `StreamTreeManifestTo` /
`SaveSyncedTreeRows` keep the flow above): the clone never holds the
manifest. (1) `localRepo.Init` + shared lock, then the full manifest (by head
commit id, recursive, no base) is read with `grpc.StreamTreeManifestTo`,
whose `streamAssembler` applies `treeAssembler`'s checks (safe names, whole
hashes, depth) holding only the open file and the directory stack, into a
`manifestSpool`: a temp file in `.nipa` (`clone-manifest-*.tmp`, unlinked
right after it is created except on Windows, removed when the clone
returns), one varint record per directory and file in stream order (path,
hash; mode, size, binary/sized flags, encoding, file hash, chunk hashes and
sizes). The spool checks the file/folder clash `checkWriteLayout` checks
(`writeLayoutError`, same message) with only the names of the open
directories, since a directory's files come before its subdirectories. A
manifest that fails (stream error, unsafe name, clash) removes `.nipa` again
(and the target when the clone created it), as when the manifest was read
before `Init`. A retried stream (`Restart`) truncates the spool. (2)
`SaveConfig`. (3) `writeSpooledWorkingCopy`: under one `beginWorkingWrite`,
the spool is read back in batches of at most `cloneBatchFiles` (16,384)
files or `cloneBatchChunks` (131,072) chunk references (a bigger file goes
alone), each run through the same `syncPlan` as every sync (empty base,
nothing removed): guards, `MissingChunks`, direct and cached writes,
downloads, `materializeAll`, `directPlan.finish`, `stat_cache` rows per
batch. `runProgress` turns the batches into one download run (one
`DownloadStart` with the spool's totals, counts carried over, one
`DownloadEnd`); its object total counts chunk references, so shared chunks
can leave the count below it. (4) `localrepo.SaveSyncedTreeRows` replaces the
rows with the spool's in one transaction (rows, `tree_hash`, stat cache
sweep, synced-tree record with the view token). (5) `SaveCommit`. No prune
follows: the cache of a fresh clone holds only what its rows keep. What it
holds is a batch (plans, download sets, direct targets) and the open
directories, not the tree: the clone's peak heap is ~130 MiB at 50,000 and
at 200,000 files (it was 320 MiB and 1,140 MiB; table below); `TestRepo_CloneStreamed_HeapDoesNotGrowWithTheManifest`
fails when a 500,000-chunk clone needs more than 24 MiB. Order and crash
behaviour are the tree clone's: config, working files, then rows + record,
then the commit; an interrupted or failed clone leaves config, no rows, no
record and no commit, so `nipa update` runs the full sync (which accepts the
already written files, their hash being the target's). The one difference:
the files of the batches done before a failure are in place, where the tree
clone wrote nothing before its whole download succeeded. A chunk shared by
raw files of two batches is downloaded once per batch (the object cache only
keeps text and pinned content); within a batch it is downloaded once.

Adopt (`nipa init <url> [dir]`, `cli/init.go` → `usecase.Repo.Adopt` in
`usecase/adopt.go`): makes an existing, non-empty folder a working copy
without overwriting or deleting any local file. No server, proto or schema
change; the result is indistinguishable from a clone whose working files were
then edited. `checkAdoptTarget` refuses a missing target, a non-folder, or a
folder with `.nipa` already (`Lstat`, so a linked `.nipa` too; nothing is
asked of the server). Then login and `resolveBranchHead` (shared with
`Clone`), and the same two transports as clone: streamed (`adoptStreamed`:
`Init` + shared lock, manifest into a `manifestSpool`, `finish`) or tree
(`adoptTree`: `fetchManifest` + `validateSyncTree`, surveyed before `.nipa`
is even created). The URL may not carry a sub-path (the CLI refuses it; no
sparse adoption), so the saved config and synced-tree record have no sparse
set. Merge rules, decided by a full survey (`adoption.surveyDir` /
`surveyFile`, `Lstat` of every remote path after `checkWorkingPath`) before
any write: a remote folder where the folder has anything but a real folder
(file or link), or a remote file where it has a folder, is a clash; all
clashes are refused together with up to `stagedClashLimit` (20) paths listed
(`refuseClashes`, user error, "Nothing was written"), because a batch could
otherwise write before a later batch's clash is seen. A remote file present
locally (any non-folder entry, links included) is skipped: never written and
never fingerprinted. A remote file absent locally goes through the normal
`syncPlan` (empty base, not tracked; the guards, direct/cached writes and
`stat_cache` rows of a clone), batch by batch from the spool
(`adoption.writeSpooled`, one `runProgress` run whose totals are the absent
files' only) or in one plan for a tree (`writeFiles`). Local-only files are
untracked naturally. Then `SaveSyncedTreeRows` / `saveSyncedTree` and
`SaveCommit(head)`; an empty project (no head) saves no rows and no commit,
exactly as a clone of it, so every local file is untracked and `add` + `push`
make the first commit. The fingerprint detail: the fresh `.nipa` has an empty
`stat_cache` and the plan records fingerprints only for the files it wrote,
so every skipped file has none; `Status` (`loadStatusIndex` attaches only
cached rows, `statusFile.fresh` is false without one) hashes it once against
the tracked hash and mode: identical content is clean, different content (or
executable bit) is modified, and the fingerprint status then saves carries the
local hash, so a different file stays modified without rehashing. A later
`syncWorkingCopyOpts` to the same commit skips those files too (same tracked
hash, file exists), so `nipa update` never replaces them either. Rollback: on
any error after `.nipa` may exist (`adoption.touched`), the repository is
closed, `.nipa` removed, the files the plans wrote (`adoption.written`, all
absent before) removed, and the folders created for them (`adoption.created`,
found missing at plan time) removed deepest first while empty; the target
itself and any pre-existing file or folder are never removed. The CLI prints
a hint to add `.git/` to `.nipaignore` when the target has a `.git` folder
the ignore rules do not exclude (nothing ignores it by default).

Every server-supplied directory and file name is a single path segment
(`domain.ValidateLocalPathSegment`: no empty/`.`/`..`, `/`, `\`, NUL, and no
`.nipa` in any case, trailing-dot/space or `NIPA~1` spelling; on Windows also no
`:`, trailing dot/space or device names like `CON`/`aux.c`, which stay valid on
other OSes because real repos such as the Linux kernel track `aux.c`). The
grpc manifest assembler and `GetMergeBase` reject a bad name, `syncWorkingCopy`
re-checks the whole tree (`validateSyncTree`) before writing anything, and
`materializeFile`/`createSizedTemp` refuse any unsafe path
(`checkWorkingPath`), so merge/revert/shelve/restore writes are covered too;
the root's own name is only a label.

Working-copy write guard (`usecase/write_guard.go`): names alone do not stop a
write through a folder on disk that is a symlink or junction (`assets ->
~/.ssh`, or `-> .nipa`). Every write or delete of a tracked path goes through
`checkWriteInsideRoot` / `checkRemoveInsideRoot` (`checkWorkingPath` plus a
`dirGuard.check`): `materializeFile`, `createSizedTemp` (direct plan),
`guardedRemoveCached` (`removeLeftFiles`, three-way deletions),
`removeWorkingFile` (shelve), `Conflicts.Resolve` (write and delete) and
`RevisionRestore`. The rule: every folder below the root on the way to the path
must not be a symlink (`ModeSymlink`) or a junction/name-surrogate reparse
point (Go reports those as `ModeIrregular` without `ModeDir`; a folder with
`ModeDir|ModeIrregular`, e.g. a OneDrive placeholder, is a real folder),
wherever it points, even inside the clone; Nipa never tracks or materializes
symlinks (`nipa import git --symlinks file` stores the target as content), so
nothing legitimate is lost. The root itself is never Lstat'ed, so a clone
reached through a symlink works. The final component may be a link: writes
rename over it (`replaceFile`; the Windows read-only path only chmods a
regular file, `isReadOnlyFile` uses `Lstat`) and deletes unlink it, never its
target. Refusals are 400 user errors `refusing to write|remove %q: %q is a
symbolic link` and are not bypassed by `--force`. Cost: a `dirGuard` caches
each verified folder (and folders found missing, which the operation creates,
so nothing below them is Lstat'ed), so a guard costs at most one `Lstat` per
distinct folder; `beginWorkingWrite` (every sync and restore) and
`applyThreeWay` open a `guardWrites(root)` scope that shares one guard across
the planning check and every write-time check of that operation (scopes nest,
keyed by the cleaned root, dropped when the last closes, so a later operation
never trusts an earlier one's folders); outside a scope `guardFor` returns a
fresh guard. Planning checks run before anything is read, downloaded or
written: `syncWorkingCopyOpts` checks every file it rewrites and every
removal (`checkSyncTargets`, before `localChangeConflicts`), `restoreFiles`
the changed files (`checkRestoreTargets`, before `restoreDirect`), and
`applyThreeWay` (write mode) its writes and deletions before
`MissingChunks`. The guard is the early, readable refusal; the writes
themselves go through a `workTree` (`usecase/work_tree.go`): one `os.Root`
opened lazily on the clone root (created first when missing; the root path
itself may be a link) and owned by the `guardWrites` scope, so an operation
opens it once and closes it when the scope and the last holder (a
`directPlan` until `cleanup`) release it; outside a scope `acquireWorkTree`
returns a private one for the call. A file's steps resolve its folder once:
`workTree.dir` opens it as a sub-root through the root (`Root.OpenRoot`,
`MkdirAll` only when missing) and the temp create, read-only probe, chmod
and rename then name only the file, then the sub-root is closed (one extra
handle per file in flight; resolving through the root on every step instead
cost ~2x path-based syscalls, a per-file sub-root measured ~+8 us per file, ~20%
on a 5000 x 4 KiB local materialize on tmp, and no extra cost per chunk).
Through it run `materializeFile`, `createSizedTemp` and the `directPlan`
(temp handles reopened by `tempHandles.openFile`, chmod in `complete`, rename
in `finish`, removal in `cleanup`, the latter three resolving through the
root), `guardedRemoveCached` (Lstat, hash read, removal; a tracked file
replaced by a link out of the clone is kept, like a local change),
`removeWorkingFile` (file and emptied parents), `Conflicts.Resolve`/`write`
(temp, chmod on the handle, rename, delete) and `sweepMaterializeTemps`
(walks `Root.FS`). `os.Root` has no CreateTemp, so `createTempIn` opens
`prefix+<random uint32>` with `O_CREATE|O_EXCL` (0600, the name shape
`isMaterializeTemp` expects).
`replaceIn` takes a `replaceFS` (`*os.Root`, or `pathFS` for
`SaveProvenance`'s path-based `replaceFile`); the Windows read-only dance
(chmod dst, rename, chmod back) runs through it too. A folder swapped for a
link after the guard verified it makes the runtime refuse the step
(`path escapes from parent`, unexported, matched by message in
`isRootEscape`); `refuseEscape` turns it into a 400 `refusing to write|remove
%q: a folder on the way to it is a link that leads out of the working copy`.
Limits: `os.Root` still follows a swapped-in link that stays inside the
root (e.g. `-> .nipa`), only the up-front guard refuses those, so a race can
redirect a write within the clone but never out of it; an open root or
sub-root keeps referring to its folder if that folder is *moved* (renamed)
elsewhere mid-write, which `os.Root` does not prevent; on Unix `Root.Chmod`
may act on a leaf swapped for a symlink (used only on our own temp in
`directPlan.complete`). Reads of working files (`salvage`, status hashing,
`statEntryFor`) stay path-based. Root-level `.nipaignore`
(`ignore.AppendRules`) and `.nipaprovenance.yml` (`SaveProvenance`) are
written temp+rename, replacing a link rather than writing its target. A
linked `.nipa` (or `.nipa/objects|writes|shelves`) is refused when the local
repo opens (`docs/internals/localrepo.md`). A repo that already tracks such a path
fails to sync with a 400 "refusing to sync unsafe path" error. `isNipaPath`
(stage/push/restore/shelve exclusion) uses the same case-insensitive
`domain.IsMetadataSegment`. Clone,
update and switch record the branch head commit id locally so `HEAD`/`@` (and
branch creation via `nipa branch -c`, which forks from the pinned commit)
resolve offline.

Detached heads: `Config.Head` is `{kind, name}` with `HeadKindTag` (name = tag)
or `HeadKindCommit` (name = base36 commit id, `nipa switch --commit`);
`HeadRef.Describe()` (`tag "v1"` / `commit abc`) is the only wording source for
the status line and the push/merge/revert refusals, the CLI shelf label uses
the kind, and MCP `headOutput.tag` / the daemon `Shelf.tag` are set for tag
heads only (`headOutput.detached` carries the kind). `SwitchTag` and
`SwitchCommit` share `switchDetached` (`usecase/switch_detached.go`).
`resolveCommit` takes a base36 id as is; a hex hash is the checked-out
commit's (`LoadCommit`) or found by `WalkCommits` over the last
`commitHashSearchLimit` (1,000) commits of `cfg.Branch` (an optional client
capability; the server has no hash lookup RPC). `SyncTarget.Commit` lets
`TargetTree` preview a commit switch.

Externals sync and commands (`usecase/externals*.go`, docs/EXTERNALS.md
4.4-4.7): `usecase.Externals` is built with a fresh-local-repo factory
(`ExternalsLocalRepo`, a `*localrepo.LocalRepo` in production) and an
`ExternalsConnector` (`newExternals`/`externalsConnector` in
`cmd/nipa/externals.go`, shared by the CLI, `nipa serve` and `nipa mcp`:
a new grpc client + session + `Auth` per origin; the CLI's auth prompts, the
daemon's and MCP's never do). Every nested operation runs the ordinary usecases on the
nested folder with its own local repository (`hostOps`, `externals_ops.go`:
`Repo.CloneRooted` / `Repo.CloneDetached`, `Update.SwitchCommit` /
`SwitchTag` / `Switch` / `RunResult` / `SetSparse`), one connection and one
`MakeSureLoggedIn` per origin for the run (a failed dial or login is cached
and fails that server's externals only). `externalOps` is the seam the tests
stub (`Externals.newOps`). `Repo.CloneDetached` clones straight at a commit
(one manifest fetch, `Config.Head` commit or tag, `Config.Branch` = `branch=`
or the default branch); a hex pin clones `branch=` (the hash is searched in it) while that branch has a
commit, else the default branch (`hexPinBranch`: gone with a 404, empty, or
not given), and then `SwitchCommit`s.
`Sync` (`externalsRun.level`) opens the parent under its shared lock, reads
the working `.nipaexternals` (`readExternalsFile`: a tracked file whose hash
differs warns, a tracked file missing from disk stops the level without
removing anything, a parse error is one failed result named
`.nipaexternals`), loads `externals_state` (localrepo meta), syncs each entry
(`entry`/`apply`/`cloneEntry`), then the entries that left the file
(`removed`, deleted only when `nestedDirty` finds nothing: status of the copy
and of every working copy below it, incl. missing tracked files
(`statusDirty`), shelves, pending merge/revert/shelf; the
state forgets the entry only once it is deleted or knowingly kept, so a failed
removal is retried by the next sync), and saves the state. Every deletion of a nested copy (`removed`, the URL/root
replace in `entry`, `externals remove`) goes through `deleteNestedCopy`:
`guardNestedTarget` applies the working-copy write guard (`dirGuard.check`, no
folder between the parent root and the mount point may be a symlink or
junction; refused with `refusing to remove|sync %q: %q is a symbolic link`,
also before a sync enters the entry), and the delete runs through an
`os.Root` on the parent; a mount point that is itself a link is only
unlinked, and `nestedRemovable` skips `nestedDirty` for it, so nothing the
link points at is inspected or deleted. A sync refuses such a linked mount
point (outside or inside the copy, dangling or not) right after the guard,
before `inspectNested` opens anything through it: it never clones, switches,
updates, replaces (even on a URL/root change) or recurses there, and
`prepareAdd` refuses it before the line is written; only a removal unlinks
it. Declared paths are matched ignoring case (`boundary.Set.folded`, keyed
by `domain.FoldPath`), like the server's push check. A copy reported moved keeps the previous state's sparse
set, so a `sparse=` change made meanwhile is applied once it is back. Per entry: outside the parent's sparse set → skipped;
tracked by the parent at/under the path (`SnapshotFile`/`TracksUnder`) →
failed; depth > 8 or the target key (`host/org/project/path`) already on the
chain → failed; no `.nipa/config` → clone (optional ones only in mode `all`,
and their state is dropped); a copy of another project/root → replaced when
the state shows the file changed URL/root and the copy is clean, refused
otherwise; pin unchanged and the copy elsewhere (`movedFrom`) → `moved`, left
alone; `sparse=` changed (vs state, or adopting a copy) → `SetSparse` then the
switch/update; pinned → `SwitchCommit` unless already at the pin; floating →
`Switch` when off the branch, else `RunResult` (1 RPC when up to date);
tag-only → `SwitchTag` when the tag changed or moved (1 `GetTagByName`).
A pinned entry with `tag=` warns on tag drift only when applied. Failures are
`ExternalResult`s with `Err`, recorded in the state (`Error`, `NoAccess` for
401/403/404, keeping the last applied pin) and returned together as
`*ExternalsSyncError` after the whole run; the CLI prints it on stderr and
returns `errExternalsFailed` (wraps `ErrExitCode`, so `main` exits 1
silently). Recursion syncs each synced external's own file with its own state
(re-rooted externals have none). `List` reads only configs, commits and the
state (`describe`; a sparse-only change vs the state is `out of date`, a
linked mount point an error), `Status` adds `WorkingCopy.Status` per copy. Edits
(`Add`/`Remove`/`Pin`/`Bump`, `externals_edit.go`) refuse a detached or
re-rooted parent, rewrite lines through `externals.File`, write the file
atomically and stage it with `WorkingCopy.Add`; `Add` then runs `Sync` for
that path in mode `all`; `Pin` records the new pin as applied in the state so
the next sync does not call the copy moved (it guards the mount like sync,
refusing a linked one, and refuses a copy of another project or `root=`; it
keeps the sparse set last applied, since it applies no `sparse=` change).
`Remove` checks and deletes the nested copy (`removeNested`) before it
rewrites the file and state, so a refused or failed deletion keeps the entry
declared. `UnpinnedExternals` feeds the
`nipa tag -c` warning, `checkStagedExternals` (push) parses a staged root
`.nipaexternals` before any upload. CLI: `cli/externals.go`
(`syncExternalsAfter` after clone/update/switch, `--externals` /
`--no-externals`), `nipa status` lists non-ok states (`statusExternals`;
`outside sparse` counts as ok) and `output.Status.Externals`
(`output.External`, whose own `ExternalStatus` keeps the type acyclic for the
MCP schema generator). The daemon runs the same usecase (`ListExternals`,
`SyncExternals`, the edit RPCs and the externals step of its
`Update`/`Switch`/`Clone`, see `daemon.md`); MCP only lists (`nipa_externals`)
and its `nipa_update`/`nipa_switch` do not sync externals.

Parent boundary (`internal/client/boundary`, docs/EXTERNALS.md 4.2): a folder
below the root is opaque when declared in the root `.nipaexternals` (parsed
by the pure `internal/externals`; a parse failure only becomes
`Set.Warning()`, surfaced as `Status.Warnings`: a `warning:` line on
stderr, `warnings` in `nipa status --json` (`output.Status`) and the MCP
`nipa_status` tool, and `StatusResponse.warnings` over the daemon; the
declared paths are then ignored) or when it holds
`.nipa/config`. `Set.WalkDir` is `filepath.WalkDir` that reads a folder's
entries before calling back for it and leaves boundaries out entirely; it
finds nested copies in those entries (one Lstat only when a `.nipa` entry is
there), so it costs nothing extra: 10k folders walk in ~66 ms either way,
while a `filepath.WalkDir` + `Lstat(<dir>/.nipa/config)` per folder took
~98 ms (`BenchmarkWalk10kFolders`). `statusWalk`, `walkWorkingFiles` and the
`add` directory walk use it, `sweepMaterializeTemps` (an `os.Root` walk) uses
`Set.SkipDir` (the Lstat). `Set.Check` / `InsideError` give the refusal for
`add`/`restore`/`lock` targets (`checkTargetsOutsideBoundaries`), `remove`
(unless the path is already staged, so a stale staged path can still be
unstaged) and the push scan (`classifyStaged`, staged paths inside a boundary).
Tracked paths from before a boundary existed are the exception: a folder
`add` (`expandAddTargets`) checks each tracked path below the target with a
memoized `Covering` and returns those inside a boundary as `inside`; they are
staged as deletions without a stat (`withoutUnchanged` keeps them,
`recordProvenance` drops their records, `checkAddedNames` counts them gone),
`Status` lists them staged as `Deleted`, and `classifyStaged` turns a staged
*tracked* path inside a boundary into a removal (an untracked one is still
refused). An *untracked* staged path inside a boundary (staged before the
boundary existed) is not stat'ed either: `Status` keeps it in
`Staged`/`Added` from its row and adds one `Status.Warnings` line (count, the
first three paths, `nipa remove` hint; `stagedInsideWarning`) because push
refuses it until it is unstaged. So `nipa add .` + push is how the parent stops tracking them.
No write path touches a tracked path inside a boundary (`boundaryFilter`
in `usecase/boundary.go`: `boundary.Load(root).Memoize()` loaded on first
use, so one Lstat per folder on the asked paths' way and none below a
boundary): `Restore` drops them from the expanded folder targets
(`outsideBoundaries`, before the staged check, so the staged deletions do
not block it) and `restoreSnapshot` (shelve clear/abort) does too;
`syncPlan.run` calls `dropBoundaries` first (the one chokepoint of the full
and delta syncs, clone and `init` batches, merge/revert fast paths and
aborts), which removes their writes, removals and local-change candidates
and rebuilds `want`/`cached`, and `syncWorkingCopyOpts`/`syncDeltaWorkingCopy`
ask `insideBoundary` before the `fileExists` stat of an unchanged file.
A sync's boundary is the *target* tree's (`sync_boundary.go`): every
`newSyncPlan` gets the set from `syncBoundaries`, built once per sync before
anything is planned and shared by every clone/`init` batch, with the declared
paths from the target's root `.nipaexternals` (`boundary.FromFile`; nested
copies still found on disk, memoized). No file in the target declares
nothing; a file tracked with the same hash/mode and present on disk is read
there (`externalsOnDisk`, `boundary.Load`); otherwise `fetchFileContent`
reads its chunks from the object cache or downloads them through
`downloadChunksStream` (hash-verified, then stored in the cache so the plan
does not fetch them again) and decodes them with `chunker.DecodeAppend`; over
1 MiB declares nothing. Sources of the target file: `rootExternalsInTree`
(full sync, tree clone, `adoptTree`), `manifestSpool.externals` (captured in
`File` for the streamed clone and `adoptStreamed`), `deltaBoundaries` (the
delta's written row, none when removed, else the disk file, or the stored
row when a forced delta restores a missing one). A delta that stops
declaring a path (`releasedDeclarations`: disk-declared minus target) also
plans the missing tracked files below it (`restoreReleased`, a
`SnapshotFilesUnder` range scan), which the delta does not name but a full
sync writes; a nested copy there still keeps them out. `nipa init` keeps a
`.nipaexternals` already in the folder as the boundary; else the remote
one declares paths the survey and `adoption.plan` skip without refusing
(`adoption.target`, `DeclaredCovering`). `applyThreeWay` still uses the
disk file (ours).
Skipped writes save no stat entry; the stored tree still takes the commit's
rows, so status lists them missing (the walk never enters a boundary)
until `add` stages their deletion, and a removed row just leaves the tree
(the localrepo drops its stat row). `applyThreeWay` (merge, revert, shelf
apply) drops the decisions on such paths (`withoutBoundaryEntries`: ours is
kept, no conflict, nothing staged) and stages a clean deletion there
without removing the file. A clean three-way merge whose result equals the
current branch's tree (both sides made the same change) reports up to date
without saving merge state or pushing an empty merge commit. `Shelve.Create` leaves them out of the
candidates (a shelf holding one could never apply: status keeps listing it
missing), and `RevisionRestore.Run` and `Conflicts.Resolve` refuse a path
inside a boundary (`checkTargetsOutsideBoundaries`, after the link check).
`nipa unlock` is not refused (a stale parent lock must stay releasable). The
`nipa init` survey (`adoption.insideBoundary`, memoized `Covering`) refuses a
remote tree with paths inside a nested working copy of the folder.

Issue keys: `usecase.Issue` (`issue.go`, `Resolve`/`Search` over the
`ResolveIssues`/`SearchIssues` RPCs) backs `nipa branch --issue KEY [-c name]`
(also `-c --issue KEY`, which pflag reads as `-c "--issue"` plus an argument).
`BranchFor` validates the key client-side (`issuetracker.ParseAnyKey`), names
the branch with `issuetracker.BranchName` (a `-c` name not led by the key is
prefixed with it; no name gives `KEY-<slug of the title>`, max 48 slug bytes,
or `KEY` when the title is unknown), refuses an unknown issue (`not_found`)
or a key outside the project's keys (empty answer), and only skips the check
on 404/409/503 (no tracker, integration off; an `Unimplemented` older server
maps to 404) or an `unavailable` tracker. `CommitLogEntry.IssueKeys`
(`domain.IssueKeyRef`) and `MergeRequest.IssueKeys` come from the gRPC
`issue_keys` fields; `nipa log` prints an `Issues:` line in the full format,
` [KEY, ...]` after the subject with `--oneline` and `issue_keys` in `--json`, `nipa mr view` an `issues:` block.

Up-to-date early exit: `Update.RunResult` (`Run` is the same call without the
`UpdateResult`) resolves the branch head (`GetBranchByName`) and returns
`UpdateResult{UpToDate: true}` right there, with no manifest fetch, no
`syncWorkingCopy` (snapshot load + per-file stat), no tree/commit save and no
`pruneAfterSuccess`, when all of these hold: the update is not forced; the
head id is non-empty and equals `LoadCommit().CommitID`; and the synced-tree
record (`LoadSyncedTree`, `docs/internals/localrepo.md`) names that same commit
and a sparse set equal to `cfg.Sparse` (`sameSparseSet`: order, duplicates and
empty entries ignored). Detached (`runDetached`) the target is the checked-out
commit itself, so the test is only "not forced + record matches the local
commit and sparse set"; connect and the login check still run first, as on
every update. No record (older clone, tree saved by merge/revert) always means
the full path. The record is written with the manifest's view token
(`saveSyncedTree` -> `SaveSyncedTreeView(tree, commitID, sparse, view)`) in
every flow that saves a manifest fetched with `cfg.Sparse`: clone, `Run`,
`runDetached`, `Switch`, `SwitchTag` and the post-push save (commit = the
pushed commit; `localrepo.ApplyPush` writes the same record when the push is
applied locally, with the view token of the push response when that response
vouches for the applied tree being the pusher's view, see "Post-push tree
save" below, and `localrepo.ApplyTreeDelta` writes it with the token of the
delta answer, see below) and a fast-forward merge (`Merge.fastForward` asks
for the new head by commit id and records it with its token, sparse set
empty because the merge fetches unscoped). The rest of merge and revert keep
plain `SaveTree`, which drops the record, because their trees are fetched
unscoped by branch name or built locally. The commit
id is part of the record (not just the sparse set) because the local commit
can move without the stored tree: push saves its commit before it saves
the tree, and `Switch`/`SwitchTag` save the tree before config and commit, so
an interrupted run leaves commit and record disagreeing and the next update
syncs fully. Consequence, by design: the early exit does not restore a tracked
file deleted from disk; `--force` (or `nipa restore`) does. The CLI prints
`Already up to date.`; `sparse-checkout`, the MCP `update` tool and the
daemon call `Run` and stay silent. MCP passes its `force` input through
(`WithForce(in.Force)`), so an unforced MCP update can exit early too; only
the daemon is always forced (never early). A sync that will write or remove
anything drops the record first (`ClearSyncedTree`, via the optional
`syncedTreeClearer` in `syncWorkingCopyOpts`, after the local-changes guard
and before the first write), so a sync that fails or is killed part way,
forced or not, leaves no record and the next update syncs fully instead of
exiting early on a half-written working copy.

Delta sync (`Update.syncTo`, `usecase/sync_delta.go`, span `sync.tree`):
`Run`, `runDetached`, `Switch` and `SwitchTag` all move the clone through
`syncTo(goal)`, which costs work in proportion to the change when it can.
- *Request*. The target commit is known before the manifest is asked for
  (branch head from `GetBranchByName`, the tag's commit, the checked-out
  commit), and the manifest is requested by commit id through the optional
  `deltaManifestClient` (`GetTreeManifestDelta`; only a branch without
  commits is asked by branch name). When the synced-tree record names a
  commit, was fetched with a sparse set equal to `cfg.Sparse` and carries a
  view token (`deltaBase`), the request names it as the base: commit id, the
  stored view token and the stored root hash (`SnapshotTreeHash`, which lets
  the server vouch for the root hash of the result). Otherwise no base is
  sent and the full manifest comes back with its token; the span says why
  (`nipa.sync.tree_sync` = `full`, `nipa.sync.tree_sync_reason` = `record`
  no record, `sparse` the sparse set changed, `view` no token stored, `empty`
  no target commit, `client`/`repo` a transport or repository without the
  delta calls, which is what the test stubs and older servers' answers look
  like). A base equal to the target is fine: the delta is an unchanged root.
- *Declined*. A full manifest in answer to a request that named a base
  (unknown base commit, the view token is no longer the caller's view) is
  used as it is through the full path below (`declined`); no second request.
- *Delta*. `syncDelta`: (1) `PlanTreeDelta` works out, from the stored rows
  of the changed directories only, the files the delta writes and removes
  (`docs/internals/localrepo.md`); (2) `syncDeltaWorkingCopy` builds a
  `syncPlan` from just those and runs it; (3) `ApplyTreeDelta(in, planned)`
  writes the rows, `tree_hash` and the record in one transaction. The order
  is the full sync's: working copy first, rows after, with the record dropped
  in between, so a refused or interrupted sync leaves the stored tree at the
  base and no record. Span attribute `nipa.sync.tree_sync` = `delta`.
- *Silent fallback*. A delta that leads to another commit than the one asked
  for (`commit`), one that lists a name this machine cannot store (`names`), a
  plan or apply that reports the stored tree is not the
  base (`base`: `ErrTreeDeltaBase`, e.g. an unchanged file the tree does not
  hold), a root hash that does not match (`mismatch`), or any other plan or
  apply failure (`error`) makes `syncTo` fetch the full manifest (no base)
  and run the full path; `slog.Debug` carries the hashes, the user sees
  nothing. When the apply fails after the working copy was synced, the full
  sync finds the files in place. Errors that are not fallbacks, exactly as in
  the full sync: a failed request, local changes in the way, an unsafe path,
  download and write failures.
- *What the working copy sync looks at* (`syncDeltaWorkingCopy`). The same
  `syncPlan.run` as the full sync (`syncWorkingCopyOpts` builds its plan from
  the whole manifest and snapshot, the delta from `TreeDeltaChanges`), so the
  guards and mechanics are shared: `checkWorkingPath` on every written path,
  `checkSyncTargets` (no write or removal below a link), the local-changes
  guard on the files it replaces or creates (`localChangeConflicts`, which
  now reads only those fingerprints with `statEntriesFor`), `ClearSyncedTree`
  before the first write, pins and direct writes, downloads, `stat_cache`
  rows of the written files, `removeLeftFiles` (a locally changed file the
  target removes is kept on disk). It does not load the snapshot or the stat
  cache, and does not stat untouched files: like the up-to-date exit, an
  unforced delta sync does not restore a tracked file deleted from disk, and
  a local edit of a file the delta does not touch is never in the way.
  Sparse checkouts need nothing special: base and target are fetched with
  the same sparse set (the view token and `deltaBase` both check it), and
  ignore rules never applied to sync (tracking wins).
- *Chunk scope*. The download of a delta sync names the written files as its
  scope paths (`narrowChunkScope`, up to 256 files, else the checkout's own
  scope): the server's `VisibleChunks` walk then covers only the directories
  leading to them instead of the whole commit tree.
- *Forced* (`WithForce(true)`: `--force`, MCP `force`, always the daemon).
  The delta is still used for the manifest and the rows. The local-changes
  guard is off as before, and `syncOptions.restoreMissing` keeps the forced
  sync's promise that every tracked file exists afterwards: it loads the
  snapshot once, stats every untouched tracked file and writes the missing
  ones back from the snapshot rows (`materializedFromSnapshot`, through the
  object cache). So a forced update still reads all file rows and stats all
  files, but no longer transfers and decodes the manifest, diffs every row
  (`syncRows`) or sweeps the object cache; it never exits early. That is
  what the daemon gains: its updates stay O(files) on the client for the
  stat pass and the snapshot read only.
- *Prune*. A delta sync returns a `pushCacheEffect` (the chunks of the rows
  it replaced or removed and of the files it wrote), and `Run`/`Switch`/
  `SwitchTag` prune through `pruneAfterPush`: only those objects are checked
  (`pruneChunks`, one `FilesWithAnyChunk` lookup in the local chunk index
  for any number of them), with the full sweep after every full sync.
  Before the targeted prune a switch 20 files apart swept the whole cache,
  most of its client cost (~430 of ~510 ms at 100,000 files); the index
  lookup costs well under a millisecond for a few dozen chunks whatever the
  size of the clone (it replaced a ~30 ms scan of the `files` table).
- *Left on full manifests*: clone (no base exists; it now asks through
  `fetchManifest` to get the token), the post-push refetch
  (`saveLandedTree` fallback; same, by the pushed commit's id),
  `Update.TargetTree`/`SyncPlan` (a read-only preview that needs the whole
  target tree to list overwritten paths), merge and revert (they fetch
  unscoped head trees of two branches to build a three-way result and save
  with plain `SaveTree`, so there is no recorded base), and
  `restore`/`RestoreRevision` (path-scoped manifests of an arbitrary
  commit, not a move of the clone).
- *Where the token comes from*. A fetched manifest (clone, full sync, the
  post-push refetch, a fast-forward) or a delta answer carries it; a push
  applied locally takes it from the push response (`PushResult.View`,
  `localrepo.ApplyPush`). So a clone of an empty project (or branch), which
  never fetched a manifest, has a token after its first push and moves by
  delta from its first update or switch on
  (`TestEndToEnd_EmptyClonePushKeepsDeltaBase`; at 100,000 files the first
  switch went from a full sync to a delta, numbers in
  `TestEndToEnd_SmallUpdateScale`'s "first switch after an empty-clone push").
- *Known limits* (each costs one full manifest on the next update or switch,
  which then stores a token again): a push of a path the pusher cannot read
  (the applied tree holds a file the view hides, so no token is recorded); a
  path-restricted pusher whose base record has no token or another view's
  token (the push cannot vouch for rows it did not see fetched under the
  current rules); a changed sparse set (`sparse`: deltas need base and target
  in one view); the trees merge and revert save with plain `SaveTree`
  (conflicted merge/revert, `--no-commit`, merge/revert `--abort`, revert
  `--skip`), until the push that completes them refetches the manifest
  (`base`), which stores the token.

File/folder swaps (`usecase/sync_swap.go`): a path that is a file in one
commit and a folder in the other is freed by `syncPlan.run` for the full and
the delta sync alike (`TestSync_FileFolderSwaps`, and swaps are generated in
`TestEndToEnd_DeltaUpdateProperty`). Before, writes ran before removals, so
a written file's temp/`MkdirAll` hit the old file ("not a directory") or its
rename hit the old folder ("file exists"). `planSwaps` runs after
`checkSyncTargets` and before `localChangeConflicts`, forced or not: one
`Lstat` per written file and per distinct folder above one finds a file
where a folder is needed (from the top; it must be a removal of this sync)
and a folder where a file is written (walked without following links: its
files must be removals of this sync). Those tracked files must hold no local
change (`trackedFileChanged`: stat fingerprint, else hash, the rule
`guardedRemoveCached` keeps files by); anything else (an untracked or ignored
file, an edited tracked file, a link) refuses the sync with a 400 listing up
to 20 paths, before anything is written, **also with `--force`**: a forced
sync overwrites edits at paths it writes but never deletes a changed file the
target drops, and a swap cannot keep it. Empty folders hold nothing and go.
Execution keeps the "nothing until the download is done" rule as far as the
layout allows: `removeBlocking` deletes the files where folders are needed
right after `ClearSyncedTree` and before the direct plan creates temp files
in those folders (so before the download); `clearFolders` deletes the
folders a file replaces (tracked files, then folders deepest first, a
read-only folder made writable first) after the download, right before
`materializeAll`/`directPlan.finish`; `swapPlan.left` drops what they took
from the final removals. An interrupted or failed sync leaves the stored tree
at the base with no record, so the next update is a full sync, which treats a
removed path as gone: `guardedRemoveCached` answers "gone" for a path below a
file (`isNotDir`, which also matches `os.Root`'s errno-less "not a
directory") and keeps a folder that stands where a tracked file was.
`removeLeftFiles` then prunes the folders its removals emptied
(`pruneEmptiedFolders`, deepest first, never the root, never a link), so the
working copy has the folders a fresh clone has. `applyThreeWay` (merge,
revert, shelve apply) plans and frees swaps the same way after its download
and before its writes (a removal taken counts as deleted and staged);
`Restore` (and shelve's put-back) refuses content in the way and removes an
empty folder; `RevisionRestore` refuses a file where a folder is needed;
shelve create removes new files before restoring tracked ones. On the
staging side a tracked file that is now a folder, or below a path that is a
file now, reads as missing (`statTracked`/`isMissing` in status, add and
`classifyStaged`), so a local swap stages and pushes.

Half a swap (the path is staged, what it displaced is not) would leave a name
as a file and as a folder; the server refuses that tree (`buildNewTree`, see
`server.md`). The client avoids and catches it:
- `nipa add` (`stageDisplaced` in `expandAddTargets`) stages what an existing
  target displaces, the way a missing target stages what was tracked there
  (`stageTrackedTarget`): a file target that is not tracked as a file stages
  every tracked file below it (`add a/x` after the folder `a/x` became a file
  stages the deletions of `a/x/*`), and any target stages the tracked files
  that are folders on the way to it, itself included when it is a folder
  (`add a/b/c` or `add a/b` after the file `a/b` became a folder stages the
  deletion of `a/b`). Those paths cannot exist in the working copy any more,
  so staging them is what the working copy says, and what `add .` already
  did. Cost: the target's row and its parent folders' rows in one batched
  read, plus one index seek below an untracked file target (its tracked
  files are listed only when there are any).
- `nipa push` and its plan (`Push.checkStagedTree` -> `stagedTreeClashes`,
  `push_clash.go`) run right after `classifyStaged`, before a chunk is read
  or uploaded, and refuse with a 400 naming each path, up to 20 of the tracked
  files left below it, and the `nipa add <path>` that fixes it. It covers a
  staged list built some other way (`nipa remove` of the deletions, the daemon
  staging single paths). Cost: the rows of the staged files' parent folders in
  one batched read (the staged rows come from `stagedBase`), one index seek
  below each written file that is not tracked yet, and nothing at all in a
  repository that tracks nothing; the staged list and the stored tree are
  untouched by a refusal.
- `localrepo.ApplyPush` (`planPushApply.rebuild`) refuses the same tree with
  `clientDomain.PushApplyClashError` and writes nothing, so the local mirror
  of `buildNewTree` cannot store what the server would not.
- A sync whose writes hold a path as a file and as a folder (a commit stored
  before the server check) stops in `checkWriteLayout` (`checkSyncTargets`)
  before anything is written, naming the paths, instead of failing halfway on
  a rename with "file exists". An update of an existing clone onto such a
  commit is refused by `planSwaps`; `markKeptTracked` then labels the tracked
  files the target keeps and says the commit is damaged rather than telling
  the user to move them. That label applies only where the writes come from
  the synced commit (update/sync and restore of the synced snapshot, through
  `planSwaps`). `RevisionRestore` writes a path from an older commit, and the
  three-way writes (merge, revert, shelve apply; `applyThreeWay`) write a
  merge result in which two sound commits can clash (ours adds the file `a`,
  theirs `a/b`); both use `planSwapsWith(..., false)`, so a tracked file in
  the way is reported as a plain "untracked or kept file where a folder is
  needed".

Names that differ only by letter case or Unicode composition
(`domain.NameFoldKey`, the server's rule in `server.md`) are refused before
anything is uploaded by `nipa add` (`WorkingCopy.checkAddedNames`, over the
staged list plus this add's paths, before `StageAddMany`) and by `nipa push`
and its plan (`Push.checkStagedNames`, called from `checkStagedTree`; revert
and client merges push through it too), both in `push_case.go`, with a 400
"cannot add|push: <domain.NameCollisionMessage>" listing each group. Like the
server, only a group a new (untracked) name is in counts, and a tracked entry
in it is dropped when the push deletes it (a staged path missing on disk or
turned into a folder; a tracked folder only when every tracked file below it
goes), so a case-only rename staged as a whole passes and a stored collision
does not block other changes. Cost: the new paths are grouped by directory in
memory; each tracked directory that receives a new name is listed one level
deep (`LocalRepo.ListDir`, two indexed queries; the whole-snapshot repository
builds a one-level index from memory once), the files below a colliding
tracked folder are read only for that folder, and a repository that tracks
nothing is not read. The same pass refuses new names Windows cannot store
(`domain.UnportableReason`, `unportableNameError`), on every OS.

Line ending warnings (`usecase/endings.go`, `EndingReport`): push sees the
endings as the content passes to the chunker (`endingReader`), keeps one byte
per file (`endingWatch`) and calls the sink's optional `EndingProgress` after
the upload; only `Push.Run` asks for it, not the pushes of merge and revert.
Add reads no content by itself, so its check is opt-in
(`AddOptions.CheckEndings`, set by the CLI only) and budgeted
(`maxAddEndingFiles`, `maxAddEndingBytes`). The base version is read for changed
files only, from the object cache only, stopping at the first chunk that rules a
warning out; not cached means no warning. The daemon and MCP get neither.

Names Windows cannot store that the server already holds are skipped on
Windows (`usecase/unstorable.go`; `unstorableName` is false on every other OS,
a variable so tests can switch the rule on). The transport lets them through
(`manifest.go` checks only `ValidatePathSegment`; a `..` or `.nipa` is still
refused, never skipped), so merge, revert and the previews see complete trees.
The rules:
- *Sync.* `dropUnstorable` takes them out of the tree in place, in
  `syncWorkingCopyOpts` (whose callers save the same tree), `adoptTree`, the
  push refetch and `treeFromFiles`; the manifest spool leaves them out as they
  arrive. The stored tree must lack them, or status would call them deleted
  and an `add .` would push that. The directory hashes stay the server's, so
  the root hash still names the commit's tree (revert checks it). Read a tree
  before syncing it if the complete one is needed after (`Revert.skip`).
- *Delta.* A delta that lists such a name falls back to the full manifest
  (`names`), since the stored rows lack it; one that keeps the folder
  unchanged applies.
- *Push* sends only its changes, so the server keeps the skipped files. An
  `ApplyPush` in a folder with a skipped name does not match the root hash and
  refetches the manifest.
- *Merge, revert, shelve apply* (`refuseUnstorableChanges` in
  `applyThreeWay`) refuse, before any write, a result that changes such a
  file: it could not be written, and leaving it out would lose the change. A
  deletion inside a parent boundary passes only when the stored tree tracks the
  file (an older clone); push would drop any other.
- *Older clones* that already track such a name keep the file on disk:
  `dropBoundaries` takes its write and removal out of the plan.
- *Warning.* A `DownloadProgress` that implements `SkippedProgress` is told
  the skipped paths of each working copy synced, externals included. Merge
  (fast-forward, abort) and revert (skip, abort) pass theirs too. The CLI
  prints them; the daemon returns them in `OpResult.skipped`
  (`docs/internals/daemon.md`), which the desktop app shows.

Renames that only change case on a case-insensitive disk (Windows, macOS by
default): a stat of the old name finds the new file, so presence is decided
by the name on disk (`diskNames`, `case_names.go`). `ignoresCase` is one
`Lstat` (is `.nipa` found as `.NIPA`), and nothing else runs on a
case-sensitive disk. `renamed(fresh, tracked)` looks only at new/tracked
pairs with the same `NameFoldKey`; a lookup is one `FindFirstFile` per path
segment on Windows and one remembered listing per folder elsewhere, never one
per tracked file. It decides in add (`markCaseRenames`, which puts the old
names into the `inside`/gone set of `withoutUnchanged`, `recordProvenance` and
`checkAddedNames`), in the staged loop of status, in `classifyStaged` (push
and its plan) and, for the paths a filter names, in `scopedWorkingFiles`
(diff). A target is staged under its name on disk (`spelling`; a tree that
already tracks both spellings keeps the one named, `tracksBoth`), and
`caseTwins` adds what is tracked under the target's other spelling and gone
from disk. So `add .`, `add EOL.txt`, `add eol.txt`, both, and the folder
forms all stage the rename. This differs from a case-sensitive disk on
purpose: there `add EOL.txt` alone is refused, since `eol.txt` may be meant to
stay; here the two cannot both exist. Adding one file of a renamed folder is
still refused (the others would keep the old folder), as is a target pair that
really is two files. Names that differ by Unicode composition only are never
taken for a rename.

On the receiving side `planCaseRenames` (`case_sync.go`, called by
`syncPlan.run` and `applyThreeWay`) pairs a written path with the removal that
is the same file on disk. The removal is dropped (it would delete the file
just written), the old row becomes the base of the overwrite check and
supplies the previous mode, and a folder whose old spelling the target no
longer tracks is renamed right before the files are swapped in
(`renameFolders`; `nameFiles` corrects a file whose replacement kept the old
name). Tests: `case_names_test.go`.

Files other programs hold open (`in_use*.go`; Windows only, `filesCanBeHeld`
is false elsewhere): an open handle without `FILE_SHARE_DELETE`, or a running
program or loaded library, keeps a file from being replaced. `replaceIn` and
the guarded removals retry for about 1.4 s (`retryInUse`), then `writeError`
names the file in a 400. Because a write that fails between two others would
leave the first ones looking like the user's edits (the stored tree and
fingerprints are saved last), `checkReplaceable` asks first: a sync checks
every file it replaces or removes before it clears the synced-tree record and
again after the download, before the first swap; restore, merge, revert and
shelve apply check once before writing. It costs one open per existing target.
What is left is a program that opens a file between that check and its swap
and keeps it longer than the retry: the files written before it then show as
modified until the command is run again, which treats content equal to the
target as already done. `profileForFile` and `scanPushFile` fail on a file they
cannot read instead of guessing that it is text. Tests: `in_use_test.go`,
`in_use_windows_test.go`.

Not handled: a file that becomes a folder of another case (`a` -> `A/b`) is
refused by the swap check on a case-insensitive disk, and `nipa restore` of the
old name does not undo an unpushed case-only rename there (the content is in
place); rename it back.
`internal/merge.ThreeWay` has no file/folder conflict, so a
merge where one side edits `a/b` and the other turns it into `a/b/c` is
refused by the swap check instead of reported as a conflict.

Push reads (`Push.stagedBase`): `Run` (through `pushStagedEffect`) and `Plan`
read the tracked rows of the staged paths (`SnapshotFiles`) and the tree hash
(`SnapshotTreeHash`) instead of `Snapshot()`; a repository without those reads
gets the whole snapshot, with the same error precedence (snapshot, staged
list, "nothing staged").

Push memory: a first push of a whole tree holds one entry per staged file
until the commit lands (the push stream and `ApplyPush` need every file's
chunk list), so what each entry costs is kept small: `stagedFile` keeps the
root and three stat values (`fileStat`: size, mtime, mode) instead of the
absolute path and the `FileInfo`; `scanPushFile` trims a chunk list that
doubling left more than an eighth too long; `chunkUploader.seen`, the one
per-chunk set, is keyed by the first 128 bits of the hash (`chunkSeenKey`;
a false "already sent" needs two of the push's chunks to share 128 bits, and
would make the server refuse the push, not store anything wrong); the
fingerprints are saved `pushStatFlush` (4,096) at a time
(`savePushStatEntries`) instead of a map of every file; `ApplyPush` builds
each row when it writes it; and the prune of such a push is the streamed
sweep below. What is left grows with the files and chunks (table below).

Memory of clone, first push and status (`TestClientMemory`,
`docs/internals/operations.md`; peak `HeapInuse` above the heap before the
operation, garbage included, and wall time; one run each at 200,000 files,
two each at 50,000 alternating old and new binaries on a desktop that was
also in use, so wall times within ~10% are noise):

| | 50,000 files, 0.35 M chunks | 200,000 files, 1.41 M chunks |
| --- | --- | --- |
| first push (`add .` excluded) | 259 / 253 -> 191 / 190 MiB, 53 / 43 -> 34 / 34 s | 679 -> 409 MiB, 3m01 -> 2m47 |
| fresh full clone | 321 / 320 -> 129 / 129 MiB, 99 / 91 -> 96 / 91 s | 1,140 -> 131 MiB, 7m10 -> 9m05 (6m46 in an earlier run of the same clone code) |
| status right after the clone | 89 -> 44 MiB, 0.49 -> 0.43 s | 342 -> 94 MiB, 2.0 -> 1.8 s |
| status, warm | 89 -> 44 MiB, 0.50 -> 0.42 s | 333 -> 96 MiB, 2.0 -> 1.6 s |
| status `--no-cache` | 159 -> 51 MiB, 1.49 -> 1.51 s | 543 -> 109 MiB, 7.6 -> 7.3 s |

The clone no longer grows with the repository; status and push still do
(status by its compact per-file entry, push by every file's chunk list,
which the push stream and `ApplyPush` need after the upload).

Post-push prune (`pruneAfterPush`, `push_prune.go`): a push that was applied
to the stored tree locally (`saveLandedTree` returned `applied`) and did not
conclude a merge or revert changed only the rows of the paths it sent, so the
objects it can have orphaned are known: the chunks of the previous rows of the
pushed and removed files, and the chunks of the rows it wrote (the push
caches text and pinned raw content; an exact pin that lands is released, so
that content loses its keeper). `pruneChunks` checks only those: candidates
without an object are dropped first (`MissingChunks`; when none is cached the
prune is done, without the lock), then, under the same guard as the full sweep
(`pruneGuard`: exclusive lock without waiting, no pending merge/revert/shelf
state), the rewritten rows settle the chunks they keep, the remaining chunks
are looked up (`unkeptChunks`: one `FilesWithAnyChunk` for the whole set,
index seeks in the local `file_chunks` table, never a scan of the files
table, `docs/internals/localrepo.md`), and an object is
deleted (`RemoveObjects`) only when no tracked file that `cachedInPristine`
accepts lists it: the keep rule of `pruneCache`, restricted to the
candidates, so it never deletes what the full sweep would keep. A 20-file
push or a switch 20 files apart therefore no longer falls back to the full
sweep, which at 100,000 files (the whole snapshot plus a listing of the
object cache) cost ~430 ms and ~90 MiB of heap; the index lookup follows
the candidates and their matches, not the clone, and holds only the matching
rows (`make bench-small-commands`). A push that touches more than
`maxTargetedPruneChunks` (131,072) chunk references (a first push of a whole
tree) builds no candidate set (`pushCacheEffect.sweep`) and gets the full
sweep instead: the candidates, their lookups and the rewritten rows would all
be O(chunks), while the sweep holds only the chunks the cache keeps (the
former cap of that name existed because every lookup was a table scan; this
one bounds memory). The full sweep (`pruneCache`) reads the rows a page at a
time through `localrepo.WalkSnapshot` and keeps only the chunk lists of the
files `cachedInPristine` accepts; a repository without it loads `Snapshot()`.
The full sweep also runs after a push that concluded a merge or revert (their
materialized content has no row), that saved a fetched manifest (sparse
checkout, `base`/`mismatch`/`error` fallback), and for a repository without
the by-path and by-chunk reads (`targetedPruneRepo`: test stubs).
What the targeted prune
does not collect, and the next full sweep does (clone, a real update, switch,
tag switch, restore, `nipa diff`, lock pins, the daemon's idle pruner, `nipa
gc`, or one of the pushes above): objects no row of this push referenced
(chunks an earlier failed push cached for content that was edited or unstaged
since, content a daemon blob/preview read left behind), stale `.tmp-*` files,
and the orphans of a push whose prune was skipped (repository busy or a
pending state). `nipa gc` is unchanged.

Other commands prune their own candidates the same way (`pruneCandidates`:
`pruneChunks` with no rewritten rows, the full sweep for a repository that
is not a `targetedPruneRepo`, nothing on failure): blame prunes the chunks it
downloaded (the old versions it read; the current ones stay because their
rows keep them) instead of sweeping after every run, and unlock
(`LockPins.Unpin`) prunes the chunks of the raw files the released pin
covered, which another pin or a text file may still keep; unpinning the root
(`.`) still sweeps. Lock (`LockPins.Pin`) reads the rows the pin covers
through `pinnedRawFiles`: the row at the pin (`SnapshotFiles`) and the rows
below it (`SnapshotFilesUnder`, a primary-key range, so `a` never covers
`a-b` or `a.bin` and `%`/`_` are plain bytes), raw content only, in path
order, which is what filtering `Snapshot()` with `PrefixCovers` gave
(`TestPinnedRawFiles_ByPathEqualsTheSnapshotFilter`); a repository without
the by-path reads still filters the snapshot. `ensureSnapshotContent`
(lock, restore, diff, shelve) reads only the fingerprints of the files it
recaptures (`statEntriesFor`: their own rows up to 512 paths, the whole
cache beyond) instead of `LoadStatCache`. At 100,000 files a lock of one
file went from ~440 ms / ~84 MiB of heap to ~20 ms / ~12 MiB and an unlock
from ~425 ms to ~33 ms. `TestEndToEnd_SmallCommandCostsFollowTheChange`
pins the reads of lock, unlock, a 20-file push, a switch and blame at 200
and 1,200 files and checks after each that the object cache is exactly what
the full sweep leaves.

Post-push tree save (`Push.saveLandedTree`, span `push.tree`): after the
server accepted the push and `SaveCommit` pinned the new commit, the stored
tree is brought to the new head without fetching its manifest. The server
only accepts a push onto the branch head, so the new tree is the base tree
plus the pushed files minus the removed paths, and `localrepo.ApplyPush`
(`docs/internals/localrepo.md`) derives it from the stored rows and checks its
root against `PushResult.TreeHash`. The manifest is still fetched
(`fetchManifest` by the pushed commit's id + `saveSyncedTree`, which records
the view token; `GetTreeNodeManifest` + `SaveSyncedTree` for a client without
the delta call) in exactly
these cases, silently (`slog.Debug` with the expected and computed hashes;
span attributes `nipa.push.tree_sync` = `local`/`refetch` and
`nipa.push.tree_sync_reason`): `sparse`, a sparse checkout (`cfg.Sparse` not
empty) never applies locally; `base`, the synced-tree record does not name the
base commit the push was sent with as a full checkout (older clone, crash
between `SaveCommit` and the tree save, a tree `SaveTree`d by a conflicted
merge/revert or `--no-commit`), or, with no base commit, anything is stored;
`mismatch`, the computed root differs from the server's (a permission-filtered
manifest, a server tree still carrying legacy pre-mode directory hashes, any
disagreement); `error`/`config`, the apply or the config read failed. The
commit already landed, so no failure of the local apply fails the push: only
the manifest fetch and its save can. The view token recorded with a local
apply comes from the push response (`PushResult.View`: the token of the
pusher's full, recursive, unsparse manifest, whether that view hides nothing
at all and whether it hides a pushed path); `localrepo.ApplyPush` records it
only when the applied tree is provably that view of the new commit
(`docs/internals/localrepo.md`), so a clone that never fetched a manifest
(an empty-project clone) still gets a delta base from its first push. The
refetch records the manifest's own token, never the response's. Callers: plain `nipa push`, clean
reverts (each target of a sequence) and clean three-way merges push a delta
onto a synced head and apply locally; the push that resolves a conflicted
merge or revert falls back (`base`). `ClearStaged` and the pin release follow
either path. A crash between `SaveCommit` and the tree save leaves the
record naming the old commit, so the next update syncs fully and the next
push falls back.

Local changes guard (see also the file/folder swap check above, which no
`--force` turns off): `Update.Run`/`Switch`/`SwitchTag` sync with
`syncOptions.keepLocalChanges` unless the `Update` came from `WithForce(true)`
(`nipa update --force`, `nipa switch --force`, the MCP tools' `force`).
`localChangeConflicts` (`usecase/sync_guard.go`) looks only at the files the
sync is about to replace: a tracked file whose content is neither the synced
nor the incoming version (a fresh `stat_cache` fingerprint answers without
reading, otherwise the file is hashed on the `runPool`), or an untracked file
that differs from the incoming one. Any hit fails the sync with a user error
listing up to 20 paths before anything is downloaded or written. Clone and the
merge/revert paths call `syncWorkingCopy` unguarded; the daemon's
`Update` is built `WithForce(true)` (`cmd/nipa/serve.go`) because its clients
preview with `SyncPlan` and confirm in their own UI.

Flow for `nipa sparse-checkout <list|set|add|remove|disable>` (and `nipa clone
--sparse a,b`): `Update.SetSparse` normalizes the prefixes
(`domain.NormalizePathPrefix`, dedup, empty = full checkout) into
`.nipa/config`'s `sparse` field, then runs a regular update. The manifest
request and the chunk download scope carry the prefixes, so only the sparse
set is materialized and saved; files outside the set are removed from disk and
swept from the local DB but stay tracked on the server. Push from a sparse (or
permission-filtered) clone sends the pinned head commit as
`base_commit_id` (preferred over `base_tree_hash`) so the server applies the
delta to the full base tree. Merge and revert still require a full checkout;
`Push.Run` refuses to run mid multi-target revert sequence.

Flow for ignore rules (`.nipaignore` at the repo root, versioned; `.nipa/ignore`
per clone, never tracked): `internal/client/ignore.New` compiles both files
(local rules last, so they win) with a pragmatic gitignore subset (`#` comments,
`!` negation, `*`/`?`, `**`, leading/mid `/` root anchoring, trailing `/` =
directory-only; last match wins). An unfiltered `Diff.scanWorking` walks
the working tree through `walkWorkingFiles` and `WorkingCopy.Status` through
`statusWalk` (the same filter, no list), which drop ignored paths
unless they are tracked or staged (tracking always wins over ignores) and prune
ignored directories that contain no protected paths.

Status memory (`usecase/status_index.go`): `Status` keeps one `statusFile`
per tracked file (path, hash, mode, shared encoding label and the
fingerprint's size/mtime/cached-at plus whether its hash is the tracked one)
in path order with a `map[string]int32` lookup, never a chunk list: a
repository with the paged reads (`localrepo.WalkSnapshotHeads`, no `chunks`
column, and `WalkStatCache`, 4,096 rows a page) is read a page at a time;
any other loads `Snapshot()`/`LoadStatCache()` as before. The ignore
exemption is asked lazily (`newLookupIgnoreState`: a tracked or staged path,
or a folder holding one, found by binary search over the sorted paths)
instead of a set of every path and its folders. The walk is not listed: each
file is looked up as it comes (`Untracked` is sorted afterwards), and a
tracked file no fresh fingerprint vouches for becomes a 24-byte
`statusRehash` instead of a `FileInfo`. `rehashStatus` hashes those on the
status pool (`maxStatusHashWorkers`) and takes the results as they come,
saving fingerprints `statusFlushEntries` (4,096) at a time; a file gone
since the walk is missing, any other error stops the pool and is returned
(`hash "<path>": ...`). The exception is a file another program holds locked
(`isFileInUse`, Windows): status goes on, lists it as modified (it is only
read when no fresh fingerprint vouches for it), saves no fingerprint for it
and names it in `Status.Warnings`. Fingerprints of a status that fails part way may be
saved; each is valid on its own. `Missing` is the tracked files the walk did
not find (or found gone). What is left grows with the tracked files, at
about a quarter of what it was (table below). `nipa add` errors on an
explicitly ignored target with a `use -f` hint (`AddOptions{Force}` / `nipa add
-f` stages it anyway); directory and whole-repo adds skip ignored files
silently. Add stages only tracked paths that are new, modified or missing:
files whose fresh `stat_cache` fingerprint matches the snapshot hash are
skipped (no content is read), and the remaining paths are staged in one
transaction (`StageAddMany`, client DB runs WAL + `synchronous=NORMAL`), so
`nipa add *` on a large clone is cheap. Add reads only what its targets name
(`trackedScope`, `tracked_scope.go`): a file target costs its `files` row
and its `stat_cache` row (`SnapshotFiles`, `StatEntries`), a directory target
one range of the snapshot (`SnapshotFilesUnder`, which also yields the
deletions to stage and the walk's ignore exemptions) plus the fingerprints of
the tracked files below it, and only the root (`.`), or a repository without
the by-path reads (`scopedSnapshotRepo`; the test stubs), loads `Snapshot()`
and `LoadStatCache()` as every add did before. The ignore exemption is asked
lazily (`newLookupIgnoreState` + `trackedScope.protects`), only for paths a
rule ignores; a failed lookup is returned, never read as "ignored".
`recordProvenance`, `forgetProvenance` (`nipa remove`) and
`RefreshStatEntries` (the daemon watcher) use the same scope. On a
100,000-file clone a one-file add is two indexed reads (`make
bench-small-change`). The matcher is client-side only: a
hostile client can still push such paths, and a tracked file that later matches
a rule stays tracked until explicitly removed. Sparse manifests always include the root `.nipaignore` (and `.nipaassets.yml`, `.nipaprovenance.yml`)
(`loadTreeManifest`'s `keepRootTeamFile`, still behind the read filter), so
partial checkouts apply the team rules too. The pattern compiler itself lives
in the pure `internal/pathmatch` (`Parse`/`Compile`/`Join`/`Matches`), shared
with asset budgets. Nipa never reads `.gitignore`: `ignore.ImportGitignore`
(`nipa ignore import`, the desktop `GitignoreOffer` banner shown once per
clone while `CanImportGitignore`) appends the root `.gitignore` rules
`.nipaignore` lacks under a `# imported from .gitignore` header and lists
lines with unsupported syntax (`[...]`, `\`). Every append
(`appendRulesFile`) keeps the existing bytes and writes CRLF only into a
uniformly CRLF file. `ignore.DetectGenerated` groups
new paths under the outermost generated folder (`node_modules`, `.next`,
`__pycache__`, `.godot`, ... anywhere; Unity `Library`/`Temp`/`Logs`/`obj`/
`UserSettings` next to `ProjectSettings`; Unreal `Intermediate`/`Saved`/
`Binaries` next to a `.uproject`) with the `.nipaignore` pattern to add
(`ignore.AppendRules`). `AddWithReport` fills `ProvenanceReport.Generated`
for untracked staged paths and `nipa add` prints a warning plus a
`nipa remove` hint per folder (stages anyway); the desktop `useStageGuard`
asks first (`GeneratedFoldersDialog`: Cancel, Stage anyway, Ignore folders =
`IgnoreFolders` then stage the rest) before its deletion check.

Flow for `nipa revert <commit>` / `<from>..<to>`: resolve targets via gRPC
`GetCommit` / `WalkCommits` (range walks newest-first, exclusive stop; ranges are
capped at 16 targets and rejected before any three-way work) → for each
target three-way merge `(base=target tree, ours=current head, theirs=mainline
parent tree; root commit ⇒ empty parent; merge commits need --mainline 1|2)` via
`usecase/threeway.go` → stage and commit one revert per target through
`Push.pushStaged` (base = previous head/tree hash) → on conflict persist
localrepo `revert_state` (remaining targets, current tree hash + commit id,
conflicts) and return; `--continue` commits the resolved step and resumes,
`--skip` drops it, `--abort` restores the original tree/pin, `--no-commit`
applies to the working copy without committing (single commit, `-m` sets the
message). Reverts are forward-only; history is never rewritten.

Merge and revert refuse to replace local changes (`usecase/threeway_guard.go`:
`threeWayGuard` collects the `KeepTheirs`/`TextMerge` paths and asks
`localChangeConflicts`, like a sync). Revert checks all targets before
`revert_state` is saved (`refuseLocalChanges`), and the remaining ones on
`--continue`/`--skip` (`refuseRemaining`, leaving out the stopped step's own
files). A fast-forward runs its sync with `checkOnly` before
`MergeFastForward` moves the server branch, passes the checked commit as
`source_commit_id` so the server refuses a source that moved since, then
reuses that manifest.

Flow for `nipa restore <path>...` (git-restore equivalent, `internal/client/usecase/restore.go`):
`WorkingCopy.Restore` loads the local snapshot, expands file/directory targets
over tracked paths (unknown paths error `not tracked`), refuses any target with
staged changes ("push or reset them first" — staged content is not stored
separately), then re-materializes the rest from the local object store through
`materializeFile`, skipping files whose working hash already matches so mtimes
stay stable; refreshed fingerprints are batched into `stat_cache`.
`materializeFile` and conflict resolution go through `replaceFile`
(`materialize_other.go` / `materialize_windows.go`, which clears
`FILE_ATTRIBUTE_READONLY` for the rename): a read-only working file is
replaced and stays read-only, since engine plugins own that state. Offline
while the chunks are cached in `.nipa/objects`; snapshot chunks missing from
the cache go through `pristine.ensureSnapshotContent` (`usecase/pristine.go`):
each missing chunk is first recaptured by re-chunking the working file with
`chunker.Encode` + `storedEncoding` (skipped when a fresh `stat_cache` entry
already shows a different hash; chunks are content addressed, so only the
missing hashes the re-chunk reproduces are stored), and the rest is downloaded
with `downloadMissing` scoped to the pinned commit and those paths through the
optional `WorkingCopy.WithDownloader(auth, client)` seam (CLI `restore`, the
daemon's cached `WorkingCopy` via `RepoOps.Auth`/`Downloader` from
`serveRepoOps`, the MCP restore tool via `UseCases.Auth`/`Connector`); with no
downloader, or when the server is unreachable (gRPC `Unavailable` or a
dial `net.OpError`, `offlineError`; other errors pass through), it is a user
error `content not cached locally; connect to the server`. A successful
restore prunes the cache like update does (`pruneAfterSuccess`), so a
downloaded unpinned binary does not stay in `.nipa/objects`. The daemon
exposes it as the unary `Restore` RPC returning the refreshed status.

Restore reads as little as it restores: when every target names one tracked
file, `restoreSelection` looks them up with `SnapshotFile` instead of loading
the snapshot, `restoreStatCache` reads their fingerprint rows
(`localrepo.StatEntries`, up to 512 paths) instead of the whole `stat_cache`,
and the prune only runs when the restore put content into the object cache.
`changedFromSnapshot` keeps the chunk layout the hash pass produces
(`rehashLayout`), and `restoreDirect` (`usecase/restore_direct.go`) rebuilds
raw, unpinned files whose content is not cached without the cache: it asks
the pinned commit's manifest for the chunk sizes (`restoreManifest`: the
server's path filter takes folders and answers 404 for a file path, so the
request names the folders the files sit in, the root's own files come from a
non-recursive `GetCommitDirManifest`, and the sparse set is asked for above
256 files or when a root file is restored through a downloader without
`GetCommitDirManifest`), builds a `directPlan`, copies cached chunks, copies the chunks the
changed working file still holds from that file by offset (`salvage`: no
second read-and-hash; trusted only while the file's size and mtime are what
they were when hashed), and streams the rest from the server. A downloader
without `GetCommitTreeManifest`, an unreachable server, a missing commit pin
or a manifest that does not match the snapshot leaves the file to the cache
path described above. `restoreTargets` sorts the tracked paths once and
binary-searches each target's `target/` range, so expanding targets costs
the files they cover, not targets × tracked files.

"Get this version" (`usecase/restore_revision.go`, `RevisionRestore.Run`,
daemon `RestoreRevision`) writes one file of a commit over the working file
(an explicit overwrite: local edits to that file are replaced, nothing is
staged). The path goes through `cleanBlobPath` and `checkWorkingPath` before
any request, and `checkWriteInsideRoot` refuses a path below a symlinked
folder (the working-copy write guard below). It holds
the shared repo lock, refuses a pending merge, revert or shelf apply, a path
outside the sparse set and a folder, and brackets the write with
`beginWorkingWrite`. The file's entry comes from the manifest of its folder
(`GetCommitDirManifest`, never the commit's whole tree; a 404 is told apart
as missing commit or missing path by asking for the commit's root). Raw
content with known chunk sizes is assembled by a one-file `directPlan`
(cached chunks copied, the rest streamed, swapped in when complete) whether
or not the path is pinned, since the cache never keeps a past revision;
zstd text and files without chunk sizes are streamed into the object cache
and written by `materializeFile`, and only that path prunes the cache
afterwards. Chunks the working file already holds are not reused (it is not
hashed), and no `stat_cache` fingerprint is recorded, so the next status
hashes the file once.

Flow for `nipa diff [<rev1> [<rev2>]] [--] [<path>...]`: `cli/diff.go` splits
revisions from paths (paths only after `--`; `<a>..<b>`/`<a>...<b>` expand to two
revisions and `...` sets merge-base mode) → `usecase.Diff.Run`. With no revisions
it is offline while the old side is cached (otherwise the old side of
deletions and modifications, binaries only with `--ext-diff`, goes through
`ensureSnapshotContent` like restore, using the `Diff`'s own auth/client as the
downloader; `ReadBlob` with `BlobSnapshot` does the same): `Snapshot()` (paths, hashes, modes and per-file chunk
hashes) + `ListStaged()` → `walkWorkingFiles` (shared with `WorkingCopy.Status`).
With `Paths` (and none of them the root `""`/`./`), the scan is scoped
instead (`workingSnapshot`/`workingCandidates`): the snapshot rows come from the
#298 `trackedScope` (each filter read as one row and as one directory range),
the fingerprints from `StatEntries` for just the candidates (and for the
old-side files `ensureSnapshotContent` may recapture), and there is no walk:
only tracked or staged files can enter the new side, and tracking exempts them
and their folders from the ignore rules, so the candidates are the tracked and
staged paths `pathMatches` accepts, each kept only if the walk would have
listed it (`walkReaches`: no `.nipa` segment, real (unlinked) parent folders,
a regular file). A desktop `FileDiff` click therefore costs a few indexed
reads and `lstat`s instead of a whole-tree walk; a repository stub without the
by-path reads still loads the snapshot once.
Tracked files whose `stat_cache` fingerprint is fresh and whose file hash equals
the old side are reused without reading. A fresh fingerprint with a different
hash on a file whose head still probes binary (`chunker.ProbeBinary`, as the
cached hash was classified) is a modified binary: the entry is built from the
cached hash, the stat size and mode, `IsBinary` and raw encoding, with no chunk
list and no read, since binaries render from metadata only and a Modified
change at its own path never takes part in rename detection (only
Added/Deleted pairs do, where chunk overlap is used). Modified text is still
hashed, its content is needed for the hunks. Everything else (staged additions,
stale fingerprints, real changes) is hashed with `hashWorkingFile` (`Diff.hashFile`
is the test seam) → `diff.Compare`
over path-keyed `diff.Entry` maps; untracked-unstaged files are excluded, missing
tracked files are deletions, staged new files are additions. `--no-cache` reads
every working file. `DiffOptions.MaxTextBytes` (the daemon's `DiffFiles` passes
`diff.DefaultBudget.MaxBytes`; the CLI, MCP and the patch `Diff` RPC pass 0)
caps the text read per side for rendering: a larger side is read only up to
the cap + 1 byte (`readFileLimit` for the working file,
`diff.LoadContentLimit` for the cached one), and the `FileDiff` is marked
`Truncated`, which `FileHunksBudget` reports as omitted with approximate
counts from the prefixes, `FilePatch` as "content too large to diff", and
`FilterIgnored` keeps. With revisions, each token
resolves to a commit ID first (branch name via gRPC `GetBranchByName`, then tag
name via `GetTagByName`; `HEAD`/`@`
via localrepo `LoadCommit`, falling back to the configured branch; otherwise
`snow.ParseBase36` → gRPC `GetCommit`), then `GetCommit(id).Tree` is flattened
with `diff.FromTree`; missing chunks are downloaded with `downloadMissing`
through the commit-scoped `ChunkScope` (binary content only with
`--ext-diff`). `<a>...<b>` calls `GetMergeBase` with
the two commit IDs and uses `MergeBaseTree` as the old side (the client sends
`omit_tree` and streams the base tree through `StreamTreeManifest` with
`commit_id`; an older server's inline tree is used as is). Renames always run
through `diff.DetectRenames` (exact hash, line similarity for text, chunk
overlap otherwise); `-w`/`-b` live in `diff.Options` and `diff.FilterIgnored`
drops files whose differences are fully ignored. `--ext-diff` runs
`internal/client/difftool` with git's 7-argument contract (command from
`NIPA_EXTERNAL_DIFF`/`diffExternal`) and only when requested. `--staged`/`Paths`
narrow the result; rendering (patch, stat, name-only, name-status), colors and
the pager live in `cli/diff.go` + `internal/diff`.

Flow for `nipa shelve [-m name] [-u] [-- paths]`, `nipa shelve list|show [-p]|
apply <id> [--keep]|apply --continue|apply --abort|resolve <path> [--ours|--theirs]|drop` (local only;
`usecase/shelve.go`): a shelf is `.nipa/shelves/<id>/` (`manifest.json` =
`domain.Shelf`, entries with the shelved `ShelfFile` and the `Base` version,
`staged`/`untracked`/`locked` flags, `base_stored` when the base text chunks
were copied in; chunks under the shelf's own `objects/`), written by
`localrepo.CreateShelf` in a `.tmp-<id>` folder (fsynced files and dirs,
then one rename; stale temps swept after an hour), so `PruneObjects` never
sees shelf content and `DropShelf` removes a folder. `Create` refuses a
pending merge, revert or shelf apply, picks changed paths (status
candidates; untracked only when named exactly or with `IncludeUntracked`),
makes the snapshot content of the tracked ones available first
(`ensureSnapshotContent`), writes the shelf, and only then unstages,
restores tracked files (`WorkingCopy.restoreSnapshot`, Restore's core) and
removes new files with their emptied folders. `Apply` refuses entries with
local changes or outside the sparse set, then runs `applyThreeWay` (base =
the shelved base, ours = the synced snapshot, theirs = the shelf; a
`shelfOverlay` serves shelf chunks, `noDownload` refuses fetches), unstages
what the shelf had unstaged and every conflict, and either drops the shelf
(unless keep) or saves `shelf_state` (`ShelfState`: applied paths,
conflicts, kinds, keep). While it is pending, status reports
`pending: shelf`, `Conflicts.List` answers op `shelf` (`ConflictSides`:
base `shelf_base`, ours snapshot, theirs `shelf`), `Resolve` does not stage
and the last resolution clears the state and drops the shelf unless kept;
`Resolve` (one file from the snapshot or the shelf, offline),
`Continue` (text free of markers; binary and delete/modify conflicts must be
resolved with a side first) and `Abort` (applied paths back to the
snapshot, shelf kept) end it; push, merge, revert, shelve and apply refuse
(`refuseShelfPending`) and the cache GC skips. `Diff.ReadBlob` serves
`BlobShelf`/`BlobShelfBase` (base from the shelf when stored, else from the
base commit).

## File locks and lock scope

The project's `lock_scope` (`global` default, `branch` opt-in; server docs in
`docs/internals/server.md`) comes back in `ListFileLocksResponse.lock_scope`.
`grpc.Client.ListFileLocks` returns a `domain.FileLockList{Locks, LockScope}`
with the value normalized by `domain.NormalizeLockScope` (an empty value from
an old server means `branch`). `domain.LockApplies(scope, lock, branch,
defaultBranch)` is the single rule: global scope, every lock applies on every
branch; branch scope, a `Global` lock guards only the default branch and other
locks only their own branch. It backs the MCP `lockInScope`; the usecase
`coveringLock` (`RequestRelease`) and the daemon `scopeLocks` apply the same
rule. `FileLock.Lock` with an explicit branch re-lists once to set
`FileLock.BranchIgnored` when the project is global, which makes `nipa lock`
print the "--branch is ignored" note on stderr. `nipa lock list` prints
`Lock scope: <scope>` and `--json` is `{"lock_scope", "locks"}` (`scope` per lock
is `global` in global scope, `mainline`/`branch` in branch scope). The daemon
`LockStatusResponse.lock_scope` (field 7) and the MCP `nipa_lock_list` /
`nipa_lock_query` outputs carry the scope too.
