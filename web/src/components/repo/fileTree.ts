// fileTree turns a flat list of changed files into the rows of a folder tree:
// folders sorted before files, single-child folder chains compressed into one
// row ("a/b/c"), and collapsed folders hiding their children.

export type FileTreeRow<F> =
  | { type: 'folder'; path: string; label: string; depth: number; count: number; open: boolean }
  | { type: 'file'; file: F; name: string; depth: number }

interface Draft<F> {
  name: string
  folders: Map<string, Draft<F>>
  files: F[]
}

const collator = new Intl.Collator(undefined, { numeric: true })

export const baseName = (path: string) => path.slice(path.lastIndexOf('/') + 1)

function draft<F>(name: string): Draft<F> {
  return { name, folders: new Map(), files: [] }
}

function size<F>(d: Draft<F>): number {
  let n = d.files.length
  for (const f of d.folders.values()) n += size(f)
  return n
}

function walk<F extends { path: string }>(
  node: Draft<F>,
  parent: string,
  depth: number,
  collapsed: ReadonlySet<string>,
  rows: FileTreeRow<F>[],
) {
  const folders = [...node.folders.values()].sort((a, b) => collator.compare(a.name, b.name))
  for (const folder of folders) {
    // Merge a folder that holds only one subfolder into it.
    let d = folder
    let label = folder.name
    while (d.files.length === 0 && d.folders.size === 1) {
      const [only] = d.folders.values()
      label = `${label}/${only.name}`
      d = only
    }
    const path = parent ? `${parent}/${label}` : label
    const open = !collapsed.has(path)
    rows.push({ type: 'folder', path, label, depth, count: size(d), open })
    if (open) walk(d, path, depth + 1, collapsed, rows)
  }
  const files = [...node.files].sort((a, b) => collator.compare(baseName(a.path), baseName(b.path)))
  for (const file of files) rows.push({ type: 'file', file, name: baseName(file.path), depth })
}

// fileTreeRows lists the rows to display for files as a folder tree. A folder
// is collapsed when its full path (as in the row's path) is in collapsed.
export function fileTreeRows<F extends { path: string }>(
  files: readonly F[],
  collapsed: ReadonlySet<string> = new Set(),
): FileTreeRow<F>[] {
  const root = draft<F>('')
  for (const file of files) {
    const parts = file.path.split('/')
    let at = root
    for (const part of parts.slice(0, -1)) {
      let next = at.folders.get(part)
      if (!next) {
        next = draft<F>(part)
        at.folders.set(part, next)
      }
      at = next
    }
    at.files.push(file)
  }
  const rows: FileTreeRow<F>[] = []
  walk(root, '', 0, collapsed, rows)
  return rows
}
