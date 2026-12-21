import { useMemo, useState, type ReactNode } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Check, GitBranch, GitCommitHorizontal, Loader2, Search, Tag as TagIcon } from "lucide-react";
import { desktop } from "@/api/desktop";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { commitTitle, filterCommits, shortId } from "@/lib/history";
import { browseAt, type ProjectRef, type Version, type VersionKind } from "@/lib/externals";
import { timeAgo } from "@/lib/time";
import { cn, errorMessage } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

// remoteKey is the query key of a project's lists on a server, shared with
// the clone dialog's branch list.
export const remoteKey = (p: ProjectRef, ...rest: string[]) => ["remote", p.server, p.org, p.project, ...rest];

// A base36 commit id or a hex hash someone may type or paste.
const COMMIT_LIKE = /^[0-9a-z]{6,64}$/i;

const kindLabels: Record<VersionKind, () => string> = {
  current: () => translate("versionPicker.current"),
  default: () => translate("versionPicker.default"),
  branch: () => translate("versionPicker.branch"),
  tag: () => translate("versionPicker.tag"),
  commit: () => translate("versionPicker.commit"),
};

// describeVersion is a version in words, for the pickers' summaries.
export function describeVersion(v: Version, currentPin?: string): string {
  switch (v.kind) {
    case "current":
      return currentPin || translate("versionPicker.noPin");
    case "branch":
      return v.float ? translate("versionPicker.followBranch", { branch: v.branch }) : translate("versionPicker.headOf", { branch: v.branch });
    case "tag":
      return translate("versionPicker.tagNamed", { tag: v.tag });
    case "commit":
      return translate("versionPicker.commitId", { commit: shortId(v.commit ?? "") });
    default:
      return translate("versionPicker.defaultHint");
  }
}

type VersionPickerProps = {
  // target is the external's project; null when its URL does not parse, which
  // leaves only typed versions.
  target: ProjectRef | null;
  value: Version;
  onChange: (v: Version) => void;
  // currentPin offers "Keep current" (Edit) with this description.
  currentPin?: string;
};

// VersionPicker chooses the version an external is pinned to: the default
// branch's head, a branch (pinned or followed), a tag or a commit, each from
// a searchable list read from the external's project (tags and commits a
// page at a time).
export function VersionPicker({ target, value, onChange, currentPin }: VersionPickerProps) {
  const { t } = useTranslation();
  const kinds: VersionKind[] = [...(currentPin !== undefined ? (["current"] as const) : []), "default", "branch", "tag", "commit"];
  return (
    <div className="space-y-2 text-[12px]">
      <div role="radiogroup" aria-label={t("versionPicker.kind")} className="flex flex-wrap gap-1">
        {kinds.map((k) => (
          <button
            key={k}
            type="button"
            role="radio"
            aria-checked={value.kind === k}
            onClick={() => onChange(k === value.kind ? value : { kind: k })}
            className={cn("rounded-md border px-2 py-1", value.kind === k ? "border-accent bg-accent/15 font-medium" : "border-border text-muted-foreground hover:bg-muted")}
          >
            {kindLabels[k]()}
          </button>
        ))}
      </div>
      {value.kind === "current" && <p className="text-muted-foreground">{translate("versionPicker.keep", { pin: currentPin || t("versionPicker.noPin") })}</p>}
      {value.kind === "default" && <DefaultHint target={target} />}
      {value.kind === "branch" && <BranchList target={target} value={value} onChange={onChange} />}
      {value.kind === "tag" && <TagList target={target} value={value} onChange={onChange} />}
      {value.kind === "commit" && <CommitList target={target} value={value} onChange={onChange} />}
    </div>
  );
}

type ListProps = { target: ProjectRef | null; value: Version; onChange: (v: Version) => void };

function useBranches(target: ProjectRef | null) {
  return useQuery({
    queryKey: target ? remoteKey(target, "branches") : ["remote", "none"],
    queryFn: () => desktop.remoteBranches(target!.server, target!.org, target!.project),
    enabled: !!target,
    staleTime: 60_000,
  });
}

function DefaultHint({ target }: { target: ProjectRef | null }) {
  const { t } = useTranslation();
  const branches = useBranches(target);
  const name = branches.data?.find((b) => b.isDefault)?.name;
  return <p className="text-muted-foreground">{name ? translate("versionPicker.defaultNamed", { branch: name }) : t("versionPicker.defaultHint")}</p>;
}

function BranchList({ target, value, onChange }: ListProps) {
  const { t } = useTranslation();
  const branches = useBranches(target);
  const [query, setQuery] = useState("");
  const shown = (branches.data ?? []).filter((b) => b.name.toLowerCase().includes(query.trim().toLowerCase()));
  return (
    <>
      <Picker
        label={t("versionPicker.branches")}
        query={query}
        onQuery={setQuery}
        loading={branches.isPending && !!target}
        error={branches.error}
        typed={!target || branches.isError ? value.branch ?? "" : undefined}
        onTyped={(branch) => onChange({ ...value, branch, at: branch })}
        typedLabel={t("versionPicker.branchName")}
        empty={shown.length === 0}
      >
        {shown.map((b) => (
          <Option key={b.name} selected={value.branch === b.name} onPick={() => onChange({ ...value, branch: b.name, at: b.name })} icon={<GitBranch />}>
            <span className="truncate">{b.name}</span>
            {b.isDefault && <span className="text-[10px] text-muted-foreground">{t("versionPicker.defaultBadge")}</span>}
          </Option>
        ))}
      </Picker>
      <label className="flex items-center gap-2">
        <input type="checkbox" checked={!!value.float} onChange={(e) => onChange({ ...value, float: e.target.checked })} />
        {t("versionPicker.float")}
      </label>
    </>
  );
}

function TagList({ target, value, onChange }: ListProps) {
  const { t } = useTranslation();
  const [query, setQuery] = useState("");
  const tags = useInfiniteQuery({
    queryKey: target ? remoteKey(target, "tags") : ["remote", "none", "tags"],
    queryFn: ({ pageParam }) => desktop.remoteTags(target!.server, target!.org, target!.project, pageParam),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    enabled: !!target,
    staleTime: 60_000,
  });
  const all = useMemo(() => tags.data?.pages.flatMap((p) => p.tags) ?? [], [tags.data]);
  const q = query.trim().toLowerCase();
  const shown = all.filter((tag) => !q || tag.name.toLowerCase().includes(q) || tag.message.toLowerCase().includes(q));
  return (
    <Picker
      label={t("versionPicker.tags")}
      query={query}
      onQuery={setQuery}
      loading={tags.isPending && !!target}
      error={tags.error}
      typed={!target || tags.isError ? value.tag ?? "" : undefined}
      onTyped={(tag) => onChange({ ...value, tag })}
      typedLabel={t("versionPicker.tagName")}
      empty={shown.length === 0}
      more={tags.hasNextPage ? () => void tags.fetchNextPage() : undefined}
      loadingMore={tags.isFetchingNextPage}
    >
      {shown.map((tag) => (
        <Option key={tag.name} selected={value.tag === tag.name} onPick={() => onChange({ ...value, tag: tag.name, at: tag.commitId })} icon={<TagIcon />}>
          <span className="truncate">{tag.name}</span>
          <span className="min-w-0 flex-1 truncate text-[11px] text-muted-foreground">{tag.message}</span>
          <span className="shrink-0 font-mono text-[10px] text-muted-foreground">{shortId(tag.commitId)}</span>
        </Option>
      ))}
    </Picker>
  );
}

function CommitList({ target, value, onChange }: ListProps) {
  const { t } = useTranslation();
  const branches = useBranches(target);
  const [query, setQuery] = useState("");
  const fallback = branches.data?.find((b) => b.isDefault)?.name ?? "";
  const branch = value.branch || fallback;
  const log = useInfiniteQuery({
    queryKey: target ? remoteKey(target, "commits", branch) : ["remote", "none", "commits"],
    queryFn: ({ pageParam }) => desktop.remoteCommits(target!.server, target!.org, target!.project, branch, pageParam),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    enabled: !!target && (!!branch || branches.isFetched),
    staleTime: 60_000,
  });
  const all = useMemo(() => log.data?.pages.flatMap((p) => p.commits) ?? [], [log.data]);
  const shown = filterCommits(all, query);
  const typedId = query.trim();
  // A typed id or hash of a listed commit is that commit (its base36 id).
  const offerTyped = COMMIT_LIKE.test(typedId) && !shown.some((c) => c.id === typedId || c.hash.toLowerCase() === typedId.toLowerCase());
  const branchOptions = (branches.data ?? []).map((b) => ({ id: b.name, label: b.name }));
  return (
    <>
      {branchOptions.length > 1 && (
        <Select value={branch} options={branchOptions} onChange={(b) => onChange({ kind: "commit", branch: b, at: b })} label={t("versionPicker.commitsOf")} className="w-full" />
      )}
      <Picker
        label={t("versionPicker.commits")}
        query={query}
        onQuery={setQuery}
        placeholder={t("versionPicker.searchCommits")}
        loading={log.isPending && !!target && log.fetchStatus !== "idle"}
        error={log.error}
        typed={!target || log.isError ? value.commit ?? "" : undefined}
        onTyped={(commit) => onChange({ ...value, commit, at: browseAt(commit, value.branch) })}
        typedLabel={t("versionPicker.commitIdLabel")}
        empty={shown.length === 0 && !offerTyped}
        more={log.hasNextPage ? () => void log.fetchNextPage() : undefined}
        loadingMore={log.isFetchingNextPage}
      >
        {offerTyped && (
          <Option selected={value.commit === typedId} onPick={() => onChange({ ...value, branch, commit: typedId, at: browseAt(typedId, branch) })} icon={<GitCommitHorizontal />}>
            <span className="truncate">{translate("versionPicker.useCommit", { commit: typedId })}</span>
          </Option>
        )}
        {shown.map((c) => (
          <Option key={c.id} selected={value.commit === c.id} onPick={() => onChange({ ...value, branch, commit: c.id, at: c.id })} icon={<GitCommitHorizontal />}>
            <span className="min-w-0 flex-1">
              <span className="block truncate">{commitTitle(c.message)}</span>
              <span className="block truncate text-[11px] text-muted-foreground">
                {c.author} · {timeAgo(c.date)}
              </span>
            </span>
            <span className="shrink-0 font-mono text-[10px] text-muted-foreground">{shortId(c.id)}</span>
          </Option>
        ))}
      </Picker>
    </>
  );
}

type PickerProps = {
  label: string;
  query: string;
  onQuery: (q: string) => void;
  placeholder?: string;
  loading: boolean;
  error: unknown;
  // typed, when set, replaces the list by a text field (no project to read
  // from, or the list failed).
  typed?: string;
  onTyped: (value: string) => void;
  typedLabel: string;
  empty: boolean;
  more?: () => void;
  loadingMore?: boolean;
  children: ReactNode;
};

// Picker is a searchable single-choice list with an optional "Load more".
function Picker({ label, query, onQuery, placeholder, loading, error, typed, onTyped, typedLabel, empty, more, loadingMore, children }: PickerProps) {
  const { t } = useTranslation();
  if (typed !== undefined) {
    return (
      <div className="space-y-1">
        {!!error && <p className="text-danger">{translate("versionPicker.listFailed", { error: errorMessage(error) })}</p>}
        <label className="block space-y-1">
          <span className="text-muted-foreground">{typedLabel}</span>
          <input value={typed} onChange={(e) => onTyped(e.target.value.trim())} className="w-full rounded-md border border-border bg-background px-2 py-1.5 font-mono text-[12px] outline-none focus:border-accent" />
        </label>
      </div>
    );
  }
  return (
    <div className="space-y-1">
      <label className="flex items-center gap-1.5 rounded-md border border-border bg-background px-2 py-1">
        <Search className="size-3.5 text-muted-foreground" />
        <input value={query} onChange={(e) => onQuery(e.target.value)} placeholder={placeholder ?? t("versionPicker.search")} aria-label={translate("versionPicker.searchIn", { list: label })} className="flex-1 bg-transparent outline-none" />
      </label>
      <div role="listbox" aria-label={label} className="max-h-48 overflow-y-auto rounded-md border border-border bg-background p-0.5">
        {loading ? (
          <p className="flex items-center gap-1.5 px-2 py-1.5 text-muted-foreground">
            <Loader2 className="size-3 animate-spin" />
            {t("versionPicker.loading")}
          </p>
        ) : (
          <>
            {children}
            {empty && <p className="px-2 py-1.5 text-muted-foreground">{t("versionPicker.nothing")}</p>}
            {more && (
              <Button size="sm" variant="ghost" className="w-full" disabled={loadingMore} onClick={more}>
                {loadingMore && <Loader2 className="animate-spin" />}
                {t("versionPicker.loadMore")}
              </Button>
            )}
          </>
        )}
      </div>
    </div>
  );
}

function Option({ selected, onPick, icon, children }: { selected: boolean; onPick: () => void; icon: ReactNode; children: ReactNode }) {
  return (
    <button
      type="button"
      role="option"
      aria-selected={selected}
      onClick={onPick}
      className={cn("flex w-full items-center gap-2 rounded px-2 py-1 text-left [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-muted-foreground", selected ? "bg-accent/15" : "hover:bg-muted")}
    >
      {icon}
      {children}
      {selected && <Check className="ml-auto" />}
    </button>
  );
}
