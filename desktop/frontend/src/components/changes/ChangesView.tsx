import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, Archive, CheckCircle2, ChevronDown, ChevronRight, FileDiff as FileDiffIcon, GitCommitHorizontal, Loader2, Tag, X } from "lucide-react";
import { desktop, type ChangeSet, type FileChange, type FileDiff, type FileLockState, type MetaWarning, type Shelf, type ShelveInput } from "@/api/desktop";
import { CommitBox, type LockIssue } from "@/components/changes/CommitBox";
import { DiffViewer } from "@/components/changes/DiffViewer";
import { EndingsNotice } from "@/components/changes/EndingsNotice";
import { FileList, type IgnoreRequest, type Selection } from "@/components/changes/FileList";
import { ViewToggle } from "@/components/changes/ViewToggle";
import type { DiffLayout } from "@/components/changes/TextDiff";
import { ReferrerNote, useStageGuard } from "@/components/changes/DeleteSafety";
import { GitignoreOffer } from "@/components/changes/GitignoreOffer";
import { ShelveDialog } from "@/components/changes/ShelveDialog";
import { ShelvesPanel, type ShelfPick } from "@/components/changes/ShelvesPanel";
import { ExternalsNotice } from "@/components/externals/ExternalsNotice";
import { externalsKey } from "@/components/externals/ExternalsView";
import { Button } from "@/components/ui/button";
import { InsightPanel } from "@/components/files/AssetInsight";
import { ConfirmDialog } from "@/components/ui/confirm";
import { lockStateMap, useLockActions, useLockStatus, type Notify } from "@/hooks/useLocks";
import { useSimple } from "@/lib/mode";
import { useMaintenance } from "@/hooks/useMaintenance";
import { coversAny, stagedEndings, type StagedEndings } from "@/lib/endingReport";
import { usePushChecks } from "@/hooks/usePushChecks";
import { useLLMSettings } from "@/hooks/useGenerate";
import type { OpState } from "@/hooks/useRepoOperation";
import { errorMessage, readSetting, writeSetting } from "@/lib/utils";
import { PaneResizer } from "@/components/ui/resize-handle";
import { useResizableWidth } from "@/hooks/useResizableWidth";
import { useShortcuts } from "@/hooks/useShortcuts";
import { usePersistedState } from "@/hooks/usePersistedState";
import { repoSetting } from "@/lib/settings";
import { useTranslation } from "react-i18next";
import { plural, translate } from "@/i18n";
import { withAbort } from "@/lib/abort";
import { flattenRows, nextFile } from "@/lib/changeTree";
import type { LineSelection } from "@/lib/diff";
import { detachedOf, headIsAt, viewingDetached } from "@/lib/detached";
import { setChangesView, useChangesView } from "@/lib/changesView";

const LAYOUT_KEY = "nipa.diffLayout";
const POLL_MS = 30_000;

type ChangesViewProps = {
  root: string;
  op: OpState | null;
  message: string;
  onMessage: (message: string) => void;
  onPush: (message: string) => void;
  onShelve?: (input: Partial<ShelveInput>) => void;
  onApplyShelf?: (shelf: Shelf, keep: boolean) => void;
  onCancelOp: () => void;
  onError: (message: string) => void;
  notify: Notify;
  onOpenFile?: (path: string) => void;
  focusMessage?: number;
  // onShowExternals opens the Externals tab (from the attention notice).
  onShowExternals?: () => void;
};

const isStringList = (v: unknown): v is string[] => Array.isArray(v) && v.every((k) => typeof k === "string");

const isSelection = (v: unknown): v is Selection | null =>
  v === null || (!!v && typeof v === "object" && typeof (v as Selection).path === "string" && typeof (v as Selection).staged === "boolean");

function firstFile(c: ChangeSet): Selection | null {
  if (c.staged.length > 0) return { path: c.staged[0].path, staged: true };
  if (c.unstaged.length > 0) return { path: c.unstaged[0].path, staged: false };
  return null;
}

function stillListed(c: ChangeSet, sel: Selection | null): Selection | null {
  if (!sel) return null;
  const list = sel.staged ? c.staged : c.unstaged;
  if (list.some((f) => f.path === sel.path)) return sel;
  const other = sel.staged ? c.unstaged : c.staged;
  return other.some((f) => f.path === sel.path) ? { path: sel.path, staged: !sel.staged } : null;
}

export function ChangesView({ root, op, message, onMessage, onPush, onShelve, onApplyShelf, onCancelOp, onError, notify, onOpenFile, focusMessage, onShowExternals }: ChangesViewProps) {
  const { t } = useTranslation();
  const maintenance = useMaintenance();
  const simple = useSimple();
  const listSize = useResizableWidth("changes", { initial: 320, min: 220, max: 640 });
  const queryClient = useQueryClient();
  const [picked, setPicked] = usePersistedState<Selection | null>(repoSetting(root, "changes.selected"), null, { valid: isSelection });
  const [discarding, setDiscarding] = useState<FileChange | null>(null);
  const [shelving, setShelving] = useState<string[] | null>(null);
  const [ignoring, setIgnoring] = useState(false);
  const [shelfPick, setShelfPick] = useState<ShelfPick | null>(null);
  const pickFile = (sel: Selection) => {
    setShelfPick(null);
    setPicked(sel);
  };
  const viewMode = useChangesView();
  const [collapsedKeys, setCollapsedKeys] = usePersistedState<string[]>(repoSetting(root, "changes.collapsed"), [], { valid: isStringList });
  const collapsed = useMemo(() => new Set(collapsedKeys), [collapsedKeys]);
  const toggleFolder = (key: string) => setCollapsedKeys((prev) => (prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key]));
  const [layout, setLayoutState] = useState<DiffLayout>(() => (readSetting(LAYOUT_KEY) === "split" ? "split" : "unified"));

  const changes = useQuery({ queryKey: ["changes", root], queryFn: () => desktop.changes(root), refetchInterval: POLL_MS });

  useEffect(
    () =>
      desktop.onRepoChanged((change) => {
        if (change.root !== root) return;
        void queryClient.invalidateQueries({ queryKey: ["changes", root] });
        void queryClient.invalidateQueries({ queryKey: ["locks", root] });
        void queryClient.invalidateQueries({ queryKey: externalsKey(root) });
        const paths = change.paths ?? [];
        if (paths.length === 0) void queryClient.invalidateQueries({ queryKey: ["diff", root] });
        for (const path of paths) void queryClient.invalidateQueries({ queryKey: ["diff", root, path] });
      }),
    [root, queryClient],
  );

  const applyChanges = {
    onSuccess: (next: ChangeSet) => {
      queryClient.setQueryData(["changes", root], next);
      void queryClient.invalidateQueries({ queryKey: ["diff", root] });
      void queryClient.invalidateQueries({ queryKey: ["locks", root] });
    },
    onError: (err: unknown) => onError(errorMessage(err)),
  };
  const [endings, setEndings] = useState<StagedEndings>();
  const stage = useMutation({
    mutationFn: (paths: string[]) => desktop.stage(root, paths),
    ...applyChanges,
    // The stage checks its files anew, so what an earlier one said about any of
    // them is void. A stage of other files leaves an unread warning alone.
    onMutate: (paths) => setEndings((cur) => (cur && coversAny(paths, cur.files) ? undefined : cur)),
    onSuccess: async (next: ChangeSet) => {
      // A status read before the stage would look like the files were unstaged.
      await queryClient.cancelQueries({ queryKey: ["changes", root] });
      applyChanges.onSuccess(next);
      if (next.lineEndings) setEndings(stagedEndings(next.lineEndings, next.staged.map((f) => f.path)));
    },
  });
  const unstage = useMutation({ mutationFn: (paths: string[]) => desktop.unstage(root, paths), ...applyChanges });
  const discard = useMutation({ mutationFn: (paths: string[]) => desktop.discard(root, paths), ...applyChanges });
  const undoLines = useMutation({
    mutationFn: ({ undoId }: { undoId: string; path: string }) => desktop.undoDiscardLines(root, undoId),
    ...applyChanges,
    onSuccess: (next: ChangeSet, { path }) => {
      applyChanges.onSuccess(next);
      notify(translate("changesView.linesBack", { path }), "success");
    },
  });
  const discardPart = useMutation({
    mutationFn: ({ path, hash, part }: { path: string; hash: string; part: LineSelection | { object: string; property: string } }) =>
      "property" in part ? desktop.discardProperty(root, { path, hash, ...part }) : desktop.discardLines(root, { path, hash, ...part }),
    onSuccess: ({ changes: next, undoId }, { path }) => {
      applyChanges.onSuccess(next);
      notify(translate("changesView.linesDiscarded", { path }), "success", { label: translate("changesView.undo"), run: () => undoLines.mutate({ undoId, path }) });
    },
    // The usual failure is a file saved since its diff was read: show it anew.
    onError: (err, { path }) => {
      onError(errorMessage(err));
      void queryClient.invalidateQueries({ queryKey: ["diff", root, path] });
    },
  });

  const data = changes.data;
  useEffect(() => {
    if (!data || !endings) return;
    const staged = new Set(data.staged.map((f) => f.path));
    // Dropped for good, not hidden: the file may come back fixed.
    if (endings.files.some((p) => !staged.has(p))) setEndings(undefined);
  }, [data, endings]);
  const stageGuard = useStageGuard(root, data, (paths) => stage.mutate(paths), onError);
  const meta = useQuery({
    queryKey: ["meta", root, changes.dataUpdatedAt],
    queryFn: () => desktop.metaWarnings(root),
    enabled: !!data && data.staged.length + data.unstaged.length > 0,
    placeholderData: (prev) => prev,
  });
  const warnings = useMemo(() => {
    const map = new Map<string, string>();
    for (const w of meta.data ?? []) {
      for (const p of [w.path, w.related]) if (!map.has(p)) map.set(p, translate("changesView.text", { path: w.path, message: w.message }));
    }
    return map;
  }, [meta.data]);
  const stagedPaths = useMemo(() => (data?.staged ?? []).map((f) => f.path), [data]);
  const pushChecks = usePushChecks(root, stagedPaths);
  const llm = useLLMSettings();
  const lockStatus = useLockStatus(root);
  const lockStates = useMemo(() => lockStateMap(lockStatus.data), [lockStatus.data]);
  const { lock } = useLockActions(root, notify);
  const lockBranch = lockStatus.data?.branch ?? "";
  const lockPaths = (paths: string[]) => lock.mutate({ branch: lockBranch, paths });
  const selected = data ? (stillListed(data, picked) ?? firstFile(data)) : null;
  const rows = useMemo(() => (data ? flattenRows(data, viewMode, collapsed) : []), [data, viewMode, collapsed]);

  const diff = useQuery({
    queryKey: ["diff", root, selected?.path],
    queryFn: ({ signal }) => withAbort(signal, desktop.fileDiff(root, selected!.path)),
    enabled: !!selected && !shelfPick,
  });
  const shelfFiles = useQuery({
    queryKey: ["shelf-files", root, shelfPick?.id],
    queryFn: () => desktop.shelfFiles(root, shelfPick!.id),
    enabled: !!shelfPick,
  });

  const ignorePaths = async (target: IgnoreRequest) => {
    if (ignoring) return;
    setIgnoring(true);
    try {
      const res = await desktop.ignorePaths(root, [{ path: target.path, dir: target.dir }], target.local);
      if (target.unstage.length > 0) {
        const next = await desktop.unstage(root, target.unstage);
        queryClient.setQueryData(["changes", root], next);
      }
      if (res.added > 0) notify(translate(target.local ? "ignoreMenu.addedLocal" : "ignoreMenu.addedShared", { count: res.added }), "success");
      else notify(translate(target.local ? "ignoreMenu.alreadyLocal" : "ignoreMenu.alreadyShared"));
      void queryClient.invalidateQueries({ queryKey: ["changes", root] });
      void queryClient.invalidateQueries({ queryKey: ["diff", root] });
      void queryClient.invalidateQueries({ queryKey: ["locks", root] });
    } catch (err) {
      onError(errorMessage(err));
    } finally {
      setIgnoring(false);
    }
  };

  const working = stage.isPending || unstage.isPending || discard.isPending || discardPart.isPending || undoLines.isPending || ignoring || !!op;
  const step = (by: number) => {
    const next = nextFile(rows, selected, by);
    if (next) pickFile(next);
  };
  const toggle = (sel: Selection) => (sel.staged ? unstage.mutate([sel.path]) : stageGuard.request([sel.path]));
  useShortcuts({
    next: () => step(1),
    previous: () => step(-1),
    stage: () => {
      if (selected && !working) toggle(selected);
    },
  });

  const setLayout = (next: DiffLayout) => {
    writeSetting(LAYOUT_KEY, next);
    setLayoutState(next);
  };

  if (changes.isPending) return <Centered icon={<Loader2 className="size-5 animate-spin text-muted-foreground" />} title={t("changesView.readingWorkingCopy")} />;
  if (changes.isError) {
    return <Centered icon={<AlertTriangle className="size-5 text-danger" />} title={t("changesView.couldNotReadChanges")} detail={errorMessage(changes.error)} />;
  }

  const c = changes.data;
  const busy = working;
  const empty = c.staged.length === 0 && c.unstaged.length === 0;
  const detached = detachedOf(c);
  const blocked = detached ? headIsAt(detached) : maintenance.writes;
  const openConflicts = c.conflicts.filter((p) => !c.resolved.includes(p)).length;
  const lockIssue = stagedLockIssue(c, lockStates, lockPaths, lock.isPending);
  // Parts can be discarded where the whole file can, in a text file that
  // exists on both sides. A diff being read again may have other line numbers.
  const discardOf = (d: FileDiff) => {
    const hash = d.new?.hash;
    if (!selected || selected.staged || d.status !== "modified" || !hash || c.conflicts.includes(d.path)) return undefined;
    return {
      run: (part: LineSelection) => discardPart.mutate({ path: d.path, hash, part }),
      property: (object: string, property: string) => discardPart.mutate({ path: d.path, hash, part: { object, property } }),
      disabled: busy || diff.isFetching,
    };
  };
  const selectFirst = (paths: string[]) => {
    for (const path of paths) {
      const staged = c.staged.some((f) => f.path === path);
      if (staged || c.unstaged.some((f) => f.path === path)) return pickFile({ path, staged });
    }
  };

  return (
    <div className="flex h-full min-h-0">
      <div className="relative flex shrink-0 flex-col border-r border-border" ref={listSize.ref} style={{ width: listSize.width }}>
        {detached && <Banner icon={detached.kind === "commit" ? <GitCommitHorizontal className="size-3.5 text-accent" /> : <Tag className="size-3.5 text-accent" />} text={viewingDetached(detached)} />}
        {openConflicts > 0 && (
          <Banner
            icon={<AlertTriangle className="size-3.5 text-warning" />}
            text={translate("changesView.conflictedFiles", { count: openConflicts })}
          />
        )}
        <GitignoreOffer root={root} notify={notify} />
        {!empty && (meta.data ?? []).length > 0 && (
          <MetaWarnings
            warnings={meta.data!}
            onSelect={(w) => selectFirst([w.path, w.related])}
          />
        )}
        {!empty && (
          <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-2 py-1">
            <ViewToggle mode={viewMode} onMode={setChangesView} />
            {onShelve && (
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => setShelving([])} title={t("changesView.putChangesAsideAndRestore")}>
                <Archive />
                {t("changesView.shelve")}
              </Button>
            )}
          </div>
        )}
        {empty ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center">
            <CheckCircle2 className="size-6 text-success" />
            <p className="text-sm font-medium">{t("changesView.noLocalChanges")}</p>
            <p className="max-w-xs text-xs text-muted-foreground">{t("changesView.emptyHint", { verb: simple ? t("changesView.verbSubmit") : t("changesView.verbPush") })}</p>
          </div>
        ) : (
          <FileList
            changes={c}
            selected={selected}
            busy={busy}
            onSelect={pickFile}
            onToggle={toggle}
            onStage={stageGuard.request}
            onUnstage={(paths) => unstage.mutate(paths)}
            onDiscard={setDiscarding}
            onIgnore={(target) => void ignorePaths(target)}
            warnings={warnings}
            locks={lockStates}
            onLock={lockStatus.data && !maintenance.writes ? (path) => lockPaths([path]) : undefined}
            onShelve={onShelve ? (path) => setShelving([path]) : undefined}
            mode={viewMode}
            collapsed={collapsed}
            onToggleFolder={toggleFolder}
          />
        )}
        <ExternalsNotice externals={c.externals} onShow={onShowExternals} />
        {onApplyShelf && <ShelvesPanel root={root} busy={busy} picked={shelfPick} onPick={setShelfPick} onApply={onApplyShelf} onError={onError} />}
        <EndingsNotice report={endings?.report} staged={c.staged} onSelect={(path) => selectFirst([path])} onDismiss={() => setEndings(undefined)} />
        <CommitBox
          stagedCount={c.staged.length}
          blockedReason={blocked}
          lockIssue={blocked ? undefined : lockIssue}
          checks={blocked ? undefined : pushChecks.data}
          onSelectPath={selectFirst}
          op={op?.op === "push" ? op : null}
          busy={busy}
          message={message}
          onMessage={onMessage}
          onPush={onPush}
          onCancel={onCancelOp}
          onGenerate={llm.data?.configured ? () => desktop.generateCommitMessage(root) : undefined}
          focus={focusMessage}
        />
        <PaneResizer size={listSize} label={t("changesView.resizeFileList")} />
      </div>

      <div className="flex min-w-0 flex-1 flex-col">
        <div className="min-h-0 flex-1">
          {shelfPick ? (
            <ShelfPreview root={root} pick={shelfPick} files={shelfFiles} layout={layout} onLayout={setLayout} onClose={() => setShelfPick(null)} />
          ) : !selected ? (
            <Centered icon={<FileDiffIcon className="size-6 text-muted-foreground" />} title={t("changesView.nothingToCompare")} detail={translate("changesView.selectAChangedFileTo")} />
          ) : diff.isPending ? (
            <Centered icon={<Loader2 className="size-5 animate-spin text-muted-foreground" />} title={t("changesView.loadingDiff")} />
          ) : diff.isError ? (
            <Centered icon={<AlertTriangle className="size-5 text-danger" />} title={t("changesView.couldNotLoadTheDiff")} detail={errorMessage(diff.error)} />
          ) : diff.data ? (
            <DiffViewer root={root} diff={diff.data} layout={layout} onLayout={setLayout} discard={discardOf(diff.data)} />
          ) : (
            <Centered icon={<CheckCircle2 className="size-6 text-success" />} title={t("changesView.noChanges")} detail={translate("changesView.thisFileMatchesTheLast")} />
          )}
        </div>
        {selected && !shelfPick && <InsightPanel key={selected.path} root={root} path={selected.path} onOpenFile={onOpenFile} />}
      </div>

      {discarding && (
        <ConfirmDialog
          title={t("changesView.discardChanges")}
          message={translate("changesView.goesBackToThe", { path: discarding.path })}
          confirmLabel={translate("changesView.discard")}
          onCancel={() => setDiscarding(null)}
          onConfirm={() => {
            discard.mutate([discarding.path]);
            setDiscarding(null);
          }}
        >
          <ReferrerNote root={root} path={discarding.path} enabled={discarding.status === "modified"} />
        </ConfirmDialog>
      )}
      {stageGuard.dialog}
      {shelving && onShelve && (
        <ShelveDialog
          changes={c}
          initial={shelving}
          busy={busy}
          onCancel={() => setShelving(null)}
          onConfirm={(input) => {
            setShelving(null);
            onShelve(input);
          }}
        />
      )}
    </div>
  );
}

type ShelfPreviewProps = {
  root: string;
  pick: ShelfPick;
  files: { isPending: boolean; isError: boolean; error: unknown; data?: FileDiff[] };
  layout: DiffLayout;
  onLayout: (layout: DiffLayout) => void;
  onClose: () => void;
};

function ShelfPreview({ root, pick, files, layout, onLayout, onClose }: ShelfPreviewProps) {
  const { t } = useTranslation();
  const diff = files.data?.find((f) => f.path === pick.path);
  return (
    <div className="flex h-full flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b border-border bg-muted px-3 py-1.5 text-[11px]">
        <Archive className="size-3.5 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate">
          {t("changesView.shelvedVersionOf")} <span className="font-mono">{pick.path}</span>
        </span>
        <button type="button" onClick={onClose} aria-label={t("changesView.closeShelfPreview")} className="text-muted-foreground hover:text-foreground">
          <X className="size-3.5" />
        </button>
      </div>
      <div className="min-h-0 flex-1">
        {files.isPending ? (
          <Centered icon={<Loader2 className="size-5 animate-spin text-muted-foreground" />} title={t("changesView.loadingShelf")} />
        ) : files.isError ? (
          <Centered icon={<AlertTriangle className="size-5 text-danger" />} title={t("changesView.couldNotReadTheShelf")} detail={errorMessage(files.error)} />
        ) : diff ? (
          <DiffViewer root={root} diff={diff} layout={layout} onLayout={onLayout} />
        ) : (
          <Centered icon={<FileDiffIcon className="size-6 text-muted-foreground" />} title={t("changesView.nothingToCompare")} detail={translate("changesView.thisFileIsNotIn")} />
        )}
      </div>
    </div>
  );
}


function stagedLockIssue(c: ChangeSet, states: Map<string, FileLockState>, lockPaths: (paths: string[]) => void, busy: boolean): LockIssue | undefined {
  const staged = c.staged.flatMap((f) => states.get(f.path) ?? []);
  const theirs = staged.filter((s) => s.state === "theirs");
  if (theirs.length > 0) {
    const [first] = theirs;
    const more = theirs.length > 1 ? translate("changesView.more", { value: theirs.length - 1 }) : "";
    return { message: translate("changesView.isLockedBy", { path: first.path, value: first.heldByName || translate("changesView.someoneElse"), more }) };
  }
  const needed = staged.filter((s) => s.state === "needed");
  if (needed.length === 0) return undefined;
  return {
    message: translate("changesView.aLockBeforeYou", { value: plural(needed.length, "stagedFile"), count: needed.length }),
    action: { label: translate("changesView.lock", { value: plural(needed.length, "file") }), onClick: () => lockPaths(needed.map((s) => s.path)), busy },
  };
}

const metaKinds: Record<string, string> = {
  "missing-meta": translate("changesView.missingMeta"),
  "orphan-meta": translate("changesView.orphanMeta"),
  "meta-not-staged": translate("changesView.metaNotStaged"),
  "guid-changed": translate("changesView.gUIDChanged"),
};

function MetaWarnings({ warnings, onSelect }: { warnings: MetaWarning[]; onSelect: (warning: MetaWarning) => void }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(warnings.length <= 3);
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <div className="border-b border-border bg-muted text-[11px]">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-2 px-3 py-2 text-left">
        <AlertTriangle className="size-3.5 shrink-0 text-warning" />
        <span className="flex-1">
          {t("changesView.metaWarnings", { count: warnings.length })}
        </span>
        <Chevron className="size-3.5 text-muted-foreground" />
      </button>
      {open && (
        <ul className="max-h-40 overflow-y-auto px-3 pb-2" aria-label={t("changesView.unityMetaWarnings")}>
          {warnings.map((w) => (
            <li key={`${w.kind}:${w.path}`}>
              <button type="button" onClick={() => onSelect(w)} className="w-full rounded px-1 py-0.5 text-left hover:bg-background" title={w.path}>
                <span className="font-medium text-warning">{metaKinds[w.kind] ?? w.kind}</span> <span className="font-mono">{w.path}</span>
                <span className="block text-muted-foreground">{w.message}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function Banner({ icon, text }: { icon: ReactNode; text: string }) {
  return (
    <div className="flex items-center gap-2 border-b border-border bg-muted px-3 py-2 text-[11px]">
      {icon}
      <span>{text}</span>
    </div>
  );
}

function Centered({ icon, title, detail }: { icon: ReactNode; title: string; detail?: string }) {
  return (
    <div className="flex h-full flex-col items-center justify-center gap-2 p-8 text-center">
      {icon}
      <p className="text-sm font-medium">{title}</p>
      {detail && <p className="max-w-sm select-text text-xs text-muted-foreground">{detail}</p>}
    </div>
  );
}
