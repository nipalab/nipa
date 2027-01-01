# Changelog

## [0.1.0]

First release. Requires Unity 2022.3 or newer and the `nipa` CLI.

### Changes and pushing

- Version Control provider "Nipa" with Project window status overlays.
- Pending Changes window: stage, unstage, restore, push with a message, update.
- An asset and its `.meta` are staged and restored together, and assets are
  refreshed after update and restore.
- Push checks: asset budget violations and broken or unused references, with
  Push anyway.
- Compare with Last Pushed for modified images.
- Update, switches, merges and the merge/revert/shelf banners ask to save
  modified open scenes first.

### File locking

- Assets locked by others are read-only: saving, moving and deleting them is
  refused. Optional strict mode locks an asset and its `.meta` when you edit it.
- Lock overlays, Inspector lock bar, Lock/Unlock menu entries and a Locks tab.
- Push offers to lock changed binary files that still need a lock.
- Ask to release a lock held by someone else, with a prompt for the holder.
- Notify when free: get a "Lock now" prompt when a watched lock is released.
- Optional lock expiry, with the time left and Renew.

### Branches, conflicts and history

- Branch/tag switcher in the window and as a Scene view overlay; create, delete
  and merge branches.
- Conflicts tab: Mine, Theirs, UnityYAMLMerge for Unity YAML assets, Mark as
  resolved for files fixed by hand, and Compare for images.
- Banner for a pending merge, revert or shelf apply.
- Shelves: Shelve, Apply, Keep and Delete, and "Shelve and continue" when Update
  or a switch would replace local changes.
- History tab for an asset or the whole project, opening diffs in Nipa Desktop.
- Update and switches warn about externals that failed to sync.

### Account and team

- Sign in with email and password (two-factor codes included) or an SSH key.
- Notices for new commits, review requests and maintenance windows.

### Setup

- Setup tab: checks Force Text, visible meta files, `.nipaignore` and `.meta`
  problems, with Fix buttons, and shows the daemon, plugin and CLI versions.
- Install from a git URL or tarball.
