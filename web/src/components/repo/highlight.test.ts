import { describe, expect, it } from 'vitest'
import type { DiffHunkResponse, DiffLineResponse } from '../../api/models'
import { highlightHunks, highlightLines, type CodeSegment } from './highlight'
import { MAX_HIGHLIGHT_CHARS, MAX_HIGHLIGHT_LINES, MAX_HIGHLIGHT_LINE_CHARS, canHighlight } from './useDiffHighlight'

const join = (segments: CodeSegment[] | undefined) => segments?.map((segment) => segment.text).join('')
const colorOf = (segments: CodeSegment[] | undefined, text: string) =>
  segments?.find((segment) => segment.text.includes(text))?.style?.color

function hunkOf(lines: DiffLineResponse[]): DiffHunkResponse {
  return { old_start: 1, old_lines: lines.length, new_start: 1, new_lines: lines.length, lines }
}

describe('highlightLines', () => {
  it.each([
    ['go', 'package main\n\n\nfunc main() {\n\ts := `raw\n  text`\n\treturn // done \n}'],
    ['tsx', 'const a = <A b="c">{`x ${y}`}</A>\n\n  // é ✓\t\nexport {}'],
    ['markdown', '# Title\r\n\n**bold** `code`\r\n- item'],
    ['markup', '<a href="x">\n  &amp; text\n</a>'],
    ['no-such-language', 'a\n\nb'],
  ])('keeps %s text exactly', (language, code) => {
    expect(highlightLines(code, language).map(join)).toEqual(code.split('\n'))
  })

  it('colours tokens and leaves ordinary text without a style', () => {
    const [line] = highlightLines('return x', 'go')
    expect(line[0]).toMatchObject({ text: 'return', style: { color: '#ff7b72' } })
    expect(line[1].style).toBeUndefined()
  })

  it('merges neighbours that look the same', () => {
    expect(highlightLines('a.b(c);', 'c').at(0)?.some((s, i, all) => i > 0 && all[i - 1].style === s.style)).toBe(false)
  })
})

describe('highlightHunks', () => {
  it('tokenizes each side as joined text, so constructs spanning lines keep their colour', () => {
    const open: DiffLineResponse = { kind: 'add', new_line: 1, text: '/* starts' }
    const shared: DiffLineResponse = { kind: 'context', old_line: 1, new_line: 2, text: 'return 1' }
    const close: DiffLineResponse = { kind: 'add', new_line: 3, text: 'ends */' }
    const removed: DiffLineResponse = { kind: 'remove', old_line: 2, text: 'return 2' }
    const tokens = highlightHunks([hunkOf([open, shared, close, removed])], 'main.go')

    expect(colorOf(tokens.new.get(shared), 'return')).toBe('var(--fgColor-muted)')
    expect(colorOf(tokens.old.get(shared), 'return')).toBe('#ff7b72')
    expect(tokens.old.has(open)).toBe(false)
    expect(tokens.new.has(removed)).toBe(false)
    expect(join(tokens.old.get(removed))).toBe('return 2')
  })

  it('drops the colours of a line whose text would not match', () => {
    const odd: DiffLineResponse = { kind: 'add', new_line: 1, text: 'a\nb' }
    expect(highlightHunks([hunkOf([odd])], 'main.go').new.has(odd)).toBe(false)
  })
})

describe('canHighlight', () => {
  const lines = (count: number, text = 'x') =>
    hunkOf(Array.from({ length: count }, (_, index) => ({ kind: 'add', new_line: index + 1, text })))

  it('accepts known languages of a reasonable size', () => {
    expect(canHighlight([lines(MAX_HIGHLIGHT_LINES)], 'a.go')).toBe(true)
  })

  it('leaves unknown languages, empty and oversized diffs plain', () => {
    expect(canHighlight([lines(1)], 'notes.txt')).toBe(false)
    expect(canHighlight([], 'a.go')).toBe(false)
    expect(canHighlight([lines(MAX_HIGHLIGHT_LINES), lines(1)], 'a.go')).toBe(false)
    expect(canHighlight([lines(1, 'x'.repeat(MAX_HIGHLIGHT_LINE_CHARS + 1))], 'a.go')).toBe(false)
    expect(canHighlight([lines(MAX_HIGHLIGHT_CHARS / 1000 + 1, 'x'.repeat(1000))], 'a.go')).toBe(false)
  })
})
