import { Fragment, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { CSSProperties, ReactNode } from 'react'
import { Banner, Button, Checkbox, Stack, Text, Textarea } from '@primer/react'
import {
  ChevronDownIcon,
  ChevronRightIcon,
  FileAddedIcon,
  FileDiffIcon,
  FileMovedIcon,
  FileRemovedIcon,
  PlusIcon,
} from '@primer/octicons-react'
import type { DiffFileResponse, DiffHunkResponse, DiffLineResponse, ThreadResponse } from '../../api/models'
import { ErrorBanner, Mono } from '../ui'
import { ThreadCard } from './ThreadCard'
import { initialViewMode, lineNumberDigits, splitRows, unifiedRows } from './diffRows'
import type { DiffRow, LineRow, ViewMode } from './diffRows'
import { baseName } from './fileTree'
import type { CodeSegment } from './highlight'
import { useDiffHighlight } from './useDiffHighlight'

export interface DiffAnchor {
  filePath: string
  oldLine?: number
  newLine?: number
}

// countPrefix marks line counts the server estimated because the file was too
// large to diff.
export function countPrefix(approximate: boolean | undefined): string {
  return approximate ? '~' : ''
}

const APPROX_COUNTS_TITLE = 'Estimated: the file is too large to diff'

const noHunks: DiffHunkResponse[] = []

// GitHub-style status icon for a changed file.
export function FileStatusIcon({ status }: { status: string }) {
  const label = status || 'modified'
  switch (status) {
    case 'added':
      return (
        <span title="added" style={{ color: 'var(--fgColor-success)', display: 'inline-flex' }}>
          <FileAddedIcon />
        </span>
      )
    case 'deleted':
      return (
        <span title="deleted" style={{ color: 'var(--fgColor-danger)', display: 'inline-flex' }}>
          <FileRemovedIcon />
        </span>
      )
    case 'renamed':
      return (
        <span title="renamed" style={{ color: 'var(--fgColor-attention)', display: 'inline-flex' }}>
          <FileMovedIcon />
        </span>
      )
    default:
      return (
        <span title={label} style={{ color: 'var(--fgColor-muted)', display: 'inline-flex' }}>
          <FileDiffIcon />
        </span>
      )
  }
}

// The class that tints a cell; the +/- marker comes from the same class, so
// copying code never picks it up.
function kindClass(line: DiffLineResponse | undefined): string {
  if (!line) return 'nipa-diff-empty'
  if (line.kind === 'add') return 'nipa-diff-add'
  if (line.kind === 'remove') return 'nipa-diff-remove'
  return 'nipa-diff-context'
}

function gutterStyle(hunks: DiffHunkResponse[]): CSSProperties {
  return { '--nipa-diff-digits': lineNumberDigits(hunks) } as CSSProperties
}

function CodeText({ line, segments }: { line: DiffLineResponse; segments?: CodeSegment[] }) {
  return (
    <>
      {segments
        ? segments.map((segment, index) =>
            segment.style ? (
              <span key={index} style={segment.style}>
                {segment.text}
              </span>
            ) : (
              segment.text
            ),
          )
        : line.text}
      {line.no_newline && <span className="nipa-diff-no-newline"> \ No newline at end of file</span>}
    </>
  )
}

// ThreadCodeContext renders a few diff lines around an inline thread's anchor,
// like GitHub shows the commented code in the conversation timeline.
export function ThreadCodeContext({
  files,
  filePath,
  side,
  oldLine,
  newLine,
  radius = 3,
}: {
  files: DiffFileResponse[]
  filePath?: string
  side?: string
  oldLine?: number
  newLine?: number
  radius?: number
}) {
  const file = files.find((entry) => entry.path === filePath || Boolean(filePath && entry.old_path === filePath))

  const isAnchor = (line: DiffLineResponse) => {
    if (side === 'left' && oldLine !== undefined) return line.old_line === oldLine
    if (newLine !== undefined) return line.new_line === newLine
    if (oldLine !== undefined) return line.old_line === oldLine
    return false
  }
  const hunk = file && !file.binary ? file.hunks?.find((entry) => entry.lines.some(isAnchor)) : undefined
  const hunks = useMemo(() => (hunk ? [hunk] : noHunks), [hunk])
  const tokens = useDiffHighlight(hunks, file?.path ?? '')
  if (!hunk) return null

  const index = hunk.lines.findIndex(isAnchor)
  const start = Math.max(0, index - radius)
  const window = hunk.lines.slice(start, index + radius + 1)
  return (
    <div className="nipa-code nipa-diff-snippet" style={gutterStyle(hunks)}>
      {window.map((line, offset) => {
        const kind = kindClass(line)
        const segments = (line.kind === 'remove' ? tokens?.old : tokens?.new)?.get(line)
        return (
          <div
            key={`${line.old_line ?? 'x'}-${line.new_line ?? 'x'}-${offset}`}
            className="nipa-diff-snippet-line"
            data-anchor={start + offset === index || undefined}
          >
            <span className={`nipa-diff-num ${kind}`}>{line.old_line ?? ''}</span>
            <span className={`nipa-diff-num ${kind}`}>{line.new_line ?? ''}</span>
            <span className={`nipa-diff-code ${kind}`}>
              <CodeText line={line} segments={segments} />
            </span>
          </div>
        )
      })}
    </div>
  )
}

function threadOnLeft(thread: ThreadResponse, line: DiffLineResponse | undefined): boolean {
  return Boolean(line) && thread.side === 'left' && thread.old_line === line?.old_line
}

function threadOnRight(thread: ThreadResponse, line: DiffLineResponse | undefined): boolean {
  return Boolean(line) && thread.side !== 'left' && thread.new_line === line?.new_line
}

// A renamed file keeps comments on its removed lines under the old path, so a
// thread belongs to the file when it names either path.
function threadMatchesFile(thread: ThreadResponse, file: DiffFileResponse): boolean {
  if (thread.file_path === file.path) return true
  return Boolean(file.old_path) && thread.file_path === file.old_path
}

function threadsOnRow(threads: ThreadResponse[], file: DiffFileResponse, row: LineRow): ThreadResponse[] {
  return threads.filter(
    (thread) =>
      threadMatchesFile(thread, file) && (threadOnLeft(thread, row.left) || threadOnRight(thread, row.right)),
  )
}

function rowHasDraft(anchor: DiffAnchor | null | undefined, file: DiffFileResponse, row: LineRow): boolean {
  if (!anchor) return false
  if (anchor.filePath !== file.path && !(file.old_path && anchor.filePath === file.old_path)) return false
  if (anchor.newLine !== undefined) return row.right?.new_line === anchor.newLine
  if (anchor.oldLine !== undefined) return row.left?.old_line === anchor.oldLine
  return false
}

function DraftComment({
  anchor,
  busy,
  error,
  onCancel,
  onSubmit,
}: {
  anchor: DiffAnchor
  busy: boolean
  error: string | null
  onCancel: () => void
  onSubmit: (anchor: DiffAnchor, body: string) => void
}) {
  const [body, setBody] = useState('')
  const target = `${anchor.filePath}:${anchor.newLine ?? anchor.oldLine ?? '?'}`
  return (
    <div className="nipa-diff-draft">
      <div className="nipa-diff-draft-header">
        <strong>Write</strong>
        <span>
          a comment on <Mono>{target}</Mono>
        </span>
      </div>
      <div className="nipa-diff-draft-body">
        <Textarea
          block
          autoFocus
          value={body}
          placeholder="Leave a comment"
          aria-label="New inline comment"
          onChange={(event) => setBody(event.target.value)}
        />
        <ErrorBanner error={error} title="Could not post comment" />
        <div className="nipa-diff-draft-actions">
          <Button size="small" onClick={onCancel}>
            Cancel
          </Button>
          <Button
            size="small"
            variant="primary"
            disabled={busy || !body.trim()}
            onClick={() => onSubmit(anchor, body.trim())}
          >
            Comment
          </Button>
        </div>
      </div>
    </div>
  )
}

function CommentButton({ onClick, label }: { onClick: () => void; label: string }) {
  return (
    <button type="button" className="nipa-diff-comment" aria-label={label} title="Add a comment" onClick={onClick}>
      <PlusIcon size={14} />
    </button>
  )
}

function CodeCell({
  line,
  segments,
  commentLabel,
  onComment,
}: {
  line: DiffLineResponse | undefined
  segments?: CodeSegment[]
  commentLabel?: string
  onComment: (line: DiffLineResponse) => void
}) {
  return (
    <td className={`nipa-diff-code ${kindClass(line)}`}>
      {line && commentLabel && <CommentButton label={commentLabel} onClick={() => onComment(line)} />}
      {line && <CodeText line={line} segments={segments} />}
    </td>
  )
}

function NumberCell({ line, number }: { line: DiffLineResponse | undefined; number: number | undefined }) {
  return <td className={`nipa-diff-num ${kindClass(line)}`}>{number ?? ''}</td>
}

// The folder is muted so the file name stands out. Long paths wrap, at a slash
// when they can.
function FilePath({ path }: { path: string }) {
  const name = baseName(path)
  return (
    <>
      <span className="nipa-diff-path-dir">
        {path
          .slice(0, path.length - name.length)
          .split('/')
          .map((part, index) => (
            <Fragment key={index}>
              {index > 0 && (
                <>
                  /<wbr />
                </>
              )}
              {part}
            </Fragment>
          ))}
      </span>
      {name}
    </>
  )
}

export function DiffFile({
  file,
  threads,
  mode,
  canComment,
  draftAnchor,
  draftBusy,
  draftError,
  me,
  busy,
  viewed,
  collapsed,
  onToggleViewed,
  onToggleCollapsed,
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
  file: DiffFileResponse
  threads: ThreadResponse[]
  mode: ViewMode
  canComment: boolean
  draftAnchor?: DiffAnchor | null
  draftBusy?: boolean
  draftError?: string | null
  me?: string
  busy?: boolean
  viewed?: boolean
  collapsed?: boolean
  onToggleViewed?: (viewed: boolean) => void
  onToggleCollapsed?: () => void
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
  const [onlyOpenThreads, setOnlyOpenThreads] = useState(false)
  const fileThreads = threads.filter((thread) => threadMatchesFile(thread, file))
  const openCount = fileThreads.filter((thread) => !thread.resolved).length

  const hunks = file.hunks ?? noHunks
  const showsLines = !collapsed && !file.binary && !file.too_large
  const tokens = useDiffHighlight(hunks, file.path, showsLines)
  const allRows = useMemo(() => {
    if (!showsLines) return []
    return mode === 'split' ? splitRows(hunks) : unifiedRows(hunks)
  }, [showsLines, mode, hunks])
  const rows = onlyOpenThreads
    ? allRows.filter((row) => row.kind === 'line' && threadsOnRow(fileThreads, file, row).some((thread) => !thread.resolved))
    : allRows

  // Collapsing from the sticky header would leave the reader far down the page;
  // bring the collapsed file back to the top so the next one follows it.
  const card = useRef<HTMLDivElement>(null)
  const wasCollapsed = useRef(collapsed)
  useLayoutEffect(() => {
    if (collapsed && !wasCollapsed.current && card.current && card.current.getBoundingClientRect().top < 0) {
      card.current.scrollIntoView({ block: 'start' })
    }
    wasCollapsed.current = collapsed
  }, [collapsed])

  const startThread = (line: DiffLineResponse) =>
    onStartThread?.(
      line.kind === 'remove'
        ? { filePath: file.path, oldLine: line.old_line }
        : { filePath: file.path, newLine: line.new_line },
    )

  const header = (
    <div className="nipa-diff-header" data-collapsed={collapsed || undefined}>
      {onToggleCollapsed && (
        <button
          type="button"
          className="nipa-diff-toggle"
          aria-label={collapsed ? `Expand ${file.path}` : `Collapse ${file.path}`}
          onClick={onToggleCollapsed}
        >
          {collapsed ? <ChevronRightIcon /> : <ChevronDownIcon />}
        </button>
      )}
      <FileStatusIcon status={file.status} />
      <span className="nipa-diff-path">
        {file.old_path && (
          <>
            <FilePath path={file.old_path} />
            <span className="nipa-diff-path-dir"> → </span>
          </>
        )}
        <FilePath path={file.path} />
      </span>
      {!file.binary && (
        <span className="nipa-diff-counts" title={file.counts_approximate ? APPROX_COUNTS_TITLE : undefined}>
          <span className="nipa-diff-additions">
            {countPrefix(file.counts_approximate)}+{file.additions}
          </span>{' '}
          <span className="nipa-diff-deletions">
            {countPrefix(file.counts_approximate)}-{file.deletions}
          </span>
        </span>
      )}
      {openCount > 0 && (
        <span className="nipa-diff-open-threads">
          {openCount} open thread{openCount === 1 ? '' : 's'}
        </span>
      )}
      {fileThreads.length > 0 && (
        <Button size="small" variant="invisible" onClick={() => setOnlyOpenThreads((value) => !value)}>
          {onlyOpenThreads ? 'Show all lines' : 'Only open threads'}
        </Button>
      )}
      {onToggleViewed && (
        <label className="nipa-diff-viewed" data-checked={viewed || undefined}>
          <Checkbox
            checked={Boolean(viewed)}
            aria-label={`Viewed ${file.path}`}
            onChange={(event) => onToggleViewed(event.target.checked)}
          />
          Viewed
        </label>
      )}
    </div>
  )

  const threadRows = (row: LineRow) => {
    const anchored = threadsOnRow(fileThreads, file, row)
    const draft = draftAnchor && rowHasDraft(draftAnchor, file, row) ? draftAnchor : null
    if (anchored.length === 0 && !draft) return null
    return (
      <div className="nipa-diff-threads">
        {anchored.map((thread) => (
          <ThreadCard
            key={thread.id}
            variant="conversation"
            thread={thread}
            me={me}
            canWrite={canComment}
            busy={busy}
            onReply={onReplyThread}
            onResolve={onResolveThread}
            onEditComment={onEditComment}
            onDeleteComment={onDeleteComment}
            onDeleteThread={onDeleteThread}
            canAdmin={canAdmin}
          />
        ))}
        {draft && (
          <DraftComment
            anchor={draft}
            busy={Boolean(draftBusy)}
            error={draftError ?? null}
            onCancel={() => onCancelDraft?.()}
            onSubmit={(anchor, body) => onSubmitDraft?.(anchor, body)}
          />
        )}
      </div>
    )
  }

  const columns = mode === 'split' ? 4 : 3

  const lineCells = (row: LineRow) => {
    if (mode === 'split') {
      const { left, right } = row
      return (
        <>
          <NumberCell line={left} number={left?.old_line} />
          <CodeCell
            line={left}
            segments={left && tokens?.old.get(left)}
            commentLabel={canComment && left?.kind === 'remove' ? `Comment on left line ${left.old_line}` : undefined}
            onComment={startThread}
          />
          <NumberCell line={right} number={right?.new_line} />
          <CodeCell
            line={right}
            segments={right && tokens?.new.get(right)}
            commentLabel={canComment ? `Comment on right line ${right?.new_line}` : undefined}
            onComment={startThread}
          />
        </>
      )
    }
    const line = row.right ?? row.left
    return (
      <>
        <NumberCell line={line} number={line?.old_line} />
        <NumberCell line={line} number={line?.new_line} />
        <CodeCell
          line={line}
          segments={line && (row.right ? tokens?.new : tokens?.old)?.get(line)}
          commentLabel={canComment ? `Comment on line ${line?.new_line ?? line?.old_line ?? ''}` : undefined}
          onComment={startThread}
        />
      </>
    )
  }

  const tableRow = (row: DiffRow, index: number) => {
    if (row.kind === 'hunk') {
      return (
        <tr key={`hunk-${index}`}>
          <td colSpan={columns} className="nipa-diff-hunk">
            @@ -{row.hunk.old_start},{row.hunk.old_lines} +{row.hunk.new_start},{row.hunk.new_lines} @@
          </td>
        </tr>
      )
    }
    const rowThreads = threadRows(row)
    return (
      <Fragment key={`row-${index}`}>
        <tr>{lineCells(row)}</tr>
        {rowThreads && (
          <tr>
            <td colSpan={columns} className="nipa-diff-thread-cell">
              {rowThreads}
            </td>
          </tr>
        )}
      </Fragment>
    )
  }

  const body = (): ReactNode => {
    if (collapsed) return null
    if (file.binary) return <p className="nipa-diff-note">Binary file, no diff shown.</p>
    if (file.too_large) {
      return (
        <div className="nipa-diff-banner">
          <Banner variant="info" title="Diff too large to display">
            <span>
              This file has too many lines or changes to diff here
              {file.counts_approximate ? ', so its line counts are estimates' : ''}. Compare it locally with{' '}
              <Mono>nipa diff</Mono>.
            </span>
          </Banner>
        </div>
      )
    }
    if (rows.length === 0) return <p className="nipa-diff-note">No lines to show.</p>
    return (
      <table className={`nipa-code nipa-diff-table nipa-diff-${mode}`} style={gutterStyle(hunks)}>
        <colgroup>
          <col className="nipa-diff-num-col" />
          {mode === 'split' && <col />}
          <col className="nipa-diff-num-col" />
          <col />
        </colgroup>
        <tbody>{rows.map(tableRow)}</tbody>
      </table>
    )
  }

  return (
    <div ref={card} id={`file-${file.path}`} className="nipa-diff-file">
      {header}
      {body()}
    </div>
  )
}

export function DiffView({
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
  const [mode, setMode] = useState<ViewMode>(initialViewMode)

  if (files.length === 0) {
    return (
      <Text as="p" style={{ color: 'var(--fgColor-muted)' }}>
        No file changes.
      </Text>
    )
  }

  return (
    <Stack direction="vertical" gap="normal">
      <Stack direction="horizontal" gap="condensed" style={{ justifyContent: 'flex-end' }}>
        <Button
          size="small"
          variant={mode === 'unified' ? 'primary' : 'default'}
          onClick={() => setMode('unified')}
        >
          Unified
        </Button>
        <Button size="small" variant={mode === 'split' ? 'primary' : 'default'} onClick={() => setMode('split')}>
          Split
        </Button>
      </Stack>
      {files.map((file) => (
        <DiffFile
          key={file.path}
          file={file}
          threads={threads}
          mode={mode}
          canComment={canComment}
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
      ))}
    </Stack>
  )
}
