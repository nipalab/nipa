import type { ChangeSet, FileChange } from "@/api/desktop";

// changeTree turns the Changes tab's sections into the rows the file list
// shows: the flat list, or a folder tree with single-child folder chains
// compressed ("a/b/c") and collapsed folders hiding their children.

export type Selection = { path: string; staged: boolean };
export type ChangesViewMode = "list" | "tree";

export type ChangeRow =
  | { type: "header"; staged: boolean; count: number }
  | { type: "folder"; staged: boolean; path: string; label: string; depth: number; count: number; paths: string[]; open: boolean }
  | { type: "file"; staged: boolean; file: FileChange; depth?: number };

export type FolderNode<F extends { path: string } = FileChange> = {
  path: string;
  label: string;
  folders: FolderNode<F>[];
  files: F[];
  count: number;
  paths: string[];
};

const collator = new Intl.Collator(undefined, { numeric: true });
const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);

// folderKey names a folder of one section in the collapsed set.
export const folderKey = (staged: boolean, path: string) => `${staged ? "s" : "u"}:${path}`;

type Draft<F> = { name: string; folders: Map<string, Draft<F>>; files: F[] };

function finish<F extends { path: string }>(draft: Draft<F>, parent: string, label: string): FolderNode<F> {
  // Merge a folder that holds only one subfolder into it.
  let d = draft;
  let name = label;
  while (d.files.length === 0 && d.folders.size === 1) {
    const [only] = d.folders.values();
    name = `${name}/${only.name}`;
    d = only;
  }
  const path = parent ? `${parent}/${name}` : name;
  const folders = [...d.folders.values()].sort((a, b) => collator.compare(a.name, b.name)).map((f) => finish(f, path, f.name));
  const files = [...d.files].sort((a, b) => collator.compare(baseName(a.path), baseName(b.path)));
  const paths: string[] = [];
  for (const f of folders) for (const p of f.paths) paths.push(p);
  for (const f of files) paths.push(f.path);
  return { path, label: name, folders, files, count: paths.length, paths };
}

// buildTree groups files (one section's, or any list with paths) by folder.
// The returned root has an empty path and label; its folders and files are
// the top level.
export function buildTree<F extends { path: string }>(files: readonly F[]): FolderNode<F> {
  const root: Draft<F> = { name: "", folders: new Map(), files: [] };
  for (const file of files) {
    const parts = file.path.split("/");
    let at = root;
    for (let i = 0; i < parts.length - 1; i++) {
      let next = at.folders.get(parts[i]);
      if (!next) {
        next = { name: parts[i], folders: new Map(), files: [] };
        at.folders.set(parts[i], next);
      }
      at = next;
    }
    at.files.push(file);
  }
  // The root itself is never compressed: its children are the top level.
  const folders = [...root.folders.values()].sort((a, b) => collator.compare(a.name, b.name)).map((f) => finish(f, "", f.name));
  const top = [...root.files].sort((a, b) => collator.compare(a.path, b.path));
  const paths: string[] = [];
  for (const f of folders) for (const p of f.paths) paths.push(p);
  for (const f of top) paths.push(f.path);
  return { path: "", label: "", folders, files: top, count: paths.length, paths };
}

// Trees are cached per section array, so toggling a folder only re-walks.
const trees = new WeakMap<FileChange[], FolderNode>();

function treeOf(files: FileChange[]): FolderNode {
  let tree = trees.get(files);
  if (!tree) {
    tree = buildTree(files);
    trees.set(files, tree);
  }
  return tree;
}

function walk(node: FolderNode, staged: boolean, depth: number, collapsed: Set<string>, rows: ChangeRow[]) {
  for (const f of node.folders) {
    const open = !collapsed.has(folderKey(staged, f.path));
    rows.push({ type: "folder", staged, path: f.path, label: f.label, depth, count: f.count, paths: f.paths, open });
    if (open) walk(f, staged, depth + 1, collapsed, rows);
  }
  for (const file of node.files) rows.push({ type: "file", staged, file, depth });
}

// flattenRows lists the rows to display: a header per non-empty section,
// then its files (list) or its folders and files (tree).
export function flattenRows(changes: ChangeSet, mode: ChangesViewMode = "list", collapsed: Set<string> = new Set()): ChangeRow[] {
  const rows: ChangeRow[] = [];
  for (const [staged, files] of [
    [true, changes.staged],
    [false, changes.unstaged],
  ] as const) {
    if (files.length === 0) continue;
    rows.push({ type: "header", staged, count: files.length });
    if (mode === "tree") walk(treeOf(files), staged, 0, collapsed, rows);
    else for (const file of files) rows.push({ type: "file", staged, file });
  }
  return rows;
}

// visibleFiles is the display order of the file rows.
export const visibleFiles = (rows: ChangeRow[]): Selection[] => rows.flatMap((r) => (r.type === "file" ? [{ path: r.file.path, staged: r.staged }] : []));

export const rowIndexOf = (rows: ChangeRow[], sel: Selection | null): number =>
  sel ? rows.findIndex((r) => r.type === "file" && r.staged === sel.staged && r.file.path === sel.path) : -1;

const contains = (folder: string, path: string) => path.startsWith(`${folder}/`);

// hiddenIn is the row of the collapsed folder that hides sel, or -1.
export function hiddenIn(rows: ChangeRow[], sel: Selection | null): number {
  if (!sel) return -1;
  let found = -1;
  for (let i = 0; i < rows.length; i++) {
    const r = rows[i];
    if (r.type === "folder" && r.staged === sel.staged && !r.open && contains(r.path, sel.path)) found = i;
  }
  return found;
}

// nextFile is the file by rows away from sel in display order. A selection
// inside a collapsed folder moves from that folder's row; no selection (or
// one no longer listed) goes to the first file. null means stay.
export function nextFile(rows: ChangeRow[], sel: Selection | null, by: number): Selection | null {
  const files = visibleFiles(rows);
  if (files.length === 0) return null;
  const at = rowIndexOf(rows, sel);
  if (at >= 0) {
    const pos = files.findIndex((f) => f.path === sel!.path && f.staged === sel!.staged);
    return files[Math.max(0, Math.min(files.length - 1, pos + by))];
  }
  const anchor = hiddenIn(rows, sel);
  if (anchor < 0) return files[0];
  const dir = by >= 0 ? 1 : -1;
  for (let i = anchor + dir; i >= 0 && i < rows.length; i += dir) {
    const r = rows[i];
    if (r.type === "file") return { path: r.file.path, staged: r.staged };
  }
  return null;
}

// parentFolder is the row of the folder directly holding the file at index.
export function parentFolder(rows: ChangeRow[], index: number): number {
  const row = rows[index];
  if (row?.type !== "file" || !row.depth) return -1;
  for (let i = index - 1; i >= 0; i--) {
    const r = rows[i];
    if (r.type === "header") return -1;
    if (r.type === "folder" && r.depth === row.depth - 1) return i;
  }
  return -1;
}

// TreeRow is a row of a plain file tree, with no sections or staging.
export type TreeRow<F> = { type: "folder"; path: string; label: string; depth: number; count: number; open: boolean } | { type: "file"; file: F; depth: number };

function walkPlain<F extends { path: string }>(node: FolderNode<F>, depth: number, collapsed: ReadonlySet<string>, rows: TreeRow<F>[]) {
  for (const f of node.folders) {
    const open = !collapsed.has(f.path);
    rows.push({ type: "folder", path: f.path, label: f.label, depth, count: f.count, open });
    if (open) walkPlain(f, depth + 1, collapsed, rows);
  }
  for (const file of node.files) rows.push({ type: "file", file, depth });
}

// treeRows lists files as a folder tree; a folder whose path is in collapsed
// hides its children.
export function treeRows<F extends { path: string }>(files: readonly F[], collapsed: ReadonlySet<string> = new Set()): TreeRow<F>[] {
  const rows: TreeRow<F>[] = [];
  walkPlain(buildTree(files), 0, collapsed, rows);
  return rows;
}
