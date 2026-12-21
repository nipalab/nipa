# VS Code extension

`plugins/vscode` (Apache 2.0) puts Nipa into VS Code's Source Control view. It
is for programmers: the people who edit text in VS Code, for example in
monorepo teams, Godot and Unity projects, and Unreal projects (which have no
engine plugin). Artists keep using the desktop app and the engine plugins.

## Shape

The extension is a thin TypeScript client of the daemon's JSON bridge
(`POST /v1/<Method>`, NDJSON streams; see `docs/DAEMON.md`). It has no gRPC
code and holds no server credentials: the daemon owns the session.

| Module | Role |
|---|---|
| `src/daemon/endpoint.ts` | `daemon.json` path (`os.UserConfigDir` rules) and parsing |
| `src/daemon/connector.ts` | attach (pid alive + `Ping`) or start `nipa serve` detached; CLI from `nipa.path` → `NIPA_BIN` → `PATH` |
| `src/daemon/client.ts` | unary JSON and NDJSON stream calls with the `x-nipa-daemon-token` header; `DaemonError` carries status, gRPC code and maintenance info |
| `src/daemon/session.ts` | one shared connection, `reconnect(stale)` after the daemon went away |
| `src/daemon/ops.ts` | `OpEvent` streams to a result or a failure, `ReadBlob` assembly |
| `src/scm/repository.ts` | one `SourceControl` per clone: groups, push/update, quick diff, lock states, `WatchChanges` loop |
| `src/scm/model.ts` | clone discovery and the `FileDecorationProvider` |
| `src/scm/snapshot.ts` | `nipa-blob:` documents (`ReadBlob` source `snapshot`) |
| `src/scm/commands.ts` | command handlers, the branch/tag picker, resolving the clone and files a command is for |
| `src/scm/blame.ts` | blame annotations as editor decorations |
| `src/scm/helpers.ts` | pure helpers: `nipa://` links, lock coverage, conflict markers, blame labels, maintenance note |

Only stable VS Code APIs are used:

- `scm.createSourceControl` and resource groups, `inputBox`,
  `quickDiffProvider` and `statusBarCommands`
- `registerFileDecorationProvider` and `registerTextDocumentContentProvider`
- `scm/*` menus

## Behaviour

- **Discovery:** each workspace folder is searched upward through 32 parents
  for `.nipa/config`, and `**/.nipa/config` finds nested clones. A file
  belongs to the deepest clone that contains it. The extension contributes a
  `files.exclude` default for `**/.nipa` so the metadata folder is hidden in
  the Explorer like `.git`; user or workspace `files.exclude` settings can
  override it. Discovery calls `workspace.findFiles("**/.nipa/config", null,
  50)` (`null` bypasses `files.exclude`) and filters `node_modules` paths
  itself so nested clones are still found with the default in place.
- **Watching:** `WatchRepo` is sent on open and again after a reconnect or an
  `is not watched` answer. The extension never calls `UnwatchRepo`: unwatching
  is not reference-counted, so it would also stop the desktop app's watch.
- **Status:** status refreshes on `WatchChanges` notices (debounced 300 ms).
  An empty notice means an operation ran, which also re-reads open snapshot
  documents. `nipa.refresh` (**Refresh Status** in the Source Control title)
  re-reads status, conflicts, snapshot documents and lock states on demand.
  The Update button is only in the status bar (with the incoming commit
  count), not in the Source Control title. Status `warnings` (for example a
  malformed `.nipaexternals`) show as a status-bar warning item with every
  warning in its tooltip and the output channel; a re-rooted clone
  (`status.root`) adds `root <folder>/` to the branch tooltip.
- **Groups:** staged paths are `added` or `modified`, depending on `added`;
  `deleted` paths are staged deletions. Unstaged changes are `modified`,
  `missing` (shown as deleted) and `untracked`. Conflicts are marked resolved
  from `resolved`.
- **Detached heads:** `StatusHead` `tag` and `commit` both show as detached
  in the status bar (`$(tag)` / `$(git-commit)` with the tag or commit id);
  the push input is disabled and push is refused until a branch is checked
  out.
- **Quick diff:** every tracked file under the clone gets a snapshot URI;
  untracked and newly added files get none. When `ReadBlob` fails, the
  snapshot document falls back to the working file, so the gutter shows no
  change rather than a whole-file addition. Binaries read as empty.
- **Push:**
  - It refuses while HEAD is detached at a tag or commit, and requires a
    message.
  - With nothing staged, it offers to stage the tracked changes.
  - It gathers `PushPlan` warnings (asset violations, broken references,
    plan warnings) and `LockStatus` `theirs`/`needed` states of staged files.
    Any warning asks "Push Anyway".
  - Operations are never retried after a connection error.
- **Ignore:** `nipa.addToIgnore` and `nipa.addToLocalIgnore` appear for
  untracked and staged-added Source Control rows and for files and folders in
  the Explorer and editor tab. Targets are resolved through the deepest clone
  and `stat`ed for the folder flag (`.nipaignore`, `.nipa/ignore` and `.nipa/`
  are skipped). The daemon's `IgnorePaths` RPC writes `/path` or `/dir/`;
  staged-added paths under the targets are unstaged with `Stage{unstage}`,
  then status and snapshot documents refresh and a notification reports how
  many rules were added (`Added N rules to ...` or `Already in ...`).
- **Locks:** lock states are fetched every `nipa.lockRefreshSeconds`, and
  after operations, only while there are changes. Failures (offline,
  signed out) clear them and are only logged.
- **Maintenance:** a maintenance refusal shows the server message plus the
  estimated end.

## Tests

- `npm test` (vitest, 80% gate) runs against a fake `vscode` module
  (`test/fakes/vscode.ts`) and a fake JSON bridge over real HTTP
  (`test/fakes/daemon.ts`).
- `test/integration.test.ts` starts a real `nipa serve` when
  `NIPA_VSCODE_DAEMON_BIN` is set, as CI does.
- `make vscode-test` / `make vscode-pack` and
  `.github/workflows/vscode-extension.yml` run them.

## Phase 2

- **Blame:** `BlameController` asks `Blame` (working file, so unpushed lines
  are marked) for each visible, saved file in a clone while `nipa.blame` is
  on.
  - It draws a fixed-width `before` decoration with the author and age once
    per run of lines, "Not pushed" for local lines and "Older" past the
    history read.
  - The hover card shows the commit and links to
    `nipa://.../commits/<id>`.
  - Results are cached per file and dropped on save and on every status
    change of the clone. Edits clear the annotations until the next save.
- **Locks:** Lock sends `ProxyLockFile` with the clone's branch; the server
  maps the default branch to a mainline lock (legacy). `LockStatus.lock_scope`
  `"global"` (the default) applies every lock on every branch and the server
  ignores the branch; `"branch"` or a missing field (older daemon) keeps the
  legacy per-branch rule in `inScope`. Unlock and Ask to Release read
  `LockStatus.locks` and pick the most specific covering lock (exact path or
  folder prefix, the same rule as `domain.PrefixCovers`).
  - Unlock takes your own lock first. Someone else's lock is only released
    for project admins (`can_release_any`) after a confirmation.
  - Each changed binary in the `needed` or `theirs` state gets one warning
    (with Lock or Ask to Release) until its state changes. Warnings are
    skipped during the push check and when `nipa.lockWarnings` is off.
- **Conflicts:** `Conflicts` is loaded while status lists conflicts.
  - Rows are `conflict-text`, `conflict-other` or `resolved`.
  - The sides follow `usecase.ConflictSides`: revisions for a merge or
    revert; snapshot and `shelf` for a shelf apply. They open as
    `nipa-blob:` documents.
  - Mark as Resolved (`ResolveConflict` `working`) refuses a dirty document
    and a file that still has `<<<<<<<`/`>>>>>>>` lines. Take Mine and Take
    Theirs map to `ours` and `theirs`.
- **Switch and update:**
  - The branch item in the status bar opens a picker of branches and tags
    (`ProxyBranchList`/`ProxyTagList`, keyset pages of 100, at most 10
    pages each).
  - Before `Switch` or `Update`, `SyncPlan` names the local changes the
    operation would replace. "Shelve and Continue" runs `ShelveCreate` with
    exactly those paths. A failed check fails closed: a modal names the
    error and only "Continue Anyway" runs the operation (Cancel, or a
    repository disposed meanwhile, does not).
  - `Update` while detached reports the tag or commit it updated rather than
    the configured branch. Both operations run the daemon's externals step;
    a failing `SyncResult.externals` (`failed` or `error`) shows a warning
    with each failed external and logs its warnings/errors, without turning
    the operation's success into a failure.
- **Activity:** `WatchEvents` adds incoming commits to the Update button and
  shows the strictest active maintenance window in the status bar. A string
  `error` field on a streamed message is data, not a stream failure; only an
  `error` object is.
- **Links:** "Open in Nipa Desktop" and "Copy nipa:// Link" build
  `nipa://<host>/<org>/<project>/file/<path>` like the desktop `FileLink`
  (`?server=` only when the scheme differs from the loopback=http,
  else https default).

Not covered yet: continuing or aborting a pending merge or revert from VS
Code (the CLI and the desktop app do it), applying or listing shelves, team
notifications, editing the ignore rule files directly, importing `.gitignore`
and generated-folder ignore suggestions (the desktop app has them).

## Release

`.github/workflows/vscode-release.yml` runs on a `code-vX.Y.Z` tag (or by
hand with `tag`):

1. The tag, `plugins/vscode/package.json` and the first `CHANGELOG.md` heading
   must name the same version (`X.Y.Z`).
2. The extension tests run against a real `nipa serve` (`bin/nipa` built from
   the tag and passed as `NIPA_VSCODE_DAEMON_BIN`), then `make vscode-pack`
   builds `bin/nipa-X.Y.Z.vsix`. The workflow verifies the VSIX carries
   `extension/dist/extension.js` at version `X.Y.Z`, writes
   `nipa-X.Y.Z.vsix.sha256`, and uploads both.
3. The VSIX and checksum are attached to the GitHub release of the tag,
   created if missing with `--latest=false` so `releases/latest` stays on the
   desktop app; suffixed tags such as `code-v0.4.0-rc.1` become
   prereleases.
4. When the `VSCE_PAT` secret is set (a VS Code Marketplace personal access
   token for the `nipalab` publisher), the same VSIX is published with
   `vsce publish --skip-duplicate`. Only stable tags are published there;
   suffixed tags skip the Marketplace. Without the secret the job logs a
   notice and skips the publish.

Make a tag on a clean tree with `make release-vscode version=v0.3.0` (it
refuses a dirty tree, an existing tag, or a `package.json`/`CHANGELOG.md`
mismatch) and push it with `git push origin code-v0.3.0`. A failed run can
be repeated with *Run workflow* and the tag. Extension versions are
independent of the `v*` product versions: `code-v*` tags do not match the
`v*` release, Docker or deploy triggers or `git describe --match 'v*'`, so
they never leak into client, desktop, Docker or deploy builds.
