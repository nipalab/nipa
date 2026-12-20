import { afterEach, describe, expect, it } from 'vitest'
import type { ExternalChangeResponse, ExternalResponse, TreeEntryResponse } from '../../api/models'
import { render } from '../../test/render'
import {
  ExternalBanner,
  ExternalsChanges,
  externalPinLabel,
  externalTreeUrl,
  pinLabel,
} from './Externals'
import { RepoTree } from './RepoTree'

const ENGINE: ExternalResponse = {
  path: 'vendor/engine',
  url: '../engine',
  commit: '4fz1k9q2ab12',
  root: 'src',
  project: 'acme/engine',
  rev: '4fz1k9q2ab12',
  target_path: 'src',
}

const OFF_SERVER: ExternalResponse = {
  path: 'art',
  url: 'https://assets.example/acme/art',
  branch: 'main',
  float: true,
  optional: true,
}

let cleanup: (() => Promise<void>)[] = []
afterEach(async () => {
  for (const fn of cleanup) await fn()
  cleanup = []
})

async function mount(node: Parameters<typeof render>[0]) {
  const view = await render(node)
  cleanup.push(view.unmount)
  return view.container
}

describe('external helpers', () => {
  it('links a browsable target at its pin and folder', () => {
    expect(externalTreeUrl(ENGINE)).toBe('/acme/engine/tree/4fz1k9q2ab12/src')
    expect(externalTreeUrl({ ...ENGINE, sub_path: 'math/vec' })).toBe('/acme/engine/tree/4fz1k9q2ab12/src/math/vec')
    expect(externalTreeUrl({ ...ENGINE, rev: undefined, target_path: undefined })).toBe('/acme/engine/tree')
    expect(externalTreeUrl(OFF_SERVER)).toBeNull()
    expect(externalTreeUrl({ ...ENGINE, rev: undefined, pin_not_found: true })).toBeNull()
  })

  it('names what an external follows', () => {
    expect(externalPinLabel(ENGINE)).toBe('4fz1k9q2ab')
    expect(externalPinLabel({ ...ENGINE, tag: 'v2' })).toBe('4fz1k9q2ab (tag v2)')
    expect(externalPinLabel(OFF_SERVER)).toBe('branch main (floating)')
    expect(externalPinLabel({ path: 'x', url: '../x', tag: 'v1' })).toBe('tag v1')
    expect(externalPinLabel({ path: 'x', url: '../x' })).toBe('default branch')
    expect(pinLabel('tag=v1')).toBe('tag v1')
    expect(pinLabel('branch=main')).toBe('branch main')
    expect(pinLabel('head')).toBe('default branch')
    expect(pinLabel('9kk20xq1zzzz')).toBe('9kk20xq1zz')
  })
})

describe('RepoTree externals', () => {
  it('renders externals with their target and pin', async () => {
    const entries: TreeEntryResponse[] = [
      { name: 'engine', path: 'vendor/engine', type: 'external', kind: 'external', external: ENGINE },
      { name: 'art', path: 'vendor/art', type: 'external', kind: 'external', external: OFF_SERVER },
      { name: 'legacy', path: 'vendor/legacy', type: 'tree', kind: 'external', external: { ...OFF_SERVER, path: 'vendor/legacy' } },
      { name: 'keep.txt', path: 'vendor/keep.txt', type: 'file' },
    ]
    const container = await mount(<RepoTree org="acme" project="game" rev="main" path="vendor" entries={entries} />)
    const engine = container.querySelector('[data-external="vendor/engine"]')!
    expect(engine.querySelector('a')?.getAttribute('href')).toBe('/acme/engine/tree/4fz1k9q2ab12/src')
    expect(engine.textContent).toContain('acme/engine')
    expect(engine.textContent).toContain('4fz1k9q2ab')
    const art = container.querySelector('[data-external="vendor/art"]')!
    expect(art.querySelector('a')).toBeNull()
    expect(art.textContent).toContain('https://assets.example/acme/art')
    expect(art.textContent).toContain('optional')
    const legacy = container.querySelector('[data-external="vendor/legacy"]')!
    expect(legacy.querySelector('a[aria-label="Tracked files at legacy"]')?.getAttribute('href')).toBe('/acme/game/tree/main/vendor/legacy')
    expect(container.textContent).toContain('keep.txt')
  })
})

describe('ExternalTarget', () => {
  it('shows an unknown pin as text with a note', async () => {
    const container = await mount(<RepoTree org="acme" project="game" rev="main" entries={[
      { name: 'engine', path: 'engine', type: 'external', kind: 'external', external: { ...ENGINE, path: 'engine', rev: undefined, pin_not_found: true } },
    ]} />)
    expect(container.querySelector('a')).toBeNull()
    expect(container.textContent).toContain('commit not found in acme/engine')
  })
})

describe('ExternalBanner', () => {
  it('points into the target project', async () => {
    const container = await mount(<ExternalBanner external={{ ...ENGINE, sub_path: 'math' }} />)
    expect(container.textContent).toContain('vendor/engine is an external')
    const open = Array.from(container.querySelectorAll('a')).find((a) => a.textContent === 'Open math there')
    expect(open?.getAttribute('href')).toBe('/acme/engine/tree/4fz1k9q2ab12/src/math')
  })

  it('shows the URL when the target is not browsable here', async () => {
    const container = await mount(<ExternalBanner external={OFF_SERVER} />)
    expect(container.textContent).toContain('https://assets.example/acme/art')
    expect(container.textContent).toContain('Clone the parent with nipa')
    const browse = Array.from(container.querySelectorAll('a')).find((a) => a.textContent === 'Browse it there')
    expect(browse).toBeUndefined()
    const own = await mount(<ExternalBanner external={ENGINE} />)
    expect(Array.from(own.querySelectorAll('a')).some((a) => a.textContent === 'Browse it there')).toBe(true)
  })
})

describe('ExternalsChanges', () => {
  it('renders nothing without changes', async () => {
    expect((await mount(<ExternalsChanges changes={undefined} />)).textContent).toBe('')
    expect((await mount(<ExternalsChanges changes={[]} />)).textContent).toBe('')
  })

  it('lists pin bumps with their commits', async () => {
    const changes: ExternalChangeResponse[] = [
      { path: 'art', url: 'https://assets.example/acme/art', old: 'branch=main', new: '' },
      { path: 'new', url: '../engine', old: '', new: 'tag=v1', project: 'acme/engine' },
      {
        path: 'vendor/engine',
        url: '../engine',
        old: 'c1aaaaaaaaaa',
        new: 'c3aaaaaaaaaa',
        old_commit: 'c1aaaaaaaaaa',
        new_commit: 'c3aaaaaaaaaa',
        project: 'acme/engine',
        commits: [
          { id: 'c3aaaaaaaaaa', message: 'Faster solver\n\nbody', created_at: '2026-12-01T00:00:00Z' },
          { id: 'c2aaaaaaaaaa', message: 'Fix', created_at: '2026-11-30T00:00:00Z' },
        ],
        commits_truncated: true,
      },
      { path: 'vendor/hidden', url: '../secret', old: 'd1', new: 'd2' },
      {
        path: 'vendor/one',
        url: '../engine',
        old: 'e1',
        new: 'e2',
        project: 'acme/engine',
        commits: [{ id: 'e2', message: 'Only', created_at: '2026-12-01T00:00:00Z' }],
      },
    ]
    const container = await mount(<ExternalsChanges changes={changes} />)
    const text = container.textContent ?? ''
    expect(text).toContain('5 externals changed')
    expect(text).toContain('removed (was branch main)')
    expect(text).toContain('added at tag v1')
    expect(text).toContain('2+ commits')
    expect(text).toContain('1 commit')
    expect(text).toContain('Faster solver')
    expect(text).not.toContain('body')
    expect(text).toContain('and more')
    const links = Array.from(container.querySelectorAll('a')).map((a) => a.getAttribute('href'))
    expect(links).toContain('/acme/engine/commits/c1aaaaaaaaaa')
    expect(links).toContain('/acme/engine/commits/c3aaaaaaaaaa')
    expect(links).toContain('/acme/engine/commits/c2aaaaaaaaaa')
    expect(links.some((href) => href?.includes('secret'))).toBe(false)
    expect(text).toContain('../secret')
    expect(text).toContain('d1')
  })

  it('links pins only through the resolved commit ids', async () => {
    const hex = 'ab'.repeat(32)
    const changes: ExternalChangeResponse[] = [
      // Re-pointed: the old pin belongs to the old project and is not linked.
      { path: 'moved', url: '../other', old: 'o1oooooooooo', new: hex, project: 'acme/other', new_commit: 'n1nnnnnnnnnn' },
    ]
    const container = await mount(<ExternalsChanges changes={changes} />)
    const links = Array.from(container.querySelectorAll('a')).map((a) => a.getAttribute('href'))
    expect(links).toEqual(['/acme/other/commits/n1nnnnnnnnnn'])
    expect(container.textContent).toContain('o1oooooooo')
    expect(container.textContent).toContain(hex.slice(0, 10))
  })

  it('counts a single change', async () => {
    const container = await mount(<ExternalsChanges changes={[{ path: 'a', url: '../a', old: 'x1', new: 'x2' }]} />)
    expect(container.textContent).toContain('1 external changed')
  })
})
