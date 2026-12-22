import type { DiffHunkResponse, DiffLineResponse } from '../../api/models'

export type ViewMode = 'split' | 'unified'

// initialViewMode is split, except on phones where half the width is too narrow
// for code.
export function initialViewMode(): ViewMode {
  return window.matchMedia?.('(max-width: 600px)')?.matches ? 'unified' : 'split'
}

export interface LineRow {
  kind: 'line'
  left?: DiffLineResponse
  right?: DiffLineResponse
}

export interface HunkRow {
  kind: 'hunk'
  hunk: DiffHunkResponse
}

export type DiffRow = LineRow | HunkRow

// splitRows turns the hunks' line streams into split-view rows: a remove run is
// paired one-to-one with the add run that follows it, the shorter side is
// padded, and context lines sit on both sides of one row.
export function splitRows(hunks: DiffHunkResponse[]): DiffRow[] {
  const rows: DiffRow[] = []
  for (const hunk of hunks) {
    rows.push({ kind: 'hunk', hunk })
    let i = 0
    while (i < hunk.lines.length) {
      const line = hunk.lines[i]
      if (line.kind !== 'remove' && line.kind !== 'add') {
        rows.push({ kind: 'line', left: line, right: line })
        i++
        continue
      }
      const removes: DiffLineResponse[] = []
      const adds: DiffLineResponse[] = []
      while (i < hunk.lines.length && hunk.lines[i].kind === 'remove') {
        removes.push(hunk.lines[i])
        i++
      }
      while (i < hunk.lines.length && hunk.lines[i].kind === 'add') {
        adds.push(hunk.lines[i])
        i++
      }
      const pairs = Math.max(removes.length, adds.length)
      for (let j = 0; j < pairs; j++) {
        rows.push({ kind: 'line', left: removes[j], right: adds[j] })
      }
    }
  }
  return rows
}

// unifiedRows keeps the hunks' own order (a remove run, then the add run), one
// row per line. A changed line only fills its own side, so a thread or draft
// anchored to it lands under that line and nowhere else.
export function unifiedRows(hunks: DiffHunkResponse[]): DiffRow[] {
  const rows: DiffRow[] = []
  for (const hunk of hunks) {
    rows.push({ kind: 'hunk', hunk })
    for (const line of hunk.lines) {
      rows.push({
        kind: 'line',
        left: line.kind === 'add' ? undefined : line,
        right: line.kind === 'remove' ? undefined : line,
      })
    }
  }
  return rows
}

// lineNumberDigits is how many digits the widest line number needs, so the
// gutter can grow with the file.
export function lineNumberDigits(hunks: DiffHunkResponse[]): number {
  let max = 0
  for (const hunk of hunks) {
    max = Math.max(max, hunk.old_start + hunk.old_lines, hunk.new_start + hunk.new_lines)
  }
  return Math.max(3, String(max).length)
}
