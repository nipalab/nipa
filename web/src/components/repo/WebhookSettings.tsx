import { useId, useState } from 'react'
import {
  ActionList,
  ActionMenu,
  Button,
  Checkbox,
  FormControl,
  IconButton,
  Label,
  Radio,
  Stack,
  Text,
  TextInput,
  ToggleSwitch,
  VisuallyHidden,
} from '@primer/react'
import {
  KebabHorizontalIcon,
  PencilIcon,
  PlusIcon,
  SyncIcon,
  PaperAirplaneIcon,
  HistoryIcon,
  KeyIcon,
  TrashIcon,
  WebhookIcon,
} from '@primer/octicons-react'
import {
  createWebhook,
  deleteWebhook,
  listWebhookDeliveries,
  listWebhooks,
  redeliverWebhookDelivery,
  rotateWebhookSecret,
  testWebhook,
  updateWebhook,
} from '../../api/endpoints'
import type { CreateWebhookInput, WebhookDeliveryResponse, WebhookResponse } from '../../api/models'
import { useAction, useAsync } from '../../hooks'
import { useConfirmAction } from '../confirm'
import { FormDialog } from '../FormDialog'
import { SecretReveal } from '../SecretReveal'
import { SettingsCard } from '../SettingsCard'
import { StateBadge } from '../StateBadge'
import { Timestamp } from '../Timestamp'
import { ErrorBanner, Mono } from '../ui'

export type WebhookEventGroup = 'Repository' | 'Tags' | 'Merge requests' | 'Locks'

export const WEBHOOK_EVENTS: { value: string; label: string; group: WebhookEventGroup; short: string }[] = [
  { value: 'push', label: 'Push', group: 'Repository', short: 'Push' },
  { value: 'branch.created', label: 'Branch created', group: 'Repository', short: 'Branch created' },
  { value: 'branch.deleted', label: 'Branch deleted', group: 'Repository', short: 'Branch deleted' },
  { value: 'tag.created', label: 'Tag created', group: 'Tags', short: 'Tag created' },
  { value: 'tag.deleted', label: 'Tag deleted', group: 'Tags', short: 'Tag deleted' },
  { value: 'lock.release_requested', label: 'Lock release requested', group: 'Locks', short: 'Release requested' },
  { value: 'mr.created', label: 'Merge request created', group: 'Merge requests', short: 'Created' },
  { value: 'mr.updated', label: 'Merge request updated', group: 'Merge requests', short: 'Updated' },
  { value: 'mr.synchronized', label: 'Merge request synchronized', group: 'Merge requests', short: 'New commits pushed' },
  { value: 'mr.merged', label: 'Merge request merged', group: 'Merge requests', short: 'Merged' },
  { value: 'mr.closed', label: 'Merge request closed', group: 'Merge requests', short: 'Closed' },
  { value: 'mr.reopened', label: 'Merge request reopened', group: 'Merge requests', short: 'Reopened' },
  {
    value: 'mr.ready_for_review',
    label: 'Merge request ready for review',
    group: 'Merge requests',
    short: 'Ready for review',
  },
  { value: 'mr.review_submitted', label: 'Merge request review submitted', group: 'Merge requests', short: 'Review submitted' },
  { value: 'mr.review_dismissed', label: 'Merge request review dismissed', group: 'Merge requests', short: 'Review dismissed' },
  { value: 'mr.review_requested', label: 'Merge request review requested', group: 'Merge requests', short: 'Review requested' },
  {
    value: 'mr.review_request_removed',
    label: 'Merge request review request removed',
    group: 'Merge requests',
    short: 'Review request removed',
  },
  { value: 'mr.comment_created', label: 'Merge request comment created', group: 'Merge requests', short: 'Comment created' },
  {
    value: 'mr.check_reported',
    label: 'Merge request check reported',
    group: 'Merge requests',
    short: 'Check reported',
  },
]

export const EVENT_GROUPS: readonly WebhookEventGroup[] = ['Repository', 'Tags', 'Merge requests', 'Locks']

const ALL_EVENTS = WEBHOOK_EVENTS.map((entry) => entry.value)

export type EventMode = 'push' | 'all' | 'custom'

export function isPayloadURL(value: string): boolean {
  try {
    const url = new URL(value.trim())
    return (url.protocol === 'http:' || url.protocol === 'https:') && url.host !== ''
  } catch {
    return false
  }
}

export function webhookEventLabel(event: string): string {
  return WEBHOOK_EVENTS.find((entry) => entry.value === event)?.label ?? event
}

// eventMode picks the preset a stored event list matches, so the edit dialog
// opens on "Push only" / "Everything" instead of a wall of checkboxes.
export function eventMode(events: string[]): EventMode {
  if (events.length === 1 && events[0] === 'push') return 'push'
  if (ALL_EVENTS.every((value) => events.includes(value))) return 'all'
  return 'custom'
}

// summarizeEvents keeps the list row one line long whatever the subscription.
export function summarizeEvents(events: string[]): string {
  if (events.length === 0) return 'No events'
  if (eventMode(events) === 'all') return 'All events'
  const labels = events.map(webhookEventLabel)
  if (labels.length <= 2) return labels.join(', ')
  return `${labels.slice(0, 2).join(', ')} +${labels.length - 2} more`
}

function webhookTitle(webhook: WebhookResponse): string {
  return webhook.name || webhook.url
}

export function WebhookSettings({ org, project }: { org: string; project: string }) {
  const confirm = useConfirmAction()
  const { data: webhooks, error, loading, reload } = useAsync(() => listWebhooks(org, project), [org, project])
  const { run, error: actionError, clearError } = useAction()
  const [editing, setEditing] = useState<WebhookResponse | 'new' | null>(null)
  const [expanded, setExpanded] = useState<string | null>(null)
  const [deliveriesNonce, setDeliveriesNonce] = useState(0)
  const [revealedSecret, setRevealedSecret] = useState<{ name: string; secret: string } | null>(null)

  function showDeliveries(webhook: WebhookResponse, toggle: boolean) {
    setExpanded((current) => (toggle && current === webhook.id ? null : webhook.id))
    setDeliveriesNonce((value) => value + 1)
  }

  function handleToggleActive(webhook: WebhookResponse) {
    void run(async () => {
      await updateWebhook(org, project, webhook.id, { is_active: !webhook.is_active })
      reload()
    })
  }

  async function handleRotate(webhook: WebhookResponse) {
    const ok = await confirm({
      title: 'Rotate signing secret?',
      content: 'The current secret stops working immediately. Update the receiver with the new one.',
      confirmLabel: 'Rotate secret',
    })
    if (!ok) return
    await run(async () => {
      const rotated = await rotateWebhookSecret(org, project, webhook.id)
      if (rotated.secret) {
        setRevealedSecret({ name: webhookTitle(rotated), secret: rotated.secret })
      }
    })
  }

  function handleTest(webhook: WebhookResponse) {
    void run(async () => {
      await testWebhook(org, project, webhook.id)
      showDeliveries(webhook, false)
    })
  }

  async function handleDelete(webhook: WebhookResponse) {
    const ok = await confirm({
      title: 'Delete webhook?',
      content: `${webhookTitle(webhook)} will stop receiving events. This cannot be undone.`,
      confirmLabel: 'Delete',
    })
    if (!ok) return
    await run(async () => {
      await deleteWebhook(org, project, webhook.id)
      if (expanded === webhook.id) {
        setExpanded(null)
      }
      reload()
    })
  }

  const list = webhooks ?? []

  return (
    <Stack direction="vertical" gap="normal">
      <SettingsCard
        title="Webhooks"
        description="Signed HTTP POST notifications for pushes, branches, tags, locks and merge requests."
        actions={
          <Button size="small" variant="primary" leadingVisual={PlusIcon} onClick={() => setEditing('new')}>
            Add webhook
          </Button>
        }
      >
        {(actionError || error || revealedSecret) && (
          <div className="nipa-srow-notices">
            <ErrorBanner error={actionError ?? error} onDismiss={actionError ? clearError : undefined} />
            {revealedSecret && (
              <SecretReveal
                title={`Signing secret for ${revealedSecret.name}`}
                message="Copy it now and configure your receiver with it. The secret is only shown when it is created or rotated."
                secret={revealedSecret.secret}
                copyLabel="Copy secret"
                onDismiss={() => setRevealedSecret(null)}
              />
            )}
          </div>
        )}

        {loading && list.length === 0 && <div className="nipa-srow-empty">Loading webhooks…</div>}
        {!loading && list.length === 0 && (
          <div className="nipa-srow-empty">
            <WebhookIcon size={24} />
            <div style={{ fontWeight: 600, marginTop: 8 }}>No webhooks yet</div>
            <div>Add one to notify CI or chat about repository events.</div>
          </div>
        )}

        {list.map((webhook) => (
          <div key={webhook.id} className="nipa-srow-item">
            <WebhookRow
              webhook={webhook}
              deliveriesOpen={expanded === webhook.id}
              onToggleActive={() => handleToggleActive(webhook)}
              onEdit={() => setEditing(webhook)}
              onTest={() => handleTest(webhook)}
              onDeliveries={() => showDeliveries(webhook, true)}
              onRotate={() => void handleRotate(webhook)}
              onDelete={() => void handleDelete(webhook)}
            />
            {expanded === webhook.id && (
              <div className="nipa-webhook-deliveries">
                <WebhookDeliveries
                  key={`${webhook.id}:${deliveriesNonce}`}
                  org={org}
                  project={project}
                  webhookId={webhook.id}
                  onClose={() => setExpanded(null)}
                />
              </div>
            )}
          </div>
        ))}
      </SettingsCard>

      {editing && (
        <WebhookDialog
          webhook={editing === 'new' ? undefined : editing}
          onClose={() => setEditing(null)}
          onSubmit={async (input) => {
            if (editing === 'new') {
              const created = await createWebhook(org, project, input)
              if (created.secret) {
                setRevealedSecret({ name: webhookTitle(created), secret: created.secret })
              }
            } else {
              await updateWebhook(org, project, editing.id, input)
            }
            reload()
          }}
        />
      )}
    </Stack>
  )
}

function WebhookRow({
  webhook,
  deliveriesOpen,
  onToggleActive,
  onEdit,
  onTest,
  onDeliveries,
  onRotate,
  onDelete,
}: {
  webhook: WebhookResponse
  deliveriesOpen: boolean
  onToggleActive: () => void
  onEdit: () => void
  onTest: () => void
  onDeliveries: () => void
  onRotate: () => void
  onDelete: () => void
}) {
  const toggleLabelId = useId()
  const title = webhookTitle(webhook)
  const eventTitle = webhook.events.map(webhookEventLabel).join('\n')

  return (
    <div className="nipa-srow-row">
      <span
        className="nipa-srow-dot"
        data-active={webhook.is_active}
        title={webhook.is_active ? 'Active' : 'Disabled'}
        aria-hidden="true"
      />
      <div className="nipa-srow-main">
        <div className="nipa-srow-title">
          <button type="button" className="nipa-srow-name" onClick={onEdit} title={`Edit ${title}`}>
            {webhook.name || '(unnamed)'}
          </button>
          {!webhook.is_active && <Label variant="secondary">Disabled</Label>}
          {webhook.insecure_tls && <Label variant="attention">SSL not verified</Label>}
        </div>
        <span className="nipa-srow-sub" title={webhook.url}>
          {webhook.url}
        </span>
        <div className="nipa-srow-meta">
          <span title={eventTitle}>{summarizeEvents(webhook.events)}</span>
          {webhook.path_prefix && (
            <>
              <span aria-hidden="true">·</span>
              <span>
                pushes under <Mono>/{webhook.path_prefix.replace(/^\/+/, '')}</Mono>
              </span>
            </>
          )}
        </div>
      </div>
      <div className="nipa-srow-actions">
        <VisuallyHidden id={toggleLabelId}>{`Toggle ${title}`}</VisuallyHidden>
        <ToggleSwitch
          aria-labelledby={toggleLabelId}
          size="small"
          statusLabelPosition="start"
          checked={webhook.is_active}
          onClick={onToggleActive}
        />
        <ActionMenu>
          <ActionMenu.Anchor>
            <IconButton icon={KebabHorizontalIcon} variant="invisible" aria-label={`Manage ${title}`} />
          </ActionMenu.Anchor>
          <ActionMenu.Overlay width="small" align="end">
            <ActionList>
              <ActionList.Item onSelect={onEdit}>
                <ActionList.LeadingVisual>
                  <PencilIcon />
                </ActionList.LeadingVisual>
                Edit
              </ActionList.Item>
              <ActionList.Item onSelect={onTest}>
                <ActionList.LeadingVisual>
                  <PaperAirplaneIcon />
                </ActionList.LeadingVisual>
                Send test
              </ActionList.Item>
              <ActionList.Item onSelect={onDeliveries}>
                <ActionList.LeadingVisual>
                  <HistoryIcon />
                </ActionList.LeadingVisual>
                {deliveriesOpen ? 'Hide deliveries' : 'Recent deliveries'}
              </ActionList.Item>
              <ActionList.Item onSelect={onRotate}>
                <ActionList.LeadingVisual>
                  <KeyIcon />
                </ActionList.LeadingVisual>
                Rotate secret
              </ActionList.Item>
              <ActionList.Divider />
              <ActionList.Item variant="danger" onSelect={onDelete}>
                <ActionList.LeadingVisual>
                  <TrashIcon />
                </ActionList.LeadingVisual>
                Delete
              </ActionList.Item>
            </ActionList>
          </ActionMenu.Overlay>
        </ActionMenu>
      </div>
    </div>
  )
}

const EVENT_PRESETS: { mode: EventMode; title: string; description: string }[] = [
  { mode: 'push', title: 'Pushes only', description: 'Each push to any branch.' },
  { mode: 'all', title: 'Everything', description: 'Every event, including new ones.' },
  { mode: 'custom', title: 'Pick events', description: 'Choose individual events.' },
]

function WebhookDialog({
  webhook,
  onClose,
  onSubmit,
}: {
  webhook?: WebhookResponse
  onClose: () => void
  onSubmit: (input: CreateWebhookInput) => Promise<void>
}) {
  const editing = webhook !== undefined
  const initialMode = webhook ? eventMode(webhook.events) : 'push'
  const [name, setName] = useState(webhook?.name ?? '')
  const [url, setUrl] = useState(webhook?.url ?? '')
  const [mode, setMode] = useState<EventMode>(initialMode)
  const [picked, setPicked] = useState<string[]>(webhook?.events.length ? webhook.events : ['push'])
  const [pathPrefix, setPathPrefix] = useState(webhook?.path_prefix ?? '')
  const [isActive, setIsActive] = useState(webhook?.is_active ?? true)
  const [verifyTLS, setVerifyTLS] = useState(!(webhook?.insecure_tls ?? false))

  const events = mode === 'push' ? ['push'] : mode === 'all' ? ALL_EVENTS : picked
  const urlInvalid = url.trim() !== '' && !isPayloadURL(url)
  const pushSelected = events.includes('push')

  // choosePreset seeds the picker with what the current preset sends, so
  // switching from Everything to Pick events to drop one event keeps the rest.
  function choosePreset(next: EventMode) {
    if (next === 'custom' && mode !== 'custom') setPicked(events)
    setMode(next)
  }

  function toggleEvent(value: string) {
    setPicked((current) => (current.includes(value) ? current.filter((entry) => entry !== value) : [...current, value]))
  }

  function toggleGroup(group: WebhookEventGroup, select: boolean) {
    const values = WEBHOOK_EVENTS.filter((entry) => entry.group === group).map((entry) => entry.value)
    setPicked((current) => (select ? [...new Set([...current, ...values])] : current.filter((entry) => !values.includes(entry))))
  }

  return (
    <FormDialog
      title={editing ? 'Edit webhook' : 'Add webhook'}
      width="large"
      submitLabel={editing ? 'Save changes' : 'Add webhook'}
      submitDisabled={!isPayloadURL(url) || events.length === 0}
      onClose={onClose}
      onSubmit={() =>
        onSubmit({
          name: name.trim(),
          url: url.trim(),
          events: ALL_EVENTS.filter((value) => events.includes(value)),
          path_prefix: pushSelected ? pathPrefix.trim() : '',
          is_active: isActive,
          insecure_tls: !verifyTLS,
        })
      }
    >
      <section className="nipa-form-section">
        <h3>Endpoint</h3>
        <FormControl required>
          <FormControl.Label>Payload URL</FormControl.Label>
          <TextInput
            block
            autoFocus
            type="url"
            placeholder="https://ci.example.com/hooks/nipa"
            value={url}
            validationStatus={urlInvalid ? 'error' : undefined}
            onChange={(event) => setUrl(event.target.value)}
          />
          {urlInvalid ? (
            <FormControl.Validation variant="error">Enter a full http:// or https:// URL.</FormControl.Validation>
          ) : (
            <FormControl.Caption>
              {editing
                ? 'Requests keep using the current signing secret; rotate it from the webhook menu.'
                : 'Each request is signed with HMAC-SHA256; the secret is shown once after you add the webhook.'}
            </FormControl.Caption>
          )}
        </FormControl>
        <FormControl>
          <FormControl.Label>Name</FormControl.Label>
          <TextInput block placeholder="e.g. CI notifications" value={name} onChange={(event) => setName(event.target.value)} />
          <FormControl.Caption>Optional label shown in the webhook list.</FormControl.Caption>
        </FormControl>
      </section>

      <section className="nipa-form-section">
        <h3>Events</h3>
        <div className="nipa-choices" role="radiogroup" aria-label="Which events trigger this webhook">
          {EVENT_PRESETS.map((preset) => (
            <label key={preset.mode} className="nipa-choice" data-selected={mode === preset.mode}>
              <Radio name="webhook-events" value={preset.mode} checked={mode === preset.mode} onChange={() => choosePreset(preset.mode)} />
              <span>
                <span className="nipa-choice-title">{preset.title}</span>
                <span className="nipa-choice-desc">{preset.description}</span>
              </span>
            </label>
          ))}
        </div>

        {mode === 'custom' && (
          <div className="nipa-webhook-events">
            <div className="nipa-webhook-events-head">
              <Text style={{ fontSize: 12, color: picked.length === 0 ? 'var(--fgColor-danger)' : 'var(--fgColor-muted)' }}>
                {picked.length === 0 ? 'Choose at least one event.' : `${picked.length} of ${ALL_EVENTS.length} selected`}
              </Text>
              <Stack direction="horizontal" gap="condensed">
                <Button size="small" variant="invisible" onClick={() => setPicked(ALL_EVENTS)}>
                  Select all
                </Button>
                <Button size="small" variant="invisible" onClick={() => setPicked([])}>
                  Clear
                </Button>
              </Stack>
            </div>
            {EVENT_GROUPS.map((group) => {
              const entries = WEBHOOK_EVENTS.filter((entry) => entry.group === group)
              const count = entries.filter((entry) => picked.includes(entry.value)).length
              return (
                <fieldset key={group} className="nipa-webhook-group">
                  <legend>
                    <label className="nipa-webhook-group-label">
                      <Checkbox
                        aria-label={`All ${group} events`}
                        checked={count === entries.length}
                        indeterminate={count > 0 && count < entries.length}
                        onChange={() => toggleGroup(group, count < entries.length)}
                      />
                      {group}
                      <span className="nipa-webhook-group-count">
                        {count}/{entries.length}
                      </span>
                    </label>
                  </legend>
                  <div className="nipa-webhook-group-items">
                    {entries.map((entry) => (
                      <label key={entry.value} className="nipa-webhook-event" title={entry.value}>
                        <Checkbox value={entry.value} checked={picked.includes(entry.value)} onChange={() => toggleEvent(entry.value)} />
                        {entry.short}
                      </label>
                    ))}
                  </div>
                </fieldset>
              )
            })}
          </div>
        )}

        {pushSelected && (
          <FormControl>
            <FormControl.Label>Only pushes under path</FormControl.Label>
            <TextInput
              block
              leadingVisual={() => <span style={{ color: 'var(--fgColor-muted)' }}>/</span>}
              placeholder="e.g. assets"
              value={pathPrefix}
              onChange={(event) => setPathPrefix(event.target.value)}
            />
            <FormControl.Caption>Push events fire only when a file under this folder changed. Leave empty for every push.</FormControl.Caption>
          </FormControl>
        )}
      </section>

      <section className="nipa-form-section">
        <h3>Options</h3>
        <FormControl>
          <Checkbox checked={verifyTLS} onChange={() => setVerifyTLS((value) => !value)} />
          <FormControl.Label>Verify SSL certificate</FormControl.Label>
          {verifyTLS ? (
            <FormControl.Caption>Recommended. Turn off only for receivers with a self-signed certificate.</FormControl.Caption>
          ) : (
            <FormControl.Caption>
              <span style={{ color: 'var(--fgColor-attention)' }}>Certificates are not checked; payloads could be intercepted.</span>
            </FormControl.Caption>
          )}
        </FormControl>
        <FormControl>
          <Checkbox checked={isActive} onChange={() => setIsActive((value) => !value)} />
          <FormControl.Label>Active</FormControl.Label>
          <FormControl.Caption>Deliver events as soon as they happen. Disabled webhooks keep their settings.</FormControl.Caption>
        </FormControl>
      </section>
    </FormDialog>
  )
}

function WebhookDeliveries({
  org,
  project,
  webhookId,
  onClose,
}: {
  org: string
  project: string
  webhookId: string
  onClose: () => void
}) {
  const { data: deliveries, error, loading, reload } = useAsync(
    () => listWebhookDeliveries(org, project, webhookId),
    [org, project, webhookId],
  )
  const { run, error: actionError, clearError } = useAction(reload)
  const [redelivering, setRedelivering] = useState<string | null>(null)

  async function redeliver(delivery: WebhookDeliveryResponse) {
    setRedelivering(delivery.id)
    await run(() => redeliverWebhookDelivery(org, project, webhookId, delivery.id))
    setRedelivering(null)
  }

  const list = deliveries ?? []

  return (
    <>
      <div className="nipa-webhook-deliveries-head">
        <span>Recent deliveries</span>
        <Stack direction="horizontal" gap="condensed">
          <Button size="small" variant="invisible" leadingVisual={SyncIcon} onClick={reload}>
            Refresh
          </Button>
          <Button size="small" variant="invisible" onClick={onClose}>
            Hide
          </Button>
        </Stack>
      </div>
      <ErrorBanner error={actionError ?? error} onDismiss={actionError ? clearError : undefined} />
      {loading && list.length === 0 && <div className="nipa-webhook-delivery-empty">Loading…</div>}
      {!loading && list.length === 0 && <div className="nipa-webhook-delivery-empty">No deliveries yet.</div>}
      <ul className="nipa-webhook-delivery-list" aria-label="Webhook deliveries">
        {list.map((delivery) => (
          <li key={delivery.id} className="nipa-webhook-delivery">
            <StateBadge status={delivery.state} />
            <div className="nipa-srow-main">
              <div className="nipa-webhook-delivery-line">
                <Mono>{delivery.event_type}</Mono>
                <span>·</span>
                <span>{delivery.response_status ? `HTTP ${delivery.response_status}` : 'No response'}</span>
                {delivery.attempt > 1 && (
                  <>
                    <span>·</span>
                    <span>attempt {delivery.attempt}</span>
                  </>
                )}
                <span>·</span>
                <Timestamp value={delivery.created_at} />
              </div>
              {delivery.last_error && (
                <div className="nipa-webhook-delivery-error" title={delivery.last_error}>
                  {delivery.last_error}
                </div>
              )}
            </div>
            <Button size="small" disabled={redelivering === delivery.id} onClick={() => void redeliver(delivery)}>
              Redeliver
            </Button>
          </li>
        ))}
      </ul>
    </>
  )
}
