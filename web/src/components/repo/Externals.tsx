import { Banner, Link as PrimerLink, Text } from '@primer/react'
import { ArrowRightIcon, FileSubmoduleIcon } from '@primer/octicons-react'
import { Link } from 'react-router-dom'
import type { CommitResponse, ExternalChangeResponse, ExternalResponse } from '../../api/models'
import { Mono } from '../ui'
import { commitTitle, shortSha } from './format'
import { commitUrl, treeUrl } from './repoPaths'

// Externals (docs/EXTERNALS.md 4.9.2): folders provided by another project,
// declared in the root .nipaexternals. The server resolves a target only when
// it is a project of this server the viewer can read; otherwise the UI shows
// the URL as written.

function splitProject(project: string): [string, string] {
  const at = project.indexOf('/')
  return [project.slice(0, at), project.slice(at + 1)]
}

function joinPath(...parts: (string | undefined)[]): string {
  return parts.filter(Boolean).join('/')
}

// externalTreeUrl links an external (and, inside it, sub_path) to the target
// project's tree at the pinned revision; null when the target is not
// browsable here.
export function externalTreeUrl(external: ExternalResponse): string | null {
  if (!external.project || external.pin_not_found) return null
  const [org, project] = splitProject(external.project)
  return treeUrl(org, project, external.rev ?? '', joinPath(external.target_path, external.sub_path))
}

// externalPinLabel says what an external follows.
export function externalPinLabel(external: ExternalResponse): string {
  if (external.commit) {
    return external.tag ? `${shortSha(external.commit, 10)} (tag ${external.tag})` : shortSha(external.commit, 10)
  }
  if (external.float) return `branch ${external.branch ?? ''} (floating)`
  if (external.tag) return `tag ${external.tag}`
  return 'default branch'
}

// pinLabel renders one side of an ExternalChangeResponse.
export function pinLabel(pin: string): string {
  if (pin.startsWith('tag=')) return `tag ${pin.slice(4)}`
  if (pin.startsWith('branch=')) return `branch ${pin.slice(7)}`
  if (pin === 'head') return 'default branch'
  return shortSha(pin, 10)
}

export function ExternalIcon() {
  return <FileSubmoduleIcon size={16} aria-label="External" />
}

// ExternalTarget shows where an external points: a link into the target
// project when browsable, else the URL as text.
export function ExternalTarget({ external }: { external: ExternalResponse }) {
  const url = externalTreeUrl(external)
  const pin = externalPinLabel(external)
  return (
    <span className="nipa-external-target">
      {url ? (
        <PrimerLink as={Link} to={url}>
          {external.project}
        </PrimerLink>
      ) : (
        <Mono>{external.url}</Mono>
      )}{' '}
      @ <Mono>{pin}</Mono>
      {external.pin_not_found && <span style={{ color: 'var(--fgColor-danger)' }}> (commit not found in {external.project})</span>}
      {external.optional && <span style={{ color: 'var(--fgColor-muted)' }}> · optional</span>}
    </span>
  )
}

// ExternalBanner explains a path at or below an external in the parent: its
// files live in another project.
export function ExternalBanner({ external }: { external: ExternalResponse }) {
  const url = externalTreeUrl(external)
  return (
    <Banner
      variant="info"
      title={`${external.path} is an external`}
      description={
        <Text as="span">
          Its files come from another project and are not stored in this one:{' '}
          <ExternalTarget external={external} />.
          {url ? (
            <>
              {' '}
              <PrimerLink as={Link} to={url}>
                {external.sub_path ? `Open ${external.sub_path} there` : 'Browse it there'}
              </PrimerLink>
              .
            </>
          ) : (
            ' Clone the parent with nipa to check it out.'
          )}
        </Text>
      }
    />
  )
}

function CommitLine({ org, project, commit }: { org: string; project: string; commit: CommitResponse }) {
  return (
    <li style={{ display: 'flex', gap: 8, minWidth: 0 }}>
      <PrimerLink as={Link} to={commitUrl(org, project, commit.id)} className="nipa-mono-link">
        {shortSha(commit.id, 10)}
      </PrimerLink>
      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{commitTitle(commit.message)}</span>
    </li>
  )
}

function PinChange({ change }: { change: ExternalChangeResponse }) {
  const [org, project] = change.project ? splitProject(change.project) : ['', '']
  // A pin links only through the commit id the server resolved in the
  // target project (hex pins resolved; no old link when re-pointed).
  const side = (pin: string, commit?: string) => {
    if (!change.project || !commit) return <Mono>{pinLabel(pin)}</Mono>
    return (
      <PrimerLink as={Link} to={commitUrl(org, project, commit)} className="nipa-mono-link">
        {pinLabel(pin)}
      </PrimerLink>
    )
  }
  const oldSide = side(change.old, change.old_commit)
  const newSide = side(change.new, change.new_commit)
  let what
  if (!change.old) what = <>added at {newSide}</>
  else if (!change.new) what = <>removed (was {oldSide})</>
  else
    what = (
      <>
        {oldSide} <ArrowRightIcon size={12} aria-label="to" /> {newSide}
      </>
    )
  const commits = change.commits ?? []
  return (
    <div style={{ padding: '8px 16px', borderTop: '1px solid var(--borderColor-muted)' }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
        <ExternalIcon />
        <strong>{change.path}</strong>
        <span>{what}</span>
        <span style={{ color: 'var(--fgColor-muted)' }}>
          {change.project ?? <Mono>{change.url}</Mono>}
          {commits.length > 0 &&
            ` · ${commits.length}${change.commits_truncated ? '+' : ''} ${commits.length === 1 && !change.commits_truncated ? 'commit' : 'commits'}`}
        </span>
      </div>
      {commits.length > 0 && (
        <ul style={{ listStyle: 'none', margin: '6px 0 0 24px', padding: 0, fontSize: 12, display: 'grid', gap: 2 }}>
          {commits.map((commit) => (
            <CommitLine key={commit.id} org={org} project={project} commit={commit} />
          ))}
          {change.commits_truncated && <li style={{ color: 'var(--fgColor-muted)' }}>and more…</li>}
        </ul>
      )}
    </div>
  )
}

// ExternalsChanges lists the pin changes of a diff's .nipaexternals.
export function ExternalsChanges({ changes }: { changes?: ExternalChangeResponse[] }) {
  if (!changes || changes.length === 0) return null
  return (
    <div className="nipa-list-box" aria-label="Externals">
      <div className="nipa-list-header">
        <strong>Externals</strong>
        <span style={{ color: 'var(--fgColor-muted)', marginLeft: 8 }}>
          {changes.length === 1 ? '1 external changed' : `${changes.length} externals changed`}
        </span>
      </div>
      {changes.map((change) => (
        <PinChange key={change.path} change={change} />
      ))}
    </div>
  )
}
