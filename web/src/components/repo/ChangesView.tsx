import { useMemo, useState } from 'react'
import { SegmentedControl, Text, TextInput } from '@primer/react'
import {
  ChevronDownIcon,
  ChevronRightIcon,
  FileDirectoryFillIcon,
  FileDirectoryIcon,
  FileDirectoryOpenFillIcon,
  ListUnorderedIcon,
  SearchIcon,
} from '@primer/octicons-react'
import type { DiffFileResponse, ThreadResponse } from '../../api/models'
import { EmptyState } from '../ui'
import { DiffAnchor, DiffFile, FileStatusIcon, countPrefix } from './DiffView'
import { fileTreeRows } from './fileTree'

type ViewMode = 'split' | 'unified'
type FileListMode = 'tree' | 'list'

// The file list layout is remembered across pages; the tree is the default.
export const FILE_LIST_MODE_KEY = 'nipa.changesFileList'
const noCollapsed: ReadonlySet<string> = new Set()
// Tree indentation: base padding, one step per level, and the chevron's width
// plus gap so a file's status icon lines up under its folder's name.
const PAD = 10
const INDENT = 12
const CHEVRON = 20

function readFileListMode(): FileListMode {
  try {
    return localStorage.getItem(FILE_LIST_MODE_KEY) === 'list' ? 'list' : 'tree'
  } catch {
    return 'tree'
  }
}

function writeFileListMode(mode: FileListMode) {
  try {
    localStorage.setItem(FILE_LIST_MODE_KEY, mode)
  } catch {
    // Storage may be unavailable (private mode); the choice then lasts the page.
  }
}

const ellipsis = {
  flex: 1,
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  fontSize: 12,
} as const

function FileLink({
  file,
  label,
  depth,
  tree = false,
  viewed,
}: {
  file: DiffFileResponse
  label: string
  depth: number
  tree?: boolean
  viewed: boolean
}) {
  return (
    <a
      href={`#file-${file.path}`}
      title={file.path}
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: 8,
        padding: '4px 10px',
        paddingLeft: tree ? PAD + depth * INDENT + CHEVRON : PAD,
        color: 'inherit',
        textDecoration: 'none',
        borderBottom: '1px solid var(--borderColor-muted)',
        opacity: viewed ? 0.6 : 1,
      }}
    >
      <FileStatusIcon status={file.status} />
      <span style={ellipsis}>{label}</span>
      {!file.binary && (
        <>
          <span style={{ color: 'var(--fgColor-success)', fontSize: 11 }}>
            {countPrefix(file.counts_approximate)}+{file.additions}
          </span>
          <span style={{ color: 'var(--fgColor-danger)', fontSize: 11 }}>
            {countPrefix(file.counts_approximate)}-{file.deletions}
          </span>
        </>
      )}
    </a>
  )
}

function FolderRow({
  label,
  path,
  depth,
  count,
  open,
  onToggle,
}: {
  label: string
  path: string
  depth: number
  count: number
  open: boolean
  // Without onToggle (while a filter shows every match) the folder stays open.
  onToggle?: () => void
}) {
  const Chevron = open ? ChevronDownIcon : ChevronRightIcon
  const Icon = open ? FileDirectoryOpenFillIcon : FileDirectoryFillIcon
  return (
    <button
      type="button"
      title={path}
      aria-expanded={open}
      aria-label={`${open ? 'Collapse' : 'Expand'} folder ${path}`}
      onClick={onToggle}
      disabled={!onToggle}
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: 6,
        width: '100%',
        padding: '4px 10px',
        paddingLeft: PAD + depth * INDENT,
        border: 'none',
        borderBottom: '1px solid var(--borderColor-muted)',
        background: 'transparent',
        color: 'inherit',
        cursor: onToggle ? 'pointer' : 'default',
        textAlign: 'left',
        font: 'inherit',
      }}
    >
      <span style={{ display: 'inline-flex', color: 'var(--fgColor-muted)' }}>
        <Chevron size={14} />
      </span>
      <span style={{ display: 'inline-flex', color: 'var(--fgColor-muted)' }}>
        <Icon size={14} />
      </span>
      <span style={ellipsis}>{label}</span>
      <span style={{ color: 'var(--fgColor-muted)', fontSize: 11 }}>{count}</span>
    </button>
  )
}

function DiffStat({ additions, deletions, approximate }: { additions: number; deletions: number; approximate?: boolean }) {
  const total = additions + deletions
  return (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
      <span
        style={{
          display: 'inline-flex',
          width: 80,
          height: 8,
          borderRadius: 2,
          overflow: 'hidden',
          background: 'var(--bgColor-neutral-muted)',
        }}
      >
        {total > 0 && (
          <>
            <span style={{ width: `${(additions / total) * 100}%`, background: 'var(--fgColor-success)' }} />
            <span style={{ flex: 1, background: 'var(--fgColor-danger)' }} />
          </>
        )}
      </span>
      <Text style={{ color: 'var(--fgColor-muted)', fontSize: 12 }}>
        {countPrefix(approximate)}+{additions} {countPrefix(approximate)}−{deletions}
      </Text>
    </span>
  )
}

export function ChangesView({
  files,
  threads = [],
  canComment = false,
  draftAnchor,
  draftBusy,
  draftError,
  me,
  busy,
  onStartThread,
  onCancelDraft,
  onSubmitDraft,
  onReplyThread,
  onResolveThread,
  onEditComment,
  onDeleteComment,
  onDeleteThread,
  canAdmin,
}: {
  files: DiffFileResponse[]
  threads?: ThreadResponse[]
  canComment?: boolean
  draftAnchor?: DiffAnchor | null
  draftBusy?: boolean
  draftError?: string | null
  me?: string
  busy?: boolean
  onStartThread?: (anchor: DiffAnchor) => void
  onCancelDraft?: () => void
  onSubmitDraft?: (anchor: DiffAnchor, body: string) => void
  onReplyThread?: (threadId: string, body: string) => void
  onResolveThread?: (threadId: string, resolved: boolean) => void
  onEditComment?: (threadId: string, commentId: string, body: string) => void
  onDeleteComment?: (threadId: string, commentId: string) => void
  onDeleteThread?: (threadId: string) => void
  canAdmin?: boolean
}) {
  const [mode, setMode] = useState<ViewMode>('split')
  const [filter, setFilter] = useState('')
  const [viewed, setViewed] = useState<Set<string>>(new Set())
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set())
  const [folders, setFolders] = useState<Set<string>>(new Set())
  const [listMode, setListModeState] = useState<FileListMode>(readFileListMode)
  const setListMode = (next: FileListMode) => {
    setListModeState(next)
    writeFileListMode(next)
  }

  const query = filter.trim().toLowerCase()
  const visible = useMemo(
    () =>
      query
        ? files.filter(
            (file) =>
              file.path.toLowerCase().includes(query) || Boolean(file.old_path?.toLowerCase().includes(query)),
          )
        : files,
    [files, query],
  )
  // A filter shows every match, so it opens collapsed folders.
  const treeRows = useMemo(
    () => (listMode === 'tree' ? fileTreeRows(visible, query ? noCollapsed : folders) : []),
    [listMode, visible, query, folders],
  )

  const additions = files.reduce((sum, file) => sum + file.additions, 0)
  const deletions = files.reduce((sum, file) => sum + file.deletions, 0)
  const approximate = files.some((file) => file.counts_approximate)

  function toggleValue(set: Set<string>, path: string, value: boolean) {
    const next = new Set(set)
    if (value) {
      next.add(path)
    } else {
      next.delete(path)
    }
    return next
  }

  return (
    <div className="nipa-changes-layout">
      <aside className="nipa-changes-sidebar">
        <div style={{ border: '1px solid var(--borderColor-default)', borderRadius: 6, overflow: 'hidden' }}>
          <div
            style={{
              padding: '6px 10px',
              background: 'var(--bgColor-muted)',
              borderBottom: '1px solid var(--borderColor-muted)',
              fontSize: 12,
              fontWeight: 600,
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 8,
            }}
          >
            <span>Files</span>
            <SegmentedControl
              aria-label="Show files as"
              size="small"
              onChange={(index) => setListMode(index === 0 ? 'tree' : 'list')}
            >
              <SegmentedControl.IconButton icon={FileDirectoryIcon} aria-label="View as tree" selected={listMode === 'tree'} />
              <SegmentedControl.IconButton icon={ListUnorderedIcon} aria-label="View as list" selected={listMode === 'list'} />
            </SegmentedControl>
          </div>
          <div style={{ maxHeight: '70vh', overflowY: 'auto' }}>
            {visible.length === 0 && (
              <Text as="p" style={{ padding: 10, margin: 0, fontSize: 12, color: 'var(--fgColor-muted)' }}>
                No matching files.
              </Text>
            )}
            {listMode === 'list'
              ? visible.map((file) => (
                  <FileLink key={file.path} file={file} label={file.path} depth={0} viewed={viewed.has(file.path)} />
                ))
              : treeRows.map((row) =>
                  row.type === 'folder' ? (
                    <FolderRow
                      key={`d:${row.path}`}
                      label={row.label}
                      path={row.path}
                      depth={row.depth}
                      count={row.count}
                      open={row.open}
                      onToggle={
                        query
                          ? undefined
                          : () => setFolders((current) => toggleValue(current, row.path, !current.has(row.path)))
                      }
                    />
                  ) : (
                    <FileLink
                      key={row.file.path}
                      file={row.file}
                      label={row.name}
                      depth={row.depth}
                      tree
                      viewed={viewed.has(row.file.path)}
                    />
                  ),
                )}
          </div>
        </div>
      </aside>

      <div className="nipa-changes-main">
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: 12,
            flexWrap: 'wrap',
            paddingBottom: 8,
            borderBottom: '1px solid var(--borderColor-muted)',
          }}
        >
          <Text style={{ fontWeight: 600 }}>
            {visible.length} file{visible.length === 1 ? '' : 's'} changed
          </Text>
          <DiffStat additions={additions} deletions={deletions} approximate={approximate} />
          <div style={{ width: 220 }}>
            <TextInput
              block
              leadingVisual={SearchIcon}
              placeholder="Filter files…"
              aria-label="Filter files"
              value={filter}
              onChange={(event) => setFilter(event.target.value)}
            />
          </div>
          <div style={{ marginLeft: 'auto' }}>
            <SegmentedControl aria-label="Diff view" size="small" onChange={(index) => setMode(index === 0 ? 'unified' : 'split')}>
              <SegmentedControl.Button selected={mode === 'unified'}>Unified</SegmentedControl.Button>
              <SegmentedControl.Button selected={mode === 'split'}>Split</SegmentedControl.Button>
            </SegmentedControl>
          </div>
        </div>

        {visible.length === 0 ? (
          <EmptyState>{query ? 'No files match the filter.' : 'No file changes.'}</EmptyState>
        ) : (
          visible.map((file) => (
            <DiffFile
              key={file.path}
              file={file}
              threads={threads}
              mode={mode}
              canComment={canComment}
              viewed={viewed.has(file.path)}
              collapsed={collapsed.has(file.path)}
              onToggleViewed={(next) => setViewed((current) => toggleValue(current, file.path, next))}
              onToggleCollapsed={() =>
                setCollapsed((current) => toggleValue(current, file.path, !current.has(file.path)))
              }
              draftAnchor={draftAnchor}
              draftBusy={draftBusy}
              draftError={draftError}
              me={me}
              busy={busy}
              onStartThread={onStartThread}
              onCancelDraft={onCancelDraft}
              onSubmitDraft={onSubmitDraft}
              onReplyThread={onReplyThread}
              onResolveThread={onResolveThread}
              onEditComment={onEditComment}
              onDeleteComment={onDeleteComment}
              onDeleteThread={onDeleteThread}
              canAdmin={canAdmin}
            />
          ))
        )}
      </div>
    </div>
  )
}
