import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Boxes, CircleArrowUp, Files, FolderOpen, History, Loader2, Pencil, Pin, Plus, RefreshCw, Trash2, Zap } from "lucide-react";
import { desktop, type External, type ExternalFiles, type ExternalResult, type NewExternal, type Repo } from "@/api/desktop";
import { ExternalDialog, type DialogMode } from "@/components/externals/ExternalDialog";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/confirm";
import type { Notify } from "@/hooks/useLocks";
import { declaredIn, needsAttention } from "@/lib/externals";
import { shortId } from "@/lib/history";
import { useSimple } from "@/lib/mode";
import { cn, errorMessage } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

export const externalsKey = (root: string) => ["externals", root];
export const externalsStatusKey = (root: string) => ["externals-status", root];

// Not checked out (or not readable), so there is no nested clone to open.
const UNOPENABLE = new Set(["missing", "optional", "outside sparse", "no access"]);

const stateLabels: Record<string, () => string> = {
  ok: () => translate("externalsPanel.stateOk"),
  missing: () => translate("externalsPanel.stateMissing"),
  moved: () => translate("externalsPanel.stateMoved"),
  modified: () => translate("externalsPanel.stateModified"),
  "not pinned": () => translate("externalsPanel.stateNotPinned"),
  optional: () => translate("externalsPanel.stateOptional"),
  "out of date": () => translate("externalsPanel.stateOutOfDate"),
  "outside sparse": () => translate("externalsPanel.stateOutsideSparse"),
  "no access": () => translate("externalsPanel.stateNoAccess"),
  error: () => translate("externalsPanel.stateError"),
};

export const stateLabel = (state: string): string => stateLabels[state]?.() ?? state;

const stateTone = (state: string): string => {
  if (state === "ok") return "bg-success/15 text-success";
  if (state === "error" || state === "no access") return "bg-danger-soft text-danger";
  if (state === "optional" || state === "outside sparse") return "bg-muted text-muted-foreground";
  return "bg-warning/20 text-warning";
};

// canOpen: the nested copy exists on disk as its own clone.
export const canOpen = (e: External): boolean => !!e.checkedOut && !UNOPENABLE.has(e.state);

// canPin: the nested copy sits on a commit the entry does not pin yet
// (moved, a floating or tag-only entry, or no pin at all).
export const canPin = (e: External): boolean => canOpen(e) && e.checkedOut !== e.commit;

// canBump: a pinned entry that names the branch bump moves along.
export const canBump = (e: External): boolean => !!e.branch && !e.float && !!e.commit;

// States where a plain sync leaves the nested copy alone or is refused over
// its local changes; Force sync overwrites them.
const FORCEABLE = new Set(["modified", "moved", "out of date", "error"]);

// canForce: a checked-out copy a plain sync would not bring to its pin.
export const canForce = (e: External): boolean => canOpen(e) && FORCEABLE.has(e.state);

// fileRows flattens a nested copy's file status into (code, path) rows,
// conflicts first.
export function fileRows(f: ExternalFiles): { code: string; path: string }[] {
  const groups: [string, string[]][] = [
    ["C", f.conflicts],
    ["A", f.staged],
    ["M", f.modified],
    ["D", f.deleted],
    ["!", f.missing],
    ["?", f.untracked],
  ];
  return groups.flatMap(([code, paths]) => paths.map((path) => ({ code, path })));
}

// describeRemove is the notice after RemoveExternal: the line is gone in
// both cases; "kept" means the nested copy stayed on disk.
export function describeRemove(r: ExternalResult, path: string): string {
  const p = r.path || path;
  if (r.action === "kept") return r.detail ? translate("externalsPanel.removedKeptWhy", { path: p, detail: r.detail }) : translate("externalsPanel.removedKept", { path: p });
  return translate("externalsPanel.removed", { path: p });
}

// externalRoot joins the clone root and an external's mount path, dropping
// trailing separators of the root (a loop, not a regex: no backtracking).
export const externalRoot = (root: string, path: string): string => {
  let end = root.length;
  while (end > 0 && (root[end - 1] === "/" || root[end - 1] === "\\")) end--;
  return `${root.slice(0, end)}/${path}`;
};

type ExternalsViewProps = {
  root: string;
  // parentUrl is the clone's URL; relative external URLs resolve against it.
  parentUrl: string;
  busy: boolean;
  notify: Notify;
  // refresh changes whenever the clone's status was re-read.
  refresh?: number;
  onSync?: (paths: string[], force?: boolean) => void;
  onAdd?: (input: NewExternal) => void;
  // onEdit rewrites an external in place (Edit and Change version).
  onEdit?: (input: NewExternal) => void;
  onBump?: (paths: string[]) => void;
  onOpenRepo?: (repo: Repo) => void;
};

type Editing = { mode: DialogMode; external?: External };

// ExternalsView is the Externals tab: the nested working copies declared in
// .nipaexternals (docs/EXTERNALS.md 4.8) with path, pin and state, and Add,
// Edit, Change version, Sync, Pin current, Files and Open as repository;
// Force sync, Bump and Remove in advanced mode only. Without externals it
// explains them and offers Add.
export function ExternalsView({ root, parentUrl, busy, notify, refresh, onSync, onAdd, onEdit, onBump, onOpenRepo }: ExternalsViewProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const simple = useSimple();
  const [editing, setEditing] = useState<Editing | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);
  const [keepFiles, setKeepFiles] = useState(false);
  const [forcing, setForcing] = useState<string | null>(null);
  const [shown, setShown] = useState<string[]>([]);
  const list = useQuery({ queryKey: externalsKey(root), queryFn: () => desktop.externals(root) });
  // A row's files stay shown only while its copy can be opened: one that
  // went missing has no Files toggle left to collapse it.
  const openShown = shown.filter((p) => list.data?.externals.some((e) => e.path === p && canOpen(e)));
  const files = useQuery({ queryKey: externalsStatusKey(root), queryFn: () => desktop.externalsStatus(root), enabled: openShown.length > 0 });
  // refresh follows the parent's status poll: it re-reads the cheap list
  // only. The file status hashes every external, so it is read again only
  // when the list itself changed (an operation, a pin, a removal: the query
  // keeps the same data object when nothing did) or when a row is opened.
  const seen = useRef(refresh);
  useEffect(() => {
    if (refresh === seen.current) return;
    seen.current = refresh;
    void queryClient.invalidateQueries({ queryKey: externalsKey(root) });
  }, [refresh, root, queryClient]);
  const seenList = useRef(list.data);
  useEffect(() => {
    if (list.data === seenList.current) return;
    const first = seenList.current === undefined;
    seenList.current = list.data;
    if (!first) void queryClient.invalidateQueries({ queryKey: externalsStatusKey(root) });
  }, [list.data, root, queryClient]);
  const remove = useMutation({
    mutationFn: ({ path, keep }: { path: string; keep: boolean }) => desktop.removeExternal(root, path, keep),
    onSuccess: (result, { path }) => {
      void queryClient.invalidateQueries({ queryKey: externalsKey(root) });
      void queryClient.invalidateQueries({ queryKey: ["changes", root] });
      setShown((s) => s.filter((p) => p !== path));
      notify(describeRemove(result, path), "success");
    },
    onError: (err, { path }) => notify(translate("externalsPanel.removeFailed", { path, error: errorMessage(err) })),
  });
  const pin = useMutation({
    mutationFn: (path: string) => desktop.pinExternals(root, [path]),
    onSuccess: (outcome, path) => {
      void queryClient.invalidateQueries({ queryKey: externalsKey(root) });
      void queryClient.invalidateQueries({ queryKey: ["changes", root] });
      const r = outcome.results.find((x) => x.path === path) ?? outcome.results[0];
      if (r?.error || outcome.failed > 0) return notify(translate("externalsPanel.pinFailed", { path, error: r?.error || outcome.error || "" }));
      const commit = shortId(r?.commit ?? "");
      if (r?.action === "already pinned") return notify(translate("externalsPanel.alreadyPinned", { path, commit }), "success");
      notify(translate("externalsPanel.pinned", { path, commit }), "success");
    },
    onError: (err, path) => notify(translate("externalsPanel.pinFailed", { path, error: errorMessage(err) })),
  });
  const openRepo = useMutation({
    mutationFn: (path: string) => desktop.addRepo(externalRoot(root, path)),
    onSuccess: (repo) => {
      void queryClient.invalidateQueries({ queryKey: ["repos"] });
      onOpenRepo?.(repo);
    },
    onError: (err, path) => notify(translate("externalsPanel.couldNotOpen", { path, error: errorMessage(err) })),
  });

  const externals = list.data?.externals ?? [];
  const advanced = !simple;
  const dialogs = (
    <>
      {editing && (
        <ExternalDialog
          mode={editing.mode}
          parentUrl={parentUrl}
          external={editing.external}
          busy={busy}
          onCancel={() => setEditing(null)}
          onSubmit={(input) => {
            setEditing(null);
            (editing.mode === "add" ? onAdd : onEdit)?.(input);
          }}
        />
      )}
      {removing && (
        <ConfirmDialog
          title={translate("externalsPanel.removeTitle", { path: removing })}
          message={t("externalsPanel.removeMessage")}
          confirmLabel={t("externalsPanel.remove")}
          onCancel={() => setRemoving(null)}
          onConfirm={() => {
            remove.mutate({ path: removing, keep: keepFiles });
            setRemoving(null);
          }}
        >
          <label className="flex items-center gap-2 text-[12px]">
            <input type="checkbox" checked={keepFiles} onChange={(e) => setKeepFiles(e.target.checked)} />
            {t("externalsPanel.keepFiles")}
          </label>
        </ConfirmDialog>
      )}
      {forcing !== null && onSync && (
        <ConfirmDialog
          title={translate("externalsPanel.forceTitle", { path: forcing })}
          message={t("externalsPanel.forceMessage")}
          confirmLabel={t("externalsPanel.forceConfirm")}
          onCancel={() => setForcing(null)}
          onConfirm={() => {
            onSync([forcing], true);
            setForcing(null);
          }}
        />
      )}
    </>
  );
  const working = busy || pin.isPending || openRepo.isPending || remove.isPending;
  const addButton = onAdd && (
    <Button size="sm" variant="ghost" disabled={working} onClick={() => setEditing({ mode: "add" })} title={t("externalsPanel.addTitle")}>
      <Plus />
      {t("externalsPanel.add")}
    </Button>
  );
  if (list.isPending) {
    return (
      <p className="flex items-center gap-2 p-5 text-[12px] text-muted-foreground">
        <Loader2 className="size-4 animate-spin" />
        {t("externalsView.loading")}
      </p>
    );
  }
  if (list.isError) {
    return (
      <div role="alert" className="m-5 space-y-2 text-[12px]">
        <p className="text-danger">{translate("externalsView.listFailed", { error: errorMessage(list.error) })}</p>
        <Button size="sm" onClick={() => void list.refetch()}>
          <RefreshCw />
          {t("externalsView.retry")}
        </Button>
      </div>
    );
  }
  const warnings = list.data.warnings;
  if (externals.length === 0) {
    return (
      <section aria-label={t("externalsPanel.externals")} className="flex h-full flex-col items-center justify-center gap-3 p-8 text-center">
        <Boxes className="size-8 text-muted-foreground" />
        <h2 className="text-sm font-semibold">{t("externalsView.emptyTitle")}</h2>
        <p className="max-w-md text-[12px] text-muted-foreground">{t("externalsView.emptyText")}</p>
        {warnings.map((w) => (
          <p key={w} className="text-[11px] text-warning">
            {w}
          </p>
        ))}
        {onAdd && (
          <Button size="sm" variant="primary" disabled={working} onClick={() => setEditing({ mode: "add" })}>
            <Plus />
            {t("externalsView.addFirst")}
          </Button>
        )}
        {dialogs}
      </section>
    );
  }
  const attention = externals.filter(needsAttention).length;
  // Only entries of this working copy's .nipaexternals can be edited here.
  const own = (e: External) => !declaredIn(e, externals);
  const bumpable = externals.some((e) => own(e) && canBump(e));
  const toggleFiles = (path: string) => {
    if (shown.includes(path)) return setShown(shown.filter((p) => p !== path));
    // Opening a row reads the files afresh (the status is never polled).
    void queryClient.invalidateQueries({ queryKey: externalsStatusKey(root) });
    setShown([...shown, path]);
  };
  return (
    <section aria-label={t("externalsPanel.externals")} className="flex h-full flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b border-border px-4 py-1.5">
        <span className="flex min-w-0 flex-1 items-center gap-2 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
          <Boxes className="size-3.5" />
          <span>
            {t("externalsPanel.externals")} <span className="font-normal">({externals.length})</span>
          </span>
          {attention > 0 && <span className="rounded-full bg-warning/20 px-1.5 text-[10px] font-normal normal-case tracking-normal text-warning">{t("externalsPanel.needAttention", { count: attention })}</span>}
        </span>
        {addButton}
        {onBump && advanced && bumpable && (
          <Button size="sm" variant="ghost" disabled={working} onClick={() => onBump([])} title={t("externalsPanel.bumpAllTitle")}>
            <CircleArrowUp />
            {t("externalsPanel.bumpAll")}
          </Button>
        )}
        {onSync && (
          <Button size="sm" variant="ghost" disabled={working} onClick={() => onSync([])} title={t("externalsPanel.syncAllTitle")}>
            <RefreshCw />
            {t("externalsPanel.syncAll")}
          </Button>
        )}
      </div>
      {dialogs}
      <ul className="min-h-0 flex-1 overflow-y-auto">
        {warnings.map((w) => (
          <li key={w} className="px-4 py-1 text-[11px] text-warning">
            {w}
          </li>
        ))}
        {externals.map((e) => (
          <ExternalRow
            key={e.path}
            external={e}
            busy={working}
            onSync={onSync && own(e) ? () => onSync([e.path]) : undefined}
            onForce={onSync && advanced && own(e) ? () => setForcing(e.path) : undefined}
            declaredIn={declaredIn(e, externals)}
            onBump={onBump && advanced && own(e) ? () => onBump([e.path]) : undefined}
            onEdit={onEdit && own(e) ? () => setEditing({ mode: "edit", external: e }) : undefined}
            onVersion={onEdit && own(e) ? () => setEditing({ mode: "version", external: e }) : undefined}
            onPin={own(e) ? () => pin.mutate(e.path) : undefined}
            onOpen={() => openRepo.mutate(e.path)}
            onRemove={
              onAdd && advanced && own(e)
                ? () => {
                    setKeepFiles(false);
                    setRemoving(e.path);
                  }
                : undefined
            }
            filesShown={openShown.includes(e.path)}
            onToggleFiles={() => toggleFiles(e.path)}
            files={files.data?.externals.find((x) => x.path === e.path)?.files}
            filesLoading={files.isFetching && !files.data}
            filesError={files.isError ? errorMessage(files.error) : undefined}
          />
        ))}
      </ul>
    </section>
  );
}

type ExternalRowProps = {
  external: External;
  busy: boolean;
  onSync?: () => void;
  onForce?: () => void;
  onBump?: () => void;
  onEdit?: () => void;
  onVersion?: () => void;
  onPin?: () => void;
  // declaredIn names the external that declares this one ("" for this
  // working copy's own entries).
  declaredIn: string;
  onOpen: () => void;
  onRemove?: () => void;
  filesShown: boolean;
  onToggleFiles: () => void;
  files?: ExternalFiles;
  filesLoading: boolean;
  filesError?: string;
};

function ExternalRow({ external: e, declaredIn: parent, busy, onSync, onForce, onBump, onEdit, onVersion, onPin, onOpen, onRemove, filesShown, onToggleFiles, files, filesLoading, filesError }: ExternalRowProps) {
  const { t } = useTranslation();
  const at = e.checkedOut ? translate("externalsPanel.at", { commit: shortId(e.checkedOut) }) : t("externalsPanel.notCheckedOut");
  return (
    <li className="border-b border-border text-[12px] last:border-b-0">
      <div className="flex items-center gap-1.5 px-4 py-2">
        <span className="min-w-0 flex-1" title={e.url}>
          <span className="block truncate font-medium">{e.path}</span>
          <span className="block truncate text-[11px] text-muted-foreground">
            {e.pin || t("externalsPanel.noPin")} · {at}
          </span>
          {e.detail && e.state !== "ok" && <span className="block truncate text-[11px] text-muted-foreground" title={e.detail}>{e.detail}</span>}
          {parent && <span className="block truncate text-[11px] text-muted-foreground">{translate("externalsView.nested", { parent })}</span>}
        </span>
        <span className={cn("shrink-0 rounded-full px-1.5 text-[10px]", stateTone(e.state))} title={e.detail || undefined}>
          {stateLabel(e.state)}
        </span>
        {onVersion && (
          <Button size="sm" variant="ghost" disabled={busy} onClick={onVersion} aria-label={translate("externalsView.versionPath", { path: e.path })} title={t("externalsView.versionTitle")}>
            <History />
            {t("externalsView.version")}
          </Button>
        )}
        {onEdit && (
          <Button size="icon" variant="ghost" disabled={busy} onClick={onEdit} aria-label={translate("externalsView.editPath", { path: e.path })} title={t("externalsView.edit")}>
            <Pencil />
          </Button>
        )}
        {onSync && (
          <Button size="icon" variant="ghost" disabled={busy} onClick={onSync} aria-label={translate("externalsPanel.syncPath", { path: e.path })} title={t("externalsPanel.sync")}>
            <RefreshCw />
          </Button>
        )}
        {onForce && canForce(e) && (
          <Button size="icon" variant="ghost" disabled={busy} onClick={onForce} aria-label={translate("externalsPanel.forcePath", { path: e.path })} title={t("externalsPanel.force")}>
            <Zap />
          </Button>
        )}
        {onBump && canBump(e) && (
          <Button size="icon" variant="ghost" disabled={busy} onClick={onBump} aria-label={translate("externalsPanel.bumpPath", { path: e.path, branch: e.branch })} title={t("externalsPanel.bump")}>
            <CircleArrowUp />
          </Button>
        )}
        {onPin && canPin(e) && (
          <Button size="icon" variant="ghost" disabled={busy} onClick={onPin} aria-label={translate("externalsPanel.pinPath", { path: e.path })} title={t("externalsPanel.pinCurrent")}>
            <Pin />
          </Button>
        )}
        {canOpen(e) && (
          <Button size="icon" variant="ghost" aria-pressed={filesShown} onClick={onToggleFiles} aria-label={translate("externalsPanel.filesPath", { path: e.path })} title={t("externalsPanel.files")} className={cn(filesShown && "bg-muted")}>
            <Files />
          </Button>
        )}
        {canOpen(e) && (
          <Button size="icon" variant="ghost" disabled={busy} onClick={onOpen} aria-label={translate("externalsPanel.openPath", { path: e.path })} title={t("externalsPanel.open")}>
            <FolderOpen />
          </Button>
        )}
        {onRemove && (
          <Button size="icon" variant="ghost" disabled={busy} onClick={onRemove} aria-label={translate("externalsPanel.removePath", { path: e.path })} title={t("externalsPanel.remove")} className="hover:text-danger">
            <Trash2 />
          </Button>
        )}
      </div>
      {filesShown && <ExternalFileList path={e.path} files={files} loading={filesLoading} error={filesError} />}
    </li>
  );
}

const codeTone: Record<string, string> = { C: "text-danger", A: "text-success", M: "text-warning", D: "text-danger", "!": "text-danger", "?": "text-muted-foreground" };

// ExternalFileList is the nested copy's file status under its row.
function ExternalFileList({ path, files, loading, error }: { path: string; files?: ExternalFiles; loading: boolean; error?: string }) {
  const { t } = useTranslation();
  let body;
  if (error) body = <p className="text-danger">{translate("externalsPanel.filesFailed", { error })}</p>;
  else if (!loading && !files) body = <p className="text-muted-foreground">{t("externalsPanel.noFileStatus")}</p>;
  else if (loading || !files)
    body = (
      <p className="flex items-center gap-1.5 text-muted-foreground">
        <Loader2 className="size-3 animate-spin" />
        {t("externalsPanel.readingFiles")}
      </p>
    );
  else {
    const rows = fileRows(files);
    body =
      rows.length === 0 ? (
        <p className="text-muted-foreground">{t("externalsPanel.noLocalChanges")}</p>
      ) : (
        <ul>
          {rows.map((r) => (
            <li key={`${r.code}:${r.path}`} className="flex gap-2 font-mono">
              <span className={cn("w-3 shrink-0 text-center", codeTone[r.code])}>{r.code}</span>
              <span className="min-w-0 truncate" title={r.path}>
                {r.path}
              </span>
            </li>
          ))}
        </ul>
      );
  }
  return (
    <div role="group" aria-label={translate("externalsPanel.filesOf", { path })} className="max-h-60 overflow-y-auto bg-background/40 px-4 pb-2 pl-7 text-[11px]">
      {body}
    </div>
  );
}
