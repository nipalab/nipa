# Locks, shelves and conflicts

## Locks

- Changing or deleting a tracked binary needs a lock that covers it when you push.
- `nipa lock list --json` shows who holds what, and the project's lock scope.
- In the default `global` scope a lock applies on every branch. In the `branch`
  scope it applies on its own branch.
- `nipa lock assets/textures/` locks a whole folder. Lock only what you need.
- A CLI lock is permanent unless you pass `--ttl` (1m to 168h). Locking again
  renews it.
- `nipa_lock` always expires, after 10 minutes by default. The MCP server renews
  it while it runs.
- A lock on an exact path is released when the change reaches the default branch.
  A push to a feature branch keeps it in the `global` scope. Folder locks stay
  until `nipa unlock`.
- Run `nipa update` before editing, so you do not edit an old version.

## Shelves

A shelf puts local changes aside in this working copy only.

```sh
nipa shelve -m "half-done menu"     # -u also takes untracked files
nipa update
nipa shelve list
nipa shelve apply <id>
```

If applying stops on conflicts, edit the files and run
`nipa shelve apply --continue`. For a binary, choose with
`nipa shelve resolve <path> --ours` (the synced version) or `--theirs` (the
shelved version). `nipa shelve apply --abort` puts the files back.

## Merge conflicts

```sh
nipa merge main --dry-run       # shows conflicts, changes nothing
nipa merge main
nipa status --json              # conflicted files; marked C in text output
```

1. Edit each text file and remove the conflict markers.
2. For a binary, ask the user which version to keep. Never merge its bytes.
3. Run `nipa add <path>` for each resolved file.
4. Run `nipa push -m "<message>"` to finish the merge.

With MCP tools, `nipa_conflicts` returns the base, ours and theirs, and
`nipa_resolve_conflict` settles one file.

`nipa merge --abort` cancels the merge and drops any resolution made so far.

## Revert conflicts

`nipa revert <commit> --dry-run` shows the outcome first. After resolving and
staging, run `nipa revert --continue`. `nipa revert --abort` restores the
working copy. A merge commit needs `--mainline 1` or `--mainline 2`.
