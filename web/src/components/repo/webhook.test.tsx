import { act } from 'react'
import type { ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  EVENT_GROUPS,
  WEBHOOK_EVENTS,
  WebhookSettings,
  eventMode,
  isPayloadURL,
  summarizeEvents,
  webhookEventLabel,
} from './WebhookSettings'
import type { WebhookDeliveryResponse, WebhookResponse } from '../../api/models'

vi.mock('../../api/endpoints', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/endpoints')>()
  return {
    ...actual,
    listWebhooks: vi.fn(async () => []),
    createWebhook: vi.fn(),
    updateWebhook: vi.fn(),
    deleteWebhook: vi.fn(),
    rotateWebhookSecret: vi.fn(),
    testWebhook: vi.fn(),
    listWebhookDeliveries: vi.fn(async () => []),
    redeliverWebhookDelivery: vi.fn(),
  }
})

const endpoints = await import('../../api/endpoints')

async function render(node: ReactNode) {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  await act(async () => {
    root.render(node)
  })
  return { container, root }
}

function click(el: Element | null | undefined) {
  act(() => {
    ;(el as HTMLElement).dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
}

function type(el: Element | null | undefined, value: string) {
  act(() => {
    const target = el as HTMLInputElement
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    setter?.call(target, value)
    target.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

async function waitFor(predicate: () => boolean, timeoutMs = 2000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (predicate()) return
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
  }
  throw new Error('timed out waiting for the UI to settle')
}

function button(container: HTMLElement, text: string): HTMLElement {
  const found = [...container.querySelectorAll('button')].find((el) => el.textContent?.trim() === text)
  if (!found) throw new Error(`button ${text} not found`)
  return found
}

function labelled(label: string): HTMLElement | undefined {
  return [...document.querySelectorAll<HTMLElement>('button')].find(
    (element) =>
      element.getAttribute('aria-label') === label ||
      (element.getAttribute('aria-labelledby') ?? '')
        .split(' ')
        .some((id) => document.getElementById(id)?.textContent === label),
  )
}

async function menuAction(webhookLabel: string, item: string) {
  click(labelled(`Manage ${webhookLabel}`))
  await waitFor(() => document.querySelectorAll('[role="menuitem"]').length > 0)
  const entry = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.includes(item))
  if (!entry) throw new Error(`menu item ${item} not found`)
  click(entry)
}

async function confirmDialog(label: string) {
  await waitFor(() => document.querySelector('[role="alertdialog"]') !== null)
  const dialog = document.querySelector('[role="alertdialog"]') as HTMLElement
  click(button(dialog, label))
}

function hook(overrides: Partial<WebhookResponse> = {}): WebhookResponse {
  return {
    id: 'h1',
    project_id: 'p1',
    name: 'ci',
    url: 'https://ci.example.com/hooks/nipa',
    events: ['push', 'mr.merged'],
    path_prefix: '',
    is_active: true,
    insecure_tls: false,
    created_at: '2026-09-27T10:00:00Z',
    updated_at: '2026-09-27T10:00:00Z',
    ...overrides,
  }
}

function delivery(overrides: Partial<WebhookDeliveryResponse> = {}): WebhookDeliveryResponse {
  return {
    id: 'd1',
    webhook_id: 'h1',
    event_type: 'push',
    state: 'delivered',
    attempt: 1,
    response_status: 200,
    created_at: '2026-09-27T10:00:00Z',
    ...overrides,
  }
}

afterEach(() => {
  vi.resetAllMocks()
  document.body.innerHTML = ''
})

describe('WebhookSettings', () => {
  it('lists webhooks compactly and toggles the active flag', async () => {
    vi.mocked(endpoints.listWebhooks)
      .mockResolvedValueOnce([hook({ path_prefix: 'art', insecure_tls: true })])
      .mockResolvedValue([hook({ is_active: false })])
    vi.mocked(endpoints.updateWebhook).mockResolvedValue(hook({ is_active: false }))

    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('https://ci.example.com/hooks/nipa') ?? false)
    expect(container.textContent).toContain('Push, Merge request merged')
    expect(container.textContent).toContain('pushes under /art')
    expect(container.textContent).toContain('SSL not verified')
    expect(container.querySelector('table')).toBeNull()

    const toggle = labelled('Toggle ci') as HTMLElement
    expect(toggle.getAttribute('aria-pressed')).toBe('true')
    click(toggle)
    await waitFor(() => vi.mocked(endpoints.updateWebhook).mock.calls.length > 0)
    expect(endpoints.updateWebhook).toHaveBeenCalledWith('acme', 'game', 'h1', { is_active: false })
    await waitFor(() => container.textContent?.includes('Disabled') ?? false)
    expect((labelled('Toggle ci') as HTMLElement).getAttribute('aria-pressed')).toBe('false')
    act(() => root.unmount())
  })

  async function openDialog() {
    const view = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => view.container.textContent?.includes('No webhooks') ?? false)
    click(button(view.container, 'Add webhook'))
    await waitFor(() => document.body.querySelector('[role="dialog"]') !== null)
    return view
  }

  const dialog = () => document.body.querySelector('[role="dialog"]') as HTMLElement
  const urlInput = () => dialog().querySelector<HTMLInputElement>('input[type="url"]')
  const radio = (value: string) => dialog().querySelector<HTMLInputElement>(`input[type="radio"][value="${value}"]`)
  const box = (value: string) => dialog().querySelector<HTMLInputElement>(`input[type="checkbox"][value="${value}"]`)
  const labelledBox = (label: string) => {
    const el = [...dialog().querySelectorAll('label')].find((l) => l.textContent === label) as HTMLLabelElement
    return document.getElementById(el.htmlFor) as HTMLInputElement
  }
  const submit = (label = 'Add webhook') => button(dialog(), label) as HTMLButtonElement

  it('covers every server event and groups tags separately', () => {
    expect(WEBHOOK_EVENTS.map((entry) => entry.value)).toEqual([
      'push',
      'branch.created',
      'branch.deleted',
      'tag.created',
      'tag.deleted',
      'lock.release_requested',
      'mr.created',
      'mr.updated',
      'mr.synchronized',
      'mr.merged',
      'mr.closed',
      'mr.reopened',
      'mr.ready_for_review',
      'mr.review_submitted',
      'mr.review_dismissed',
      'mr.review_requested',
      'mr.review_request_removed',
      'mr.comment_created',
      'mr.check_reported',
    ])
    expect(EVENT_GROUPS).toEqual(['Repository', 'Tags', 'Merge requests', 'Locks'])
    expect(WEBHOOK_EVENTS.filter((entry) => entry.group === 'Tags').map((entry) => entry.value)).toEqual(['tag.created', 'tag.deleted'])
    for (const entry of WEBHOOK_EVENTS) expect(EVENT_GROUPS).toContain(entry.group)
    expect(webhookEventLabel('tag.created')).toBe('Tag created')
    expect(webhookEventLabel('tag.deleted')).toBe('Tag deleted')
    expect(webhookEventLabel('mr.ready_for_review')).toBe('Merge request ready for review')
    expect(webhookEventLabel('mr.check_reported')).toBe('Merge request check reported')
    expect(webhookEventLabel('unknown.event')).toBe('unknown.event')
  })

  it('validates the payload url', () => {
    expect(isPayloadURL('https://ci.example.com/hook')).toBe(true)
    expect(isPayloadURL(' http://10.0.0.1:8080/x ')).toBe(true)
    expect(isPayloadURL('ftp://ci.example.com')).toBe(false)
    expect(isPayloadURL('ci.example.com')).toBe(false)
  })

  it('summarizes events and derives the preset', () => {
    const all = WEBHOOK_EVENTS.map((entry) => entry.value)
    expect(eventMode(['push'])).toBe('push')
    expect(eventMode(all)).toBe('all')
    expect(eventMode(['push', 'mr.merged'])).toBe('custom')
    expect(summarizeEvents([])).toBe('No events')
    expect(summarizeEvents(all)).toBe('All events')
    expect(summarizeEvents(['push'])).toBe('Push')
    expect(summarizeEvents(['push', 'tag.created', 'mr.merged', 'mr.closed'])).toBe('Push, Tag created +2 more')
  })

  it('creates a push webhook and reveals the secret once', async () => {
    vi.mocked(endpoints.listWebhooks)
      .mockResolvedValueOnce([])
      .mockResolvedValue([hook({ secret: undefined })])
    vi.mocked(endpoints.createWebhook).mockResolvedValue(hook({ secret: 'deadbeef' }))
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })

    const { container, root } = await openDialog()
    expect(submit().disabled).toBe(true)
    type(urlInput(), 'not a url')
    expect(document.body.textContent).toContain('Enter a full http:// or https:// URL.')
    expect(submit().disabled).toBe(true)
    type(urlInput(), 'https://ci.example.com/hooks/nipa')
    type(dialog().querySelector('input[placeholder="e.g. CI notifications"]'), ' ci ')
    type(dialog().querySelector('input[placeholder="e.g. assets"]'), 'art/')
    click(labelledBox('Verify SSL certificate'))
    expect(document.body.textContent).toContain('Certificates are not checked')
    click(submit())

    await waitFor(() => container.textContent?.includes('deadbeef') ?? false)
    expect(endpoints.createWebhook).toHaveBeenCalledWith('acme', 'game', {
      name: 'ci',
      url: 'https://ci.example.com/hooks/nipa',
      events: ['push'],
      path_prefix: 'art/',
      is_active: true,
      insecure_tls: true,
    })
    expect(container.textContent).toContain('Signing secret for ci')
    const copy = [...container.querySelectorAll<HTMLElement>('[aria-labelledby]')].find((element) =>
      (element.getAttribute('aria-labelledby') ?? '').split(' ').some((id) => document.getElementById(id)?.textContent === 'Copy secret'),
    )
    await act(async () => {
      copy?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(writeText).toHaveBeenCalledWith('deadbeef')

    click(container.querySelector('button[class*="BannerDismiss"]'))
    await waitFor(() => !(container.textContent?.includes('deadbeef') ?? false))
    act(() => root.unmount())
  })

  it('subscribes to everything or to picked events', async () => {
    vi.mocked(endpoints.createWebhook).mockResolvedValue(hook())
    const { root } = await openDialog()
    type(urlInput(), 'https://ci.example.com/all')
    click(radio('all'))
    expect(dialog().querySelector('input[placeholder="e.g. assets"]')).not.toBeNull()
    click(submit())
    await waitFor(() => vi.mocked(endpoints.createWebhook).mock.calls.length === 1)
    expect(vi.mocked(endpoints.createWebhook).mock.calls[0][2].events).toEqual(WEBHOOK_EVENTS.map((entry) => entry.value))
    act(() => root.unmount())
    document.body.innerHTML = ''

    const second = await openDialog()
    type(urlInput(), 'https://ci.example.com/mr')
    type(dialog().querySelector('input[placeholder="e.g. assets"]'), 'docs')
    click(radio('custom'))
    expect(document.body.textContent).toContain('Merge requests')
    expect(document.body.textContent).toContain(`1 of ${WEBHOOK_EVENTS.length} selected`)
    click(box('push'))
    expect(document.body.textContent).toContain('Choose at least one event.')
    expect(submit().disabled).toBe(true)
    expect(dialog().querySelector('input[placeholder="e.g. assets"]')).toBeNull()

    // A group checkbox selects and clears the whole group.
    const tags = dialog().querySelector<HTMLInputElement>('input[aria-label="All Tags events"]') as HTMLInputElement
    click(tags)
    expect(box('tag.created')?.checked).toBe(true)
    expect(box('tag.deleted')?.checked).toBe(true)
    click(tags)
    expect(box('tag.deleted')?.checked).toBe(false)

    click(button(dialog(), 'Select all'))
    expect(document.body.textContent).toContain(`${WEBHOOK_EVENTS.length} of ${WEBHOOK_EVENTS.length} selected`)
    click(button(dialog(), 'Clear'))
    expect(document.body.textContent).toContain('Choose at least one event.')

    click(box('mr.merged'))
    click(box('mr.created'))
    click(box('tag.created'))
    click(box('mr.check_reported'))
    expect(dialog().querySelector<HTMLInputElement>('input[aria-label="All Tags events"]')?.indeterminate).toBe(true)
    click(labelledBox('Active'))
    click(submit())
    await waitFor(() => vi.mocked(endpoints.createWebhook).mock.calls.length === 2)
    expect(vi.mocked(endpoints.createWebhook).mock.calls[1][2]).toEqual({
      name: '',
      url: 'https://ci.example.com/mr',
      events: ['tag.created', 'mr.created', 'mr.merged', 'mr.check_reported'],
      path_prefix: '',
      is_active: false,
      insecure_tls: false,
    })
    act(() => second.root.unmount())
  })

  it('edits an existing webhook with its settings prefilled', async () => {
    vi.mocked(endpoints.listWebhooks).mockResolvedValue([hook({ path_prefix: 'art', insecure_tls: true, is_active: false })])
    vi.mocked(endpoints.updateWebhook).mockResolvedValue(hook())

    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('https://ci.example.com/hooks/nipa') ?? false)
    await menuAction('ci', 'Edit')
    await waitFor(() => document.body.querySelector('[role="dialog"]') !== null)

    expect(urlInput()?.value).toBe('https://ci.example.com/hooks/nipa')
    expect(radio('custom')?.checked).toBe(true)
    expect(box('push')?.checked).toBe(true)
    expect(box('mr.merged')?.checked).toBe(true)
    expect(labelledBox('Verify SSL certificate').checked).toBe(false)
    expect(labelledBox('Active').checked).toBe(false)
    expect(document.body.textContent).toContain('keep using the current signing secret')

    type(dialog().querySelector('input[placeholder="e.g. CI notifications"]'), 'ci-build')
    click(radio('push'))
    click(labelledBox('Verify SSL certificate'))
    click(submit('Save changes'))
    await waitFor(() => vi.mocked(endpoints.updateWebhook).mock.calls.length > 0)
    expect(endpoints.updateWebhook).toHaveBeenCalledWith('acme', 'game', 'h1', {
      name: 'ci-build',
      url: 'https://ci.example.com/hooks/nipa',
      events: ['push'],
      path_prefix: 'art',
      is_active: false,
      insecure_tls: false,
    })
    expect(endpoints.createWebhook).not.toHaveBeenCalled()
    act(() => root.unmount())
  })

  it('opens the edit dialog from the name and presets everything', async () => {
    vi.mocked(endpoints.listWebhooks).mockResolvedValue([hook({ name: '', events: WEBHOOK_EVENTS.map((e) => e.value) })])
    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('All events') ?? false)
    expect(container.textContent).toContain('(unnamed)')
    click(button(container, '(unnamed)'))
    await waitFor(() => document.body.querySelector('[role="dialog"]') !== null)
    expect(radio('all')?.checked).toBe(true)
    click(button(dialog(), 'Cancel'))
    await waitFor(() => document.body.querySelector('[role="dialog"]') === null)
    act(() => root.unmount())
  })

  it('keeps the current events when switching from a preset to picking events', async () => {
    const all = WEBHOOK_EVENTS.map((entry) => entry.value)
    vi.mocked(endpoints.listWebhooks).mockResolvedValue([hook({ events: all })])
    vi.mocked(endpoints.updateWebhook).mockResolvedValue(hook())
    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('All events') ?? false)
    await menuAction('ci', 'Edit')
    await waitFor(() => document.body.querySelector('[role="dialog"]') !== null)
    expect(radio('all')?.checked).toBe(true)

    click(radio('custom'))
    expect(document.body.textContent).toContain(`${all.length} of ${all.length} selected`)
    click(box('mr.updated'))
    click(submit('Save changes'))
    await waitFor(() => vi.mocked(endpoints.updateWebhook).mock.calls.length > 0)
    expect(vi.mocked(endpoints.updateWebhook).mock.calls[0][3].events).toEqual(all.filter((value) => value !== 'mr.updated'))
    act(() => root.unmount())
    document.body.innerHTML = ''

    // A new webhook starts the picker from "Pushes only".
    vi.mocked(endpoints.listWebhooks).mockResolvedValue([])
    const fresh = await openDialog()
    click(radio('all'))
    click(radio('push'))
    click(radio('custom'))
    expect(document.body.textContent).toContain(`1 of ${all.length} selected`)
    expect(box('push')?.checked).toBe(true)
    act(() => fresh.root.unmount())
  })

  it('shows deliveries and redelivers one', async () => {
    vi.mocked(endpoints.listWebhooks).mockResolvedValue([hook()])
    vi.mocked(endpoints.listWebhookDeliveries).mockResolvedValue([
      delivery(),
      delivery({ id: 'd2', state: 'failed', attempt: 5, response_status: 500, last_error: 'receiver exploded' }),
    ])
    vi.mocked(endpoints.redeliverWebhookDelivery).mockResolvedValue(delivery())

    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('https://ci.example.com') ?? false)

    await menuAction('ci', 'Recent deliveries')
    await waitFor(() => container.textContent?.includes('receiver exploded') ?? false)
    expect(container.textContent).toContain('Delivered')
    expect(container.textContent).toContain('Failed')
    expect(container.textContent).toContain('HTTP 500')
    expect(container.textContent).toContain('attempt 5')

    const failedRow = [...container.querySelectorAll('li')].find((row) => row.textContent?.includes('receiver exploded'))
    click(failedRow?.querySelector('button'))
    await waitFor(() => vi.mocked(endpoints.redeliverWebhookDelivery).mock.calls.length > 0)
    expect(endpoints.redeliverWebhookDelivery).toHaveBeenCalledWith('acme', 'game', 'h1', 'd2')

    const before = vi.mocked(endpoints.listWebhookDeliveries).mock.calls.length
    click(button(container, 'Refresh'))
    await waitFor(() => vi.mocked(endpoints.listWebhookDeliveries).mock.calls.length > before)

    click(button(container, 'Hide'))
    await waitFor(() => !(container.textContent?.includes('receiver exploded') ?? false))
    act(() => root.unmount())
  })

  it('toggles deliveries closed from the menu and shows an empty log', async () => {
    vi.mocked(endpoints.listWebhooks).mockResolvedValue([hook()])
    vi.mocked(endpoints.listWebhookDeliveries).mockResolvedValue([])
    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('https://ci.example.com') ?? false)
    await menuAction('ci', 'Recent deliveries')
    await waitFor(() => container.textContent?.includes('No deliveries yet.') ?? false)
    await menuAction('ci', 'Hide deliveries')
    await waitFor(() => !(container.textContent?.includes('No deliveries yet.') ?? false))
    act(() => root.unmount())
  })

  it('sends a test delivery and expands the log', async () => {
    vi.mocked(endpoints.listWebhooks).mockResolvedValue([hook()])
    vi.mocked(endpoints.testWebhook).mockResolvedValue(delivery({ id: 'd9', state: 'pending', response_status: undefined }))
    vi.mocked(endpoints.listWebhookDeliveries).mockResolvedValue([
      delivery({ id: 'd9', state: 'pending', response_status: undefined }),
    ])

    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('https://ci.example.com') ?? false)

    await menuAction('ci', 'Send test')
    await waitFor(() => container.textContent?.includes('Pending') ?? false)
    expect(container.textContent).toContain('No response')
    expect(endpoints.testWebhook).toHaveBeenCalledWith('acme', 'game', 'h1')
    expect(endpoints.listWebhookDeliveries).toHaveBeenCalledWith('acme', 'game', 'h1')
    act(() => root.unmount())
  })

  it('rotates the secret and deletes the webhook', async () => {
    vi.mocked(endpoints.listWebhooks).mockResolvedValueOnce([hook()]).mockResolvedValue([])
    vi.mocked(endpoints.rotateWebhookSecret).mockResolvedValue(hook({ secret: 'rotated-secret' }))
    vi.mocked(endpoints.deleteWebhook).mockResolvedValue({ message: 'webhook deleted' })

    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('https://ci.example.com') ?? false)

    await menuAction('ci', 'Rotate secret')
    await confirmDialog('Rotate secret')
    await waitFor(() => container.textContent?.includes('rotated-secret') ?? false)
    expect(endpoints.rotateWebhookSecret).toHaveBeenCalledWith('acme', 'game', 'h1')

    await menuAction('ci', 'Delete')
    await confirmDialog('Delete')
    await waitFor(() => vi.mocked(endpoints.deleteWebhook).mock.calls.length > 0)
    expect(endpoints.deleteWebhook).toHaveBeenCalledWith('acme', 'game', 'h1')
    await waitFor(() => container.textContent?.includes('No webhooks') ?? false)
    act(() => root.unmount())
  })

  it('shows an action error', async () => {
    vi.mocked(endpoints.listWebhooks).mockResolvedValue([hook()])
    vi.mocked(endpoints.testWebhook).mockRejectedValue(new Error('receiver down'))
    const { container, root } = await render(<WebhookSettings org="acme" project="game" />)
    await waitFor(() => container.textContent?.includes('https://ci.example.com') ?? false)
    await menuAction('ci', 'Send test')
    await waitFor(() => container.textContent?.includes('receiver down') ?? false)
    act(() => root.unmount())
  })
})
