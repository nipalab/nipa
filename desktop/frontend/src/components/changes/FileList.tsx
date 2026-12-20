import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent } from "react";
import { defaultRangeExtractor, useVirtualizer, type Range } from "@tanstack/react-virtual";
import { Archive, Ban, ChevronDown, ChevronRight, EyeOff, Folder, FolderOpen, Lock, LockOpen, TriangleAlert, Undo2 } from "lucide-react";
import type { ChangeSet, FileChange, FileLockState } from "@/api/desktop";
import { FileIcon, StatusLetter } from "@/components/changes/FileIcon";
import { FileMenu, type FileAction } from "@/components/files/FileMenu";
import { Button } from "@/components/ui/button";
import { flattenRows, folderKey, hiddenIn, nextFile, parentFolder, rowIndexOf, type ChangeRow, type ChangesViewMode, type Selection } from "@/lib/changeTree";
import { splitPath } from "@/lib/diff";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

export type { Selection };

const ROW_HEIGHT = 28;
// Tree indentation: px-3 padding, one step per level, and the chevron's width
// plus gap so a file's checkbox lines up with its sibling folders'.
const PAD = 12;
const INDENT = 12;
const CHEVRON = 22;
const noCollapsed = new Set<string>();
const ignoreFiles = new Set([".nipaignore", ".nipa/ignore"]);

export type IgnoreRequest = {
  path: string;
  dir: boolean;
  local: boolean;
  unstage: string[];
};

type FileListProps = {
  changes: ChangeSet;
  selected: Selection | null;
  busy: boolean;
  onSelect: (sel: Selection) => void;
  onToggle?: (sel: Selection) => void;
  onStage: (paths: string[]) => void;
  onUnstage: (paths: string[]) => void;
  onDiscard: (file: FileChange) => void;
  onIgnore?: (target: IgnoreRequest) => void;
  warnings?: Map<string, string>;
  locks?: Map<string, FileLockState>;
  onLock?: (path: string) => void;
  onShelve?: (path: string) => void;
  mode?: ChangesViewMode;
  collapsed?: Set<string>;
  onToggleFolder?: (key: string) => void;
};

// buildRows is the flat list: a header per non-empty section, then its files.
export const buildRows = (changes: ChangeSet): ChangeRow[] => flattenRows(changes, "list");

export function stickyHeader(headers: number[], start: number): number {
  let active = -1;
  for (const i of headers) {
    if (i > start) break;
    active = i;
  }
  return active;
}

export function FileList({ changes, selected, busy, onSelect, onToggle, onStage, onUnstage, onDiscard, onIgnore, warnings, locks, onLock, onShelve, mode = "list", collapsed = noCollapsed, onToggleFolder }: FileListProps) {
  const { t } = useTranslation();
  const rows = useMemo(() => flattenRows(changes, mode, collapsed), [changes, mode, collapsed]);
  const tree = mode === "tree";
  const parent = useRef<HTMLDivElement>(null);
  const [menu, setMenu] = useState<{ x: number; y: number; actions: FileAction[] } | null>(null);
  const statusOf = useMemo(() => {
    const map = new Map<string, string>();
    for (const f of changes.staged) map.set(`s:${f.path}`, f.status);
    for (const f of changes.unstaged) map.set(`u:${f.path}`, f.status);
    return map;
  }, [changes]);
  const ignoreActions = (path: string, dir: boolean, staged: boolean, unstage: string[], trackedInside: boolean): FileAction[] => {
    if (!onIgnore || ignoreFiles.has(path)) return [];
    const label = (local: boolean) => {
      if (staged) return translate(local ? (dir ? "ignoreMenu.addFolderLocalUnstage" : "ignoreMenu.addLocalUnstage") : (dir ? "ignoreMenu.addFolderSharedUnstage" : "ignoreMenu.addSharedUnstage"));
      return translate(local ? (dir ? "ignoreMenu.addFolderLocal" : "ignoreMenu.addLocal") : (dir ? "ignoreMenu.addFolderShared" : "ignoreMenu.addShared"));
    };
    const title = trackedInside ? translate("ignoreMenu.trackedStay") : undefined;
    const action = (local: boolean): FileAction => ({
      id: local ? "ignore-local" : "ignore-shared",
      label: label(local),
      Icon: local ? EyeOff : Ban,
      disabled: busy,
      title,
      run: () => onIgnore({ path, dir, local, unstage }),
    });
    return [action(false), action(true)];
  };
  const openMenu = (e: MouseEvent, actions: FileAction[]) => {
    e.preventDefault();
    if (actions.length > 0) setMenu({ x: e.clientX, y: e.clientY, actions });
  };
  const fileMenu = (file: FileChange, staged: boolean): FileAction[] => {
    if (staged ? file.status !== "added" : file.status !== "untracked") return [];
    return ignoreActions(file.path, false, staged, staged ? [file.path] : [], false);
  };
  const folderMenu = (row: Extract<ChangeRow, { type: "folder" }>): FileAction[] => {
    const pick = (p: string) => statusOf.get(`${row.staged ? "s" : "u"}:${p}`);
    const fresh = row.paths.filter((p) => pick(p) === (row.staged ? "added" : "untracked"));
    if (fresh.length === 0) return [];
    return ignoreActions(row.path, true, row.staged, row.staged ? fresh : [], fresh.length < row.paths.length);
  };
  const headers = useMemo(() => rows.flatMap((r, i) => (r.type === "header" ? [i] : [])), [rows]);
  const active = useRef(-1);
  const rangeExtractor = useCallback(
    (range: Range) => {
      active.current = stickyHeader(headers, range.startIndex);
      const indexes = defaultRangeExtractor(range);
      if (active.current < 0 || indexes.includes(active.current)) return indexes;
      return [active.current, ...indexes].sort((a, b) => a - b);
    },
    [headers],
  );
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => parent.current,
    estimateSize: () => ROW_HEIGHT,
    overscan: 12,
    initialRect: { width: 320, height: 640 },
    scrollPaddingStart: ROW_HEIGHT,
    rangeExtractor,
  });

  const selectedIndex = useMemo(() => rowIndexOf(rows, selected), [rows, selected]);

  useEffect(() => {
    if (selectedIndex >= 0) virtualizer.scrollToIndex(selectedIndex);
  }, [selectedIndex, virtualizer]);

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === " " && e.target === e.currentTarget) {
      e.preventDefault();
      if (selected && !busy) onToggle?.(selected);
      return;
    }
    if (tree && (e.key === "ArrowRight" || e.key === "ArrowLeft")) {
      e.preventDefault();
      if (!selected || !onToggleFolder) return;
      // Right opens the collapsed folder hiding the selection, Left closes
      // the folder holding it.
      const at = e.key === "ArrowRight" ? hiddenIn(rows, selected) : parentFolder(rows, selectedIndex);
      const folder = rows[at];
      if (folder?.type === "folder") onToggleFolder(folderKey(folder.staged, folder.path));
      return;
    }
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    e.preventDefault();
    const next = nextFile(rows, selected, e.key === "ArrowDown" ? 1 : -1);
    if (next) onSelect(next);
  };

  return (
    <>
      <div ref={parent} role="listbox" aria-label={t("fileList.changedFiles")} tabIndex={0} onKeyDown={onKeyDown} className="min-h-0 flex-1 overflow-y-auto outline-none">
        <div style={{ height: virtualizer.getTotalSize(), position: "relative" }}>
          {virtualizer.getVirtualItems().map((item) => {
            const row = rows[item.index];
            const pinned = item.index === active.current;
            return (
              <div
                key={item.key}
                data-pinned={pinned || undefined}
                style={
                  pinned
                    ? { position: "sticky", top: 0, zIndex: 1, height: item.size }
                    : { position: "absolute", top: 0, left: 0, right: 0, height: item.size, transform: `translateY(${item.start}px)`, zIndex: row.type === "header" ? 2 : undefined }
                }
              >
                {row.type === "header" ? (
                  <SectionHeader
                    staged={row.staged}
                    count={row.count}
                    busy={busy}
                    onAll={() => {
                      const list = row.staged ? changes.staged : changes.unstaged;
                      const paths = list.map((f) => f.path);
                      if (row.staged) onUnstage(paths);
                      else onStage(paths);
                    }}
                  />
                ) : row.type === "folder" ? (
                  <FolderRow
                    label={row.label}
                    path={row.path}
                    depth={row.depth}
                    count={row.count}
                    open={row.open}
                    staged={row.staged}
                    busy={busy}
                    onToggleOpen={() => onToggleFolder?.(folderKey(row.staged, row.path))}
                    onToggleStage={() => (row.staged ? onUnstage(row.paths) : onStage(row.paths))}
                    onContextMenu={(e) => openMenu(e, folderMenu(row))}
                  />
                ) : (
                  <FileRow
                    file={row.file}
                    depth={tree ? (row.depth ?? 0) : undefined}
                    staged={row.staged}
                    active={item.index === selectedIndex}
                    warning={warnings?.get(row.file.path)}
                    lock={locks?.get(row.file.path)}
                    onLock={onLock ? () => onLock(row.file.path) : undefined}
                    busy={busy}
                    onSelect={() => onSelect({ path: row.file.path, staged: row.staged })}
                    onToggle={() => (row.staged ? onUnstage([row.file.path]) : onStage([row.file.path]))}
                    onDiscard={() => onDiscard(row.file)}
                    onShelve={onShelve ? () => onShelve(row.file.path) : undefined}
                    onContextMenu={(e) => openMenu(e, fileMenu(row.file, row.staged))}
                  />
                )}
              </div>
            );
          })}
        </div>
      </div>
      {menu && <FileMenu x={menu.x} y={menu.y} actions={menu.actions} onClose={() => setMenu(null)} />}
    </>
  );
}

function SectionHeader({ staged, count, busy, onAll }: { staged: boolean; count: number; busy: boolean; onAll: () => void }) {
  return (
    <div className="flex h-full items-center justify-between bg-sidebar px-3 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
      <span>
        {staged ? translate("fileList.staged") : translate("fileList.changes")} <span className="font-normal">({count})</span>
      </span>
      <button type="button" disabled={busy} onClick={onAll} className="normal-case tracking-normal text-accent hover:underline disabled:opacity-50">
        {staged ? translate("fileList.unstageAll") : translate("fileList.stageAll")}
      </button>
    </div>
  );
}

type FolderRowProps = {
  label: string;
  path: string;
  depth: number;
  count: number;
  open: boolean;
  staged: boolean;
  busy: boolean;
  onToggleOpen: () => void;
  onToggleStage: () => void;
  onContextMenu?: (e: MouseEvent) => void;
};

function FolderRow({ label, path, depth, count, open, staged, busy, onToggleOpen, onToggleStage, onContextMenu }: FolderRowProps) {
  const Chevron = open ? ChevronDown : ChevronRight;
  const Icon = open ? FolderOpen : Folder;
  return (
    <div title={path} onContextMenu={onContextMenu} className="flex h-full cursor-default items-center gap-2 text-[12px] hover:bg-muted" style={{ paddingLeft: PAD + depth * INDENT }}>
      <input
        type="checkbox"
        checked={staged}
        disabled={busy}
        onChange={onToggleStage}
        aria-label={translate(staged ? "fileList.unstageFolder" : "fileList.stageFolder", { path })}
        className="size-3.5 shrink-0 accent-[var(--accent)]"
      />
      {/* One native button spans the rest of the row and toggles the folder. */}
      <button
        type="button"
        aria-expanded={open}
        aria-label={translate(open ? "fileList.collapseFolder" : "fileList.expandFolder", { name: label })}
        onClick={onToggleOpen}
        className="group/folder flex h-full min-w-0 flex-1 cursor-default items-center gap-2 pr-3 text-left"
      >
        <Chevron className="size-3.5 shrink-0 text-muted-foreground group-hover/folder:text-foreground" aria-hidden />
        <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
        <span className="min-w-0 flex-1 truncate">{label}</span>
        <span className="shrink-0 text-[11px] text-muted-foreground">{count}</span>
      </button>
    </div>
  );
}

type FileRowProps = {
  file: FileChange;
  // depth indents the row in the tree, which also drops the folder text.
  depth?: number;
  staged: boolean;
  active: boolean;
  warning?: string;
  lock?: FileLockState;
  onLock?: () => void;
  busy: boolean;
  onSelect: () => void;
  onToggle: () => void;
  onDiscard: () => void;
  onShelve?: () => void;
  onContextMenu?: (e: MouseEvent) => void;
};

function FileRow({ file, depth, staged, active, warning, lock, onLock, busy, onSelect, onToggle, onDiscard, onShelve, onContextMenu }: FileRowProps) {
  const { t } = useTranslation();
  const { dir, name } = splitPath(file.path);
  const discardable = !staged && file.status !== "untracked";
  return (
    <div
      role="option"
      aria-selected={active}
      onClick={onSelect}
      onContextMenu={onContextMenu}
      title={file.path}
      className={cn("group flex h-full cursor-default items-center gap-2 px-3 text-[12px] hover:bg-muted", active && "bg-accent-soft hover:bg-accent-soft")}
      style={depth === undefined ? undefined : { paddingLeft: PAD + depth * INDENT + CHEVRON }}
    >
      <input
        type="checkbox"
        checked={staged}
        disabled={busy}
        onClick={(e) => e.stopPropagation()}
        onChange={onToggle}
        aria-label={translate("fileList.text", { staged: staged ? translate("fileList.unstage") : translate("fileList.stage"), path: file.path })}
        className="size-3.5 shrink-0 accent-[var(--accent)]"
      />
      <FileIcon kind={file.kind} />
      <span className="min-w-0 flex-1 truncate">
        <span className={cn(file.status === "deleted" && "line-through decoration-muted-foreground/60")}>{name}</span>
        {dir && depth === undefined && <span className="ml-1.5 text-[11px] text-muted-foreground">{dir.slice(0, -1)}</span>}
      </span>
      {warning && <TriangleAlert className="size-3 shrink-0 text-warning" aria-label={warning} />}
      {lock && <LockBadge lock={lock} busy={busy} onLock={onLock} />}
      {onShelve && (
        <Button
          variant="ghost"
          size="icon"
          disabled={busy}
          className="size-5 opacity-0 group-hover:opacity-100 focus-visible:opacity-100 [&_svg]:size-3"
          aria-label={translate("fileList.shelve", { path: file.path })}
          title={t("fileList.shelveThisFile")}
          onClick={(e) => {
            e.stopPropagation();
            onShelve();
          }}
        >
          <Archive />
        </Button>
      )}
      {discardable && (
        <Button
          variant="ghost"
          size="icon"
          disabled={busy}
          className="size-5 opacity-0 group-hover:opacity-100 focus-visible:opacity-100 [&_svg]:size-3"
          aria-label={translate("fileList.discardChangesTo", { path: file.path })}
          title={t("fileList.discardChanges")}
          onClick={(e) => {
            e.stopPropagation();
            onDiscard();
          }}
        >
          <Undo2 />
        </Button>
      )}
      <StatusLetter status={file.status} />
    </div>
  );
}

function LockBadge({ lock, busy, onLock }: { lock: FileLockState; busy: boolean; onLock?: () => void }) {
  const { t } = useTranslation();
  if (lock.state === "mine") return <Lock className="size-3 shrink-0 text-accent" aria-label={t("fileList.lockedByYou")} />;
  if (lock.state === "theirs") {
    return <Lock className="size-3 shrink-0 text-danger" aria-label={translate("fileList.lockedBy", { value: lock.heldByName || translate("fileList.someoneElse"), lockPath: lock.lockPath !== lock.path ? translate("fileList.folder", { lockPath: lock.lockPath }) : "" })} />;
  }
  const needed = lock.state === "needed";
  if (!onLock) return needed ? <LockOpen className="size-3 shrink-0 text-warning" aria-label={t("fileList.needsALockToPush")} /> : null;
  return (
    <button
      type="button"
      disabled={busy}
      onClick={(e) => {
        e.stopPropagation();
        onLock();
      }}
      aria-label={needed ? translate("fileList.needsALockToPush2") : translate("fileList.lockThisFile")}
      title={needed ? translate("fileList.needsALockToPush3") : translate("fileList.lockThisFile")}
      className={cn("shrink-0 disabled:opacity-50", needed ? "text-warning" : "text-muted-foreground opacity-0 group-hover:opacity-100 focus-visible:opacity-100")}
    >
      <LockOpen className="size-3" />
    </button>
  );
}
