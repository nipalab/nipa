# Nipa Unity plugin

`com.nipalab.nipa` is a Unity Editor package that adds Nipa as a version
control provider: status overlays in the Project window, a Pending Changes
window and stage/restore/push/update from the editor. It talks to the local
`nipa serve` daemon through its JSON/HTTP bridge (`docs/DAEMON.md`), never to
the server or the CLI directly.

Requires Unity 2022.3 LTS or newer (also targeted at Unity 6), the `nipa` CLI
(0.1+ with the JSON bridge) and a Unity project inside a Nipa clone. The
project may be a subfolder of the clone.

## Install

Pick one. Whichever you use, afterwards open **Project Settings ›
Version Control** and set **Mode** to **Nipa**, and make sure `nipa` is
installed (the plugin starts the daemon when none is running; the binary is
resolved from the setting below, `NIPA_BIN`, then `PATH`).
`com.unity.nuget.newtonsoft-json` is pulled in as a dependency.

**Git URL** (recommended): **Window › Package Manager › + › Add package from
git URL**, or in `Packages/manifest.json`:

```json
"com.nipalab.nipa": "https://github.com/nipalab/nipa.git?path=/plugins/unity/com.nipalab.nipa#unity-vX.Y.Z"
```

Replace `unity-vX.Y.Z` with a tag from the
[releases page](https://github.com/nipalab/nipa/releases) (Unity releases are
the ones tagged `unity-v*`). If there is none yet, leave `#unity-vX.Y.Z` out:
Unity then takes the current default branch and locks that commit.

**Tarball:** download `com.nipalab.nipa-X.Y.Z.tgz` from the release, or build it
with `make unity-pack` (needs npm and Go), which writes
`bin/com.nipalab.nipa-<version>.tgz`; CI uploads the same file as the
`unity-package` artifact. Add it with **Package Manager › + › Add package from
tarball**.

**Local path** (development): **Add package from disk** and pick
`plugins/unity/com.nipalab.nipa/package.json`, or
`"com.nipalab.nipa": "file:../../plugins/unity/com.nipalab.nipa"`.

**OpenUPM:** not published yet.

## Project setup checker

**Window › Nipa › Pending Changes › Setup** (the tab shows the number of open
issues) checks the project and offers a **Fix** button for each:

- **Asset Serialization** must be *Force Text* (diffable, mergeable scenes and
  prefabs).
- **Meta files** must be visible (`Hidden Meta Files` is not allowed).
- **`.nipaignore`** at the clone root must exist and ignore `Library/`. When it
  is missing, Fix writes the Unity template (`Library/ Temp/ Logs/ Obj/
  Build/ Builds/ UserSettings/ MemoryCaptures/ *.csproj *.sln .vs/ .idea/`);
  when it exists without `Library/`, the missing template lines are appended.
  For a project in a clone subfolder the directory rules are prefixed with the
  subfolder (`games/hero/Library/`), because `.nipaignore` is rooted at the
  clone.
- **`.meta` warnings** (`MetaWarnings`) in the pending changes: missing or
  orphaned `.meta` files, changed GUIDs and `.meta` files (or their deletions)
  not staged with their asset. Unstaged ones get **Stage N files**, which
  stages exactly those paths; the same button sits under the `.meta` banner in
  the Changes tab. The others need a fix in Unity and are only listed.

The top of the tab shows the running daemon's version, the plugin version
(from the package) and the `nipa` binary the plugin would start (the setting,
then `NIPA_BIN`, then `PATH`; "not found" when there is none). The same line
shows in the window while it is disconnected.

## Signing in

The window shows who is signed in on the clone's server (`AccountStatus`);
the Version Control settings show the same. **Sign in...** (or **Switch
account...**) opens a window with two ways in:

- **Email and password** (`Login`). An account with two-factor
  authentication gets a second step for the code or a recovery code; after
  five wrong codes or when the challenge expires, it starts over with the
  password.
- **SSH key** (`LoginSSH`), with an optional email, key file and passphrase.
  Without a key file the daemon tries the configured key, the SSH agent and
  `~/.ssh`. The key file needs a full path (`~/` is expanded).

When the server refuses a call because the session is missing or expired
(401), the window shows a banner with **Sign in...**; background refreshes
never open a window or dialog. An operation you start yourself opens the
sign-in window and runs again once you are signed in; closing the window drops
it. Signing in elsewhere (`nipa login`, Nipa Desktop) clears the banner at the
next lock refresh.

The daemon keeps the session. The plugin never stores or logs a password,
passphrase or code, keeps them out of Unity's window serialization, and clears
the fields when they are sent.

## Using it

- **Overlays** in the Project window: orange modified, green staged/added, red
  conflict, purple deleted/missing, blue untracked. Folders show the
  aggregate of their content. An asset and its `.meta` share one icon.
- **Window › Nipa › Pending Changes**: Changes and Staged lists, Stage /
  Unstage / Restore, commit message with **Push**, **Update**, progress bar,
  `.meta` warnings banner, detached-head (tag or commit), pending merge/revert and conflict
  banners, and **Open in Nipa Desktop** (`nipa://` deep link).
- **Assets › Nipa › Stage / Restore / Refresh** and the same entries in the
  icon right-click menu.
- Staging or restoring an asset always includes its `.meta`; update and restore
  call `AssetDatabase.Refresh()` when they finish.
- Update, branch switch, tag checkout, merge, shelf apply and the abort/continue
  buttons of a pending merge, revert or shelf apply first ask to save modified
  open scenes (`EditorSceneManager.SaveCurrentModifiedScenesIfUserWantsTo`);
  Cancel stops the operation.
- **Compare with Last Pushed** (**Assets › Nipa**, the icon menu, and a
  **Compare** button on Changes/Staged rows) opens a modified image (textures,
  PSD, EXR, ...) next to its last pushed version, with the pixel difference,
  through the daemon's `Preview` (`snapshot` vs `working`). New, deleted and
  missing files have nothing to compare.
- **Push checks:** after the lock check, Push asks the daemon for the push plan
  (`PushPlan`). Asset budget violations (`.nipaassets.yml`), broken references
  and assets no longer used by anything are listed in a dialog with **Push
  anyway** / **Cancel**, and in full in the Console. A failed check never
  blocks the push. Files the reference scan skips (over 8 MB) are only noted in
  the Console.
- **Maintenance:** the server's maintenance windows come with every
  `WatchEvents` poll. An active or upcoming window shows a banner with its
  scope, mode, message and estimated end; scheduled, started, updated and
  ended windows are also notices. While a window is active, Push, Lock and
  Renew are refused before they start; in `full` or `frozen` mode Update,
  branch switch, tag checkout and merge are too. A refused operation shows the
  server's reason and the estimated end.

## Shelves

- **Shelve** on the Changes and Staged lists puts the selected changes aside
  under a name (`ShelveCreate`; an asset brings its `.meta`) and puts the files
  back to the pushed version.
- **Update, branch switch and tag checkout** first ask the daemon which local
  changes they would replace (`SyncPlan`). When there are any, a dialog offers
  **Shelve and continue** (shelves exactly those paths, untracked included,
  as "Before <operation> <time>", then runs the operation), **Overwrite them**
  or **Cancel**. A failed check fails closed: a dialog shows the error and
  offers **Check again**, **Cancel** or **Continue anyway** (local changes
  may be overwritten); a check cancelled by a closing session does nothing.
- **Externals:** Update, branch switch and tag checkout also sync the clone's
  externals (`docs/EXTERNALS.md`), including after **Shelve and continue**.
  When some fail, the operation still succeeded: a warning names each failed
  external, and the Console has every warning and error
  (`SyncResult.externals`).
- **Window › Nipa › Pending Changes › Shelves** lists shelves with their branch,
  file count and time (hover for the files): **Apply** (applies and deletes),
  **Keep** (applies and keeps) and **Delete**. An apply that hits conflicts
  waits: the window shows a banner with **Abort** (applied files go back, the
  shelf is kept) and the Conflicts tab resolves the files; the last resolution
  finishes the apply.

## Locking (Perforce-style checkout)

Binary changes need a Nipa file lock. The plugin maps it onto Unity's
checkout model:

- A path covered by someone else's lock (exact path or directory prefix, in
  the project's lock scope: with `LockStatus.lock_scope` `"global"` every lock
  applies on every branch; with `"branch"` or a missing field, global locks on
  the default branch and branch locks on their branch) is **read-only**: `IsOpenForEdit` is false, saving it is
  dropped with a dialog, and moving or deleting it is refused.
- **Strict locking** (setting, off by default): assets whose extension is in the
  list (default: binaries plus `.unity`, `.prefab`, `.anim`, `.controller`,
  `.asset`, `.mat`) are read-only until you lock them. New (untracked or just
  added) files are exempt. When Unity asks to make such an asset editable
  (`MakeEditable`), the plugin locks it and its `.meta`; if that fails the
  dialog names the holder.
- An asset and its `.meta` are always locked and released together.
- Overlays: a teal square (top right) = locked by you, a red square = locked by
  someone else, a cyan triangle on the `Assets` folder = new commits upstream.
- The Inspector header shows the lock state with Lock / Unlock buttons.
- **Assets › Nipa › Lock / Unlock** and the icon menu do the same for the
  selection.
- **Window › Nipa › Pending Changes › Locks** tab lists the locks in scope;
  Release is enabled for your own locks, and for anyone's when you administer
  the project (`can_release_any`). Your own locks show how many release
  requests they have (hover for who asked and their note).
- **Ask to release** (Inspector bar, Locks tab **Ask**, **Assets › Nipa › Ask
  to Release...**) sends the holder a request with an optional note
  (`ProxyLockRequestRelease`, by lock id). The holder's editor gets a
  "release requested" dialog from the `lock_requested` event with **Release
  lock** / **Keep it**.
- **Notify when free** (Inspector bar, Locks tab **Notify**, **Assets › Nipa ›
  Notify When Free**) watches a path someone else holds. Watches are kept per
  user and project in `EditorUserSettings` (`Nipa.LockWatches`) and listed at
  the bottom of the Locks tab. A `lock_released` event that covers one (the
  exact path, a folder lock or the other half of an asset/`.meta` pair) drops
  the watch and asks **Lock now**.
- **Lock expiry:** with **Lock expiry (hours)** set, locks taken from Unity
  expire after that time (`ttl_seconds`). The Locks tab and the Inspector bar
  show how long a lock has left, and your expiring locks have **Renew**, which
  locks the path again with the configured time (one hour when the setting is
  0). Locks taken elsewhere with a TTL show their expiry too.
- **Push** first refreshes `LockStatus`: changed binaries locked by someone
  else block the push (holders are named); binaries that still need a lock
  trigger a "Lock N files" prompt and the push continues once they are locked.
- Teammate events (`WatchEvents`): a push marks the clone out of date and
  shows an Update button; a review request shows a notice and a link to Nipa
  Desktop; a released lock refreshes the lock cache. The lock cache also
  refreshes on window focus, after lock/unlock and on every poll tick.

## Branches, conflicts and history

- **Switcher:** a dropdown in the window toolbar and a Scene view overlay
  ("Nipa") list branches (`ProxyBranchList`) and tags (`ProxyTagList`).
  Choosing one runs `Switch` (`tag` set for tags, guarded by the shelve check
  above) and refreshes the AssetDatabase. A detached tag or commit (for
  example after `nipa switch --commit`) is named in the switcher, shows a
  banner (`Status.head`) and blocks push.
- **Merge into current branch** (switcher submenu) merges another branch into
  the checked-out one (`Merge{source_branch}`) and reports the outcome (up to
  date, fast-forwarded, merged); conflicts open the Conflicts tab. Disabled
  while detached or while a merge, revert or shelf apply is pending.
- **New branch...** creates a branch from the current branch (or the
  checked-out tag's or commit's commit when detached, `ProxyBranchCreate`) and
  switches to it; a detached head of a kind the plugin does not know is an
  error, never the branch tip; **Delete
  branch** removes another non-default branch on the server
  (`ProxyBranchDelete`).
- **Pending merge/revert banner:** a waiting merge offers Finish (push) and
  Abort; a waiting revert offers Continue, Skip and Abort. Both stay disabled
  for Finish/Continue while conflicts are open.
- **Conflicts tab** (`Conflicts` / `ResolveConflict`): Mine and Theirs for any
  file. `.unity`, `.prefab`, `.asset`, `.controller`, `.mat` and `.anim` text
  conflicts also get **Merge**, which fetches base/ours/theirs with `ReadBlob`
  (`revision` source, ids from `Conflicts`) into a temp folder and runs
  `<Unity>/Tools/UnityYAMLMerge merge -p <base> <theirs> <ours> <out>`. A clean
  result is submitted with `choice=content`; a non-zero exit or leftover
  conflict markers fall back to a manual Mine/Theirs pick. Image conflicts
  (`viewer` = `image`, textures included) also get **Compare**, a window with
  mine and theirs side by side and the pixel difference, decoded by the
  daemon's `Preview` (revisions for merge and revert, the synced version and
  the shelf for a shelf apply).
- **Mark as resolved** (unresolved files, `ResolveConflict` `working`) keeps
  the file as it is on disk, for a conflict fixed by hand. It refuses a text
  file that still has `<<<<<<<` or `>>>>>>>` lines, and an asset with unsaved
  changes in the editor (an open scene is offered for saving first). A file
  that is not on disk resolves as deleted, after a question. For
  delete/modify conflicts Mine or Theirs already deletes the file when that
  side has none.
- **History tab:** `ProxyCommitLog` for the selected asset (or the whole
  project, from the checked-out tag or commit when detached) in pages of 50; **Load more** continues from the last commit's
  parent. **Diff** opens `nipa://<server>/<org>/<project>/commits/<id>` in
  Nipa Desktop.

## Settings

In **Project Settings › Version Control** (Nipa section):

| Setting | Stored in | Notes |
|---|---|---|
| nipa binary | `EditorUserSettings` (per user) | Empty = `NIPA_BIN`, then `PATH` |
| Poll interval | `ProjectSettings/NipaSettings.json` (shared) | Safety-net `Status` refresh when no file events arrive (e.g. a missed watcher event); also the `WatchEvents` server poll. Clamped to 15–3600 s, default 60; applies on reconnect |
| Strict locking | `ProjectSettings/NipaSettings.json` (shared) | Listed extensions are read-only until locked. Applies immediately |
| Locked extensions | `ProjectSettings/NipaSettings.json` (shared) | Comma separated list used by strict locking |
| Lock expiry (hours) | `ProjectSettings/NipaSettings.json` (shared) | Locks taken from Unity expire after this time unless renewed. 0 (default) = never; at most 168 |

## Architecture

```
plugins/unity/com.nipalab.nipa/
  Editor/Core/   engine-free C# (asmdef noEngineReferences)
    Daemon/      Endpoint (daemon.json), DaemonClient (JSON + NDJSON), Ops,
                 Connector (attach, version check, spawn, poll), Messages
    Status/      StatusCache (path -> flags, folder aggregates, deltas),
                 HeadNames (tag and commit heads)
    Paths/       ProjectPaths (project <-> clone paths, .meta pairing)
    Locks/       LockPolicy (covering-lock lookup, scope, strict mode,
                 push pre-check), LockWatches (notify-when-free paths)
    Setup/       SetupChecker (Force Text, visible meta, .nipaignore template)
    Merge/       MergeTool (UnityYAMLMerge command, marker check, conflict
                 classification), SystemMergeProcess
    Session/     NipaSession (WatchRepo, Status, WatchChanges + WatchEvents
                 loops, ops, lock/unlock/release requests, merge, branches,
                 shelves, SyncPlan), SyncGuard (what a sync does after the
                 SyncPlan check), SignIn and SignInFlow (401 detection,
                 password, code and SSH steps), OpSummary (result, externals
                 and event text), NipaSettings
  Editor/        Unity glue: NipaVersionControl, NipaHost, NipaWindow,
                 NipaMenus, NipaIcons, NipaBranches, NipaSceneOverlay, MainThread, NipaAssetProcessor,
                 NipaInspectorBar, NipaLocks, NipaSetup, NipaPrompt, NipaSignIn
  Tests/Editor/  EditMode smoke tests
plugins/unity/dotnet/   Core/Nipa.Core.csproj (netstandard2.1 build of Editor/Core)
                        + NUnit tests with a fake daemon over HttpListener
```

- All daemon I/O runs off the main thread; results are marshalled back with
  `MainThread.Post`. Streams are cancelled in
  `AssemblyReloadEvents.beforeAssemblyReload` and restarted by
  `[InitializeOnLoad]` when Nipa is the active provider.
- The Pending Changes window caches its rows per status version and renders at most 500 rows per list (the Stage all / Unstage all buttons still apply to every row).
- A running daemon from before the JSON bridge cannot be attached; the connector reports its pid and asks for a restart/update instead of spawning a second daemon.
- `WatchChanges` drives status: every notice triggers a `Status` call (cheap,
  read-through) and the cache reports exactly which paths changed.
- Lock decisions live in Core (`LockPolicy`, `NipaSession.IsOpenForEdit` /
  `WritablePaths`); `NipaAssetProcessor` only translates Unity paths and
  callbacks. It never touches `AssetDatabase`; `MakeEditable` blocks (20 s max)
  on the lock RPC because Unity expects a synchronous answer.
- The Inspector bar is drawn from `Editor.finishedDefaultHeaderGUI` rather than
  `IInspectorWindowExtension`, which keeps it independent of that interface's
  signature across Unity versions.
- `VersionControlObject` is never serialized and holds no state; everything
  lives in `NipaHost`.

## Tests

`make unity-test` runs `dotnet test plugins/unity/dotnet` (NUnit, coverlet,
needs the .NET 8 SDK) over `Editor/Core`. The Unity glue is covered by the
EditMode tests in `Tests/Editor` (Window › General › Test Runner).

CI: `.github/workflows/unity-plugin.yml` runs `make unity-test` on every PR and
main push that touches `plugins/unity/**` and fails when a `.meta` file is
wrong (`make unity-check`) or `Editor/Core` line coverage drops below 80%, then
builds the tarball (`make unity-pack`, which checks its content) and uploads it. The `editmode` job runs the EditMode tests through game-ci in a
generated project; it only runs for pushes and same-repo PRs (forks get no secrets), and only when the repository variable
`UNITY_LICENSE_ENABLED` is `true` and the `UNITY_LICENSE`, `UNITY_EMAIL` and
`UNITY_PASSWORD` secrets are set.
It installs the package from a `file:` path, which Unity may write to, so it
does not notice missing `.meta` files.

## `.meta` files

Every file and folder of the package needs a committed `.meta`. Packages
installed from a git URL or tarball are read-only: Unity cannot create the
missing ones there and ignores the asset, so its script never compiles.

- After adding a file or folder, run `make unity-meta` (needs Go) and commit the
  result, or open the package from disk in Unity. The command only creates
  missing files for folders, `.cs`, `.asmdef`, `.json`, `.md` and `.txt`; for
  anything else let Unity write the `.meta`.
- GUIDs are permanent, because projects refer to assets by them. Never
  regenerate one; move or rename a `.meta` together with its asset.
- Names starting with `.` or ending in `~` (`Documentation~`) get no `.meta`,
  and neither does the package root.
- `make unity-check` (`tests/cmd/unitypkg`) fails on a missing or orphan `.meta`
  and on an invalid or duplicate GUID. `make unity-pack` runs the same check on
  the packed tarball.

## Release

Set the version in `package.json`, rename "Unreleased" in the package's
`CHANGELOG.md` to it (not needed for a prerelease such as `0.1.0-rc.1`), and tag
the merged commit on a clean tree with `make release-unity version=vX.Y.Z`. It
refuses when the version, the changelog's first section, the `.meta` files or
the working tree do not fit, or when the tag exists. Pushing the `unity-vX.Y.Z`
tag publishes the release and makes the git URL above work.

`.github/workflows/unity-release.yml` runs on a `unity-v*` tag (or by hand with
`tag`):

1. The tag, `package.json` and the changelog must name the same version.
2. The `.meta` check and `make unity-test` run, then `make unity-pack`.
3. The tarball and its `.sha256` are attached to the GitHub release of the tag,
   created with `--latest=false` so `releases/latest` stays on the desktop app
   (its updater reads it). Tags such as `unity-v0.2.0-rc.1` become prereleases.

Package versions are independent of the `v*` product versions.
