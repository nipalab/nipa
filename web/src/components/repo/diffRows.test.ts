import { afterEach, describe, expect, it, vi } from 'vitest'
import type { DiffHunkResponse } from '../../api/models'
import { initialViewMode, lineNumberDigits, splitRows, unifiedRows, type DiffRow } from './diffRows'

const hunk: DiffHunkResponse = {
  old_start: 1,
  old_lines: 4,
  new_start: 1,
  new_lines: 3,
  lines: [
    { kind: 'context', old_line: 1, new_line: 1, text: 'top' },
    { kind: 'remove', old_line: 2, text: 'old a' },
    { kind: 'remove', old_line: 3, text: 'old b' },
    { kind: 'add', new_line: 2, text: 'new a' },
    { kind: 'context', old_line: 4, new_line: 3, text: 'end' },
  ],
}

function texts(rows: DiffRow[]) {
  return rows.map((row) => (row.kind === 'hunk' ? '@@' : [row.left?.text, row.right?.text]))
}

afterEach(() => vi.unstubAllGlobals())

describe('diff rows', () => {
  it('pairs changed lines side by side and pads the short side', () => {
    expect(texts(splitRows([hunk]))).toEqual([
      '@@',
      ['top', 'top'],
      ['old a', 'new a'],
      ['old b', undefined],
      ['end', 'end'],
    ])
  })

  it('lists one line per unified row, removes before adds', () => {
    expect(texts(unifiedRows([hunk]))).toEqual([
      '@@',
      ['top', 'top'],
      ['old a', undefined],
      ['old b', undefined],
      [undefined, 'new a'],
      ['end', 'end'],
    ])
  })

  it('sizes the gutter for the widest line number', () => {
    expect(lineNumberDigits([])).toBe(3)
    expect(lineNumberDigits([hunk])).toBe(3)
    expect(lineNumberDigits([hunk, { ...hunk, old_start: 9, new_start: 123456 }])).toBe(6)
  })

  it('starts unified on phones and split elsewhere', () => {
    vi.stubGlobal('matchMedia', () => ({ matches: true }))
    expect(initialViewMode()).toBe('unified')
    vi.stubGlobal('matchMedia', () => ({ matches: false }))
    expect(initialViewMode()).toBe('split')
    vi.stubGlobal('matchMedia', undefined)
    expect(initialViewMode()).toBe('split')
  })
})
