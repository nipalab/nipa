# Nipa externals (design proposal)

Status: phase 1a, 1a', 1b and 1c implemented (client: parser, boundary,
detached commit checkout, re-rooting, externals sync and `nipa externals`,
daemon/desktop); phase 2 implemented (server push validation and webhook
field, 4.9.1; web tree entries and pin changes in diffs, 4.9.2); open
questions decided (section 10). Covers what `svn:externals` and
`git submodule` do: a working copy of one project brings in another project
(or a folder of it) at a path, pinned to a known version, such as a shared engine,
a UI kit used as a Unity package, or an art library used by several games.

Related: `docs/PBAC.md` (read rules apply per project), `docs/CLIENT_GUIDE.md`
(clone, sparse, detached tag checkout), `docs/internals/client.md`,
`docs/internals/localrepo.md`, `docs/GIT_IMPORT.md` (submodules are skipped
today).

---

## 1. Recommendation in one paragraph

Declare externals in a **tracked text file at the repository root,
`.nipaexternals`**, one line per external (path, URL, pin). The client
materializes each external as a **nested, ordinary Nipa working copy** (its
own `.nipa/`) at that path, checked out detached at the pinned commit. The
parent treats the folder as a boundary: never tracked, never scanned, never
pushed. Phase 1 is client-only: no proto, no server schema, no localrepo
schema step. Phase 2 makes the server *aware* of the file: the web tree shows
externals as links, MR diffs show pin bumps as commit ranges, and push
rejects files committed under an external path. A server-native tree entry
(a gitlink) and server-side composition (Perforce stream imports) were both
considered and rejected for now (section 3).

---

## 2. Goals and non-goals

Goals

- Reproducible: a parent commit (and so a parent tag) names the exact
  version of every pinned external.
- Works with what Nipa is good at: big binary externals keep streaming,
  per-project chunk dedup, sparse checkout, locks and path ACLs, all
  unchanged, because the external *is* a normal working copy of its project.
- Changing an external is the normal loop *inside* it (`switch`, edit,
  `push`), then one command in the parent records the new pin.
- Cross-server externals (another host) work with the per-host logins
  that already exist.
- Old clients keep working on repositories that use externals (they see a
  text file and don't fetch the external); see section 7.
- A sub-folder of the external can be mounted as the external's root
  (svn's `^/lib/src` at `vendor/lib`), via `root=` (4.2.1).
- Huge externals can be marked `optional` so a normal clone skips them.

Non-goals (v1)

- Atomic pushes across parent and externals. Every push targets one project.
- Writing into an external from the parent's commands (`nipa add
  ext/file` from the parent). You work inside the external.
- Per-directory externals definitions. Only the root file, like
  `.nipaignore`.

---

## 3. Options considered

| | A. Tracked file + nested working copies (**chosen**) | B. Gitlink tree entry | C. Server-composed imports (P4 streams) |
|---|---|---|---|
| Where the pin lives | `.nipaexternals` in the tree | a new entry kind in `trees.entries` | project/branch config on the server |
| Atomic with the commit | yes (the file is in the commit) | yes | no (unless versioned separately) |
| Server change | none (phase 1); additive in phase 2 | `treelisting` v2, new `treehash` mode class, manifest/delta proto, push validation, merge engine, web | manifest composition across projects, cross-project chunk scope and presigning, view tokens/deltas, PBAC across projects, push rejection in mounts |
| Old clients | see a text file, external absent | **break**: they verify root hashes (`PushApplyMismatchError`, `TreeDeltaMismatchError`) over trees with an unknown entry kind | **break**: a manifest with chunks of another project they cannot download |
| Big binary externals | unchanged streaming, own object cache | unchanged | needs chunk transfer to span projects (chunks are `UNIQUE (project_id, hash)` and keyed `p/<project>/...`) |
| Path ACL, locks, sparse | per project, unchanged | unchanged | must be redefined for mounted paths |
| Merge of pin changes | text merge of one line (conflict = both sides bumped the same external) | new tree-merge case | n/a |

B buys nothing A lacks: the pin is versioned atomically either way, and
phase 2 gives the server the awareness B would have. B costs a tree format
version and a tree hash change on both sides, and every client and server
code path that hashes or merges trees. C is the
Perforce-stream model and attractive for CI and read-only consumers. But it
cuts through every invariant in `AGENTS.md`'s "Traps" section (per-project
chunks, presigned scopes, view tokens). It can come later as a read-only
server view on top of A's file (section 11).

---

## 4. Design

### 4.1 The `.nipaexternals` file

Root of the project, UTF-8, tracked like any file (`chunker` treats it as
text). One external per line, so two people bumping two different
externals merge cleanly:

```
# path                 url                                    pin and options
third_party/engine     /acme/engine                           commit=4fz1k9q2ab branch=main
Packages/com.acme.ui   ../ui-kit                              tag=v2.1.0 commit=9kk20xq1zz
art/shared             https://assets.acme.dev/acme/art-lib   commit=7qq1x0aa2b sparse=textures,materials optional
vendor/physics         ../physics                             commit=2bb9k1m0qq root=src
```

Grammar (parsed by a new pure package `internal/externals`, shared by
client and server like `internal/pathmatch`):

- Blank lines and `#` comments are ignored. Fields are separated by
  whitespace; a path with spaces is double-quoted (`"Art Shared/lib"`).
- `path`: normalized with `domain.NormalizePathPrefix` (slash separated, no
  leading slash, no `..`, not the root, no `.nipa` segment, every segment
  passing `ValidateLocalPathSegment`). Paths are unique, and none may cover
  another (`domain.PrefixCovers`): nesting comes from the external's own
  file, not from this one.
- `url`, resolved against the parent's URL (`NipaUrl`):
  - absolute: `[scheme://]host[:port]/<org>/<project>[/<path>]` (another
    server is allowed);
  - same server: `/<org>/<project>[/<path>]`;
  - same org: `../<project>[/<path>]`.

  Relative forms keep working when a server is renamed or mirrored, which
  is why they are the recommended ones. A URL `<path>` is a sparse prefix,
  exactly as in `nipa clone` (the folder is kept: `.../engine/src` lands at
  `<mount>/src`). To mount the folder itself as the external's root, use
  `root=` instead. The URL keeps a single meaning everywhere, so a URL
  copied from a clone command means the same thing here.
- Options, `key=value`, any order:
  - `commit=<base36 id | hex hash>`: the **pin**. When present it is
    authoritative.
  - `tag=<name>`: with `commit`, informational (sync warns if the tag now
    names another commit); without it, the external follows the tag.
  - `branch=<name>`: with `commit`, the branch `nipa externals bump` moves
    along. Without `commit` the entry is **floating** (follows the branch
    head, like an svn external without `-r`), which needs the explicit
    keyword `float` on the line (`branch=main float`; written by
    `nipa externals add --float`). `branch=` without `commit=` or `float`
    is a parse error, so nobody floats by accident.
  - `root=<path>`: mount this folder of the external project as the
    external's root (4.2.1). Normalized like `path`. Cannot be combined
    with a URL path.
  - `sparse=a,b`: the external's sparse set, relative to `root` when
    `root` is set (merged with a URL path otherwise).
  - `optional` (bare keyword): skipped by clone/update/switch unless they
    run with `--externals=all`. Once checked out, it is kept in sync like
    any other entry (4.5).
  - Unknown keys are kept and ignored, with a warning, so a later option
    does not break an older client.
- A file holding conflict markers fails to parse with a user error
  pointing at the line ("resolve the conflict in .nipaexternals first").
- As implemented (phase 1a): double quotes also work inside options
  (`root="Sub Dir"`, `\"` and `\\` escape inside quotes) and an unquoted
  field starting with `#` starts a trailing comment; a path segment may not
  start or end with a space (it would not survive normalization); the
  diff3 base marker `|||||||` counts as a conflict marker too; a
  scheme-less absolute URL takes the parent's scheme (`http` for a parent
  cloned over http). `externals.Resolve` returns the canonical clone URL
  (`origin/org/project[/path]`) plus its parts, which the client parses with
  `ParseNipaUrl`; the package stays free of client imports.

`commit=` is written by the tools (`add`, `pin`, `bump`), so users rarely
type ids. Floating (`float`) and tag-only entries are allowed but flagged in
`nipa externals` and in `nipa tag -c` ("2 externals are not pinned; the tag
will not reproduce them").

### 4.2 Working-copy layout

```
game/                       parent working copy
  .nipa/                    parent metadata (+ meta key externals_state)
  .nipaexternals            tracked
  src/ ...
  third_party/engine/       nested working copy of acme/engine
    .nipa/                  its own config, db, object cache, lock
    ...
```

Each external is a full working copy produced by the existing `Repo.Clone`
/ `Update` usecases on the nested root. Its `.nipa/config` is
`{url, branch, sparse, head}`. A pinned external is **detached at a commit**:

- `Config.Head` gains `Kind: "commit"` (`HeadKindCommit`, `Name` = commit
  id) next to `"tag"`. The detached sync path (`Update.runDetached`) is
  already commit-based (`LoadCommit()` + `syncTo{commitID, detached}`), so
  this is mostly wording ("HEAD detached at commit ...") in `cli/status`,
  `push`/`merge`/`revert` refusals, `log`, `shelve`, MCP and the daemon's
  `StatusHead`, which already carries `Kind`.
- New general command `nipa switch --commit <id|hash>` (useful on its own)
  is what the external sync calls. Phase 1a resolves a hex hash on the
  client (the checked-out commit, else the last 1,000 commits of the
  clone's branch through `WalkCommits`), since the server has no hash
  lookup RPC; the tools write base36 ids into `commit=`, so the sync is not
  affected. A server-side lookup is a later option.
- `branch=` entries set the nested `Config.Branch`, so inside the external
  `nipa switch main` (or `nipa switch <branch>`) is the way to start
  editing.

**Parent boundary rule.** A folder of the parent that is a declared
external path, or that holds a `.nipa/config` (an undeclared nested
working copy), is opaque to the parent:

- skipped by every working-copy walk: `statusWalk` (`status_index.go`), the
  staging walks (`stage.go`), the materialize sweep (`sweep.go`), the push
  scan, `nipa init` survey, and the daemon's `fsnotifySource.addRecursive`
  plus its event filter (`watcher.go`; without it the nested `nipa.db`
  writes would flood the parent's events). Today all of them only skip the
  folder *named* `.nipa`, so the nested copy's files would show as
  untracked;
- declared paths come from the parsed file (a set lookup per directory);
  undeclared ones from the folder's own entries. Measured on 10k folders
  (phase 1a, `BenchmarkWalk10kFolders`): `filepath.WalkDir` plus one
  `Lstat` of `<dir>/.nipa/config` per folder took ~98 ms against ~66 ms
  without it, so the walks use `boundary.Set.WalkDir`, which reads each
  folder's entries before calling back for it and looks for a `.nipa`
  entry there (an `Lstat` of the config only when there is one): ~66 ms,
  no extra system call. Only the rare materialize sweep keeps the `Lstat`
  form. A hand-made clone inside a working copy is then never pushed into
  the parent by accident;
- `nipa add`/`remove`/`restore`/`lock` of a path under a boundary fails
  with `path is inside external "third_party/engine"; run the command
  there` (hint: `cd third_party/engine`). As implemented: `remove` still
  unstages a path that was staged before the boundary existed, `unlock` is
  not refused (a parent lock must stay releasable), a push refuses staged
  paths inside a boundary that the parent does not track, and `nipa init`
  refuses a remote tree with paths inside a nested working copy of the
  folder. Files the parent tracked before the folder became a boundary show
  as deleted in `status`; `nipa add <dir>` (or `add .`) stages them as
  deletions without looking inside the boundary, and the push removes them,
  which is how the parent stops tracking them;
- no parent command writes, creates, deletes or stats a file inside a
  boundary, whatever its snapshot or an incoming commit holds there (as
  implemented): `restore` of a folder (or `.`), `nipa restore --source`,
  `shelve`/unshelve, `update`/`switch`/sparse changes (full and delta
  syncs, clone and `init` batches), merge, revert, shelf apply and conflict
  resolution skip (or refuse, for an explicit path) the tracked paths there.
  An update that modifies, adds or deletes such a path still records the
  commit's rows in the parent's snapshot, but leaves the nested copy's
  files alone and saves no fingerprint for them; `status` keeps listing a
  tracked path inside a boundary as missing until `nipa add <dir>` stages
  its deletion, and a deleted one simply leaves the snapshot. So the
  commit a parent's `add` + push produces (the paths under
  `third_party/engine` deleted) never deletes the nested copy's files on
  another machine. A merge, revert or shelf apply keeps ours on such a
  path (no write, no conflict, nothing staged), except a clean deletion,
  which is staged without touching the disk. A sync (clone, `init`,
  update, switch, sparse change, merge fast-forward/abort, revert) takes
  the declared paths from the *target* tree's `.nipaexternals`, not the one
  on disk (absent on a clone, stale when the incoming commit adds, changes
  or removes the file): a commit that declares `vendor/engine` and still
  tracks files there never has them written by a clone, whatever the batch
  order. A target that stops declaring a path makes it the parent's again:
  its tracked files are written back unless a nested `.nipa/config` is
  there. A target file that does not parse declares nothing (a warning,
  the sync goes on);
- the parent may not track files at or below an external path: `nipa
  externals add` refuses when `TracksUnder(path)` is true, and a sync that
  meets such a tree skips that external with an error (the server refuses
  writes there too, 4.9.1).

#### 4.2.1 Re-rooted externals (`root=`)

`vendor/physics ../physics commit=... root=src` puts the external's
`src/` folder at `vendor/physics/`, so `src/solver.cpp` is on disk at
`vendor/physics/solver.cpp`.

- **Where the mapping lives.** The nested `.nipa/config` gains
  `root: "src"`. Everything that talks to the server or the local database
  keeps *server* paths (`/src/solver.cpp`): the manifest request (sparse
  set = `root`, or `root/<p>` for each `sparse=` prefix), `files` /
  `tree_nodes` rows, the `synced_tree` record, chunk scopes, push requests,
  locks, `log`/`blame` paths. Only the working-copy boundary translates:
  one mapper (`domain.WorkingRoot`: `ToDisk(serverPath)` strips the prefix,
  `ToServer(diskPath)` adds it) used by materialize/direct writes,
  `removeLeftFiles`, the write guard (`checkWorkingPath`), status walk and
  index, staging (`add`/`remove`/`restore`), shelve, conflicts and the
  daemon's file listing. A clone without `root` uses the identity mapper,
  so existing code paths behave exactly as before.
- **What the server sees.** A re-rooted copy is a sparse checkout of
  `root`: pushes send `base_commit_id` and paths under `root`, which the
  server already accepts from sparse clones. No server or proto change.
- **Limits, same as sparse clones today.** `merge` and `revert` refuse
  (they need a full checkout). Inside the re-rooted copy you edit and
  push; merges happen in a full clone or through an MR. Files of the
  project outside `root` are not visible, and paths a command prints are
  disk paths with a `(src/...)` hint where it helps (`log`, `lock`).
- **Old clients must not open it.** An older nipa ignores the unknown
  `root` config field and would read every file as missing (and a push
  would delete them). So `root` is stored where an old client refuses to
  go: a localrepo format step (`upgradeSteps`, version 2) adds a
  one-row table `working_root(prefix TEXT NOT NULL)`, and `.nipa/config`'s
  `root` is just a copy for display. Any clone opened by the new client is
  upgraded to version 2 and then refused by older clients ("newer than
  this nipa supports"). That is the existing rule for every format step.
  Accepted (2026-12-19): Nipa has no users yet, so no old client is in the
  field to be locked out (section 10).
- **`nipa clone --root <path>`** exposes the same thing outside externals
  (useful on its own, e.g. checking out only `engine/` of a monorepo as
  the working copy root).
- **As implemented (phase 1a′, `nipa clone --root`).** Deviations and
  details:
  - The mapper is `clientDomain.WorkingRoot` (client domain, not the server
    one). It is found by folder through a process-wide registry that
    `LocalRepo.Init` fills from the `working_root` row
    (`SetWorkingRoot`/`WorkingRootOf`), so the usecases need no new
    parameter; an unregistered folder maps with the identity.
  - `working_root` has `id INTEGER PRIMARY KEY CHECK (id = 1)` besides
    `prefix`, so it can hold one row at most and be upserted.
  - Public usecase results (status, diff, conflicts, push plan, shelf
    entries, blobs) are disk paths; a server path outside the root is shown
    as `/docs/x`. Lock output shows `solver.cpp (src/solver.cpp)` in the
    CLI; lock JSON and `ProxyListFileLocks` stay server paths. The
    daemon's `LockStatus` maps `LockPath` to the working copy like `Path`
    (clients match folder locks against working-copy paths); a folder lock
    above the root is `""`, the whole working copy. `log` prints no file
    paths, so it has no hint.
  - Declared externals are off inside a re-rooted copy (its
    `.nipaexternals` would be the project root's, outside the root), and so
    is provenance (`.nipaprovenance` lives at the project root):
    `provenance set`/`init`/`show` refuse (the CLI opens the clone first,
    so its root is known), `SaveProvenance` never writes there, other
    reads see none. Nested `.nipa` folders still
    bound it.
  - `nipa init` (adopt) has no `--root`: adopting a folder as a re-rooted
    copy is not supported.
  - `StatusResponse.root` (daemon proto, additive field 14) carries the
    root to GUIs.
  - Server messages that name project paths are shown with working-copy
    paths: the error of the push commit RPC and of lock/unlock
    (`serverMessageInRoot`) drops `<root>/` where it starts a word
    (``binary file "a.bin" requires a lock; run `nipa lock a.bin` first``).
    Client messages map through `displayPath` (a staged file missing or not
    a regular file, hash and diff read errors, blame limits, a file that
    changed while restored). Left as project paths on purpose: integrity
    errors of a download (`content length mismatch`, `decode chunk`,
    `incomplete download`), a commit that holds a path as both file and
    folder (it names the damaged commit's paths), unsafe paths sent by the
    server, and server messages of other calls.

### 4.3 Parent-local state

`meta` key `externals_state` (JSON, like `merge_state`; no schema change,
no upgrade step):

```json
{"entries": {"third_party/engine": {"url": "...", "commit": "4fz1k9q2ab",
  "sparse": [], "applied_at": 1766000000}}}
```

It records what the last sync applied per path. That is how a sync tells
"the file changed this external" (apply it) from "the user changed the
external locally" (leave it, report it), and how it finds entries that
left the file (remove their nested copies, 4.5).

### 4.4 Commands

| Command | Effect |
|---|---|
| `nipa externals` / `nipa externals list [--json]` | Each external: path, URL, pin (commit/tag/branch or *floating*), checked-out commit, state (`ok`, `missing`, `moved`, `modified`, `not pinned`, `no access`, `error`). Cheap: reads each nested `.nipa/config` and `LoadCommit`, no hashing. `--status` adds each external's file status. |
| `nipa externals add <path> <url> [--branch b \| --tag t \| --commit id] [--float] [--root p] [--sparse a,b] [--optional]` | Validates, resolves the pin (default: the head commit of the branch, or the default branch), appends the line, stages `.nipaexternals`, clones the nested copy. |
| `nipa externals remove <path> [--keep-files]` | Removes the line and stages the file. Deletes the nested copy only when it is clean (no local changes, no shelves, no pending merge/revert); otherwise keeps it and says so. |
| `nipa externals sync [<path>...] [--force]` | Brings nested copies to the file's pins (what `update` runs, 4.5). |
| `nipa externals pin [<path>...]` | Writes each nested copy's checked-out commit as `commit=` (after you pushed inside the external and want the parent to use it), stages the file. Refuses a nested copy with a pending merge/revert. Because Nipa is centralized, any checked-out commit already exists on the server, so git's "pushed the parent but not the submodule" failure cannot happen. |
| `nipa externals bump [<path>...]` | For entries with `branch=`: resolve the branch head, set `commit=`, sync, stage. |

Every command that edits the file rewrites only the lines it touches, so
comments and order are kept.

### 4.5 How existing commands change

- **`nipa clone`**: after the parent clone, syncs externals. Default on,
  like svn; `--externals=none|default|all` (`default` skips `optional`
  entries, `all` includes them; `--no-externals` is `none`). Entries
  outside the parent's sparse set (`PrefixCovers`/`PrefixCanDescend`
  against `cfg.Sparse`) are skipped.
- **`nipa update` / `nipa switch` / `switch --tag`**: after the parent sync
  succeeds, run `externals sync` against the new tree's `.nipaexternals`
  (same `--externals` flag):
  - new entry → clone, unless it is `optional` and the mode is not `all`
    (listed as `optional, not checked out`);
  - an `optional` entry already checked out → synced like any other
    (checking it out once is the opt-in; `nipa externals remove
    --keep-line <path>` or deleting the folder drops it again);
  - pin changed since `externals_state` → nested `switch --commit` (or
    `switch <branch>` / `--tag` for floating/tag entries), refused per
    external on overwritten local changes exactly like a normal update
    (`OverwrittenPaths`), `--force` overwrites;
  - floating entry → nested `update` (one `GetBranchByName` round trip
    when already up to date, the existing fast path);
  - the nested copy was moved by the user (its commit differs from
    `externals_state` but the file did not change) → left alone, reported
    as `moved`;
  - entry removed → nested copy deleted if clean, else kept and reported.

  The parent's own "Already up to date." fast path stays a single RPC when
  the parent did not move; the externals check then reads local state only,
  plus one RPC per floating external.
- **`nipa status`**: an `Externals:` section listing every external not
  `ok` (the `list` states); `--externals` runs a full status inside each.
  JSON output (`output/status.go`) gains an `externals` array.
- **`nipa push`** in the parent: never contains external files (boundary).
  If the user changed `.nipaexternals` by hand, it is parsed before upload
  and a malformed file is refused client-side.
- **`nipa merge` / MR merges**: `.nipaexternals` merges as text with the
  existing diff3 engine. Independent lines merge, and two bumps of the same
  external conflict (resolved by editing the line or `nipa externals pin`
  after choosing). A smarter merge driver (pick the descendant when one pin
  is an ancestor of the other) is a later option.
- **`nipa diff` / `nipa log`**: the file diff shows the pin line. `nipa
  externals diff [<rev1> [<rev2>]]` lists each changed pin as `old..new`
  with the external's commit log between them (`GetCommitLog` on the
  external project).
- **`nipa gc`**: unchanged; each nested copy prunes its own cache.
  `nipa gc --externals` runs it in each.
- **`nipa tag -c`**: warns about unpinned externals (4.1).

#### 4.5.1 As implemented (phase 1b)

- Source of truth is the working `.nipaexternals` after the parent sync; a
  tracked file with local changes is used with a warning, a tracked file
  missing from disk stops that level (nothing is removed), an untracked one
  is used as is.
- `externals_state` entries also keep `tag`, `branch`, `float`, `root`,
  `optional`, `checked_out` (the commit the copy was left at; `moved` means
  the copy's commit differs from it while the pin did not change) and the
  last failure (`error`, `no_access`), so a cheap `list` can say `no access`.
  The pin of a pinned entry is its `commit=` only (`tag=`/`branch=` next to
  it are informational), of a tag-only one the tag, of a floating one the
  branch.
- Extra list states: `out of date` (the file's pin differs from the last
  applied one, e.g. after a failed sync) and `outside sparse`; `nipa status`
  lists every state but `ok` and `outside sparse`.
- Pinned entries are cloned straight at the commit (`Repo.CloneDetached`,
  one manifest fetch); a hex-hash pin clones the branch, then
  `switch --commit`s. A tag-only entry costs one `GetTagByName` per sync (it
  follows the tag if the tag moved), like a floating one costs one
  `GetBranchByName`; a `tag=` next to `commit=` is checked for drift only
  when the pin is applied.
- `add` records `branch=` (the given or default branch) with the resolved
  head commit so `bump` works out of the box; `add` of an optional entry
  checks it out (adding is the opt-in); `add` adopts a nested copy already
  at the path when it is of the same project.
- Editing commands (`add`, `remove`, `pin`, `bump`) are refused while the
  parent's HEAD is detached and inside a re-rooted copy. `pin` turns a
  floating entry into a pinned one (branch kept), fills `branch=` from a copy
  on a branch, and drops `tag=` when the copy is no longer at that tag;
  `bump` drops `tag=` too. `remove --keep-line` (4.5) is not implemented:
  deleting an optional external's folder drops it.
- Deleting a nested copy checks every working copy below it as well; an
  untracked file counts as a local change.
- A copy whose URL or root changed in the file is replaced when clean; one
  that never was applied and holds another project is refused.
- `nipa merge`/`revert` do not run the externals step (run `nipa externals
  sync`); `nipa switch` to the branch already checked out does not either.
- A mount point that is a symbolic link or junction (to a folder outside the
  working copy, to one inside it, or dangling) is refused: that external
  fails with `refusing to sync "<path>": "<path>" is a symbolic link` (a
  failed result, exit 1 like any other) before anything is read through it,
  so nothing is cloned, switched, updated, replaced (also when its URL or
  root changed) or recursed into there, and the copy behind it is not even
  opened (opening a local repository writes). `nipa externals add` refuses
  such a path before the line is written; `pin` and `list` report it the
  same way. Removal (the line left the file, `nipa externals remove`) only
  unlinks the link, never what it points at. A link on a folder above the
  mount point is refused for every command, as before.
- The client boundary matches declared paths ignoring case like the server
  (4.9.1): `boundary.Set` keys them by `domain.FoldPath`, so walks skip
  `Vendor/Ext` when `vendor/ext` is declared, `nipa add`/`lock`/`restore`
  refuse paths there and a push refuses a staged one before uploading,
  instead of a server rejection after the upload. Folding on every OS (not
  only on case-insensitive file systems) keeps the client's answer the same
  as the server's. The parser still compares entries exactly (`vendor/ext`
  and `Vendor/Ext/sub` are not an overlap error).
- Exit code: the parent's output and one line per external are printed,
  then `N externals not synced: ...` on stderr and exit 1.
- Daemon/MCP: see 4.8.1 (phase 1c).

### 4.6 Recursion and cycles

An external may have its own `.nipaexternals`; sync recurses depth-first
with a depth limit (8) and refuses a cycle, keyed by normalized
`(host, org, project, url path)` along the current chain. The same project
reached twice through different chains is allowed (two copies), and
`list` shows both.

### 4.7 Failure semantics

- The parent operation succeeds or fails on its own; externals are synced
  after it and never roll it back.
- Each external is synced independently. Failures (no read access, not
  logged in to its host in a non-interactive run, refused local changes,
  unknown commit) are collected and printed as one summary. The command
  then exits non-zero (`1 external not synced: art/shared: no permission`)
  so CI notices.
- Login: `MakeSureLoggedIn(nu.Host)` per distinct host, so a cross-server
  external prompts once per host interactively and fails cleanly with
  `NIPA_TOKEN_FILE`/no TTY.
- Concurrency: the parent's shared `.nipa/lock` is held as today, and each
  nested operation takes its own repository's lock. Externals sync one at a
  time by default (each already downloads in parallel); a
  `externalsWorkers` client config can raise it later.

### 4.8 Daemon, desktop and plugins

- Daemon: the parent root's watcher respects the boundary. A nested copy
  is a separate root the daemon can register like any other. New bridge
  calls: `ListExternals(root)` (the `list` data) and
  `SyncExternals(root, paths, force)` (an operation through the
  coordinator, with progress per external). `Status` grows the externals
  array.
- Desktop: an "Externals" group in the Changes view (path, pin, state,
  *Open as repository*, *Sync*, *Pin current*). New strings land in every
  `frontend/src/i18n/locales/*.json`.
- Unity/Godot/VS Code: nothing required. The Unity plugin benefits directly
  (an external under `Packages/` is an embedded package). Plugins resolve
  their repo through the daemon, which finds the nested root for files
  inside an external (`FindRepoRootFrom` already stops at the nearest
  `.nipa/config`).

#### 4.8.1 As implemented (phase 1c)

- Daemon RPCs: `ListExternals(root, status)`, `SyncExternals(root, paths,
  force, mode)` and, beyond 4.8, the edit calls `AddExternal`,
  `RemoveExternal`, `PinExternals`, `BumpExternals` (the CLI commands'
  options). Syncs/add/bump are operations through the coordinator's
  exclusive slot with an `external` `OpEvent` per external; remove/pin are
  unary under the exclusive slot. Results are `ExternalsOutcome` (every
  external's result, `failed`, the CLI's summary line as `error`); a failed
  external is never an RPC failure. The JSON bridge needs no change (it
  exposes every RPC from the service descriptor).
- The daemon's `Update`, `Switch` (which also takes `commit` now) and `Clone`
  run the externals step like the CLI, mode from the request's `externals`
  field (default `default`), and return its outcome in `SyncResult.externals`.
  The parent `Update` stays forced (GUIs confirm through `SyncPlan`), but the
  nested syncs do not force: a nested copy with local changes is a failed
  result; `SyncExternals{force}` overwrites.
- `Status.externals` lists the not-`ok` externals (cheap list, `outside
  sparse` left out); a root without `.nipaexternals` costs one stat.
- One externals usecase per daemon (`Options.Externals`), built by the same
  `cmd/nipa/externals.go` factory as the CLI's, with non-prompting auth.
- MCP: read-only `nipa_externals` (the list data); `nipa_switch` takes
  `commit`. `nipa_update` and `nipa_switch` run the externals step like the
  CLI: `externals` argument (`default`/`all`/`none`, the daemon's mode
  field), `force` passed on to the nested copies as `nipa update --force`
  does, the outcome in the result's `externals` (the `ExternalsOutcome`
  shape); a failed external never fails the tool.
- Edit (desktop/daemon only, no CLI subcommand): the usecase
  `Externals.Edit(root, ExternalAddRequest, opts)` rewrites an existing
  entry's line in place (`externals.File.Set`; the path is the key, unknown
  options kept), resolving the version like `add` (a tag to its commit, a
  branch to its head unless `float`; a tag together with its commit is kept
  as written, so "keep the current version" round-trips; `float` with a
  commit or tag is refused), stages `.nipaexternals` and syncs that one
  external in the default mode (a copy whose URL or `root=` changed is
  replaced when clean; an optional one not checked out stays out). Daemon
  RPC `EditExternal` (an operation with `external` events, like
  `AddExternal`). A refused edit leaves the file untouched.
- Browsing for the desktop pickers (server-addressed like `RemoteBranches`,
  no clone needed): `RemoteTags` (`ListTags`, paged by the server's
  cursor) and `RemoteCommits` (`GetCommitLog` of a branch, paged by start
  commit); `RemoteTree` takes a branch or a commit id and reports
  `has_externals` when the listed folder holds a `.nipaexternals` file.
- Desktop: the Externals tab with project/version/folder pickers, Edit and
  Change version (see `DESKTOP.md`).

### 4.9 Server awareness (phase 2)

All additive; the free and enterprise servers share it through
`internal/externals` and the usecases (no `ee/` imports).

- **Push validation** (`usecase` push path, both `nipad` and `nipad-ee`):
  when a push writes `/.nipaexternals`, parse it and refuse a malformed
  file (user error naming the line). For every push, refuse a written path
  covered by a declared external path of the new tree. The cost follows the
  change: touched paths × declared prefixes, plus one small file read when
  the file itself is not in the push (only when the root listing says
  it exists). This protects against old clients and hand-made pushes.
- **Web UI tree** (`browser.go`): when listing a folder, the externals
  declared directly under it (parsed from the commit's root file) appear as
  entries of a new kind `external` with the target and pin. A same-server
  target links to `/<org>/<project>/tree/<commit>`, an off-server one shows
  the URL. The REST entry gains an optional `kind`/`external` field (old
  SPA builds ignore it); keep `web/src/api/endpoints.ts` in sync.
- **MR / commit diffs**: a change to `.nipaexternals` is also rendered as
  pin bumps (`engine 4fz1k9q2..9kk20xq1 (12 commits)`), with the commit
  list only when the viewer can read the target project (PBAC check on the
  target; otherwise just the ids). No access to the target never fails the
  diff.
- **Webhooks** (optional): `push` payloads gain `externals_changed` with
  `{path, old, new}` so CI can react to a bump.
- No new REST routes are strictly needed for the above. Any added route
  gets a maintenance class (`testdata/maintenance_routes.golden`), any
  gRPC method an entry in `maintenance_classes.go`.

#### 4.9.1 As implemented (phase 2 step 1: push validation, webhook field)

- **Where.** `usecase.checkExternals` (`internal/usecase/push_externals.go`)
  runs right after `buildNewTree` and before the repository write, so a
  refusal writes nothing. Both servers get it from the shared usecase layer.
  Checked: pushes (`Push.Push`, unary and streamed) and MR merges with the
  `merge`, `squash` and `rebase` strategies (every replayed rebase commit is
  checked); a fast-forward lands commits that were pushed, hence checked,
  already. Not checked: `nipa import git`. An import replays history written
  outside Nipa, a refusal would make that repository unimportable at that
  commit forever (history cannot be edited), and clients already treat such
  a tree safely (a file that does not parse declares nothing; an external
  over tracked files is skipped with an error).
- **What.** The `.nipaexternals` of the *new* root decides: the pushed file
  when the change writes it, else the base tree's, none when the change
  removes it. A pushed file that does not parse (any `*externals.ParseError`,
  conflict markers included) refuses the change with the parser's message,
  `.nipaexternals:<line>: <msg>`; warnings (unknown options) do not. A pushed
  file over 64 KiB (`MaxExternalsFileSize`, by its declared size or by its
  decoded content) is refused. A *stored* file that does not parse or is
  over the cap (only possible from before this check) declares nothing, like
  on the client, so it never blocks unrelated pushes. Every written path at
  or below a declared path (`domain.PrefixCovers` semantics: `vendor/extfoo`
  is not inside `vendor/ext`), compared **ignoring case** (`domain.FoldPath`:
  `strings.EqualFold` per path with simple Unicode folding, so `Vendor/Ext/x`
  is inside `vendor/ext`, which on a case-insensitive file system is the same
  folder; the client boundary folds alike, 4.5.1) refuses the change with
  `path "<p>" is inside external "<ext>" declared in .nipaexternals` (up to
  10 named, then `(+N more)`). Removals are never refused, so the parent can
  always stop tracking files under an external, and removing the file frees
  its paths in the same push. A push is a user error (gRPC
  `InvalidArgument`, printed as is by every client); a merge is a conflict
  (`FailedPrecondition`) prefixed `cannot merge:` (and the replayed commit
  for a rebase).
- **Cost.** The tree build reads the root listing anyway; it notes the
  root's `.nipaexternals` entry and whether the change writes or removes it.
  A tree without the file sends **no extra statement** (the push cost pins,
  `TestApplyPush_OneFilePushCost` and friends, are unchanged). With the file
  in the base tree and not touched, one chunk list read
  (`ListChunksByFiles`, a `ContentChunkListByContents` on a cold cache) and
  the file's chunk reads, skipped for a push that only removes; with the
  file in the push, only its chunk reads (no prefetch for a one-chunk file).
  Then one set lookup per ancestor of each written path, whatever the number
  of externals (`TestApplyPush_ExternalsFileCost`).
- **Reading the bytes.** Pushed chunks are stored and recorded before the
  push call in every upload mode (direct confirm, proxy bundles with
  receipts), so they are read through the pack-aware `ProjectChunkReader`
  (`Push.WithContentReader`, wired in `serverapp`), never the raw store, and
  decoded with the row's encoding. A text-merged `.nipaexternals` (both
  sides edited it) is stored by the merge but recorded only with the commit,
  so the merge keeps its content in memory (`mergeState.texts`) and the
  check reads that.
- **Webhook.** A push that writes or removes the file adds
  `externals_changed: [{path, url, old, new}]` to its `push` change (old
  empty when added, new empty when removed; each is the commit pin, else
  `tag=<name>`, `branch=<name>` for a floating entry or `head`). It is
  computed after the commit, only for such pushes (one extra read of the old
  file); a URL change counts, comment and option-only edits do not.
  `docs/WEBHOOKS.md`.

#### 4.9.2 As implemented (phase 2 step 2: web tree, pin changes in diffs)

- **Tree listing.** `GET …/tree` (not `?recursive=1`) goes through
  `Branch.TreeListing` (`internal/usecase/browser_externals.go`), which
  parses the listed commit's root `.nipaexternals` and returns the
  externals declared *directly* in the listed folder. The parent boundary
  rule keeps their folders out of the tree, so they are added as entries of
  `type: "external"`, `kind: "external"` with an `external` object, sorted
  with the directories; a folder the parent still tracks at a declared path
  (only possible from before the push check) keeps its `type` and gains
  `kind`/`external`. `external` is `{path, url, commit?, tag?, branch?,
  float?, root?, optional?}` as written, plus `project` (`org/project`),
  `rev`, `target_path` and `pin_not_found` only when the URL names a project of this server
  that the caller can read (`ResolveBySlug` + `HasProjectAccess(read)`, the
  check the browser itself uses). `rev` is the commit pin (a hex pin
  resolved to its id), the commit of a followed tag, the branch of a
  floating entry, or empty (default branch); a commit pin that is not a
  commit of the target gives no `rev` and `pin_not_found: true`, and the SPA
  shows it as text rather than linking another revision. `target_path` is
  `root=`, else the URL path. A missing or unreadable target shows only what the file
  already says, so the listing never confirms that a project exists.
- **This server.** Relative URLs (`/org/project`, `../project`, resolved
  against the parent's org) always; an absolute URL when its host is the
  one the request reached (`Host`) or a host of `PUBLIC_BASE_URL` /
  `EMAIL_BASE_URL` (`Config.PublicHosts`, `Branch.WithServerHosts`).
- **Paths inside an external.** A listed path at or below a declared
  external answers 200 with the tracked entries (normally none) and a
  top-level `external` whose `sub_path` is the rest of the path, instead of
  404; the SPA shows a banner pointing into the target project.
- **Visibility.** A caller who cannot read `.nipaexternals` sees no
  externals; a declared path the caller may neither read nor descend into
  is left out (path rules of the parent apply to the mount path).
- **Cost.** Without the file the statements are exactly `TreeAt`'s: a
  sub-folder listing reads the root listing it walks through anyway
  (`ListTreeEntries` instead of `GetTreeChildByName`, the same
  `TreeListingGet`, or a tree cache hit), a root listing already carries
  the file. With the file, one `ListChunksByFiles` for a sub-folder listing
  and the file's chunk reads (pack-aware `ProjectChunkReader`), skipped once
  that content was parsed (a per-process cache of 256 parsed files keyed by
  content hash and encoding; contents never change). Then one project
  lookup per distinct target of the externals in the folder. Pinned by
  `TestTreeListing_ExternalsCost` (cold and with the tree cache).
- **Diffs.** `GET …/commits/{commit}/diff` and `GET …/merge-requests/{id}/diff`
  gain `externals_changed: [{path, url, old, new, project?, commits?,
  commits_truncated?}]` when the diff changes the root `.nipaexternals`
  (the webhook shape, 4.9.1, from the same `diffExternals`). It is computed
  from the diff the caller already gets (`Branch.ExternalsChanges`): the
  file's old/new contents the diff loaded are parsed, so a diff without the
  file costs nothing and a caller who cannot read the file gets no list.
  `project` follows the tree rule; `old_commit`/`new_commit` are the commit
  pins as ids of that project (a hex pin resolved; `old_commit` only when the
  URL did not change, the old pin belonging to the old target), and the SPA
  links pins only through them. `commits` (newest first, at most 50,
  `commits_truncated` beyond) is the target's first-parent log from the new
  pin back to the old one (`CommitLogUntil`), only when the caller can read
  the target, both sides are commit pins of the same URL and the new commit
  descends from the old one (a downgrade or an unrelated commit lists
  nothing; a truncated list cannot tell). Otherwise only the two pins.
  Pin changes never fail the diff: lookup errors only log.
- **SPA.** `components/repo/Externals.tsx`: tree rows with a submodule icon,
  the target link (`/<org>/<project>/tree/<rev>/<target_path>`) or the URL
  as text, and the pin; `ExternalBanner` on a path inside an external; an
  "Externals" box above the file changes of the commit, compare and merge
  request pages (`path: old → new`, the commit list when present).

---

## 5. ACL, locks, sparse and storage

- **Read rules** apply per project with the user's own identity: an
  external you cannot read is reported `no access`, and the parent still
  works. The external's own path rules (and the URL sparse prefix) apply
  inside it as usual.
- **Locks** are per project. Locking `third_party/engine/hero.fbx` happens
  in the external (`cd` there). Forwarding path commands (`lock`, `unlock`,
  `log`, `blame`, `diff`) from the parent to the nested copy that owns the
  path is a phase 3 convenience.
- **Sparse**: the parent's sparse set decides *whether* an external is
  synced. The entry's `sparse=` (plus URL path) decides what it
  materializes. Inside the external, `nipa sparse-checkout` works as
  usual, and a later sync keeps that local set unless the file's
  `sparse=` changed (detected through `externals_state`).
- **Storage**: no dedup across projects. Chunks are per project on the
  server and each nested copy has its own object cache, which matches how
  quota and BYO storage are accounted.

---

## 6. Local and wire formats touched

| What | Change | Compatibility |
|---|---|---|
| `.nipaexternals` | new tracked file | plain text for anyone not aware |
| `.nipa/config` `head.kind` | new value `commit` | old clients treat any `head` as detached and sync the pinned commit; only their messages say "tag" |
| `meta.externals_state` | new key | ignored by old clients |
| `.nipa/config` `root` + localrepo format v2 (`working_root` table) | re-rooted copies (4.2.1) | old clients refuse every clone upgraded to v2 ("newer than this nipa supports") |
| Proto (server) | none in phase 1 | — |
| Daemon proto | `ListExternals`, `SyncExternals`, `Status.externals` (additive) | old desktop builds ignore them |
| REST tree entry | optional `kind`/`external` (phase 2), entry `type: "external"`, `TreeResponse.external` | additive (old SPA builds show such an entry as a file link) |
| REST diffs | optional `externals_changed` on commit and MR diffs (phase 2) | additive |

One localrepo `upgradeSteps` entry (v2, for `root`); no server migration
in phase 1 or 2.

## 7. Compatibility with older clients

Nipa has no users yet (2026-12-19), so these notes say what an older build
would do, not a constraint the design works around.


- An old client cloning a parent gets the file and no external folder. Its
  `status` shows nothing unusual. If someone manually clones the external
  into the path, the old client's walk would list those files as untracked,
  and a careless `add .` could push them. The server refuses that push
  (4.9.1) with `path "..." is inside external "..." declared in
  .nipaexternals`, which an old client prints like any other push error; it
  also refuses a malformed `.nipaexternals` an old client would push
  unchecked. The same holds for a new client whose copy does not see the
  declaration (a sparse copy without the root file, a re-rooted copy).
- An old client inside a nested external (detached at `commit`) can
  `status`, `update` (re-syncs the same commit) and `switch <branch>`.
  `push` is refused with a "detached at tag" message, which is wrong in
  wording but right in behaviour.
- Once the new client has opened a clone, the clone is at localrepo format
  v2 and older clients refuse it (needed so a re-rooted copy is never
  misread, 4.2.1).

## 8. Testing

- `internal/externals`: parser/formatter table tests and a fuzz test
  (round trip keeps comments and order; rejects overlap, `..`, `.nipa`,
  conflict markers; relative URL resolution), ≥ 90%.
- Client usecases (hand-written stubs, as the other client usecases):
  orchestration states (new, changed, moved, removed, floating, tag drift),
  failure collection, recursion depth and cycles, sparse gating, boundary
  skipping in every walk (status, add, sweep, push scan, adopt), the daemon
  watcher filter. New code ≥ 80% (repo rule).
- `nipa switch --commit` and `HeadKindCommit` wording.
- Re-rooting: the `WorkingRoot` mapper (table tests, identity mapper
  unchanged behaviour), clone/update/status/add/push/shelve/restore in a
  re-rooted copy end to end against a stub server, merge/revert refusals,
  and the upgrade step through the existing `TestUpgrade_*` harness
  (fresh schema equals upgraded schema, old data, concurrency, crash,
  newer version refused).
- Optional entries: skipped by `default`, fetched by `all`, kept in sync
  once checked out. Floating: `branch=` without `commit=`/`float` is a
  parse error.
- Ginkgo client e2e (`tests/`, free and ee): parent + two external projects;
  clone with externals, bump inside the external then `pin` + push in the
  parent, second user `update`s and gets the new pin, local changes
  refused/forced, external without read access, cross-host URL (a second
  server in the suite or a host alias), removal clean/dirty, merge of two
  independent bumps, a conflicting bump.
- Phase 2: push validation usecase tests (gomock), REST tree entry and MR
  diff rendering, `npm test` for the web view, maintenance golden.

## 9. Work breakdown

| Phase | Scope | Size |
|---|---|---|
| 1a | `internal/externals` (parse/format/resolve); `HeadKindCommit` + `nipa switch --commit`; boundary rule in all walks and the daemon watcher | M |
| 1a' | Re-rooting: `WorkingRoot` mapper through every working-copy path, localrepo format v2, `nipa clone --root` | L |
| 1b | `usecase/externals.go` orchestrator + `nipa externals` commands; clone/update/switch/status/tag integration; `externals_state` | L |
| 1c | Daemon bridge calls + desktop Externals group + i18n; docs (`CLIENT_GUIDE.md`, `internals/client.md`, `DAEMON.md`) | M |
| 2 | Server push validation, web tree entries, MR pin rendering, optional webhook field | M |
| 3 | Path-command forwarding, `externals diff` | S–M each |

## 10. Decisions (2026-12-19)

| Question | Decision |
|---|---|
| Fetch externals on clone/update? | Yes by default, with a per-entry `optional` keyword; optional entries sync only with `--externals=all` (or once checked out). |
| Floating entries? | Allowed only with the explicit `float` keyword (`--float`); a warning on `nipa tag -c`. |
| Re-rooting a sub-folder? | **In v1**, via `root=` (4.2.1). The URL path keeps its sparse meaning. |
| Compatibility cost of re-rooting | Accepted: localrepo format v2 for every clone the new client opens; older clients refuse them. No users yet, so this costs nothing. |
| `nipa status` default | Cheap pin/checkout states; `--externals` for a full status inside each. |
| Git import of submodules | Keep skipping them (listed in the summary as today). |
| Two bumps of the same external in a merge | Plain text conflict in v1; no smart merge driver. |

## 11. Later options

1. **Server-side composition (option C)** for CI and the web: a read-only
   "composed manifest" built from the file would let a build agent fetch
   parent + externals in one stream. It needs cross-project chunk scopes, so
   it is its own design.
2. **Git import mapping** of `.gitmodules` when the submodule repository
   was imported too (needs a git-sha to Nipa-commit mapping).
3. **Smart merge** of `.nipaexternals`: when both sides bumped the same
   external and one pin descends from the other, take the descendant.
