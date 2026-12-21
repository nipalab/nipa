import { useState } from "react";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { defaultVersion, parseRepoUrl, type Version } from "@/lib/externals";
import { renderWithProviders } from "@/test/render";
import { describeVersion, VersionPicker } from "./VersionPicker";

const api = vi.hoisted(() => ({ remoteBranches: vi.fn(), remoteTags: vi.fn(), remoteCommits: vi.fn() }));
vi.mock("@/api/desktop", () => ({ desktop: api }));

const target = parseRepoUrl("https://nipa.test/studio/lib");
const branches = [
  { name: "main", isDefault: true, protected: false },
  { name: "dev", isDefault: false, protected: false },
];
const tag = (name: string, commitId: string) => ({ name, commitId, message: `release ${name}`, createdAt: "", createdBy: "" });
const commit = (id: string, message: string) => ({ id, hash: "", message, author: "ann", email: "", date: "2026-01-01T00:00:00Z", parents: [] as string[] });

let last: Version = defaultVersion;
function Harness({ initial = defaultVersion, currentPin, none }: { initial?: Version; currentPin?: string; none?: boolean }) {
  const [value, setValue] = useState(initial);
  last = value;
  return <VersionPicker target={none ? null : target} value={value} onChange={setValue} currentPin={currentPin} />;
}

beforeEach(() => {
  vi.resetAllMocks();
  last = defaultVersion;
  api.remoteBranches.mockResolvedValue(branches);
});

describe("describeVersion", () => {
  it("puts each kind in words", () => {
    expect(describeVersion({ kind: "current" }, "tag v1")).toBe("tag v1");
    expect(describeVersion({ kind: "current" })).toBe("no pin");
    expect(describeVersion({ kind: "branch", branch: "dev" })).toBe("latest commit of dev");
    expect(describeVersion({ kind: "branch", branch: "dev", float: true })).toBe("follows dev (no pin)");
    expect(describeVersion({ kind: "tag", tag: "v1" })).toBe("tag v1");
    expect(describeVersion({ kind: "commit", commit: "abcdefghijklmnop" })).toBe("commit abcdefghij");
    expect(describeVersion({ kind: "default" })).toBe("latest commit of the default branch");
  });
});

describe("VersionPicker", () => {
  it("names the default branch and keeps the current pin when offered", async () => {
    renderWithProviders(<Harness initial={{ kind: "current" }} currentPin="tag v1" />);
    expect(screen.getByText("Stays at tag v1.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("radio", { name: "Default branch" }));
    expect(await screen.findByText("Pins the latest commit of main, the default branch.")).toBeInTheDocument();
    expect(last).toEqual({ kind: "default" });
    await userEvent.click(screen.getByRole("radio", { name: "Default branch" }));
    expect(last).toEqual({ kind: "default" });
  });

  it("picks a branch to pin or follow, filtering the list", async () => {
    renderWithProviders(<Harness />);
    expect(screen.queryByRole("radio", { name: "Keep current" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("radio", { name: "Branch" }));
    const list = await screen.findByRole("listbox", { name: "Branches" });
    expect(within(list).getByText("default")).toBeInTheDocument();
    await userEvent.type(screen.getByRole("textbox", { name: "Search Branches" }), "de");
    expect(within(list).queryByRole("option", { name: /main/ })).not.toBeInTheDocument();
    await userEvent.click(within(list).getByRole("option", { name: /dev/ }));
    expect(last).toEqual({ kind: "branch", branch: "dev", at: "dev" });
    expect(within(list).getByRole("option", { name: /dev/ })).toHaveAttribute("aria-selected", "true");
    await userEvent.click(screen.getByRole("checkbox", { name: /Follow this branch/ }));
    expect(last).toEqual({ kind: "branch", branch: "dev", at: "dev", float: true });
    await userEvent.type(screen.getByRole("textbox", { name: "Search Branches" }), "zzz");
    expect(within(list).getByText("Nothing matches")).toBeInTheDocument();
  });

  it("pages through tags and searches the loaded ones", async () => {
    api.remoteTags.mockResolvedValueOnce({ tags: [tag("v2", "c2")], next: "cur" }).mockResolvedValueOnce({ tags: [tag("v1", "c1")], next: "" });
    renderWithProviders(<Harness />);
    await userEvent.click(screen.getByRole("radio", { name: "Tag" }));
    const list = await screen.findByRole("listbox", { name: "Tags" });
    await within(list).findByRole("option", { name: /v2/ });
    expect(api.remoteTags).toHaveBeenCalledWith("https://nipa.test", "studio", "lib", "");
    await userEvent.click(within(list).getByRole("button", { name: "Load more" }));
    await within(list).findByRole("option", { name: /v1/ });
    expect(api.remoteTags).toHaveBeenLastCalledWith("https://nipa.test", "studio", "lib", "cur");
    expect(within(list).queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
    await userEvent.type(screen.getByRole("textbox", { name: "Search Tags" }), "release v1");
    expect(within(list).queryByRole("option", { name: /v2/ })).not.toBeInTheDocument();
    await userEvent.click(within(list).getByRole("option", { name: /v1/ }));
    expect(last).toEqual({ kind: "tag", tag: "v1", at: "c1" });
  });

  it("falls back to typing a tag when the list fails", async () => {
    api.remoteTags.mockRejectedValue(new Error("unimplemented"));
    renderWithProviders(<Harness />);
    await userEvent.click(screen.getByRole("radio", { name: "Tag" }));
    expect(await screen.findByText("Could not load the list (unimplemented); type it instead.")).toBeInTheDocument();
    await userEvent.type(screen.getByRole("textbox", { name: "Tag name" }), "v9");
    expect(last).toEqual({ kind: "tag", tag: "v9" });
  });

  it("picks a commit of the default or another branch, or a typed id", async () => {
    api.remoteCommits.mockImplementation(async (_s: string, _o: string, _p: string, branch: string, start: string) =>
      branch === "main" ? (start ? { commits: [commit("c0", "first")], next: "" } : { commits: [commit("c5", "fix the build\n\nbody")], next: "c4" }) : { commits: [{ ...commit("d1", "dev work"), hash: "b".repeat(64) }], next: "" },
    );
    renderWithProviders(<Harness />);
    await userEvent.click(screen.getByRole("radio", { name: "Commit" }));
    const list = await screen.findByRole("listbox", { name: "Commits" });
    await within(list).findByRole("option", { name: /fix the build/ });
    expect(api.remoteCommits).toHaveBeenCalledWith("https://nipa.test", "studio", "lib", "main", "");
    await userEvent.click(within(list).getByRole("button", { name: "Load more" }));
    await within(list).findByRole("option", { name: /first/ });
    await userEvent.click(within(list).getByRole("option", { name: /first/ }));
    expect(last).toEqual({ kind: "commit", branch: "main", commit: "c0", at: "c0" });

    await userEvent.type(screen.getByRole("textbox", { name: "Search Commits" }), "abc1234567");
    await userEvent.click(within(list).getByRole("option", { name: "Use commit abc1234567" }));
    expect(last).toEqual({ kind: "commit", branch: "main", commit: "abc1234567", at: "abc1234567" });
    await userEvent.clear(screen.getByRole("textbox", { name: "Search Commits" }));

    await userEvent.click(screen.getByRole("combobox", { name: "Commits of branch" }));
    await userEvent.click(screen.getByRole("option", { name: "dev" }));
    expect(last).toEqual({ kind: "commit", branch: "dev", at: "dev" });
    await waitFor(() => expect(api.remoteCommits).toHaveBeenLastCalledWith("https://nipa.test", "studio", "lib", "dev", ""));
    expect(await within(list).findByRole("option", { name: /dev work/ })).toBeInTheDocument();

    // A pasted hex hash is pinned as typed but browsed at its branch.
    await userEvent.type(screen.getByRole("textbox", { name: "Search Commits" }), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa");
    await userEvent.click(within(list).getByRole("option", { name: /^Use commit/ }));
    expect(last).toEqual({ kind: "commit", branch: "dev", commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", at: "dev" });
    // The hash of a listed commit picks that commit.
    await userEvent.clear(screen.getByRole("textbox", { name: "Search Commits" }));
    await userEvent.type(screen.getByRole("textbox", { name: "Search Commits" }), "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb");
    expect(within(list).queryByRole("option", { name: /^Use commit/ })).not.toBeInTheDocument();
    await userEvent.click(within(list).getByRole("option", { name: /dev work/ }));
    expect(last).toEqual({ kind: "commit", branch: "dev", commit: "d1", at: "d1" });
  });

  it("types every version when the project is unknown", async () => {
    renderWithProviders(<Harness none />);
    expect(screen.getByText("latest commit of the default branch")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("radio", { name: "Branch" }));
    await userEvent.type(screen.getByRole("textbox", { name: "Branch name" }), "dev");
    expect(last).toEqual({ kind: "branch", branch: "dev", at: "dev" });
    await userEvent.click(screen.getByRole("radio", { name: "Commit" }));
    await userEvent.type(screen.getByRole("textbox", { name: "Commit id or hash" }), "c7");
    expect(last).toEqual({ kind: "commit", commit: "c7", at: "c7" });
    await userEvent.clear(screen.getByRole("textbox", { name: "Commit id or hash" }));
    await userEvent.type(screen.getByRole("textbox", { name: "Commit id or hash" }), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa");
    expect(last).toEqual({ kind: "commit", commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", at: "" });
    expect(api.remoteBranches).not.toHaveBeenCalled();
  });
});
