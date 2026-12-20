import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { clearSession } from '../api/client'

function jsonResponse(body: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body,
    text: async () => JSON.stringify(body),
  } as Response
}

function textResponse(text: string, contentType = 'text/plain; charset=utf-8'): Response {
  const blob = {
    size: text.length,
    type: contentType,
    text: async () => text,
    arrayBuffer: async () => new TextEncoder().encode(text).buffer,
  } as unknown as Blob
  return {
    ok: true,
    status: 200,
    headers: new Headers({ 'Content-Type': contentType }),
    blob: async () => blob,
    text: async () => text,
  } as Response
}

async function waitFor(condition: () => boolean, timeoutMs = 2000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (condition()) return
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
  }
  throw new Error('timed out waiting for condition')
}

async function waitForText(container: HTMLElement, text: string, timeoutMs = 2000) {
  await waitFor(() => container.textContent?.includes(text) ?? false, timeoutMs)
}

const ME = {
  id: '1',
  name: 'Alice',
  email: 'alice@example.com',
  photo_url: '',
  is_admin: true,
  is_super_admin: false,
  deleted: false,
}

const BRANCHES = [
  { id: '1', name: 'main', is_default: true, is_protected: false, commit_id: 'c2', updated_at: new Date().toISOString() },
]

function stubRepoRoutes(extra: (url: string, init?: RequestInit) => Response | null = () => null) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const custom = extra(url, init)
      if (custom) return custom
      if (url.includes('/auth/refresh')) {
        return jsonResponse({ access_token: 'token', token_type: 'Bearer', expires_in: 1800 })
      }
      if (url.includes('/api/v1/me')) return jsonResponse(ME)
      if (url.includes('/branches')) return jsonResponse(BRANCHES)
      if (url.includes('/permissions/me')) {
        return jsonResponse({ project_permission: 3, rules: [], defaults: [] })
      }
      return jsonResponse({ error: 'not found' }, 404)
    }),
  )
}

function findButton(text: string): HTMLButtonElement {
  const button = Array.from(document.querySelectorAll('button')).find((item) => item.textContent?.trim() === text)
  if (!button) throw new Error(`button ${text} not found`)
  return button as HTMLButtonElement
}

function byName(name: string): HTMLElement | null {
  const button = [...document.querySelectorAll<HTMLElement>('button')].find((entry) => entry.textContent?.trim() === name)
  if (button) return button
  return (
    [...document.querySelectorAll<HTMLElement>('[aria-label], [aria-labelledby]')].find(
      (element) =>
        element.getAttribute('aria-label') === name ||
        (element.getAttribute('aria-labelledby') ?? '')
          .split(' ')
          .some((id) => document.getElementById(id)?.textContent === name),
    ) ?? null
  )
}

async function openPicker(name: string): Promise<HTMLElement[]> {
  await act(async () => {
    byName(name)?.click()
  })
  await waitFor(() => document.querySelector('[role="option"]') !== null)
  return [...document.querySelectorAll<HTMLElement>('[role="option"]')]
}

async function pick(name: string, text: string) {
  const options = await openPicker(name)
  const option = options.find((entry) => entry.textContent?.includes(text))
  if (!option) throw new Error(`option ${text} not found in ${name}`)
  await act(async () => {
    option.click()
  })
}

async function closePicker() {
  await act(async () => {
    ;(document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  })
  await waitFor(() => document.querySelector('[role="option"]') === null)
}

function setInputValue(el: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
  setter?.call(el, value)
  el.dispatchEvent(new Event('input', { bubbles: true }))
}

function setTextareaValue(el: HTMLTextAreaElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set
  setter?.call(el, value)
  el.dispatchEvent(new Event('input', { bubbles: true }))
}

async function renderApp(url: string) {
  window.history.pushState({}, '', url)
  const container = document.createElement('div')
  container.id = 'root'
  document.body.appendChild(container)
  const root = createRoot(container)
  await act(async () => {
    root.render(<App />)
  })
  return { container, root }
}

beforeEach(() => {
  clearSession()
  window.history.pushState({}, '', '/')
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('RepoPage', () => {
  it('renders the tree with last commits and the readme', async () => {
    const now = new Date().toISOString()
    stubRepoRoutes((url) => {
      if (url.includes('/tree?')) {
        return jsonResponse({
          path: '',
          latest_commit: { id: 'c2', message: 'update readme', author_name: 'Bob', created_at: now },
          entries: [
            {
              name: 'src',
              path: 'src',
              type: 'tree',
              last_commit: { id: 'c1', message: 'add sources', author_name: 'Alice', created_at: now },
            },
            {
              name: 'README.md',
              path: 'README.md',
              type: 'file',
              size_bytes: 12,
              hash: 'aabbccddeeff',
              last_commit: { id: 'c2', message: 'update readme', author_name: 'Bob', created_at: now },
            },
          ],
        })
      }
      if (url.includes('/blob?') && url.includes('README.md')) {
        return textResponse('# Hello Nipa\n\nWelcome to the repo.')
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game')
    await waitForText(container, 'Hello Nipa')
    expect(container.textContent).toContain('update readme')
    expect(container.textContent).toContain('add sources')
    expect(container.querySelector('h1')?.textContent).toBe('Hello Nipa')
    expect(container.querySelector('a[href="/acme/game/tree/main/src"]')).not.toBeNull()
    expect(container.querySelector('a[href="/acme/game/blob/main/README.md"]')).not.toBeNull()
    expect(container.querySelector('a[href="/acme/game/commits?branch=main"]')).not.toBeNull()
    act(() => root.unmount())
  })

  it('shows an empty state for a branch without commits', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/branches')) {
        return jsonResponse([
          { id: '1', name: 'main', is_default: true, is_protected: false, updated_at: new Date().toISOString() },
        ])
      }
      if (url.includes('/tree?')) return jsonResponse({ path: '', entries: [] })
      return null
    })

    const { container, root } = await renderApp('/acme/game')
    await waitForText(container, 'This branch has no commits yet.')
    act(() => root.unmount())
  })

  it('shows an empty state for a project without branches instead of an error', async () => {
    const treeCalls: string[] = []
    stubRepoRoutes((url) => {
      if (url.includes('/branches')) return jsonResponse([])
      if (url.includes('/tree?')) {
        treeCalls.push(url)
        return jsonResponse({ error: 'record not found' }, 404)
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game')
    await waitForText(container, 'This repository is empty.')
    expect(container.textContent).not.toContain('Request failed')
    expect(treeCalls).toHaveLength(0)
    act(() => root.unmount())
  })

  it('shows an empty state for commits of a project without branches', async () => {
    const commitCalls: string[] = []
    stubRepoRoutes((url) => {
      if (url.includes('/branches')) return jsonResponse([])
      if (url.includes('/commits')) {
        commitCalls.push(url)
        return jsonResponse({ error: 'record not found' }, 404)
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/commits')
    await waitForText(container, 'This repository is empty.')
    expect(container.textContent).not.toContain('Request failed')
    expect(commitCalls).toHaveLength(0)
    act(() => root.unmount())
  })

  it('redirects legacy query-param URLs to path URLs', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/tree?')) return jsonResponse({ path: 'src', entries: [] })
      return null
    })

    const { root } = await renderApp('/acme/game?rev=main&path=src')
    await waitFor(() => window.location.pathname === '/acme/game/tree/main/src')
    act(() => root.unmount())
  })

  it('resolves branch names containing slashes', async () => {
    const urls: string[] = []
    stubRepoRoutes((url) => {
      if (url.includes('/tree?')) {
        urls.push(url)
        return jsonResponse({ path: '', entries: [] })
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/tree/feature%2Fx')
    await waitFor(() => urls.length > 0)
    expect(urls[0]).toContain('rev=feature%2Fx')
    await waitForText(container, 'This directory is empty.')
    act(() => root.unmount())
  })

  it('opens go-to-file and navigates to the selected file', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('recursive=1')) {
        return jsonResponse({
          path: '',
          entries: [{ name: 'main.ts', path: 'src/main.ts', type: 'file', size_bytes: 10, hash: 'aa' }],
        })
      }
      if (url.includes('/tree?')) return jsonResponse({ path: '', entries: [] })
      if (url.includes('/blob?')) return textResponse('const x = 1\n')
      return null
    })

    const { container, root } = await renderApp('/acme/game')
    await waitForText(container, 'Go to file')
    const openButton = Array.from(container.querySelectorAll('button')).find((button) =>
      button.textContent?.includes('Go to file'),
    )
    await act(async () => {
      openButton?.click()
    })
    await waitFor(() => document.body.textContent?.includes('src/main.ts') ?? false)
    const fileButton = Array.from(document.body.querySelectorAll('button')).find((button) =>
      button.textContent?.includes('src/main.ts'),
    )
    await act(async () => {
      fileButton?.click()
    })
    await waitFor(() => window.location.pathname === '/acme/game/blob/main/src/main.ts')
    act(() => root.unmount())
  })
})

describe('RepoPage externals', () => {
  it('lists externals in the tree and explains a path inside one', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/tree?') && url.includes('path=vendor%2Fengine%2Fmath')) {
        return jsonResponse({
          path: 'vendor/engine/math',
          entries: [],
          external: {
            path: 'vendor/engine',
            url: '../engine',
            commit: 'e1',
            project: 'acme/engine',
            rev: 'e1',
            sub_path: 'math',
          },
        })
      }
      if (url.includes('/tree?')) {
        return jsonResponse({
          path: '',
          entries: [
            {
              name: 'engine',
              path: 'engine',
              type: 'external',
              kind: 'external',
              external: { path: 'engine', url: '../engine', commit: 'e1', project: 'acme/engine', rev: 'e1' },
            },
            { name: 'a.txt', path: 'a.txt', type: 'file' },
          ],
        })
      }
      return null
    })

    let view = await renderApp('/acme/game')
    await waitForText(view.container, 'External:')
    expect(view.container.querySelector('a[href="/acme/engine/tree/e1"]')?.textContent).toBe('engine')
    act(() => view.root.unmount())

    view = await renderApp('/acme/game/tree/main/vendor/engine/math')
    await waitForText(view.container, 'vendor/engine is an external')
    expect(view.container.textContent).not.toContain('This directory is empty.')
    const open = [...view.container.querySelectorAll('a')].find((a) => a.textContent === 'Open math there')
    expect(open?.getAttribute('href')).toBe('/acme/engine/tree/e1/math')
    act(() => view.root.unmount())
  })

  it('shows pin changes on the commit page', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/commits/c2/diff')) {
        return jsonResponse({
          commit_id: 'c2',
          files: [],
          externals_changed: [
            {
              path: 'vendor/engine',
              url: '../engine',
              old: 'e1',
              new: 'e3',
              project: 'acme/engine',
              commits: [{ id: 'e3', message: 'Engine fix', created_at: new Date().toISOString() }],
            },
          ],
        })
      }
      if (url.includes('/commits?')) {
        return jsonResponse([{ id: 'c2', message: 'bump engine', author_name: 'Bob', created_at: new Date().toISOString() }])
      }
      return null
    })
    const { container, root } = await renderApp('/acme/game/commits/c2')
    await waitForText(container, 'Engine fix')
    expect(container.textContent).toContain('1 external changed')
    expect(container.querySelector('a[href="/acme/engine/commits/e3"]')).not.toBeNull()
    act(() => root.unmount())
  })
})

describe('BlobPage', () => {
  it('renders text blobs with line numbers', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/blob?')) return textResponse('const x = 1\nconsole.log(x)\n')
      return null
    })

    const { container, root } = await renderApp('/acme/game/blob/main/src/main.ts')
    await waitForText(container, 'console.log')
    expect(container.textContent).toContain('2 lines')
    const lines = Array.from(container.querySelectorAll('.nipa-code-line')).map((el) => el.textContent)
    expect(lines).toHaveLength(2)
    expect(lines[0]?.startsWith('1')).toBe(true)
    expect(lines[1]?.startsWith('2')).toBe(true)
    expect(container.querySelector('a[href="/acme/game/commits?branch=main&path=src%2Fmain.ts"]')).not.toBeNull()
    act(() => root.unmount())
  })

  it('previews image blobs', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/blob?')) return textResponse('\x00\x01binary', 'application/octet-stream')
      return null
    })

    const { container, root } = await renderApp('/acme/game/blob/main/assets/logo.png')
    await waitFor(() => container.querySelector('img') !== null)
    expect(container.querySelector('img')?.getAttribute('src')).toBe('blob:nipa-test')
    act(() => root.unmount())
  })

  it('shows the server error for oversized blobs', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/blob?')) {
        return jsonResponse({ error: 'file is too large for the web viewer' }, 413)
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/blob/main/big.bin')
    await waitForText(container, 'file is too large for the web viewer')
    act(() => root.unmount())
  })
})

describe('BlobPage file locks', () => {
  function lockRoutes(scope: 'global' | 'branch', posted: unknown[]) {
    stubRepoRoutes((url, init) => {
      if (url.includes('/blob?')) return textResponse('\x00\x01binary', 'application/octet-stream')
      if (url.endsWith('/branches')) {
        return jsonResponse([
          ...BRANCHES,
          { id: '2', name: 'feature', is_default: false, is_protected: false, commit_id: 'c3', updated_at: new Date().toISOString() },
        ])
      }
      if (url.endsWith('/locks')) {
        if (init?.method === 'POST') {
          posted.push(JSON.parse(String(init.body)))
          return jsonResponse({ id: 'l1', path: 'assets/logo.png', global: true, held_by: '1', acquired_at: new Date().toISOString() })
        }
        return jsonResponse([])
      }
      if (url.endsWith('/api/v1/orgs/acme/projects/game')) {
        return jsonResponse({ id: 'p1', org_id: 'o1', slug: 'game', name: 'Game', description: '', lock_scope: scope })
      }
      return null
    })
  }

  it('locks from any revision in global scope with an empty branch', async () => {
    const posted: unknown[] = []
    lockRoutes('global', posted)
    const { container, root } = await renderApp('/acme/game/blob/abc123/assets/logo.png')
    await waitFor(() => Array.from(container.querySelectorAll('button')).some((b) => b.textContent?.trim() === 'Lock'))
    await act(async () => {
      findButton('Lock').click()
    })
    await waitFor(() => posted.length === 1)
    expect(posted[0]).toMatchObject({ path: 'assets/logo.png', branch: '' })
    act(() => root.unmount())
  })

  it('keeps the branch rules in branch scope', async () => {
    const posted: unknown[] = []
    lockRoutes('branch', posted)
    const { container, root } = await renderApp('/acme/game/blob/abc123/assets/logo.png')
    await waitFor(() => container.querySelector('img') !== null)
    expect(Array.from(container.querySelectorAll('button')).some((b) => b.textContent?.trim() === 'Lock')).toBe(false)
    act(() => root.unmount())

    const second = await renderApp('/acme/game/blob/feature/assets/logo.png')
    await waitFor(() => Array.from(second.container.querySelectorAll('button')).some((b) => b.textContent?.trim() === 'Lock'))
    await act(async () => {
      findButton('Lock').click()
    })
    await waitFor(() => posted.length === 1)
    expect(posted[0]).toMatchObject({ branch: 'feature' })
    act(() => second.root.unmount())
  })
})

describe('repo nav', () => {
  it('keeps the repository tabs on commits, branches, merges and settings', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/commits?')) return jsonResponse([])
      if (url.includes('/merge-requests')) return jsonResponse({ merge_requests: [] })
      if (url.includes('/permissions/rules')) return jsonResponse([])
      if (url.includes('/permissions/defaults')) return jsonResponse([])
      return null
    })

    const tabs = [
      ['/acme/game/commits', 'Commits'],
      ['/acme/game/branches', 'Branches'],
      ['/acme/game/merges', 'Merge requests'],
      ['/acme/game/settings', 'Settings'],
    ] as const

    for (const [url, active] of tabs) {
      const { container, root } = await renderApp(url)
      await waitFor(() => container.querySelector('[aria-current="page"]')?.textContent === active)
      expect(container.querySelector('a[href="/acme/game/tree/main"]')).not.toBeNull()
      expect(container.querySelector('a[href="/acme/game/commits?branch=main"]')).not.toBeNull()
      expect(container.querySelector('a[href="/acme/game/branches"]')).not.toBeNull()
      expect(container.querySelector('a[href="/acme/game/merges"]')).not.toBeNull()
      act(() => root.unmount())
    }
  })
})

describe('MergeRequestsPage', () => {
  const TWO_BRANCHES = [
    { id: '1', name: 'main', is_default: true, is_protected: false, updated_at: new Date().toISOString() },
    { id: '2', name: 'feature', is_default: false, is_protected: false, updated_at: new Date().toISOString() },
  ]

  it('creates a merge request from the dedicated page', async () => {
    const calls: { url: string; method: string; body: unknown }[] = []
    const created = {
      id: '1',
      number: 7,
      project_id: 'p1',
      source_branch: 'feature',
      target_branch: 'main',
      title: 'Add feature',
      description: '',
      status: 'open',
      created_by: '1',
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    }
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      calls.push({ url, method, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      if (url.includes('/merge-requests') && method === 'POST') return jsonResponse(created)
      if (url.includes('/merge-requests/7/diff') && method === 'GET') return jsonResponse({ files: [] })
      if (url.includes('/merge-requests/7/review-state') && method === 'GET') return jsonResponse({})
      if (url.includes('/merge-requests/7/') && method === 'GET') return jsonResponse([])
      if (url.endsWith('/merge-requests/7') && method === 'GET') return jsonResponse(created)
      if (url.includes('/merge-requests') && method === 'GET') return jsonResponse({ merge_requests: [] })
      if (url.includes('/branches') && method === 'GET') return jsonResponse(TWO_BRANCHES)
      return null
    })

    const { container, root } = await renderApp('/acme/game/merges')
    await waitForText(container, 'No merge requests.')
    await act(async () => {
      findButton('New merge request').click()
    })
    await waitFor(() => window.location.pathname === '/acme/game/merges/new')
    await waitFor(() => container.querySelector('form') !== null)

    const titleInput = container.querySelector('input') as HTMLInputElement
    await act(async () => {
      setInputValue(titleInput, 'Add feature')
    })
    expect(byName('Choose the target branch')?.textContent).toContain('main')
    expect(findButton('Create merge request').disabled).toBe(true)
    await pick('Choose the source branch', 'main')
    expect(container.textContent).toContain('The source and target branches are the same.')
    expect(findButton('Create merge request').disabled).toBe(true)
    await pick('Choose the source branch', 'feature')
    expect(byName('Choose the source branch')?.textContent).toContain('feature')
    await act(async () => {
      findButton('Create merge request').click()
    })
    await waitFor(() => calls.some((call) => call.method === 'POST' && call.url.includes('/merge-requests')))
    const post = calls.find((call) => call.method === 'POST' && call.url.includes('/merge-requests'))
    expect(post?.body).toEqual({
      title: 'Add feature',
      description: '',
      source_branch: 'feature',
      target_branch: 'main',
      draft: false,
    })
    await waitFor(() => window.location.pathname === '/acme/game/merges/7')
    act(() => root.unmount())
  })

  it('creates a merge request with reviewers and assignees', async () => {
    const calls: { url: string; method: string; body: unknown }[] = []
    const members = [
      { user_id: '1', name: 'Alice', email: 'alice@example.com', photo_url: '', is_admin: true, is_super_admin: false, role: 'owner' },
      { user_id: '2', name: 'Bob', email: 'bob@example.com', photo_url: '', is_admin: false, is_super_admin: false, role: 'member' },
      { user_id: '3', name: '', email: 'carol@example.com', photo_url: '', is_admin: false, is_super_admin: false, role: 'member' },
    ]
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      calls.push({ url, method, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      if (url.includes('/orgs/studio/members')) return jsonResponse(members)
      if (url.includes('/merge-requests') && method === 'POST') return jsonResponse({ error: 'boom' }, 400)
      if (url.includes('/branches') && method === 'GET') return jsonResponse(TWO_BRANCHES)
      return null
    })

    const { container, root } = await renderApp('/studio/game/merges/new')
    await waitFor(() => byName('Add reviewers') !== null)
    const reviewerOptions = await openPicker('Add reviewers')
    expect(reviewerOptions.map((option) => option.textContent?.includes('Alice'))).toEqual([false, false])
    expect(reviewerOptions.map((option) => option.textContent?.includes('Bob') || option.textContent?.includes('carol@example.com'))).toEqual([
      true,
      true,
    ])
    const currentOption = (index: number) => [...document.querySelectorAll<HTMLElement>('[role="option"]')][index]
    await act(async () => {
      currentOption(0).click()
    })
    await act(async () => {
      currentOption(1).click()
    })
    await closePicker()

    await pick('Add assignees', 'Alice')
    await act(async () => {
      ;[...document.querySelectorAll<HTMLElement>('[role="option"]')].find((option) => option.textContent?.includes('carol'))?.click()
    })
    await closePicker()

    const titleInput = container.querySelector('input') as HTMLInputElement
    await act(async () => {
      setInputValue(titleInput, 'Add feature')
    })
    await pick('Choose the source branch', 'feature')
    await act(async () => {
      const removers = [...container.querySelectorAll<HTMLElement>('button[aria-labelledby]')].filter((element) =>
        (element.getAttribute('aria-labelledby') ?? '')
          .split(' ')
          .some((id) => document.getElementById(id)?.textContent === 'remove carol@example.com'),
      )
      removers[removers.length - 1].click()
    })
    await act(async () => {
      findButton('Create merge request').click()
    })
    await waitFor(() => calls.some((call) => call.method === 'POST' && call.url.includes('/merge-requests')))
    const post = calls.find((call) => call.method === 'POST' && call.url.includes('/merge-requests'))
    expect(post?.body).toEqual({
      title: 'Add feature',
      description: '',
      source_branch: 'feature',
      target_branch: 'main',
      draft: false,
      reviewer_ids: ['2', '3'],
      assignee_ids: ['1'],
    })
    await waitForText(container, 'boom')
    act(() => root.unmount())
  })

  it('filters and paginates the list', async () => {
    const calls: string[] = []
    const page = (numbers: number[], next?: string) => ({
      merge_requests: numbers.map((number) => ({
        id: String(number),
        number,
        project_id: 'p1',
        source_branch: 'feature',
        target_branch: 'main',
        title: number === 2 ? 'Two' : 'One',
        description: '',
        status: 'open',
        created_by: '1',
        created_at: new Date().toISOString(),
        updated_at: new Date().toISOString(),
      })),
      next_cursor: next,
    })
    stubRepoRoutes((url) => {
      if (url.includes('/orgs/acme/members')) {
        return jsonResponse([
          { user_id: '1', name: 'Alice', email: 'a@example.com', photo_url: '', is_admin: true, is_super_admin: false, role: 'owner' },
        ])
      }
      if (url.includes('/branches')) return jsonResponse(TWO_BRANCHES)
      if (url.includes('/merge-requests')) {
        calls.push(url)
        if (url.includes('after=2')) return jsonResponse(page([1]))
        if (url.includes('source=feature')) return jsonResponse(page([1]))
        return jsonResponse(page([2], '2'))
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/merges')
    await waitForText(container, 'Two')
    expect(container.textContent).toContain('#2 opened')
    await act(async () => {
      findButton('Load more').click()
    })
    await waitForText(container, '#1 opened')

    await pick('Filter by source', 'feature')
    await waitFor(() => calls.some((url) => url.includes('source=feature')))
    await waitFor(() => !(container.textContent ?? '').includes('#2 opened'))
    expect(container.textContent).toContain('#1 opened')
    expect(byName('Filter by source')?.textContent).toContain('Source: feature')

    await act(async () => {
      findButton('Merged').click()
    })
    await waitFor(() => calls.some((url) => url.includes('status=merged')))
    await act(async () => {
      findButton('Draft').click()
    })
    await waitFor(() => calls.some((url) => url.includes('draft=true')))
    await act(async () => {
      findButton('Clear current search and filters').click()
    })
    await waitFor(() => !(container.textContent ?? '').includes('Clear current search and filters'))
    expect(byName('Filter by source')?.textContent).toBe('Source')
    act(() => root.unmount())
  })
})

describe('MergeRequestPage', () => {
  const MR = {
    id: '1',
    number: 7,
    project_id: 'p1',
    source_branch: 'feature',
    target_branch: 'main',
    title: 'Change code',
    description: '',
    status: 'open',
    draft: false,
    created_by: '1',
    created_at: '2024-01-01T00:00:00Z',
    updated_at: '2024-01-01T00:00:00Z',
    mergeability: { status: 'mergeable' },
  }
  const FILES = [
    {
      path: 'src/main.ts',
      status: 'modified',
      binary: false,
      additions: 1,
      deletions: 1,
      hunks: [
        {
          old_start: 1,
          old_lines: 1,
          new_start: 1,
          new_lines: 1,
          lines: [
            { kind: 'remove', old_line: 1, text: 'old line' },
            { kind: 'add', new_line: 1, text: 'new line' },
          ],
        },
      ],
    },
  ]
  const THREAD = {
    id: 't1',
    merge_request_id: 7,
    file_path: 'src/main.ts',
    new_line: 1,
    side: 'right',
    outdated: false,
    resolved: false,
    created_by: { user_id: '1', name: 'Alice' },
    created_at: '2024-01-02T00:00:00Z',
    updated_at: '2024-01-02T00:00:00Z',
    comments: [
      {
        id: 'c1',
        thread_id: 't1',
        user: { user_id: '1', name: 'Alice' },
        body: 'please fix this',
        system: false,
        created_at: '2024-01-02T00:00:00Z',
        updated_at: '2024-01-02T00:00:00Z',
      },
    ],
  }

  it('shows a new inline comment in the diff and in the conversation', async () => {
    let created = false
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      if (url.includes('/merge-requests/7/diff') && method === 'GET') return jsonResponse({ files: FILES })
      if (url.includes('/merge-requests/7/commits') && method === 'GET') return jsonResponse([])
      if (url.includes('/merge-requests/7/review-state') && method === 'GET') {
        return jsonResponse({ approvals: 0, changes_requested: 0, dismissed_approvals: 0, outstanding_reviewers: [] })
      }
      if (url.includes('/merge-requests/7/threads') && method === 'POST') {
        created = true
        return jsonResponse(THREAD)
      }
      if (url.includes('/merge-requests/7/threads') && method === 'GET') {
        return jsonResponse(created ? [THREAD] : [])
      }
      if (url.includes('/merge-requests/7/') && method === 'GET') return jsonResponse([])
      if (url.endsWith('/merge-requests/7') && method === 'GET') return jsonResponse(MR)
      if (url.includes('/branches') && method === 'GET') return jsonResponse(BRANCHES)
      return null
    })

    const { container, root } = await renderApp('/acme/game/merges/7?tab=files')
    await waitFor(() => container.querySelector('[aria-label="Comment on right line 1"]') !== null)
    await act(async () => {
      ;(container.querySelector('[aria-label="Comment on right line 1"]') as HTMLElement).dispatchEvent(
        new MouseEvent('click', { bubbles: true }),
      )
    })
    await waitFor(() => container.querySelector('[aria-label="New inline comment"]') !== null)
    await act(async () => {
      setTextareaValue(
        container.querySelector('[aria-label="New inline comment"]') as HTMLTextAreaElement,
        'please fix this',
      )
    })
    await act(async () => {
      findButton('Comment').click()
    })
    await waitForText(container, 'please fix this')

    await act(async () => {
      findButton('Conversation').click()
    })
    await waitForText(container, 'View on file')
    expect(container.textContent).toContain('src/main.ts:1')
    expect(container.textContent).toContain('opened this merge request')
    expect(container.textContent).toContain('new line')
    act(() => root.unmount())
  })

  it('uses the full window width on the file changes tab only', async () => {
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      if (url.includes('/merge-requests/7/diff') && method === 'GET') return jsonResponse({ files: FILES })
      if (url.includes('/merge-requests/7/commits') && method === 'GET') return jsonResponse([])
      if (url.includes('/merge-requests/7/review-state') && method === 'GET') {
        return jsonResponse({ approvals: 0, changes_requested: 0, dismissed_approvals: 0, outstanding_reviewers: [] })
      }
      if (url.includes('/merge-requests/7/') && method === 'GET') return jsonResponse([])
      if (url.endsWith('/merge-requests/7') && method === 'GET') return jsonResponse(MR)
      if (url.includes('/branches') && method === 'GET') return jsonResponse(BRANCHES)
      return null
    })
    const pageWidth = (container: HTMLElement) =>
      (container.querySelector('nav[aria-label="Breadcrumb"]')?.parentElement as HTMLElement).style.maxWidth

    const files = await renderApp('/acme/game/merges/7?tab=files')
    await waitFor(() => files.container.querySelector('nav[aria-label="Breadcrumb"]') !== null)
    expect(pageWidth(files.container)).toBe('none')
    act(() => files.root.unmount())

    const conversation = await renderApp('/acme/game/merges/7')
    await waitFor(() => conversation.container.querySelector('nav[aria-label="Breadcrumb"]') !== null)
    expect(pageWidth(conversation.container)).toBe('1100px')
    act(() => conversation.root.unmount())
  })

  it('closes the request only after confirmation', async () => {
    let closed = 0
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      if (url.endsWith('/merge-requests/7/close') && method === 'POST') {
        closed += 1
        return jsonResponse({ ...MR, status: 'closed' })
      }
      if (url.includes('/merge-requests/7/diff') && method === 'GET') return jsonResponse({ files: [] })
      if (url.includes('/merge-requests/7/commits') && method === 'GET') return jsonResponse([])
      if (url.includes('/merge-requests/7/review-state') && method === 'GET') {
        return jsonResponse({ approvals: 0, changes_requested: 0, dismissed_approvals: 0, outstanding_reviewers: [] })
      }
      if (url.includes('/merge-requests/7/') && method === 'GET') return jsonResponse([])
      if (url.endsWith('/merge-requests/7') && method === 'GET') return jsonResponse(MR)
      if (url.includes('/branches') && method === 'GET') return jsonResponse(BRANCHES)
      return null
    })

    const { container, root } = await renderApp('/acme/game/merges/7')
    await waitForText(container, 'Close merge request')
    await act(async () => {
      findButton('Close merge request').click()
    })
    await waitFor(() => document.querySelector('[role="alertdialog"]') !== null)
    const dialog = () => document.querySelector('[role="alertdialog"]') as HTMLElement
    const inDialog = (text: string) =>
      Array.from(dialog().querySelectorAll('button')).find((button) => button.textContent?.trim() === text) as HTMLButtonElement
    await act(async () => {
      inDialog('Cancel').click()
    })
    expect(closed).toBe(0)

    await act(async () => {
      findButton('Close merge request').click()
    })
    await waitFor(() => document.querySelector('[role="alertdialog"]') !== null)
    await act(async () => {
      inDialog('Close merge request').click()
    })
    await waitFor(() => closed === 1)
    act(() => root.unmount())
  })

  it('marks a draft ready for review', async () => {
    let patched: unknown = null
    const draft = { ...MR, draft: true }
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      if (url.endsWith('/merge-requests/7') && method === 'PATCH') {
        patched = JSON.parse(String(init?.body ?? '{}'))
        return jsonResponse({ ...MR, draft: false })
      }
      if (url.includes('/merge-requests/7/diff') && method === 'GET') return jsonResponse({ files: [] })
      if (url.includes('/merge-requests/7/commits') && method === 'GET') return jsonResponse([])
      if (url.includes('/merge-requests/7/review-state') && method === 'GET') {
        return jsonResponse({ approvals: 0, changes_requested: 0, dismissed_approvals: 0, outstanding_reviewers: [] })
      }
      if (url.includes('/merge-requests/7/') && method === 'GET') return jsonResponse([])
      if (url.endsWith('/merge-requests/7') && method === 'GET') return jsonResponse(draft)
      if (url.includes('/branches') && method === 'GET') return jsonResponse(BRANCHES)
      return null
    })

    const { container, root } = await renderApp('/acme/game/merges/7')
    await waitForText(container, 'Ready for review')
    await act(async () => {
      findButton('Ready for review').click()
    })
    await waitFor(() => patched !== null)
    expect(patched).toEqual({ title: '', description: '', draft: false })
    act(() => root.unmount())
  })

  it('edits the title and description from the dialog', async () => {
    let patched: unknown = null
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      if (url.endsWith('/merge-requests/7') && method === 'PATCH') {
        patched = JSON.parse(String(init?.body ?? '{}'))
        return jsonResponse({ ...MR, title: 'New title', description: 'New body' })
      }
      if (url.includes('/merge-requests/7/diff') && method === 'GET') return jsonResponse({ files: [] })
      if (url.includes('/merge-requests/7/commits') && method === 'GET') return jsonResponse([])
      if (url.includes('/merge-requests/7/review-state') && method === 'GET') {
        return jsonResponse({ approvals: 0, changes_requested: 0, dismissed_approvals: 0, outstanding_reviewers: [] })
      }
      if (url.includes('/merge-requests/7/') && method === 'GET') return jsonResponse([])
      if (url.endsWith('/merge-requests/7') && method === 'GET') return jsonResponse(MR)
      if (url.includes('/branches') && method === 'GET') return jsonResponse(BRANCHES)
      return null
    })

    const { container, root } = await renderApp('/acme/game/merges/7')
    await waitForText(container, 'Change code')
    await act(async () => {
      findButton('Edit').click()
    })
    await waitFor(() => document.body.textContent?.includes('Edit merge request #7') ?? false)

    const titleInput = document.querySelector('input[value="Change code"]') as HTMLInputElement
    expect(titleInput).not.toBeNull()
    await act(async () => {
      setInputValue(titleInput, 'New title')
    })
    await act(async () => {
      findButton('Save changes').click()
    })
    await waitFor(() => patched !== null)
    expect(patched).toEqual({ title: 'New title', description: '', draft: false })
    act(() => root.unmount())
  })
})

describe('BranchesPage', () => {
  const TWO_BRANCHES = [
    { id: '1', name: 'main', is_default: true, is_protected: false, updated_at: new Date().toISOString() },
    { id: '2', name: 'feature', is_default: false, is_protected: false, updated_at: new Date().toISOString() },
  ]

  it('creates a branch from the dedicated page', async () => {
    const calls: { url: string; method: string; body: unknown }[] = []
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      calls.push({ url, method, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      if (url.includes('/branches') && method === 'POST') {
        return jsonResponse({
          id: '3',
          name: 'feature',
          is_default: false,
          is_protected: false,
          updated_at: new Date().toISOString(),
        })
      }
      if (url.includes('/branches') && method === 'GET') return jsonResponse(TWO_BRANCHES)
      return null
    })

    const { container, root } = await renderApp('/acme/game/branches')
    await waitForText(container, 'feature')
    await act(async () => {
      findButton('New branch').click()
    })
    await waitFor(() => window.location.pathname === '/acme/game/branches/new')
    await waitFor(() => container.querySelector('input[placeholder="e.g. feature-new-level"]') !== null)
    expect(byName('Choose a source branch')?.textContent).toContain('main')

    const nameInput = container.querySelector('input[placeholder="e.g. feature-new-level"]') as HTMLInputElement
    await act(async () => {
      setInputValue(nameInput, 'feature')
    })
    await act(async () => {
      findButton('Create branch').click()
    })
    await waitFor(() => calls.some((call) => call.method === 'POST' && call.url.includes('/branches')))
    const post = calls.find((call) => call.method === 'POST' && call.url.includes('/branches'))
    expect(post?.body).toEqual({ name: 'feature', from: '' })
    await waitFor(() => window.location.pathname === '/acme/game/branches')
    act(() => root.unmount())
  })

  it('deletes a branch after confirmation', async () => {
    const calls: { url: string; method: string }[] = []
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      calls.push({ url, method })
      if (url.includes('/branches/feature') && method === 'DELETE') {
        return jsonResponse({ message: 'branch deleted' })
      }
      if (url.includes('/branches') && method === 'GET') return jsonResponse(TWO_BRANCHES)
      return null
    })

    const { container, root } = await renderApp('/acme/game/branches')
    await waitForText(container, 'feature')
    expect(byName('Delete branch main')).toBeNull()
    await act(async () => {
      byName('Delete branch feature')?.click()
    })
    await waitFor(() => (document.body.textContent?.includes('Delete branch feature') ?? false))
    await act(async () => {
      findButton('Delete branch').click()
    })
    await waitFor(() => calls.some((call) => call.method === 'DELETE'))
    expect(calls.find((call) => call.method === 'DELETE')?.url).toContain('/branches/feature')
    await waitFor(() => document.querySelector('[role="dialog"]') === null)
    act(() => root.unmount())
  })

  it('hides delete when only one branch exists', async () => {
    stubRepoRoutes((url, init) => {
      const method = init?.method ?? 'GET'
      if (url.includes('/branches') && method === 'GET') {
        return jsonResponse([
          { id: '1', name: 'trunk', is_default: false, is_protected: false, updated_at: new Date().toISOString() },
        ])
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/branches')
    await waitForText(container, 'trunk')
    expect(byName('Delete branch trunk')).toBeNull()
    act(() => root.unmount())
  })
})

describe('CommitsPage', () => {
  it('filters the history by path', async () => {
    const urls: string[] = []
    stubRepoRoutes((url) => {
      if (url.includes('/commits?')) {
        urls.push(url)
        return jsonResponse([
          { id: 'c2', message: 'touch file', author_name: 'Bob', created_at: new Date().toISOString() },
        ])
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/commits?branch=main&path=src/main.ts')
    await waitForText(container, 'touch file')
    expect(urls.some((url) => url.includes('path=src%2Fmain.ts'))).toBe(true)
    expect(container.textContent).toContain('History for src/main.ts')
    expect(container.textContent).toContain('Bob committed')
    expect(container.textContent).toMatch(/Commits on /)
    expect(container.querySelector('a[href="/acme/game/commits/c2?branch=main"]')).not.toBeNull()
    expect(container.querySelector('a[href="/acme/game/tree/c2"]')).not.toBeNull()
    act(() => root.unmount())
  })

  it('shows a commit page with its header and diff summary', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/commits/c2/diff')) {
        return jsonResponse({
          commit_id: 'c2',
          files: [
            {
              path: 'src/main.ts',
              status: 'modified',
              binary: false,
              additions: 3,
              deletions: 1,
              hunks: [{ old_start: 1, old_lines: 1, new_start: 1, new_lines: 1, lines: [{ kind: 'add', new_line: 1, text: 'hello' }] }],
            },
          ],
        })
      }
      if (url.includes('/commits?')) {
        expect(url).toContain('start=c2')
        return jsonResponse([
          {
            id: 'c2',
            parent_1_id: 'c1',
            message: 'touch file\n\nlonger body',
            author_name: 'Bob',
            created_at: new Date().toISOString(),
          },
        ])
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/commits/c2')
    await waitForText(container, 'longer body')
    expect(container.querySelector('.nipa-commit-title')?.textContent).toBe('touch file')
    expect(container.textContent).toContain('Bob committed')
    expect(container.textContent).toContain('1 parent c1')
    expect(container.textContent).toContain('commit c2')
    expect(container.textContent).toContain('1 file changed')
    expect(container.textContent).toContain('+3 −1')
    const sidebar = container.querySelector('.nipa-changes-sidebar') as HTMLElement
    expect(sidebar.querySelector('[aria-label="Collapse folder src"]')).not.toBeNull()
    expect(sidebar.querySelector('a[href="#file-src/main.ts"]')?.textContent).toContain('main.ts')
    expect(container.querySelector('a[href="/acme/game/tree/c2"]')?.textContent).toContain('Browse files')
    expect(container.querySelector('a[href="/acme/game/commits"]')?.textContent).toContain('Commits')
    act(() => root.unmount())
  })

  it('marks the commit summary as estimated when a file was too large to diff', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/commits/c3/diff')) {
        return jsonResponse({
          commit_id: 'c3',
          files: [
            { path: 'big.json', status: 'modified', binary: false, additions: 40, deletions: 9, too_large: true, counts_approximate: true },
          ],
        })
      }
      if (url.includes('/commits?')) {
        return jsonResponse([{ id: 'c3', message: 'regenerate data', author_name: 'Bob', created_at: new Date().toISOString() }])
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/commits/c3')
    await waitForText(container, 'Diff too large to display')
    expect(container.textContent).toContain('~+40 ~−9')
    act(() => root.unmount())
  })
})

describe('imported commits', () => {
  const origin = 'git:default:0123456789abcdef0123456789abcdef01234567'

  it('labels imported commits in the history and on the commit page', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/commits/c3/diff')) return jsonResponse({ commit_id: 'c3', files: [] })
      if (url.includes('/commits?')) {
        return jsonResponse([
          { id: 'c3', message: 'imported change', author_name: 'Linus', created_at: new Date().toISOString(), origin },
          { id: 'c2', message: 'native change', author_name: 'Bob', created_at: new Date().toISOString() },
        ])
      }
      return null
    })

    const { container, root } = await renderApp('/acme/game/commits?branch=main')
    await waitForText(container, 'imported change')
    expect(container.textContent).toContain('Linus committed')
    expect(container.querySelectorAll('.nipa-imported')).toHaveLength(1)
    expect(container.textContent).toContain('Imported from Git')
    expect(container.querySelector('.nipa-imported-id')?.textContent).toBe('0123456')
    expect(byName('Copy Git origin 0123456')).not.toBeNull()
    act(() => root.unmount())

    const detail = await renderApp('/acme/game/commits/c3')
    await waitForText(detail.container, 'Linus committed')
    expect(detail.container.querySelector('.nipa-imported')?.getAttribute('title')).toBe(origin)
    act(() => detail.root.unmount())
  })

  it('labels an imported latest commit in the commit bar', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/tree')) {
        return jsonResponse({
          path: '',
          entries: [{ name: 'main.ts', path: 'main.ts', type: 'file', size: 10 }],
          latest_commit: { id: 'abcdef1234', message: 'from svn', author_name: 'Sally', created_at: new Date().toISOString(), origin: 'svn:repo:1234:trunk' },
        })
      }
      return null
    })
    const { container, root } = await renderApp('/acme/game/tree/main')
    await waitForText(container, 'main.ts')
    expect(container.textContent).toContain('Imported from SVN')
    expect(container.querySelector('.nipa-imported-id')?.textContent).toBe('r1234')
    act(() => root.unmount())
  })
})

describe('RepoPage toolbar', () => {
  it('offers clone instructions, branch counts and a parent directory row', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/tree')) {
        return jsonResponse({
          path: 'src',
          entries: [{ name: 'main.ts', path: 'src/main.ts', type: 'file', size: 10 }],
          latest_commit: { id: 'abcdef1234', message: 'touch file\nbody', author_name: 'Bob', created_at: new Date().toISOString() },
        })
      }
      return null
    })
    const { container, root } = await renderApp('/acme/game/tree/main')
    await waitForText(container, 'main.ts')
    expect(container.textContent).toContain('1 branch')
    expect(container.querySelector('a[href="/acme/game/tags"]')).not.toBeNull()
    expect(container.textContent).toContain('Bob')
    expect(container.querySelector('a[href="/acme/game/commits/abcdef1234?branch=main"]')?.textContent).toBe('touch file')
    expect(container.textContent).toContain('abcdef1')

    await act(async () => {
      findButton('Code').click()
    })
    await waitFor(() => (document.body.textContent ?? '').includes('Clone with the nipa CLI'))
    expect(document.body.textContent).toContain(`nipa clone ${window.location.origin}/acme/game`)
    act(() => root.unmount())

    const nested = await renderApp('/acme/game/tree/main/src')
    await waitForText(nested.container, 'main.ts')
    expect(nested.container.querySelector('a[aria-label="Parent directory"]')?.getAttribute('href')).toBe('/acme/game/tree/main')
    act(() => nested.root.unmount())
  })

  it('shows quick setup for an empty repository', async () => {
    stubRepoRoutes((url) => {
      if (url.includes('/branches')) return jsonResponse([])
      return null
    })
    const { container, root } = await renderApp('/acme/game')
    await waitForText(container, 'Quick setup')
    expect(container.textContent).toContain('nipa push -m "Initial commit"')
    expect(container.textContent).toContain('cd game')
    act(() => root.unmount())
  })
})
