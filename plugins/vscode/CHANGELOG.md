# Changelog

## 0.3.0

- Add untracked files or folders to the shared `.nipaignore` or the local `.nipa/ignore` from the Explorer, the editor tab or the Source Control view; staged-added paths are unstaged.
- Handle detached commits (`nipa switch --commit`) like detached tags: shown in the status bar, with push disabled and refused until a branch is checked out.
- Show status warnings (for example a malformed `.nipaexternals`) in the status bar and output channel, and the project root of a re-rooted clone in the branch tooltip.
- Warn with the failed externals when the externals step after an update or switch does not sync everything.
- Keep one Update button (the status bar one with the incoming count); Refresh Status in the Source Control title re-reads status, conflicts, snapshot documents and lock states on demand.
- Hide the `.nipa` metadata folder from the Explorer by default via a `files.exclude` default (`**/.nipa`); discovery bypasses `files.exclude` so nested clones are still found.

## 0.2.1

- Activate for clones nested at any depth in the workspace.
- Mark as Resolved decodes unopened files as UTF-8 before checking for conflict markers.
- A lock warning skipped during the push check is still shown by the next refresh.
- Unlock and Ask to Release prefer the lock in the clone's branch scope (mainline on the default branch), like the daemon's lock states.
- A missing `nipa.path`/`NIPA_BIN` binary or a failed `nipa serve` spawn fails at once with the binary named, instead of a 10 s timeout.
- Closed synced-version documents are no longer refreshed.
- Serve synced versions under the `nipa-blob` scheme. `nipa-snapshot` is also registered by the separate `nipa-vscode` extension, which then answered for these documents, so diffs and gutter markers showed the whole file as added.

## 0.2.0

- Blame annotations next to the editor (Nipa: Toggle Blame, `nipa.blame`), with commit details and a desktop link on hover.
- Lock, Unlock and Ask to Release from the Explorer, the editor tab and the Source Control view; warnings when a changed binary needs your lock or is locked by someone else (`nipa.lockWarnings`).
- Conflicts: Take Mine, Take Theirs, Mark as Resolved (refused while markers remain) and Compare Sides.
- Switch Branch or Tag from the status bar, shelving only the local changes an update or switch would replace.
- Incoming commit count and active maintenance windows in the status bar.
- Open in Nipa Desktop and Copy nipa:// Link.

## 0.1.0

- Source Control panel for Nipa clones: status, stage, unstage, discard, push and update.
- Gutter change markers and diffs against the last synced version.
- Explorer decorations with lock states and pre-push lock and asset checks.
