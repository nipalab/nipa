import { useState, type ReactNode } from "react";
import { useSimple } from "@/lib/mode";
import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, GitBranchPlus, Loader2, Tag as TagIcon, Undo2 } from "lucide-react";
import { desktop, type Commit, type FileDiff, type Tag } from "@/api/desktop";
import { DiffViewer } from "@/components/changes/DiffViewer";
import { RevisionFileList } from "@/components/changes/RevisionFileList";
import type { DiffLayout } from "@/components/changes/TextDiff";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ImportedBadge } from "@/components/history/ImportedBadge";
import { IssueChips } from "@/components/issues/IssueChips";
import { commitBody, commitTitle, shortId } from "@/lib/history";
import { timeAgo } from "@/lib/time";
import { errorMessage, readSetting, writeSetting } from "@/lib/utils";
import { PaneResizer } from "@/components/ui/resize-handle";
import { useResizableWidth } from "@/hooks/useResizableWidth";
import { useMaintenance } from "@/hooks/useMaintenance";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

const LAYOUT_KEY = "nipa.diffLayout";

export type CommitActions = {
  // An action left out hides its button.
  onRevert?: (commit: Commit) => void;
  onTag?: (commit: Commit) => void;
  onBranch?: (commit: Commit) => void;
  onSelectCommit: (id: string) => void;
  // canSelectCommit limits which parents are links; the rest are plain text.
  canSelectCommit?: (id: string) => boolean;
  revertBlocked?: string;
};

type CommitDetailProps = CommitActions & { root: string; commit: Commit; tags?: Tag[]; focusPath?: string; busy?: boolean };

export function CommitDetail({ root, commit, tags = [], focusPath = "", busy = false, revertBlocked, onRevert, onTag, onBranch, onSelectCommit, canSelectCommit }: CommitDetailProps) {
  const { t } = useTranslation();
  const filesSize = useResizableWidth("commit-files", { initial: 256, min: 160, max: 560 });
  const files = useQuery({
    queryKey: ["commit", root, commit.id, "files"],
    queryFn: () => desktop.commitFiles(root, commit.id, commit.parents[0] ?? ""),
    staleTime: Infinity,
  });
  const [picked, setPicked] = useState<{ commit: string; path: string } | null>(null);
  const [layout, setLayoutState] = useState<DiffLayout>(() => (readSetting(LAYOUT_KEY) === "split" ? "split" : "unified"));
  const setLayout = (next: DiffLayout) => {
    setLayoutState(next);
    writeSetting(LAYOUT_KEY, next);
  };

  const list = files.data ?? [];
  const wanted = picked?.commit === commit.id ? picked.path : focusPath;
  const selected: FileDiff | undefined = list.find((f) => f.path === wanted || f.oldPath === wanted) ?? list[0];
  const body = commitBody(commit.message);
  const simple = useSimple();
  const merge = commit.parents.length > 1;
  const { writes } = useMaintenance();
  const blocked = writes ?? revertBlocked ?? (merge ? translate("commitDetail.revertingAMergeCommitIs") : undefined);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <header className="shrink-0 space-y-2 border-b border-border px-4 py-3">
        <div className="flex items-start gap-2">
          <h2 className="min-w-0 flex-1 select-text break-words text-sm font-semibold">{commitTitle(commit.message)}</h2>
          {!simple && (
            <>
              {onBranch && (
                <Button size="sm" onClick={() => onBranch(commit)} disabled={busy || !!writes} title={writes ?? t("commitDetail.createABranchStartingAt")}>
                  <GitBranchPlus />
                  {t("commitDetail.branch")}
                </Button>
              )}
              {onTag && (
                <Button size="sm" onClick={() => onTag(commit)} disabled={busy || !!writes} title={writes ?? t("commitDetail.tagThisCommitAsA")}>
                  <TagIcon />
                  {t("commitDetail.tag")}
                </Button>
              )}
              {onRevert && (
                <Button size="sm" onClick={() => onRevert(commit)} disabled={busy || !!blocked} title={blocked ?? translate("commitDetail.undoThisCommitWithA")}>
                  <Undo2 />
                  {t("commitDetail.revert")}
                </Button>
              )}
            </>
          )}
        </div>
        {body && <p className="max-h-24 select-text overflow-auto whitespace-pre-wrap text-[12px] text-muted-foreground">{body}</p>}
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
          <span className="font-medium text-foreground" title={commit.email}>
            {commit.author || commit.email || translate("commitDetail.unknownAuthor")}
          </span>
          <span title={commit.date}>{timeAgo(commit.date)}</span>
          <span className="select-text font-mono" title={commit.hash}>
            {shortId(commit.id)}
          </span>
          <ImportedBadge origin={commit.origin} copy />
          <IssueChips issues={commit.issues} root={root} />
          {commit.parents.map((p, i) => {
            const label = `${i === 0 ? "parent" : "merged"} ${shortId(p)}`;
            const title = i === 0 ? translate("commitDetail.firstParent") : translate("commitDetail.mergedParent");
            return !canSelectCommit || canSelectCommit(p) ? (
              <button key={p} type="button" className="font-mono hover:text-foreground hover:underline" onClick={() => onSelectCommit(p)} title={title}>
                {label}
              </button>
            ) : (
              <span key={p} className="select-text font-mono" title={title}>
                {label}
              </span>
            );
          })}
          {tags.map((t) => (
            <Badge key={t.name} title={t.message || undefined}>
              <TagIcon />
              {t.name}
            </Badge>
          ))}
        </div>
      </header>
      {files.isPending ? (
        <Centered>
          <Loader2 className="size-4 animate-spin" /> {t("commitDetail.loadingChangedFiles")}
        </Centered>
      ) : files.isError ? (
        <Centered>
          <AlertTriangle className="size-4 text-danger" /> {errorMessage(files.error)}
        </Centered>
      ) : list.length === 0 ? (
        <Centered>{t("commitDetail.thisCommitChangedNoFiles")}</Centered>
      ) : (
        <div className="flex min-h-0 flex-1">
          <div className="relative shrink-0" ref={filesSize.ref} style={{ width: filesSize.width }}>
            <RevisionFileList key={commit.id} files={list} selected={selected} label={t("commitDetail.changedFiles")} onSelect={(f) => setPicked({ commit: commit.id, path: f.path })} />
            <PaneResizer size={filesSize} label={t("commitDetail.resizeFileList")} />
          </div>
          <div className="min-w-0 flex-1">{selected && <DiffViewer root={root} diff={selected} layout={layout} onLayout={setLayout} />}</div>
        </div>
      )}
    </div>
  );
}

function Centered({ children }: { children: ReactNode }) {
  return <div className="flex flex-1 items-center justify-center gap-2 p-6 text-center text-xs text-muted-foreground">{children}</div>;
}
