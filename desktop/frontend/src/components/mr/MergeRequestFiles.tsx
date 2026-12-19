import { useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, ChevronDown, ChevronRight, Folder, FolderOpen, Loader2, MessageSquare } from "lucide-react";
import { desktop, type CommentInput, type FileDiff, type Thread } from "@/api/desktop";
import { DiffViewer } from "@/components/changes/DiffViewer";
import { FileIcon, StatusLetter } from "@/components/changes/FileIcon";
import { ViewToggle } from "@/components/changes/ViewToggle";
import type { DiffLayout, LineAnchor, LineComments } from "@/components/changes/TextDiff";
import { CommentBox, ThreadCard } from "@/components/mr/ThreadCard";
import { fileThreads, threadAt } from "@/lib/mergeRequests";
import { treeRows, type TreeRow } from "@/lib/changeTree";
import { setMergeRequestFilesView, useMergeRequestFilesView } from "@/lib/changesView";
import { cn, errorMessage, readSetting, writeSetting } from "@/lib/utils";
import { PaneResizer } from "@/components/ui/resize-handle";
import { useResizableWidth } from "@/hooks/useResizableWidth";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

const LAYOUT_KEY = "nipa.diffLayout";
// Tree indentation: px-3 padding, one step per level, and the chevron's width
// plus gap so a file's icon lines up under its folder's icon.
const PAD = 12;
const INDENT = 12;
const CHEVRON = 20;
const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);

type MergeRequestFilesProps = {
  root: string;
  base: string;
  head: string;
  focus?: string;
  threads: Thread[];
  busy: boolean;
  canComment: boolean;
  onComment: (input: Partial<CommentInput> & { body: string }) => Promise<unknown>;
  onReply: (threadId: string, body: string) => Promise<unknown>;
  onResolve: (threadId: string, resolved: boolean) => void;
};

export function MergeRequestFiles({ root, base, head, focus = "", threads, busy, canComment, onComment, onReply, onResolve }: MergeRequestFilesProps) {
  const { t } = useTranslation();
  const filesSize = useResizableWidth("mr-files", { initial: 256, min: 160, max: 560 });
  const files = useQuery({ queryKey: ["commit", root, head, "vs", base], queryFn: () => desktop.revisionFiles(root, base, head), enabled: !!base && !!head, staleTime: Infinity });
  const [picked, setPicked] = useState(focus);
  const [drafting, setDrafting] = useState<LineAnchor | null>(null);
  const viewMode = useMergeRequestFilesView();
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(() => new Set());
  const toggleFolder = (path: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (!next.delete(path)) next.add(path);
      return next;
    });
  const [layout, setLayoutState] = useState<DiffLayout>(() => (readSetting(LAYOUT_KEY) === "split" ? "split" : "unified"));
  const setLayout = (next: DiffLayout) => {
    setLayoutState(next);
    writeSetting(LAYOUT_KEY, next);
  };

  const list = useMemo(() => files.data ?? [], [files.data]);
  const tree = viewMode === "tree";
  const rows = useMemo<TreeRow<FileDiff>[]>(() => (tree ? treeRows(list, collapsed) : list.map((file) => ({ type: "file", file, depth: 0 }))), [tree, list, collapsed]);
  const selected: FileDiff | undefined = list.find((f) => f.path === picked) ?? list.find((f) => !!f.oldPath && f.oldPath === picked) ?? list[0];
  const counts = useMemo(() => {
    const out = new Map<string, number>();
    for (const t of threads) if (t.path) out.set(t.path, (out.get(t.path) ?? 0) + 1);
    for (const f of files.data ?? []) if (f.oldPath) out.set(f.path, (out.get(f.path) ?? 0) + (out.get(f.oldPath) ?? 0));
    return out;
  }, [threads, files.data]);

  if (!base || !head) return <Centered>{t("mergeRequestFiles.theBranchesOfThisRequest")}</Centered>;
  if (files.isPending) {
    return (
      <Centered>
        <Loader2 className="size-4 animate-spin" /> {t("mergeRequestFiles.loadingChanges")}
      </Centered>
    );
  }
  if (files.isError) {
    return (
      <Centered>
        <AlertTriangle className="size-4 text-danger" /> {errorMessage(files.error)}
      </Centered>
    );
  }
  if (list.length === 0) return <Centered>{t("mergeRequestFiles.noFileChanges")}</Centered>;

  const { inline, outdated } = selected ? fileThreads(threads, selected.path, selected.oldPath) : { inline: [], outdated: [] };
  const comments: LineComments | undefined = selected && {
    render: (anchor) => {
      const here = inline.filter((t) => threadAt(t, anchor));
      const writing = drafting && drafting.oldLine === anchor.oldLine && drafting.newLine === anchor.newLine;
      if (here.length === 0 && !writing) return null;
      return (
        <div className="space-y-1 border-y border-border bg-muted/40 py-1">
          {here.map((t) => (
            <ThreadCard key={t.id} thread={t} busy={busy} compact onReply={(body) => onReply(t.id, body)} onResolve={(r) => onResolve(t.id, r)} />
          ))}
          {writing && (
            <div className="mx-2 my-1 rounded-md border border-border bg-card p-2">
              <CommentBox
                label={translate("mergeRequestFiles.commentOnLine", { oldLine: anchor.newLine || anchor.oldLine })}
                placeholder={t("mergeRequestFiles.leaveACommentOnThis")}
                busy={busy}
                autoFocus
                onCancel={() => setDrafting(null)}
                onSubmit={async (body) => {
                  await onComment({ path: selected.path, oldLine: anchor.oldLine, newLine: anchor.newLine, body });
                  setDrafting(null);
                }}
              />
            </div>
          )}
        </div>
      );
    },
    onAdd: canComment ? setDrafting : undefined,
  };

  return (
    <div className="flex h-full min-h-0">
      <div className="relative shrink-0" ref={filesSize.ref} style={{ width: filesSize.width }}>
        <div className="flex h-full flex-col border-r border-border">
          <div className="flex shrink-0 items-center gap-2 border-b border-border px-2 py-1">
            <ViewToggle mode={viewMode} onMode={setMergeRequestFilesView} />
            <span className="text-[11px] text-muted-foreground">{t("mergeRequestFiles.fileCount", { count: list.length })}</span>
          </div>
          <ul className="min-h-0 flex-1 overflow-auto py-1" aria-label={t("mergeRequestFiles.changedFiles")}>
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
                    {row.open ? <ChevronDown className="size-3.5 shrink-0 text-muted-foreground group-hover/folder:text-foreground" aria-hidden /> : <ChevronRight className="size-3.5 shrink-0 text-muted-foreground group-hover/folder:text-foreground" aria-hidden />}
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
                    onClick={() => {
                      setPicked(row.file.path);
                      setDrafting(null);
                    }}
                    title={row.file.path}
                    className={cn("flex w-full items-center gap-1.5 py-1 pr-3 text-left text-[12px] hover:bg-muted", row.file === selected && "bg-muted font-medium")}
                    style={{ paddingLeft: tree ? PAD + row.depth * INDENT + CHEVRON : PAD }}
                  >
                    <FileIcon kind={row.file.kind} />
                    <span className={cn("min-w-0 flex-1 truncate", row.file.status === "deleted" && "line-through decoration-muted-foreground/60")}>{tree ? baseName(row.file.path) : row.file.path}</span>
                    {counts.get(row.file.path) ? (
                      <span className="flex items-center gap-0.5 text-[10px] text-muted-foreground" aria-label={translate("mergeRequestFiles.threads", { value: counts.get(row.file.path) })}>
                        <MessageSquare className="size-3" />
                        {counts.get(row.file.path)}
                      </span>
                    ) : null}
                    <StatusLetter status={row.file.status} />
                  </button>
                </li>
              ),
            )}
          </ul>
        </div>
        <PaneResizer size={filesSize} label={t("mergeRequestFiles.resizeFileList")} />
      </div>
      {selected && (
        <div className="flex min-w-0 flex-1 flex-col">
          {outdated.length > 0 && (
            <details className="shrink-0 border-b border-border px-4 py-2 text-[12px]">
              <summary className="cursor-pointer text-muted-foreground">
                {t("mergeRequestFiles.outdated", { count: outdated.length })}
              </summary>
              <div className="mt-2 max-h-60 space-y-2 overflow-auto">
                {outdated.map((t) => (
                  <ThreadCard key={t.id} thread={t} busy={busy} onReply={(body) => onReply(t.id, body)} onResolve={(r) => onResolve(t.id, r)} />
                ))}
              </div>
            </details>
          )}
          {selected.old?.binary || selected.new?.binary ? (
            <p className="shrink-0 border-b border-border px-4 py-1.5 text-[11px] text-muted-foreground">{t("mergeRequestFiles.binaryFilesTakeCommentsIn")}</p>
          ) : null}
          <div className="min-h-0 flex-1">
            <DiffViewer root={root} diff={selected} layout={layout} onLayout={setLayout} comments={comments} />
          </div>
        </div>
      )}
    </div>
  );
}

function Centered({ children }: { children: ReactNode }) {
  return <div className="flex h-full items-center justify-center gap-2 p-6 text-center text-xs text-muted-foreground">{children}</div>;
}
