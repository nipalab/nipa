# Game assets

## Unity

- Every asset has a `.meta` file that holds its GUID. Add, move and delete the
  two together: `nipa add Assets/Hero.png Assets/Hero.png.meta`.
- Never invent or change a GUID. Let the Unity editor create the `.meta` file.

## Godot

- Keep `.import` and `.uid` files next to their source file and stage them
  together. Let the Godot editor create them.

## Check before pushing

```sh
nipa assets check --json        # limits from .nipaassets.yml; exit 2 = violations
```

With MCP tools:

- `nipa_meta_warnings` finds missing, orphaned or unstaged sidecar files.
- `nipa_asset_impact` finds references that the pending changes break.
- `nipa_asset_refs` shows what an asset uses and what uses it. Call it before
  moving or deleting an asset.
- `nipa_describe_changes` gives one line per changed file, including binaries.
- `nipa_asset_diff` compares two versions of a scene, image, model, audio file or
  table.

Use these instead of reading a binary file as text.

## AI-generated assets

If the project has `.nipaprovenance.yml`, it records how generated assets were
made. `nipa provenance show <path>` prints a record and
`nipa provenance set --help` lists the fields. Record only what you know. Leave a
field out instead of guessing a model, seed or license.
