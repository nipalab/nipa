import { describe, expect, it } from "vitest";
import type { ChangeSet, FileChange } from "@/api/desktop";
import { buildTree, flattenRows, folderKey, hiddenIn, nextFile, parentFolder, rowIndexOf, treeRows, visibleFiles, type ChangeRow } from "./changeTree";

const file = (path: string): FileChange => ({ path, status: "modified", kind: "text" }) as FileChange;
const set = (staged: string[], unstaged: string[]): ChangeSet => ({ staged: staged.map(file), unstaged: unstaged.map(file) }) as ChangeSet;

// describe renders rows compactly: "H+3", "  [a/b] 2", "    x.txt".
const describeRows = (rows: ChangeRow[]) =>
  rows.map((r) => {
    if (r.type === "header") return `H${r.staged ? "+" : "-"}${r.count}`;
    const pad = "  ".repeat((r.depth ?? 0) + 1);
    if (r.type === "folder") return `${pad}${r.open ? "" : ">"}[${r.label}] ${r.count}`;
    return `${pad}${r.file.path}`;
  });

describe("buildTree", () => {
  it("nests files under folders, folders first, each sorted", () => {
    const tree = buildTree(["z.txt", "src/b.go", "src/a.go", "art/x.png", "a.txt", "src/lib/c.go"].map(file));
    expect(tree.folders.map((f) => f.label)).toEqual(["art", "src"]);
    expect(tree.files.map((f) => f.path)).toEqual(["a.txt", "z.txt"]);
    const src = tree.folders[1];
    expect(src.folders.map((f) => f.path)).toEqual(["src/lib"]);
    expect(src.files.map((f) => f.path)).toEqual(["src/a.go", "src/b.go"]);
    expect(src.count).toBe(3);
    expect(src.paths).toEqual(["src/lib/c.go", "src/a.go", "src/b.go"]);
    expect(tree.count).toBe(6);
    expect(tree.paths).toEqual(["art/x.png", "src/lib/c.go", "src/a.go", "src/b.go", "a.txt", "z.txt"]);
  });

  it("sorts numbers naturally", () => {
    const tree = buildTree(["d/f10.txt", "d/f2.txt", "d10/a", "d2/a"].map(file));
    expect(tree.folders.map((f) => f.label)).toEqual(["d", "d2", "d10"]);
    expect(tree.folders[0].files.map((f) => f.path)).toEqual(["d/f2.txt", "d/f10.txt"]);
  });

  it("compresses single-child folder chains", () => {
    const tree = buildTree(["a/b/c/one.txt", "a/b/c/two.txt", "x/y/z.txt", "x/w.txt"].map(file));
    expect(tree.folders.map((f) => [f.label, f.path])).toEqual([
      ["a/b/c", "a/b/c"],
      ["x", "x"],
    ]);
    const x = tree.folders[1];
    expect(x.folders.map((f) => [f.label, f.path])).toEqual([["y", "x/y"]]);
  });

  it("compresses chains below an uncompressed folder", () => {
    const tree = buildTree(["top/a.txt", "top/deep/er/b.txt"].map(file));
    expect(tree.folders[0].folders.map((f) => [f.label, f.path])).toEqual([["deep/er", "top/deep/er"]]);
  });
});

describe("flattenRows", () => {
  const changes = set(["src/game/player.go", "src/game/enemy.go", "README.md"], ["art/hero.png", "art/ui/icon.png", "notes.txt"]);

  it("keeps the flat list in list mode", () => {
    const rows = flattenRows(changes, "list", new Set());
    expect(rows).toEqual([
      { type: "header", staged: true, count: 3 },
      ...changes.staged.map((f) => ({ type: "file", staged: true, file: f })),
      { type: "header", staged: false, count: 3 },
      ...changes.unstaged.map((f) => ({ type: "file", staged: false, file: f })),
    ]);
    expect(flattenRows(changes)).toEqual(rows);
  });

  it("skips empty sections", () => {
    expect(flattenRows(set([], ["a.txt"]), "tree").map((r) => r.type)).toEqual(["header", "file"]);
    expect(flattenRows(set([], []), "tree")).toEqual([]);
  });

  it("lists folders and files with depth in tree mode", () => {
    expect(describeRows(flattenRows(changes, "tree", new Set()))).toEqual([
      "H+3",
      "  [src/game] 2",
      "    src/game/enemy.go",
      "    src/game/player.go",
      "  README.md",
      "H-3",
      "  [art] 2",
      "    [ui] 1",
      "      art/ui/icon.png",
      "    art/hero.png",
      "  notes.txt",
    ]);
  });

  it("carries the folder's paths and key fields", () => {
    const folder = flattenRows(changes, "tree").find((r) => r.type === "folder" && r.path === "art");
    expect(folder).toEqual({ type: "folder", staged: false, path: "art", label: "art", depth: 0, count: 2, paths: ["art/ui/icon.png", "art/hero.png"], open: true });
  });

  it("hides the children of collapsed folders per section", () => {
    const rows = flattenRows(changes, "tree", new Set([folderKey(false, "art"), folderKey(true, "art")]));
    expect(describeRows(rows)).toEqual(["H+3", "  [src/game] 2", "    src/game/enemy.go", "    src/game/player.go", "  README.md", "H-3", "  >[art] 2", "  notes.txt"]);
    const nested = flattenRows(changes, "tree", new Set([folderKey(false, "art/ui")]));
    expect(describeRows(nested).slice(5)).toEqual(["H-3", "  [art] 2", "    >[ui] 1", "    art/hero.png", "  notes.txt"]);
  });

  it("reuses the built tree for the same section", () => {
    const a = flattenRows(changes, "tree").find((r) => r.type === "folder");
    const b = flattenRows(changes, "tree", new Set(["u:art"])).find((r) => r.type === "folder");
    expect(a?.type === "folder" && b?.type === "folder" && a.paths === b.paths).toBe(true);
  });

  it("stays quick for large change sets", () => {
    const many = set([], Array.from({ length: 20000 }, (_, i) => `assets/${i % 40}/${i % 7}/file${i}.png`));
    const start = performance.now();
    const rows = flattenRows(many, "tree");
    flattenRows(many, "tree", new Set(["u:assets/0"]));
    expect(visibleFiles(rows)).toHaveLength(20000);
    expect(performance.now() - start).toBeLessThan(2000);
  });
});

describe("navigation", () => {
  const changes = set(["b/one.txt"], ["a/x/1.txt", "a/x/2.txt", "a/y.txt", "c.txt"]);
  const rows = flattenRows(changes, "tree");
  const sel = (path: string, staged = false) => ({ path, staged });

  it("lists visible files in display order", () => {
    expect(visibleFiles(rows)).toEqual([sel("b/one.txt", true), sel("a/x/1.txt"), sel("a/x/2.txt"), sel("a/y.txt"), sel("c.txt")]);
    expect(visibleFiles(flattenRows(changes, "tree", new Set(["u:a/x"])))).toEqual([sel("b/one.txt", true), sel("a/y.txt"), sel("c.txt")]);
  });

  it("steps through visible files and stops at the ends", () => {
    expect(nextFile(rows, sel("b/one.txt", true), 1)).toEqual(sel("a/x/1.txt"));
    expect(nextFile(rows, sel("a/y.txt"), -1)).toEqual(sel("a/x/2.txt"));
    expect(nextFile(rows, sel("c.txt"), 1)).toEqual(sel("c.txt"));
    expect(nextFile(rows, sel("b/one.txt", true), -1)).toEqual(sel("b/one.txt", true));
  });

  it("starts at the first file without a listed selection", () => {
    expect(nextFile(rows, null, 1)).toEqual(sel("b/one.txt", true));
    expect(nextFile(rows, sel("gone.txt"), -1)).toEqual(sel("b/one.txt", true));
    expect(nextFile([], null, 1)).toBeNull();
  });

  it("moves from the collapsed folder hiding the selection", () => {
    const folded = flattenRows(changes, "tree", new Set(["u:a"]));
    expect(rowIndexOf(folded, sel("a/x/2.txt"))).toBe(-1);
    expect(folded[hiddenIn(folded, sel("a/x/2.txt"))]).toMatchObject({ type: "folder", path: "a" });
    expect(nextFile(folded, sel("a/x/2.txt"), 1)).toEqual(sel("c.txt"));
    expect(nextFile(folded, sel("a/x/2.txt"), -1)).toEqual(sel("b/one.txt", true));
    const end = flattenRows(set(["b.txt"], ["a/x.txt"]), "tree", new Set(["u:a"]));
    expect(nextFile(end, sel("a/x.txt"), 1)).toBeNull();
    expect(nextFile(end, sel("a/x.txt"), -1)).toEqual(sel("b.txt", true));
  });

  it("finds the deepest collapsed folder hiding a file", () => {
    const folded = flattenRows(changes, "tree", new Set(["u:a/x"]));
    expect(folded[hiddenIn(folded, sel("a/x/1.txt"))]).toMatchObject({ path: "a/x" });
    expect(hiddenIn(folded, sel("a/x/1.txt", true))).toBe(-1);
    expect(hiddenIn(folded, sel("a/y.txt"))).toBe(-1);
    expect(hiddenIn(folded, null)).toBe(-1);
    expect(rowIndexOf(folded, null)).toBe(-1);
  });

  it("finds a file's parent folder row", () => {
    const at = (path: string, staged = false) => rowIndexOf(rows, sel(path, staged));
    expect(rows[parentFolder(rows, at("a/x/1.txt"))]).toMatchObject({ path: "a/x" });
    expect(rows[parentFolder(rows, at("a/y.txt"))]).toMatchObject({ path: "a" });
    expect(parentFolder(rows, at("c.txt"))).toBe(-1);
    expect(parentFolder(rows, 0)).toBe(-1);
    const broken: ChangeRow[] = [{ type: "header", staged: false, count: 1 }, { type: "file", staged: false, file: file("x/y.txt"), depth: 1 }];
    expect(parentFolder(broken, 1)).toBe(-1);
    expect(parentFolder(broken.slice(1), 0)).toBe(-1);
  });
});

describe("treeRows", () => {
  const files = [{ path: "src/b.go" }, { path: "a/b/c/one.txt" }, { path: "a/b/c/d/two.txt" }, { path: "top.txt" }, { path: "src/a.go" }];
  const show = (rows: ReturnType<typeof treeRows<{ path: string }>>) =>
    rows.map((r) => (r.type === "folder" ? `${r.depth}${r.open ? "v" : ">"}${r.label}(${r.count})` : `${r.depth}:${r.file.path}`));

  it("lists folders first with compressed chains, then files", () => {
    expect(show(treeRows(files))).toEqual(["0va/b/c(2)", "1vd(1)", "2:a/b/c/d/two.txt", "1:a/b/c/one.txt", "0vsrc(2)", "1:src/a.go", "1:src/b.go", "0:top.txt"]);
  });

  it("hides the children of collapsed folders by full path", () => {
    expect(show(treeRows(files, new Set(["a/b/c/d", "src"])))).toEqual(["0va/b/c(2)", "1>d(1)", "1:a/b/c/one.txt", "0>src(2)", "0:top.txt"]);
    expect(treeRows([])).toEqual([]);
  });
});
