# From Git to Nipa

| Git | Nipa |
| --- | --- |
| `git clone <url>` | `nipa clone <url> <target>` (the target is required) |
| `git init` and `git remote add` | `nipa init <url>` in the existing folder |
| `git status` | `nipa status` |
| `git add <path>` | `nipa add <path>` |
| `git restore --staged <path>` | `nipa remove <path>` |
| `git restore <path>` | `nipa restore <path>` |
| `git commit` and `git push` | `nipa push -m "<message>"` (one step) |
| `git pull` | `nipa update` |
| `git switch <branch>` | `nipa switch <branch>` |
| `git switch -c <name>` | `nipa branch -c <name>` (creates it on the server, then switches) |
| `git branch -a` | `nipa branch -a` |
| `git checkout <tag>` | `nipa switch --tag <name>` |
| `git tag -a <name>` | `nipa tag -c <name> -m "<message>"` (on the server at once) |
| `git diff` | `nipa diff` |
| `git diff --staged` | `nipa diff --staged` |
| `git diff a...b` | `nipa diff a...b` |
| `git log --oneline -n 20` | `nipa log --oneline -n 20` |
| `git blame <path>` | `nipa blame <path>` |
| `git merge <branch>` | `nipa merge <branch>` |
| `git revert <commit>` | `nipa revert <commit>` (pushes the new commit) |
| `git stash` | `nipa shelve -m "<name>"` |
| `git stash pop` | `nipa shelve apply <id>` |
| `git sparse-checkout` | `nipa sparse-checkout set <folder>` |
| submodules | `nipa externals list` |
| `.gitignore` | `.nipaignore` (`nipa ignore import` copies the rules) |
| GitHub `gh pr` | `nipa mr` |

## What does not exist

- No local commits, amend, cherry-pick, force push or rebase of local history.
  A merge request can be merged with the rebase strategy.
- No fetch. `nipa update` downloads and applies in one step.
- No separate step to publish a branch or tag. Both are created on the server.

## Details that differ

- Commit ids are short base36 ids, printed by `nipa log`. `HEAD` or `@` is the
  commit the working copy is on.
- In `nipa diff`, paths come after `--`: `nipa diff main -- src/main.go`.
- Switching is refused while files are staged. Push, unstage or shelve first.
- After `nipa switch --tag <name>` or `nipa switch --commit <id>` the working copy is detached: push,
  merge and revert are refused until you switch to a branch.
- `nipa merge` and `nipa revert` need a full checkout, not a sparse one.
