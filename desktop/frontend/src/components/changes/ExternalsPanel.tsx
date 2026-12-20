import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Boxes, ChevronDown, ChevronRight, FolderOpen, Pin, RefreshCw } from "lucide-react";
import { desktop, type External, type Repo } from "@/api/desktop";
import { Button } from "@/components/ui/button";
import type { Notify } from "@/hooks/useLocks";
import { shortId } from "@/lib/history";
import { cn, errorMessage, readSetting, writeSetting } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

const OPEN_KEY = "nipa.externals.open";

export const externalsKey = (root: string) => ["externals", root];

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

// externalRoot joins the clone root and an external's mount path, dropping
// trailing separators of the root (a loop, not a regex: no backtracking).
export const externalRoot = (root: string, path: string): string => {
  let end = root.length;
  while (end > 0 && (root[end - 1] === "/" || root[end - 1] === "\\")) end--;
  return `${root.slice(0, end)}/${path}`;
};

type ExternalsPanelProps = {
  root: string;
  busy: boolean;
  notify: Notify;
  // refresh changes whenever the clone's status was re-read.
  refresh?: number;
  onSync?: (paths: string[]) => void;
  onOpenRepo?: (repo: Repo) => void;
};

// ExternalsPanel lists the nested working copies declared in .nipaexternals
// (docs/EXTERNALS.md 4.8): path, pin and state, with Sync, Pin current and
// Open as repository. It renders nothing when the clone has no externals.
export function ExternalsPanel({ root, busy, notify, refresh, onSync, onOpenRepo }: ExternalsPanelProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [open, setOpenState] = useState(() => readSetting(OPEN_KEY) !== "closed");
  const list = useQuery({ queryKey: externalsKey(root), queryFn: () => desktop.externals(root) });
  const seen = useRef(refresh);
  useEffect(() => {
    if (refresh === seen.current) return;
    seen.current = refresh;
    void queryClient.invalidateQueries({ queryKey: externalsKey(root) });
  }, [refresh, root, queryClient]);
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
  if (externals.length === 0) return null;
  const warnings = list.data?.warnings ?? [];
  const attention = externals.filter((e) => e.state !== "ok" && e.state !== "optional" && e.state !== "outside sparse").length;
  const setOpen = (next: boolean) => {
    writeSetting(OPEN_KEY, next ? "open" : "closed");
    setOpenState(next);
  };
  const Chevron = open ? ChevronDown : ChevronRight;
  const working = busy || pin.isPending || openRepo.isPending;
  return (
    <section aria-label={t("externalsPanel.externals")} className="flex max-h-[45%] shrink-0 flex-col border-t border-border">
      <div className="flex shrink-0 items-center gap-2 bg-sidebar pr-2">
        <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex min-w-0 flex-1 items-center gap-2 px-3 py-1.5 text-left text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
          <Chevron className="size-3.5" />
          <Boxes className="size-3.5" />
          <span>
            {t("externalsPanel.externals")} <span className="font-normal">({externals.length})</span>
          </span>
          {attention > 0 && <span className="rounded-full bg-warning/20 px-1.5 text-[10px] font-normal normal-case tracking-normal text-warning">{t("externalsPanel.needAttention", { count: attention })}</span>}
        </button>
        {onSync && (
          <Button size="sm" variant="ghost" disabled={working} onClick={() => onSync([])} title={t("externalsPanel.syncAllTitle")}>
            <RefreshCw />
            {t("externalsPanel.syncAll")}
          </Button>
        )}
      </div>
      {open && (
        <ul className="min-h-0 flex-1 overflow-y-auto">
          {warnings.map((w) => (
            <li key={w} className="px-3 py-1 text-[11px] text-warning">
              {w}
            </li>
          ))}
          {externals.map((e) => (
            <ExternalRow
              key={e.path}
              external={e}
              busy={working}
              onSync={onSync ? () => onSync([e.path]) : undefined}
              onPin={() => pin.mutate(e.path)}
              onOpen={() => openRepo.mutate(e.path)}
            />
          ))}
        </ul>
      )}
    </section>
  );
}

type ExternalRowProps = {
  external: External;
  busy: boolean;
  onSync?: () => void;
  onPin: () => void;
  onOpen: () => void;
};

function ExternalRow({ external: e, busy, onSync, onPin, onOpen }: ExternalRowProps) {
  const { t } = useTranslation();
  const at = e.checkedOut ? translate("externalsPanel.at", { commit: shortId(e.checkedOut) }) : t("externalsPanel.notCheckedOut");
  return (
    <li className="flex items-center gap-1.5 border-b border-border px-3 py-1.5 text-[12px] last:border-b-0">
      <span className="min-w-0 flex-1" title={e.url}>
        <span className="block truncate font-medium">{e.path}</span>
        <span className="block truncate text-[11px] text-muted-foreground">
          {e.pin || t("externalsPanel.noPin")} · {at}
        </span>
        {e.detail && e.state !== "ok" && <span className="block truncate text-[11px] text-muted-foreground" title={e.detail}>{e.detail}</span>}
      </span>
      <span className={cn("shrink-0 rounded-full px-1.5 text-[10px]", stateTone(e.state))} title={e.detail || undefined}>
        {stateLabel(e.state)}
      </span>
      {onSync && (
        <Button size="icon" variant="ghost" disabled={busy} onClick={onSync} aria-label={translate("externalsPanel.syncPath", { path: e.path })} title={t("externalsPanel.sync")}>
          <RefreshCw />
        </Button>
      )}
      {canPin(e) && (
        <Button size="icon" variant="ghost" disabled={busy} onClick={onPin} aria-label={translate("externalsPanel.pinPath", { path: e.path })} title={t("externalsPanel.pinCurrent")}>
          <Pin />
        </Button>
      )}
      {canOpen(e) && (
        <Button size="icon" variant="ghost" disabled={busy} onClick={onOpen} aria-label={translate("externalsPanel.openPath", { path: e.path })} title={t("externalsPanel.open")}>
          <FolderOpen />
        </Button>
      )}
    </li>
  );
}
