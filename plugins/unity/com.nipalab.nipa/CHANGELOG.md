# Changelog

## [Unreleased]

- Fixed: the package now ships its `.meta` files. Without them Unity ignored
  every script when the package was installed from a git URL or tarball.
- Fixed: `NipaInspectorBar` did not compile (`Editor` resolved to the
  `Nipa.Editor` namespace).
- Fixed: `NipaHost` did not compile (`Task` was ambiguous with
  `UnityEditor.VersionControl.Task`), so the Nipa mode was missing.
- Fixed: "Status timed out" and other calls hanging for 30 seconds while
  connected. The two live update streams used up Unity's default limit of two
  connections to the daemon.
- Fixed: assets were never read-only and editing one never locked it. Unity
  skipped `IsOpenForEdit` and `MakeEditable` because each had two overloads.
- No more compiler warnings in Unity 6.7 (static field cleanup, obsolete
  `externalVersionControl`).
- Push no longer asks for confirmation only because the reference scan skipped
  a file over 8 MB; the Console says so instead.
- Fixed: detached at a commit, New branch and History started from the branch
  tip instead of the checked-out commit, and the commit was shown as a tag.
- Sign in from Unity with email and password (two-factor codes included) or an
  SSH key. The window shows the account and server; an expired session shows a
  banner, and an operation refused for it runs again after signing in.
- Mark as resolved for conflicts fixed by hand.
- Update and branch or tag switches warn about externals that failed to sync.
- Merge another branch into the current one, and create or delete branches,
  from the branch switcher.
- Update, branch switch, tag checkout, merge and the merge/revert/shelf banners
  ask to save modified open scenes first.
- Shelves: a Shelves tab (Apply, Keep, Delete), Shelve on the Changes and
  Staged lists, "Shelve and continue" when Update or a switch would replace
  local changes, and a pending shelf apply banner with Abort.
- When the local-changes check before Update or a switch fails, a dialog shows
  the error and asks before anything is overwritten instead of going ahead.
- Ask to release a lock held by someone else (Inspector bar, Locks tab,
  Assets menu), with a Release prompt for the holder and request counts on
  your own locks.
- Notify when free: watch a lock someone else holds and get a "Lock now"
  prompt when it is released.
- Maintenance windows: a banner, notices for scheduled/started/ended windows,
  Push/Lock (and Update/switch/merge in closed mode) refused up front, and
  refusals that name the estimated end.
- Push checks: asset budget violations and broken or unused references from
  `PushPlan`, with Push anyway.
- Lock expiry: an optional Lock expiry setting, time left in the Locks tab and
  Inspector bar, and Renew.
- History tab Load more.
- Compare for image conflicts: mine and theirs side by side with pixel stats.
- Compare with Last Pushed for modified images (menu and row button).
- Setup tab: a `.meta` warnings row with Stage N files (also under the
  `.meta` banner), and the daemon, plugin and CLI versions.

- Setup tab: checks Force Text, visible meta files and `.nipaignore`, with Fix buttons
  and the Unity `.nipaignore` template.
- Install from a git URL or tarball (`make unity-pack`).

- Branch/tag switcher in the window and as a Scene view overlay.
- Conflicts tab with Mine/Theirs and UnityYAMLMerge for Unity YAML assets.
- Merge/revert pending banner (Finish, Abort, Continue, Skip).
- History tab with Open diff in Nipa Desktop.

- File locking: assets locked by others are read-only, optional strict mode,
  `MakeEditable` locks the asset and its `.meta`, saves/moves/deletes of
  locked assets are refused.
- Lock overlays, Inspector lock bar, Lock/Unlock menu entries, Locks tab.
- Push pre-check with a "Lock N files" prompt.
- Teammate events: out-of-date marker with Update, review request notices,
  lock cache refresh on released locks.

## [0.1.0]

- Version Control provider "Nipa" with Project window status overlays.
- Pending Changes window: stage, unstage, restore, push with a message, update.
- Asset and `.meta` files are staged and restored together.
- `.meta` hygiene warnings from the daemon.
- Assets are refreshed after update and restore.
