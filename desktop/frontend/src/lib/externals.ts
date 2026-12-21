import type { External, NewExternal } from "@/api/desktop";

// ProjectRef names a project on a server: server is the address the daemon
// browses ("https://host:port" or a bare "host:port"), path the folder part
// of a URL that names one (a sparse prefix, docs/EXTERNALS.md 4.1).
export type ProjectRef = { server: string; host: string; org: string; project: string; path: string };

// parseRepoUrl splits a clone URL ("https://host/org/project[/path]", the
// scheme optional) into its parts; null when it names no project.
export function parseRepoUrl(url: string): ProjectRef | null {
  const text = url.trim();
  const scheme = /^([a-z][a-z0-9+.-]*):\/\//i.exec(text);
  const rest = scheme ? text.slice(scheme[0].length) : text;
  const [host, org, project, ...path] = rest.split("/");
  if (!host || !org || !project || host.includes("@")) return null;
  const server = scheme ? `${scheme[1].toLowerCase()}://${host}` : host;
  return { server, host: host.toLowerCase(), org, project, path: path.filter(Boolean).join("/") };
}

// resolveExternalUrl resolves an external URL as written in .nipaexternals
// (`../project`, `/org/project`, `[scheme://]host/org/project`, each with an
// optional folder) against the parent clone's URL, like externals.Resolve in
// Go. null when either does not parse.
export function resolveExternalUrl(raw: string, parentUrl: string): ProjectRef | null {
  const parent = parseRepoUrl(parentUrl);
  const text = raw.trim();
  if (!parent || !text) return null;
  const parts = (s: string) => s.split("/").filter(Boolean);
  if (text.startsWith("../")) {
    const [project, ...path] = parts(text.slice(3));
    return project ? { ...parent, project, path: path.join("/") } : null;
  }
  if (text.startsWith("/")) {
    const [org, project, ...path] = parts(text);
    return org && project ? { ...parent, org, project, path: path.join("/") } : null;
  }
  const absolute = parseRepoUrl(text);
  if (!absolute) return null;
  // A scheme-less URL takes the parent's scheme (externals.Resolve).
  if (!text.includes("://") && parent.server.includes("://")) absolute.server = `${parent.server.split("://")[0]}://${absolute.server}`;
  return absolute;
}

// sameServer: both refs name the same host (the scheme does not matter).
export const sameServer = (a: ProjectRef, b: Pick<ProjectRef, "host">): boolean => a.host === b.host;

// externalUrl is the URL written for a project picked on the parent's own
// server: relative, so it survives a renamed or mirrored server (`../p` in the
// same org, `/org/p` otherwise); a project elsewhere keeps its full URL.
export function externalUrl(parent: ProjectRef | null, target: { server: string; org: string; project: string }): string {
  const host = parseRepoUrl(`${target.server}/x/y`)?.host ?? "";
  if (parent && parent.host === host) return parent.org === target.org ? `../${target.project}` : `/${target.org}/${target.project}`;
  return `${target.server}/${target.org}/${target.project}`;
}

// suggestPath is the mount path proposed for a newly picked project.
export const suggestPath = (project: string): string => `vendor/${project}`;

// VersionKind is how an external is pinned: keep what the entry has, the
// default branch's head, a branch (its head pinned, or followed with float),
// a tag or a commit.
export type VersionKind = "current" | "default" | "branch" | "tag" | "commit";

// Version is the version an external is pinned to. at is the revision to
// browse the project's folders at (a commit id or branch; empty: the default
// branch).
export type Version = { kind: VersionKind; branch?: string; float?: boolean; tag?: string; commit?: string; at?: string };

export const defaultVersion: Version = { kind: "default" };

// isHexHash: a hex commit hash (commit= takes one besides a base36 id).
export const isHexHash = (ref: string): boolean => /^[0-9a-f]{64}$/i.test(ref);

// browseAt is the revision to browse a commit's folders at. The server's
// tree listing takes a branch or a base36 commit id, not a hex hash, so a
// hash falls back (to the branch it is on, else the default branch).
export const browseAt = (commit: string, fallback = ""): string => (isHexHash(commit) ? fallback : commit);

// currentVersion keeps an entry's pin exactly as written.
export const currentVersion = (e: External): Version => ({
  kind: "current",
  branch: e.branch,
  float: e.float,
  tag: e.tag,
  commit: e.commit,
  at: (e.commit && browseAt(e.commit, e.checkedOut || e.branch)) || e.checkedOut || e.branch || "",
});

// pinFields maps a version onto the AddExternal/EditExternal pin fields.
export function pinFields(v: Version): Pick<NewExternal, "branch" | "tag" | "commit" | "float"> {
  const set = (fields: Pick<NewExternal, "branch" | "tag" | "commit" | "float">) => Object.fromEntries(Object.entries(fields).filter(([, x]) => !!x));
  switch (v.kind) {
    case "branch":
      return set({ branch: v.branch, float: v.float });
    case "tag":
      return set({ tag: v.tag });
    case "commit":
      return set({ commit: v.commit, branch: v.branch });
    case "current":
      return set({ commit: v.commit, tag: v.tag, branch: v.branch, float: v.float });
    default:
      return {};
  }
}

// versionReady: the kind has what it needs (a branch, tag or commit).
export function versionReady(v: Version): boolean {
  if (v.kind === "branch") return !!v.branch;
  if (v.kind === "tag") return !!v.tag;
  if (v.kind === "commit") return !!v.commit;
  return true;
}

// toInput builds the AddExternal/EditExternal input from an external's
// parts. sparse null means everything.
export function toInput(f: { path: string; url: string; version: Version; root: string; sparse: string[] | null; optional: boolean }): NewExternal {
  const out: NewExternal = { path: trimSlashes(f.path, false), url: f.url.trim(), ...pinFields(f.version) };
  const root = trimSlashes(f.root, true);
  if (root) out.root = root;
  if (f.sparse?.length) out.sparse = f.sparse;
  if (f.optional) out.optional = true;
  return out;
}

// trimSlashes trims spaces and trailing slashes (leading ones too when
// leading is set), without a backtracking regular expression.
export function trimSlashes(text: string, leading: boolean): string {
  const s = text.trim();
  let start = 0;
  let end = s.length;
  while (leading && start < end && s[start] === "/") start++;
  while (end > start && s[end - 1] === "/") end--;
  return s.slice(start, end);
}

// declaredIn is the external whose own .nipaexternals declares e (the
// deepest other external e sits inside), "" for one declared by this
// working copy. Edits go to this working copy's file only, so a nested
// entry is changed by opening its declaring external as a repository.
export const declaredIn = (e: Pick<External, "path">, all: Pick<External, "path">[]): string =>
  all.reduce((best, o) => (o.path !== e.path && e.path.startsWith(`${o.path}/`) && o.path.length > best.length ? o.path : best), "");

// withVersion is an existing external with another version, everything else
// kept (Change version).
export const withVersion = (e: External, version: Version): NewExternal =>
  toInput({ path: e.path, url: e.url, version, root: e.sourceRoot ?? "", sparse: e.sparse.length ? e.sparse : null, optional: !!e.optional });

// joinFolder joins a project folder and a path below it.
export const joinFolder = (root: string, path: string): string => [root, path].filter(Boolean).join("/");

// underRoot turns a path of the project into one relative to root (the
// sparse set is relative to the mounted folder); "" for root itself.
export const underRoot = (root: string, path: string): string => (root && path.startsWith(`${root}/`) ? path.slice(root.length + 1) : root === path ? "" : path);

// needsAttention: the external is in a state the user should look at (not
// ok, not an optional one left out, not outside the sparse checkout).
export const needsAttention = (e: Pick<External, "state">): boolean => e.state !== "ok" && e.state !== "optional" && e.state !== "outside sparse";

// splitList turns "a, b,,c" into ["a", "b", "c"].
export const splitList = (text: string): string[] =>
  text
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
