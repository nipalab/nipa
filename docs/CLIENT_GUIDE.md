# Using the Nipa client

This guide covers the `nipa` command-line client: logging in, the daily
working-copy loop, and every command with its important flags. It assumes a
server is already running and a project exists; see
[SERVER_GUIDE.md](SERVER_GUIDE.md) for the server side.

## Build and install

```sh
make build-client     # bin/nipa
# or: make build       # web UI + server + client
```

Put `bin/nipa` somewhere on your `PATH`. Check the client and the server it
talks to with:

```sh
nipa version
nipa version --server http://localhost:6745
```

## Connect and log in

Every command that talks to the server logs in implicitly when it has no stored
session. You can also log in explicitly:

```sh
nipa login --host http://localhost:6745
```

`nipa login` prompts for the email and password. Flags and alternatives:

| Flag / source | Meaning |
| --- | --- |
| `--host` | Server URL or host. Defaults to the host of the enclosing working copy. |
| `--username` | Email for password login. When omitted, it is prompted; SSH keys identify their own account. |
| `--ssh-key` | Private key path. Without it, the client tries `NIPA_SSH_KEY`, the `sshKeyPath` user config, ssh-agent, then `~/.ssh/id_ed25519`, `id_ecdsa`, `id_rsa`. |

SSH-key login is attempted first when a usable key is found and falls back to
the password prompt. A key passed explicitly (`--ssh-key` or `NIPA_SSH_KEY`)
that fails is a hard error rather than a silent fallback. See
[SSH.md](SSH.md) for registering keys on the server.

Sessions are stored in the OS keyring, keyed by server host. In headless
environments set `NIPA_TOKEN_FILE=/path/to/tokens.json` before any command to
use a file-backed store instead (the same file is read and written by every
`nipa` invocation).

### Headless CI with a project service token

For read-only CI checkouts (Jenkins, GitHub Actions, build agents), skip the
user login entirely: a project admin creates a service token with the
`contents:read` scope (**Settings → Service tokens**) and the job exports it:

```sh
export NIPA_SERVICE_TOKEN=nipa_st_...
nipa clone https://nipa.example.com/acme/game game   # first run
cd game && nipa update                               # later runs
nipa switch --tag v1.2.0                             # build a release
nipa log
```

While `NIPA_SERVICE_TOKEN` is set every command sends it as the bearer token:
nothing is prompted, refreshed or stored in the keyring, and the stored
session (if any) is ignored. The value must start with `nipa_st_`. The token
works only for its own project (an organization token, created by an org owner
under **Organization settings → Service tokens**, for every project of the
organization) and only for reading (clone, update, switch,
log, diff, branch and tag listing; `status` is local); `push`, tag/branch
writes, locks and merge-request commands fail with "service tokens are
read-only and cannot call ...". A revoked or expired token fails with "the
server rejected NIPA_SERVICE_TOKEN". Unset the variable to go back to your user
session. See [WEBHOOKS.md](WEBHOOKS.md#cloning-with-a-service-token-ci) for the
scope, the server allowlist and a Jenkins pipeline.

## Clone and the daily loop

```sh
nipa clone http://localhost:6745/acme/rocket ./rocket
cd rocket

# edit files
nipa status
nipa add src/main.go assets/level.blend
nipa status
nipa push -m "Add the first level"
nipa update
```

`nipa clone <url> <target>`:

- URL format: `[scheme://]host[:port]/<org>/<project>[/<path>]`.
- `-b, --branch <name>` selects the starting branch (default: the
  project's default branch).
- `--sparse <prefix,...>` checks out only the given directory prefixes
  (repeatable, comma separated). A URL path (`.../project/assets`) also acts as
  a sparse prefix.
- `--root <folder>` checks out one folder of the project as the working-copy
  root: `nipa clone --root src <url> lib` puts the project's
  `src/solver.cpp` at `lib/solver.cpp`. Every command then takes and shows
  paths relative to that folder (`nipa add solver.cpp`), while pushes, locks
  and the server keep the project paths (`src/solver.cpp`); `nipa status`
  prints `Root: src/` (JSON: `"root": "src"`). `--sparse` prefixes are
  relative to the root, and a URL path cannot be combined with `--root`. The
  root is fixed for the life of the clone. `nipa merge` and `nipa revert`
  are refused in a re-rooted clone (they need a full checkout), and so is
  `nipa provenance set` (provenance lives at the project root); lock lists
  show `solver.cpp (src/solver.cpp)`, and a lock outside the root as
  `/docs/x.png`. A re-rooted clone uses local format version 2, so older
  nipa versions refuse to open it.
- The target must be empty or not exist yet; to adopt a folder that already
  has files, use `nipa init` (see "Start from an existing folder").
- `--externals=none|default|all` (default `default`) syncs the externals the
  project declares in `.nipaexternals` after the clone: `default` skips
  `optional` entries, `all` includes them, `none` (or `--no-externals`) skips
  the step. The same flags exist on `nipa update` and `nipa switch` (see
  "Externals").

`nipa add` marks files, and directories recursively, for the next push. Files
that are unchanged are skipped cheaply. Paths are **relative to the repository
root**, even when you run the command from a subdirectory. Missing tracked
paths are staged as deletions.

`nipa push` uploads the staged content, creates a commit on the configured
branch, and records the new head locally. `-m` is required. `--dry-run`
reports the file changes and upload estimate without contacting the server.

`nipa update` fetches and applies the current branch (or, while detached at a
tag, re-syncs that tag), materializing only changed files. It refuses to run,
before changing anything, when a file it would replace has local changes (an
edited tracked file, or an untracked file where a new one arrives) and lists
them; push, shelve or `nipa restore` them first, or pass `--force` to
overwrite them. Local edits to files the update does not touch never block it.

When the working copy already holds the branch head (or the checked-out tag)
with the current sparse set, `nipa update` prints `Already up to date.` and
stops after asking the server for the branch head: it does not download the
file list or look at the working copy, which keeps it fast on very large
repositories. A tracked file you deleted from disk is therefore not brought
back by a plain `nipa update` in that case; run `nipa update --force` (which
always does the full sync and overwrites local changes) or
`nipa restore <path>` to get it back.

## Start from an existing folder

When the files already exist on disk (an exported project, a folder you were
working in before Nipa, a Git checkout you are moving over), adopt the folder
instead of cloning into an empty one:

```sh
cd ~/work/rocket
nipa init http://localhost:6745/acme/rocket        # adopts the current folder
nipa init http://localhost:6745/acme/rocket ./rocket -b develop
```

`nipa init <url> [dir]` is `git init` plus `git remote add` in one step. `dir`
defaults to the current folder and must already exist; `-b, --branch` picks
the branch (default: the project's default branch). The URL must name the
whole project: a sub-path is refused (sparse adoption is not supported; use
`nipa clone --sparse` for that).

Nothing in the folder is overwritten or deleted. For every path of the
branch:

| On the server | In the folder | Result |
| --- | --- | --- |
| file | missing | downloaded |
| file | same content | left alone, clean in `nipa status` |
| file | different content | left alone, shown as modified |
| (absent) | file | left alone, shown as untracked |
| file | folder (or folder vs. file) | the whole command is refused before anything is written; up to 20 such paths are listed |

Against an empty project nothing is downloaded and every file shows as
untracked: `nipa add .` and `nipa push -m "..."` make the first commit. Against
a project with files, review `nipa status`, then push your modifications or
`nipa restore <path>` the ones you want the server's version of.

If the command fails part way (network, disk), it removes the `.nipa` folder
and the files it had downloaded; files that were already there are never
touched. When the folder also holds a `.git` folder, `nipa init` suggests
adding `.git/` to `.nipaignore` so Git's objects are never added or pushed.

## Working-copy commands

### `nipa status`

Shows the working copy state, using these markers:

| Marker | Meaning |
| --- | --- |
| `A` | Staged for the next push |
| `D` | Staged deletion (missing on disk) |
| `M` | Modified but not staged |
| `?` | Untracked |
| `!` | Tracked but missing on disk |
| `C` | Conflict from a merge or revert |

Flags: `--no-cache` rehashes every tracked file instead of trusting the stat
cache, `--json` prints the machine-readable form, `--externals` runs a full
status inside every external. An `Externals:` section lists the externals that
are not `ok` (from local metadata only; with `--externals`, every external and
its file changes); JSON carries them as `externals`. The header shows the current
branch, or `HEAD detached at tag "..."` while a release tag is checked out, and
`Root: <folder>/` in a clone made with `nipa clone --root`.

### `nipa add <path> [...]`

Stages new and modified paths, and stages missing tracked paths as deletions.
Directories expand recursively. Files matched by the ignore rules are skipped;
`-f, --force` stages them anyway (they then stay tracked).

#### Line endings

Nipa stores and restores the exact bytes of every file and never converts line
endings. `nipa add` and `nipa push` only warn, on stderr and without stopping
anything, when a text file

- mixes LF and CRLF endings and its last synced version did not, or
- had only LF endings and now has only CRLF ones, or the other way round.

```
warning: 1 file(s) with mixed LF and CRLF line endings: src/a.cs
warning: 12 file(s) changed line endings from LF to CRLF: src/b.cs, src/c.cs, src/d.cs and 9 more
```

A new file that is wholly CRLF is fine. The last synced version is only read
from the local object cache; when it is not there, a changed file gives no
warning. `nipa add` checks at most 1000 files and 64 MiB, changed files before
new ones; `nipa push` covers every file it uploads. `--dry-run` does not warn.

### `nipa remove <path> [...]`

Unstages paths. `-a, --all` unstages everything.

### `nipa restore <path> [...]`

Discards local changes to the given files/directories by restoring them from the
last synced tree; deleted tracked files come back. It refuses paths that are
staged ("push or reset them first"). Restore is offline and does not touch the
server.

## Branches, switching and tags

### `nipa branch`

| Command | Effect |
| --- | --- |
| `nipa branch` | Print the current branch. |
| `nipa branch -a` | List all server branches; the current one is marked `*`. |
| `nipa branch -c <name>` | Create a branch from the pinned commit and switch to it. |
| `nipa branch -d <name>` | Delete a branch (protected branches are refused). |
| `nipa branch --issue GAME-123 [-c <name>]` | Create a branch for an issue of the project's issue tracker and switch to it (`nipa branch -c --issue GAME-123` works too). |

`--json` is available for the current branch and the list form.

`--issue` checks the key with the project's issue tracker (Jira) before
creating anything and prints `GAME-123: <title> [<status>]`. Without `-c`
the branch is named `GAME-123-<slug of the title>` (only the key when the
title is unknown); a `-c` name that does not already start with the key is
prefixed with it (`-c rig` gives `GAME-123-rig`), so the server links the
branch to the issue. An issue the tracker does not know, or a key outside the
project's configured issue keys, is refused. A project without an issue
tracker, a server without the integration or a tracker that is down only
skips the check (a notice says so) and the branch is still created.

`nipa log` prints the linked issue keys of each commit on an `Issues:` line
(`--oneline` appends them after the subject, `abc123 Fix rig [GAME-123,
GAME-7]`; `issue_keys` with their tracker URLs in `--json`); `nipa mr view` lists
the request's issues with their URLs.

### `nipa switch <branch>` / `nipa switch --tag <name>` / `nipa switch --commit <id|hash>`

Materializes another branch (or release tag, or commit) in the working copy and
updates the local configuration. Switching is refused while changes are staged,
and, like `nipa update`, when a file it would replace has local changes
(`--force` overwrites those). Switching to a branch clears any detached marker.

`nipa switch --tag v1.0.0` checks out the tagged commit in a **detached** state:
the configured branch stays, `nipa update` re-syncs the tag, `nipa log`,
`nipa diff` and `nipa status` follow the pinned commit, but `push`, `merge` and
`revert` refuse until you switch back to a branch.

`nipa switch --commit <id|hash>` does the same for one commit, named by its
base36 id (as `nipa log` prints it) or its hex hash; `nipa status` then shows
`HEAD detached at commit <id>`. A hash is matched against the checked-out
commit, then looked up in the last 1,000 commits of the clone's branch; for an
older commit pass its id. This is the checkout pinned externals use
(`docs/EXTERNALS.md`).

A folder holding its own `.nipa/config` (a nested working copy) or declared in
the root `.nipaexternals` is not part of the working copy around it: `status`,
`add` and the other walks skip it, and `add`, `remove`, `restore` and `lock` of
a path inside it fail with `path is inside external "<folder>"; run the command
there`.

### `nipa tag`

| Command | Effect |
| --- | --- |
| `nipa tag` | List tags (name, commit, creation time, message). |
| `nipa tag -c <name> [-m <message>]` | Create an immutable tag at the checked-out commit. |
| `nipa tag -c <name> --branch <b>` | Tag the head of a branch instead. |
| `nipa tag -c <name> --commit <id\|hash>` | Tag a specific commit (base36 id or hex hash). |
| `nipa tag -d <name>` | Delete a tag, freeing the name. |

Tag names are project-scoped and unique; `--json` is available when listing.
`nipa tag -c` warns when externals are not pinned (floating or tag-only
entries): `N externals are not pinned; the tag will not reproduce them`.

## Externals

Externals bring another project, or a folder of one, into the working copy as
a nested working copy (like `svn:externals` or git submodules; design in
`docs/EXTERNALS.md`). They are declared in the tracked `.nipaexternals` at the
root, one line per external:

```
third_party/engine   ../engine        commit=4fz1k9q2ab branch=main
Packages/com.acme.ui /acme/ui-kit     tag=v2.1.0 commit=9kk20xq1zz
art/shared           ../art-lib       commit=7qq1x0aa2b sparse=textures optional
vendor/physics       ../physics       commit=2bb9k1m0qq root=src
tools/lib            ../lib           branch=main float
```

Each external is an ordinary working copy with its own `.nipa`: `cd` into it
to switch, edit and push. The parent never tracks, scans or pushes its files.

| Command | Effect |
| --- | --- |
| `nipa externals` / `nipa externals list [--json] [--status]` | Path, URL, pin, checked-out commit and state of each external (nested ones too). States: `ok`, `missing`, `moved` (you checked out another commit inside), `modified` (only with `--status`), `not pinned` (floating or tag-only), `optional` (not checked out), `out of date` (the file changed since the last sync), `outside sparse`, `no access`, `error`. Without `--status` nothing is hashed and the server is not asked. |
| `nipa externals add <path> <url> [--branch b \| --tag t \| --commit id] [--float] [--root p] [--sparse a,b] [--optional]` | Declare an external, stage `.nipaexternals` and check the external out. The pin defaults to the head commit of `--branch` (or of the default branch), recorded with `branch=` so `bump` can move it; `--tag` records the tag and the commit it names; `--float` follows the branch head instead of pinning. |
| `nipa externals remove <path> [--keep-files]` | Remove the line and stage the file. The nested copy is deleted only when clean (no local changes, untracked files, shelves or pending merge/revert); otherwise it stays as an undeclared nested working copy. |
| `nipa externals sync [<path>...] [--force] [--externals=default\|all]` | Bring the externals to the file (what clone/update/switch run afterwards). |
| `nipa externals pin [<path>...]` | Record each external's checked-out commit as `commit=` (after you pushed inside it), stage the file. A floating entry becomes pinned; a copy with a pending merge or revert is refused. |
| `nipa externals bump [<path>...] [--force]` | Move entries with `branch=` to the head of their branch, stage the file and sync them. |

The editing commands (`add`, `remove`, `pin`, `bump`) rewrite only the lines
they touch, so comments and order are kept, and refuse while the parent's HEAD
is detached (the staged change could not be pushed); the result is staged, push
it to share it.

URLs: absolute (`host[:port]/org/project`, another server allowed), same server
(`/org/project`) or same org (`../project`); a URL path is a sparse prefix as in
`nipa clone`. `root=` mounts a folder of the project as the external's root (a
re-rooted clone, see `nipa clone --root`); `sparse=` is relative to it.

After `nipa clone`, `nipa update` and `nipa switch` succeed, the externals are
synced (`--externals=none|default|all`, `--no-externals`):

- a new entry is cloned, detached at its pin (`commit=`), at its tag
  (tag-only), or on its branch (`float`); `optional` entries only with
  `--externals=all`, but once checked out they are synced like the others
  (deleting the folder drops it again);
- a changed pin switches the external; local changes the switch would
  overwrite refuse it like a normal update (`--force` overwrites);
- a floating external is updated, a tag-only one follows its tag;
- an external you moved yourself (another commit checked out inside while the
  file kept the pin) is left alone and reported as `moved`;
- an entry that left the file has its copy deleted when clean, kept otherwise;
- a `sparse=` change is applied; a `nipa sparse-checkout` made inside the
  external is kept while the file's `sparse=` does not change;
- entries outside the parent's sparse checkout are skipped, and an entry
  where the parent itself tracks files is refused;
- externals of externals are synced too (8 levels at most; a cycle is
  refused).

Each external prints one line (`external third_party/engine: switched to
9kk20xq1zz`). The parent operation is never undone: when some externals could
not be synced (no access, not logged in to their server, refused local
changes, ...) the command prints `N externals not synced: ...` on stderr and
exits 1. When the parent was already up to date, the externals check reads only
local state, plus one request per floating or tag-only external. The source of
truth is the working `.nipaexternals`: one with local changes is used with a
warning. `nipa push` refuses a malformed `.nipaexternals` before uploading.
`nipa merge` merges the file as text (two bumps of the same external conflict)
and does not sync externals: run `nipa externals sync` afterwards. Externals are
not available inside a re-rooted clone.

## Merge and revert

### `nipa merge <branch>`

Merges another branch into the current one with a three-way tree merge. It
fast-forwards when the current branch has not moved; otherwise it creates a
merge commit (text conflicts use diff3 markers). Line endings alone never
conflict: when one side converted a file to CRLF (or LF) and the other edited
it, the result has the edits in the converted style, and when both sides
changed the endings yours win.

Like `nipa update`, a merge refuses before changing anything, on the server
too, when a file it would replace has local changes (an edit or an untracked
file in the way). Push or shelve them first. Edits to other files never block
it.

| Flag | Meaning |
| --- | --- |
| `--no-ff` | Always create a merge commit. |
| `--ff-only` | Refuse instead of creating a merge commit. |
| `--abort` | Cancel a merge that stopped on conflicts and restore the working copy. |
| `-m, --message` | Merge commit message. |
| `--dry-run` | Report the outcome and conflicts without applying anything. |

On conflicts the files are left with markers and `nipa status` shows `C <path>`.
Resolve them, then `nipa push` finishes the merge. `nipa merge --abort` discards
the pending merge.

### `nipa revert <commit>`

Creates new commits that undo the given commit or range without rewriting
history.

```sh
nipa revert 1k2j3h4           # one commit (base36 id from nipa log)
nipa revert 1k2j3h4..1k2j9z0  # commits reachable from the right side, excluding the left; newest first, max 16
nipa revert <merge-commit> --mainline 1
```

| Flag | Meaning |
| --- | --- |
| `--mainline 1\|2` | Required when reverting a merge commit. |
| `--no-commit` | Apply the inverse of a single commit and stage it without committing. |
| `-m, --message` | Message for the revert commit (single-commit revert only). |
| `--continue` | Resolve conflicts and continue after a stopped step. |
| `--skip` | Drop the conflicting commit and continue. |
| `--abort` | Restore the pre-revert tree and pin. |
| `--dry-run` | Report conflicts and changes without applying. |

A revert refuses before changing anything when a file it would replace has
local changes; a range is checked as a whole, and `--continue` and `--skip`
check the commits still to revert. Push or shelve the changes first.

A conflicted single-commit revert can also be finished with a plain
`nipa push`; multi-target sequences must use `nipa revert --continue` or
`--abort`.

## History and inspection

### `nipa log`

Shows the current branch history, newest first (interactive and scrollable on
a terminal). By default only the latest 100 commits are shown; when the history
goes on, a hint (`Showing the latest 100 commits; use -n <count> or --all to see
more.`) is printed on stderr, or as the last line in the interactive pager, so
piped stdout and `--json` stay clean. `-n, --limit <n>` shows `n` commits
(`-n 0` the full history), `--all` shows the full history (it cannot be combined
with a positive `-n`), `-o, --oneline` prints one line per commit, `--no-pager`
prints plainly, `--json` emits structured data. The full history is streamed:
plain output starts after the first page and `nipa log --all | head` stops
fetching when the reader exits, and the pager fetches further commits only as
you scroll towards the end. While detached at a tag, the log walks from the
tag's commit.

### `nipa diff [<rev1> [<rev2>]] [--] [<path>...]`

| Invocation | Comparison |
| --- | --- |
| `nipa diff` | Working tree vs the last synced snapshot, fully offline. |
| `nipa diff <rev>` | That revision's tree vs the working tree. |
| `nipa diff <rev1> <rev2>` | Tree vs tree. |
| `nipa diff <a>..<b>` | The two endpoints. |
| `nipa diff <a>...<b>` | Merge base of `a` and `b` vs `b` (three-dot). |

A revision is a branch name, a tag name, `HEAD`/`@` (the locally pinned
commit), or a base36 commit id. Paths must come after `--`.

| Flag | Meaning |
| --- | --- |
| `-U, --unified <n>` | Context lines (default `3`). |
| `--stat` | Per-file summary. |
| `--name-only` | Changed paths only. |
| `--name-status` | Paths with `A`/`M`/`D`/`R` status. |
| `--staged` | Only what the next push would upload. |
| `-w` / `-b` | Ignore all whitespace / changes in whitespace amount. |
| `--ext-diff` | Run the configured external diff tool per file. |
| `--exit-code` | Exit `1` when differences exist. |
| `--no-cache` | Re-read every working file instead of trusting the stat cache. |
| `--no-color`, `--no-pager` | Disable colors or the interactive pager. |
| `--json` | Structured output (cannot be combined with other formats or `--ext-diff`). |

A text file whose line endings are all that changed is shown as one line
instead of every line removed and added again:

```
diff --nipa a/src/a.cs b/src/a.cs
Only line endings changed (LF -> CRLF)
```

Such a patch does not carry the change. `--json` keeps the hunks and adds
`line_endings` to the file; `-w` and `-b` hide the change, and the other formats
are not affected.

Renames are detected automatically for every output format. Untracked files are
not part of a bare `nipa diff`; `nipa status` lists them.

The external diff tool is configured with `NIPA_EXTERNAL_DIFF` or the
`diffExternal` key in `~/.config/nipa/config.json`, and is called with git's
seven arguments: `<path> <old-file> <old-hash> <old-mode> <new-file>
<new-hash> <new-mode>`.

## Merge requests

All `nipa mr` commands read the organization and project from the current
working copy. `<number>` is the merge request number shown by `mr list`.

| Command | Purpose |
| --- | --- |
| `nipa mr create --title <t> [-d <desc>] [--source <b>] [--target <b>] [--draft] [--reviewer <user-id>]... [--assignee <user-id>]...` | Open a request. Source defaults to the current branch, target to the project default branch. Reviewers and assignees (project write required) get the "opened" email. |
| `nipa mr list [--status open\|merged\|closed\|draft] [--author <id>] [--source <b>] [--target <b>] [--search <text>] [--assignee <id>] [--after <n>] [--limit <n>]` | List requests; `--after` continues from the last number of the previous page. |
| `nipa mr view <n>` | Detail: status, mergeability/blockers, assignees, commits, review summary and description. |
| `nipa mr update <n> [--title <t>] [-d <desc>] [--draft=false]` | Edit title/description or toggle draft. |
| `nipa mr ready <n>` | Mark a draft ready for review. |
| `nipa mr assign <n> <user-id>...` | Replace the assignees (base36 user ids). |
| `nipa mr close <n>` / `nipa mr reopen <n>` | Close or reopen. |
| `nipa mr merge <n> [--strategy ff\|merge\|squash\|rebase] [--delete-source]` | Merge the request. `ff` is the default; source deletion is best-effort. |
| `nipa mr diff <n>` | Three-dot diff (merge base vs source head). |
| `nipa mr checks <n>` | Status checks reported for the current source head. |
| `nipa mr check <n> --name <name> --state pending\|success\|failed [--url <link>]` | Report a status check. |
| `nipa mr review <n> --approve\|--request-changes -m <text>` | Submit a review decision (no flag = comment-only). |
| `nipa mr comments <n>` | List comment threads. |
| `nipa mr comment <n> -m <text> [--file <path> --new-line <n>\|--old-line <n>]` | Start a conversation or inline thread. |
| `nipa mr reply <n> <thread-id> -m <text>` | Reply in a thread. |
| `nipa mr resolve <n> <thread-id> [--unresolve]` | Resolve or reopen a thread. |
| `nipa mr timeline <n>` | Activity timeline. |
| `nipa mr requests <n>` | Pending review requests. |
| `nipa mr request-review <n> <user-id>` / `nipa mr unrequest-review <n> <user-id>` | Add or withdraw a reviewer request. |

`mr list`, `view`, `diff`, `comments`, `timeline`, `requests` and `checks`
accept `--json`.

Merge is gated by the target branch configuration: a draft request, live
`changes_requested` reviews, missing required approvals/reviewers, or failing
required status checks block it with a 409. Pushing to the source branch
dismisses stale approvals (unless the branch carries them over) and starts a
clean status-check slate.

## Binary file locks

Tracked binaries must be locked before they can land. Lock before editing:

```sh
nipa lock assets/textures/hero.png          # applies on every branch (global scope)
nipa lock assets/textures/                  # directory prefix
nipa lock list
nipa unlock assets/textures/hero.png
```

Rules:

- Modifying or removing a tracked binary requires a lock covering it at push
  time.
- Adding a brand-new binary needs no lock unless someone else's directory or
  pre-emptive lock covers it (a push then fails with the holder's name).
- Lock scope is a per-project setting. The default, **global**, makes every lock
  project-wide: it applies on every branch (a lock taken on a feature branch
  blocks other users on `main` and vice versa) and `--branch` is ignored (the
  CLI prints a note). A project admin can opt in to the legacy **branch** scope,
  where default-branch locks (`mainline`) guard only the default branch and
  other locks only their own branch; `--branch` then picks the branch. A server
  that predates the setting behaves branch-scoped, and the client treats an
  empty `lock_scope` that way.
- An exact-path lock is released automatically when the push or merge it
  guarded lands on the default branch (in global scope a push to a feature
  branch keeps it); directory locks stay until you unlock them.
- A merge request holds locks for its changed binary paths until it is merged or
  closed.

`nipa lock list` prints the project lock scope and accepts `--json`
(`{"lock_scope": "global"|"branch", "locks": [...]}`). See [LOCKING.md](LOCKING.md) for the full
design.

## Ignore rules

Two files are honored when walking the working tree:

| File | Scope |
| --- | --- |
| `.nipaignore` at the repository root | Versioned and shared with the team. |
| `.nipa/ignore` | Clone-local, never tracked. |

The syntax is a pragmatic gitignore subset: `#` comments, `!` negation,
`*`/`?`, `**` across directories, leading or embedded `/` anchoring to the
root, and a trailing `/` for directories only; the last matching rule wins.
Local rules override shared ones.

Ignored files are hidden from `nipa status` and skipped by `nipa add`, except
for files that are already tracked or staged (tracking always wins).
`nipa add -f <path>` stages an ignored file explicitly. Sparse checkouts always
include the root `.nipaignore`.
`nipa ignore import` (and the desktop app's add-to-ignore action) rewrite
`.nipaignore` by replacing the file: a `.nipaignore` that is a symbolic link
becomes a real file holding the rules it pointed at plus the new ones, and the
link's target is never written. The added lines end like the file's own: CRLF
when every line of the file does, LF otherwise.

## Sparse checkout

Limit a large repository to the directories you work with:

```sh
nipa sparse-checkout list
nipa sparse-checkout set src assets
nipa sparse-checkout add tools
nipa sparse-checkout remove assets
nipa sparse-checkout disable     # restore the full working copy
```

Each command re-syncs the working copy immediately, and like `nipa update`
refuses when the sync would overwrite local changes; the new set is already
saved at that point, so repeat the command with `--force` (or run
`nipa update --force`) to complete it. Files outside the set are
removed from disk but stay on the server; adding a prefix back downloads only
what is missing. Push and update work with the sparse set, and pushes use the
pinned head commit as the base so the server applies the delta to the full tree.
`merge` and `revert` require a full checkout; run `nipa sparse-checkout disable`
first.

In a clone made with `nipa clone --root <folder>` the prefixes are relative to
that folder (`list` prints `root: <folder>/` first), and `disable` checks out
the whole root, never the rest of the project.

## AI coding agents

`nipa skill install` teaches AI coding agents (Claude Code, Copilot, Gemini CLI
and others) how to use Nipa by writing a skill into `.claude/skills/nipa` and
`.agents/skills/nipa` of the working copy.

| Flag | Meaning |
| --- | --- |
| `--global` | Install into your home folder, for every project. |
| `--agent <name,...>` | Only install the folders these agents read. |
| `--agents-md` | Also add a short Nipa section to the root `AGENTS.md`. |
| `--force` | Overwrite skill files that were edited. |

`nipa skill show [reference]` prints the text instead. See
[AI.md](AI.md#the-nipa-skill) for the Claude Code plugin and the MCP server.

## Migrating from Git

`nipa import git <git-path-or-url> <nipa-url>` copies the history, branches
and tags of a Git repository into a Nipa project, keeping authors, dates and
merges, and replacing Git LFS pointers with their content. It needs no `git`
binary (except for credential helpers, below). The design and its limits are
in [GIT_IMPORT.md](GIT_IMPORT.md).

1. **Create the project** in the web UI (or over REST). You must be a
   project admin (an org owner is one); writers are refused before anything
   is uploaded.
2. **Fetch every LFS object** in your Git clone, so the import does not
   depend on the LFS server:

   ```sh
   cd ../game && git lfs fetch --all
   ```

   With the default `--lfs auto`, objects missing locally are downloaded from
   the LFS endpoint (`lfs.url`, `.lfsconfig` or the remote URL). `--lfs local`
   refuses missing objects, `--lfs off` imports the pointer files as they are.
3. **Dry run.** It writes nothing, but it asks the server which commits are
   already imported and whether the estimated upload fits the storage quota:

   ```sh
   nipa import git ../game https://nipa.example.com/acme/game --dry-run
   ```

   The report lists commits, refs, distinct blobs and bytes, LFS objects
   (and how many are missing), paths Nipa cannot store, symlinks (skipped
   unless `--symlinks file`), submodules (skipped), octopus merges (only two
   parents are kept) and, on servers with a storage quota, whether the upload
   fits. It exits 1 when the import would be refused: invalid paths (rename
   them in Git, e.g. with `git filter-repo`), missing LFS objects, or a quota
   that is too small (free storage, ask the billing owner for more, or import
   less with `--since`, `--depth` or `--snapshot`). The estimate is an upper
   bound: content the server already holds is not uploaded again. A rerun
   after an interruption only counts what is left to upload.
4. **Import.** The same command without `--dry-run` shows the preview and
   asks `Import? [y/N]` (`--yes` in scripts; `--json` prints the summary as
   JSON). Interrupting it is safe: run the same command again and it resumes
   where it stopped.
5. **Mirror until cutover.** While the team still pushes to Git, rerun with
   `--update` to import the new Git commits and fast-forward the Nipa
   branches:

   ```sh
   nipa import git https://git.example.com/acme/game.git https://nipa.example.com/acme/game --update --yes
   ```

   A branch that someone moved in Nipa is reported `diverged` and a protected
   one `protected`; both are left alone. Tags never move once created.
6. **Protect the branches** once Nipa is the source of truth: project
   **Settings → Branches** in the web UI (or `PUT .../branches/{name}/protection`).
   An import never moves a protected branch.

Options worth knowing:

| Option | Effect |
| --- | --- |
| `--refs refs/heads/*,refs/tags/v*` | Ref patterns to import (default `refs/heads/*,refs/tags/*`). |
| `--default-branch <name>` | Default branch of the project (default: the Git `HEAD` branch). |
| `--depth N` / `--since <date>` / `--snapshot` | Import only the last N commits per ref, commits since a date, or one commit per ref tip. |
| `--author-map <file>` | Map Git authors to Nipa users, see below. |
| `--source-key <name>` | Name of the source kept in every commit's origin (`git:<name>:<sha>`, default `default`). Use distinct keys when importing several Git repositories into one project. Keep the same key on every rerun, or the commits are imported again. |
| `--keep-cache=false` | Delete the mirror of a remote URL after a successful run (kept by default for `--update`). |
| `--reset-state` | Forget which content this machine already uploaded; needed when the state belongs to another target, or the server lost content it recorded. |

**Author map.** Without a map, an author whose Git email equals the verified
email of a member of the project's organization is attributed to that member;
everyone else is attributed to you, with the Git name and email still shown.
A map pins authors to users by id, one entry per line (`#` comments allowed;
emails compare case-insensitively, `Name <email>` wins over `<email>`):

```text
Ann Author <ann@old-domain.example> = k3j2
<build-bot@example.com> = k9x1
```

Mapped users must be members of the project's organization.

**Remote URLs.** `https://`, `http://`, `ssh://`, `git://`, `file://` and
`user@host:path` URLs are mirrored into the user cache folder
(`~/.cache/nipa/git-import/` on Linux) and fetched again on later runs. For a
private HTTPS remote, put the credentials in a Git credential helper, e.g.
`git config --global credential.helper store` or your platform's manager:
when the server asks for credentials, Nipa runs `git credential fill` (so
`git` must be installed) and uses the same helper for the LFS server. SSH
remotes use your SSH agent or an unencrypted `~/.ssh/id_ed25519`, `id_ecdsa`
or `id_rsa`. When the Git default branch changes after the first mirror, pass
`--default-branch`.

**Resume and state.** The import state (which blobs were converted and
uploaded) lives in `<git dir>/nipa-import/state.db`, or inside the mirror for
a remote URL. Which commits exist is always asked from the server, so deleting
the state, or `--reset-state`, only costs re-reading and re-chunking.

## Permissions and groups

### `nipa acl`

Path-based access rules for the current project (project admin required).

| Command | Effect |
| --- | --- |
| `nipa acl list` | List rules: id, subject (`user:`/`group:`), path prefix, permissions. |
| `nipa acl grant --user <id> --path <prefix> --permission read,write` | Grant a rule to a user. |
| `nipa acl grant --group <id> --path <prefix> --permission read,write` | Grant a rule to a group. |
| `nipa acl revoke --id <rule-id>` | Delete a rule. |
| `nipa acl my` | Show your effective project permission and matching rules/defaults. |

Permissions are comma-separated: `read` (1), `write` (2), `lock` (4), `admin`
(65536). An empty `--path` means the whole project.

### `nipa acl permission`

Project-wide defaults per path prefix:

```sh
nipa acl permission list
nipa acl permission set --path assets --permission read,lock
nipa acl permission remove --path assets
```

Rules granted to users or groups override the defaults. Organization owners get
full access to every project in their organization; plain members need explicit
rules. See [PBAC.md](PBAC.md).

### `nipa group`

Organization groups (organization admin required), used as ACL subjects:

```sh
nipa group create artists --description "Art team"
nipa group list
nipa group add-member --group <group-id> --user <user-id>
nipa group remove-member --group <group-id> --user <user-id>
```

## Local daemon and AI agents

### `nipa serve`

Runs the loopback gRPC daemon that GUI clients (desktop client, Explorer
integration, engine plugins) connect to. It publishes `{pid, port, token,
version}` in `~/.config/nipa/daemon.json` (mode `0600`) and stops on
`SIGINT`/`SIGTERM`, draining in-flight work.

| Flag | Meaning |
| --- | --- |
| `--port <n>` | Bind a specific loopback port (default `0` = pick a free port). |
| `--endpoint <path>` | Discovery file path (default `~/.config/nipa/daemon.json`). |

See [DAEMON.md](DAEMON.md).

### `nipa mcp`

Serves the working copy over stdio as a Model Context Protocol server for AI
agents. Read-only tools are always registered; mutating tools require
`--allow-write`. `--repo <dir>` selects the working copy (defaults to the
current directory). Interactive prompts are disabled; log in normally first.
See [AI.md](AI.md).

## Scripting and machine-readable output

- `--json` on read commands: `status`, `diff`, `log`, `branch`, `tag`, `lock
  list`, `version`, and `mr list/view/diff/comments/timeline/requests/checks`.
- `NIPA_OUTPUT=json` makes JSON the default for those commands.
- `--dry-run [--json]` on `push`, `merge` and `revert` reports the plan without
  changing local state or contacting the server. `--json` on these commands is
  only valid together with `--dry-run`.
- `nipa import git --json` prints the import summary (with `--dry-run`, the
  report); unlike the dry runs above, an import dry run contacts the server.
- Payloads go to stdout. Failures are one JSON envelope on stderr:
  `{"error":{"code","message","hint","action"}}`.
- Exit codes are stable:

| Code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | Generic failure (including `diff --exit-code` with differences) |
| `2` | Locked or precondition failed (HTTP 409), e.g. a missing binary lock |
| `127` | Not found (HTTP 404) |

## Client configuration

User configuration lives in `~/.config/nipa/config.json` (respects
`XDG_CONFIG_HOME`):

```json
{
  "diffExternal": "meld",
  "uploadWorkers": 16,
  "downloadWorkers": 64,
  "uploadWindowMiB": 32,
  "sshKeyPath": "~/.ssh/id_ed25519"
}
```

| Key | Environment override | Meaning |
| --- | --- | --- |
| `diffExternal` | `NIPA_EXTERNAL_DIFF` | Command used by `nipa diff --ext-diff`. |
| `uploadWorkers` | `NIPA_UPLOAD_WORKERS` | Pin concurrent chunk uploads; when unset the client tunes concurrency automatically, starting at 16, up to 64: bundle uploads to the server never go below 16, direct uploads to an own-storage bucket not below 8. |
| `downloadWorkers` | `NIPA_DOWNLOAD_WORKERS` | Pin concurrent chunk downloads (clone, update); when unset the client tunes them automatically between 4 and 256 (starting at 64), independently of uploads. |
| `downloadStallSeconds` | `NIPA_DOWNLOAD_STALL_SECONDS` | Seconds a chunk download may receive nothing before it is restarted on a fresh connection (default 8; each transfer restarts early at most twice, waiting twice as long the second time). When other downloads in flight are silent as well, the client sends one small request to the storage host on a fresh connection: if the host answers, the silent downloads are restarted all the same; if not (the whole connection paused) they wait 60 seconds instead. Raise it if early restarts show up on an unusual link, such as one where the first byte regularly takes longer; 60 or more turns them off, and the probe with them. |
| `uploadWindowMiB` | `NIPA_UPLOAD_WINDOW_MIB` | Size of a push upload window in MiB (default 32, clamped to 4..256). Four windows upload at once with two more queued, so the push buffers up to about six windows of chunk data. |
| `sshKeyPath` | `NIPA_SSH_KEY` | Default private key for SSH login. |

The environment always wins over the file. Other useful variables:
`NIPA_TOKEN_FILE` (file-backed token store), `NIPA_OUTPUT=json`,
`NIPA_TRACING` (client tracing, see [TRACING.md](TRACING.md)),
`NIPA_LOG_LEVEL=debug` (diagnostic log on stderr, e.g. every change of the
transfer concurrency limit).

## Local state

A clone keeps everything under `.nipa/`:

| Path | Contents |
| --- | --- |
| `.nipa/config` | Repository URL, current branch, sparse prefixes, and the detached-tag marker. |
| `.nipa/nipa.db` | Snapshot of the synced tree, chunk lists, staging state and stat cache. |
| `.nipa/objects/` | Content-addressed chunk cache. Never erased; lets update skip unchanged content and lets diff rebuild the old side offline. |

Paths in commands are repository-root relative. The client searches up to 32
parent directories for `.nipa/config`, so most commands work from a
subdirectory.

## Troubleshooting

| Symptom | Cause and fix |
| --- | --- |
| `not a nipa repository (or any of the parent directories)` | Run the command inside a clone. |
| A command unexpectedly prompts for credentials | No stored session for that host. Log in once with `nipa login --host <url>`, or set `NIPA_TOKEN_FILE` in headless environments. |
| `local changes to N file(s) would be overwritten` on update or switch | The listed files have unpushed edits (or are untracked files in the way). Push or `nipa shelve` them, `nipa restore` them, or repeat with `--force` to discard them. |
| `the server sent a cleartext (http) chunk transfer URL on a TLS session` | The server is reached over https but its chunk storage answers with http URLs. Fix the storage endpoint, or set `NIPA_ALLOW_INSECURE_CHUNK_URLS=1` to accept unencrypted transfers. |
| `cannot add: names in one folder must differ by more than letter case or Unicode composition` (or `cannot push: ...`, or the same text from the server) | Two entries of one folder, files and folders together, would have names that differ only by letter case (`Foo.png` and `foo.png`, a file `foo` next to a folder `Foo`) or by Unicode composition (a precomposed `é` and `e` followed by a combining accent). Windows and macOS cannot hold both, so Nipa refuses to store such a tree; a server-side merge that would produce one is refused the same way. Rename or delete one of the two. A rename that only changes case must delete the old name in the same push: rename the file, then `nipa add` both names (or their folder). On Windows and macOS adding either name is enough. Two such names already stored before this rule do not block other changes; deleting one of them repairs the folder. |
| `cannot add: names must be valid on Windows too` (or `cannot push: ...`, or the same text from the server) | A new file or folder has a name Windows cannot store: it contains one of `< > : " \| ? *` or a control character, ends with a dot or space, or is a reserved device name such as `aux`, `con`, `nul` or `com1`, with or without an extension. A checkout on Windows has to leave such a file out. Rename it, or list it in `.nipaignore` if it does not belong in the project. Names stored before this rule can still be edited and deleted. |
| `Warning: skipped N path(s) in <folder> whose names Windows cannot store` from `nipa clone`, `init`, `update`, `switch`, `merge` or `revert` (the desktop app says it after the same actions) | The project holds names from before the rule above, or from a Git import. On Windows Nipa leaves those files (or whole folders) out of the working copy and checks out the rest. They stay on the server, `nipa status` does not list them, and pushing other files does not touch them. To get them on Windows, rename them on Linux or macOS and push. |
| `the result changes N file(s) whose names Windows cannot store` from `nipa merge` or `nipa revert` | The merge or revert would change a file that Windows had to leave out of the working copy, so the change would be lost. No file was changed. Use a merge request, which the server merges, or run the command on Linux or macOS. If a revert is left in progress, end it with `nipa revert --abort`. |
| `N file(s) to replace or delete are open in another program` (or `cannot replace "<path>": another program has it open`, `cannot rename the folder ...`) | Windows does not let Nipa replace a file while an editor, a game engine or another program holds it open, or while it is a running program or loaded library. Nipa waits briefly for virus scanners and the like, then stops. Close the program and run the same command again. With `nothing was changed` the working copy is as it was; otherwise files already written show as modified until you run the command again. |
| `warning: could not read <path>: open and locked in another program` from `nipa status`, or `cannot read "<path>": another program has it open and locked` from `nipa push` | Another program has locked the file on Windows. Status lists everything else and shows the file as modified if it may have changed since the last check. Push stops rather than send wrong content: close the program and push again. |
| `chunk transfer stalled` | A download received nothing (for 60 seconds, or for a few seconds when no other download was stalled too) and its retries ran out; an upload could send nothing for 60 seconds. Check the connection and run the command again. |
| `refusing to write "<path>": "<folder>" is a symbolic link` (or `refusing to remove`, or `is a junction or reparse point` on Windows) | A folder inside the working copy on the way to a file an update, switch, clone, merge, revert, restore, shelve or conflict resolution would write or delete is a symbolic link or junction. Nipa never writes or deletes through one, wherever it points (even inside the clone), and `--force` does not change that; the operation stops before downloading or changing anything when it can tell up front. Replace the link with a real folder (or move it out of the working copy) and run the command again. The clone's own root may be a symlink, and a tracked *file* that was replaced by a link is simply replaced by the real file. |
| `refusing to write "<path>": a folder on the way to it is a link that leads out of the working copy` (or `refusing to remove`) | A folder of the working copy was replaced by a symbolic link or junction pointing outside the clone while Nipa was writing to it (after its up-front check passed). Nipa stops at that file without writing or deleting anything outside the clone; files written before it stay in place. Replace the link with a real folder and run the command again. |
| `refusing to use ".nipa": it is a symbolic link` (or `".nipa/objects"`, `".nipa/writes"`, `".nipa/shelves"`, or `is a junction or reparse point` on Windows) | The clone's metadata folder, or a folder inside it, is a link. Nipa keeps its database, object cache, write markers and shelves in real folders inside the working copy and refuses to open the clone (and never prunes or sweeps through such a link). Replace the link with a real folder holding the same content, or delete the working copy and clone again. |
| `.nipa-materialize-*` files in the working copy | Left by a clone, update or restore that was killed. The next update, switch or restore removes them; `nipa gc` removes ones older than an hour. |
| `nipa init`: `target "<dir>" is already a nipa working copy` | The folder already has a `.nipa` folder. Use `nipa status` / `nipa update` in it; to start over, delete `.nipa` (your files stay) and run `nipa init` again. |
| `nipa init`: `cannot adopt "<dir>": "<path>" is a file on one side and a folder on the other` | A path is a file locally and a folder on the server, or the reverse. Nothing was written. Move or rename the listed local paths and run `nipa init` again. |
| `nipa init`: `the URL names the sub-path ...` | `nipa init` adopts whole projects only. Drop the path from the URL, or use `nipa clone --sparse` into an empty folder. |
| After `nipa init`, a file shows as modified that you did not edit | Its content (or executable bit) differs from the server's version. `nipa diff <path>` shows how; `nipa restore <path>` takes the server's version, `nipa add` + `nipa push` keeps yours. |
| `changes are staged` when switching | Push the staged changes or unstage them (`nipa remove -a`) before `nipa switch`. |
| `binary file ... requires a lock` | `nipa lock <path>` (or cover it with a directory lock) before pushing. |
| `... is locked by <holder>` | Someone else's lock covers the path; ask them to unlock or use another path. |
| `merge`/`revert` refuses in a sparse clone | `nipa sparse-checkout disable`, merge or revert, then re-enable. |
| `push`, `merge` or `revert` refuses while detached at a tag | `nipa switch <branch>` to re-attach first. |
| `nipa update` did nothing on a large clone | Expected: unchanged files are skipped using the stat cache. Use `nipa status --no-cache` / `nipa diff --no-cache` to force a rehash. |
| `nipa update` says `Already up to date.` but a tracked file is missing on disk | Expected: an up-to-date working copy is not scanned. `nipa restore <path>` or `nipa update --force` brings it back. |
| Diff viewer does not open | `--ext-diff` is required, and a command must be configured via `NIPA_EXTERNAL_DIFF` or `diffExternal`. |
| `... is in maintenance (read-only\|closed\|frozen): <message>` | An operator paused the server, the organization or the project. The error prints the estimated end and what still works (read-only: reads; frozen: reads while the session lasts, no sign-in). Nothing is retried and the stored session is kept; run the command again once maintenance ends. `nipa status` and `nipa version --server` show active and scheduled windows, `nipa push` refuses before any work during a window and warns when one starts within 24 h. |

## Where to go next

- Server setup and first-time admin tasks: [SERVER_GUIDE.md](SERVER_GUIDE.md)
- Full agent-facing reference (JSON payloads, MCP tools): [AI.md](AI.md)
- Daemon protocol and GUI integration: [DAEMON.md](DAEMON.md), [INTEGRATIONS.md](INTEGRATIONS.md)
- SSH login: [SSH.md](SSH.md)
- Locks, permissions, merge requests in depth: [LOCKING.md](LOCKING.md), [PBAC.md](PBAC.md), [BRANCH_MERGING.md](BRANCH_MERGING.md)
