import { describe, expect, it } from 'vitest'
import { baseName, fileTreeRows, type FileTreeRow } from './fileTree'

const f = (path: string) => ({ path })

const describeRows = (rows: FileTreeRow<{ path: string }>[]) =>
  rows.map((r) =>
    r.type === 'folder'
      ? `${'  '.repeat(r.depth)}${r.open ? 'v' : '>'} ${r.label} (${r.count})`
      : `${'  '.repeat(r.depth)}${r.name}`,
  )

describe('fileTreeRows', () => {
  it('groups files by folder, folders first, in natural order', () => {
    const rows = fileTreeRows([f('z.txt'), f('src/b.go'), f('src/a10.go'), f('src/a2.go'), f('art/hero.png'), f('a.txt')])
    expect(describeRows(rows)).toEqual([
      'v art (1)',
      '  hero.png',
      'v src (3)',
      '  a2.go',
      '  a10.go',
      '  b.go',
      'a.txt',
      'z.txt',
    ])
  })

  it('compresses single-child folder chains and counts nested files', () => {
    const rows = fileTreeRows([f('a/b/c/one.txt'), f('a/b/c/d/two.txt'), f('a/b/c/d/three.txt')])
    expect(describeRows(rows)).toEqual(['v a/b/c (3)', '  v d (2)', '    three.txt', '    two.txt', '  one.txt'])
    const nested = rows[1]
    expect(nested.type === 'folder' && nested.path).toBe('a/b/c/d')
  })

  it('hides the children of collapsed folders', () => {
    const rows = fileTreeRows([f('src/x/a.go'), f('src/y.go'), f('src/x/b.go')], new Set(['src/x']))
    expect(describeRows(rows)).toEqual(['v src (3)', '  > x (2)', '  y.go'])
    expect(describeRows(fileTreeRows([f('src/a.go')], new Set(['src'])))).toEqual(['> src (1)'])
  })

  it('keeps the original file objects', () => {
    const file = { path: 'docs/readme.md', extra: 1 }
    const row = fileTreeRows([file]).find((r) => r.type === 'file')
    expect(row?.type === 'file' && row.file).toBe(file)
    expect(fileTreeRows([])).toEqual([])
  })

  it('takes the base name of a path', () => {
    expect(baseName('a/b/c.txt')).toBe('c.txt')
    expect(baseName('c.txt')).toBe('c.txt')
  })
})
