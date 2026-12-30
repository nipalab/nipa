# Merge requests

Run these inside the working copy. `<n>` is the number shown by the list.

## Open one

```sh
nipa branch -c fix-jump
nipa add src/player.gd
nipa push -m "Fix the jump height"
nipa mr create --title "Fix the jump height" -d "Why and what changed"
```

The source defaults to the current branch and the target to the default branch.
Add `--draft` when the work is not ready. If the user gives an issue key, use
`nipa branch --issue GAME-123` so the branch links to the issue.

## Read and review

```sh
nipa mr list --status open --json
nipa mr view <n> --json         # status and what blocks the merge
nipa mr diff <n> --json
nipa mr comments <n> --json     # threads and their ids
nipa mr checks <n> --json
```

```sh
nipa mr comment <n> -m "<text>" --file src/player.gd --new-line 42
nipa mr reply <n> <thread-id> -m "<text>"
nipa mr resolve <n> <thread-id>
nipa mr review <n> --request-changes -m "<text>"
```

Comments and reviews are visible to the team, so post them only when asked.
Approve (`--approve`) only when the user explicitly tells you to.

With MCP tools, use `nipa_mr_view`, `nipa_mr_diff`, `nipa_mr_threads` and
`nipa_mr_describe_changes`. The last one summarizes binary assets.

## Merge

Merge only when the user asks:

```sh
nipa mr merge <n> --strategy squash
```

Strategies are `ff` (the default), `merge`, `squash` and `rebase`. A draft,
requested changes, missing approvals or failing checks block it. Report the
blocker from `nipa mr view <n>`; do not try to get around it.

If the request conflicts with its target, merge the target into the source
branch, resolve the conflicts and push:

```sh
nipa switch fix-jump
nipa update
nipa merge main
```
