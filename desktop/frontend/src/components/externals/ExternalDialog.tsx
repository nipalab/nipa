import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, Link2, Loader2, Search } from "lucide-react";
import { desktop, type External, type NewExternal, type RemoteProject } from "@/api/desktop";
import { SparsePicker } from "@/components/clone/SparsePicker";
import { FolderPicker } from "@/components/externals/FolderPicker";
import { describeVersion, remoteKey, VersionPicker } from "@/components/externals/VersionPicker";
import { Button } from "@/components/ui/button";
import {
  currentVersion,
  defaultVersion,
  externalUrl,
  joinFolder,
  parseRepoUrl,
  resolveExternalUrl,
  splitList,
  suggestPath,
  toInput,
  underRoot,
  versionReady,
  withVersion,
  type ProjectRef,
  type Version,
} from "@/lib/externals";
import { errorMessage } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

// DialogMode: declare a new external, edit one in place, or change only its
// version.
export type DialogMode = "add" | "edit" | "version";

type ExternalDialogProps = {
  mode: DialogMode;
  // parentUrl is the clone's URL; relative external URLs resolve against it.
  parentUrl: string;
  external?: External;
  busy?: boolean;
  onSubmit: (input: NewExternal) => void;
  onCancel: () => void;
};

// revisionOf is the revision to browse the external's folders at.
const revisionOf = (v: Version): string => v.at ?? (v.kind === "branch" ? (v.branch ?? "") : "");

// ExternalDialog adds or edits an external with pickers: the project (from
// the clone's server, written as a relative URL, or any URL typed in), its
// version (VersionPicker), the folder of it to mount (root=), the folders to
// check out (sparse=) and whether it is optional. Change version shows the
// version picker only.
export function ExternalDialog({ mode, parentUrl, external, busy, onSubmit, onCancel }: ExternalDialogProps) {
  const { t } = useTranslation();
  const parent = useMemo(() => parseRepoUrl(parentUrl), [parentUrl]);
  const [url, setUrl] = useState(external?.url ?? "");
  const [path, setPath] = useState(external?.path ?? "");
  const [version, setVersion] = useState<Version>(external && mode === "edit" ? currentVersion(external) : defaultVersion);
  const [root, setRoot] = useState(external?.sourceRoot ?? "");
  const [sparse, setSparse] = useState<string[] | null>(external?.sparse.length ? external.sparse : null);
  // sparseText is the typed sparse list (no project to browse), kept as typed
  // so a trailing comma survives.
  const [sparseText, setSparseText] = useState((external?.sparse ?? []).join(", "));
  const [optional, setOptional] = useState(!!external?.optional);
  const [choosing, setChoosing] = useState(mode === "add");
  const [more, setMore] = useState(!!(external && (external.sourceRoot || external.sparse.length || external.optional)));
  const target = useMemo(() => (url.trim() ? resolveExternalUrl(url, parentUrl) : null), [url, parentUrl]);
  // Another project (picked or typed) starts with nothing chosen for the
  // previous one: its version, folder and sparse set name that project.
  // Another folder of the same project (the URL's path) keeps the version
  // but not the folder and sparse choices, which were relative to the old
  // mount.
  const project = target ? `${target.host}/${target.org}/${target.project}` : url.trim();
  const mount = `${project}|${target?.path ?? ""}`;
  const shown = useRef({ project, mount });
  useEffect(() => {
    if (mount === shown.current.mount) return;
    if (project !== shown.current.project) setVersion(defaultVersion);
    shown.current = { project, mount };
    setRoot("");
    setSparse(null);
    setSparseText("");
  }, [project, mount]);
  // A URL that names a folder mounts that folder: no root= goes with it.
  const mountRoot = target?.path ? "" : root;
  // Escape closes the dialog wherever the focus is (a list keeps its own
  // Escape: the Select stops it).
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onCancel();
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [onCancel]);

  const pickProject = (p: RemoteProject) => {
    setUrl(externalUrl(parent, { server: parent?.server ?? "", org: p.org, project: p.project }));
    if (!path.trim()) setPath(suggestPath(p.project));
    setChoosing(false);
  };

  const ready = (mode !== "add" || !!path.trim()) && !!url.trim() && !choosing && versionReady(version) && (sparse === null || sparse.length > 0);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!ready) return;
    if (mode === "version" && external) return onSubmit(withVersion(external, version));
    onSubmit(toInput({ path, url, version, root: mountRoot, sparse, optional }));
  };
  const title = mode === "add" ? t("externalDialog.addTitle") : mode === "edit" ? translate("externalDialog.editTitle", { path }) : translate("externalDialog.versionTitle", { path });
  const submitLabel = mode === "add" ? t("externalDialog.add") : mode === "edit" ? t("externalDialog.save") : t("externalDialog.changeVersion");
  const rev = revisionOf(version);

  return (
    <div role="presentation" className="fixed inset-0 z-40 flex items-center justify-center bg-black/40 p-4">
      <form role="dialog" aria-modal="true" aria-labelledby="external-dialog-title" onSubmit={submit} className="flex max-h-[85vh] w-full max-w-xl flex-col rounded-lg border border-border bg-card shadow-xl">
        <h2 id="external-dialog-title" className="border-b border-border px-5 py-3 text-sm font-semibold">
          {title}
        </h2>
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4 text-[12px]">
          {mode === "add" && <p className="text-xs text-muted-foreground">{t("addExternal.note")}</p>}
          {mode !== "version" && (
            <Section label={t("externalDialog.project")}>
              {choosing ? (
                <ProjectPicker parent={parent} url={url} onUrl={setUrl} onPick={pickProject} onDone={url.trim() ? () => setChoosing(false) : undefined} />
              ) : (
                <div className="flex items-center gap-2 rounded-md border border-border bg-background px-2 py-1.5">
                  <Link2 className="size-3.5 shrink-0 text-muted-foreground" />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium">{target ? `${target.org}/${target.project}` : url}</span>
                    <span className="block truncate font-mono text-[11px] text-muted-foreground">{translate("externalDialog.writtenAs", { url })}</span>
                  </span>
                  <Button size="sm" onClick={() => setChoosing(true)}>
                    {t("externalDialog.changeProject")}
                  </Button>
                </div>
              )}
            </Section>
          )}
          {mode !== "version" && (
            <Field label={t("addExternal.path")}>
              <input value={path} onChange={(e) => setPath(e.target.value)} disabled={mode === "edit"} placeholder={t("addExternal.pathPlaceholder")} className={inputClass} />
            </Field>
          )}
          {!choosing && (
            <Section label={t("addExternal.version")}>
              <VersionPicker target={target} value={version} onChange={setVersion} currentPin={mode === "edit" ? (external?.pin ?? "") : undefined} />
              {mode === "version" && external && <p className="text-[11px] text-muted-foreground">{translate("externalDialog.from", { pin: external.pin || t("versionPicker.noPin") })}</p>}
            </Section>
          )}
          {mode !== "version" && !choosing && (
            <div>
              <button type="button" aria-expanded={more} onClick={() => setMore(!more)} className="flex items-center gap-1 text-muted-foreground hover:text-foreground">
                {more ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                {t("externalDialog.more")}
              </button>
              {more && (
                <div className="mt-2 space-y-4">
                  <Section label={t("externalDialog.root")}>
                    {target?.path ? (
                      <p className="text-[11px] text-muted-foreground">{translate("externalDialog.urlFolder", { path: target.path })}</p>
                    ) : target ? (
                      <FolderPicker
                        load={(p) => desktop.remoteTree(target.server, target.org, target.project, rev, p)}
                        cacheKey={remoteKey(target, "tree-at", rev)}
                        value={root}
                        onChange={(r) => {
                          setRoot(r);
                          setSparse(null);
                        }}
                      />
                    ) : (
                      <input value={root} onChange={(e) => setRoot(e.target.value)} aria-label={t("addExternal.root")} placeholder={t("addExternal.rootPlaceholder")} className={inputClass} />
                    )}
                  </Section>
                  <Section label={t("externalDialog.sparse")}>
                    {target ? (
                      <SparsePicker load={sparseLoader(target, rev, mountRoot)} cacheKey={remoteKey(target, "sparse-at", rev, mountRoot)} value={sparse} onChange={setSparse} />
                    ) : (
                      <input
                        value={sparseText}
                        onChange={(e) => {
                          setSparseText(e.target.value);
                          const list = splitList(e.target.value);
                          setSparse(list.length ? list : null);
                        }}
                        aria-label={t("addExternal.sparse")}
                        placeholder={t("addExternal.sparsePlaceholder")}
                        className={inputClass}
                      />
                    )}
                  </Section>
                  <label className="flex items-center gap-2">
                    <input type="checkbox" checked={optional} onChange={(e) => setOptional(e.target.checked)} />
                    {t("addExternal.optional")}
                  </label>
                </div>
              )}
            </div>
          )}
          {!ready && !choosing && version.kind !== "default" && version.kind !== "current" && !versionReady(version) && <p className="text-[11px] text-muted-foreground">{t("externalDialog.pickVersion")}</p>}
        </div>
        <div className="flex items-center justify-between gap-2 border-t border-border px-5 py-3">
          <span className="min-w-0 truncate text-[11px] text-muted-foreground">{!choosing && describeVersion(version, external?.pin)}</span>
          <div className="flex shrink-0 gap-2">
            <Button type="button" size="sm" onClick={onCancel}>
              {t("prompt.cancel")}
            </Button>
            <Button type="submit" size="sm" variant="primary" disabled={!ready || busy}>
              {submitLabel}
            </Button>
          </div>
        </div>
      </form>
    </div>
  );
}

// sparseLoader lists the project's folders below root, in paths relative to
// root (the sparse set is relative to the mounted folder).
const sparseLoader = (target: ProjectRef, rev: string, root: string) => async (path: string) => {
  const listing = await desktop.remoteTree(target.server, target.org, target.project, rev, joinFolder(root, path));
  return { ...listing, dirs: listing.dirs.map((d) => ({ ...d, path: underRoot(root, d.path) })) };
};

type ProjectPickerProps = {
  parent: ProjectRef | null;
  url: string;
  onUrl: (url: string) => void;
  onPick: (p: RemoteProject) => void;
  onDone?: () => void;
};

// ProjectPicker lists the projects the account can read on the clone's
// server (grouped by organization, searchable); "Other URL" takes any URL,
// another server's included.
function ProjectPicker({ parent, url, onUrl, onPick, onDone }: ProjectPickerProps) {
  const { t } = useTranslation();
  const [typing, setTyping] = useState(!parent);
  const [query, setQuery] = useState("");
  // The first field takes the focus when the picker (or its URL field) shows.
  const first = useRef<HTMLInputElement>(null);
  useEffect(() => first.current?.focus(), [typing]);
  const projects = useQuery({
    queryKey: ["remote", parent?.server ?? "", "projects"],
    queryFn: () => desktop.listProjects(parent!.server),
    enabled: !!parent && !typing,
    staleTime: 60_000,
    retry: false,
  });
  const groups = useMemo(() => {
    const q = query.trim().toLowerCase();
    const map = new Map<string, RemoteProject[]>();
    for (const p of projects.data ?? []) {
      if (parent && p.org === parent.org && p.project === parent.project) continue;
      if (q && ![p.project, p.name, p.org, p.orgName, p.description].some((v) => v.toLowerCase().includes(q))) continue;
      map.set(p.orgName || p.org, [...(map.get(p.orgName || p.org) ?? []), p]);
    }
    return [...map.entries()];
  }, [projects.data, query, parent]);

  if (typing) {
    return (
      <div className="space-y-1.5">
        <input ref={first} value={url} onChange={(e) => onUrl(e.target.value)} aria-label={t("addExternal.url")} placeholder={t("addExternal.urlPlaceholder")} className={inputClass} />
        <div className="flex gap-2">
          {parent && (
            <Button size="sm" variant="ghost" onClick={() => setTyping(false)}>
              {t("externalDialog.chooseProject")}
            </Button>
          )}
          {onDone && (
            <Button size="sm" onClick={onDone}>
              {t("externalDialog.useUrl")}
            </Button>
          )}
        </div>
      </div>
    );
  }
  return (
    <div className="space-y-1.5">
      <label className="flex items-center gap-1.5 rounded-md border border-border bg-background px-2 py-1">
        <Search className="size-3.5 text-muted-foreground" />
        <input ref={first} value={query} onChange={(e) => setQuery(e.target.value)} placeholder={t("externalDialog.filterProjects")} aria-label={t("externalDialog.filterProjects")} className="flex-1 bg-transparent outline-none" />
      </label>
      <div role="listbox" aria-label={t("externalDialog.projects")} className="max-h-56 overflow-y-auto rounded-md border border-border bg-background p-1">
        {projects.isPending && (
          <p className="flex items-center gap-1.5 px-1 py-1 text-muted-foreground">
            <Loader2 className="size-3 animate-spin" />
            {t("versionPicker.loading")}
          </p>
        )}
        {projects.isError && <p className="px-1 py-1 text-danger">{translate("externalDialog.projectsFailed", { error: errorMessage(projects.error) })}</p>}
        {projects.isSuccess && groups.length === 0 && <p className="px-1 py-1 text-muted-foreground">{t("versionPicker.nothing")}</p>}
        {groups.map(([org, list]) => (
          <div key={org} role="group" aria-label={org}>
            <p className="px-1 pt-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">{org}</p>
            {list.map((p) => (
              <button key={`${p.org}/${p.project}`} type="button" role="option" aria-selected={false} onClick={() => onPick(p)} className="block w-full rounded px-2 py-1 text-left hover:bg-muted">
                <span className="block font-medium">{p.name || p.project}</span>
                <span className="block truncate text-[11px] text-muted-foreground">
                  {p.org}/{p.project}
                  {p.description ? ` · ${p.description}` : ""}
                </span>
              </button>
            ))}
          </div>
        ))}
      </div>
      <div className="flex gap-2">
        <Button size="sm" variant="ghost" onClick={() => setTyping(true)}>
          {t("externalDialog.otherUrl")}
        </Button>
        {onDone && (
          <Button size="sm" variant="ghost" onClick={onDone}>
            {t("externalDialog.keepProject")}
          </Button>
        )}
      </div>
    </div>
  );
}

const inputClass = "w-full rounded-md border border-border bg-background px-2 py-1.5 font-mono text-[12px] outline-none focus:border-accent disabled:opacity-60";

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="block space-y-1">
      <span className="text-muted-foreground">{label}</span>
      {children}
    </label>
  );
}

function Section({ label, children }: { label: string; children: ReactNode }) {
  return (
    <section aria-label={label} className="space-y-1.5">
      <h3 className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">{label}</h3>
      {children}
    </section>
  );
}
