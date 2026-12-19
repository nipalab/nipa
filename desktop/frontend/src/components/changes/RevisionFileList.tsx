import { useMemo, useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight, Folder, FolderOpen } from "lucide-react";
import type { FileDiff } from "@/api/desktop";
import { FileIcon, StatusLetter } from "@/components/changes/FileIcon";
import { ViewToggle } from "@/components/changes/ViewToggle";
import { treeRows, type TreeRow } from "@/lib/changeTree";
import { setRevisionFilesView, useRevisionFilesView } from "@/lib/changesView";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

// Tree indentation: px-3 padding, one step per level, and the chevron's width
// plus gap so a file's icon lines up under its folder's icon.
const PAD = 12;
const INDENT = 12;
const CHEVRON = 20;
const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);

type RevisionFileListProps = {
  files: FileDiff[];
  selected?: FileDiff;
  onSelect: (file: FileDiff) => void;
  label: string;
  // badge renders extra markers before a file's status letter.
  badge?: (file: FileDiff) => ReactNode;
};

// RevisionFileList is the read-only file list of a commit or a merge request:
// a folder tree (default) or a flat list, through a List/Tree toggle shared
// by every such list. Collapsed folders last as long as the component.
export function RevisionFileList({ files, selected, onSelect, label, badge }: RevisionFileListProps) {
  const { t } = useTranslation();
  const mode = useRevisionFilesView();
  const tree = mode === "tree";
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(() => new Set());
  const toggleFolder = (path: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (!next.delete(path)) next.add(path);
      return next;
    });
  const rows = useMemo<TreeRow<FileDiff>[]>(() => (tree ? treeRows(files, collapsed) : files.map((file) => ({ type: "file", file, depth: 0 }))), [tree, files, collapsed]);

  return (
    <div className="flex h-full flex-col border-r border-border">
      <div className="flex shrink-0 items-center gap-2 border-b border-border px-2 py-1">
        <ViewToggle mode={mode} onMode={setRevisionFilesView} />
        <span className="text-[11px] text-muted-foreground">{t("fileList.fileCount", { count: files.length })}</span>
      </div>
      <ul className="min-h-0 flex-1 overflow-auto py-1" aria-label={label}>
        {rows.map((row) =>
          row.type === "folder" ? (
            <li key={`d:${row.path}`}>
              <button
                type="button"
                aria-expanded={row.open}
                aria-label={translate(row.open ? "fileList.collapseFolder" : "fileList.expandFolder", { name: row.path })}
                title={row.path}
                onClick={() => toggleFolder(row.path)}
                className="group/folder flex w-full items-center gap-1.5 py-1 pr-3 text-left text-[12px] hover:bg-muted"
                style={{ paddingLeft: PAD + row.depth * INDENT }}
              >
                {row.open ? (
                  <ChevronDown className="size-3.5 shrink-0 text-muted-foreground group-hover/folder:text-foreground" aria-hidden />
                ) : (
                  <ChevronRight className="size-3.5 shrink-0 text-muted-foreground group-hover/folder:text-foreground" aria-hidden />
                )}
                {row.open ? <FolderOpen className="size-3.5 shrink-0 text-muted-foreground" aria-hidden /> : <Folder className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />}
                <span className="min-w-0 flex-1 truncate">{row.label}</span>
                <span className="shrink-0 text-[11px] text-muted-foreground">{row.count}</span>
              </button>
            </li>
          ) : (
            <li key={row.file.path}>
              <button
                type="button"
                aria-current={row.file === selected}
                onClick={() => onSelect(row.file)}
                title={row.file.path}
                className={cn("flex w-full items-center gap-1.5 py-1 pr-3 text-left text-[12px] hover:bg-muted", row.file === selected && "bg-muted font-medium")}
                style={{ paddingLeft: tree ? PAD + row.depth * INDENT + CHEVRON : PAD }}
              >
                <FileIcon kind={row.file.kind} />
                <span className={cn("min-w-0 flex-1 truncate", row.file.status === "deleted" && "line-through decoration-muted-foreground/60")}>{tree ? baseName(row.file.path) : row.file.path}</span>
                {badge?.(row.file)}
                <StatusLetter status={row.file.status} />
              </button>
            </li>
          ),
        )}
      </ul>
    </div>
  );
}
