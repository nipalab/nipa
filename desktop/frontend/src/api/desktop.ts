import { Events } from "@wailsio/runtime";
import { Service } from "../../bindings/github.com/nipalab/nipa/desktop/internal/service";
import type { Generated as GeneratedFolder } from "../../bindings/github.com/nipalab/nipa/internal/client/ignore";
import type {
  Account,
  Activity as RawActivity,
  Blame as RawBlame,
  BlameLine,
  SceneMerge as RawSceneMerge,
  SceneMergeConflict,
  AudioCompare,
  FontChanges,
  FontCompare,
  FontInfo,
  FontSide,
  VideoCompare,
  VideoSide,
  VideoStats,
  Check,
  Comment,
  CommentInput,
  MergeRequest as RawMergeRequest,
  MergeRequestDetail as RawMergeRequestDetail,
  MergeRequestFilter,
  Mergeability,
  NewMergeRequest,
  Person,
  Review,
  Thread as RawThread,
  TimelineEvent,
  Branch,
  Commit as RawCommit,
  HistoryQuery,
  RevertOutcome,
  RevertRequest,
  Tag,
  AudioSide,
  AudioStats,
  Changes,
  CloneRequest,
  ConflictFile,
  ConflictRevision,
  ConflictSet as RawConflictSet,
  ConflictText,
  ConflictTexts,
  MergeOutcome,
  ResolveInput,
  DaemonInfo,
  DiffHunk,
  DiffLine,
  LineSelection as RawLineSelection,
  LinesDiscarded,
  PropertySelection,
  Draft,
  Feed as RawFeed,
  FeedEvent,
  FileChange,
  FileDetails,
  FileDiff,
  FileEntry,
  FileHit,
  FileListing as RawFileListing,
  FileLock,
  FileLockState,
  FileSide,
  ImageCompare,
  ImageInfo,
  ImageLayer,
  ImageOptions,
  ImageRef,
  ImageStats,
  LLMSettings,
  SkillState as RawSkillState,
  LockFailure,
  LockStatus as RawLockStatus,
  LockWatch,
  MaintenanceWindow,
  MetaWarning,
  BrokenReference,
  BudgetViolation,
  PushChecks as RawPushChecks,
  AssetRef,
  AssetReferences as RawAssetReferences,
  Origin,
  OriginInput,
  OriginSaved,
  CleanUpResult,
  DiskUsage as RawDiskUsage,
  ModelCompare,
  ModelSide,
  ModelStats,
  LineEndingFiles,
  LineEndingReport,
  OpOutcome,
  OpProgress,
  RemoteBranch,
  RemoteDir,
  RemoteListing as RawRemoteListing,
  RemoteProject,
  SignInResult,
  Repo,
  RepoChanged,
  PropChange,
  RefChange,
  SceneChange,
  SceneCompare,
  SceneObject,
  TableColumn,
  TableCompare,
  TableRow,
  TableSheet,
  IgnoreRules,
  IgnoreTarget,
  Navigation,
  RepoActivity as RawRepoActivity,
  TeamEvent,
  Release,
  UpdateState as RawUpdateState,
  Shelf as RawShelf,
  ShelfApplyOutcome,
  ShelfEntry,
  ShelveInput,
  Issue,
  IssueBranch,
  IssueKey,
  IssueSearch as RawIssueSearch,
  SvgCompare,
  SvgSide,
  SvgViewBox,
  External as RawExternal,
  ExternalFiles as RawExternalFiles,
  ExternalInput,
  ExternalResult,
  ExternalsOutcome as RawExternalsOutcome,
} from "../../bindings/github.com/nipalab/nipa/desktop/internal/service/models";
import type { State as CommandLineState } from "../../bindings/github.com/nipalab/nipa/desktop/internal/clipath/models";
import type { NotifySettings, Settings as RawSettings, Tool } from "../../bindings/github.com/nipalab/nipa/desktop/internal/workspace/models";

export type { IgnoreRules, IgnoreTarget, MaintenanceWindow, Navigation, NotifySettings, TeamEvent, Tool };
export type IgnoreApplied = { added: number; rules: string[] };
export type Settings = Omit<RawSettings, "tools"> & { tools: Tool[] };
export type RepoActivity = Omit<RawRepoActivity, "events" | "maintenance"> & { events: TeamEvent[]; maintenance?: MaintenanceWindow[] };
const settings = (s: RawSettings): Settings => ({ ...s, tools: s.tools ?? [] });
const activity = (a: RawRepoActivity): RepoActivity => ({ ...a, events: a.events ?? [], maintenance: a.maintenance ?? [] });

export type UpdatePhase = "idle" | "checking" | "upToDate" | "available" | "downloading" | "ready" | "error";
export type UpdateState = Omit<RawUpdateState, "phase" | "release" | "error"> & { phase: UpdatePhase; release: Release | null; error: string };
const updatePhases: UpdatePhase[] = ["idle", "checking", "upToDate", "available", "downloading", "ready", "error"];
export const updateState = (u: RawUpdateState | null): UpdateState => ({
  current: u?.current ?? "",
  enabled: u?.enabled ?? false,
  inPlace: u?.inPlace ?? false,
  phase: updatePhases.find((p) => p === u?.phase) ?? "idle",
  release: u?.release ?? null,
  written: u?.written ?? 0,
  total: u?.total ?? 0,
  error: u?.error ?? "",
  checkedAt: u?.checkedAt ?? "",
});
export type { Release, SignInResult };

export type { FileLock, FileLockState, LockFailure };
export type { FileDetails, FileEntry, FileHit };
export type FileSearch = { hits: FileHit[]; truncated: boolean };
export type FileListing = Omit<RawFileListing, "entries"> & { entries: FileEntry[] };
export type { Branch, HistoryQuery, RevertOutcome, RevertRequest, Tag };
export type { FeedEvent, Check, Comment, CommentInput, MergeRequestFilter, Mergeability, NewMergeRequest, Person, Review, TimelineEvent };
export type MergeRequest = Omit<RawMergeRequest, "assignees"> & { assignees: Person[] };
export type MergeRequestDetail = { request: MergeRequest; mergeability: Mergeability; outstanding: string[] };
export type Thread = Omit<RawThread, "comments"> & { comments: Comment[] };
export type Activity = { reviews: Review[]; threads: Thread[]; timeline: TimelineEvent[]; checks: Check[] };
export type MergeRequestPage = { items: MergeRequest[]; next: number };
export type Feed = { events: FeedEvent[]; truncated: boolean; partial: boolean };

const mergeRequest = (m: RawMergeRequest): MergeRequest => ({ ...m, assignees: m.assignees ?? [] });
const thread = (t: RawThread): Thread => ({ ...t, comments: t.comments ?? [] });
const detail = (d: RawMergeRequestDetail | null): MergeRequestDetail => {
  if (!d) throw new Error("The merge request was not found");
  return { request: mergeRequest(d.request), mergeability: d.mergeability, outstanding: d.outstanding ?? [] };
};
const required = <T>(v: T | null, what: string): T => {
  if (!v) throw new Error(`No ${what} was returned`);
  return v;
};
export type { ConflictFile, ConflictRevision, ConflictText, ConflictTexts, MergeOutcome, ResolveInput };
export type ConflictSet = Omit<RawConflictSet, "files" | "op"> & { op: PendingOp | ""; files: ConflictFile[] };
export type PendingOp = "merge" | "revert" | "shelf";
export type { ShelfApplyOutcome, ShelfEntry, ShelveInput };
export type Shelf = Omit<RawShelf, "entries"> & { entries: ShelfEntry[] };
export type ShelfList = { shelves: Shelf[]; applying: string };
export type ResolveChoice = "ours" | "theirs" | "content" | "working" | "delete";
export type Commit = Omit<RawCommit, "parents"> & { parents: string[] };
export type HistoryPage = { commits: Commit[]; next: string };
export type { Issue, IssueBranch, IssueKey };
export type IssueSearch = Omit<RawIssueSearch, "issues"> & { issues: Issue[] };
export type { Account, CloneRequest, RemoteBranch, RemoteDir, RemoteProject };
export type RemoteListing = Omit<RawRemoteListing, "dirs" | "hasExternals"> & { dirs: RemoteDir[]; hasExternals?: boolean };
export type RemoteTagsPage = { tags: Tag[]; next: string };
// ExternalsMode is the externals step of clone and update: "" (default: the
// non-optional ones), all (optional ones too) or none.
export type ExternalsMode = "" | "all" | "none";
export type LockStatus = Omit<RawLockStatus, "locks" | "files"> & { locks: FileLock[]; files: FileLockState[] };
export type LockResult = { locked: string[]; failed: LockFailure[] };
export type { BrokenReference, BudgetViolation };
export type PushChecks = Omit<RawPushChecks, "violations" | "broken" | "newlyUnused" | "warnings"> & {
  violations: BudgetViolation[];
  broken: BrokenReference[];
  newlyUnused: string[];
  warnings: string[];
};
export type { AudioCompare, AudioSide, AudioStats, MetaWarning, TableColumn, TableCompare, TableRow, TableSheet };
export type { GeneratedFolder };
export type GitignoreImport = { added: number; unsupported: string[] };
export type { FontChanges, FontCompare, FontInfo, FontSide, VideoCompare, VideoSide, VideoStats };
export type { SvgCompare, SvgSide, SvgViewBox };
export type { PropChange, RefChange, SceneChange, SceneCompare, SceneObject };
export type { Draft, LLMSettings };
export type CommandLine = { status: "ready" | "relogin" | "missing" | "unavailable"; path: string };
export type SkillState = { status: "missing" | "current" | "outdated" | "edited"; edited: string[]; agentsFile: boolean };
const toCommandLine = (st: CommandLineState): CommandLine => ({ status: st.status as CommandLine["status"], path: st.path });
const toSkill = (st: RawSkillState): SkillState => ({ status: st.status as SkillState["status"], edited: st.edited ?? [], agentsFile: st.agentsFile });
export type Blame = Omit<RawBlame, "lines" | "commits"> & { lines: BlameLine[]; commits: Commit[] };
export type SceneMerge = Omit<RawSceneMerge, "conflicts"> & { conflicts: SceneMergeConflict[] };
export type { BlameLine, SceneMergeConflict };
export type DiskUsage = Omit<RawDiskUsage, "pins" | "sparse"> & { pins: string[]; sparse: string[] };
export type { CleanUpResult };
export type { AssetRef, Origin, OriginInput, OriginSaved };
export type AssetReferences = Omit<RawAssetReferences, "uses" | "usedBy" | "unknown"> & { uses: AssetRef[]; usedBy: string[]; unknown: AssetRef[] };
export type Provenance = { enabled: boolean; origins: Origin[] };
export type { DaemonInfo, DiffHunk, DiffLine, FileChange, FileDiff, FileSide, ImageCompare, ImageInfo, ImageLayer, ImageOptions, ImageRef, ImageStats, LineEndingFiles, LineEndingReport, ModelCompare, ModelSide, ModelStats, OpOutcome, OpProgress, Repo, RepoChanged };

export type ExternalFiles = { [K in keyof RawExternalFiles]: string[] };
export type External = Omit<RawExternal, "sparse" | "files"> & { sparse: string[]; files?: ExternalFiles };
export type ExternalsList = { externals: External[]; warnings: string[] };
export type ExternalsOutcome = Omit<RawExternalsOutcome, "results" | "warnings"> & { results: ExternalResult[]; warnings: string[] };
export type { ExternalResult };
// NewExternal is what Add external asks for (`nipa externals add`); sparse
// is optional here.
export type NewExternal = Omit<ExternalInput, "sparse"> & { sparse?: string[] };
export type DetachedKind = "tag" | "commit";

const externalFiles = (f: RawExternalFiles): ExternalFiles => ({
  staged: f.staged ?? [],
  modified: f.modified ?? [],
  deleted: f.deleted ?? [],
  untracked: f.untracked ?? [],
  missing: f.missing ?? [],
  conflicts: f.conflicts ?? [],
});
const external = ({ files, ...e }: RawExternal): External => ({ ...e, sparse: e.sparse ?? [], ...(files ? { files: externalFiles(files) } : {}) });
export const externalsOutcome = (o: RawExternalsOutcome | null | undefined): ExternalsOutcome => ({
  failed: o?.failed ?? 0,
  error: o?.error,
  results: o?.results ?? [],
  warnings: o?.warnings ?? [],
});

export type ChangeSet = {
  branch: string;
  // detached is the tag name or the full commit id while HEAD is detached;
  // detachedKind says which.
  detached?: string;
  detachedKind?: DetachedKind;
  externals?: External[];
  // lineEndings warns about the files just staged; only stage sets it.
  lineEndings?: LineEndingReport;
  pending?: PendingOp;
  pendingRemaining?: number;
  staged: FileChange[];
  unstaged: FileChange[];
  conflicts: string[];
  resolved: string[];
};

// Cancellable is a pending call the UI can abort; Wails cancels the Go
// context, which stops the daemon operation. Wrappers returning one must hand
// the binding's promise back as is (no .then/await), or .cancel is lost; query
// callers wire it to react-query's signal with withAbort (lib/abort.ts).
export type Cancellable<T> = Promise<T> & { cancel?: () => void };

const pendingOp = (op: string | undefined): PendingOp | "" => (op === "merge" || op === "revert" || op === "shelf" ? op : "");

const discarded = (out: LinesDiscarded) => ({ changes: changeSet(out.changes), undoId: out.undoId });

const changeSet = (c: Changes): ChangeSet => ({
  branch: c.branch,
  detached: c.detached || undefined,
  detachedKind: c.detached ? (c.detachedKind === "commit" ? "commit" : "tag") : undefined,
  externals: c.externals?.length ? c.externals.map(external) : undefined,
  lineEndings: c.lineEndings ?? undefined,
  pending: pendingOp(c.pending) || undefined,
  pendingRemaining: c.pendingRemaining ?? 0,
  staged: c.staged ?? [],
  unstaged: c.unstaged ?? [],
  conflicts: c.conflicts ?? [],
  resolved: c.resolved ?? [],
});

export const desktop = {
  connect: (): Promise<DaemonInfo> => Service.Connect(),
  repos: async (): Promise<Repo[]> => (await Service.Repos()) ?? [],
  pickRepo: (): Promise<Repo | null> => Service.PickRepo(),
  addRepo: (path: string): Promise<Repo> => Service.AddRepo(path),
  removeRepo: (root: string): Promise<void> => Service.RemoveRepo(root),

  changes: async (root: string): Promise<ChangeSet> => changeSet(await Service.Changes(root)),
  stage: async (root: string, paths: string[]): Promise<ChangeSet> => changeSet(await Service.Stage(root, paths)),
  unstage: async (root: string, paths: string[]): Promise<ChangeSet> => changeSet(await Service.Unstage(root, paths)),
  discard: async (root: string, paths: string[]): Promise<ChangeSet> => changeSet(await Service.Discard(root, paths)),
  discardLines: async (root: string, selection: { path: string; hash: string; oldLines: number[]; newLines: number[] }): Promise<{ changes: ChangeSet; undoId: string }> =>
    discarded(await Service.DiscardLines(root, selection satisfies RawLineSelection)),
  discardProperty: async (root: string, selection: PropertySelection): Promise<{ changes: ChangeSet; undoId: string }> => discarded(await Service.DiscardProperty(root, selection)),
  undoDiscardLines: async (root: string, undoId: string): Promise<ChangeSet> => changeSet(await Service.UndoDiscardLines(root, undoId)),
  fileDiff: (root: string, path: string): Cancellable<FileDiff | null> => Service.FileDiff(root, path),
  imageDiff: (root: string, old: ImageRef | null, next: ImageRef | null, opts: Partial<ImageOptions> = {}): Cancellable<ImageCompare | null> =>
    Service.ImageDiff(root, old, next, { maxSize: 2048, level: 0, face: 0, ...opts }),
  modelDiff: (root: string, old: ImageRef | null, next: ImageRef | null): Cancellable<ModelCompare | null> => Service.ModelDiff(root, old, next),
  audioDiff: (root: string, old: ImageRef | null, next: ImageRef | null): Cancellable<AudioCompare | null> => Service.AudioDiff(root, old, next),
  videoDiff: (root: string, old: ImageRef | null, next: ImageRef | null): Cancellable<VideoCompare | null> => Service.VideoDiff(root, old, next),
  fontDiff: (root: string, old: ImageRef | null, next: ImageRef | null): Cancellable<FontCompare | null> => Service.FontDiff(root, old, next),
  svgDiff: (root: string, old: ImageRef | null, next: ImageRef | null): Cancellable<SvgCompare | null> => Service.SvgDiff(root, old, next),
  openMedia: (token: string): Promise<void> => Service.OpenMedia(token),
  hasMedia: (token: string): Promise<boolean> => Service.HasMedia(token),
  releaseMedia: (tokens: string[]): Promise<void> => Service.ReleaseMedia(tokens),
  tableDiff: (root: string, old: ImageRef | null, next: ImageRef | null, sheet = ""): Cancellable<TableCompare | null> => Service.TableDiff(root, old, next, sheet),
  sceneDiff: (root: string, old: ImageRef | null, next: ImageRef | null): Cancellable<SceneCompare | null> => Service.SceneDiff(root, old, next),
  metaWarnings: async (root: string): Promise<MetaWarning[]> => (await Service.MetaWarnings(root)) ?? [],
  generatedFolders: async (root: string, paths: string[]): Promise<GeneratedFolder[]> => (await Service.GeneratedFolders(root, paths)) ?? [],
  ignoreFolders: (root: string, patterns: string[]): Promise<number> => Service.IgnoreFolders(root, patterns),
  ignorePaths: async (root: string, targets: IgnoreTarget[], local: boolean): Promise<IgnoreApplied> => {
    const r = await Service.IgnorePaths(root, targets, local);
    return { added: r.added, rules: r.rules ?? [] };
  },
  canImportGitignore: (root: string): Promise<boolean> => Service.CanImportGitignore(root),
  importGitignore: async (root: string): Promise<GitignoreImport> => {
    const r = await Service.ImportGitignore(root);
    return { added: r.added, unsupported: r.unsupported ?? [] };
  },
  pushChecks: async (root: string): Promise<PushChecks> => {
    const c = await Service.PushChecks(root);
    return {
      truncated: c?.truncated ?? false,
      scanned: c?.scanned ?? 0,
      violations: c?.violations ?? [],
      broken: c?.broken ?? [],
      newlyUnused: c?.newlyUnused ?? [],
      warnings: c?.warnings ?? [],
    };
  },
  diskUsage: async (root: string): Promise<DiskUsage> => {
    const u = required(await Service.DiskUsage(root), "disk usage");
    return { ...u, pins: u.pins ?? [], sparse: u.sparse ?? [] };
  },
  cleanUp: async (root: string): Promise<CleanUpResult> => required(await Service.CleanUp(root), "clean-up result"),
  lockStatus: async (root: string): Promise<LockStatus> => {
    const s = await Service.LockStatus(root);
    if (!s) throw new Error("No lock information");
    return { ...s, locks: (s.locks ?? []).map((l) => ({ ...l, requests: l.requests ?? [] })), files: s.files ?? [] };
  },
  lock: async (root: string, branch: string, paths: string[]): Promise<LockResult> => {
    const r = await Service.Lock(root, branch, paths);
    return { locked: r?.locked ?? [], failed: r?.failed ?? [] };
  },
  unlock: (root: string, branch: string, path: string): Promise<void> => Service.Unlock(root, branch, path),
  requestRelease: (root: string, lockId: string, message: string): Promise<void> => Service.RequestRelease(root, lockId, message),
  lockWatches: async (root: string): Promise<LockWatch[]> => (await Service.LockWatches(root)) ?? [],
  watchLock: (root: string, branch: string, path: string): Promise<void> => Service.WatchLock(root, branch, path),
  unwatchLock: (root: string, branch: string, path: string): Promise<void> => Service.UnwatchLock(root, branch, path),
  pickFile: (root: string): Promise<string> => Service.PickFile(root),
  openFile: (root: string, path: string): Promise<void> => Service.OpenFile(root, path),
  openFileAt: (root: string, path: string, line: number): Promise<void> => Service.OpenFileAt(root, path, line),
  blame: async (root: string, path: string, revision = ""): Promise<Blame> => {
    const b = required(await Service.Blame(root, path, revision), "blame");
    return { ...b, lines: b.lines ?? [], commits: (b.commits ?? []).map((c) => ({ ...c, parents: c.parents ?? [] })) };
  },
  revealFile: (root: string, path: string): Promise<void> => Service.RevealFile(root, path),
  files: async (root: string, dir: string): Promise<FileListing> => {
    const l = await Service.Files(root, dir);
    return { dir: l?.dir ?? dir, entries: l?.entries ?? [] };
  },
  fileInfo: async (root: string, branch: string, path: string): Promise<FileDetails> => required(await Service.FileInfo(root, branch, path), "file information"),
  searchFiles: async (root: string, query: string, limit = 50): Promise<FileSearch> => {
    const r = await Service.SearchFiles(root, query, limit);
    return { hits: r?.hits ?? [], truncated: r?.truncated ?? false };
  },
  fileView: (root: string, path: string): Promise<FileDiff | null> => Service.FileView(root, path),
  fileLink: (repoUrl: string, path: string): Promise<string> => Service.FileLink(repoUrl, path),
  restoreRevision: (root: string, path: string, commitId: string): Cancellable<OpOutcome> => Service.RestoreRevision(root, path, commitId),
  assetRefs: async (root: string, path: string): Promise<AssetReferences> => {
    const r = await Service.AssetRefs(root, path);
    return { path: r?.path ?? path, asset: r?.asset ?? false, scanned: r?.scanned ?? 0, truncated: r?.truncated ?? false, partial: r?.partial ?? false, uses: r?.uses ?? [], usedBy: r?.usedBy ?? [], unknown: r?.unknown ?? [] };
  },
  provenance: async (root: string, paths: string[]): Promise<Provenance> => {
    const p = await Service.Provenance(root, paths);
    return { enabled: p?.enabled ?? false, origins: p?.origins ?? [] };
  },
  setProvenance: async (root: string, input: OriginInput): Promise<OriginSaved> => required(await Service.SetProvenance(root, input), "provenance record"),
  accountStatus: async (server: string): Promise<Account> => {
    const a = await Service.AccountStatus(server);
    if (!a) throw new Error("No account information");
    return a;
  },
  signIn: async (server: string, email: string, password: string): Promise<SignInResult> => {
    const r = await Service.SignIn(server, email, password);
    return { mfaRequired: r?.mfaRequired ?? false, challenge: r?.challenge ?? "", expiresIn: r?.expiresIn ?? 0 };
  },
  signInMFA: (server: string, email: string, challenge: string, code: string): Promise<void> => Service.SignInMFA(server, email, challenge, code),
  signInSSH: (server: string, email = ""): Promise<void> => Service.SignInSSH(server, email),
  listProjects: async (server: string): Promise<RemoteProject[]> => (await Service.ListProjects(server)) ?? [],
  remoteBranches: async (server: string, org: string, project: string): Promise<RemoteBranch[]> => (await Service.RemoteBranches(server, org, project)) ?? [],
  remoteTree: async (server: string, org: string, project: string, branch: string, path: string): Promise<RemoteListing> => {
    const l = await Service.RemoteTree(server, org, project, branch, path);
    return { files: l?.files ?? 0, fileBytes: l?.fileBytes ?? 0, dirs: l?.dirs ?? [], hasExternals: l?.hasExternals ?? false };
  },
  // remoteTags pages through a project's tags on any signed-in server (an
  // external's project); after is the previous page's next.
  remoteTags: async (server: string, org: string, project: string, after = ""): Promise<RemoteTagsPage> => {
    const p = await Service.RemoteTags(server, org, project, after);
    return { next: p?.next ?? "", tags: p?.tags ?? [] };
  },
  // remoteCommits pages through a branch's commits on any signed-in server.
  remoteCommits: async (server: string, org: string, project: string, branch: string, start = ""): Promise<HistoryPage> => {
    const page = await Service.RemoteCommits(server, org, project, branch, start);
    return { next: page?.next ?? "", commits: (page?.commits ?? []).map((c) => ({ ...c, parents: c.parents ?? [] })) };
  },
  chooseFolder: (title: string): Promise<string> => Service.ChooseFolder(title),
  clone: (req: Omit<CloneRequest, "externals"> & { externals?: ExternalsMode }): Cancellable<Repo | null> => Service.Clone({ ...req, externals: req.externals ?? "" }),
  setSparse: (root: string, paths: string[]): Cancellable<OpOutcome> => Service.SetSparse(root, paths),
  push: (root: string, message: string): Cancellable<OpOutcome> => Service.Push(root, message),
  update: (root: string, externals: ExternalsMode = ""): Cancellable<OpOutcome> => Service.Update(root, externals),
  history: async (root: string, q: Partial<HistoryQuery>): Promise<HistoryPage> => {
    const page = await Service.History(root, { branch: "", path: "", start: "", limit: 0, ...q });
    return { next: page?.next ?? "", commits: (page?.commits ?? []).map((c) => ({ ...c, parents: c.parents ?? [] })) };
  },
  commitFiles: async (root: string, commitId: string, parent: string): Promise<FileDiff[]> => (await Service.CommitFiles(root, commitId, parent)) ?? [],
  branches: async (root: string): Promise<Branch[]> => (await Service.Branches(root)) ?? [],
  createBranch: async (root: string, name: string, from: { branch?: string; commit?: string } = {}): Promise<Branch> => {
    const b = await Service.CreateBranch(root, name, from.branch ?? "", from.commit ?? "");
    if (!b) throw new Error("The branch was not created");
    return b;
  },
  deleteBranch: (root: string, name: string): Promise<void> => Service.DeleteBranch(root, name),
  switchBranch: (root: string, branch: string): Cancellable<OpOutcome> => Service.SwitchBranch(root, branch),
  tags: async (root: string): Promise<Tag[]> => (await Service.Tags(root)) ?? [],
  createTag: async (root: string, name: string, from: { branch?: string; commit?: string } = {}, message = ""): Promise<Tag> => {
    const t = await Service.CreateTag(root, name, from.branch ?? "", from.commit ?? "", message);
    if (!t) throw new Error("The tag was not created");
    return t;
  },
  deleteTag: (root: string, name: string): Promise<void> => Service.DeleteTag(root, name),
  checkoutTag: (root: string, tag: string): Cancellable<OpOutcome> => Service.CheckoutTag(root, tag),
  mergeRequests: async (root: string, f: Partial<MergeRequestFilter>): Promise<MergeRequestPage> => {
    const page = await Service.MergeRequests(root, { status: "", search: "", author: "", after: 0, ...f });
    return { next: page?.next ?? 0, items: (page?.items ?? []).map(mergeRequest) };
  },
  members: async (root: string, query = ""): Promise<Person[]> => (await Service.Members(root, query)) ?? [],
  searchIssues: async (root: string, query: string): Promise<IssueSearch> => {
    const r = await Service.SearchIssues(root, query);
    return { configured: r?.configured ?? false, supported: r?.supported ?? false, unavailable: r?.unavailable ?? false, issues: r?.issues ?? [] };
  },
  resolveIssues: async (root: string, keys: string[]): Promise<Issue[]> => (await Service.ResolveIssues(root, keys)) ?? [],
  issueBranch: async (root: string, key: string, name = ""): Promise<IssueBranch> => required(await Service.IssueBranch(root, key, name), "branch name"),
  assignMergeRequest: async (root: string, number: number, userIds: string[]): Promise<MergeRequest> => mergeRequest(required(await Service.AssignMergeRequest(root, number, userIds), "merge request")),
  requestReview: (root: string, number: number, userId: string): Promise<void> => Service.RequestReview(root, number, userId),
  projectActivity: async (root: string, since: string): Promise<Feed> => {
    const f: RawFeed | null = await Service.ProjectActivity(root, since);
    return { events: f?.events ?? [], truncated: !!f?.truncated, partial: !!f?.partial };
  },
  mergeRequest: async (root: string, number: number): Promise<MergeRequestDetail> => detail(await Service.MergeRequest(root, number)),
  mergeRequestActivity: async (root: string, number: number): Promise<Activity> => {
    const a: RawActivity | null = await Service.MergeRequestActivity(root, number);
    return { reviews: a?.reviews ?? [], threads: (a?.threads ?? []).map(thread), timeline: a?.timeline ?? [], checks: a?.checks ?? [] };
  },
  mergeRequestCommits: async (root: string, number: number): Promise<Commit[]> => ((await Service.MergeRequestCommits(root, number)) ?? []).map((c) => ({ ...c, parents: c.parents ?? [] })),
  revisionFiles: async (root: string, oldRev: string, newRev: string): Promise<FileDiff[]> => (await Service.RevisionFiles(root, oldRev, newRev)) ?? [],
  createMergeRequest: async (root: string, req: NewMergeRequest): Promise<MergeRequest> => mergeRequest(required(await Service.CreateMergeRequest(root, req), "merge request")),
  editMergeRequest: async (root: string, number: number, title: string, description: string): Promise<MergeRequest> =>
    mergeRequest(required(await Service.EditMergeRequest(root, number, title, description), "merge request")),
  setDraft: async (root: string, number: number, draft: boolean): Promise<MergeRequest> => mergeRequest(required(await Service.SetDraft(root, number, draft), "merge request")),
  mergeMergeRequest: async (root: string, number: number, strategy: string, deleteSource: boolean): Promise<MergeRequestDetail> =>
    detail(await Service.MergeMergeRequest(root, number, strategy, deleteSource)),
  closeMergeRequest: (root: string, number: number): Promise<void> => Service.CloseMergeRequest(root, number),
  reopenMergeRequest: (root: string, number: number): Promise<void> => Service.ReopenMergeRequest(root, number),
  submitReview: (root: string, number: number, state: "approved" | "changes_requested" | "commented", body: string): Promise<void> => Service.SubmitReview(root, number, state, body),
  comment: async (root: string, number: number, input: Partial<CommentInput> & { body: string }): Promise<Thread> =>
    thread(required(await Service.Comment(root, number, { path: "", oldLine: 0, newLine: 0, ...input }), "comment")),
  reply: async (root: string, number: number, threadId: string, body: string): Promise<Comment> => required(await Service.Reply(root, number, threadId, body), "reply"),
  resolveThread: (root: string, number: number, threadId: string, resolved: boolean): Promise<void> => Service.ResolveThread(root, number, threadId, resolved),
  revert: (root: string, req: Partial<RevertRequest>): Cancellable<OpOutcome> => Service.Revert(root, { target: "", mode: "", ...req }),
  merge: (root: string, source: string): Cancellable<OpOutcome> => Service.Merge(root, source),
  abortMerge: (root: string): Cancellable<OpOutcome> => Service.AbortMerge(root),
  conflicts: async (root: string): Promise<ConflictSet> => {
    const set = await Service.Conflicts(root);
    const op = pendingOp(set?.op);
    const none = { id: "", label: "" };
    return { base: set?.base ?? none, ours: set?.ours ?? none, theirs: set?.theirs ?? none, op, files: set?.files ?? [] };
  },
  shelves: async (root: string): Promise<ShelfList> => {
    const l = await Service.Shelves(root);
    return { applying: l?.applying ?? "", shelves: (l?.shelves ?? []).map((sh) => ({ ...sh, entries: sh.entries ?? [] })) };
  },
  shelve: (root: string, input: Partial<ShelveInput>): Cancellable<OpOutcome> => Service.Shelve(root, { name: "", paths: [], includeUntracked: false, ...input }),
  applyShelf: (root: string, id: string, keep: boolean): Cancellable<OpOutcome> => Service.ApplyShelf(root, id, keep),
  abortShelfApply: (root: string): Cancellable<OpOutcome> => Service.AbortShelfApply(root),
  externals: async (root: string): Promise<ExternalsList> => {
    const l = await Service.Externals(root);
    return { externals: (l?.externals ?? []).map(external), warnings: l?.warnings ?? [] };
  },
  // externalsStatus is externals plus each nested copy's file status (it
  // hashes their files: ask on demand).
  externalsStatus: async (root: string): Promise<ExternalsList> => {
    const l = await Service.ExternalsStatus(root);
    return { externals: (l?.externals ?? []).map(external), warnings: l?.warnings ?? [] };
  },
  syncExternals: (root: string, paths: string[] = [], force = false): Cancellable<OpOutcome> => Service.SyncExternals(root, paths, force),
  addExternal: (root: string, input: NewExternal): Cancellable<OpOutcome> => Service.AddExternal(root, { ...input, sparse: input.sparse ?? [] }),
  editExternal: (root: string, input: NewExternal): Cancellable<OpOutcome> => Service.EditExternal(root, { ...input, sparse: input.sparse ?? [] }),
  bumpExternals: (root: string, paths: string[] = [], force = false): Cancellable<OpOutcome> => Service.BumpExternals(root, paths, force),
  removeExternal: (root: string, path: string, keepFiles: boolean): Promise<ExternalResult> => Service.RemoveExternal(root, path, keepFiles),
  pinExternals: async (root: string, paths: string[]): Promise<ExternalsOutcome> => externalsOutcome(await Service.PinExternals(root, paths)),
  dropShelf: (root: string, id: string): Promise<void> => Service.DropShelf(root, id),
  shelfFiles: async (root: string, id: string): Promise<FileDiff[]> => (await Service.ShelfFiles(root, id)) ?? [],
  syncPlan: async (root: string, target: { branch?: string; tag?: string } = {}): Promise<string[]> =>
    (await Service.SyncPlan(root, target.branch ?? "", target.tag ?? ""))?.overwritten ?? [],
  conflictTexts: async (root: string, path: string): Promise<ConflictTexts> => required(await Service.ConflictTexts(root, path), "file versions"),
  conflictDiff: (root: string, path: string): Cancellable<FileDiff | null> => Service.ConflictDiff(root, path),
  mergeScene: async (root: string, path: string): Promise<SceneMerge> => {
    const m = required(await Service.MergeScene(root, path), "scene merge");
    return { ...m, conflicts: m.conflicts ?? [] };
  },
  resolveConflict: async (root: string, path: string, choice: ResolveChoice, content = ""): Promise<ChangeSet> =>
    changeSet(await Service.ResolveConflict(root, { path, choice, content })),

  activity: async (): Promise<RepoActivity[]> => ((await Service.Activity()) ?? []).map(activity),
  settings: async (): Promise<Settings> => settings(await Service.Settings()),
  uiState: async (): Promise<Record<string, string>> => {
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries((await Service.UIState()) ?? {})) if (typeof v === "string") out[k] = v;
    return out;
  },
  saveUIState: (state: Record<string, string>): Promise<void> => Service.SaveUIState(state),
  setZoom: (level: number): Promise<void> => Service.SetZoom(level),
  saveSettings: async (s: Settings): Promise<Settings> => settings(await Service.SaveSettings(s)),
  uploadWorkers: (): Promise<number> => Service.UploadWorkers(),
  setUploadWorkers: (n: number): Promise<void> => Service.SetUploadWorkers(n),
  downloadWorkers: (): Promise<number> => Service.DownloadWorkers(),
  setDownloadWorkers: (n: number): Promise<void> => Service.SetDownloadWorkers(n),
  restartDaemon: (): Promise<DaemonInfo> => Service.RestartDaemon(),
  llmSettings: async (): Promise<LLMSettings> => required(await Service.LLMSettings(), "AI settings"),
  setLLM: async (endpoint: string, model: string): Promise<LLMSettings> => required(await Service.SetLLM(endpoint, model), "AI settings"),
  setLLMKey: (key: string): Promise<void> => Service.SetLLMKey(key),
  clearLLMKey: (): Promise<void> => Service.ClearLLMKey(),
  testLLM: (endpoint: string, model: string, key: string): Promise<void> => Service.TestLLM(endpoint, model, key),
  generateCommitMessage: async (root: string): Promise<Draft> => required(await Service.GenerateCommitMessage(root), "draft"),
  generateMergeRequest: async (root: string, source: string, target: string): Promise<Draft> => required(await Service.GenerateMergeRequest(root, source, target), "draft"),
  chooseProgram: (): Promise<string> => Service.ChooseProgram(),
  commandLine: async (): Promise<CommandLine> => toCommandLine(await Service.CommandLine()),
  installCommandLine: async (): Promise<CommandLine> => toCommandLine(await Service.InstallCommandLine()),
  skillStatus: async (root: string): Promise<SkillState> => toSkill(await Service.SkillStatus(root)),
  installSkill: async (root: string, agentsFile: boolean, force: boolean): Promise<SkillState> => toSkill(await Service.InstallSkill(root, agentsFile, force)),
  globalSkillStatus: async (): Promise<SkillState> => toSkill(await Service.GlobalSkillStatus()),
  installGlobalSkill: async (force: boolean): Promise<SkillState> => toSkill(await Service.InstallGlobalSkill(force)),
  ignoreRules: (root: string): Promise<IgnoreRules> => Service.IgnoreRules(root),
  saveIgnoreRules: (root: string, rules: IgnoreRules): Promise<void> => Service.SaveIgnoreRules(root, rules),
  openLink: (raw: string): Promise<Navigation> => Service.OpenLink(raw),
  takeNavigation: (): Promise<Navigation | null> => Service.TakeNavigation(),
  updateStatus: async (): Promise<UpdateState> => updateState(await Service.UpdateStatus()),
  checkForUpdate: async (): Promise<UpdateState> => updateState(await Service.CheckForUpdate()),
  installUpdate: async (): Promise<UpdateState> => updateState(await Service.InstallUpdate()),
  restartToUpdate: (): Promise<void> => Service.RestartToUpdate(),
  openUpdatePage: (): Promise<void> => Service.OpenUpdatePage(),

  onRepoActivity: (fn: (a: RepoActivity) => void): (() => void) => Events.On("repo:activity", (ev) => fn(activity(ev.data))),
  onNavigate: (fn: () => void): (() => void) => Events.On("app:navigate", () => fn()),
  onRepoChanged: (fn: (change: RepoChanged) => void): (() => void) => Events.On("repo:changed", (ev) => fn(ev.data)),
  onOpProgress: (fn: (progress: OpProgress) => void): (() => void) => Events.On("op:progress", (ev) => fn(ev.data)),
  onUpdate: (fn: (state: UpdateState) => void): (() => void) => Events.On("update:state", (ev) => fn(updateState(ev.data))),
};
