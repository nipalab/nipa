import { useState } from 'react'
import { Button, Checkbox, FormControl, Label, SegmentedControl, Stack, Text, TextInput } from '@primer/react'
import { KeyIcon, PlusIcon } from '@primer/octicons-react'
import {
  createOrgServiceToken,
  createServiceToken,
  listOrgServiceTokens,
  listServiceTokens,
  revokeOrgServiceToken,
  revokeServiceToken,
} from '../../api/endpoints'
import type { CreateServiceTokenInput, ServiceTokenResponse } from '../../api/models'
import { useAction, useAsync } from '../../hooks'
import { useConfirmAction } from '../confirm'
import { FormDialog } from '../FormDialog'
import { SecretReveal } from '../SecretReveal'
import { SettingsCard } from '../SettingsCard'
import { Timestamp } from '../Timestamp'
import { ErrorBanner } from '../ui'

export const SERVICE_TOKEN_SCOPES: { value: string; title: string; label: string }[] = [
  { value: 'read', title: 'Read', label: 'Read commits, tags, branches and merge requests.' },
  {
    value: 'contents:read',
    title: 'Contents',
    label: 'Clone and update the project with the nipa CLI and read files (read-only), for example from CI.',
  },
  { value: 'checks:write', title: 'Status checks', label: 'Report merge request status checks, for example from CI.' },
  { value: 'webhooks:write', title: 'Webhooks', label: 'Create, update and delete the project webhooks.' },
]

const EXPIRATION_OPTIONS: { value: string; label: string; days?: number }[] = [
  { value: '7', label: '7 days', days: 7 },
  { value: '30', label: '30 days', days: 30 },
  { value: '60', label: '60 days', days: 60 },
  { value: '90', label: '90 days', days: 90 },
  { value: 'custom', label: 'Custom' },
  { value: 'never', label: 'Never' },
]

const DAY_MS = 24 * 60 * 60 * 1000
const EXPIRING_SOON_MS = 7 * DAY_MS

function localDate(date: Date): string {
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
}

// expiryDay turns an expiration choice into the local YYYY-MM-DD day the token
// stops working on, or '' when it never expires (or no custom day is picked).
export function expiryDay(choice: string, custom: string, now = new Date()): string {
  if (choice === 'never') return ''
  if (choice === 'custom') return custom
  const days = EXPIRATION_OPTIONS.find((option) => option.value === choice)?.days ?? 30
  const end = new Date(now.getFullYear(), now.getMonth(), now.getDate() + days)
  return localDate(end)
}

function formatDay(day: string): string {
  const [year, month, date] = day.split('-').map(Number)
  return new Date(year, month - 1, date).toLocaleDateString(undefined, {
    weekday: 'short',
    year: 'numeric',
    month: 'short',
    day: 'numeric',
  })
}

export function endOfLocalDay(date: string): string {
  const [year, month, day] = date.split('-').map(Number)
  return new Date(year, month - 1, day, 23, 59, 59).toISOString()
}

export type TokenState = 'active' | 'expiring' | 'expired' | 'revoked'

export function tokenState(token: ServiceTokenResponse, now = Date.now()): TokenState {
  if (token.revoked_at) return 'revoked'
  if (token.expires_at) {
    const left = new Date(token.expires_at).getTime() - now
    if (left <= 0) return 'expired'
    if (left <= EXPIRING_SOON_MS) return 'expiring'
  }
  return 'active'
}

export function scopeTitle(scope: string): string {
  return SERVICE_TOKEN_SCOPES.find((entry) => entry.value === scope)?.title ?? scope
}

const STATE_DOT: Record<TokenState, string> = {
  active: 'var(--fgColor-success)',
  expiring: 'var(--fgColor-attention)',
  expired: 'var(--fgColor-muted)',
  revoked: 'var(--fgColor-muted)',
}

// Without a project it manages the organization's own tokens.
export function ServiceTokenSettings({ org, project }: { org: string; project?: string }) {
  const confirm = useConfirmAction()
  const { data: tokens, error, loading, reload } = useAsync(
    () => (project ? listServiceTokens(org, project) : listOrgServiceTokens(org)),
    [org, project],
  )
  const { run, error: actionError, clearError } = useAction()
  const [creating, setCreating] = useState(false)
  const [showInactive, setShowInactive] = useState(false)
  const [revealed, setRevealed] = useState<{ name: string; token: string } | null>(null)

  async function handleRevoke(token: ServiceTokenResponse) {
    const ok = await confirm({
      title: 'Revoke service token?',
      content: `Integrations using ${token.name} stop working immediately. This cannot be undone.`,
      confirmLabel: 'Revoke',
    })
    if (!ok) return
    await run(async () => {
      await (project ? revokeServiceToken(org, project, token.id) : revokeOrgServiceToken(org, token.id))
      reload()
    })
  }

  const all = tokens ?? []
  const usable = all.filter((token) => {
    const state = tokenState(token)
    return state === 'active' || state === 'expiring'
  })
  const inactive = all.filter((token) => !usable.includes(token))

  return (
    <Stack direction="vertical" gap="normal">
      <SettingsCard
        title="Service tokens"
        description={
          project
            ? 'Project-scoped tokens for CI and integrations such as BugBase. A token acts as the admin who created it, limited to this project and its scopes.'
            : 'Tokens for CI and integrations that work on every project of this organization, including projects created later. A token acts as the owner who created it, limited to its scopes, and stops working when that person is no longer an owner.'
        }
        actions={
          <Button size="small" variant="primary" leadingVisual={PlusIcon} onClick={() => setCreating(true)}>
            New token
          </Button>
        }
      >
        {(actionError || error || revealed) && (
          <div className="nipa-srow-notices">
            <ErrorBanner error={actionError ?? error} onDismiss={actionError ? clearError : undefined} />
            {revealed && (
              <SecretReveal
                title={`Token ${revealed.name} created`}
                message="Make sure to copy your service token now. You won't be able to see it again."
                secret={revealed.token}
                copyLabel="Copy token"
                onDismiss={() => setRevealed(null)}
              />
            )}
          </div>
        )}

        {loading && all.length === 0 && <div className="nipa-srow-empty">Loading tokens…</div>}
        {!loading && usable.length === 0 && (
          <div className="nipa-srow-empty">
            <KeyIcon size={24} />
            <div style={{ fontWeight: 600, marginTop: 8 }}>No active service tokens</div>
            <div>Create one to let CI or an integration talk to {project ? 'this project' : 'every project of this organization'}.</div>
          </div>
        )}

        {usable.map((token) => (
          <div key={token.id} className="nipa-srow-item">
            <TokenRow token={token} onRevoke={() => void handleRevoke(token)} />
          </div>
        ))}

        {inactive.length > 0 && (
          <>
            <div className="nipa-srow-toggle">
              <Button size="small" variant="invisible" onClick={() => setShowInactive((value) => !value)}>
                {showInactive ? 'Hide' : 'Show'} revoked and expired ({inactive.length})
              </Button>
            </div>
            {showInactive &&
              inactive.map((token) => (
                <div key={token.id} className="nipa-srow-item" data-dim="true">
                  <TokenRow token={token} />
                </div>
              ))}
          </>
        )}
      </SettingsCard>

      {creating && (
        <CreateServiceTokenDialog
          target={project ? 'this project' : 'the projects of this organization (current and future)'}
          onClose={() => setCreating(false)}
          onCreate={async (input) => {
            const created = await (project ? createServiceToken(org, project, input) : createOrgServiceToken(org, input))
            if (created.token) {
              setRevealed({ name: created.name, token: created.token })
            }
            reload()
          }}
        />
      )}
    </Stack>
  )
}

function TokenRow({ token, onRevoke }: { token: ServiceTokenResponse; onRevoke?: () => void }) {
  const state = tokenState(token)

  return (
    <div className="nipa-srow-row">
      <span className="nipa-srow-icon" style={{ color: STATE_DOT[state] }} aria-hidden="true">
        <KeyIcon />
      </span>
      <div className="nipa-srow-main">
        <div className="nipa-srow-title">
          <span className="nipa-srow-name">{token.name}</span>
          {state === 'revoked' && <Label variant="secondary">Revoked</Label>}
          {state === 'expired' && <Label variant="secondary">Expired</Label>}
          {state === 'expiring' && <Label variant="attention">Expires soon</Label>}
          {token.scopes.map((scope) => (
            <Label key={scope} variant="accent" title={scope}>
              {scopeTitle(scope)}
            </Label>
          ))}
        </div>
        <span className="nipa-srow-sub">{token.hint}…</span>
        <div className="nipa-srow-meta">
          <span>
            {token.last_used_at ? (
              <>
                Last used <Timestamp value={token.last_used_at} />
              </>
            ) : (
              'Never used'
            )}
          </span>
          <span aria-hidden="true">·</span>
          <span>
            {token.revoked_at ? (
              <>
                Revoked <Timestamp value={token.revoked_at} />
              </>
            ) : token.expires_at ? (
              <>
                {state === 'expired' ? 'Expired' : 'Expires'} <Timestamp value={token.expires_at} />
              </>
            ) : (
              <span style={{ color: 'var(--fgColor-attention)' }}>No expiration</span>
            )}
          </span>
          <span aria-hidden="true">·</span>
          <span>
            Created <Timestamp value={token.created_at} />
          </span>
        </div>
      </div>
      {onRevoke && (
        <div className="nipa-srow-actions">
          <Button size="small" variant="danger" onClick={onRevoke} aria-label={`Revoke ${token.name}`}>
            Revoke
          </Button>
        </div>
      )}
    </div>
  )
}

function CreateServiceTokenDialog({
  target,
  onClose,
  onCreate,
}: {
  target: string
  onClose: () => void
  onCreate: (input: CreateServiceTokenInput) => Promise<void>
}) {
  const [name, setName] = useState('')
  const [scopes, setScopes] = useState<string[]>(['read'])
  const [expiration, setExpiration] = useState('30')
  const [custom, setCustom] = useState('')
  const day = expiryDay(expiration, custom)
  const today = localDate(new Date())
  const customInvalid = expiration === 'custom' && (custom === '' || custom < today)

  function toggleScope(value: string) {
    setScopes((current) => (current.includes(value) ? current.filter((entry) => entry !== value) : [...current, value]))
  }

  return (
    <FormDialog
      title="New service token"
      width="large"
      submitLabel="Generate token"
      submitDisabled={name.trim() === '' || scopes.length === 0 || customInvalid}
      onClose={onClose}
      onSubmit={() =>
        onCreate({
          name: name.trim(),
          scopes: SERVICE_TOKEN_SCOPES.map((entry) => entry.value).filter((value) => scopes.includes(value)),
          ...(day ? { expires_at: endOfLocalDay(day) } : {}),
        })
      }
    >
      <section className="nipa-form-section">
        <FormControl required>
          <FormControl.Label>Token name</FormControl.Label>
          <TextInput
            block
            autoFocus
            placeholder="e.g. BugBase integration"
            value={name}
            onChange={(event) => setName(event.target.value)}
          />
          <FormControl.Caption>A unique name that tells you what this token is used for.</FormControl.Caption>
        </FormControl>
      </section>

      <section className="nipa-form-section">
        <h3>Expiration</h3>
        <Stack direction="horizontal" gap="condensed" align="center" wrap="wrap">
          <SegmentedControl
            aria-label="Token expiration"
            size="small"
            onChange={(index) => setExpiration(EXPIRATION_OPTIONS[index].value)}
          >
            {EXPIRATION_OPTIONS.map((option) => (
              <SegmentedControl.Button key={option.value} selected={option.value === expiration}>
                {option.label}
              </SegmentedControl.Button>
            ))}
          </SegmentedControl>
          {expiration === 'custom' && (
            <TextInput
              type="date"
              size="small"
              aria-label="Expiration date"
              min={today}
              value={custom}
              onChange={(event) => setCustom(event.target.value)}
            />
          )}
        </Stack>
        <Text as="p" style={{ margin: 0, fontSize: 12, color: expiration === 'never' ? 'var(--fgColor-attention)' : 'var(--fgColor-muted)' }}>
          {expiration === 'never'
            ? 'The token never expires and stays valid until revoked; an expiration date is recommended.'
            : day
              ? `The token will expire on ${formatDay(day)}.`
              : 'Pick the last day the token works.'}
        </Text>
      </section>

      <section className="nipa-form-section">
        <div>
          <h3>Scopes</h3>
          <Text as="p" style={{ margin: '4px 0 0', fontSize: 12, color: 'var(--fgColor-muted)' }}>
            The token acts as you, limited to {target} and the scopes below.
          </Text>
        </div>
        <div className="nipa-choices nipa-choices-wide" role="group" aria-label="Scopes">
          {SERVICE_TOKEN_SCOPES.map((entry) => (
            <label key={entry.value} className="nipa-choice" data-selected={scopes.includes(entry.value)}>
              <Checkbox value={entry.value} checked={scopes.includes(entry.value)} onChange={() => toggleScope(entry.value)} />
              <span>
                <span className="nipa-choice-title">
                  {entry.title} <span className="nipa-choice-code">{entry.value}</span>
                </span>
                <span className="nipa-choice-desc">{entry.label}</span>
              </span>
            </label>
          ))}
        </div>
        {scopes.length === 0 && (
          <Text as="p" style={{ margin: 0, fontSize: 12, color: 'var(--fgColor-danger)' }}>
            Choose at least one scope.
          </Text>
        )}
      </section>
    </FormDialog>
  )
}
