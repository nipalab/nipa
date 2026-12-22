import { act } from 'react'
import type { ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it } from 'vitest'
import type { DiffFileResponse, ThreadResponse } from '../../api/models'
import { DiffView, ThreadCodeContext } from './DiffView'
import { MAX_HIGHLIGHT_LINE_CHARS } from './useDiffHighlight'

const mounted: Array<ReturnType<typeof createRoot>> = []

async function render(node: ReactNode) {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  mounted.push(root)
  await act(async () => {
    root.render(<MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>{node}</MemoryRouter>)
  })
  return container
}

async function waitFor(condition: () => boolean) {
  for (let i = 0; i < 100; i++) {
    if (condition()) return
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
  }
  throw new Error('timed out waiting for condition')
}

function button(container: HTMLElement, text: string) {
  return [...container.querySelectorAll('button')].find((entry) => entry.textContent === text) as HTMLElement
}

function click(element: Element | null) {
  act(() => {
    ;(element as HTMLElement).dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
}

const file: DiffFileResponse = {
  path: 'src/server/main.go',
  status: 'modified',
  binary: false,
  additions: 1,
  deletions: 2,
  hunks: [
    {
      old_start: 1,
      old_lines: 4,
      new_start: 1,
      new_lines: 3,
      lines: [
        { kind: 'context', old_line: 1, new_line: 1, text: 'package main' },
        { kind: 'remove', old_line: 2, text: 'var a = 1' },
        { kind: 'remove', old_line: 3, text: 'var b = 2' },
        { kind: 'add', new_line: 2, text: '\tvar c = "3" // three' },
        { kind: 'context', old_line: 4, new_line: 3, text: 'func main() {}', no_newline: true },
      ],
    },
  ],
}

function threadAt(id: string, body: string, at: Partial<ThreadResponse>): ThreadResponse {
  const user = { user_id: 'u2', name: 'Rev' }
  const time = '2024-01-01T00:00:00Z'
  return {
    id,
    merge_request_id: 1,
    file_path: file.path,
    side: 'right',
    outdated: false,
    resolved: false,
    created_by: user,
    created_at: time,
    updated_at: time,
    comments: [{ id: `${id}-c`, thread_id: id, user, body, system: false, created_at: time, updated_at: time }],
    ...at,
  }
}

const threads = [
  threadAt('t-old', 'about the removed line', { side: 'left', old_line: 2 }),
  threadAt('t-new', 'about the added line', { new_line: 2 }),
]

const rowTexts = (container: HTMLElement) =>
  [...container.querySelectorAll('tr')].map((row) =>
    [...row.querySelectorAll('td')].map((cell) => cell.textContent ?? '').join('|'),
  )
const codeTexts = (container: HTMLElement) =>
  [...container.querySelectorAll('.nipa-diff-code')].map((cell) => cell.textContent)
const highlighted = (container: HTMLElement) => container.querySelector('.nipa-diff-code span[style]') !== null

afterEach(async () => {
  await act(async () => {
    for (const root of mounted.splice(0)) root.unmount()
  })
  document.body.innerHTML = ''
})

describe('unified view', () => {
  it('shows the remove run, then the add run, without blank rows', async () => {
    const container = await render(<DiffView files={[file]} />)
    click(button(container, 'Unified'))
    expect(rowTexts(container)).toEqual([
      '@@ -1,4 +1,3 @@',
      '1|1|package main',
      '2||var a = 1',
      '3||var b = 2',
      '|2|\tvar c = "3" // three',
      '4|3|func main() {} \\ No newline at end of file',
    ])
  })

  it('tints added and removed lines', async () => {
    const container = await render(<DiffView files={[file]} />)
    click(button(container, 'Unified'))
    const kinds = [...container.querySelectorAll('.nipa-diff-code')].map((cell) => cell.className.split(' ')[1])
    expect(kinds).toEqual([
      'nipa-diff-context',
      'nipa-diff-remove',
      'nipa-diff-remove',
      'nipa-diff-add',
      'nipa-diff-context',
    ])
    expect(container.querySelectorAll('.nipa-diff-num.nipa-diff-add')).toHaveLength(2)
    expect(container.querySelector('.nipa-diff-empty')).toBeNull()
  })
})

describe('split view', () => {
  it('tints each side and pads the short one', async () => {
    const container = await render(<DiffView files={[file]} />)
    const padded = [...container.querySelectorAll('tr')].find((row) => row.textContent?.includes('var b'))
    expect([...(padded?.querySelectorAll('.nipa-diff-code') ?? [])].map((cell) => cell.className)).toEqual([
      'nipa-diff-code nipa-diff-remove',
      'nipa-diff-code nipa-diff-empty',
    ])
  })
})

describe('threads and drafts', () => {
  it.each([
    ['Unified', 'var a = 1', 'var c'],
    ['Split', 'var a = 1', 'var a = 1'],
  ])('sit under their own line in the %s view', async (mode, oldLine, newLine) => {
    const container = await render(
      <DiffView files={[file]} threads={threads} canComment draftAnchor={{ filePath: file.path, newLine: 2 }} />,
    )
    click(button(container, mode))
    const rows = rowTexts(container)
    const under = (text: string) => rows[rows.findIndex((row) => row.includes(text)) + 1]
    expect(under(oldLine)).toContain('about the removed line')
    expect(under(newLine)).toContain('about the added line')
    expect(under(newLine)).toContain('a comment on src/server/main.go:2')
    if (mode === 'Unified') {
      expect(under(oldLine)).not.toContain('about the added line')
      expect(under(oldLine)).not.toContain('a comment on')
    }
  })

  it('anchors a comment to the clicked side in the unified view', async () => {
    const anchors: unknown[] = []
    const container = await render(<DiffView files={[file]} canComment onStartThread={(anchor) => anchors.push(anchor)} />)
    click(button(container, 'Unified'))
    const buttons = [...container.querySelectorAll('[aria-label="Comment on line 2"]')]
    expect(buttons).toHaveLength(2)
    buttons.forEach(click)
    expect(anchors).toEqual([
      { filePath: file.path, oldLine: 2 },
      { filePath: file.path, newLine: 2 },
    ])
  })
})

describe('syntax highlighting', () => {
  it('colours the code without changing its text', async () => {
    const container = await render(<DiffView files={[file]} />)
    const before = ['package main', 'package main', 'var a = 1', '\tvar c = "3" // three', 'var b = 2', '']
    await waitFor(() => highlighted(container))
    expect(codeTexts(container).slice(0, 6)).toEqual(before)
    click(button(container, 'Unified'))
    expect(highlighted(container)).toBe(true)
    expect(codeTexts(container)[3]).toBe('\tvar c = "3" // three')
  })

  it('leaves unknown languages and oversized files plain', async () => {
    const text = `return ${'1'.repeat(MAX_HIGHLIGHT_LINE_CHARS)}`
    const big: DiffFileResponse = {
      ...file,
      path: 'big.go',
      hunks: [{ old_start: 1, old_lines: 1, new_start: 0, new_lines: 0, lines: [{ kind: 'remove', old_line: 1, text }] }],
    }
    const container = await render(<DiffView files={[{ ...file, path: 'notes.txt' }, big, file]} />)
    const card = (path: string) => document.getElementById(`file-${path}`) as HTMLElement
    await waitFor(() => highlighted(card(file.path)))
    expect(highlighted(card('notes.txt'))).toBe(false)
    expect(highlighted(card('big.go'))).toBe(false)
    expect(container.textContent).toContain(text)
  })

  it('highlights the snippet of a thread and marks its line', async () => {
    const container = await render(
      <ThreadCodeContext files={[file]} filePath={file.path} side="right" newLine={2} radius={1} />,
    )
    await waitFor(() => highlighted(container))
    expect(codeTexts(container)).toEqual(['var b = 2', '\tvar c = "3" // three', 'func main() {} \\ No newline at end of file'])
    expect(container.querySelector('[data-anchor]')?.textContent).toContain('var c')
  })

  it('shows no snippet when the line or file is gone', async () => {
    expect((await render(<ThreadCodeContext files={[file]} filePath={file.path} newLine={99} />)).innerHTML).toBe('')
    expect((await render(<ThreadCodeContext files={[]} filePath="x.go" newLine={1} />)).innerHTML).toBe('')
    const left = await render(<ThreadCodeContext files={[file]} filePath={file.path} side="left" oldLine={3} radius={0} />)
    expect(codeTexts(left)).toEqual(['var b = 2'])
  })
})

describe('file header', () => {
  it('shows both paths of a renamed file with the folders apart from the names', async () => {
    const renamed = { ...file, status: 'renamed', old_path: 'src/old.go' }
    const container = await render(<DiffView files={[renamed]} />)
    const path = container.querySelector('.nipa-diff-path')
    expect(path?.textContent).toBe('src/old.go → src/server/main.go')
    expect(path?.querySelector('.nipa-diff-path-dir')?.textContent).toBe('src/')
  })
})
