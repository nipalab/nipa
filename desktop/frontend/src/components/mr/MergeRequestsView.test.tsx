import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Activity, Commit, FileDiff, MergeRequest, MergeRequestDetail, Thread } from "@/api/desktop";
import { renderWithProviders } from "@/test/render";
import { MaintenanceProvider, maintenanceState } from "@/hooks/useMaintenance";

const api = vi.hoisted(() => ({
  mergeRequests: vi.fn(),
  mergeRequest: vi.fn(),
  mergeRequestActivity: vi.fn(),
  mergeRequestCommits: vi.fn(),
  revisionFiles: vi.fn(),
  commitFiles: vi.fn(),
  lockStatus: vi.fn(),
  branches: vi.fn(),
  createMergeRequest: vi.fn(),
  editMergeRequest: vi.fn(),
  setDraft: vi.fn(),
  mergeMergeRequest: vi.fn(),
  closeMergeRequest: vi.fn(),
  reopenMergeRequest: vi.fn(),
  submitReview: vi.fn(),
  comment: vi.fn(),
  reply: vi.fn(),
  resolveThread: vi.fn(),
  imageDiff: vi.fn(),
  llmSettings: vi.fn(),
  generateMergeRequest: vi.fn(),
  members: vi.fn(),
  assignMergeRequest: vi.fn(),
  requestReview: vi.fn(),
  resolveIssues: vi.fn(),
}));
vi.mock("@/api/desktop", () => ({ desktop: api }));

import { MergeRequestDetail as MergeRequestPane } from "./MergeRequestDetail";
import { MergeRequestsView } from "./MergeRequestsView";

const mr = (over: Partial<MergeRequest> = {}): MergeRequest => ({
  number: 12,
  title: "Hero pass",
  description: "New hero texture and a speed tweak",
  status: "open",
  draft: false,
  source: "art",
  target: "main",
  authorId: "u1",
  createdAt: "2026-11-05T09:00:00Z",
  updatedAt: "2026-11-05T10:00:00Z",
  mergeCommitId: "",
  mergeBaseId: "",
  mergedSourceId: "",
  approvals: 1,
  changesRequested: 0,
  assignees: [],
  ...over,
});

const detail = (over: Partial<MergeRequest> = {}, m: Partial<MergeRequestDetail["mergeability"]> = {}): MergeRequestDetail => ({
  request: mr(over),
  mergeability: { status: "mergeable", blockedBy: "", sourceCommitId: "s2", targetCommitId: "t1", mergeBaseId: "b1", ...m },
  outstanding: [],
});

const thread = (over: Partial<Thread>): Thread => ({
  id: "t1",
  path: "",
  oldLine: 0,
  newLine: 0,
  outdated: false,
  resolved: false,
  resolvedBy: "",
  createdAt: "2026-11-05T09:30:00Z",
  comments: [{ id: "c1", author: { id: "u2", name: "Bo" }, body: "Looks heavy", createdAt: "2026-11-05T09:30:00Z", edited: false }],
  ...over,
});

const activity = (over: Partial<Activity> = {}): Activity => ({
  timeline: [{ id: "e1", kind: "opened", actor: { id: "u1", name: "Ana" }, subject: { id: "", name: "" }, body: "", commitId: "", createdAt: "2026-11-05T09:00:00Z" }],
  reviews: [{ id: "r1", reviewer: { id: "u2", name: "Bo" }, state: "approved", body: "Ship it", stale: false, dismissed: false, createdAt: "2026-11-05T11:00:00Z" }],
  threads: [thread({})],
  checks: [{ name: "build", state: "success", url: "https://ci.test/1", reporter: "CI", updatedAt: "" }],
  ...over,
});

const textFile: FileDiff = {
  path: "src/player.go",
  status: "modified",
  kind: "text",
  old: { path: "src/player.go", mode: 420, size: 10, binary: false, hash: "a" },
  new: { path: "src/player.go", mode: 420, size: 12, binary: false, hash: "b" },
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
        { kind: "added", old: 0, new: 2, text: "var speed = 2" },
      ],
    },
  ],
  oldRevision: "b1",
  newRevision: "s2",
};
const imageFile: FileDiff = { ...textFile, path: "art/hero.png", kind: "image", old: { ...textFile.old!, binary: true }, new: { ...textFile.new!, binary: true }, hunks: null };

const notify = vi.fn();

beforeEach(() => {
  vi.resetAllMocks();
  localStorage.clear();
  api.mergeRequests.mockImplementation(async (_r: string, f: { status: string; after?: number }) =>
    f.after ? { items: [mr({ number: 3, title: "Old fix" })], next: 0 } : { items: [mr(), mr({ number: 11, title: "Audio mix", draft: true, approvals: 0, changesRequested: 1 })], next: 10 },
  );
  api.mergeRequest.mockImplementation(async (_r: string, n: number) => detail(n === 11 ? { number: 11, title: "Audio mix", draft: true } : {}));
  api.mergeRequestActivity.mockResolvedValue(activity());
  api.mergeRequestCommits.mockResolvedValue([{ id: "s2", hash: "h", parents: ["b1"], author: "Ana", email: "", message: "Speed tweak\n\nbody", date: "2026-11-05T09:00:00Z" }]);
  api.revisionFiles.mockResolvedValue([textFile, imageFile]);
  api.lockStatus.mockResolvedValue({ userId: "me", branch: "main", defaultBranch: true, lockScope: "branch", canReleaseAny: false, locks: [], files: [] });
  api.branches.mockResolvedValue([
    { name: "main", commitId: "t1", default: true, protected: true },
    { name: "art", commitId: "s2", default: false, protected: false },
  ]);
  api.imageDiff.mockResolvedValue({ old: null, new: null, stats: null, unsupported: "no preview" });
  api.members.mockResolvedValue([
    { id: "u1", name: "Ana Torres" },
    { id: "u2", name: "Bo Lind" },
    { id: "u3", name: "Cy Moreau" },
  ]);
  api.llmSettings.mockResolvedValue({ endpoint: "", model: "", keySaved: false, configured: false });
});

const view = () => renderWithProviders(<MergeRequestsView root="/work/game" branch="art" notify={notify} />);
const list = () => screen.findByRole("list", { name: "Merge requests" });
const pickStrategy = async (box: HTMLElement, name: RegExp) => {
  await userEvent.click(within(box).getByRole("combobox", { name: "Merge strategy" }));
  await userEvent.click(within(box).getByRole("option", { name }));
};

describe("MergeRequestsView list", () => {
  it("shows the issues linked to requests", async () => {
    const issues = [{ key: "GAME-7", url: "https://jira.test/browse/GAME-7" }];
    api.mergeRequests.mockResolvedValue({ items: [mr({ issues })], next: 0 });
    api.mergeRequest.mockResolvedValue(detail({ issues }));
    api.resolveIssues.mockResolvedValue([]);
    view();
    const rows = await list();
    expect(within(rows).getByText("GAME-7")).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "GAME-7" })).toHaveAttribute("href", "https://jira.test/browse/GAME-7");
    expect(api.resolveIssues).toHaveBeenCalledWith("/work/game", ["GAME-7"]);
  });

  it("lists requests, filters by status and search, and pages", async () => {
    view();
    const rows = await list();
    expect(within(rows).getByText("Hero pass")).toBeInTheDocument();
    expect(within(rows).getByText("Draft")).toBeInTheDocument();
    expect(within(rows).getByLabelText("Changes requested")).toBeInTheDocument();
    expect(api.mergeRequests).toHaveBeenCalledWith("/work/game", { status: "open", search: "", after: 0 });

    await userEvent.click(within(rows).getByRole("button", { name: "Load more" }));
    expect(await within(rows).findByText("Old fix")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Merged" }));
    expect(api.mergeRequests).toHaveBeenCalledWith("/work/game", { status: "merged", search: "", after: 0 });
    await userEvent.type(screen.getByRole("textbox", { name: "Search merge requests" }), "hero{Enter}");
    expect(api.mergeRequests).toHaveBeenCalledWith("/work/game", { status: "merged", search: "hero", after: 0 });
    await userEvent.click(screen.getByRole("button", { name: "Refresh merge requests" }));
  });

  it("remembers the status filter", async () => {
    const first = view();
    await list();
    await userEvent.click(screen.getByRole("button", { name: "Merged" }));
    first.unmount();
    view();
    await list();
    expect(api.mergeRequests).toHaveBeenLastCalledWith("/work/game", { status: "merged", search: "", after: 0 });
  });

  it("explains empty lists and failures", async () => {
    api.mergeRequests.mockResolvedValueOnce({ items: [], next: 0 }).mockRejectedValueOnce(new Error("offline"));
    view();
    expect(await screen.findByText("No merge requests here yet")).toBeInTheDocument();
    expect(screen.getByText("Select a merge request")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Closed" }));
    expect(await screen.findByText("offline")).toBeInTheDocument();
  });

  it("opens a new merge request from the clone's branch", async () => {
    api.createMergeRequest.mockRejectedValueOnce(new Error("already open")).mockResolvedValueOnce(mr({ number: 13, title: "Sky", draft: true }));
    view();
    await list();
    await userEvent.click(screen.getByRole("button", { name: "New" }));
    const dialog = screen.getByRole("dialog");
    await waitFor(() => expect(within(dialog).getByRole("combobox", { name: "Target branch" })).toHaveValue("main"));
    expect(within(dialog).getByRole("combobox", { name: "Source branch" })).toHaveValue("art");
    const submit = within(dialog).getByRole("button", { name: "Open merge request" });
    expect(submit).toBeDisabled();
    await userEvent.type(within(dialog).getByRole("textbox", { name: "Title" }), "Sky");
    await userEvent.type(within(dialog).getByRole("textbox", { name: "Description" }), "New sky");
    await userEvent.click(within(dialog).getByRole("checkbox"));
    await userEvent.click(submit);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not open the merge request: already open"));
    expect(api.createMergeRequest).toHaveBeenLastCalledWith("/work/game", { source: "art", target: "main", title: "Sky", description: "New sky", draft: true, reviewers: [], assignees: [] });
    await userEvent.click(within(dialog).getByRole("combobox", { name: "Reviewers" }));
    await userEvent.click(await screen.findByRole("option", { name: /Bo Lind/ }));
    await userEvent.click(screen.getByRole("option", { name: /Cy Moreau/ }));
    await userEvent.click(within(dialog).getByRole("combobox", { name: "Assignees" }));
    await userEvent.click(await screen.findByRole("option", { name: /Ana Torres/ }));
    await userEvent.click(submit);
    expect(api.createMergeRequest).toHaveBeenLastCalledWith("/work/game", { source: "art", target: "main", title: "Sky", description: "New sky", draft: true, reviewers: ["u2", "u3"], assignees: ["u1"] });
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Opened !13", "success"));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Drafts" })).toHaveAttribute("aria-pressed", "true");
  });

  it("drafts the title and description and marks only kept drafts", async () => {
    api.llmSettings.mockResolvedValue({ endpoint: "http://x/v1", model: "qwen", keySaved: false, configured: true });
    api.generateMergeRequest
      .mockRejectedValueOnce(new Error("source and target branches must differ"))
      .mockResolvedValue({ title: "Sky pass", text: "## Summary\n\nNew sky", model: "qwen", source: "art", target: "main" });
    api.createMergeRequest.mockResolvedValue(mr({ number: 14 }));
    view();
    await list();
    await userEvent.click(screen.getByRole("button", { name: "New" }));
    const dialog = screen.getByRole("dialog");
    const generate = await within(dialog).findByRole("button", { name: /Generate title and description/ });
    await waitFor(() => expect(generate).toBeEnabled());
    await userEvent.click(generate);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Could not generate a description: source and target branches must differ");

    await userEvent.click(generate);
    const title = within(dialog).getByRole("textbox", { name: "Title" });
    const description = within(dialog).getByRole("textbox", { name: "Description" });
    await waitFor(() => expect(title).toHaveValue("Sky pass"));
    expect(description).toHaveValue("## Summary\n\nNew sky");
    expect(api.generateMergeRequest).toHaveBeenLastCalledWith("/work/game", "art", "main");
    expect(api.createMergeRequest).not.toHaveBeenCalled();
    await userEvent.type(description, ".");
    await userEvent.click(within(dialog).getByRole("button", { name: "Open merge request" }));
    await waitFor(() => expect(api.createMergeRequest).toHaveBeenCalled());
    expect(api.createMergeRequest.mock.calls[0][1]).toMatchObject({ title: "Sky pass", description: "## Summary\n\nNew sky.\n\nNipa-Generated: qwen" });
  });

  it("hides Generate while AI is not configured", async () => {
    view();
    await list();
    await userEvent.click(screen.getByRole("button", { name: "New" }));
    const dialog = screen.getByRole("dialog");
    await waitFor(() => expect(within(dialog).getByRole("combobox", { name: "Target branch" })).toHaveValue("main"));
    expect(within(dialog).queryByRole("button", { name: /Generate/ })).not.toBeInTheDocument();
  });

  it("closes the new request dialog and picks other branches", async () => {
    api.branches.mockResolvedValue([{ name: "main", commitId: "t1", default: true, protected: false }]);
    renderWithProviders(<MergeRequestsView root="/work/game" branch="main" notify={notify} />);
    await list();
    await userEvent.click(screen.getByRole("button", { name: "New" }));
    const dialog = screen.getByRole("dialog");
    await waitFor(() => expect(within(dialog).getByRole("combobox", { name: "Source branch" })).toHaveValue("main"));
    expect(within(dialog).getByRole("combobox", { name: "Target branch" })).toHaveValue("");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "New" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
  });
});

describe("MergeRequestsView in maintenance", () => {
  it("keeps reading but disables every write", async () => {
    const state = maintenanceState([{ scope: "project", mode: "read_only", active: true, message: "", startsAt: "", endsAt: "", org: "studio", project: "studio/game" }]);
    renderWithProviders(
      <MaintenanceProvider value={state}>
        <MergeRequestsView root="/work/game" branch="art" notify={notify} create={1} />
      </MaintenanceProvider>,
    );
    await list();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    const create = screen.getByRole("button", { name: "New" });
    expect(create).toBeDisabled();
    expect(create).toHaveAttribute("title", state.writes);
    expect(await screen.findByRole("heading", { name: /Hero pass/ })).toBeInTheDocument();
    const merge = within(await screen.findByRole("region", { name: "Merge" }));
    expect(merge.getByText(state.writes!)).toBeInTheDocument();
    expect(merge.getByRole("button", { name: "Merge" })).toBeDisabled();
    expect(merge.getByRole("button", { name: "Close" })).toBeDisabled();
  });
});

describe("MergeRequestDetail", () => {
  it("shows the conversation with reviews, threads and checks", async () => {
    view();
    expect(await screen.findByRole("heading", { name: /Hero pass/ })).toBeInTheDocument();
    const feed = await screen.findByRole("list", { name: "Activity" });
    expect(within(feed).getByText("opened this request")).toBeInTheDocument();
    expect(within(feed).getByText("approved these changes")).toBeInTheDocument();
    expect(within(feed).getByText("Looks heavy")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Status checks" })).toHaveTextContent("build");
    expect(screen.getByRole("link", { name: /Details/ })).toHaveAttribute("href", "https://ci.test/1");
    expect(screen.getByRole("region", { name: "Merge" })).toHaveTextContent("Ready to merge");
  });

  it("shows line comments in the conversation with their code", async () => {
    api.mergeRequestActivity.mockResolvedValue(
      activity({
        threads: [
          thread({ id: "t2", path: "src/player.go", newLine: 2, comments: [{ id: "c2", author: { id: "u2", name: "Bo" }, body: "Why 2?", createdAt: "2026-11-05T09:40:00Z", edited: false }] }),
          thread({ id: "t3", path: "art/hero.png", newLine: 1, outdated: true, comments: [{ id: "c3", author: { id: "u2", name: "Bo" }, body: "Too bright", createdAt: "2026-11-05T09:50:00Z", edited: false }] }),
        ],
      }),
    );
    view();
    const feed = await screen.findByRole("list", { name: "Activity" });
    const inline = within(feed).getByRole("group", { name: "Thread t2" });
    expect(inline).toHaveTextContent("src/player.go:2");
    expect(inline).toHaveTextContent("Why 2?");
    const code = await within(inline).findByLabelText("Commented code");
    expect(code).toHaveTextContent("package main");
    expect(code).toHaveTextContent("var speed = 2");
    expect(api.revisionFiles).toHaveBeenCalledWith("/work/game", "b1", "s2");

    const outdated = within(feed).getByRole("group", { name: "Thread t3" });
    expect(outdated).toHaveTextContent("outdated");
    expect(within(outdated).queryByLabelText("Commented code")).not.toBeInTheDocument();

    await userEvent.click(within(outdated).getByRole("button", { name: "View file" }));
    expect(await screen.findByRole("button", { name: /hero\.png/, current: true })).toBeInTheDocument();
  });

  it("blocks approving your own request", async () => {
    api.lockStatus.mockResolvedValue({ userId: "u1", branch: "main", defaultBranch: true, lockScope: "branch", canReleaseAny: false, locks: [], files: [] });
    view();
    const review = await screen.findByRole("region", { name: "Review" });
    await userEvent.type(within(review).getByRole("textbox", { name: "Review comment" }), "ok");
    await waitFor(() => expect(within(review).getByRole("button", { name: "Approve" })).toBeDisabled());
    expect(within(review).getByRole("button", { name: "Request changes" })).toBeDisabled();
    expect(within(review).getByRole("button", { name: "Comment" })).toBeEnabled();
  });

  it("submits reviews, comments, replies and resolves threads", async () => {
    api.submitReview.mockResolvedValue(undefined);
    api.comment.mockResolvedValue(thread({ id: "t2" }));
    api.reply.mockRejectedValueOnce(new Error("locked")).mockResolvedValue({ id: "c2" });
    api.resolveThread.mockResolvedValue(undefined);
    view();
    const review = await screen.findByRole("region", { name: "Review" });
    expect(within(review).getByRole("button", { name: "Approve" })).toBeDisabled();
    await userEvent.type(within(review).getByRole("textbox", { name: "Review comment" }), "Looks good");
    await userEvent.click(within(review).getByRole("button", { name: "Approve" }));
    expect(api.submitReview).toHaveBeenCalledWith("/work/game", 12, "approved", "Looks good");
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Approved", "success"));
    await userEvent.type(within(review).getByRole("textbox", { name: "Review comment" }), "Too dark");
    await userEvent.click(within(review).getByRole("button", { name: "Request changes" }));
    expect(api.submitReview).toHaveBeenLastCalledWith("/work/game", 12, "changes_requested", "Too dark");
    await waitFor(() => expect(within(review).getByRole("textbox", { name: "Review comment" })).toHaveValue(""));
    await userEvent.type(within(review).getByRole("textbox", { name: "Review comment" }), "Noted");
    await userEvent.click(within(review).getByRole("button", { name: "Comment" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Review sent", "success"));

    await userEvent.type(screen.getByRole("textbox", { name: "Comment" }), "Can we keep the old one?");
    await userEvent.click(screen.getAllByRole("button", { name: "Comment" }).at(-1)!);
    expect(api.comment).toHaveBeenCalledWith("/work/game", 12, { body: "Can we keep the old one?" });

    const card = screen.getByRole("group", { name: "Thread t1" });
    await userEvent.type(within(card).getByRole("textbox", { name: "Reply" }), "Agreed");
    await userEvent.click(within(card).getByRole("button", { name: "Reply" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not reply: locked"));
    expect(within(card).getByRole("textbox", { name: "Reply" })).toHaveValue("Agreed");
    await userEvent.click(within(card).getByRole("button", { name: "Reply" }));
    await waitFor(() => expect(within(card).getByRole("textbox", { name: "Reply" })).toHaveValue(""));
    await userEvent.click(within(card).getByRole("button", { name: "Resolve" }));
    expect(api.resolveThread).toHaveBeenCalledWith("/work/game", 12, "t1", true);
  });

  it("collapses resolved threads and reopens them", async () => {
    api.mergeRequestActivity.mockResolvedValue(activity({ threads: [thread({ resolved: true, resolvedBy: "Ana" })], reviews: [], checks: [] }));
    api.resolveThread.mockResolvedValue(undefined);
    view();
    await userEvent.click(await screen.findByRole("button", { name: /Resolved by Ana · 1 comment/ }));
    await userEvent.click(screen.getByRole("button", { name: "Reopen thread" }));
    expect(api.resolveThread).toHaveBeenCalledWith("/work/game", 12, "t1", false);
  });

  it("merges with the chosen strategy and remembers it", async () => {
    api.mergeMergeRequest.mockResolvedValue(detail({ status: "merged" }));
    view();
    const box = await screen.findByRole("region", { name: "Merge" });
    await pickStrategy(box, /^Squash/);
    await userEvent.click(within(box).getByRole("checkbox"));
    await userEvent.click(within(box).getByRole("button", { name: "Merge" }));
    expect(api.mergeMergeRequest).toHaveBeenCalledWith("/work/game", 12, "squash", true);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Merged !12", "success"));
    expect(localStorage.getItem("nipa.mergeStrategy")).toBe("squash");
  });

  it("switches the clone to the target when its branch was deleted by the merge", async () => {
    api.mergeMergeRequest.mockResolvedValue(detail({ status: "merged" }));
    const onSwitch = vi.fn();
    renderWithProviders(<MergeRequestsView root="/work/game" branch="art" notify={notify} onSwitch={onSwitch} />);
    const box = await screen.findByRole("region", { name: "Merge" });
    await userEvent.click(within(box).getByRole("checkbox"));
    await userEvent.click(within(box).getByRole("button", { name: "Merge" }));
    await waitFor(() => expect(onSwitch).toHaveBeenCalledWith("main"));
  });

  it("stays on the branch when the source is kept or is another branch", async () => {
    api.mergeMergeRequest.mockResolvedValue(detail({ status: "merged" }));
    const onSwitch = vi.fn();
    const { unmount } = renderWithProviders(<MergeRequestsView root="/work/game" branch="art" notify={notify} onSwitch={onSwitch} />);
    let box = await screen.findByRole("region", { name: "Merge" });
    await userEvent.click(within(box).getByRole("button", { name: "Merge" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Merged !12", "success"));
    unmount();

    renderWithProviders(<MergeRequestsView root="/work/game" branch="main" notify={notify} onSwitch={onSwitch} />);
    box = await screen.findByRole("region", { name: "Merge" });
    await userEvent.click(within(box).getByRole("checkbox"));
    await userEvent.click(within(box).getByRole("button", { name: "Merge" }));
    await waitFor(() => expect(api.mergeMergeRequest).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(notify).toHaveBeenCalledTimes(2));
    expect(onSwitch).not.toHaveBeenCalled();
  });

  it("explains blocked requests and lets drafts become ready", async () => {
    api.mergeRequest.mockResolvedValue(detail({ draft: true }, { blockedBy: "draft" }));
    api.setDraft.mockResolvedValue(mr());
    view();
    const box = await screen.findByRole("region", { name: "Merge" });
    expect(box).toHaveTextContent("It is a draft");
    expect(within(box).getByRole("button", { name: "Merge" })).toBeDisabled();
    await userEvent.click(within(box).getByRole("button", { name: "Mark ready for review" }));
    expect(api.setDraft).toHaveBeenCalledWith("/work/game", 12, false);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Marked ready for review", "success"));
  });

  it("handles a target that moved on", async () => {
    api.mergeRequest.mockResolvedValue(detail({}, { status: "behind_target" }));
    api.setDraft.mockRejectedValue(new Error("not yours"));
    localStorage.setItem("nipa.mergeStrategy", "ff");
    view();
    const box = await screen.findByRole("region", { name: "Merge" });
    expect(box).toHaveTextContent("A fast-forward is not possible");
    expect(within(box).getByRole("button", { name: "Merge" })).toBeDisabled();
    await pickStrategy(box, /^Rebase/);
    expect(box).toHaveTextContent("this strategy can still merge");
    expect(within(box).getByRole("button", { name: "Merge" })).toBeEnabled();
    await userEvent.click(within(box).getByRole("button", { name: "Mark as draft" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not change the draft state: not yours"));
  });

  it("closes and reopens a request", async () => {
    api.closeMergeRequest.mockResolvedValue(undefined);
    api.reopenMergeRequest.mockResolvedValue(undefined);
    const first = view();
    const box = await screen.findByRole("region", { name: "Merge" });
    await userEvent.click(within(box).getByRole("button", { name: "Close" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await userEvent.click(within(box).getByRole("button", { name: "Close" }));
    await userEvent.click(screen.getByRole("button", { name: "Close request" }));
    expect(api.closeMergeRequest).toHaveBeenCalledWith("/work/game", 12);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Closed !12", "success"));
    first.unmount();

    api.mergeRequest.mockResolvedValue(detail({ status: "closed" }, { status: "closed" }));
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Reopen" }));
    expect(api.reopenMergeRequest).toHaveBeenCalledWith("/work/game", 12);
    expect(screen.queryByRole("region", { name: "Review" })).not.toBeInTheDocument();
  });

  it("shows a merged request", async () => {
    api.mergeRequest.mockResolvedValue(detail({ status: "merged", mergeCommitId: "m9", mergeBaseId: "b1", mergedSourceId: "s7" }, { status: "merged", sourceCommitId: "", mergeBaseId: "" }));
    view();
    expect(await screen.findByText(/Merged into/)).toBeInTheDocument();
    expect(screen.getAllByText("m9").length).toBeGreaterThan(0);
    await userEvent.click(screen.getByRole("tab", { name: /File changes/ }));
    await waitFor(() => expect(api.revisionFiles).toHaveBeenCalledWith("/work/game", "b1", "s7"));
    expect(api.revisionFiles).not.toHaveBeenCalledWith("/work/game", "b1", "m9");
    expect(api.branches).not.toHaveBeenCalled();
  });

  it("uses the live source branch head for a closed request", async () => {
    api.branches.mockResolvedValue([{ name: "art", commitId: "s3", default: false, protected: false }]);
    api.mergeRequest.mockResolvedValue(detail({ status: "closed", mergeBaseId: "b1" }, { status: "closed", sourceCommitId: "", mergeBaseId: "" }));
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /File changes/ }));
    await waitFor(() => expect(api.revisionFiles).toHaveBeenCalledWith("/work/game", "b1", "s3"));
  });

  it("edits the title and description", async () => {
    api.editMergeRequest.mockResolvedValue(mr({ title: "Hero pass v2" }));
    view();
    await userEvent.click(await screen.findByRole("button", { name: "Edit title and description" }));
    const title = screen.getByRole("textbox", { name: "Title" });
    await userEvent.clear(title);
    await userEvent.type(title, "Hero pass v2");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(api.editMergeRequest).toHaveBeenCalledWith("/work/game", 12, "Hero pass v2", "New hero texture and a speed tweak");
    await waitFor(() => expect(screen.queryByRole("textbox", { name: "Title" })).not.toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "Edit title and description" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
  });

  it("lists the commits", async () => {
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /Commits/ }));
    const commits = await screen.findByRole("list", { name: "Commits" });
    expect(within(commits).getByText("Speed tweak")).toBeInTheDocument();
  });

  it("comments on a diff line and shows threads inline", async () => {
    api.mergeRequestActivity.mockResolvedValue(
      activity({ threads: [thread({ id: "t5", path: "src/player.go", newLine: 2 }), thread({ id: "t6", path: "src/player.go", oldLine: 9, outdated: true })] }),
    );
    api.comment.mockRejectedValueOnce(new Error("line not in diff")).mockResolvedValue(thread({ id: "t7" }));
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /File changes/ }));
    const files = await screen.findByRole("list", { name: "Changed files" });
    expect(api.revisionFiles).toHaveBeenCalledWith("/work/game", "b1", "s2");
    expect(within(files).getByLabelText("2 threads")).toBeInTheDocument();
    const table = await screen.findByRole("table", { name: "Diff of src/player.go" });
    expect(within(table).getByRole("group", { name: "Thread t5" })).toBeInTheDocument();
    expect(screen.getByText("1 outdated thread on lines that changed since")).toBeInTheDocument();

    expect(within(table).getByRole("button", { name: "Comment on removed line 2" })).toBeInTheDocument();
    await userEvent.click(within(table).getByRole("button", { name: "Comment on line 2" }));
    const box = await within(table).findByRole("textbox", { name: "Comment on line 2" });
    await userEvent.type(box, "Why 2?");
    await userEvent.click(within(table).getByRole("button", { name: "Comment" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not comment: line not in diff"));
    expect(within(table).getByRole("textbox", { name: "Comment on line 2" })).toHaveValue("Why 2?");
    await userEvent.click(within(table).getByRole("button", { name: "Comment" }));
    await waitFor(() => expect(within(table).queryByRole("textbox", { name: "Comment on line 2" })).not.toBeInTheDocument());
    const anchors = api.comment.mock.calls.map((c) => c[2]);
    expect(anchors.at(-1)).toEqual({ path: "src/player.go", oldLine: 0, newLine: 2, body: "Why 2?" });

    await userEvent.click(within(files).getByTitle("art/hero.png"));
    expect(await screen.findByText("Binary files take comments in the conversation, not on lines.")).toBeInTheDocument();
  });

  it("lists the changed files as a folder tree or a flat list", async () => {
    api.revisionFiles.mockResolvedValue([textFile, imageFile, { ...textFile, path: "src/ai/enemy.go", status: "deleted" }]);
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /File changes/ }));
    const files = await screen.findByRole("list", { name: "Changed files" });
    expect(screen.getByText("3 files")).toBeInTheDocument();
    const src = within(files).getByRole("button", { name: "Collapse src" });
    expect(src).toHaveAttribute("aria-expanded", "true");
    expect(within(src).getByText("2")).toBeInTheDocument();
    expect(within(files).getByTitle("src/player.go")).toHaveTextContent(/^player\.go/);
    expect(within(files).getByRole("button", { name: "Collapse src/ai" })).toBeInTheDocument();

    await userEvent.click(src);
    expect(within(files).queryByTitle("src/player.go")).not.toBeInTheDocument();
    expect(within(files).getByTitle("art/hero.png")).toBeInTheDocument();
    await userEvent.click(within(files).getByRole("button", { name: "Expand src" }));
    await userEvent.click(within(files).getByTitle("src/ai/enemy.go"));
    expect(await screen.findByRole("table", { name: "Diff of src/ai/enemy.go" })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "View as list" }));
    expect(within(files).queryByRole("button", { name: /Collapse/ })).not.toBeInTheDocument();
    expect(within(files).getByTitle("src/player.go")).toHaveTextContent(/^src\/player\.go/);
    expect(localStorage.getItem("nipa.revisionFilesView")).toBe("list");
    await userEvent.click(screen.getByRole("button", { name: "View as tree" }));
    expect(within(files).getByRole("button", { name: "Collapse src" })).toBeInTheDocument();
  });

  it("comments in the split layout and cancels a draft comment", async () => {
    localStorage.setItem("nipa.diffLayout", "split");
    api.mergeRequestActivity.mockResolvedValue(activity({ threads: [thread({ id: "t8", path: "src/player.go", oldLine: 2 })] }));
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /File changes/ }));
    const table = await screen.findByRole("table", { name: "Diff of src/player.go" });
    expect(within(table).getByRole("group", { name: "Thread t8" })).toBeInTheDocument();
    await userEvent.click(within(table).getAllByRole("button", { name: "Comment on line 1" })[0]);
    const box = within(table).getByRole("textbox", { name: "Comment on line 1" });
    await userEvent.type(box, "x{Escape}");
    expect(within(table).queryByRole("textbox", { name: "Comment on line 1" })).not.toBeInTheDocument();
  });

  it("explains missing branches, empty and failed file lists", async () => {
    api.mergeRequest.mockResolvedValueOnce(detail({}, { status: "invalid", sourceCommitId: "", mergeBaseId: "" }));
    const first = view();
    await userEvent.click(await screen.findByRole("tab", { name: /File changes/ }));
    expect(screen.getByText(/branches of this request are gone/)).toBeInTheDocument();
    first.unmount();

    api.revisionFiles.mockResolvedValueOnce([]).mockRejectedValueOnce(new Error("revision missing"));
    const second = view();
    await userEvent.click(await screen.findByRole("tab", { name: /File changes/ }));
    expect(await screen.findByText("No file changes.")).toBeInTheDocument();
    second.unmount();
    view();
    await userEvent.click(await screen.findByRole("tab", { name: /File changes/ }));
    expect(await screen.findByText("revision missing")).toBeInTheDocument();
  });

  it("reports a request or its activity that cannot be loaded", async () => {
    api.mergeRequest.mockRejectedValue(new Error("not found"));
    const first = view();
    expect(await screen.findByText("not found")).toBeInTheDocument();
    first.unmount();
    api.mergeRequest.mockResolvedValue(detail());
    api.mergeRequestActivity.mockRejectedValue(new Error("activity offline"));
    api.mergeRequestCommits.mockRejectedValue(new Error("commits offline"));
    view();
    expect(await screen.findByText("activity offline")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("tab", { name: /Commits/ }));
    expect(await screen.findByText("commits offline")).toBeInTheDocument();
  });

  it("refreshes the request, its activity and the list from the detail header", async () => {
    view();
    await screen.findByRole("heading", { name: /Hero pass/ });
    const requests = api.mergeRequest.mock.calls.length;
    const activities = api.mergeRequestActivity.mock.calls.length;
    const lists = api.mergeRequests.mock.calls.length;
    await userEvent.click(screen.getByRole("button", { name: "Refresh merge request" }));
    await waitFor(() => expect(api.mergeRequest).toHaveBeenCalledTimes(requests + 1));
    expect(api.mergeRequestActivity).toHaveBeenCalledTimes(activities + 1);
    expect(api.mergeRequests).toHaveBeenCalledTimes(lists + 1);
  });

  it("opens the merge request a link or notification points at", async () => {
    const { rerender } = renderWithProviders(<MergeRequestsView root="/work/game" branch="art" notify={notify} open={{ number: 11, seq: 1 }} />);
    await waitFor(() => expect(api.mergeRequest).toHaveBeenCalledWith("/work/game", 11));
    rerender(<MergeRequestsView root="/work/game" branch="art" notify={notify} open={{ number: 12, seq: 2 }} />);
    await waitFor(() => expect(api.mergeRequest).toHaveBeenCalledWith("/work/game", 12));
  });
});

describe("MergeRequestDetail commits", () => {
  const commit = (over: Partial<Commit>): Commit => ({ id: "s2", hash: "h", parents: ["b1"], author: "Ana", email: "", message: "Speed tweak", origin: "", date: "2026-11-05T09:00:00Z", ...over });
  // s3 merges s2 with x9, which is not part of the request; s2 starts from b1, the merge base.
  const merge = commit({ id: "s3", parents: ["s2", "x9"], message: "Merge main\n\nKeeps the art branch current" });
  const speed = commit({});

  beforeEach(() => {
    api.mergeRequestCommits.mockImplementation(async (_r: string, n: number) => (n === 11 ? [commit({ id: "a1", message: "Mix levels" })] : [merge, speed]));
    api.commitFiles.mockResolvedValue([textFile, imageFile]);
  });

  const commitsTab = () => screen.findByRole("tab", { name: /Commits/ });
  const rows = () => screen.findByRole("list", { name: "Commits" });
  const row = async (name: RegExp) => within(await rows()).getByRole("button", { name });
  const backButton = () => screen.findByRole("button", { name: "Back to commits" });
  const openCommit = async (name: RegExp) => {
    await userEvent.click(await commitsTab());
    await userEvent.click(await row(name));
    await backButton();
  };
  // Saving the title refreshes everything about the request.
  const saveTitle = async () => {
    await userEvent.click(screen.getByRole("button", { name: "Edit title and description" }));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
  };

  it("opens a commit with its files and diff against its first parent", async () => {
    view();
    await openCommit(/Merge main/);
    expect(screen.queryByRole("list", { name: "Commits" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Merge main" })).toBeInTheDocument();
    expect(screen.getByText("Keeps the art branch current")).toBeInTheDocument();
    expect(await screen.findByRole("table", { name: "Diff of src/player.go" })).toBeInTheDocument();
    expect(within(screen.getByRole("list", { name: "Changed files" })).getByTitle("art/hero.png")).toBeInTheDocument();
    expect(api.commitFiles).toHaveBeenCalledTimes(1);
    expect(api.commitFiles).toHaveBeenCalledWith("/work/game", "s3", "s2");
  });

  it("offers no history actions or line comments", async () => {
    view();
    await openCommit(/Speed tweak/);
    await screen.findByRole("table", { name: "Diff of src/player.go" });
    for (const name of [/^Revert/, /^Tag/, /^Branch/, /^Comment on/]) {
      expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
    }
  });

  it.each(["{Enter}", " "])("opens a commit with the keyboard (%j) and returns focus to its row", async (key) => {
    view();
    await userEvent.click(await commitsTab());
    (await row(/Merge main/)).focus();
    await userEvent.tab();
    expect(await row(/Speed tweak/)).toHaveFocus();
    await userEvent.keyboard(key);
    expect(await backButton()).toHaveFocus();
    expect(api.commitFiles).toHaveBeenCalledWith("/work/game", "s2", "b1");
    await userEvent.keyboard(key);
    expect(await row(/Speed tweak/)).toHaveFocus();
    expect(screen.queryByRole("button", { name: "Back to commits" })).not.toBeInTheDocument();
  });

  it("returns to the list when the Commits tab is clicked again or left", async () => {
    view();
    await openCommit(/Speed tweak/);
    await userEvent.click(await commitsTab());
    expect(await row(/Speed tweak/)).toBeInTheDocument();
    expect(await commitsTab()).toHaveFocus();

    await userEvent.click(await row(/Speed tweak/));
    await backButton();
    await userEvent.click(screen.getByRole("tab", { name: /Conversation/ }));
    await userEvent.click(await commitsTab());
    expect(await rows()).toBeInTheDocument();
  });

  it("links only the parents that belong to the request", async () => {
    view();
    await openCommit(/Merge main/);
    expect(screen.getByText("merged x9").tagName).toBe("SPAN");
    await userEvent.click(screen.getByRole("button", { name: "parent s2" }));
    expect(await screen.findByRole("heading", { name: "Speed tweak" })).toBeInTheDocument();
    expect(await backButton()).toHaveFocus();
    expect(screen.getByText("parent b1").tagName).toBe("SPAN");
    expect(api.commitFiles).toHaveBeenLastCalledWith("/work/game", "s2", "b1");
    await userEvent.click(await backButton());
    expect(await row(/Speed tweak/)).toHaveFocus();
  });

  it("starts on the list of another merge request", async () => {
    view();
    await openCommit(/Speed tweak/);
    await userEvent.click(within(await list()).getByText("Audio mix"));
    await userEvent.click(await commitsTab());
    expect(await row(/Mix levels/)).toBeInTheDocument();
    expect(screen.queryByText("Speed tweak")).not.toBeInTheDocument();
  });

  it("drops the open commit when the same pane gets another request", async () => {
    // Both requests hold the commit, so only the reset keeps it from staying open.
    api.mergeRequestCommits.mockResolvedValue([speed]);
    const pane = (number: number) => <MergeRequestPane root="/work/game" number={number} notify={notify} />;
    const { rerender } = renderWithProviders(pane(12));
    await openCommit(/Speed tweak/);
    rerender(pane(11));
    expect(await row(/Speed tweak/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Back to commits" })).not.toBeInTheDocument();
  });

  it("reports a commit whose files cannot be loaded and still goes back", async () => {
    api.commitFiles.mockRejectedValue(new Error("revision missing"));
    view();
    await openCommit(/Speed tweak/);
    expect(await screen.findByText("revision missing")).toBeInTheDocument();
    await userEvent.click(await backButton());
    expect(await rows()).toBeInTheDocument();
  });

  it("falls back to the list when a push drops the open commit", async () => {
    view();
    await openCommit(/Speed tweak/);
    api.mergeRequestCommits.mockResolvedValue([commit({ id: "s4", message: "Speed tweak, rebased" })]);
    await saveTitle();
    expect(await row(/Speed tweak, rebased/)).toBeInTheDocument();

    api.mergeRequestCommits.mockResolvedValue([merge, speed]);
    await saveTitle();
    expect(await row(/Merge main/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Back to commits" })).not.toBeInTheDocument();
  });

  it("keeps the open commit when refreshing the list fails", async () => {
    view();
    await openCommit(/Speed tweak/);
    api.mergeRequestCommits.mockRejectedValue(new Error("commits offline"));
    await saveTitle();
    await waitFor(() => expect(api.mergeRequestCommits).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByRole("textbox", { name: "Title" })).not.toBeInTheDocument());
    expect(screen.getByRole("heading", { name: "Speed tweak" })).toBeInTheDocument();
    expect(screen.queryByText("commits offline")).not.toBeInTheDocument();
  });
});

describe("MergeRequestsView people", () => {
  const people = () => screen.findByRole("combobox", { name: "Assignees" });

  it("assigns people to an open request", async () => {
    api.mergeRequest.mockResolvedValue({ ...detail({ assignees: [{ id: "u1", name: "Ana Torres" }] }), outstanding: [] });
    api.assignMergeRequest.mockResolvedValue(mr());
    view();

    await userEvent.click(await people());
    await userEvent.click(await screen.findByRole("option", { name: /Bo Lind/ }));

    await waitFor(() => expect(api.assignMergeRequest).toHaveBeenCalledWith("/work/game", 12, ["u1", "u2"]));
    expect(screen.getByRole("button", { name: "Remove Bo Lind" })).toBeInTheDocument();
  });

  it("asks someone else to review and names who is already asked", async () => {
    api.mergeRequest.mockResolvedValue({ ...detail(), outstanding: ["u2"] });
    api.requestReview.mockResolvedValue(undefined);
    view();

    const asked = (await screen.findByText("Review requested from")).parentElement!;
    expect(await within(asked).findByText("Bo Lind")).toBeInTheDocument();
    await userEvent.click(await screen.findByRole("combobox", { name: "Request review" }));
    expect(await screen.findByRole("option", { name: /Cy Moreau/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Ana Torres/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Bo Lind/ })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("option", { name: /Cy Moreau/ }));

    await waitFor(() => expect(api.requestReview).toHaveBeenCalledWith("/work/game", 12, "u3"));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Asked Cy Moreau to review", "success"));
  });

  it("reports a failed assignment and is read-only once the request is closed", async () => {
    api.mergeRequest.mockResolvedValue({ ...detail({ assignees: [{ id: "u1", name: "Ana Torres" }] }), outstanding: [] });
    api.assignMergeRequest.mockRejectedValue(new Error("not allowed"));
    const first = view();
    await userEvent.click(await people());
    await userEvent.click(await screen.findByRole("option", { name: /Cy Moreau/ }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not assign: not allowed"));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Remove Cy Moreau" })).not.toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Remove Ana Torres" })).toBeInTheDocument();
    first.unmount();

    api.mergeRequest.mockResolvedValue({ ...detail({ status: "closed", assignees: [{ id: "u1", name: "Ana Torres" }] }), outstanding: [] });
    view();
    expect(await screen.findByText("Ana Torres")).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Assignees" })).not.toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Request review" })).not.toBeInTheDocument();
  });
});
