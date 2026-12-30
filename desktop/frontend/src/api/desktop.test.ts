import { beforeEach, describe, expect, it, vi } from "vitest";

const service = vi.hoisted(() => ({
  Connect: vi.fn(),
  Shelves: vi.fn(),
  Shelve: vi.fn(),
  ApplyShelf: vi.fn(),
  AbortShelfApply: vi.fn(),
  DropShelf: vi.fn(),
  ShelfFiles: vi.fn(),
  RemoteTags: vi.fn(),
  RemoteCommits: vi.fn(),
  EditExternal: vi.fn(),
  SyncPlan: vi.fn(),
  Repos: vi.fn(),
  PickRepo: vi.fn(),
  AddRepo: vi.fn(),
  RemoveRepo: vi.fn(),
  Changes: vi.fn(),
  Stage: vi.fn(),
  Unstage: vi.fn(),
  Discard: vi.fn(),
  FileDiff: vi.fn(),
  ImageDiff: vi.fn(),
  ModelDiff: vi.fn(),
  AudioDiff: vi.fn(),
  TableDiff: vi.fn(),
  MetaWarnings: vi.fn(),
  PushChecks: vi.fn(),
  DiskUsage: vi.fn(),
  CleanUp: vi.fn(),
  LLMSettings: vi.fn(),
  SetLLM: vi.fn(),
  SetLLMKey: vi.fn(),
  ClearLLMKey: vi.fn(),
  TestLLM: vi.fn(),
  GenerateCommitMessage: vi.fn(),
  GenerateMergeRequest: vi.fn(),
  LockStatus: vi.fn(),
  Lock: vi.fn(),
  SearchFiles: vi.fn(),
  Unlock: vi.fn(),
  PickFile: vi.fn(),
  OpenFile: vi.fn(),
  OpenFileAt: vi.fn(),
  Blame: vi.fn(),
  MergeScene: vi.fn(),
  RevealFile: vi.fn(),
  Files: vi.fn(),
  FileInfo: vi.fn(),
  FileView: vi.fn(),
  FileLink: vi.fn(),
  RestoreRevision: vi.fn(),
  AssetRefs: vi.fn(),
  Provenance: vi.fn(),
  SetProvenance: vi.fn(),
  AccountStatus: vi.fn(),
  SignIn: vi.fn(),
  SignInMFA: vi.fn(),
  SignInSSH: vi.fn(),
  ListProjects: vi.fn(),
  RemoteBranches: vi.fn(),
  RemoteTree: vi.fn(),
  ChooseFolder: vi.fn(),
  Clone: vi.fn(),
  SetSparse: vi.fn(),
  Push: vi.fn(),
  Update: vi.fn(),
  Merge: vi.fn(),
  AbortMerge: vi.fn(),
  Conflicts: vi.fn(),
  ConflictTexts: vi.fn(),
  ConflictDiff: vi.fn(),
  ResolveConflict: vi.fn(),
  History: vi.fn(),
  CommitFiles: vi.fn(),
  Branches: vi.fn(),
  CreateBranch: vi.fn(),
  DeleteBranch: vi.fn(),
  SwitchBranch: vi.fn(),
  Tags: vi.fn(),
  CreateTag: vi.fn(),
  DeleteTag: vi.fn(),
  CheckoutTag: vi.fn(),
  Revert: vi.fn(),
  MergeRequests: vi.fn(),
  MergeRequest: vi.fn(),
  MergeRequestActivity: vi.fn(),
  MergeRequestCommits: vi.fn(),
  RevisionFiles: vi.fn(),
  CreateMergeRequest: vi.fn(),
  EditMergeRequest: vi.fn(),
  SetDraft: vi.fn(),
  MergeMergeRequest: vi.fn(),
  CloseMergeRequest: vi.fn(),
  ReopenMergeRequest: vi.fn(),
  SubmitReview: vi.fn(),
  Comment: vi.fn(),
  Reply: vi.fn(),
  ResolveThread: vi.fn(),
  Activity: vi.fn(),
  Settings: vi.fn(),
  SaveSettings: vi.fn(),
  UploadWorkers: vi.fn(),
  SetUploadWorkers: vi.fn(),
  DownloadWorkers: vi.fn(),
  SetDownloadWorkers: vi.fn(),
  RestartDaemon: vi.fn(),
  ChooseProgram: vi.fn(),
  CommandLine: vi.fn(),
  InstallCommandLine: vi.fn(),
  SkillStatus: vi.fn(),
  InstallSkill: vi.fn(),
  GlobalSkillStatus: vi.fn(),
  InstallGlobalSkill: vi.fn(),
  IgnoreRules: vi.fn(),
  IgnorePaths: vi.fn(),
  SaveIgnoreRules: vi.fn(),
  OpenLink: vi.fn(),
  TakeNavigation: vi.fn(),
  UpdateStatus: vi.fn(),
  CheckForUpdate: vi.fn(),
  InstallUpdate: vi.fn(),
  RestartToUpdate: vi.fn(),
  OpenUpdatePage: vi.fn(),
  Externals: vi.fn(),
  SyncExternals: vi.fn(),
  PinExternals: vi.fn(),
  ExternalsStatus: vi.fn(),
  AddExternal: vi.fn(),
  BumpExternals: vi.fn(),
  RemoveExternal: vi.fn(),
}));
vi.mock("../../bindings/github.com/nipalab/nipa/desktop/internal/service", () => ({ Service: service }));

const events = vi.hoisted(() => ({ On: vi.fn() }));
vi.mock("@wailsio/runtime", () => ({ Events: events }));

import { desktop, updateState } from "./desktop";

beforeEach(() => vi.resetAllMocks());

describe("desktop api", () => {
  it("forwards calls to the bound service", async () => {
    service.Connect.mockResolvedValue({ version: "v1" });
    service.PickRepo.mockResolvedValue(null);
    service.AddRepo.mockResolvedValue({ root: "/a" });
    service.RemoveRepo.mockResolvedValue(undefined);

    expect(await desktop.connect()).toEqual({ version: "v1" });
    expect(await desktop.pickRepo()).toBeNull();
    expect(await desktop.addRepo("/a/sub")).toEqual({ root: "/a" });
    await desktop.removeRepo("/a");
    expect(service.AddRepo).toHaveBeenCalledWith("/a/sub");
    expect(service.RemoveRepo).toHaveBeenCalledWith("/a");
  });

  it("normalises a null repository list", async () => {
    service.Repos.mockResolvedValueOnce(null).mockResolvedValueOnce([{ root: "/a" }]);
    expect(await desktop.repos()).toEqual([]);
    expect(await desktop.repos()).toEqual([{ root: "/a" }]);
  });

  it("fills missing change lists", async () => {
    service.Changes.mockResolvedValue({ branch: "main", detached: "", staged: null, unstaged: null, conflicts: null });
    const empty = { branch: "main", detached: undefined, pending: undefined, pendingRemaining: 0, staged: [], unstaged: [], conflicts: [], resolved: [] };
    expect(await desktop.changes("/a")).toEqual(empty);

    const full = { branch: "dev", detached: "v1", detachedKind: "tag", pending: "merge", pendingRemaining: 0, staged: [{ path: "x" }], unstaged: [{ path: "y" }], conflicts: ["z"], resolved: ["z"] };
    service.Stage.mockResolvedValue(full);
    service.Unstage.mockResolvedValue(full);
    service.Discard.mockResolvedValue(full);
    expect(await desktop.stage("/a", ["y"])).toEqual(full);
    expect(await desktop.unstage("/a", ["x"])).toEqual(full);
    expect(await desktop.discard("/a", ["y"])).toEqual(full);
    expect(service.Stage).toHaveBeenCalledWith("/a", ["y"]);
    expect(service.Unstage).toHaveBeenCalledWith("/a", ["x"]);
    expect(service.Discard).toHaveBeenCalledWith("/a", ["y"]);
  });

  it("maps the detached head kind and the status externals", async () => {
    service.Changes.mockResolvedValue({ branch: "main", detached: "4fz1k9q2abcdef", detachedKind: "commit", externals: [{ path: "lib", state: "missing", sparse: null }] });
    const c = await desktop.changes("/a");
    expect(c.detached).toBe("4fz1k9q2abcdef");
    expect(c.detachedKind).toBe("commit");
    expect(c.externals).toEqual([{ path: "lib", state: "missing", sparse: [] }]);
    service.Changes.mockResolvedValue({ branch: "main", detached: "v2" });
    expect((await desktop.changes("/a")).detachedKind).toBe("tag");
  });

  it("lists, syncs and pins externals", async () => {
    service.Externals.mockResolvedValueOnce(null).mockResolvedValueOnce({ externals: [{ path: "lib", sparse: ["a"] }], warnings: ["w"] });
    expect(await desktop.externals("/a")).toEqual({ externals: [], warnings: [] });
    expect(await desktop.externals("/a")).toEqual({ externals: [{ path: "lib", sparse: ["a"] }], warnings: ["w"] });

    const call = Object.assign(Promise.resolve({ externals: { results: [], warnings: [], failed: 0 } }), { cancel: vi.fn() });
    service.SyncExternals.mockReturnValue(call);
    expect(desktop.syncExternals("/a")).toBe(call);
    expect(service.SyncExternals).toHaveBeenCalledWith("/a", [], false);
    desktop.syncExternals("/a", ["lib"], true);
    expect(service.SyncExternals).toHaveBeenLastCalledWith("/a", ["lib"], true);

    service.PinExternals.mockResolvedValueOnce(null).mockResolvedValueOnce({ results: [{ path: "lib", action: "pinned" }], warnings: null, failed: 0 });
    expect(await desktop.pinExternals("/a", ["lib"])).toEqual({ results: [], warnings: [], failed: 0, error: undefined });
    expect(await desktop.pinExternals("/a", ["lib"])).toEqual({ results: [{ path: "lib", action: "pinned" }], warnings: [], failed: 0 });
    expect(service.PinExternals).toHaveBeenCalledWith("/a", ["lib"]);
  });

  it("adds, bumps, removes externals and reads their file status", async () => {
    service.ExternalsStatus.mockResolvedValueOnce(null).mockResolvedValueOnce({
      externals: [
        { path: "lib", sparse: null, files: { staged: null, modified: ["a"], deleted: null, untracked: ["b"], missing: null, conflicts: null } },
        { path: "art", sparse: [], files: null },
      ],
      warnings: null,
    });
    expect(await desktop.externalsStatus("/a")).toEqual({ externals: [], warnings: [] });
    expect(await desktop.externalsStatus("/a")).toEqual({
      externals: [
        { path: "lib", sparse: [], files: { staged: [], modified: ["a"], deleted: [], untracked: ["b"], missing: [], conflicts: [] } },
        { path: "art", sparse: [] },
      ],
      warnings: [],
    });

    const call = Object.assign(Promise.resolve({}), { cancel: vi.fn() });
    service.AddExternal.mockReturnValue(call);
    expect(desktop.addExternal("/a", { path: "lib", url: "../lib", tag: "v1" })).toBe(call);
    expect(service.AddExternal).toHaveBeenCalledWith("/a", { path: "lib", url: "../lib", tag: "v1", sparse: [] });
    desktop.addExternal("/a", { path: "lib", url: "../lib", sparse: ["x"] });
    expect(service.AddExternal).toHaveBeenLastCalledWith("/a", { path: "lib", url: "../lib", sparse: ["x"] });
    service.EditExternal.mockReturnValue(call);
    expect(desktop.editExternal("/a", { path: "lib", url: "/o/lib", commit: "c1" })).toBe(call);
    expect(service.EditExternal).toHaveBeenCalledWith("/a", { path: "lib", url: "/o/lib", commit: "c1", sparse: [] });

    service.BumpExternals.mockReturnValue(call);
    expect(desktop.bumpExternals("/a")).toBe(call);
    expect(service.BumpExternals).toHaveBeenCalledWith("/a", [], false);
    desktop.bumpExternals("/a", ["lib"], true);
    expect(service.BumpExternals).toHaveBeenLastCalledWith("/a", ["lib"], true);

    service.RemoveExternal.mockResolvedValue({ path: "lib", action: "removed" });
    expect(await desktop.removeExternal("/a", "lib", true)).toEqual({ path: "lib", action: "removed" });
    expect(service.RemoveExternal).toHaveBeenCalledWith("/a", "lib", true);
  });

  it("forwards diffs and operations", async () => {
    service.FileDiff.mockResolvedValue(null);
    service.Push.mockResolvedValue({ commitId: "c1" });
    service.Update.mockResolvedValue({ branch: "main" });
    expect(await desktop.fileDiff("/a", "x")).toBeNull();
    expect(await desktop.push("/a", "msg")).toEqual({ commitId: "c1" });
    expect(await desktop.update("/a")).toEqual({ branch: "main" });
    expect(service.Update).toHaveBeenLastCalledWith("/a", "");
    await desktop.update("/a", "none");
    expect(service.Update).toHaveBeenLastCalledWith("/a", "none");
    expect(service.Push).toHaveBeenCalledWith("/a", "msg");
  });

  it("loads models", async () => {
    service.ModelDiff.mockResolvedValue({ old: null, new: null });
    const ref = { source: "working", path: "a.glb" };
    expect(await desktop.modelDiff("/a", null, ref)).toEqual({ old: null, new: null });
    expect(service.ModelDiff).toHaveBeenCalledWith("/a", null, ref);
  });

  it("loads audio, tables and Unity warnings", async () => {
    const ref = { source: "working", path: "a.wav" };
    service.AudioDiff.mockResolvedValue({ old: null, new: null });
    service.TableDiff.mockResolvedValue({ rows: [] });
    service.MetaWarnings.mockResolvedValueOnce(null).mockResolvedValueOnce([{ path: "Assets/a" }]);
    expect(await desktop.audioDiff("/a", ref, null)).toEqual({ old: null, new: null });
    expect(await desktop.tableDiff("/a", null, ref)).toEqual({ rows: [] });
    expect(await desktop.metaWarnings("/a")).toEqual([]);
    expect(await desktop.metaWarnings("/a")).toEqual([{ path: "Assets/a" }]);
    expect(service.AudioDiff).toHaveBeenCalledWith("/a", ref, null);
    expect(service.TableDiff).toHaveBeenCalledWith("/a", null, ref, "");
  });

  it("loads push checks with empty lists for nulls", async () => {
    const violation = { path: "a.png", rule: "textures", limit: "power_of_two", actual: "6x4", max: "", message: "not a power of two" };
    service.PushChecks.mockResolvedValueOnce(null).mockResolvedValueOnce({
      violations: [violation],
      broken: null,
      newlyUnused: ["old.png"],
      warnings: null,
      truncated: true,
      scanned: 4,
    });
    expect(await desktop.pushChecks("/a")).toEqual({ truncated: false, scanned: 0, violations: [], broken: [], newlyUnused: [], warnings: [] });
    expect(await desktop.pushChecks("/a")).toEqual({ truncated: true, scanned: 4, violations: [violation], broken: [], newlyUnused: ["old.png"], warnings: [] });
    expect(service.PushChecks).toHaveBeenCalledWith("/a");
  });

  it("reports disk usage and cleans up", async () => {
    service.DiskUsage.mockResolvedValueOnce({ workingFiles: 2, workingBytes: 10, cacheObjects: 1, cacheBytes: 4, pins: null, sparse: null })
      .mockResolvedValueOnce({ workingFiles: 0, workingBytes: 0, cacheObjects: 0, cacheBytes: 0, pins: ["art"], sparse: ["code"] })
      .mockResolvedValueOnce(null);
    expect(await desktop.diskUsage("/a")).toEqual({ workingFiles: 2, workingBytes: 10, cacheObjects: 1, cacheBytes: 4, pins: [], sparse: [] });
    expect(await desktop.diskUsage("/a")).toEqual({ workingFiles: 0, workingBytes: 0, cacheObjects: 0, cacheBytes: 0, pins: ["art"], sparse: ["code"] });
    await expect(desktop.diskUsage("/a")).rejects.toThrow("No disk usage");
    expect(service.DiskUsage).toHaveBeenCalledWith("/a");
    service.CleanUp.mockResolvedValueOnce({ objects: 3, bytes: 9, skipped: false, reason: "" }).mockResolvedValueOnce(null);
    expect(await desktop.cleanUp("/a")).toEqual({ objects: 3, bytes: 9, skipped: false, reason: "" });
    await expect(desktop.cleanUp("/a")).rejects.toThrow("No clean-up result");
    expect(service.CleanUp).toHaveBeenCalledWith("/a");
  });

  it("locks, releases and opens files", async () => {
    service.LockStatus.mockResolvedValueOnce({ userId: "me", branch: "main", locks: null, files: null }).mockResolvedValueOnce(null);
    expect(await desktop.lockStatus("/a")).toEqual({ userId: "me", branch: "main", locks: [], files: [] });
    await expect(desktop.lockStatus("/a")).rejects.toThrow("No lock information");
    service.Lock.mockResolvedValueOnce({ locked: null, failed: null }).mockResolvedValueOnce({ locked: ["x"], failed: [] });
    expect(await desktop.lock("/a", "main", ["x"])).toEqual({ locked: [], failed: [] });
    expect(await desktop.lock("/a", "main", ["x"])).toEqual({ locked: ["x"], failed: [] });
    expect(service.Lock).toHaveBeenCalledWith("/a", "main", ["x"]);
    service.Unlock.mockResolvedValue(undefined);
    await desktop.unlock("/a", "", "x");
    expect(service.Unlock).toHaveBeenCalledWith("/a", "", "x");
    service.PickFile.mockResolvedValue("art/a.psd");
    expect(await desktop.pickFile("/a")).toBe("art/a.psd");
    service.OpenFile.mockResolvedValue(undefined);
    await desktop.openFile("/a", "art/a.psd");
    expect(service.OpenFile).toHaveBeenCalledWith("/a", "art/a.psd");
  });

  it("browses files and restores versions", async () => {
    service.Files.mockResolvedValueOnce({ dir: "a", entries: null }).mockResolvedValueOnce(null);
    expect(await desktop.files("/r", "a")).toEqual({ dir: "a", entries: [] });
    expect(await desktop.files("/r", "b")).toEqual({ dir: "b", entries: [] });
    service.FileInfo.mockResolvedValueOnce({ entry: { path: "a/x" }, lastCommit: null }).mockResolvedValueOnce(null);
    expect((await desktop.fileInfo("/r", "art", "a/x")).entry.path).toBe("a/x");
    expect(service.FileInfo).toHaveBeenCalledWith("/r", "art", "a/x");
    await expect(desktop.fileInfo("/r", "art", "a/x")).rejects.toThrow("No file information");
    service.FileView.mockResolvedValue(null);
    expect(await desktop.fileView("/r", "a/x")).toBeNull();
    service.FileLink.mockResolvedValue("nipa://h/o/p/file/a/x");
    expect(await desktop.fileLink("https://h/o/p", "a/x")).toBe("nipa://h/o/p/file/a/x");
    service.RevealFile.mockResolvedValue(undefined);
    await desktop.revealFile("/r", "a/x");
    expect(service.RevealFile).toHaveBeenCalledWith("/r", "a/x");
    service.SearchFiles.mockResolvedValueOnce({ hits: null, truncated: true }).mockResolvedValueOnce(null);
    expect(await desktop.searchFiles("/r", "hero", 8)).toEqual({ hits: [], truncated: true });
    expect(service.SearchFiles).toHaveBeenCalledWith("/r", "hero", 8);
    expect(await desktop.searchFiles("/r", "hero")).toEqual({ hits: [], truncated: false });
    expect(service.SearchFiles).toHaveBeenLastCalledWith("/r", "hero", 50);
    service.RestoreRevision.mockResolvedValue({ commitId: "c1" });
    expect(await desktop.restoreRevision("/r", "a/x", "c1")).toEqual({ commitId: "c1" });
    expect(service.RestoreRevision).toHaveBeenCalledWith("/r", "a/x", "c1");
  });

  it("reads references and provenance", async () => {
    service.AssetRefs.mockResolvedValueOnce({ path: "a.png", asset: true, scanned: 3, truncated: false, partial: true, uses: null, usedBy: ["s.tscn"], unknown: null }).mockResolvedValueOnce(null);
    expect(await desktop.assetRefs("/r", "a.png")).toEqual({ path: "a.png", asset: true, scanned: 3, truncated: false, partial: true, uses: [], usedBy: ["s.tscn"], unknown: [] });
    expect(service.AssetRefs).toHaveBeenCalledWith("/r", "a.png");
    expect(await desktop.assetRefs("/r", "b.png")).toEqual({ path: "b.png", asset: false, scanned: 0, truncated: false, partial: false, uses: [], usedBy: [], unknown: [] });
    service.Provenance.mockResolvedValueOnce({ enabled: true, origins: null }).mockResolvedValueOnce(null);
    expect(await desktop.provenance("/r", ["a.png"])).toEqual({ enabled: true, origins: [] });
    expect(await desktop.provenance("/r", ["a.png"])).toEqual({ enabled: false, origins: [] });
    const input = { path: "a.png", tool: "ComfyUI", model: "", seed: "", license: "", prompt: "", note: "", humanEdited: false };
    service.SetProvenance.mockResolvedValueOnce({ created: true, origin: { path: "a.png" } }).mockResolvedValueOnce(null);
    expect((await desktop.setProvenance("/r", input)).created).toBe(true);
    expect(service.SetProvenance).toHaveBeenCalledWith("/r", input);
    await expect(desktop.setProvenance("/r", input)).rejects.toThrow("No provenance record");
  });

  it("signs in, browses servers and clones", async () => {
    service.AccountStatus.mockResolvedValueOnce({ signedIn: true }).mockResolvedValueOnce(null);
    expect(await desktop.accountStatus("h")).toEqual({ signedIn: true });
    await expect(desktop.accountStatus("h")).rejects.toThrow("No account information");
    service.SignIn.mockResolvedValueOnce(null).mockResolvedValueOnce({ mfaRequired: true, challenge: "ch", expiresIn: 300 });
    service.SignInMFA.mockResolvedValue(undefined);
    service.SignInSSH.mockResolvedValue(undefined);
    expect(await desktop.signIn("h", "a", "p")).toEqual({ mfaRequired: false, challenge: "", expiresIn: 0 });
    expect(await desktop.signIn("h", "a", "p")).toEqual({ mfaRequired: true, challenge: "ch", expiresIn: 300 });
    await desktop.signInMFA("h", "a", "ch", "123456");
    await desktop.signInSSH("h");
    expect(service.SignIn).toHaveBeenCalledWith("h", "a", "p");
    expect(service.SignInMFA).toHaveBeenCalledWith("h", "a", "ch", "123456");
    expect(service.SignInSSH).toHaveBeenCalledWith("h", "");
    service.ListProjects.mockResolvedValueOnce(null);
    service.RemoteBranches.mockResolvedValueOnce(null);
    expect(await desktop.listProjects("h")).toEqual([]);
    expect(await desktop.remoteBranches("h", "o", "p")).toEqual([]);
    service.RemoteTree.mockResolvedValueOnce(null).mockResolvedValueOnce({ dirs: [{ name: "a", path: "a" }], files: 1, fileBytes: 2 });
    expect(await desktop.remoteTree("h", "o", "p", "", "")).toEqual({ dirs: [], files: 0, fileBytes: 0, hasExternals: false });
    expect(await desktop.remoteTree("h", "o", "p", "main", "a")).toEqual({ dirs: [{ name: "a", path: "a" }], files: 1, fileBytes: 2, hasExternals: false });
    expect(service.RemoteTree).toHaveBeenLastCalledWith("h", "o", "p", "main", "a");
    service.ChooseFolder.mockResolvedValue("/x");
    expect(await desktop.chooseFolder("t")).toBe("/x");
    const req = { server: "h", org: "o", project: "p", branch: "", sparse: [], target: "/t" };
    service.Clone.mockResolvedValue({ root: "/t" });
    expect(await desktop.clone(req)).toEqual({ root: "/t" });
    expect(service.Clone).toHaveBeenLastCalledWith({ ...req, externals: "" });
    await desktop.clone({ ...req, externals: "all" });
    expect(service.Clone).toHaveBeenLastCalledWith({ ...req, externals: "all" });
    service.RemoteTags.mockResolvedValueOnce(null).mockResolvedValueOnce({ tags: [{ name: "v1" }], next: "c" });
    expect(await desktop.remoteTags("h", "o", "p")).toEqual({ tags: [], next: "" });
    expect(await desktop.remoteTags("h", "o", "p", "x")).toEqual({ tags: [{ name: "v1" }], next: "c" });
    expect(service.RemoteTags).toHaveBeenLastCalledWith("h", "o", "p", "x");
    service.RemoteCommits.mockResolvedValueOnce(null).mockResolvedValueOnce({ commits: [{ id: "c1", parents: null }], next: "c0" });
    expect(await desktop.remoteCommits("h", "o", "p", "main")).toEqual({ commits: [], next: "" });
    expect(await desktop.remoteCommits("h", "o", "p", "main", "c9")).toEqual({ commits: [{ id: "c1", parents: [] }], next: "c0" });
    expect(service.RemoteCommits).toHaveBeenLastCalledWith("h", "o", "p", "main", "c9");
    service.SetSparse.mockResolvedValue({ branch: "main" });
    expect(await desktop.setSparse("/t", ["a"])).toEqual({ branch: "main" });
    expect(service.SetSparse).toHaveBeenCalledWith("/t", ["a"]);
  });

  it("asks for image previews at 2048 px and the first surface by default", async () => {
    service.ImageDiff.mockResolvedValue({ old: null, new: null, stats: null });
    const ref = { source: "working", path: "a.png" };
    await desktop.imageDiff("/a", null, ref);
    expect(service.ImageDiff).toHaveBeenCalledWith("/a", null, ref, { maxSize: 2048, level: 0, face: 0 });
    await desktop.imageDiff("/a", ref, null, { level: 2, face: 1 });
    expect(service.ImageDiff).toHaveBeenLastCalledWith("/a", ref, null, { maxSize: 2048, level: 2, face: 1 });
  });

  it("subscribes to change and progress events", () => {
    const off = vi.fn();
    events.On.mockReturnValue(off);
    const changed = vi.fn();
    const progress = vi.fn();
    expect(desktop.onRepoChanged(changed)).toBe(off);
    desktop.onOpProgress(progress);

    expect(events.On.mock.calls.map((c) => c[0])).toEqual(["repo:changed", "op:progress"]);
    events.On.mock.calls[0][1]({ data: { root: "/a", paths: null } });
    events.On.mock.calls[1][1]({ data: { root: "/a", op: "push" } });
    expect(changed).toHaveBeenCalledWith({ root: "/a", paths: null });
    expect(progress).toHaveBeenCalledWith({ root: "/a", op: "push" });
  });

  it("pages history and normalises missing lists", async () => {
    service.History.mockResolvedValueOnce({ next: "c1", commits: [{ id: "c2", parents: null }] }).mockResolvedValueOnce(null);
    expect(await desktop.history("/a", { path: "art" })).toEqual({ next: "c1", commits: [{ id: "c2", parents: [] }] });
    expect(service.History).toHaveBeenCalledWith("/a", { branch: "", path: "art", start: "", limit: 0 });
    expect(await desktop.history("/a", {})).toEqual({ next: "", commits: [] });

    service.CommitFiles.mockResolvedValue(null);
    service.Branches.mockResolvedValue(null);
    service.Tags.mockResolvedValue(null);
    expect(await desktop.commitFiles("/a", "c2", "c1")).toEqual([]);
    expect(await desktop.branches("/a")).toEqual([]);
    expect(await desktop.tags("/a")).toEqual([]);
    expect(service.CommitFiles).toHaveBeenCalledWith("/a", "c2", "c1");
  });

  it("creates and deletes branches and tags", async () => {
    service.CreateBranch.mockResolvedValueOnce({ name: "fix" }).mockResolvedValueOnce(null);
    service.CreateTag.mockResolvedValueOnce({ name: "v1" }).mockResolvedValueOnce(null);
    expect(await desktop.createBranch("/a", "fix", { commit: "c2" })).toEqual({ name: "fix" });
    expect(service.CreateBranch).toHaveBeenLastCalledWith("/a", "fix", "", "c2");
    await expect(desktop.createBranch("/a", "fix")).rejects.toThrow("not created");
    expect(service.CreateBranch).toHaveBeenLastCalledWith("/a", "fix", "", "");
    expect(await desktop.createTag("/a", "v1", { branch: "main" }, "ship")).toEqual({ name: "v1" });
    expect(service.CreateTag).toHaveBeenLastCalledWith("/a", "v1", "main", "", "ship");
    await expect(desktop.createTag("/a", "v1")).rejects.toThrow("not created");
    expect(service.CreateTag).toHaveBeenLastCalledWith("/a", "v1", "", "", "");

    await desktop.deleteBranch("/a", "fix");
    await desktop.deleteTag("/a", "v1");
    expect(service.DeleteBranch).toHaveBeenCalledWith("/a", "fix");
    expect(service.DeleteTag).toHaveBeenCalledWith("/a", "v1");
  });

  it("starts switch, tag checkout and revert operations", async () => {
    service.SwitchBranch.mockResolvedValue({ branch: "fix" });
    service.CheckoutTag.mockResolvedValue({ branch: "main" });
    service.Revert.mockResolvedValue({ revert: { committed: true } });
    expect(await desktop.switchBranch("/a", "fix")).toEqual({ branch: "fix" });
    expect(await desktop.checkoutTag("/a", "v1")).toEqual({ branch: "main" });
    expect(await desktop.revert("/a", { mode: "abort" })).toEqual({ revert: { committed: true } });
    expect(service.Revert).toHaveBeenCalledWith("/a", { target: "", mode: "abort" });
  });

  it("reports a pending revert in the change set", async () => {
    service.Changes.mockResolvedValue({ branch: "main", pending: "revert", pendingRemaining: 2, staged: null, unstaged: null, conflicts: null });
    expect(await desktop.changes("/a")).toMatchObject({ pending: "revert", pendingRemaining: 2, conflicts: [] });
    service.Changes.mockResolvedValue({ branch: "main", pending: "other" });
    expect(await desktop.changes("/a")).toMatchObject({ pending: undefined, pendingRemaining: 0 });
  });

  it("normalises merge requests and their activity", async () => {
    service.MergeRequests.mockResolvedValueOnce({ next: 4, items: [{ number: 5, assignees: null }] }).mockResolvedValueOnce(null);
    expect(await desktop.mergeRequests("/a", { status: "open" })).toEqual({ next: 4, items: [{ number: 5, assignees: [] }] });
    expect(service.MergeRequests).toHaveBeenCalledWith("/a", { status: "open", search: "", author: "", after: 0 });
    expect(await desktop.mergeRequests("/a", {})).toEqual({ next: 0, items: [] });

    service.MergeRequest.mockResolvedValueOnce({ request: { number: 5, assignees: null }, mergeability: { status: "mergeable" }, outstanding: null }).mockResolvedValueOnce(null);
    expect(await desktop.mergeRequest("/a", 5)).toEqual({ request: { number: 5, assignees: [] }, mergeability: { status: "mergeable" }, outstanding: [] });
    await expect(desktop.mergeRequest("/a", 6)).rejects.toThrow("not found");

    service.MergeRequestActivity.mockResolvedValueOnce({ reviews: null, threads: [{ id: "t", comments: null }], timeline: null, checks: null }).mockResolvedValueOnce(null);
    expect(await desktop.mergeRequestActivity("/a", 5)).toEqual({ reviews: [], threads: [{ id: "t", comments: [] }], timeline: [], checks: [] });
    expect(await desktop.mergeRequestActivity("/a", 5)).toEqual({ reviews: [], threads: [], timeline: [], checks: [] });

    service.MergeRequestCommits.mockResolvedValueOnce([{ id: "c", parents: null }]).mockResolvedValueOnce(null);
    expect(await desktop.mergeRequestCommits("/a", 5)).toEqual([{ id: "c", parents: [] }]);
    expect(await desktop.mergeRequestCommits("/a", 5)).toEqual([]);
    service.RevisionFiles.mockResolvedValue(null);
    expect(await desktop.revisionFiles("/a", "b", "s")).toEqual([]);
  });

  it("forwards merge request actions", async () => {
    service.CreateMergeRequest.mockResolvedValueOnce({ number: 7, assignees: null }).mockResolvedValueOnce(null);
    expect(await desktop.createMergeRequest("/a", { title: "t", description: "", source: "a", target: "b", draft: false })).toEqual({ number: 7, assignees: [] });
    await expect(desktop.createMergeRequest("/a", { title: "t", description: "", source: "a", target: "b", draft: false })).rejects.toThrow("No merge request");
    service.EditMergeRequest.mockResolvedValue({ number: 7 });
    service.SetDraft.mockResolvedValue({ number: 7 });
    service.MergeMergeRequest.mockResolvedValue({ request: { number: 7 }, mergeability: {}, outstanding: [] });
    expect((await desktop.editMergeRequest("/a", 7, "t", "d")).number).toBe(7);
    expect((await desktop.setDraft("/a", 7, true)).number).toBe(7);
    expect((await desktop.mergeMergeRequest("/a", 7, "ff", false)).request.number).toBe(7);
    await desktop.closeMergeRequest("/a", 7);
    await desktop.reopenMergeRequest("/a", 7);
    await desktop.submitReview("/a", 7, "approved", "");
    await desktop.resolveThread("/a", 7, "t", true);
    expect(service.MergeMergeRequest).toHaveBeenCalledWith("/a", 7, "ff", false);
    expect(service.ResolveThread).toHaveBeenCalledWith("/a", 7, "t", true);

    service.Comment.mockResolvedValue({ id: "t", comments: null });
    expect(await desktop.comment("/a", 7, { body: "hi" })).toEqual({ id: "t", comments: [] });
    expect(service.Comment).toHaveBeenCalledWith("/a", 7, { path: "", oldLine: 0, newLine: 0, body: "hi" });
    service.Reply.mockResolvedValueOnce({ id: "c" }).mockResolvedValueOnce(null);
    expect(await desktop.reply("/a", 7, "t", "ok")).toEqual({ id: "c" });
    await expect(desktop.reply("/a", 7, "t", "ok")).rejects.toThrow("No reply");
  });

  it("merges and resolves conflicts", async () => {
    service.Merge.mockResolvedValue({ merge: { conflicts: ["a"] } });
    service.AbortMerge.mockResolvedValue({ merge: { aborted: true } });
    expect(await desktop.merge("/a", "feature")).toEqual({ merge: { conflicts: ["a"] } });
    expect(service.Merge).toHaveBeenCalledWith("/a", "feature");
    expect(await desktop.abortMerge("/a")).toEqual({ merge: { aborted: true } });

    service.Conflicts.mockResolvedValueOnce(null);
    expect(await desktop.conflicts("/a")).toEqual({ op: "", base: { id: "", label: "" }, ours: { id: "", label: "" }, theirs: { id: "", label: "" }, files: [] });
    const full = { op: "revert", base: { id: "b", label: "x" }, ours: { id: "o", label: "main" }, theirs: { id: "t", label: "y" }, files: [{ path: "a" }] };
    service.Conflicts.mockResolvedValueOnce(full);
    expect(await desktop.conflicts("/a")).toEqual(full);
    service.Conflicts.mockResolvedValueOnce({ op: "other", files: null });
    expect((await desktop.conflicts("/a")).op).toBe("");

    service.ConflictTexts.mockResolvedValueOnce({ base: {} }).mockResolvedValueOnce(null);
    expect(await desktop.conflictTexts("/a", "f")).toEqual({ base: {} });
    await expect(desktop.conflictTexts("/a", "f")).rejects.toThrow("No file versions");
    service.ConflictDiff.mockResolvedValue(null);
    expect(await desktop.conflictDiff("/a", "f")).toBeNull();

    service.MergeScene.mockResolvedValueOnce({ merged: "x", clean: false, conflicts: null }).mockResolvedValueOnce(null);
    expect(await desktop.mergeScene("/a", "s.tscn")).toEqual({ merged: "x", clean: false, conflicts: [] });
    expect(service.MergeScene).toHaveBeenCalledWith("/a", "s.tscn");
    await expect(desktop.mergeScene("/a", "s.tscn")).rejects.toThrow("No scene merge");

    service.Blame.mockResolvedValueOnce({ path: "f", revision: "", truncated: false, lines: null, commits: null })
      .mockResolvedValueOnce({ path: "f", revision: "c1", truncated: false, lines: [{ commitId: "c1", uncommitted: false }], commits: [{ id: "c1", parents: null }] })
      .mockResolvedValueOnce(null);
    expect(await desktop.blame("/a", "f")).toEqual({ path: "f", revision: "", truncated: false, lines: [], commits: [] });
    expect(service.Blame).toHaveBeenCalledWith("/a", "f", "");
    expect((await desktop.blame("/a", "f", "c1")).commits).toEqual([{ id: "c1", parents: [] }]);
    await expect(desktop.blame("/a", "f")).rejects.toThrow("No blame");

    service.OpenFileAt.mockResolvedValue(undefined);
    await desktop.openFileAt("/a", "f.cs", 12);
    expect(service.OpenFileAt).toHaveBeenCalledWith("/a", "f.cs", 12);

    service.ResolveConflict.mockResolvedValue({ branch: "main", conflicts: ["f"], resolved: ["f"] });
    expect((await desktop.resolveConflict("/a", "f", "content", "x")).resolved).toEqual(["f"]);
    expect(service.ResolveConflict).toHaveBeenCalledWith("/a", { path: "f", choice: "content", content: "x" });
    await desktop.resolveConflict("/a", "f", "ours");
    expect(service.ResolveConflict).toHaveBeenLastCalledWith("/a", { path: "f", choice: "ours", content: "" });
  });

  it("forwards AI settings and generation calls", async () => {
    const llm = { endpoint: "http://localhost:11434/v1", model: "qwen", keySaved: true, configured: true };
    service.LLMSettings.mockResolvedValueOnce(llm).mockResolvedValueOnce(null);
    expect(await desktop.llmSettings()).toEqual(llm);
    await expect(desktop.llmSettings()).rejects.toThrow("No AI settings was returned");
    service.SetLLM.mockResolvedValueOnce(llm);
    expect(await desktop.setLLM("http://localhost:11434/v1", "qwen")).toEqual(llm);
    expect(service.SetLLM).toHaveBeenCalledWith("http://localhost:11434/v1", "qwen");
    await desktop.setLLMKey("sk");
    expect(service.SetLLMKey).toHaveBeenCalledWith("sk");
    await desktop.clearLLMKey();
    expect(service.ClearLLMKey).toHaveBeenCalled();
    await desktop.testLLM("http://x", "m", "");
    expect(service.TestLLM).toHaveBeenCalledWith("http://x", "m", "");

    const draft = { title: "", text: "feat: a", model: "qwen", source: "", target: "" };
    service.GenerateCommitMessage.mockResolvedValueOnce(draft).mockResolvedValueOnce(null);
    expect(await desktop.generateCommitMessage("/a")).toEqual(draft);
    await expect(desktop.generateCommitMessage("/a")).rejects.toThrow("No draft");
    service.GenerateMergeRequest.mockResolvedValueOnce({ ...draft, title: "T" });
    expect((await desktop.generateMergeRequest("/a", "feature", "main")).title).toBe("T");
    expect(service.GenerateMergeRequest).toHaveBeenCalledWith("/a", "feature", "main");
  });

  it("maps the agent skill and the command line", async () => {
    service.CommandLine.mockResolvedValue({ status: "missing", path: "" });
    service.InstallCommandLine.mockResolvedValue({ status: "ready", path: "/x/nipa" });
    expect(await desktop.commandLine()).toEqual({ status: "missing", path: "" });
    expect(await desktop.installCommandLine()).toEqual({ status: "ready", path: "/x/nipa" });
    const raw = { status: "current", paths: null, edited: null, agentsFile: true };
    for (const f of [service.SkillStatus, service.InstallSkill, service.GlobalSkillStatus, service.InstallGlobalSkill]) f.mockResolvedValue(raw);
    const want = { status: "current", edited: [], agentsFile: true };
    expect(await desktop.skillStatus("/a")).toEqual(want);
    expect(await desktop.installSkill("/a", true, false)).toEqual(want);
    expect(service.InstallSkill).toHaveBeenCalledWith("/a", true, false);
    expect(await desktop.globalSkillStatus()).toEqual(want);
    expect(await desktop.installGlobalSkill(true)).toEqual(want);
    expect(service.InstallGlobalSkill).toHaveBeenCalledWith(true);
  });

  it("forwards settings, activity and navigation calls", async () => {
    const st = { keepInTray: true, startAtLogin: false, pollSeconds: 60, notify: { pushes: true, locks: true, reviews: true, lockRequests: true, maintenance: true }, tools: null, manualUpdates: false };
    service.Settings.mockResolvedValue(st);
    service.SaveSettings.mockResolvedValue({ ...st, tools: [{ extension: ".blend", command: "blender" }] });
    expect(await desktop.settings()).toEqual({ ...st, tools: [] });
    expect((await desktop.saveSettings({ ...st, tools: [] })).tools).toEqual([{ extension: ".blend", command: "blender" }]);
    expect(service.SaveSettings).toHaveBeenCalledWith({ ...st, tools: [] });

    service.Activity.mockResolvedValueOnce(null).mockResolvedValueOnce([{ root: "/a", events: null }]);
    expect(await desktop.activity()).toEqual([]);
    expect(await desktop.activity()).toEqual([{ root: "/a", events: [], maintenance: [] }]);

    service.UploadWorkers.mockResolvedValue(4);
    expect(await desktop.uploadWorkers()).toBe(4);
    await desktop.setUploadWorkers(8);
    expect(service.SetUploadWorkers).toHaveBeenCalledWith(8);
    service.DownloadWorkers.mockResolvedValue(128);
    expect(await desktop.downloadWorkers()).toBe(128);
    await desktop.setDownloadWorkers(32);
    expect(service.SetDownloadWorkers).toHaveBeenCalledWith(32);
    await desktop.restartDaemon();
    await desktop.chooseProgram();
    expect(service.RestartDaemon).toHaveBeenCalled();
    expect(service.ChooseProgram).toHaveBeenCalled();
    await desktop.ignoreRules("/a");
    await desktop.saveIgnoreRules("/a", { shared: "x", local: "" });
    expect(service.IgnoreRules).toHaveBeenCalledWith("/a");
    expect(service.SaveIgnoreRules).toHaveBeenCalledWith("/a", { shared: "x", local: "" });
    service.IgnorePaths.mockResolvedValue({ added: 1, rules: ["/build/"] });
    expect(await desktop.ignorePaths("/a", [{ path: "build", dir: true }], true)).toEqual({ added: 1, rules: ["/build/"] });
    expect(service.IgnorePaths).toHaveBeenCalledWith("/a", [{ path: "build", dir: true }], true);
    service.IgnorePaths.mockResolvedValue({ added: 0, rules: null });
    expect(await desktop.ignorePaths("/a", [{ path: "x", dir: false }], false)).toEqual({ added: 0, rules: [] });
    await desktop.openLink("nipa://h/o/p");
    await desktop.takeNavigation();
    expect(service.OpenLink).toHaveBeenCalledWith("nipa://h/o/p");
    expect(service.TakeNavigation).toHaveBeenCalled();
  });

  it("subscribes to activity and navigation events", () => {
    const activity = vi.fn();
    const navigate = vi.fn();
    desktop.onRepoActivity(activity);
    desktop.onNavigate(navigate);
    expect(events.On.mock.calls.map((c) => c[0])).toEqual(["repo:activity", "app:navigate"]);
    events.On.mock.calls[0][1]({ data: { root: "/a", events: null } });
    events.On.mock.calls[1][1]({ data: { root: "/a" } });
    expect(activity).toHaveBeenCalledWith({ root: "/a", events: [], maintenance: [] });
    expect(navigate).toHaveBeenCalledWith();
  });

  it("normalizes and forwards update calls", async () => {
    const empty = { current: "", enabled: false, inPlace: false, phase: "idle", release: null, written: 0, total: 0, error: "", checkedAt: "" };
    expect(updateState(null)).toEqual(empty);
    expect(updateState({ current: "1.0.0", enabled: true, inPlace: true, phase: "bogus", written: 1, total: 2 })).toEqual({
      ...empty,
      current: "1.0.0",
      enabled: true,
      inPlace: true,
      written: 1,
      total: 2,
    });
    const release = { version: "1.1.0", notes: "", publishedAt: "", page: "" };
    service.UpdateStatus.mockResolvedValue({ ...empty, phase: "available", release });
    service.CheckForUpdate.mockResolvedValue({ ...empty, phase: "upToDate" });
    service.InstallUpdate.mockResolvedValue({ ...empty, phase: "ready", release, error: "x" });
    expect((await desktop.updateStatus()).release).toEqual(release);
    expect((await desktop.checkForUpdate()).phase).toBe("upToDate");
    expect(await desktop.installUpdate()).toMatchObject({ phase: "ready", error: "x" });
    await desktop.restartToUpdate();
    await desktop.openUpdatePage();
    expect(service.RestartToUpdate).toHaveBeenCalled();
    expect(service.OpenUpdatePage).toHaveBeenCalled();

    const fn = vi.fn();
    events.On.mockClear();
    desktop.onUpdate(fn);
    expect(events.On.mock.calls[0][0]).toBe("update:state");
    events.On.mock.calls[0][1]({ data: { phase: "ready", current: "1.0.0" } });
    expect(fn).toHaveBeenCalledWith({ ...empty, phase: "ready", current: "1.0.0" });
  });

  it("wraps shelves", async () => {
    service.Shelves.mockResolvedValueOnce(null).mockResolvedValueOnce({ applying: "s1", shelves: [{ id: "s1", entries: null }] });
    expect(await desktop.shelves("/a")).toEqual({ applying: "", shelves: [] });
    expect(await desktop.shelves("/a")).toEqual({ applying: "s1", shelves: [{ id: "s1", entries: [] }] });
    service.Shelve.mockResolvedValue({});
    await desktop.shelve("/a", { paths: ["x"] });
    expect(service.Shelve).toHaveBeenCalledWith("/a", { name: "", paths: ["x"], includeUntracked: false });
    await desktop.applyShelf("/a", "s1", true);
    expect(service.ApplyShelf).toHaveBeenCalledWith("/a", "s1", true);
    await desktop.abortShelfApply("/a");
    expect(service.AbortShelfApply).toHaveBeenCalledWith("/a");
    await desktop.dropShelf("/a", "s1");
    expect(service.DropShelf).toHaveBeenCalledWith("/a", "s1");
    service.ShelfFiles.mockResolvedValueOnce(null);
    expect(await desktop.shelfFiles("/a", "s1")).toEqual([]);
    service.SyncPlan.mockResolvedValueOnce(null).mockResolvedValueOnce({ overwritten: ["x"] });
    expect(await desktop.syncPlan("/a")).toEqual([]);
    expect(await desktop.syncPlan("/a", { tag: "v1" })).toEqual(["x"]);
    expect(service.SyncPlan).toHaveBeenLastCalledWith("/a", "", "v1");
    service.Changes.mockResolvedValue({ branch: "main", pending: "shelf", staged: null, unstaged: null, conflicts: null });
    expect((await desktop.changes("/a")).pending).toBe("shelf");
  });
});
