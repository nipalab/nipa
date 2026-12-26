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

const ORGS = [{ id: 'o1', slug: 'sticker', name: 'Sticker', role: 'owner' }]

const ORG_MEMBERS = [
  {
    user_id: '1',
    name: 'Alice',
    email: 'alice@example.com',
    photo_url: '',
    is_admin: true,
    is_super_admin: false,
    role: 'owner',
  },
]

const GROUPS = [{ id: 'g1', org_id: 'o1', name: 'Coder', description: 'coders', member_count: 3 }]

const GROUP_DETAIL = {
  id: 'g1',
  org_id: 'o1',
  name: 'Coder',
  description: 'coders',
  member_ids: ['u9'],
  members: [{ user_id: 'u9', name: 'user1', email: 'user1@gmail.com' }],
  member_count: 1,
}

function stubOrgSettings() {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url.includes('/auth/refresh')) {
        return jsonResponse({ access_token: 'token', token_type: 'Bearer', expires_in: 1800 })
      }
      if (url.includes('/api/v1/me')) return jsonResponse(ME)
      const path = url.split('?')[0]
      if (path.endsWith('/orgs/sticker/groups/g1')) return jsonResponse(GROUP_DETAIL)
      if (path.endsWith('/orgs/sticker/groups')) return jsonResponse(GROUPS)
      if (path.endsWith('/orgs/sticker/members')) return jsonResponse(ORG_MEMBERS)
      if (path.endsWith('/orgs/sticker/service-tokens')) return jsonResponse([])
      if (path.endsWith('/api/v1/orgs')) return jsonResponse(ORGS)
      return jsonResponse({ error: 'not found' }, 404)
    }),
  )
}

function findButton(text: string): HTMLButtonElement {
  const button = Array.from(document.querySelectorAll('button')).find((item) => item.textContent?.trim() === text)
  if (!button) throw new Error(`button ${text} not found`)
  return button as HTMLButtonElement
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

describe('OrgSettingsPage storage', () => {
  it('hides the storage card when the ledger is disabled', async () => {
    stubOrgSettings()
    window.history.pushState({}, '', '/sticker/settings?tab=groups')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('Coder')

    expect(document.body.textContent).not.toContain('Storage')
    act(() => root.unmount())
  })

  it('renders usage, quota and the per-project breakdown', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input)
        if (url.includes('/auth/refresh')) {
          return jsonResponse({ access_token: 'token', token_type: 'Bearer', expires_in: 1800 })
        }
        if (url.includes('/api/v1/me')) return jsonResponse(ME)
        const path = url.split('?')[0]
        if (path.endsWith('/orgs/sticker/storage')) {
          return jsonResponse({
            used_bytes: 1536,
            quota_bytes: 4096,
            owner_id: '1',
            projects: [{ id: 'p1', slug: 'demo', name: 'Demo', deleted: false, used_bytes: 1536 }],
          })
        }
        if (path.endsWith('/orgs/sticker/groups')) return jsonResponse(GROUPS)
        if (path.endsWith('/orgs/sticker/members')) return jsonResponse(ORG_MEMBERS)
        if (path.endsWith('/api/v1/orgs')) return jsonResponse(ORGS)
        return jsonResponse({ error: 'not found' }, 404)
      }),
    )
    window.history.pushState({}, '', '/sticker/settings?tab=storage')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('Storage')

    expect(document.body.textContent).toContain('1.5 KiB of 4 KiB used')
    const row = Array.from(document.querySelectorAll('tr')).find((item) => item.textContent?.includes('Demo'))
    expect(row?.textContent).toContain('1.5 KiB')
    act(() => root.unmount())
  })
})

describe('OrgSettingsPage issue tracker', () => {
  it('opens the connection form for ?tab=issues', async () => {
    stubOrgSettings()
    window.history.pushState({}, '', '/sticker/settings?tab=issues')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('Connect one Jira site')

    expect(findButton('Connect').disabled).toBe(true)
    act(() => root.unmount())
  })
})

describe('OrgSettingsPage service tokens', () => {
  it('opens the organization tokens for ?tab=tokens', async () => {
    stubOrgSettings()
    window.history.pushState({}, '', '/sticker/settings?tab=tokens')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('No active service tokens')
    expect(document.body.textContent).toContain('including projects created later')
    act(() => root.unmount())
  })
})

describe('OrgSettingsPage groups', () => {
  it('shows the server-resolved member count in the groups table', async () => {
    stubOrgSettings()
    window.history.pushState({}, '', '/sticker/settings?tab=groups')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('Coder')

    const row = Array.from(document.querySelectorAll('.nipa-list-row')).find((item) => item.textContent?.includes('Coder'))
    expect(row?.textContent).toContain('3 members')
    act(() => root.unmount())
  })

  it('shows the email of a group member that is not an organization member', async () => {
    stubOrgSettings()
    window.history.pushState({}, '', '/sticker/settings?tab=groups')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('Coder')

    expect(document.body.textContent).not.toContain('user1@gmail.com')

    await act(async () => {
      findButton('Coder').click()
    })
    await waitForText('user1@gmail.com')
    await waitForText('All groups')

    expect(document.body.textContent).not.toContain('u9')
    act(() => root.unmount())
  })

  it('reloads the groups list after a group member is removed', async () => {
    let groupListCalls = 0
    let memberCount = 1
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input)
        if (url.includes('/auth/refresh')) {
          return jsonResponse({ access_token: 'token', token_type: 'Bearer', expires_in: 1800 })
        }
        if (url.includes('/api/v1/me')) return jsonResponse(ME)
        const path = url.split('?')[0]
        if (path.endsWith('/orgs/sticker/groups/g1/members/u9') && init?.method === 'DELETE') {
          memberCount = 0
          return jsonResponse({ message: 'removed' })
        }
        if (path.endsWith('/orgs/sticker/groups/g1')) {
          return jsonResponse({
            id: 'g1',
            org_id: 'o1',
            name: 'Coder',
            description: 'coders',
            member_ids: memberCount > 0 ? ['u9'] : [],
            members: memberCount > 0 ? [{ user_id: 'u9', name: 'user1', email: 'user1@gmail.com' }] : [],
            member_count: memberCount,
          })
        }
        if (path.endsWith('/orgs/sticker/groups')) {
          groupListCalls += 1
          return jsonResponse([
            { id: 'g1', org_id: 'o1', name: 'Coder', description: 'coders', member_count: memberCount },
          ])
        }
        if (path.endsWith('/orgs/sticker/members')) return jsonResponse(ORG_MEMBERS)
        if (path.endsWith('/api/v1/orgs')) return jsonResponse(ORGS)
        return jsonResponse({ error: 'not found' }, 404)
      }),
    )
    window.history.pushState({}, '', '/sticker/settings?tab=groups')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('Coder')

    await act(async () => {
      findButton('Coder').click()
    })
    await waitForText('user1@gmail.com')

    const removeButton = Array.from(document.querySelectorAll('button')).find(
      (button) =>
        button.textContent?.trim() === 'Remove' && button.closest('div')?.textContent?.includes('user1@gmail.com'),
    )
    expect(removeButton).toBeDefined()
    await act(async () => {
      removeButton?.click()
    })
    await waitFor(() => document.querySelector('[role="alertdialog"]') !== null)

    const dialog = document.querySelector('[role="alertdialog"]') as HTMLElement
    const confirm = Array.from(dialog.querySelectorAll('button')).find(
      (button) => button.textContent?.trim() === 'Remove',
    )
    expect(confirm).toBeDefined()
    await act(async () => {
      confirm?.click()
    })

    await waitForText('This group has no members yet')
    expect(groupListCalls).toBeGreaterThanOrEqual(2)
    await act(async () => {
      findButton('All groups').click()
    })
    await waitFor(() => {
      const row = Array.from(document.querySelectorAll('.nipa-list-row')).find((item) => item.textContent?.includes('Coder'))
      return row?.textContent?.includes('0 members') ?? false
    })
    act(() => root.unmount())
  })
})
describe('OrgSettingsPage deleted projects', () => {
  it('lists deleted projects and restores one', async () => {
    let deleted = [
      {
        id: 'p9',
        org_id: 'o1',
        slug: 'old-game',
        name: 'Old Game',
        deleted_at: '2026-11-20T10:00:00Z',
        purge_after: '2026-12-20T10:00:00Z',
      },
      { id: 'p8', org_id: 'o1', slug: 'kept', name: 'Kept', deleted_at: '2026-11-19T10:00:00Z' },
    ]
    const restored: string[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input)
        if (url.includes('/auth/refresh')) {
          return jsonResponse({ access_token: 'token', token_type: 'Bearer', expires_in: 1800 })
        }
        if (url.includes('/api/v1/me')) return jsonResponse(ME)
        const path = url.split('?')[0]
        const restore = path.match(/\/orgs\/sticker\/deleted-projects\/([^/]+)\/restore$/)
        if (restore && init?.method === 'POST') {
          restored.push(restore[1])
          deleted = deleted.filter((project) => project.id !== restore[1])
          return jsonResponse({ id: restore[1], org_id: 'o1', slug: 'old-game', name: 'Old Game', description: '' })
        }
        if (path.endsWith('/orgs/sticker/deleted-projects')) return jsonResponse(deleted)
        if (path.endsWith('/orgs/sticker/members')) return jsonResponse(ORG_MEMBERS)
        if (path.endsWith('/api/v1/orgs')) return jsonResponse(ORGS)
        return jsonResponse({ error: 'not found' }, 404)
      }),
    )
    window.history.pushState({}, '', '/sticker/settings?tab=deleted')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('Old Game')

    expect(document.body.textContent).toContain('Kept until restored')
    const row = Array.from(document.querySelectorAll('tr')).find((item) => item.textContent?.includes('Old Game'))
    const restoreButton = Array.from(row?.querySelectorAll('button') ?? []).find(
      (button) => button.textContent?.trim() === 'Restore',
    )
    expect(restoreButton).toBeDefined()
    await act(async () => {
      restoreButton?.click()
    })
    await waitFor(() => document.querySelector('[role="alertdialog"]') !== null)
    const confirm = Array.from(document.querySelectorAll('[role="alertdialog"] button')).find(
      (button) => button.textContent?.trim() === 'Restore',
    ) as HTMLButtonElement | undefined
    expect(confirm).toBeDefined()
    await act(async () => {
      confirm?.click()
    })
    await waitFor(() => restored.length === 1)
    expect(restored).toEqual(['p9'])
    await waitFor(() => !(document.body.textContent?.includes('Old Game') ?? false))
    expect(document.body.textContent).toContain('Kept')
    act(() => root.unmount())
  })

  it('shows the empty state', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input)
        if (url.includes('/auth/refresh')) {
          return jsonResponse({ access_token: 'token', token_type: 'Bearer', expires_in: 1800 })
        }
        if (url.includes('/api/v1/me')) return jsonResponse(ME)
        const path = url.split('?')[0]
        if (path.endsWith('/orgs/sticker/deleted-projects')) return jsonResponse([])
        if (path.endsWith('/orgs/sticker/members')) return jsonResponse(ORG_MEMBERS)
        if (path.endsWith('/api/v1/orgs')) return jsonResponse(ORGS)
        return jsonResponse({ error: 'not found' }, 404)
      }),
    )
    window.history.pushState({}, '', '/sticker/settings?tab=deleted')
    const container = document.createElement('div')
    container.id = 'root'
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<App />)
    })
    await waitForText('No deleted projects.')
    act(() => root.unmount())
  })
})
