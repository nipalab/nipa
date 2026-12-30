---
name: nipa
description: Work in a Nipa version control working copy with the nipa CLI or the nipa MCP tools. Use when the project has a .nipa folder, or when the user mentions Nipa, nipa commands, a Nipa merge request, or locking binary assets in Nipa. Use it instead of git for status, diff, commit, push, branch, merge and history in such a project.
license: Apache-2.0
---

# Nipa

Nipa is a centralized version control system for projects with large binary
files. It looks like Git but works differently. A folder with `.nipa/config`
(here or in a parent folder) is a Nipa working copy.

## Rules

1. **Use `nipa`, not `git`, for the project's history.** If the folder has both
   `.nipa` and `.git`, ask the user which one to use before changing anything.
2. **A push is the commit.** `nipa push -m "<message>"` uploads the staged files
   and creates the commit on the server, where the team sees it. There is no
   local commit and no amend. Push only when the user asked for it.
3. **Paths are relative to the working copy root**, even from a subfolder.
4. **Lock a tracked binary before you edit it.** Text files need no lock.
5. **Do not discard work without asking.** `nipa restore`, any `--force`,
   `nipa merge --abort` and `nipa shelve drop` can lose changes. Also ask before
   `nipa revert`, `nipa mr merge`, deleting a branch or tag, or releasing
   someone else's lock.
6. **Never type a password for the user.** If a command needs a login, ask the
   user to run `nipa login` in their own terminal.
7. **Never edit files inside `.nipa/`.**

## Daily loop

```sh
nipa status --json              # branch, staged, modified, untracked, conflicts
nipa update                     # get the latest version of the branch
# edit files
nipa diff                       # offline: working files against the last sync
nipa add src/main.go assets     # stage files or folders; also stages deletions
nipa push --dry-run             # what would be uploaded; contacts no server
nipa push -m "Fix the jump height"
```

- `nipa add` skips files matched by `.nipaignore`. Nipa never reads `.gitignore`.
- To delete a file, delete it on disk and run `nipa add <path>`.
- `nipa remove <path>` only unstages. It does not delete the file.
- If a push fails with "branch has moved", run `nipa update`, then push again.
  The staged files are kept.
- If `nipa update` refuses because of local changes, it lists the files. Shelve
  them, update, then apply the shelf. Do not reach for `--force`.

## Binary files

```sh
nipa update
nipa lock assets/hero.png --ttl 2h
# edit the file
nipa add assets/hero.png
nipa push -m "Repaint the hero"
nipa unlock assets/hero.png     # if the lock is still held
```

- A brand-new binary needs no lock, unless someone else's lock covers its folder.
- If another person holds the lock, stop and tell the user who holds it.
  `nipa lock request <path> -m "<why>"` asks them to release it; it sends a
  message, so ask the user first.

## CLI or MCP tools

If tools named `nipa_*` are available, prefer them for reading: start with
`nipa_status` and `nipa_describe_changes`. They return structured data and
understand scenes, images, models and audio.

Tools that change something are listed only when they were enabled. If the one
you need is missing, use the CLI for a change the user asked for, or tell the
user the command to run.

With the CLI, add `--json` to read commands. Exit codes: `0` success, `1`
failure, `2` blocked by a lock or a precondition, `127` not found. For anything not covered
here, run `nipa <command> --help` instead of guessing from Git.

## More detail

Read the file that matches the task:

- [references/git-to-nipa.md](references/git-to-nipa.md): the Nipa command for
  each Git habit, and what does not exist.
- [references/merge-requests.md](references/merge-requests.md): open, review and
  merge a merge request.
- [references/locks-and-conflicts.md](references/locks-and-conflicts.md): lock
  rules, shelving, merge and revert conflicts.
- [references/game-assets.md](references/game-assets.md): Unity and Godot files,
  asset checks and AI-generated assets.
