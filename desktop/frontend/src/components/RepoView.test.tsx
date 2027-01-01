import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import type { ChangeSet, FileDiff, OpProgress, Repo, RepoChanged } from "@/api/desktop";
import { setMode } from "@/lib/mode";
import { readSetting, repoSetting } from "@/lib/settings";
import { renderWithProviders } from "@/test/render";
import type { Intent } from "@/components/tabs";

const api = vi.hoisted(() => ({
  changes: vi.fn(),
  stage: vi.fn(),
  unstage: vi.fn(),
  discard: vi.fn(),
  discardLines: vi.fn(),
  discardProperty: vi.fn(),
  sceneDiff: vi.fn(),
  undoDiscardLines: vi.fn(),
  ignorePaths: vi.fn(),
  fileDiff: vi.fn(),
  metaWarnings: vi.fn(),
  pushChecks: vi.fn(),
  diskUsage: vi.fn(),
  skillStatus: vi.fn(),
  commandLine: vi.fn(),
  cleanUp: vi.fn(),
  llmSettings: vi.fn(),
  generateCommitMessage: vi.fn(),
  lockStatus: vi.fn(),
  lock: vi.fn(),
  unlock: vi.fn(),
  pickFile: vi.fn(),
  openFile: vi.fn(),
  openFileAt: vi.fn(),
  blame: vi.fn(),
  remoteTree: vi.fn(),
  setSparse: vi.fn(),
  push: vi.fn(),
  update: vi.fn(),
  history: vi.fn(),
  commitFiles: vi.fn(),
  tags: vi.fn(),
  branches: vi.fn(),
  switchBranch: vi.fn(),
  checkoutTag: vi.fn(),
  revert: vi.fn(),
  merge: vi.fn(),
  abortMerge: vi.fn(),
  conflicts: vi.fn(),
  conflictTexts: vi.fn(),
  conflictDiff: vi.fn(),
  resolveConflict: vi.fn(),
  mergeRequests: vi.fn(),
  mergeRequest: vi.fn(),
  mergeRequestActivity: vi.fn(),
  projectActivity: vi.fn(),
  members: vi.fn(),
  onRepoChanged: vi.fn(),
  onOpProgress: vi.fn(),
  files: vi.fn(),
  fileInfo: vi.fn(),
  fileView: vi.fn(),
  restoreRevision: vi.fn(),
  imageDiff: vi.fn(),
  revealFile: vi.fn(),
  fileLink: vi.fn(),
  assetRefs: vi.fn(),
  provenance: vi.fn(),
  shelves: vi.fn(),
  shelve: vi.fn(),
  applyShelf: vi.fn(),
  abortShelfApply: vi.fn(),
  dropShelf: vi.fn(),
  shelfFiles: vi.fn(),
  syncPlan: vi.fn(),
  issueBranch: vi.fn(),
  createBranch: vi.fn(),
  externals: vi.fn(),
  syncExternals: vi.fn(),
  pinExternals: vi.fn(),
  addExternal: vi.fn(),
  editExternal: vi.fn(),
  listProjects: vi.fn(),
  remoteBranches: vi.fn(),
  remoteTags: vi.fn(),
  bumpExternals: vi.fn(),
  removeExternal: vi.fn(),
  externalsStatus: vi.fn(),
  addRepo: vi.fn(),
}));
vi.mock("@/api/desktop", () => ({ desktop: api }));

import { describeExternals, describeMerge, describeRevert, describeShelve, externalsSummary, RepoView } from "./RepoView";

const repo: Repo = { root: "/work/game", name: "game", url: "https://nipa.test/studio/game", branch: "main", sparse: null };

const changeSet = (over: Partial<ChangeSet> = {}): ChangeSet => ({
  branch: "main",
  staged: [{ path: "src/player.go", status: "modified", kind: "text" }],
  unstaged: [
    { path: "art/hero.png", status: "modified", kind: "image" },
    { path: "notes.txt", status: "untracked", kind: "text" },
    { path: "old.wav", status: "deleted", kind: "audio" },
  ],
  conflicts: [],
  resolved: [],
  ...over,
});

const conflictSet = (op: "merge" | "revert") => ({
  op,
  base: { id: "b1", label: op === "merge" ? "merge base" : "Add hero" },
  ours: { id: "o1", label: "main" },
  theirs: { id: "t1", label: op === "merge" ? "feature" : "before Add hero" },
  files: [
    { path: "a.txt", kind: "text", binary: false, resolved: true, viewer: "text" },
    { path: "hero.png", kind: "binary", binary: true, resolved: false, viewer: "image" },
  ],
});

const textDiff: FileDiff = {
  path: "src/player.go",
  status: "modified",
  kind: "text",
  old: { path: "src/player.go", mode: 420, size: 10, binary: false, hash: "aa" },
  new: { path: "src/player.go", mode: 420, size: 12, binary: false, hash: "bb" },
  additions: 1,
  deletions: 1,
  hunks: [
    {
      oldStart: 1,
      oldLines: 2,
      newStart: 1,
      newLines: 2,
      lines: [
        { kind: "context", old: 1, new: 1, text: "package main" },
        { kind: "removed", old: 2, new: 0, text: "var speed = 1" },
        { kind: "added", old: 0, new: 2, text: "var speed = 2", noNewline: true },
      ],
    },
  ],
};

const imageDiff: FileDiff = {
  path: "art/hero.png",
  status: "modified",
  kind: "image",
  old: { path: "art/hero.png", mode: 420, size: 2048, binary: true, hash: "0123456789abcdef" },
  new: { path: "art/hero.png", mode: 420, size: 4096, binary: true, hash: "fedcba9876543210" },
  additions: 0,
  deletions: 0,
  hunks: null,
};

const repoListeners = new Set<(c: RepoChanged) => void>();
const changed = (c: RepoChanged) => repoListeners.forEach((fn) => fn(c));
let progressed: (p: OpProgress) => void = () => {};
const notify = vi.fn();

beforeEach(() => {
  vi.resetAllMocks();
  api.changes.mockResolvedValue(changeSet());
  api.metaWarnings.mockResolvedValue([]);
  api.pushChecks.mockResolvedValue({ violations: [], broken: [], newlyUnused: [], warnings: [], truncated: false, scanned: 0 });
  api.llmSettings.mockResolvedValue({ endpoint: "", model: "", keySaved: false, configured: false });
  api.skillStatus.mockResolvedValue({ status: "current", edited: [], agentsFile: true });
  api.commandLine.mockResolvedValue({ status: "ready", path: "/usr/local/bin/nipa" });
  api.diskUsage.mockResolvedValue({ workingFiles: 2, workingBytes: 2048, cacheObjects: 1, cacheBytes: 512, pins: [], sparse: [] });
  api.lockStatus.mockResolvedValue({ userId: "me", branch: "main", defaultBranch: true, lockScope: "branch", canReleaseAny: false, locks: [], files: [] });
  api.assetRefs.mockImplementation(async (_root: string, path: string) => ({ path, asset: false, uses: [], usedBy: [], unknown: [], scanned: 0, truncated: false, partial: false }));
  api.provenance.mockResolvedValue({ enabled: false, origins: [] });
  api.shelves.mockResolvedValue({ shelves: [], applying: "" });
  api.syncPlan.mockResolvedValue([]);
  api.externals.mockResolvedValue({ externals: [], warnings: [] });
  api.fileDiff.mockImplementation(async (_root: string, path: string) => (path === "art/hero.png" ? imageDiff : path === "src/player.go" ? textDiff : null));
  repoListeners.clear();
  api.onRepoChanged.mockImplementation((fn: (c: RepoChanged) => void) => {
    repoListeners.add(fn);
    return () => repoListeners.delete(fn);
  });
  api.onOpProgress.mockImplementation((fn: (p: OpProgress) => void) => {
    progressed = fn;
    return () => {};
  });
});

const onOpenRepo = vi.fn();
const view = (r: Repo = repo) => renderWithProviders(<RepoView repo={r} removing={false} onRemove={() => {}} notify={notify} onOpenRepo={onOpenRepo} />);

function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  }) as Promise<T> & { cancel?: () => void };
  return { promise, resolve, reject };
}

const fileList = () => screen.findByRole("listbox", { name: "Changed files" });

describe("external branch switch", () => {
  it("refreshes the repository list when the live branch differs from the cached one", async () => {
    const spy = vi.spyOn(QueryClient.prototype, "invalidateQueries");
    api.changes.mockResolvedValue(changeSet({ branch: "feature" }));
    view();
    await fileList();
    await waitFor(() => expect(spy.mock.calls.some(([f]) => JSON.stringify(f?.queryKey) === '["repos"]')).toBe(true));
    spy.mockRestore();
  });

  it("leaves the repository list alone while the branch matches", async () => {
    const spy = vi.spyOn(QueryClient.prototype, "invalidateQueries");
    view();
    await fileList();
    expect(spy.mock.calls.some(([f]) => JSON.stringify(f?.queryKey) === '["repos"]')).toBe(false);
    spy.mockRestore();
  });
});

describe("Changes view", () => {
  it("lists staged and unstaged files and diffs the first one", async () => {
    view();
    const list = await fileList();
    expect(within(list).getByText("Staged")).toBeInTheDocument();
    expect(within(list).getByText("Changes")).toBeInTheDocument();
    expect(within(list).getAllByRole("option")).toHaveLength(4);
    expect(within(list).getByRole("option", { selected: true })).toHaveAttribute("title", "src/player.go");

    const table = await screen.findByRole("table", { name: "Diff of src/player.go" });
    expect(within(table).getByText("@@ -1,2 +1,2 @@")).toBeInTheDocument();
    expect(table.innerHTML).toContain("hljs-keyword");
    expect(within(table).getByTitle("No newline at end of file")).toBeInTheDocument();
    expect(screen.getByText("+1")).toBeInTheDocument();
  });

  it("warns about line endings after staging, without blocking, until dismissed", async () => {
    const staged = changeSet({ staged: [{ path: "src/player.go", status: "modified", kind: "text" }, { path: "notes.txt", status: "added", kind: "text" }], unstaged: [{ path: "art/hero.png", status: "modified", kind: "image" }] });
    api.stage.mockResolvedValue({ ...staged, lineEndings: { mixed: { count: 1, examples: ["notes.txt"] }, toCrlf: { count: 5, examples: ["src/player.go", "b.txt", "c.txt"] } } });
    view();
    await fileList();
    expect(screen.queryByRole("status", { name: "Line ending warning" })).not.toBeInTheDocument();
    api.changes.mockResolvedValue(staged);
    const stageNotes = () => userEvent.click(screen.getByRole("checkbox", { name: /notes.txt/ }));
    await stageNotes();
    const notice = await screen.findByRole("status", { name: "Line ending warning" });
    expect(notice).toHaveTextContent("1 file mixes LF and CRLF line endings");
    expect(notice).toHaveTextContent("5 files changed line endings from LF to CRLF");
    expect(notice).toHaveTextContent("and 2 more files");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(notify).not.toHaveBeenCalled();
    await userEvent.click(within(notice).getByRole("button", { name: "notes.txt" }));
    expect(within(await fileList()).getByRole("option", { selected: true })).toHaveAttribute("title", "notes.txt");

    // Staging a file with nothing to say keeps the unread warning.
    api.stage.mockResolvedValue(staged);
    await userEvent.click(screen.getByRole("checkbox", { name: /hero.png/ }));
    await waitFor(() => expect(api.stage).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("status", { name: "Line ending warning" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Dismiss the line ending warning" }));
    expect(screen.queryByRole("status", { name: "Line ending warning" })).not.toBeInTheDocument();
  });

  describe("a line ending warning", () => {
    const text = (path: string) => ({ path, status: "modified", kind: "text" });
    const lists = (staged: string[], unstaged: string[]) => changeSet({ staged: staged.map(text), unstaged: unstaged.map(text) });
    const toCrlf = (count: number, ...examples: string[]) => ({ toCrlf: { count, examples } });
    const notice = () => screen.queryByRole("status", { name: "Line ending warning" });
    // section waits until name is the only section of the file list.
    const section = (name: "Staged" | "Changes") =>
      waitFor(() => {
        const list = within(screen.getByRole("listbox", { name: "Changed files" }));
        expect(list.getByText(name)).toBeInTheDocument();
        expect(list.queryByText(name === "Staged" ? "Changes" : "Staged")).not.toBeInTheDocument();
      });
    // answer sets what the next stage or unstage, and every poll after it, returns.
    const answer = (call: typeof api.stage, next: ChangeSet, lineEndings?: ChangeSet["lineEndings"]) =>
      call.mockImplementationOnce(async () => {
        api.changes.mockResolvedValue(next);
        return { ...next, lineEndings };
      });
    // toggle clicks a file's checkbox once the view is idle; the staged row comes first.
    const toggle = async (path: string, row = 0) => {
      const box = () => within(screen.getByRole("listbox", { name: "Changed files" })).getAllByRole("checkbox", { name: new RegExp(path) })[row];
      await waitFor(() => expect(box()).toBeEnabled());
      await userEvent.click(box());
    };
    const stageWarned = async (before: ChangeSet, after: ChangeSet, report: ChangeSet["lineEndings"]) => {
      api.changes.mockResolvedValue(before);
      answer(api.stage, after, report);
      view();
      await fileList();
      await toggle("a.txt");
      await waitFor(() => expect(notice()).toBeInTheDocument());
    };

    it("does not come back when the file is unstaged, fixed and staged again", async () => {
      await stageWarned(lists([], ["a.txt"]), lists(["a.txt"], []), toCrlf(1, "a.txt"));
      answer(api.unstage, lists([], ["a.txt"]));
      await toggle("a.txt");
      await waitFor(() => expect(notice()).not.toBeInTheDocument());
      answer(api.stage, lists(["a.txt"], []));
      await toggle("a.txt");
      await section("Staged");
      expect(api.stage).toHaveBeenCalledTimes(2);
      expect(notice()).not.toBeInTheDocument();
    });

    it("goes away when a file that is still staged is staged again", async () => {
      await stageWarned(lists([], ["a.txt"]), lists(["a.txt"], ["a.txt"]), toCrlf(1, "a.txt"));
      answer(api.stage, lists(["a.txt"], []));
      await toggle("a.txt", 1);
      await waitFor(() => expect(api.stage).toHaveBeenCalledTimes(2));
      await waitFor(() => expect(notice()).not.toBeInTheDocument());
    });

    it("does not come back when the file left the staged list another way", async () => {
      await stageWarned(lists([], ["a.txt"]), lists(["a.txt"], []), toCrlf(1, "a.txt"));
      for (const next of [lists([], ["a.txt"]), lists(["a.txt"], [])]) {
        api.changes.mockResolvedValue(next);
        act(() => changed({ root: "/work/game", paths: ["a.txt"] } as RepoChanged));
        await section(next.staged.length ? "Staged" : "Changes");
        expect(notice()).not.toBeInTheDocument();
      }
    });

    it("stays when an unrelated file is staged, even if it names only some files", async () => {
      await stageWarned(lists([], ["a.txt", "z.txt"]), lists(["a.txt", "b.txt", "c.txt", "d.txt"], ["z.txt"]), toCrlf(4, "a.txt", "b.txt", "c.txt"));
      answer(api.stage, lists(["a.txt", "b.txt", "c.txt", "d.txt", "z.txt"], []));
      await toggle("z.txt");
      await section("Staged");
      expect(notice()).toHaveTextContent("4 files changed line endings from LF to CRLF");
    });

    it("ignores a status read before the files were staged", async () => {
      const poll = deferred<ChangeSet>();
      api.changes.mockResolvedValue(lists([], ["a.txt"]));
      view();
      await fileList();
      api.changes.mockReturnValue(poll.promise);
      act(() => changed({ root: "/work/game", paths: ["a.txt"] } as RepoChanged));
      api.stage.mockResolvedValueOnce({ ...lists(["a.txt"], []), lineEndings: toCrlf(1, "a.txt") });
      await toggle("a.txt");
      await waitFor(() => expect(notice()).toBeInTheDocument());
      await act(async () => poll.resolve(lists([], ["a.txt"])));
      await act(() => new Promise((r) => setTimeout(r, 20)));
      expect(notice()).toBeInTheDocument();
    });
  });

  it("adds an untracked file to the shared or local ignore rules", async () => {
    api.ignorePaths.mockResolvedValue({ added: 1, rules: ["/notes.txt"] });
    view();
    const list = await fileList();
    fireEvent.contextMenu(within(list).getByTitle("notes.txt"), { clientX: 10, clientY: 10 });
    await userEvent.click(screen.getByRole("menuitem", { name: "Add to .nipaignore" }));
    await waitFor(() => expect(api.ignorePaths).toHaveBeenCalledWith("/work/game", [{ path: "notes.txt", dir: false }], false));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Added 1 rule to .nipaignore", "success"));

    fireEvent.contextMenu(within(list).getByTitle("notes.txt"), { clientX: 10, clientY: 10 });
    await userEvent.click(screen.getByRole("menuitem", { name: "Add to .nipa/ignore (local only)" }));
    await waitFor(() => expect(api.ignorePaths).toHaveBeenLastCalledWith("/work/game", [{ path: "notes.txt", dir: false }], true));
    await waitFor(() => expect(notify).toHaveBeenLastCalledWith("Added 1 rule to .nipa/ignore", "success"));
  });

  it("adds a staged new file to ignore rules and unstages it", async () => {
    api.ignorePaths.mockResolvedValue({ added: 1, rules: ["/staged.txt"] });
    api.changes.mockResolvedValue(changeSet({ staged: [{ path: "staged.txt", status: "added", kind: "text" }], unstaged: [] }));
    const after = changeSet({ staged: [], unstaged: [{ path: "staged.txt", status: "untracked", kind: "text" }] });
    api.unstage.mockResolvedValue(after);
    view();
    const list = await fileList();
    fireEvent.contextMenu(within(list).getByTitle("staged.txt"), { clientX: 10, clientY: 10 });
    await userEvent.click(screen.getByRole("menuitem", { name: "Add to .nipaignore and unstage" }));
    await waitFor(() => expect(api.ignorePaths).toHaveBeenCalledWith("/work/game", [{ path: "staged.txt", dir: false }], false));
    await waitFor(() => expect(api.unstage).toHaveBeenCalledWith("/work/game", ["staged.txt"]));
  });

  it("switches between unified and split layouts and remembers it", async () => {
    view();
    await screen.findByRole("table");
    expect(screen.getAllByRole("row")).toHaveLength(4);
    await userEvent.click(screen.getByRole("button", { name: "Split" }));
    expect(screen.getAllByRole("row")).toHaveLength(3);
    expect(localStorage.getItem("nipa.diffLayout")).toBe("split");
    expect(screen.getByRole("button", { name: "Split" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(screen.getByRole("button", { name: "Unified" }));
    expect(localStorage.getItem("nipa.diffLayout")).toBe("unified");
  });

  it("blames lines, opens their commit in History and opens the file at a line", async () => {
    localStorage.removeItem("nipa.blame");
    const date = new Date().toISOString();
    api.blame.mockResolvedValue({
      path: "src/player.go",
      revision: "",
      truncated: false,
      lines: [
        { commitId: "c7", uncommitted: false },
        { commitId: "", uncommitted: true },
      ],
      commits: [{ id: "c7", hash: "h7", parents: [], author: "Ana", email: "", message: "Start player", date }],
    });
    api.openFileAt.mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("no program"));
    api.history.mockResolvedValue({ commits: [], next: "" });
    view();
    const table = await screen.findByRole("table", { name: "Diff of src/player.go" });
    await userEvent.click(within(table).getByRole("button", { name: "Open in editor at line 2" }));
    expect(api.openFileAt).toHaveBeenCalledWith("/work/game", "src/player.go", 2);
    await userEvent.click(within(table).getByRole("button", { name: "Open in editor at line 1" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not open src/player.go: no program"));

    await userEvent.click(screen.getByRole("button", { name: "Blame" }));
    await userEvent.click(await screen.findByRole("button", { name: /c7 Start player/ }));
    expect(await screen.findByRole("tab", { name: /History/ })).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(api.history).toHaveBeenCalledWith("/work/game", expect.objectContaining({ start: "c7" })));
    localStorage.removeItem("nipa.blame");
  });

  it("shows metadata for binary assets and handles files with no diff", async () => {
    view();
    const list = await fileList();
    await userEvent.click(within(list).getByTitle("art/hero.png"));
    expect(await screen.findByText("Image file")).toBeInTheDocument();
    expect(screen.getByText("2.0 KB · 0123456789")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Diff layout" })).not.toBeInTheDocument();

    await userEvent.click(within(list).getByTitle("notes.txt"));
    expect(await screen.findByText("This file matches the last synced version.")).toBeInTheDocument();
  });

  it("lists Unity .meta warnings and jumps to the file", async () => {
    api.changes.mockResolvedValue(
      changeSet({
        staged: [{ path: "Assets/hero.png", status: "added", kind: "image" }],
        unstaged: [
          { path: "Assets/hero.png.meta", status: "untracked", kind: "text" },
          { path: "Assets/old.png", status: "deleted", kind: "image" },
          { path: "Assets/x.mat.meta", status: "modified", kind: "text" },
        ],
      }),
    );
    api.metaWarnings.mockResolvedValue([
      { path: "Assets/hero.png.meta", kind: "meta-not-staged", related: "Assets/hero.png", message: "is not staged; push it together with its asset" },
      { path: "Assets/old.png.meta", kind: "orphan-meta", related: "Assets/old.png", message: "left behind after its asset was deleted; delete it too" },
      { path: "Assets/x.mat.meta", kind: "guid-changed", related: "Assets/x.mat", message: "GUID changed from a to b" },
      { path: "Assets/Props", kind: "missing-meta", related: "Assets/Props.meta", message: "folder has no .meta file" },
      { path: "Assets/y", kind: "custom", related: "Assets/z", message: "other" },
    ]);
    view();
    const toggle = await screen.findByRole("button", { name: /5 Unity .meta warnings/ });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    const list = await fileList();
    expect(within(list).getAllByLabelText(/is not staged/)).toHaveLength(2);
    await userEvent.click(toggle);
    const warnings = screen.getByRole("list", { name: "Unity .meta warnings" });
    expect(within(warnings).getByText(".meta not staged")).toBeInTheDocument();
    expect(within(warnings).getByText("Orphan .meta")).toBeInTheDocument();
    expect(within(warnings).getByText("GUID changed")).toBeInTheDocument();
    expect(within(warnings).getByText("Missing .meta")).toBeInTheDocument();
    expect(within(warnings).getByText("custom")).toBeInTheDocument();

    await userEvent.click(within(warnings).getByTitle("Assets/hero.png.meta"));
    expect(within(list).getByRole("option", { selected: true })).toHaveAttribute("title", "Assets/hero.png.meta");
    await userEvent.click(within(warnings).getByTitle("Assets/old.png.meta"));
    expect(within(list).getByRole("option", { selected: true })).toHaveAttribute("title", "Assets/old.png");
    await userEvent.click(within(warnings).getByTitle("Assets/Props"));
    expect(within(list).getByRole("option", { selected: true })).toHaveAttribute("title", "Assets/old.png");
    await userEvent.click(toggle);
    expect(screen.queryByRole("list", { name: "Unity .meta warnings" })).not.toBeInTheDocument();
  });

  it("shows push checks and jumps to the file", async () => {
    api.pushChecks.mockResolvedValue({
      violations: [{ path: "src/player.go", rule: "code", limit: "max_bytes", actual: "12", max: "4", message: "12 B exceeds 4 B" }],
      broken: [{ from: "notes.txt", raw: "res://gone.png", target: "", reason: "unresolved" }],
      newlyUnused: [],
      warnings: [],
      truncated: false,
      scanned: 3,
    });
    view();
    const list = await fileList();
    const checks = await screen.findByRole("region", { name: "Checks" });
    expect(screen.getByRole("button", { name: /Push anyway/ })).toBeInTheDocument();
    await userEvent.click(within(checks).getByTitle("notes.txt"));
    expect(within(list).getByRole("option", { selected: true })).toHaveAttribute("title", "notes.txt");
    expect(api.pushChecks).toHaveBeenCalledWith("/work/game");
  });

  it("moves the selection with the arrow keys", async () => {
    view();
    const list = await fileList();
    list.focus();
    await userEvent.keyboard("{ArrowDown}");
    expect(within(list).getByRole("option", { selected: true })).toHaveAttribute("title", "art/hero.png");
    await userEvent.keyboard("{ArrowUp}{ArrowUp}");
    expect(within(list).getByRole("option", { selected: true })).toHaveAttribute("title", "src/player.go");
    await userEvent.keyboard("a");
  });

  it("stages, unstages and stages everything", async () => {
    const after = changeSet({ staged: [], unstaged: [{ path: "src/player.go", status: "modified", kind: "text" }] });
    api.unstage.mockResolvedValue(after);
    api.stage.mockResolvedValue(changeSet());
    view();
    const list = await fileList();

    await userEvent.click(within(list).getByRole("checkbox", { name: "Unstage src/player.go" }));
    expect(api.unstage).toHaveBeenCalledWith("/work/game", ["src/player.go"]);
    expect(await within(list).findByRole("checkbox", { name: "Stage src/player.go" })).not.toBeChecked();
    expect(within(list).getByRole("option", { selected: true })).toHaveAttribute("title", "src/player.go");

    await userEvent.click(within(list).getByRole("checkbox", { name: "Stage src/player.go" }));
    expect(api.stage).toHaveBeenLastCalledWith("/work/game", ["src/player.go"]);
    await userEvent.click(await within(list).findByRole("button", { name: "Stage all" }));
    expect(api.stage).toHaveBeenLastCalledWith("/work/game", ["art/hero.png", "notes.txt", "old.wav"]);
    await userEvent.click(within(list).getByRole("button", { name: "Unstage all" }));
    expect(api.unstage).toHaveBeenLastCalledWith("/work/game", ["src/player.go"]);
  });

  it("reports a failed stage", async () => {
    api.stage.mockRejectedValue(new Error("art/hero.png is ignored; use -f"));
    view();
    const list = await fileList();
    await userEvent.click(within(list).getByRole("checkbox", { name: "Stage art/hero.png" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("art/hero.png is ignored; use -f"));
  });

  it("asks before discarding a change", async () => {
    api.discard.mockResolvedValue(changeSet({ unstaged: [] }));
    view();
    const list = await fileList();
    expect(within(list).queryByRole("button", { name: "Discard changes to notes.txt" })).not.toBeInTheDocument();

    await userEvent.click(within(list).getByRole("button", { name: "Discard changes to art/hero.png" }));
    const dialog = screen.getByRole("alertdialog");
    expect(dialog).toHaveTextContent("art/hero.png goes back to the last synced version.");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(api.discard).not.toHaveBeenCalled();

    await userEvent.click(within(list).getByRole("button", { name: "Discard changes to art/hero.png" }));
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();

    await userEvent.click(within(list).getByRole("button", { name: "Discard changes to art/hero.png" }));
    await userEvent.click(screen.getByRole("button", { name: "Discard" }));
    expect(api.discard).toHaveBeenCalledWith("/work/game", ["art/hero.png"]);
    await waitFor(() => expect(within(list).queryByTitle("art/hero.png")).not.toBeInTheDocument());
  });

  describe("discarding part of a file", () => {
    const unstaged = changeSet({ staged: [], unstaged: [{ path: "src/player.go", status: "modified", kind: "text" }] });
    const button = { name: "Discard the change on line 2" };

    it("discards the line, offers Undo and brings it back", async () => {
      api.changes.mockResolvedValue(unstaged);
      api.discardLines.mockResolvedValue({ changes: unstaged, undoId: "u1" });
      api.undoDiscardLines.mockResolvedValue(unstaged);
      view();
      await userEvent.click((await screen.findAllByRole("button", button))[0]);
      expect(api.discardLines).toHaveBeenCalledWith("/work/game", { path: "src/player.go", hash: "bb", oldLines: [2], newLines: [2] });
      await waitFor(() => expect(notify).toHaveBeenCalledWith("Discarded part of the changes in src/player.go", "success", expect.objectContaining({ label: "Undo" })));
      expect(api.fileDiff.mock.calls.length).toBeGreaterThan(1);

      act(() => notify.mock.lastCall![2].run());
      await waitFor(() => expect(notify).toHaveBeenLastCalledWith("The changes in src/player.go are back", "success"));
      expect(api.undoDiscardLines).toHaveBeenCalledWith("/work/game", "u1");
    });

    it("discards one property of a scene object", async () => {
      const path = "Level.unity";
      const scene = changeSet({ staged: [], unstaged: [{ path, status: "modified", kind: "scene" }] });
      const side = { path, mode: 420, size: 10, binary: false, hash: "cc" };
      api.changes.mockResolvedValue(scene);
      api.fileDiff.mockResolvedValue({ ...textDiff, path, kind: "scene", old: side, new: side });
      api.sceneDiff.mockResolvedValue({
        engine: "unity",
        objects: [{ id: "7", path: "Hero", type: "GameObject", parent: "" }],
        changes: [{ status: "changed", id: "7", path: "Hero", type: "GameObject", props: [{ key: "speed", old: "5", new: "50", restorable: true }] }],
        added: 0,
        removed: 0,
        changed: 1,
        refs: [],
      });
      api.discardProperty.mockResolvedValue({ changes: scene, undoId: "u2" });
      view();
      const discard = await screen.findByRole("button", { name: "Discard the change to speed of Hero" });
      await waitFor(() => expect(discard).toBeEnabled());
      await userEvent.click(discard);
      expect(api.discardProperty).toHaveBeenCalledWith("/work/game", { path, hash: "cc", object: "7", property: "speed" });
      await waitFor(() => expect(notify).toHaveBeenCalledWith("Discarded part of the changes in Level.unity", "success", expect.objectContaining({ label: "Undo" })));
    });

    it("reads the diff again when the file changed meanwhile", async () => {
      api.changes.mockResolvedValue(unstaged);
      api.discardLines.mockRejectedValue(new Error("src/player.go changed since; nothing was restored"));
      view();
      const [first] = await screen.findAllByRole("button", button);
      const before = api.fileDiff.mock.calls.length;
      await userEvent.click(first);
      await waitFor(() => expect(notify).toHaveBeenCalledWith("src/player.go changed since; nothing was restored"));
      await waitFor(() => expect(api.fileDiff.mock.calls.length).toBeGreaterThan(before));
    });

    it("is not offered for staged or conflicted files", async () => {
      const { unmount } = view();
      await screen.findByRole("table", { name: "Diff of src/player.go" });
      expect(screen.queryByRole("button", button)).not.toBeInTheDocument();
      unmount();
      api.changes.mockResolvedValue({ ...unstaged, conflicts: ["src/player.go"] });
      view();
      await screen.findByRole("table", { name: "Diff of src/player.go" });
      expect(screen.queryByRole("button", button)).not.toBeInTheDocument();
    });
  });

  it("warns about referrers when discarding or deleting a used asset and jumps to them", async () => {
    const used = (path: string) => ({ path, asset: true, uses: [], usedBy: ["scenes/Main.tscn"], unknown: [], scanned: 3, truncated: false, partial: false });
    api.assetRefs.mockImplementation(async (_root: string, path: string) => used(path));
    api.stage.mockResolvedValue(changeSet());
    api.files.mockImplementation(async (_root: string, dir: string) => ({ dir, entries: [] }));
    api.fileInfo.mockResolvedValue({ entry: { path: "scenes/Main.tscn" }, lastCommit: null });
    api.fileView.mockResolvedValue(null);
    api.history.mockResolvedValue({ commits: [], next: "" });
    view();
    const list = await fileList();

    await userEvent.click(within(list).getByRole("button", { name: "Discard changes to art/hero.png" }));
    expect(await within(screen.getByRole("alertdialog")).findByText("Used by 1 file: scenes/Main.tscn.")).toBeInTheDocument();
    await userEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Cancel" }));

    await userEvent.click(within(list).getByRole("checkbox", { name: "Stage old.wav" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent("Staging deletes old.wav");
    expect(dialog).toHaveTextContent("Used by 1 file: scenes/Main.tscn.");
    await userEvent.click(within(dialog).getByRole("button", { name: "Stage deletion" }));
    expect(api.stage).toHaveBeenCalledWith("/work/game", ["old.wav"]);

    const panel = await screen.findByRole("button", { name: /References & origin/ });
    await userEvent.click(panel);
    await userEvent.click(await screen.findByRole("button", { name: "scenes/Main.tscn" }));
    expect(screen.getByRole("tab", { name: /Files/ })).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(api.files).toHaveBeenCalledWith("/work/game", "scenes"));
  });

  it("refreshes when the daemon reports changes", async () => {
    view();
    await screen.findByRole("table");
    expect(api.changes).toHaveBeenCalledTimes(1);
    act(() => changed({ root: "/elsewhere", paths: null }));
    act(() => changed({ root: "/work/game", paths: ["src/player.go"] }));
    await waitFor(() => expect(api.changes).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(api.fileDiff).toHaveBeenCalledTimes(2));
    act(() => changed({ root: "/work/game", paths: null }));
    await waitFor(() => expect(api.changes).toHaveBeenCalledTimes(3));
  });

  it("shows empty, loading errors and banners", async () => {
    api.changes.mockResolvedValueOnce(changeSet({ staged: [], unstaged: [], detached: "v1.0", conflicts: ["a.txt", "b.txt"] }));
    view();
    expect(await screen.findByText("No local changes")).toBeInTheDocument();
    expect(screen.getByText("Viewing tag v1.0")).toBeInTheDocument();
    expect(screen.getByText("2 conflicted files: resolve them in the Conflicts tab.")).toBeInTheDocument();
    expect(screen.getByText("HEAD is at tag v1.0. Switch to a branch to push.")).toBeInTheDocument();
    expect(screen.getByText("Select a changed file to see what changed.")).toBeInTheDocument();
  });

  it("explains a failed status and a failed diff", async () => {
    api.changes.mockRejectedValueOnce(new Error("not watched"));
    const first = view();
    expect(await screen.findByText("not watched")).toBeInTheDocument();
    first.unmount();

    api.fileDiff.mockRejectedValue(new Error("diff is not configured"));
    view();
    expect(await screen.findByText("diff is not configured")).toBeInTheDocument();
  });
});

describe("locks on the Changes screen", () => {
  const lockSet = changeSet({
    staged: [
      { path: "art/hero.png", status: "modified", kind: "image" },
      { path: "art/sky.psd", status: "modified", kind: "image" },
    ],
    unstaged: [
      { path: "art/rock.fbx", status: "modified", kind: "model" },
      { path: "art/new.png", status: "untracked", kind: "image" },
      { path: "maps/level.umap", status: "modified", kind: "opaque" },
    ],
  });
  const files = [
    { path: "art/hero.png", state: "needed", lockPath: "", heldByName: "", tracked: true },
    { path: "art/sky.psd", state: "needed", lockPath: "", heldByName: "", tracked: true },
    { path: "art/rock.fbx", state: "mine", lockPath: "art/rock.fbx", heldByName: "Me", tracked: true },
    { path: "art/new.png", state: "free", lockPath: "", heldByName: "", tracked: false },
    { path: "maps/level.umap", state: "theirs", lockPath: "maps", heldByName: "Bob", tracked: true },
  ];

  it("marks rows and asks for locks before pushing", async () => {
    api.changes.mockResolvedValue(lockSet);
    api.lockStatus.mockResolvedValue({ userId: "me", branch: "main", defaultBranch: true, lockScope: "branch", canReleaseAny: false, locks: [], files });
    api.lock.mockResolvedValue({ locked: ["art/hero.png", "art/sky.psd"], failed: [] });
    view();
    const list = await fileList();
    expect(await within(list).findByLabelText("Locked by you")).toBeInTheDocument();
    expect(within(list).getByLabelText("Locked by Bob (folder maps)")).toBeInTheDocument();
    expect(within(list).getByRole("button", { name: "Lock this file" })).toBeInTheDocument();
    expect(within(list).getAllByRole("button", { name: "Needs a lock to push: lock it" })).toHaveLength(2);

    expect(screen.getByRole("alert")).toHaveTextContent("2 staged files need a lock before you can push.");
    await userEvent.type(screen.getByRole("textbox", { name: "Push message" }), "art");
    expect(screen.getByRole("button", { name: "Push 2 files" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Lock 2 files" }));
    await waitFor(() => expect(api.lock).toHaveBeenCalledWith("/work/game", "main", ["art/hero.png", "art/sky.psd"]));
    expect(notify).toHaveBeenCalledWith("Locked 2 files", "success");

    await userEvent.click(within(list).getByRole("button", { name: "Lock this file" }));
    await waitFor(() => expect(api.lock).toHaveBeenLastCalledWith("/work/game", "main", ["art/new.png"]));
  });

  it("blocks pushing files someone else holds", async () => {
    api.changes.mockResolvedValue(changeSet({ staged: [{ path: "maps/level.umap", status: "modified", kind: "opaque" }, { path: "art/a.psd", status: "modified", kind: "image" }], unstaged: [] }));
    api.lockStatus.mockResolvedValue({
      userId: "me",
      branch: "main",
      defaultBranch: true, lockScope: "branch",
      canReleaseAny: false,
      locks: [],
      files: [files[4], { path: "art/a.psd", state: "theirs", lockPath: "art/a.psd", heldByName: "", tracked: true }],
    });
    view();
    expect(await screen.findByRole("alert")).toHaveTextContent("maps/level.umap is locked by Bob (+1 more). Unstage it or ask them to release the lock.");
    expect(screen.queryByRole("button", { name: /Lock \d file/ })).not.toBeInTheDocument();
    expect(screen.getByLabelText("Locked by someone else")).toBeInTheDocument();
  });

  it("reports files that could not be locked and keeps working offline", async () => {
    api.changes.mockResolvedValue(changeSet({ staged: [{ path: "art/hero.png", status: "modified", kind: "image" }], unstaged: [] }));
    api.lockStatus.mockResolvedValue({ userId: "me", branch: "feature", defaultBranch: false, lockScope: "branch", canReleaseAny: false, locks: [], files: [files[0]] });
    api.lock.mockResolvedValueOnce({ locked: [], failed: [{ path: "art/hero.png", message: "locked by Bob" }, { path: "x", message: "y" }] });
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Lock 1 file" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not lock art/hero.png: locked by Bob (+1 more)"));
    expect(api.lock).toHaveBeenCalledWith("/work/game", "feature", ["art/hero.png"]);

    api.lock.mockRejectedValueOnce(new Error("offline"));
    await userEvent.click(screen.getByRole("button", { name: "Lock 1 file" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Locking failed: offline"));
  });

  it("does not block pushes when locks cannot be read", async () => {
    api.lockStatus.mockRejectedValue(new Error("offline"));
    view();
    await fileList();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/lock/i, { selector: "svg" })).not.toBeInTheDocument();
  });

  it("opens the Locks tab", async () => {
    api.lockStatus.mockResolvedValue({ userId: "me", branch: "main", defaultBranch: true, lockScope: "branch", canReleaseAny: false, locks: [], files: [] });
    view();
    await userEvent.click(screen.getByRole("tab", { name: /Locks/ }));
    expect(await screen.findByText("Nothing is locked")).toBeInTheDocument();
  });

  it("remembers each clone's tab and lock filter", async () => {
    api.lockStatus.mockResolvedValue({ userId: "me", branch: "main", defaultBranch: true, lockScope: "branch", canReleaseAny: false, locks: [], files: [] });
    const first = view();
    await userEvent.click(screen.getByRole("tab", { name: /Locks/ }));
    await userEvent.click(await screen.findByRole("button", { name: /^Mine/ }));
    first.unmount();

    const other = view({ ...repo, root: "/work/other" });
    expect(screen.getByRole("tab", { name: /Changes/ })).toHaveAttribute("aria-selected", "true");
    other.unmount();

    view();
    expect(screen.getByRole("tab", { name: /Locks/ })).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByRole("button", { name: /^Mine/ })).toHaveAttribute("aria-pressed", "true");
  });

  it("ignores a stored tab that no longer exists", () => {
    localStorage.setItem("nipa.repo:/work/game:tab", '"wiki"');
    view();
    expect(screen.getByRole("tab", { name: /Changes/ })).toHaveAttribute("aria-selected", "true");
  });
});

describe("push and update", () => {
  it("pushes the staged files with a message and shows progress", async () => {
    const call = deferred<{ commitId: string }>();
    api.push.mockReturnValue(call.promise);
    view();
    const push = await screen.findByRole("button", { name: "Push 1 file" });
    expect(push).toBeDisabled();

    await userEvent.type(screen.getByRole("textbox", { name: "Push message" }), "Faster player{Control>}{Enter}{/Control}");
    expect(api.push).toHaveBeenCalledWith("/work/game", "Faster player");
    act(() => progressed({ root: "/work/game", op: "push", phase: "upload", ahead: 0, objectsDone: 1, objectsTotal: 2, bytesDone: 5, bytesTotal: 10 }));
    expect(screen.getByText("Uploading 1/2 · 5 B of 10 B")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Update" })).toBeDisabled();

    await act(async () => call.resolve({ commitId: "c42" }));
    expect(notify).toHaveBeenCalledWith("Pushed to main (c42)", "success");
    expect(screen.getByRole("textbox", { name: "Push message" })).toHaveValue("");
  });

  it("keeps a push's line ending warnings on screen", async () => {
    api.push.mockResolvedValue({ commitId: "c44", lineEndings: { toLf: { count: 1, examples: ["a.txt"] } } });
    view();
    await userEvent.type(await screen.findByRole("textbox", { name: "Push message" }), "m{Control>}{Enter}{/Control}");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Pushed to main (c44). 1 file changed line endings from CRLF to LF: a.txt", "warning"));
  });

  it("generates a push message and pushes it with the trailer", async () => {
    api.llmSettings.mockResolvedValue({ endpoint: "http://x/v1", model: "qwen", keySaved: false, configured: true });
    api.generateCommitMessage.mockResolvedValue({ title: "", text: "feat: faster player", model: "qwen", source: "", target: "" });
    api.push.mockResolvedValue({ commitId: "c43" });
    view();
    await userEvent.click(await screen.findByRole("button", { name: /Generate/ }));
    await waitFor(() => expect(screen.getByRole("textbox", { name: "Push message" })).toHaveValue("feat: faster player"));
    expect(api.generateCommitMessage).toHaveBeenCalledWith("/work/game");
    expect(api.push).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Push 1 file" }));
    expect(api.push).toHaveBeenCalledWith("/work/game", "feat: faster player\n\nNipa-Generated: qwen");
  });

  it("hides Generate while AI is not configured", async () => {
    view();
    await screen.findByRole("button", { name: "Push 1 file" });
    expect(screen.queryByRole("button", { name: /Generate/ })).not.toBeInTheDocument();
  });

  it("keeps the message when a push fails", async () => {
    api.push.mockRejectedValue(new Error("binary file \"art/hero.png\" requires a lock"));
    view();
    await userEvent.type(await screen.findByRole("textbox", { name: "Push message" }), "Art pass");
    await userEvent.click(screen.getByRole("button", { name: "Push 1 file" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith('Push failed: binary file "art/hero.png" requires a lock'));
    expect(screen.getByRole("textbox", { name: "Push message" })).toHaveValue("Art pass");
  });

  it("updates, can be cancelled, and reports the result", async () => {
    const call = deferred<object>();
    call.promise.cancel = vi.fn(() => call.reject(new Error("cancelled")));
    api.update.mockReturnValueOnce(call.promise).mockResolvedValueOnce({ branch: "main", commitId: "c7" });
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Update" }));
    expect(screen.getByText("Updating…")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Cancel update" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Update cancelled"));

    await userEvent.click(screen.getByRole("button", { name: "Update" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Up to date with main", "success"));

    api.update.mockRejectedValueOnce(new Error("offline"));
    await userEvent.click(screen.getByRole("button", { name: "Update" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Update failed: offline"));
  });

  it("reports externals the update could not sync", async () => {
    api.update.mockResolvedValueOnce({ branch: "main", externals: { results: [{ path: "lib", error: "no permission" }], warnings: [], failed: 1, error: "1 external not synced: lib: no permission" } });
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Update" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Up to date with main, but not every external was synced: 1 external not synced: lib: no permission", "error"));
  });

  it("reports files the update skipped because of their names", async () => {
    api.update.mockResolvedValueOnce({ branch: "main", skipped: ["art/aux.txt"] });
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Update" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Up to date with main. 1 path was skipped because Windows cannot store its name: art/aux.txt", "warning"));
  });

  it("keeps a failure an error when names were skipped too", async () => {
    api.update.mockResolvedValueOnce({ branch: "main", skipped: ["aux"], externals: { results: [], warnings: [], failed: 1, error: "lib: no permission" } });
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Update" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Up to date with main, but not every external was synced: lib: no permission. 1 path was skipped because Windows cannot store its name: aux", "error"));
  });

  it("reports an externals step that could not run as a failure", async () => {
    api.update.mockResolvedValueOnce({ branch: "main", externals: { results: [], warnings: [], failed: 0, error: ".nipaexternals: line 1: bad" } });
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Update" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Up to date with main, but not every external was synced: .nipaexternals: line 1: bad", "error"));
  });

  it("updates with optional externals or without any from the Update menu", async () => {
    api.update.mockResolvedValue({ branch: "main" });
    view();
    await fileList();
    await userEvent.click(screen.getByRole("button", { name: "More update options" }));
    await userEvent.click(screen.getByRole("menuitem", { name: /Update with optional externals/ }));
    await waitFor(() => expect(api.update).toHaveBeenCalledWith("/work/game", "all"));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Up to date with main", "success"));
    await userEvent.click(screen.getByRole("button", { name: "More update options" }));
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "More update options" }));
    await userEvent.click(screen.getByRole("menuitem", { name: /Update without externals/ }));
    await waitFor(() => expect(api.update).toHaveBeenLastCalledWith("/work/game", "none"));
  });

  it("syncs, pins and opens externals from the Externals tab", async () => {
    const ext = { path: "vendor/lib", url: "u", pin: "commit c1", commit: "c1", checkedOut: "c2", sparse: [], state: "moved" };
    api.externals.mockResolvedValue({ externals: [ext], warnings: [] });
    api.changes.mockResolvedValue(changeSet({ externals: [ext] }));
    const call = deferred<object>();
    api.syncExternals.mockReturnValueOnce(call.promise).mockResolvedValueOnce({ externals: { results: [{ path: "vendor/lib", error: "no permission" }], warnings: [], failed: 1, error: "" } });
    api.addRepo.mockResolvedValue({ root: "/work/game/vendor/lib", name: "lib", url: "", branch: "main", sparse: null });
    view();
    // The Changes tab only points at the externals that need a look.
    const notice = await screen.findByText("1 external needs attention");
    await userEvent.click(within(notice.parentElement!).getByRole("button", { name: /View externals/ }));
    expect(screen.getByRole("tab", { name: /Externals/ })).toHaveAttribute("aria-selected", "true");
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: /Sync all/ }));
    expect(api.syncExternals).toHaveBeenCalledWith("/work/game", [], false);
    expect(screen.getByText("Syncing externals…")).toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Sync vendor/lib" })).toBeDisabled();
    act(() => progressed({ root: "/work/game", op: "externals", phase: "external", external: { path: "vendor/lib", action: "switched" }, ahead: 0, objectsDone: 0, objectsTotal: 0, bytesDone: 0, bytesTotal: 0 }));
    expect(screen.getByText("Externals: vendor/lib done")).toBeInTheDocument();
    call.resolve({ externals: { results: [{ path: "vendor/lib", action: "switched" }], warnings: [], failed: 0 } });
    await waitFor(() => expect(notify).toHaveBeenCalledWith("1 external synced", "success"));

    await userEvent.click(within(region).getByRole("button", { name: "Sync vendor/lib" }));
    expect(api.syncExternals).toHaveBeenLastCalledWith("/work/game", ["vendor/lib"], false);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("vendor/lib: no permission", "error"));

    await userEvent.click(within(region).getByRole("button", { name: "Open vendor/lib as a repository" }));
    await waitFor(() => expect(onOpenRepo).toHaveBeenCalledWith(expect.objectContaining({ root: "/work/game/vendor/lib" })));
  });

  it("adds, edits, changes the version of, bumps and force-syncs externals from the Externals tab", async () => {
    const ext = { path: "vendor/lib", url: "../lib", pin: "commit c1", commit: "c1", branch: "main", checkedOut: "c2", sparse: [], state: "modified" };
    api.externals.mockResolvedValue({ externals: [ext], warnings: [] });
    api.listProjects.mockResolvedValue([{ org: "studio", orgName: "Studio", orgRole: "member", project: "art", name: "Art", description: "" }]);
    api.remoteBranches.mockResolvedValue([{ name: "main", isDefault: true, protected: false }]);
    api.remoteTags.mockResolvedValue({ tags: [{ name: "v2", commitId: "c7", message: "", createdAt: "", createdBy: "" }], next: "" });
    const adding = deferred<object>();
    api.addExternal.mockReturnValueOnce(adding.promise).mockRejectedValueOnce(new Error("path is already declared"));
    api.editExternal
      .mockResolvedValueOnce({ externals: { results: [{ path: "vendor/lib", action: "switched" }], warnings: [], failed: 0 } })
      .mockResolvedValueOnce({ externals: { results: [{ path: "vendor/lib", action: "switched" }], warnings: [], failed: 0 } });
    api.bumpExternals
      .mockResolvedValueOnce({ externals: { results: [{ path: "vendor/lib", action: "switched" }], warnings: [], failed: 0 } })
      .mockResolvedValueOnce({ externals: { results: [], warnings: [], failed: 0 } })
      .mockResolvedValueOnce({ externals: { results: [{ path: "vendor/lib", error: "local changes" }], warnings: [], failed: 1, error: "1 external not synced: vendor/lib: local changes" } });
    api.syncExternals.mockResolvedValue({ externals: { results: [{ path: "vendor/lib", action: "switched" }], warnings: [], failed: 0 } });
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /Externals/ }));
    const region = await screen.findByRole("region", { name: "Externals" });

    const add = async () => {
      await userEvent.click(within(region).getByRole("button", { name: /^Add/ }));
      const dialog = screen.getByRole("dialog", { name: "Add external" });
      await userEvent.click(await within(dialog).findByRole("option", { name: /Art/ }));
      await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));
    };
    await add();
    expect(api.listProjects).toHaveBeenCalledWith("https://nipa.test");
    expect(api.addExternal).toHaveBeenCalledWith("/work/game", { path: "vendor/art", url: "../art" });
    expect(screen.getByText("Adding external…")).toBeInTheDocument();
    adding.resolve({ externals: { results: [{ path: "vendor/art", action: "cloned" }], warnings: [], failed: 0 } });
    await waitFor(() => expect(notify).toHaveBeenCalledWith("vendor/art added. Push to share the new .nipaexternals.", "success"));
    await add();
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Adding the external failed: path is already declared"));

    // Change version: a tag of the external's project, everything else kept.
    await userEvent.click(within(region).getByRole("button", { name: "Change the version of vendor/lib" }));
    let dialog = screen.getByRole("dialog", { name: "Change version of vendor/lib" });
    await userEvent.click(within(dialog).getByRole("radio", { name: "Tag" }));
    await userEvent.click(await within(dialog).findByRole("option", { name: /v2/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Change version" }));
    expect(api.remoteTags).toHaveBeenCalledWith("https://nipa.test", "studio", "lib", "");
    expect(api.editExternal).toHaveBeenCalledWith("/work/game", { path: "vendor/lib", url: "../lib", tag: "v2" });
    await waitFor(() => expect(notify).toHaveBeenCalledWith("vendor/lib changed. Push to share the new .nipaexternals.", "success"));

    // Edit keeps the pin unless the version is changed.
    await userEvent.click(within(region).getByRole("button", { name: "Edit vendor/lib" }));
    dialog = screen.getByRole("dialog", { name: "Edit external vendor/lib" });
    api.remoteTree.mockResolvedValue({ dirs: [], files: 1, fileBytes: 1 });
    await userEvent.click(within(dialog).getByRole("button", { name: "Folders and options" }));
    expect(api.remoteTree).toHaveBeenCalledWith("https://nipa.test", "studio", "lib", "c1", "");
    await userEvent.click(within(dialog).getByRole("checkbox", { name: /Optional/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Save and sync" }));
    expect(api.editExternal).toHaveBeenLastCalledWith("/work/game", { path: "vendor/lib", url: "../lib", commit: "c1", branch: "main", optional: true });
    await waitFor(() => expect(api.editExternal).toHaveBeenCalledTimes(2));

    await userEvent.click(within(region).getByRole("button", { name: /Bump all/ }));
    expect(api.bumpExternals).toHaveBeenCalledWith("/work/game", []);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("1 external bumped. Push to share the new pin.", "success"));
    await userEvent.click(within(region).getByRole("button", { name: "Bump vendor/lib to the latest commit of main" }));
    expect(api.bumpExternals).toHaveBeenLastCalledWith("/work/game", ["vendor/lib"]);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("No externals to bump", "success"));
    await userEvent.click(within(region).getByRole("button", { name: /Bump all/ }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("1 external not synced: vendor/lib: local changes", "error"));

    await userEvent.click(within(region).getByRole("button", { name: "Force sync vendor/lib" }));
    await userEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Overwrite and sync" }));
    expect(api.syncExternals).toHaveBeenLastCalledWith("/work/game", ["vendor/lib"], true);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("1 external synced", "success"));
  });

  it("shows the repository details tab", async () => {
    view({ ...repo, sparse: ["art"] });
    await userEvent.click(await screen.findByRole("tab", { name: /Details/ }));
    expect(screen.getByText("https://nipa.test/studio/game")).toBeInTheDocument();
    expect(screen.getByText("art")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /History/ })).toBeEnabled();
    await userEvent.click(screen.getByRole("tab", { name: /Changes/ }));
    expect(await fileList()).toBeInTheDocument();
  });

  it("changes which folders the clone downloads", async () => {
    let finish!: (v: unknown) => void;
    api.setSparse.mockReturnValue(new Promise((resolve) => (finish = resolve)));
    api.remoteTree.mockResolvedValue({ dirs: [{ name: "art", path: "art" }, { name: "audio", path: "audio" }], files: 0, fileBytes: 0 });
    view({ ...repo, sparse: ["art"] });
    await userEvent.click(await screen.findByRole("tab", { name: /Details/ }));
    await userEvent.click(screen.getByRole("button", { name: /Change folders/ }));
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("radio", { name: "Only some folders" })).toBeChecked();
    expect(await within(dialog).findByRole("checkbox", { name: "art" })).toBeChecked();
    expect(api.remoteTree).toHaveBeenCalledWith("https://nipa.test", "studio", "game", "main", "");
    const apply = within(dialog).getByRole("button", { name: "Apply" });
    expect(apply).toBeDisabled();
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "art" }));
    expect(apply).toBeDisabled();
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "audio" }));
    await userEvent.click(apply);
    expect(api.setSparse).toHaveBeenCalledWith("/work/game", ["audio"]);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Change folders/ })).toBeDisabled();
    act(() => progressed({ root: "/work/game", op: "sparse", phase: "download", ahead: 0, objectsDone: 1, objectsTotal: 3, bytesDone: 0, bytesTotal: 0 }));
    expect(screen.getByText("Downloading 1/3")).toBeInTheDocument();
    await act(async () => finish({ branch: "main" }));
    expect(notify).toHaveBeenCalledWith("Checkout updated", "success");

    api.setSparse.mockRejectedValueOnce(new Error("offline"));
    await userEvent.click(screen.getByRole("button", { name: /Change folders/ }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("radio", { name: "Everything" }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Apply" }));
    expect(api.setSparse).toHaveBeenLastCalledWith("/work/game", []);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Checkout change failed: offline"));

    await userEvent.click(screen.getByRole("button", { name: /Change folders/ }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
    await userEvent.click(screen.getByRole("button", { name: /Change folders/ }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("links a large full checkout to the folder picker", async () => {
    api.diskUsage.mockResolvedValue({ workingFiles: 9000, workingBytes: 30 * 1024 ** 3, cacheObjects: 0, cacheBytes: 0, pins: [], sparse: [] });
    api.remoteTree.mockResolvedValue({ dirs: [], files: 0, fileBytes: 0 });
    view({ ...repo, sparse: null });
    await userEvent.click(await screen.findByRole("tab", { name: /Details/ }));
    expect(await screen.findByText("30 GB")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Check out only the folders you need/ }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("cannot edit folders of a clone with an unreadable URL", async () => {
    view({ ...repo, url: "weird", sparse: null });
    await userEvent.click(await screen.findByRole("tab", { name: /Details/ }));
    await userEvent.click(screen.getByRole("button", { name: /Change folders/ }));
    expect(screen.getByText(/server address cannot be read/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

describe("history, branches and pending operations", () => {
  const commit = { id: "c2", hash: "h2", parents: ["c1"], author: "Ana", email: "ana@studio.dev", message: "Paint hero", date: "2026-11-04T09:00:00Z" };

  beforeEach(() => {
    api.history.mockResolvedValue({ commits: [commit], next: "" });
    api.commitFiles.mockResolvedValue([textDiff]);
    api.tags.mockResolvedValue([{ name: "v1", commitId: "c1", message: "", createdAt: "", createdBy: "" }]);
    api.branches.mockResolvedValue([
      { name: "main", commitId: "c2", default: true, protected: false },
      { name: "feature", commitId: "c3", default: false, protected: false },
    ]);
  });

  it("reverts a commit from History and reports conflicts", async () => {
    api.revert.mockResolvedValue({ revert: { committed: false, noChange: false, skipped: false, aborted: false, conflicts: ["a.txt"] } });
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /History/ }));
    await userEvent.click(await screen.findByRole("button", { name: /Revert/ }));
    await userEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Revert" }));
    expect(api.revert).toHaveBeenCalledWith("/work/game", { target: "c2" });
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Revert stopped: 1 file conflict. Resolve them, then continue.", "error"));
  });

  it("switches branches and checks out tags", async () => {
    api.switchBranch.mockResolvedValue({ branch: "feature", commitId: "c3" });
    api.checkoutTag.mockResolvedValue({ branch: "main", commitId: "c1" });
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /Branches/ }));
    await userEvent.click(await screen.findByRole("button", { name: "Switch" }));
    expect(api.switchBranch).toHaveBeenCalledWith("/work/game", "feature");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Switched to feature", "success"));
    await userEvent.click(screen.getByRole("button", { name: "Check out" }));
    expect(api.checkoutTag).toHaveBeenCalledWith("/work/game", "v1");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Checked out tag v1", "success"));
  });

  it("shows the detached banner and switches back", async () => {
    api.changes.mockResolvedValue(changeSet({ detached: "v1" }));
    api.switchBranch.mockResolvedValue({ branch: "main" });
    view();
    const banner = await screen.findByRole("status");
    expect(banner).toHaveTextContent("Checked out at tag v1");
    expect(screen.getByRole("button", { name: "Update" })).toBeDisabled();
    expect(screen.getByTitle(/Checked out at tag v1/)).toBeInTheDocument();
    await userEvent.click(within(banner).getByRole("button", { name: /Back to main/ }));
    expect(api.switchBranch).toHaveBeenCalledWith("/work/game", "main");
  });

  it("names a detached commit by its short id", async () => {
    api.changes.mockResolvedValue(changeSet({ detached: "4fz1k9q2abcdefgh", detachedKind: "commit" }));
    view();
    const banner = await screen.findByRole("status");
    expect(banner).toHaveTextContent("Checked out at commit 4fz1k9q2ab. You can look and build");
    expect(screen.getByTitle("Checked out at commit 4fz1k9q2ab; the clone's branch is main")).toHaveTextContent("4fz1k9q2ab");
    expect(screen.getByText("Viewing commit 4fz1k9q2ab")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Update" })).toBeDisabled();
  });

  it("continues, skips or aborts a waiting revert", async () => {
    api.changes.mockResolvedValue(changeSet({ pending: "revert", pendingRemaining: 3, conflicts: ["a.txt", "b.txt", "c.txt"], resolved: ["c.txt"] }));
    api.conflicts.mockResolvedValue(conflictSet("revert"));
    api.revert.mockResolvedValue({ revert: { committed: false, noChange: false, skipped: false, aborted: true, conflicts: [] } });
    const first = view();
    let banner = await screen.findByRole("status");
    expect(banner).toHaveTextContent("2 conflicting files. Fix them, then continue. 2 more commits to revert after this one.");
    expect(within(banner).getByRole("button", { name: "Continue" })).toBeDisabled();
    first.unmount();

    api.changes.mockResolvedValue(changeSet({ pending: "revert", pendingRemaining: 3, conflicts: ["a.txt"], resolved: ["a.txt"] }));
    view();
    banner = await screen.findByRole("status");
    expect(within(banner).queryByRole("button", { name: /Resolve conflicts/ })).not.toBeInTheDocument();
    for (const mode of ["Continue", "Skip", "Abort"]) {
      await userEvent.click(within(banner).getByRole("button", { name: mode }));
      expect(api.revert).toHaveBeenLastCalledWith("/work/game", { mode: mode.toLowerCase() });
      await waitFor(() => expect(within(banner).getByRole("button", { name: mode })).toBeEnabled());
    }
    expect(notify).toHaveBeenCalledWith("Revert aborted; the clone is back where it was", "success");
  });

  it("explains a waiting merge and a waiting revert without conflicts", async () => {
    api.changes.mockResolvedValueOnce(changeSet({ pending: "merge" }));
    const first = view();
    expect(await screen.findByRole("status")).toHaveTextContent("A merge is waiting: everything is resolved.");
    first.unmount();
    api.changes.mockResolvedValue(changeSet({ pending: "revert", pendingRemaining: 2 }));
    view();
    expect(await screen.findByRole("status")).toHaveTextContent("A revert is waiting to be continued. 1 more commit to revert after this one.");
  });

  it("opens the merge requests tab", async () => {
    api.mergeRequests.mockResolvedValue({ items: [], next: 0 });
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /Merge requests/ }));
    expect(await screen.findByText("No merge requests here yet")).toBeInTheDocument();
    expect(api.mergeRequests).toHaveBeenCalledWith("/work/game", { status: "open", search: "", after: 0 });
  });

  it("opens a merge request an intent names, again for the next one", async () => {
    api.mergeRequests.mockResolvedValue({ items: [], next: 0 });
    api.mergeRequest.mockRejectedValue(new Error("nope"));
    const { rerender } = renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "mrs", number: 7, seq: 1 }} />);
    await waitFor(() => expect(api.mergeRequest).toHaveBeenCalledWith("/work/game", 7));
    rerender(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "mrs", number: 8, seq: 2 }} />);
    await waitFor(() => expect(api.mergeRequest).toHaveBeenCalledWith("/work/game", 8));
  });

  it("shows a tab that simple mode hides while an intent asks for it", async () => {
    setMode("simple");
    try {
      api.mergeRequests.mockResolvedValue({ items: [], next: 0 });
      api.mergeRequest.mockRejectedValue(new Error("nope"));
      renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "mrs", number: 7, seq: 1 }} />);
      await waitFor(() => expect(api.mergeRequest).toHaveBeenCalledWith("/work/game", 7));
      const mrs = screen.getByRole("tab", { name: /Merge requests/ });
      expect(mrs).toHaveAttribute("aria-selected", "true");
      await userEvent.click(screen.getByRole("tab", { name: /Changes/ }));
      expect(screen.queryByRole("tab", { name: /Merge requests/ })).toBeNull();
    } finally {
      setMode("full");
    }
  });

  it("drops a tab pinned by an intent when simple mode is switched off or the view moves on", async () => {
    setMode("simple");
    try {
      api.mergeRequests.mockResolvedValue({ items: [], next: 0 });
      api.mergeRequest.mockRejectedValue(new Error("nope"));
      renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "mrs", number: 7, seq: 1 }} />);
      expect(await screen.findByRole("tab", { name: /Merge requests/ })).toBeInTheDocument();
      act(() => setMode("full"));
      await userEvent.click(screen.getByRole("tab", { name: /Changes/ }));
      act(() => setMode("simple"));
      expect(screen.queryByRole("tab", { name: /Merge requests/ })).toBeNull();
    } finally {
      setMode("full");
    }
  });

  it("does not pin a tab in full mode", async () => {
    api.branches.mockResolvedValue([]);
    api.tags.mockResolvedValue([]);
    renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "branches", seq: 1 }} />);
    expect(await screen.findByRole("tab", { name: /Branches/ })).toHaveAttribute("aria-selected", "true");
    act(() => setMode("simple"));
    expect(screen.queryByRole("tab", { name: /Branches/ })).toBeNull();
    expect(screen.getByRole("tab", { name: /Changes/ })).toHaveAttribute("aria-selected", "true");
    act(() => setMode("full"));
  });

  it("shows the project activity and opens what a row points at", async () => {
    const event = (over: object) => ({ id: "x", kind: "commit", time: new Date().toISOString(), actor: "Ana", title: "t", branch: "main", commitId: "", number: 0, path: "", ...over });
    api.projectActivity.mockResolvedValue({
      events: [event({ id: "commit:c9", title: "Fix door", commitId: "c9" }), event({ id: "mr:5:mr_opened", kind: "mr_opened", title: "Walls", number: 5 }), event({ id: "lock:l1", kind: "lock", title: "art/door.psd", path: "art/door.psd" })],
      truncated: false,
      partial: false,
    });
    api.history.mockResolvedValue({ commits: [], next: "" });
    api.commitFiles.mockResolvedValue([]);
    api.mergeRequests.mockResolvedValue({ items: [], next: 0 });
    api.mergeRequest.mockRejectedValue(new Error("nope"));
    view();

    await userEvent.click(await screen.findByRole("tab", { name: /Activity/ }));
    await userEvent.click(await screen.findByRole("button", { name: /Fix door/ }));
    expect(screen.getByRole("tab", { name: /History/ })).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(api.history).toHaveBeenCalledWith("/work/game", expect.objectContaining({ start: "c9" })));

    await userEvent.click(screen.getByRole("tab", { name: /Activity/ }));
    await userEvent.click(await screen.findByRole("button", { name: /Walls/ }));
    expect(screen.getByRole("tab", { name: /Merge requests/ })).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(api.mergeRequest).toHaveBeenCalledWith("/work/game", 5));

    await userEvent.click(screen.getByRole("tab", { name: /Activity/ }));
    await userEvent.click(await screen.findByRole("button", { name: /art\/door.psd/ }));
    expect(screen.getByRole("tab", { name: /Locks/ })).toHaveAttribute("aria-selected", "true");
  });

  it("resolves a waiting merge, then finishes it", async () => {
    api.changes.mockResolvedValue(changeSet({ pending: "merge", conflicts: ["a.txt", "hero.png"], resolved: ["a.txt"] }));
    api.conflicts.mockResolvedValue(conflictSet("merge"));
    api.conflictDiff.mockResolvedValue(null);
    view();
    const banner = await screen.findByRole("status");
    await waitFor(() => expect(banner).toHaveTextContent("Merging feature into main: 1 conflicting file left to resolve."));
    expect(within(banner).getByRole("button", { name: "Finish merge" })).toBeDisabled();
    expect(screen.getByRole("tab", { name: /Conflicts/ })).toHaveTextContent("1");
    await userEvent.click(within(banner).getByRole("button", { name: /Resolve conflicts/ }));
    expect(screen.getByRole("tab", { name: /Conflicts/ })).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByRole("list", { name: "Conflicted files" })).toBeInTheDocument();

    api.abortMerge.mockResolvedValue({ merge: { upToDate: false, fastForwarded: false, mergeCommitted: false, aborted: true, conflicts: [] } });
    await userEvent.click(within(banner).getByRole("button", { name: "Abort" }));
    expect(api.abortMerge).toHaveBeenCalledWith("/work/game");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Merge aborted; the clone is back at the branch head", "success"));

    api.abortMerge.mockResolvedValue({ merge: { upToDate: false, fastForwarded: false, mergeCommitted: false, aborted: true, conflicts: [] }, skipped: ["art/aux.txt"] });
    await userEvent.click(within(banner).getByRole("button", { name: "Abort" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Merge aborted; the clone is back at the branch head. 1 path was skipped because Windows cannot store its name: art/aux.txt", "warning"));
  });

  it("finishes a resolved merge with a merge commit message", async () => {
    api.changes.mockResolvedValue(changeSet({ pending: "merge", conflicts: ["a.txt"], resolved: ["a.txt"] }));
    api.conflicts.mockResolvedValue(conflictSet("merge"));
    api.push.mockResolvedValue({ commitId: "c9" });
    view();
    const banner = await screen.findByRole("status");
    await waitFor(() => expect(within(banner).getByRole("button", { name: "Finish merge" })).toBeEnabled());
    expect(screen.queryByRole("tab", { name: /Conflicts/ })).toHaveTextContent(/^Conflicts$/);
    await userEvent.click(within(banner).getByRole("button", { name: "Finish merge" }));
    expect(api.push).toHaveBeenCalledWith("/work/game", "Merge branch 'feature' into 'main'");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Merged and pushed to main (c9)", "success"));
    api.push.mockRejectedValueOnce(new Error("offline"));
    await userEvent.click(within(banner).getByRole("button", { name: "Finish merge" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Push failed: offline"));
  });

  it("merges a branch from the Branches tab and opens the conflicts", async () => {
    api.branches.mockResolvedValue([
      { name: "main", commitId: "c2", default: true, protected: false },
      { name: "feature", commitId: "c3", default: false, protected: false },
    ]);
    api.tags.mockResolvedValue([]);
    api.merge.mockResolvedValue({ merge: { upToDate: false, fastForwarded: false, mergeCommitted: false, aborted: false, conflicts: ["a.txt"] } });
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /Branches/ }));
    await userEvent.click(await screen.findByRole("button", { name: "Merge into main" }));
    api.changes.mockResolvedValue(changeSet({ pending: "merge", conflicts: ["a.txt"] }));
    api.conflicts.mockResolvedValue({ ...conflictSet("merge"), files: [{ path: "a.txt", kind: "text", binary: false, resolved: false, viewer: "text" }] });
    api.conflictTexts.mockResolvedValue({ base: { text: "a\n", missing: false }, ours: { text: "b\n", missing: false }, theirs: { text: "c\n", missing: false }, working: { text: "<<<<<<< ours\nb\n=======\nc\n>>>>>>> theirs\n", missing: false } });
    await userEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Merge" }));
    expect(api.merge).toHaveBeenCalledWith("/work/game", "feature");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("The merge stopped: 1 file conflict. Resolve them, then finish the merge.", "error"));
    await waitFor(() => expect(screen.getByRole("tab", { name: /Conflicts/ })).toHaveAttribute("aria-selected", "true"));
    expect(await screen.findByRole("region", { name: "Conflict 1" })).toBeInTheDocument();
  });

  it("describes every merge outcome", () => {
    const base = { upToDate: false, fastForwarded: false, mergeCommitted: false, aborted: false, conflicts: [] as string[] };
    expect(describeMerge({ merge: { ...base, conflicts: ["a", "b"] } }, "main")[0]).toContain("2 files conflict");
    expect(describeMerge({ merge: { ...base, upToDate: true } }, "main")[0]).toBe("main already has those changes");
    expect(describeMerge({ merge: { ...base, fastForwarded: true } }, "main")[0]).toBe("Fast-forwarded main");
    expect(describeMerge({ merge: { ...base, mergeCommitted: true } }, "main")[0]).toBe("Merged and pushed to main");
    expect(describeMerge({}, "main")[0]).toBe("Merged and pushed to main");
  });

  it("describes every revert outcome", () => {
    const base = { committed: false, noChange: false, skipped: false, aborted: false, conflicts: [] as string[] };
    expect(describeRevert({ revert: { ...base, conflicts: ["a", "b"] } })[0]).toContain("2 files conflict");
    expect(describeRevert({ revert: { ...base, skipped: true } })[0]).toBe("Skipped that commit");
    expect(describeRevert({ revert: { ...base, noChange: true } })[0]).toContain("Nothing to revert");
    expect(describeRevert({ revert: { ...base, committed: true } })[0]).toBe("Reverted and pushed");
    expect(describeRevert({})[0]).toBe("Reverted and pushed");
  });
});

describe("Activity and navigation", () => {
  const activity = { root: "/work/game", name: "game", incoming: 2, reviewRequests: 0, error: "", events: [] };

  it("counts incoming commits on Update until the clone is updated", async () => {
    api.update.mockResolvedValue({ branch: "main", commitId: "c7" });
    const { rerender } = renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} activity={activity} />);
    const update = await screen.findByRole("button", { name: /Update/ });
    expect(update).toHaveTextContent("2");
    expect(update).toHaveAttribute("title", "2 new commits on main (Ctrl+Shift+U)");
    await userEvent.click(update);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Up to date with main", "success"));
    expect(screen.getByRole("button", { name: /Update/ })).toHaveAttribute("title", "Get the latest version of the branch (Ctrl+Shift+U)");

    rerender(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} activity={{ ...activity, incoming: 1 }} />);
    expect(screen.getByRole("button", { name: /Update/ })).toHaveAttribute("title", "1 new commit on main (Ctrl+Shift+U)");
    rerender(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} activity={{ ...activity, incoming: 100 }} />);
    expect(screen.getByRole("button", { name: /Update/ })).toHaveTextContent("100+");
  });

  it("opens the tab and commit an intent asks for", async () => {
    const commit = { id: "c1", hash: "h1", message: "Paint hero", author: "Alice", email: "", createdAt: "", parents: [] };
    api.history.mockResolvedValue({ commits: [commit], next: "" });
    api.commitFiles.mockResolvedValue([]);
    const { rerender } = renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "history", commit: "c9", seq: 1 }} />);
    expect(await screen.findByRole("tab", { name: /History/ })).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(api.history).toHaveBeenCalledWith("/work/game", expect.objectContaining({ start: "c9", limit: 1 })));

    rerender(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "nowhere", seq: 2 }} />);
    expect(screen.getByRole("tab", { name: /History/ })).toHaveAttribute("aria-selected", "true");
    rerender(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "history", commit: "c1", seq: 3 }} />);
    expect(await screen.findAllByText("Paint hero")).not.toHaveLength(0);
  });

  it("lists Files first and opens the file a link points at", async () => {
    api.files.mockImplementation(async (_root: string, dir: string) => ({
      dir,
      entries:
        dir === ""
          ? [{ name: "art", path: "art", isDir: true, size: 0, binary: false, kind: "", status: "", staged: false, childrenChanged: true, tracked: true, hash: "", mtime: 0 }]
          : [{ name: "hero.png", path: "art/hero.png", isDir: false, size: 9, binary: true, kind: "image", status: "modified", staged: false, childrenChanged: false, tracked: true, hash: "h", mtime: 3 }],
    }));
    api.fileInfo.mockResolvedValue({ entry: { path: "art/hero.png" }, lastCommit: null });
    api.fileView.mockResolvedValue(null);
    api.history.mockResolvedValue({ commits: [{ id: "c7", hash: "h7", message: "Paint hero", author: "Alice", email: "", date: "", parents: [] }], next: "" });
    api.commitFiles.mockResolvedValue([]);
    api.tags.mockResolvedValue([]);
    api.restoreRevision.mockResolvedValue({ commitId: "c7" });
    renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "files", path: "art/hero.png", seq: 1 }} />);
    expect(screen.getAllByRole("tab")[0]).toHaveTextContent("Files");
    expect(screen.getByRole("tab", { name: /Files/ })).toHaveAttribute("aria-selected", "true");
    const versions = await screen.findByRole("region", { name: "Versions" });
    await userEvent.click(await within(versions).findByRole("button", { name: "Get this version" }));
    await userEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Get this version" }));
    expect(api.restoreRevision).toHaveBeenCalledWith("/work/game", "art/hero.png", "c7");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("art/hero.png is now the version from c7. Push it to share it, or discard the change.", "success"));

    await userEvent.click(within(screen.getByRole("toolbar", { name: "File actions" })).getByRole("button", { name: "History" }));
    expect(screen.getByRole("tab", { name: /History/ })).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(api.history).toHaveBeenCalledWith("/work/game", expect.objectContaining({ path: "art/hero.png" })));
    expect(screen.getByRole("textbox", { name: "Path filter" })).toHaveValue("art/hero.png");
  });

  it("downloads a folder outside the sparse checkout from the Files tab", async () => {
    api.files.mockResolvedValue({ dir: "", entries: [] });
    api.remoteTree.mockResolvedValue({ files: 0, fileBytes: 0, dirs: [{ name: "Docs", path: "Docs" }] });
    api.setSparse.mockResolvedValue({ branch: "main" });
    renderWithProviders(<RepoView repo={{ ...repo, sparse: ["Art"] }} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "files", seq: 1 }} />);
    const docs = await screen.findByText("Docs", { selector: "[role=row] span" });
    fireEvent.doubleClick(docs);
    expect(api.setSparse).toHaveBeenCalledWith("/work/game", ["Art", "Docs"]);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Checkout updated", "success"));
  });
});

describe("palette actions and shortcuts", () => {
  const withIntent = (intent: Intent, r: Repo = repo) => <RepoView repo={r} removing={false} onRemove={() => {}} notify={notify} intent={intent} />;

  it("runs update, refresh and push-message intents", async () => {
    api.update.mockResolvedValue({ branch: "main" });
    const { rerender } = renderWithProviders(withIntent({ tab: "", action: "update", seq: 1 }));
    await waitFor(() => expect(api.update).toHaveBeenCalledWith("/work/game", ""));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Up to date with main", "success"));
    rerender(withIntent({ tab: "", action: "update", seq: 1 }));
    expect(api.update).toHaveBeenCalledTimes(1);

    const before = api.changes.mock.calls.length;
    rerender(withIntent({ tab: "", action: "refresh", seq: 2 }));
    await waitFor(() => expect(api.changes.mock.calls.length).toBeGreaterThan(before));

    rerender(withIntent({ tab: "history", seq: 3 }));
    rerender(withIntent({ tab: "changes", action: "focus-message", seq: 4 }));
    await waitFor(() => expect(screen.getByLabelText("Push message")).toHaveFocus());
  });

  it("switches branch, checks out a tag and refuses while busy", async () => {
    let finish: (v: unknown) => void = () => {};
    api.switchBranch.mockReturnValue(new Promise((resolve) => (finish = resolve)));
    api.checkoutTag.mockResolvedValue({ branch: "main" });
    const { rerender } = renderWithProviders(withIntent({ tab: "branches", action: "switch", target: "feature", seq: 1 }));
    await waitFor(() => expect(api.switchBranch).toHaveBeenCalledWith("/work/game", "feature"));
    rerender(withIntent({ tab: "branches", action: "checkout-tag", target: "v1", seq: 2 }));
    expect(notify).toHaveBeenCalledWith("Wait until switch finishes");
    rerender(withIntent({ tab: "branches", action: "switch", target: "other", seq: 3 }));
    rerender(withIntent({ tab: "", action: "update", seq: 4 }));
    expect(notify).toHaveBeenCalledTimes(3);
    act(() => finish({ branch: "feature" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Switched to feature", "success"));
    rerender(withIntent({ tab: "branches", action: "checkout-tag", target: "v1", seq: 5 }));
    await waitFor(() => expect(api.checkoutTag).toHaveBeenCalledWith("/work/game", "v1"));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Checked out tag v1", "success"));
  });

  it("does not update a clone checked out at a tag", async () => {
    api.changes.mockResolvedValue(changeSet({ detached: "v1" }));
    const { rerender } = renderWithProviders(withIntent({ tab: "changes", seq: 1 }));
    await screen.findByText(/Checked out at tag/);
    rerender(withIntent({ tab: "", action: "update", seq: 2 }));
    expect(notify).toHaveBeenCalledWith("Checked out at tag v1: switch back to a branch to update");
    expect(api.update).not.toHaveBeenCalled();
  });

  it("opens the new merge request dialog", async () => {
    api.mergeRequests.mockResolvedValue({ items: [], next: 0 });
    api.branches.mockResolvedValue([{ name: "main", commitId: "c1", default: true, protected: false }]);
    renderWithProviders(withIntent({ tab: "mrs", action: "new-mr", seq: 1 }));
    expect(await screen.findByRole("dialog", { name: "New merge request" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Merge requests/ })).toHaveAttribute("aria-selected", "true");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "New merge request" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("tab", { name: /Changes/ }));
    await userEvent.click(screen.getByRole("tab", { name: /Merge requests/ }));
    await screen.findByRole("button", { name: "New" });
    expect(screen.queryByRole("dialog", { name: "New merge request" })).not.toBeInTheDocument();
  });

  it("locks a file in the lock scope", async () => {
    api.lock.mockResolvedValue({ locked: ["art/hero.png"], failed: [] });
    api.lockStatus.mockResolvedValue({ userId: "me", branch: "feature", defaultBranch: false, lockScope: "branch", canReleaseAny: false, locks: [], files: [] });
    renderWithProviders(withIntent({ tab: "locks", action: "lock", path: "art/hero.png", seq: 1 }));
    await waitFor(() => expect(api.lock).toHaveBeenCalledWith("/work/game", "feature", ["art/hero.png"]));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Locked art/hero.png", "success"));
  });

  it("locks in the watched branch scope, mainline included", async () => {
    api.lock.mockResolvedValue({ locked: ["art/hero.png"], failed: [] });
    api.lockStatus.mockResolvedValue({ userId: "me", branch: "main", defaultBranch: true, lockScope: "branch", canReleaseAny: false, locks: [], files: [] });
    renderWithProviders(withIntent({ tab: "locks", action: "lock", path: "art/hero.png", branch: "feature", seq: 1 }));
    await waitFor(() => expect(api.lock).toHaveBeenCalledWith("/work/game", "feature", ["art/hero.png"]));
  });

  it("reports a lock status that cannot be read", async () => {
    api.lockStatus.mockRejectedValue(new Error("offline"));
    renderWithProviders(withIntent({ tab: "", action: "lock", path: "art/hero.png", seq: 1 }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Locking failed: offline"));
    expect(api.lock).not.toHaveBeenCalled();
  });

  it("ignores actions for an unavailable clone", async () => {
    renderWithProviders(withIntent({ tab: "", action: "update", seq: 1 }, { ...repo, error: "gone" }));
    expect(await screen.findByText("This clone is unavailable")).toBeInTheDocument();
    expect(api.update).not.toHaveBeenCalled();
  });

  it("numbers tabs with Conflicts while a merge waits", async () => {
    api.changes.mockResolvedValue(changeSet({ pending: "merge", conflicts: ["a.txt"] }));
    api.conflicts.mockResolvedValue(conflictSet("merge"));
    api.history.mockResolvedValue({ commits: [], next: "" });
    api.tags.mockResolvedValue([]);
    view();
    const conflicts = await screen.findByRole("tab", { name: /Conflicts/ });
    expect(conflicts).toHaveAttribute("title", "Ctrl+3");
    fireEvent.keyDown(document.body, { key: "4", ctrlKey: true });
    expect(screen.getByRole("tab", { name: /History/ })).toHaveAttribute("aria-selected", "true");
  });

  it("switches tabs, updates, refreshes and focuses the message from the keyboard", async () => {
    api.update.mockResolvedValue({ branch: "main" });
    api.files.mockResolvedValue({ dir: "", entries: [] });
    api.history.mockResolvedValue({ commits: [], next: "" });
    api.tags.mockResolvedValue([]);
    view();
    await fileList();
    expect(screen.getByRole("tab", { name: /History/ })).toHaveAttribute("title", "Ctrl+3");
    fireEvent.keyDown(document.body, { key: "3", ctrlKey: true });
    expect(screen.getByRole("tab", { name: /History/ })).toHaveAttribute("aria-selected", "true");
    fireEvent.keyDown(document.body, { key: "1", metaKey: true });
    expect(screen.getByRole("tab", { name: /Files/ })).toHaveAttribute("aria-selected", "true");
    fireEvent.keyDown(document.body, { key: "9", ctrlKey: true });
    expect(screen.getByRole("tab", { name: /Details/ })).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(document.body, { key: "M", ctrlKey: true, shiftKey: true });
    await waitFor(() => expect(screen.getByLabelText("Push message")).toHaveFocus());
    expect(screen.getByRole("tab", { name: /Changes/ })).toHaveAttribute("aria-selected", "true");

    const before = api.changes.mock.calls.length;
    fireEvent.keyDown(screen.getByLabelText("Push message"), { key: "r", ctrlKey: true });
    await waitFor(() => expect(api.changes.mock.calls.length).toBeGreaterThan(before));

    fireEvent.keyDown(document.body, { key: "U", ctrlKey: true, shiftKey: true });
    await waitFor(() => expect(api.update).toHaveBeenCalledWith("/work/game", ""));
  });

  it("moves through and stages files with J, K and Space", async () => {
    api.stage.mockResolvedValue(changeSet());
    api.unstage.mockResolvedValue(changeSet());
    view();
    const list = await fileList();
    const selected = () => within(list).getByRole("option", { selected: true });
    expect(selected()).toHaveAttribute("title", "src/player.go");
    fireEvent.keyDown(document.body, { key: "j" });
    expect(selected()).toHaveAttribute("title", "art/hero.png");
    fireEvent.keyDown(document.body, { key: "ArrowDown" });
    fireEvent.keyDown(document.body, { key: "j" });
    fireEvent.keyDown(document.body, { key: "j" });
    expect(selected()).toHaveAttribute("title", "old.wav");
    fireEvent.keyDown(document.body, { key: "k" });
    fireEvent.keyDown(document.body, { key: "ArrowUp" });
    expect(selected()).toHaveAttribute("title", "art/hero.png");
    fireEvent.keyDown(document.body, { key: " " });
    await waitFor(() => expect(api.stage).toHaveBeenCalledWith("/work/game", ["art/hero.png"]));

    list.focus();
    await userEvent.keyboard("{ArrowUp}");
    expect(selected()).toHaveAttribute("title", "src/player.go");
    await userEvent.keyboard(" ");
    await waitFor(() => expect(api.unstage).toHaveBeenCalledWith("/work/game", ["src/player.go"]));

    fireEvent.keyDown(screen.getByLabelText("Push message"), { key: "j" });
    expect(selected()).toHaveAttribute("title", "src/player.go");
  });

  it("switches to a folder tree, keeps it and the collapsed folders, and steps in tree order", async () => {
    api.changes.mockResolvedValue(changeSet({ staged: [], unstaged: [
      { path: "notes.txt", status: "modified", kind: "text" },
      { path: "art/hero.png", status: "modified", kind: "image" },
      { path: "art/a.png", status: "modified", kind: "image" },
    ] }));
    const first = view();
    const list = await fileList();
    const selected = () => within(list).getByRole("option", { selected: true });
    const asList = screen.getByRole("button", { name: "View as list" });
    const asTree = screen.getByRole("button", { name: "View as tree" });
    expect(asList).toHaveAttribute("aria-pressed", "true");
    expect(selected()).toHaveAttribute("title", "notes.txt");
    fireEvent.keyDown(document.body, { key: "j" });
    expect(selected()).toHaveAttribute("title", "art/hero.png");

    await userEvent.click(asTree);
    expect(asTree).toHaveAttribute("aria-pressed", "true");
    expect(readSetting("nipa.changesView")).toBe("tree");
    expect(within(list).getAllByRole("option").map((o) => o.getAttribute("title"))).toEqual(["art/a.png", "art/hero.png", "notes.txt"]);
    fireEvent.keyDown(document.body, { key: "j" });
    expect(selected()).toHaveAttribute("title", "notes.txt");
    fireEvent.keyDown(document.body, { key: "k" });
    fireEvent.keyDown(document.body, { key: "k" });
    expect(selected()).toHaveAttribute("title", "art/a.png");

    await userEvent.click(within(list).getByRole("button", { name: "Collapse art" }));
    expect(within(list).getAllByRole("option").map((o) => o.getAttribute("title"))).toEqual(["notes.txt"]);
    expect(readSetting(repoSetting(repo.root, "changes.collapsed"))).toBe('["u:art"]');
    // The hidden file stays selected and keeps its diff.
    await waitFor(() => expect(api.fileDiff).toHaveBeenLastCalledWith("/work/game", "art/a.png"));
    fireEvent.keyDown(document.body, { key: "j" });
    expect(selected()).toHaveAttribute("title", "notes.txt");
    first.unmount();

    view();
    const again = await fileList();
    expect(screen.getByRole("button", { name: "View as tree" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(within(again).getByRole("button", { name: "Expand art" }));
    expect(readSetting(repoSetting(repo.root, "changes.collapsed"))).toBe("[]");
    expect(within(again).getAllByRole("option")).toHaveLength(3);
    await userEvent.click(screen.getByRole("button", { name: "View as list" }));
    expect(readSetting("nipa.changesView")).toBe("list");
    expect(within(again).getAllByRole("option").map((o) => o.getAttribute("title"))).toEqual(["notes.txt", "art/hero.png", "art/a.png"]);
  });

  it("opens search from the header", async () => {
    const onSearch = vi.fn();
    renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} onSearch={onSearch} />);
    await userEvent.click(screen.getByRole("button", { name: "Search" }));
    expect(onSearch).toHaveBeenCalled();
  });
});

const wipShelf = {
  id: "s1",
  name: "Hero WIP",
  createdAt: new Date().toISOString(),
  branch: "main",
  size: 2048,
  entries: [{ path: "art/hero.png", status: "modified", staged: false, untracked: false, locked: true, size: 2048, binary: true, kind: "image" }],
};

describe("shelves", () => {
  it("shelves the checked changes", async () => {
    api.shelve.mockResolvedValue({ shelf: { ...wipShelf, entries: wipShelf.entries } });
    view();
    await userEvent.click(await screen.findByRole("button", { name: /Shelve…/ }));
    const dialog = screen.getByRole("dialog", { name: "Shelve changes" });
    await userEvent.click(within(dialog).getByRole("checkbox", { name: /notes.txt/ }));
    await userEvent.type(within(dialog).getByRole("textbox"), "Hero WIP");
    await userEvent.click(within(dialog).getByRole("button", { name: "Shelve 3 files" }));
    expect(api.shelve).toHaveBeenCalledWith("/work/game", { name: "Hero WIP", paths: ["src/player.go", "art/hero.png", "old.wav"] });
    await waitFor(() => expect(notify).toHaveBeenCalledWith('Shelved 1 file as "Hero WIP"', "success"));
  });

  it("shelves one file from its row", async () => {
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Shelve art/hero.png" }));
    const dialog = screen.getByRole("dialog", { name: "Shelve changes" });
    expect(within(dialog).getByRole("button", { name: "Shelve 1 file" })).toBeEnabled();
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("previews and applies a shelf", async () => {
    api.shelves.mockResolvedValue({ shelves: [wipShelf], applying: "" });
    api.shelfFiles.mockResolvedValue([{ ...imageDiff, oldSource: "shelf_base", newSource: "shelf", oldRevision: "s1", newRevision: "s1" }]);
    api.imageDiff.mockResolvedValue(null);
    api.applyShelf.mockResolvedValue({ shelfApply: { shelfId: "s1", name: "Hero WIP", conflicts: [], dropped: true, aborted: false } });
    view();
    const panel = await screen.findByRole("region", { name: "Shelves" });
    await userEvent.click(within(panel).getByRole("button", { name: /Hero WIP/ }));
    await userEvent.click(within(panel).getByRole("button", { name: /hero.png/ }));
    expect(await screen.findByText(/Shelved version of/)).toBeInTheDocument();
    expect(api.shelfFiles).toHaveBeenCalledWith("/work/game", "s1");
    await userEvent.click(within(panel).getByRole("button", { name: "Apply" }));
    expect(api.applyShelf).toHaveBeenCalledWith("/work/game", "s1", false);
    await waitFor(() => expect(notify).toHaveBeenCalledWith('Applied "Hero WIP" and deleted the shelf', "success"));
  });

  it("opens the Conflicts tab when an apply conflicts and aborts it from the banner", async () => {
    api.shelves.mockResolvedValue({ shelves: [wipShelf], applying: "" });
    api.applyShelf.mockResolvedValue({ shelfApply: { shelfId: "s1", name: "Hero WIP", conflicts: ["art/hero.png"], dropped: false, aborted: false } });
    view();
    const panel = await screen.findByRole("region", { name: "Shelves" });
    await userEvent.click(within(panel).getByRole("button", { name: /Hero WIP/ }));
    api.changes.mockResolvedValue(changeSet({ pending: "shelf", conflicts: ["art/hero.png"], resolved: [] }));
    api.conflicts.mockResolvedValue({ ...conflictSet("merge"), op: "shelf", theirs: { id: "s1", label: "shelf Hero WIP" } });
    api.conflictDiff.mockResolvedValue(null);
    await userEvent.click(within(panel).getByRole("button", { name: "Apply and keep" }));
    expect(api.applyShelf).toHaveBeenCalledWith("/work/game", "s1", true);
    await waitFor(() => expect(notify).toHaveBeenCalledWith('Applying "Hero WIP" stopped: 1 file conflict. Resolve them in the Conflicts tab.', "error"));
    const banner = await screen.findByRole("status");
    await waitFor(() => expect(banner).toHaveTextContent('Applying shelf "Hero WIP": 1 conflicting file left.'));
    expect(await screen.findByText("Applying shelf Hero WIP")).toBeInTheDocument();

    api.abortShelfApply.mockResolvedValue({ shelfApply: { shelfId: "s1", name: "Hero WIP", conflicts: [], dropped: false, aborted: true } });
    await userEvent.click(within(banner).getByRole("button", { name: "Abort" }));
    expect(api.abortShelfApply).toHaveBeenCalledWith("/work/game");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Stopped applying the shelf; the files are back as they were and the shelf was kept", "success"));
  });

  it("offers to shelve the changes an update would replace, then updates", async () => {
    api.syncPlan.mockResolvedValue(["art/hero.png"]);
    api.shelve.mockResolvedValue({ shelf: { ...wipShelf, name: "Before updating" } });
    api.update.mockResolvedValue({ branch: "main" });
    view();
    await screen.findByRole("button", { name: /Shelve…/ });
    await userEvent.click(screen.getByRole("button", { name: "Update" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Your changes would be replaced" });
    expect(api.syncPlan).toHaveBeenCalledWith("/work/game", {});
    expect(within(dialog).getByText("art/hero.png")).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Shelve and continue" }));
    expect(api.shelve).toHaveBeenCalledWith("/work/game", { name: "Before updating", paths: ["art/hero.png"] });
    await waitFor(() => expect(api.update).toHaveBeenCalledWith("/work/game", ""));
  });

  it("can switch anyway or cancel", async () => {
    api.syncPlan.mockResolvedValue(["src/player.go"]);
    api.switchBranch.mockResolvedValue({ branch: "feature" });
    const { rerender } = renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "", action: "switch", target: "feature", seq: 1 }} />);
    let dialog = await screen.findByRole("alertdialog", { name: "Your changes would be replaced" });
    expect(api.syncPlan).toHaveBeenCalledWith("/work/game", { branch: "feature" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(api.switchBranch).not.toHaveBeenCalled();

    rerender(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={{ tab: "", action: "checkout-tag", target: "v1", seq: 2 }} />);
    dialog = await screen.findByRole("alertdialog", { name: "Your changes would be replaced" });
    expect(api.syncPlan).toHaveBeenCalledWith("/work/game", { tag: "v1" });
    api.checkoutTag.mockResolvedValue({});
    await userEvent.click(within(dialog).getByRole("button", { name: "Continue anyway" }));
    await waitFor(() => expect(api.checkoutTag).toHaveBeenCalledWith("/work/game", "v1"));
    expect(api.shelve).not.toHaveBeenCalled();
  });

  it("goes ahead when there is nothing to replace", async () => {
    api.syncPlan.mockResolvedValue([]);
    api.update.mockResolvedValue({ branch: "main" });
    view();
    await screen.findByRole("button", { name: /Shelve…/ });
    await userEvent.click(screen.getByRole("button", { name: "Update" }));
    await waitFor(() => expect(api.update).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  });

  it("asks before updating when the check fails", async () => {
    api.syncPlan.mockRejectedValue(new Error("offline"));
    api.update.mockResolvedValue({ branch: "main" });
    view();
    await screen.findByRole("button", { name: /Shelve…/ });
    await userEvent.click(screen.getByRole("button", { name: "Update" }));
    let dialog = await screen.findByRole("alertdialog", { name: "Could not check your local changes" });
    expect(within(dialog).getByText("offline")).toBeInTheDocument();
    expect(within(dialog).getByText(/Updating may replace local changes/)).toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: "Shelve and continue" })).not.toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toHaveFocus();
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(api.update).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Update" }));
    dialog = await screen.findByRole("alertdialog", { name: "Could not check your local changes" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Continue anyway" }));
    await waitFor(() => expect(api.update).toHaveBeenCalledTimes(1));
    expect(api.shelve).not.toHaveBeenCalled();
  });

  it("describes shelve outcomes", () => {
    expect(describeShelve({ shelf: { ...wipShelf, entries: [] } })).toEqual(['Shelved 0 files as "Hero WIP"', "success", false]);
    expect(describeShelve({ shelfApply: { shelfId: "s1", name: "x", conflicts: [], dropped: false, aborted: false } })).toEqual(['Applied "x"', "success", false]);
    expect(describeShelve({})).toEqual(['Applied "the shelf"', "success", false]);
    expect(describeExternals({})).toEqual(["No externals to sync", "success"]);
    expect(describeExternals({ externals: { results: [{ path: "a", action: "cloned" }, { path: "b", action: "up to date" }], warnings: [], failed: 0 } })).toEqual(["2 externals synced", "success"]);
    expect(describeExternals({ externals: { results: [], warnings: [], failed: 1, error: "1 external not synced: a: x" } })).toEqual(["1 external not synced: a: x", "error"]);
    expect(describeExternals({ externals: { results: [], warnings: [], failed: 0, error: "cannot read .nipaexternals" } })).toEqual(["cannot read .nipaexternals", "error"]);
    expect(externalsSummary({ results: [{ path: "a", error: "x" }, { path: "b" }, { path: "c", error: "y" }] })).toBe("a: x; c: y");
    expect(externalsSummary({})).toBe("");
  });
});

describe("Maintenance", () => {
  const window = (over: Record<string, unknown> = {}) => ({ scope: "project", mode: "read_only", active: true, message: "Moving storage", startsAt: "2026-11-16T09:00:00Z", endsAt: "2026-11-16T11:00:00Z", org: "acme", project: "acme/game", ...over });
  const withWindows = (maintenance: ReturnType<typeof window>[]) => ({ root: "/work/game", name: "game", incoming: 0, reviewRequests: 0, error: "", events: [], maintenance });
  const render = (activity?: ReturnType<typeof withWindows>, intent?: Intent) => renderWithProviders(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} activity={activity} intent={intent} />);
  const note = "Not available: Project acme/game is read-only for maintenance";

  beforeEach(() => {
    api.history.mockResolvedValue({ commits: [{ id: "c2", hash: "h2", parents: ["c1"], author: "Ana", email: "", message: "Paint hero", date: "2026-11-04T09:00:00Z" }], next: "" });
    api.commitFiles.mockResolvedValue([]);
    api.tags.mockResolvedValue([{ name: "v1", commitId: "c1", message: "", createdAt: "", createdBy: "" }]);
    api.branches.mockResolvedValue([
      { name: "main", commitId: "c2", default: true, protected: false },
      { name: "feature", commitId: "c3", default: false, protected: false },
    ]);
  });

  it("shows a read-only window and disables writes while reads go on", async () => {
    render(withWindows([window()]));
    const banner = await screen.findByRole("alert");
    expect(banner).toHaveTextContent("Project acme/game is read-only for maintenance");
    expect(banner).toHaveTextContent("Moving storage");
    expect(banner).toHaveTextContent("Estimated end");
    expect(within(banner).queryByRole("button", { name: "Dismiss" })).toBeNull();

    await fileList();
    const push = screen.getByRole("button", { name: /^Push/ });
    expect(push).toBeDisabled();
    expect(push).toHaveAttribute("title", note);
    expect(screen.getByRole("button", { name: /Update/ })).toBeEnabled();

    await userEvent.click(screen.getByRole("tab", { name: /Branches/ }));
    expect(await screen.findByRole("button", { name: /New branch/ })).toBeDisabled();
    expect(screen.getByRole("button", { name: /New tag/ })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Switch" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Merge into main" })).toBeDisabled();

    await userEvent.click(screen.getByRole("tab", { name: /History/ }));
    expect(await screen.findByRole("button", { name: /Revert/ })).toBeDisabled();

    await userEvent.click(screen.getByRole("tab", { name: /Locks/ }));
    expect(await screen.findByRole("button", { name: "Lock & edit a file…" })).toBeDisabled();
  });

  it("closes syncing in a full window", async () => {
    const { rerender } = render(withWindows([window({ scope: "org", mode: "full", project: "", message: "" })]));
    const update = await screen.findByRole("button", { name: /Update/ });
    expect(update).toBeDisabled();
    expect(update).toHaveAttribute("title", "Not available: Organization acme is closed for maintenance");
    await userEvent.click(screen.getByRole("tab", { name: /Branches/ }));
    expect(await screen.findByRole("button", { name: "Switch" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Check out" })).toBeDisabled();

    rerender(<RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} activity={withWindows([window({ scope: "org", mode: "full", project: "" })])} intent={{ tab: "branches", action: "switch", target: "feature", seq: 7 }} />);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Not available: Organization acme is closed for maintenance"));
    expect(api.switchBranch).not.toHaveBeenCalled();
  });

  it("announces a scheduled window that can be dismissed", async () => {
    render(withWindows([window({ active: false, scope: "server", mode: "frozen", message: "" })]));
    expect(await screen.findByText(/The server will be frozen for maintenance from/)).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    await fileList();
    expect(screen.getByRole("button", { name: /Update/ })).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByText(/will be frozen for maintenance/)).toBeNull();
  });

  it("renders an operation refused for maintenance and shows the window", async () => {
    const err = Object.assign(new Error("project acme/game is in maintenance (closed)"), { cause: { message: "x", maintenance: window({ mode: "full", message: "Disk swap" }) } });
    api.update.mockRejectedValue(err);
    render();
    await userEvent.click(await screen.findByRole("button", { name: /Update/ }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith(expect.stringContaining("Project acme/game is closed for maintenance · Disk swap · Estimated end")));
    expect(await screen.findByRole("alert")).toHaveTextContent("Project acme/game is closed for maintenance");
    expect(screen.getByRole("button", { name: /Update/ })).toBeDisabled();
  });

  it("refuses a lock intent while writes are paused", async () => {
    render(withWindows([window()]), { tab: "changes", action: "lock", path: "art/hero.png", seq: 3 });
    await waitFor(() => expect(notify).toHaveBeenCalledWith(note));
    expect(api.lock).not.toHaveBeenCalled();
  });
});

describe("Branch from issue", () => {
  const issueIntent = (target: string, seq: number): Intent => ({ tab: "branches", action: "issue-branch", target, seq });
  const render = (intent: Intent) => <RepoView repo={repo} removing={false} onRemove={() => {}} notify={notify} intent={intent} />;

  beforeEach(() => {
    api.branches.mockResolvedValue([{ name: "main", commitId: "c1", default: true, protected: false }]);
    api.tags.mockResolvedValue([]);
    api.switchBranch.mockResolvedValue({ branch: "GAME-7-hero-rig" });
  });

  it("creates the branch the issue names and switches to it", async () => {
    api.issueBranch.mockResolvedValue({ key: "GAME-7", name: "GAME-7-hero-rig", issue: { key: "GAME-7", state: "ok" } });
    api.createBranch.mockResolvedValue({ name: "GAME-7-hero-rig", commitId: "c1", default: false, protected: false });
    renderWithProviders(render(issueIntent("GAME-7", 1)));
    await waitFor(() => expect(api.switchBranch).toHaveBeenCalledWith("/work/game", "GAME-7-hero-rig"));
    expect(api.issueBranch).toHaveBeenCalledWith("/work/game", "GAME-7");
    expect(api.createBranch).toHaveBeenCalledWith("/work/game", "GAME-7-hero-rig", { branch: "main" });
    expect(notify).toHaveBeenCalledWith("Created branch GAME-7-hero-rig for GAME-7", "success");
  });

  it("says when the issue was not checked and when the branch could not be created", async () => {
    api.issueBranch.mockResolvedValue({ key: "GAME-9", name: "GAME-9", issue: null });
    api.createBranch.mockResolvedValue({ name: "GAME-9", commitId: "c1", default: false, protected: false });
    const { rerender } = renderWithProviders(render(issueIntent("GAME-9", 1)));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Created branch GAME-9; GAME-9 was not checked with the issue tracker", "success"));

    api.issueBranch.mockRejectedValue(new Error("issue GAME-10 was not found in the issue tracker"));
    rerender(render(issueIntent("GAME-10", 2)));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not create the branch: issue GAME-10 was not found in the issue tracker"));
  });
});
