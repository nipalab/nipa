import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { External, RemoteListing } from "@/api/desktop";
import { renderWithProviders } from "@/test/render";
import { ExternalDialog, type DialogMode } from "./ExternalDialog";

const api = vi.hoisted(() => ({ listProjects: vi.fn(), remoteBranches: vi.fn(), remoteTags: vi.fn(), remoteCommits: vi.fn(), remoteTree: vi.fn() }));
vi.mock("@/api/desktop", () => ({ desktop: api }));

const parentUrl = "https://nipa.test/studio/game";
const project = (org: string, p: string, extra: object = {}) => ({ org, orgName: org === "studio" ? "Studio" : "", orgRole: "member", project: p, name: "", description: "", ...extra });
const tree: Record<string, RemoteListing> = {
  "": { dirs: [{ name: "src", path: "src" }], files: 1, fileBytes: 1 },
  src: { dirs: [{ name: "core", path: "src/core" }], files: 1, fileBytes: 1 },
  "src/core": { dirs: [], files: 1, fileBytes: 1 },
};
const lib: External = { path: "vendor/lib", url: "../lib", pin: "tag v1", tag: "v1", commit: "c1", sparse: [], state: "ok" };

const onSubmit = vi.fn();
const onCancel = vi.fn();
const open = (mode: DialogMode, external?: External, url = parentUrl) =>
  renderWithProviders(<ExternalDialog mode={mode} parentUrl={url} external={external} onSubmit={onSubmit} onCancel={onCancel} />);

beforeEach(() => {
  vi.resetAllMocks();
  api.listProjects.mockResolvedValue([project("studio", "game"), project("studio", "lib", { name: "Shared lib", description: "code" }), project("tools", "engine")]);
  api.remoteBranches.mockResolvedValue([{ name: "main", isDefault: true, protected: false }]);
  api.remoteTree.mockImplementation(async (_s: string, _o: string, _p: string, _rev: string, path: string) => tree[path]);
});

describe("ExternalDialog add", () => {
  it("picks a project of the parent's server, written relative, with a suggested path", async () => {
    open("add");
    const dialog = screen.getByRole("dialog", { name: "Add external" });
    const projects = await within(dialog).findByRole("listbox", { name: "Projects" });
    expect(api.listProjects).toHaveBeenCalledWith("https://nipa.test");
    // The parent project itself is not offered.
    expect(within(projects).queryByRole("option", { name: /studio\/game/ })).not.toBeInTheDocument();
    expect(await within(projects).findByRole("group", { name: "Studio" })).toBeInTheDocument();
    await userEvent.type(within(dialog).getByRole("textbox", { name: "Filter projects" }), "engine");
    expect(within(projects).queryByRole("option", { name: /Shared lib/ })).not.toBeInTheDocument();
    await userEvent.click(within(projects).getByRole("option", { name: /tools\/engine/ }));
    expect(within(dialog).getByText("Written as /tools/engine")).toBeInTheDocument();
    expect(within(dialog).getByRole("textbox", { name: "Path in this repository" })).toHaveValue("vendor/engine");

    await userEvent.click(within(dialog).getByRole("radio", { name: "Branch" }));
    expect(within(dialog).getByText("Pick a version from the list.")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Add" })).toBeDisabled();
    await userEvent.click(await within(dialog).findByRole("option", { name: /main/ }));
    expect(within(dialog).getByText("latest commit of main")).toBeInTheDocument();

    await userEvent.click(within(dialog).getByRole("button", { name: "Folders and options" }));
    await userEvent.click(await within(dialog).findByRole("radio", { name: "src" }));
    expect(api.remoteTree).toHaveBeenCalledWith("https://nipa.test", "tools", "engine", "main", "");
    // The sparse picker lists below the mounted folder, relative to it.
    await userEvent.click(within(dialog).getByRole("radio", { name: "Only some folders" }));
    expect(within(dialog).getByRole("button", { name: "Add" })).toBeDisabled();
    await userEvent.click(await within(dialog).findByRole("checkbox", { name: "core" }));
    await waitFor(() => expect(api.remoteTree).toHaveBeenCalledWith("https://nipa.test", "tools", "engine", "main", "src"));
    await userEvent.click(within(dialog).getByRole("checkbox", { name: /Optional/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));
    expect(onSubmit).toHaveBeenCalledWith({ path: "vendor/engine", url: "/tools/engine", branch: "main", root: "src", sparse: ["core"], optional: true });
  });

  it("takes any URL, switches back to the list and keeps the project", async () => {
    open("add");
    const dialog = screen.getByRole("dialog");
    await within(dialog).findByRole("option", { name: /Shared lib/ });
    await userEvent.click(within(dialog).getByRole("button", { name: "Other URL…" }));
    await userEvent.type(within(dialog).getByRole("textbox", { name: "URL" }), "other.test/o/p");
    await userEvent.click(within(dialog).getByRole("button", { name: "Choose from projects" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Keep the current project" }));
    expect(within(dialog).getByText("o/p")).toBeInTheDocument();
    await userEvent.type(within(dialog).getByRole("textbox", { name: "Path in this repository" }), "ext/p/");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));
    expect(onSubmit).toHaveBeenCalledWith({ path: "ext/p", url: "other.test/o/p" });

    // Changing the project resets what belonged to the old one.
    await userEvent.click(within(dialog).getByRole("button", { name: "Change" }));
    await userEvent.click(await within(dialog).findByRole("option", { name: /Shared lib/ }));
    expect(within(dialog).getByRole("textbox", { name: "Path in this repository" })).toHaveValue("ext/p/");
    expect(within(dialog).getByText("Written as ../lib")).toBeInTheDocument();
  });

  it("types the URL, folders and sparse set without a parseable parent", async () => {
    open("add", undefined, "");
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).queryByRole("button", { name: "Choose from projects" })).not.toBeInTheDocument();
    await userEvent.type(within(dialog).getByRole("textbox", { name: "URL" }), "https://other.test/o/p");
    await userEvent.click(within(dialog).getByRole("button", { name: "Use this URL" }));
    await userEvent.type(within(dialog).getByRole("textbox", { name: "Path in this repository" }), "p");
    await userEvent.click(within(dialog).getByRole("button", { name: "Folders and options" }));
    await userEvent.type(within(dialog).getByRole("textbox", { name: /Project folder to mount/ }), "src");
    await userEvent.type(within(dialog).getByRole("textbox", { name: /Sparse/ }), "a, b");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));
    expect(onSubmit).toHaveBeenCalledWith({ path: "p", url: "https://other.test/o/p", root: "src", sparse: ["a", "b"] });
    expect(api.listProjects).not.toHaveBeenCalled();
  });

  it("forgets the previous project's version and folders when another URL is typed", async () => {
    open("edit", { ...lib, branch: "main", sourceRoot: "src", sparse: ["core"] });
    const dialog = screen.getByRole("dialog");
    expect(await within(dialog).findByRole("radio", { name: "src" })).toBeChecked();
    await userEvent.click(within(dialog).getByRole("button", { name: "Change" }));
    await within(dialog).findByRole("option", { name: /Shared lib/ });
    await userEvent.click(within(dialog).getByRole("button", { name: "Other URL…" }));
    const url = within(dialog).getByRole("textbox", { name: "URL" });
    await userEvent.clear(url);
    await userEvent.type(url, "/tools/engine");
    await userEvent.click(within(dialog).getByRole("button", { name: "Use this URL" }));
    expect(within(dialog).getByRole("radio", { name: "Default branch" })).toHaveAttribute("aria-checked", "true");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save and sync" }));
    expect(onSubmit).toHaveBeenCalledWith({ path: "vendor/lib", url: "/tools/engine" });
  });

  it("keeps the version but not the folders when the URL names another folder of the project", async () => {
    open("edit", { ...lib, sourceRoot: "src", sparse: ["core"] });
    const dialog = screen.getByRole("dialog");
    expect(await within(dialog).findByRole("radio", { name: "src" })).toBeChecked();
    await userEvent.click(within(dialog).getByRole("button", { name: "Change" }));
    await within(dialog).findByRole("option", { name: /Shared lib/ });
    await userEvent.click(within(dialog).getByRole("button", { name: "Other URL…" }));
    await userEvent.type(within(dialog).getByRole("textbox", { name: "URL" }), "/assets");
    await userEvent.click(within(dialog).getByRole("button", { name: "Use this URL" }));
    expect(within(dialog).getByRole("radio", { name: "Keep current" })).toHaveAttribute("aria-checked", "true");
    expect(within(dialog).getByText(/The URL already names the folder assets/)).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Save and sync" }));
    expect(onSubmit).toHaveBeenCalledWith({ path: "vendor/lib", url: "../lib/assets", commit: "c1", tag: "v1" });
  });

  it("browses the folders of the branch picked for a commit", async () => {
    api.remoteBranches.mockResolvedValue([
      { name: "main", isDefault: true, protected: false },
      { name: "dev", isDefault: false, protected: false },
    ]);
    api.remoteCommits.mockResolvedValue({ commits: [], next: "" });
    open("add");
    const dialog = screen.getByRole("dialog");
    await userEvent.click(await within(dialog).findByRole("option", { name: /Shared lib/ }));
    await userEvent.click(within(dialog).getByRole("radio", { name: "Commit" }));
    await userEvent.click(await within(dialog).findByRole("combobox", { name: "Commits of branch" }));
    await userEvent.click(screen.getByRole("option", { name: "dev" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Folders and options" }));
    await waitFor(() => expect(api.remoteTree).toHaveBeenCalledWith("https://nipa.test", "studio", "lib", "dev", ""));
  });

  it("mounts the folder a URL names instead of offering a root", async () => {
    open("add");
    const dialog = screen.getByRole("dialog");
    await within(dialog).findByRole("option", { name: /Shared lib/ });
    await userEvent.click(within(dialog).getByRole("button", { name: "Other URL…" }));
    await userEvent.type(within(dialog).getByRole("textbox", { name: "URL" }), "../lib/src");
    await userEvent.click(within(dialog).getByRole("button", { name: "Use this URL" }));
    await userEvent.type(within(dialog).getByRole("textbox", { name: "Path in this repository" }), "lib");
    await userEvent.click(within(dialog).getByRole("button", { name: "Folders and options" }));
    expect(within(dialog).getByText(/The URL already names the folder src/)).toBeInTheDocument();
    expect(within(dialog).queryByRole("radiogroup", { name: "Folders" })).not.toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));
    expect(onSubmit).toHaveBeenCalledWith({ path: "lib", url: "../lib/src" });
  });

  it("reports a project list that failed and cancels", async () => {
    api.listProjects.mockRejectedValue(new Error("offline"));
    open("add");
    expect(await screen.findByText("Could not list the projects: offline")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onCancel).toHaveBeenCalled();
  });

  it("says when no project matches", async () => {
    open("add");
    await screen.findByRole("option", { name: /Shared lib/ });
    await userEvent.type(screen.getByRole("textbox", { name: "Filter projects" }), "zzz");
    expect(screen.getByText("Nothing matches")).toBeInTheDocument();
  });
});

describe("ExternalDialog edit and version", () => {
  it("edits in place, keeping the pin unless another version is picked", async () => {
    open("edit", { ...lib, sourceRoot: "src", sparse: ["core"], optional: true });
    const dialog = screen.getByRole("dialog", { name: "Edit external vendor/lib" });
    expect(within(dialog).getByRole("textbox", { name: "Path in this repository" })).toBeDisabled();
    expect(within(dialog).getByRole("radio", { name: "Keep current" })).toHaveAttribute("aria-checked", "true");
    // Options are open when the entry uses them; the tree browses at the pin.
    expect(await within(dialog).findByRole("radio", { name: "src" })).toBeChecked();
    expect(api.remoteTree).toHaveBeenCalledWith("https://nipa.test", "studio", "lib", "c1", "");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save and sync" }));
    expect(onSubmit).toHaveBeenCalledWith({ path: "vendor/lib", url: "../lib", commit: "c1", tag: "v1", root: "src", sparse: ["core"], optional: true });

    await userEvent.click(within(dialog).getByRole("radio", { name: "The whole project" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Folders and options" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Save and sync" }));
    expect(onSubmit).toHaveBeenLastCalledWith({ path: "vendor/lib", url: "../lib", commit: "c1", tag: "v1", optional: true });
  });

  it("changes only the version and closes on Escape", async () => {
    api.remoteTags.mockResolvedValue({ tags: [{ name: "v2", commitId: "c2", message: "", createdAt: "", createdBy: "" }], next: "" });
    open("version", { ...lib, sourceRoot: "src" });
    const dialog = screen.getByRole("dialog", { name: "Change version of vendor/lib" });
    expect(within(dialog).getByText("Now: tag v1")).toBeInTheDocument();
    expect(within(dialog).queryByRole("radio", { name: "Keep current" })).not.toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("radio", { name: "Tag" }));
    await userEvent.click(await within(dialog).findByRole("option", { name: /v2/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Change version" }));
    expect(onSubmit).toHaveBeenCalledWith({ path: "vendor/lib", url: "../lib", tag: "v2", root: "src" });
    await userEvent.keyboard("{Escape}");
    expect(onCancel).toHaveBeenCalled();
  });

  it("says there is no pin to keep", () => {
    open("version", { ...lib, pin: "" });
    expect(screen.getByText("Now: no pin")).toBeInTheDocument();
  });
});
