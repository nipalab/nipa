import { useEffect, useState } from 'react'
import { Banner, Button, FormControl, Radio, RadioGroup, Textarea, TextInput } from '@primer/react'
import { useNavigate } from 'react-router-dom'
import { listProjects, updateProject, updateProjectLockScope } from '../../api/endpoints'
import type { LockScope, ProjectResponse } from '../../api/models'
import { errorMessage, useAsync } from '../../hooks'
import { useOrgRole } from '../../orgHooks'
import { DeleteProjectDialog } from '../DeleteProjectDialog'
import { SettingsCard, SettingsRow } from '../SettingsCard'
import { ErrorBanner, Loading, Mono } from '../ui'

export function ProjectGeneralSettings({ org, project }: { org: string; project: string }) {
  const navigate = useNavigate()
  const { canManage } = useOrgRole(org)
  const { data: projects, error, loading, reload } = useAsync(() => listProjects(org), [org])
  const current = projects?.find((entry) => entry.slug === project) ?? null
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [lockScope, setLockScope] = useState<LockScope>('global')
  const [scopeSaving, setScopeSaving] = useState(false)
  const [scopeError, setScopeError] = useState<string | null>(null)
  const [scopeNotice, setScopeNotice] = useState<string | null>(null)
  const [deleting, setDeleting] = useState<ProjectResponse | null>(null)

  useEffect(() => {
    if (current) {
      setName(current.name)
      setDescription(current.description ?? '')
    }
  }, [current?.id, current?.name, current?.description])

  const currentScope: LockScope = current?.lock_scope === 'branch' ? 'branch' : 'global'
  useEffect(() => {
    setLockScope(currentScope)
  }, [current?.id, currentScope])

  async function saveScope(event: React.FormEvent) {
    event.preventDefault()
    if (!current || lockScope === currentScope || scopeSaving) return
    setScopeSaving(true)
    setScopeError(null)
    setScopeNotice(null)
    try {
      await updateProjectLockScope(org, project, lockScope)
      setScopeNotice('Lock scope updated.')
      reload()
    } catch (err) {
      setScopeError(errorMessage(err))
    } finally {
      setScopeSaving(false)
    }
  }

  const dirty = current !== null && (name.trim() !== current.name || description !== (current.description ?? ''))

  async function save(event: React.FormEvent) {
    event.preventDefault()
    if (!current || !dirty || name.trim() === '' || saving) return
    setSaving(true)
    setSaveError(null)
    setNotice(null)
    try {
      await updateProject(org, project, name.trim(), description)
      setNotice('Repository updated.')
      reload()
    } catch (err) {
      setSaveError(errorMessage(err))
    } finally {
      setSaving(false)
    }
  }

  if (loading) return <Loading variant="skeleton" />
  if (!current) return <ErrorBanner error={error ?? 'Repository not found.'} />

  return (
    <>
      <form onSubmit={save}>
        <SettingsCard
          title="General"
          description="The display name and description shown in repository lists."
          footer={
            <Button type="submit" variant="primary" loading={saving} disabled={!dirty || name.trim() === ''}>
              Save changes
            </Button>
          }
        >
          <div style={{ display: 'flex', flexDirection: 'column' }}>
            <ErrorBanner error={saveError} title="Could not save" onDismiss={() => setSaveError(null)} />
            {notice && <Banner variant="success" title={notice} onDismiss={() => setNotice(null)} />}
          </div>
          <SettingsRow label="Name">
            <FormControl required>
              <FormControl.Label visuallyHidden>Name</FormControl.Label>
              <TextInput block value={name} onChange={(event) => setName(event.target.value)} />
            </FormControl>
          </SettingsRow>
          <SettingsRow label="Slug" subtext="The URL name cannot be changed.">
            <Mono>{current.slug}</Mono>
          </SettingsRow>
          <SettingsRow label="Description">
            <FormControl>
              <FormControl.Label visuallyHidden>Description</FormControl.Label>
              <Textarea block rows={3} value={description} onChange={(event) => setDescription(event.target.value)} />
            </FormControl>
          </SettingsRow>
        </SettingsCard>
      </form>

      <form onSubmit={saveScope}>
        <SettingsCard
          title="Lock scope"
          description="How file locks apply across branches."
          footer={
            <Button type="submit" variant="primary" loading={scopeSaving} disabled={lockScope === currentScope}>
              Save lock scope
            </Button>
          }
        >
          <div style={{ display: 'flex', flexDirection: 'column' }}>
            <ErrorBanner error={scopeError} title="Could not change lock scope" onDismiss={() => setScopeError(null)} />
            {scopeNotice && <Banner variant="success" title={scopeNotice} onDismiss={() => setScopeNotice(null)} />}
          </div>
          <SettingsRow label="Scope">
            <RadioGroup name="lock-scope" onChange={(value) => setLockScope(value === 'branch' ? 'branch' : 'global')}>
              <RadioGroup.Label visuallyHidden>Lock scope</RadioGroup.Label>
              <FormControl>
                <Radio value="global" checked={lockScope === 'global'} onChange={() => setLockScope('global')} />
                <FormControl.Label>Global (recommended)</FormControl.Label>
                <FormControl.Caption>A lock applies on every branch; it&apos;s released when the change lands on the default branch.</FormControl.Caption>
              </FormControl>
              <FormControl>
                <Radio value="branch" checked={lockScope === 'branch'} onChange={() => setLockScope('branch')} />
                <FormControl.Label>Per branch</FormControl.Label>
                <FormControl.Caption>Locks on the default branch guard it; locks on other branches only guard that branch.</FormControl.Caption>
              </FormControl>
            </RadioGroup>
          </SettingsRow>
        </SettingsCard>
      </form>

      {canManage && (
        <SettingsCard title="Danger zone">
          <SettingsRow
            label="Delete this repository"
            subtext="The repository becomes inaccessible. It can be restored from the organization settings until it is purged."
          >
            <Button variant="danger" onClick={() => setDeleting(current)}>
              Delete repository
            </Button>
          </SettingsRow>
        </SettingsCard>
      )}

      <DeleteProjectDialog
        org={org}
        project={deleting}
        onClose={() => setDeleting(null)}
        onDeleted={() => navigate(`/${org}`)}
      />
    </>
  )
}
