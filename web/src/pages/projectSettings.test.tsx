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

async function waitForText(text: string, timeoutMs = 2000) {
  await waitFor(() => document.body.textContent?.includes(text) ?? false, timeoutMs)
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

const RULES = [
  {
    id: 1,
    user_id: 'u9',
    user_name: 'user1',
    user_email: 'user1@gmail.com',
    path_prefix: '',
    permission: 7,
  },
  {
    id: 2,
    group_id: 'g1',
    group_name: 'Coder',
    path_prefix: 'src',
    permission: 3,
  },
]

function stubSettingsRoutes(initialProtected = false, defaults: unknown[] = [], deliveries: unknown[] = []) {
  let isProtected = initialProtected
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const path = url.split('?')[0]
      if (url.includes('/auth/refresh')) {
        return jsonResponse({ access_token: 'token', token_type: 'Bearer', expires_in: 1800 })
      }
      if (url.includes('/api/v1/me')) return jsonResponse(ME)
      if (path.endsWith('/permissions/rules')) return jsonResponse(RULES)
      if (path.endsWith('/permissions/defaults')) return jsonResponse(defaults)
      if (path.endsWith('/permissions/me')) {
        return jsonResponse({ project_permission: 3, rules: [], defaults: [] })
      }
      if (path.endsWith('/protection')) {
        isProtected = Boolean(JSON.parse(String(init?.body ?? '{}')).protected)
        return jsonResponse({ ...BRANCHES[0], is_protected: isProtected })
      }
      if (path.endsWith('/branches')) {
        return jsonResponse(BRANCHES.map((branch) => ({ ...branch, is_protected: isProtected })))
      }
      if (path.endsWith('/service-tokens')) return jsonResponse([])
      if (path.endsWith('/emails/deliveries')) {
        return jsonResponse({ deliveries, next_cursor: '' })
      }
      if (path.endsWith('/redeliver')) {
        const delivery = (deliveries[0] ?? {}) as Record<string, unknown>
        return jsonResponse({ ...delivery, state: 'pending', attempts: 0, last_error: '' })
      }
      return jsonResponse({ error: 'not found' }, 404)
    }),
  )
}

beforeEach(() => {
  clearSession()
  window.history.pushState({}, '', '/')
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

describe('ProjectSettingsPage access rules', () => {
  it('shows the subject name and email instead of the raw ids', async () => {
    stubSettingsRoutes()
    window.history.pushState({}, '', '/sticker/backend/settings?tab=access')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('Access rules')
    await waitForText('user1@gmail.com')
    await waitForText('Coder')

    expect(document.body.textContent).not.toContain('u9')
    expect(document.body.textContent).not.toContain('g1')
    act(() => root.unmount())
  })
})

async function renderSettings(url: string, defaults: unknown[] = [], deliveries: unknown[] = []) {
  stubSettingsRoutes(false, defaults, deliveries)
  window.history.pushState({}, '', url)
  const container = document.createElement('div')
  container.id = 'root'
  document.body.appendChild(container)
  const root = createRoot(container)
  await act(async () => {
    root.render(<App />)
  })
  return root
}

function settingsNav() {
  return document.querySelector('nav[aria-label="Repository settings"]') as HTMLElement | null
}

function findButton(text: string): HTMLButtonElement {
  const button = Array.from(document.querySelectorAll('button')).find((item) => item.textContent?.trim() === text)
  if (!button) throw new Error(`button ${text} not found`)
  return button as HTMLButtonElement
}

describe('ProjectSettingsPage path defaults', () => {
  const defaults = [{ path_prefix: 'assets/textures', permission: 3 }]

  it('locks the path prefix when editing an existing default', async () => {
    const root = await renderSettings('/sticker/backend/settings?tab=access', defaults)
    await waitForText('assets/textures')

    await act(async () => {
      findButton('Edit').click()
    })
    await waitForText('Edit path default')

    const prefix = Array.from(document.querySelectorAll('input')).find(
      (input) => input.value === 'assets/textures',
    ) as HTMLInputElement | undefined
    expect(prefix).toBeDefined()
    expect(prefix?.disabled).toBe(true)
    expect(document.body.textContent).toContain('cannot be changed')

    act(() => root.unmount())
  })

  it('keeps the path prefix editable when adding a default', async () => {
    const root = await renderSettings('/sticker/backend/settings?tab=access', defaults)
    await waitForText('assets/textures')

    await act(async () => {
      findButton('Add path default').click()
    })
    await waitForText('Add path default')

    const dialog = document.querySelector('input[placeholder^="e.g. assets/textures"]') as HTMLInputElement | null
    expect(dialog).not.toBeNull()
    expect(dialog?.disabled).toBe(false)

    act(() => root.unmount())
  })
})

describe('ProjectSettingsPage github-style navigation', () => {
  it('renders a settings sidebar with general, access, branches, webhooks and email', async () => {
    const root = await renderSettings('/sticker/backend/settings?tab=access')
    await waitForText('Access rules')

    const nav = settingsNav()
    expect(nav).not.toBeNull()
    const labels = Array.from(nav?.querySelectorAll('a') ?? []).map((link) => link.textContent)
    expect(labels).toEqual(['General', 'Access', 'Branches', 'Webhooks', 'Service tokens', 'Email deliveries', 'Issue tracker'])
    expect(nav?.querySelector('a[aria-current="page"]')?.textContent).toBe('Access')
    expect(document.body.textContent).not.toContain('Branch protection rules')

    act(() => root.unmount())
  })

  it('shows the issue tracker section for ?tab=issues', async () => {
    const root = await renderSettings('/sticker/backend/settings?tab=issues')
    await waitForText('has no issue tracker connection')
    expect(settingsNav()?.querySelector('a[aria-current="page"]')?.textContent).toBe('Issue tracker')

    act(() => root.unmount())
  })

  it('shows only the selected section for ?tab=branches', async () => {
    const root = await renderSettings('/sticker/backend/settings?tab=branches')
    await waitForText('Branch protection rules')

    expect(settingsNav()?.querySelector('a[aria-current="page"]')?.textContent).toBe('Branches')
    expect(document.body.textContent).not.toContain('Access rules')
    expect(document.body.textContent).not.toContain('Add webhook')

    act(() => root.unmount())
  })

  it('shows only the webhooks section for ?tab=webhooks', async () => {
    const root = await renderSettings('/sticker/backend/settings?tab=webhooks')
    await waitForText('Webhooks')

    expect(settingsNav()?.querySelector('a[aria-current="page"]')?.textContent).toBe('Webhooks')
    expect(document.body.textContent).not.toContain('Branch protection rules')

    act(() => root.unmount())
  })

  it('shows the service tokens section for ?tab=tokens', async () => {
    const root = await renderSettings('/sticker/backend/settings?tab=tokens')
    await waitForText('No active service tokens')

    expect(settingsNav()?.querySelector('a[aria-current="page"]')?.textContent).toBe('Service tokens')
    expect(document.body.textContent).not.toContain('Add webhook')

    act(() => root.unmount())
  })

  it('lists email deliveries and redelivers a failed one', async () => {
    const deliveries = [
      {
        id: '42',
        event: 'mr.comment_created',
        user_id: '9',
        email: 'dev@example.com',
        subject: 'New comment !1: Fix textures',
        state: 'failed',
        attempts: 5,
        last_error: 'smtp down',
        created_at: new Date().toISOString(),
        updated_at: new Date().toISOString(),
      },
    ]
    const root = await renderSettings('/sticker/backend/settings?tab=email', [], deliveries)
    await waitForText('dev@example.com')
    expect(document.body.textContent).toContain('smtp down')
    expect(settingsNav()?.querySelector('a[aria-current="page"]')?.textContent).toBe('Email deliveries')

    await act(async () => {
      findButton('Redeliver').click()
    })
    await waitFor(() => {
      const calls = (globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
      const redeliverCall = calls.find((call) => String(call[0]).includes('/emails/deliveries/42/redeliver'))
      expect(redeliverCall).toBeDefined()
      expect((redeliverCall?.[1] as RequestInit | undefined)?.method).toBe('POST')
      return true
    })

    act(() => root.unmount())
  })

  it('protects a branch through the add rule form', async () => {
    const root = await renderSettings('/sticker/backend/settings?tab=branches')
    await waitForText('Branch protection rules')

    await act(async () => {
      findButton('Add rule').click()
    })
    await waitForText('Add branch protection rule')
    await act(async () => {
      findButton('Create').click()
    })

    await waitFor(() => {
      const calls = (globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
      const protectedCall = calls.find((call) => String(call[0]).endsWith('/branches/main/protection'))
      expect(protectedCall).toBeDefined()
      expect((protectedCall?.[1] as RequestInit | undefined)?.method).toBe('PUT')
      expect(JSON.parse(String((protectedCall?.[1] as RequestInit).body))).toMatchObject({ protected: true, required_approvals: 0 })
      return true
    })

    act(() => root.unmount())
  })
})