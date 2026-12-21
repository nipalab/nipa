import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { External } from "@/api/desktop";
import { setMode } from "@/lib/mode";
import { renderWithProviders } from "@/test/render";
import { canBump, canForce, canOpen, canPin, describeRemove, ExternalsView, externalRoot, fileRows, stateLabel } from "./ExternalsView";

const api = vi.hoisted(() => ({ externals: vi.fn(), pinExternals: vi.fn(), addRepo: vi.fn(), removeExternal: vi.fn(), externalsStatus: vi.fn(), listProjects: vi.fn(), remoteBranches: vi.fn() }));
vi.mock("@/api/desktop", () => ({ desktop: api }));

const ext = (over: Partial<External>): External => ({ path: "lib", url: "https://nipa.test/org/lib", pin: "commit c1", sparse: [], state: "ok", ...over });

const lib = ext({ path: "vendor/lib", commit: "c1aaaaaaaaaaaa", pin: "commit c1aaaaaaaa", checkedOut: "c1aaaaaaaaaaaa", state: "ok" });
const moved = ext({ path: "art/shared", commit: "c1", pin: "tag v1", checkedOut: "c9zzzzzzzzzzzz", state: "moved", detail: "checked out at c9" });
const missing = ext({ path: "tools", pin: "", state: "missing" });

const onSync = vi.fn();
const onAdd = vi.fn();
const onEdit = vi.fn();
const onBump = vi.fn();
const onOpenRepo = vi.fn();
const notify = vi.fn();
const panel = (props: { busy?: boolean; refresh?: number; sync?: boolean; edit?: boolean } = {}) =>
  renderWithProviders(
    <ExternalsView
      root="/work/game/"
      parentUrl="https://nipa.test/org/game"
      busy={props.busy ?? false}
      notify={notify}
      refresh={props.refresh}
      onSync={props.sync === false ? undefined : onSync}
      onAdd={props.edit ? onAdd : undefined}
      onEdit={props.edit ? onEdit : undefined}
      onBump={props.edit ? onBump : undefined}
      onOpenRepo={onOpenRepo}
    />,
  );

beforeEach(() => {
  vi.resetAllMocks();
  localStorage.clear();
  setMode("full");
  api.listProjects.mockResolvedValue([]);
  api.remoteBranches.mockResolvedValue([]);
  api.externals.mockResolvedValue({ externals: [lib, moved, missing], warnings: [".nipaexternals has local changes"] });
});

describe("ExternalsView", () => {
  it("explains externals when there are none and offers Add in every mode", async () => {
    api.externals.mockResolvedValue({ externals: [], warnings: ["bad line 3"] });
    setMode("simple");
    const { unmount } = panel({ edit: true });
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(within(region).getByText("No externals yet")).toBeInTheDocument();
    expect(within(region).getByText(/checks another project/)).toBeInTheDocument();
    expect(within(region).getByText("bad line 3")).toBeInTheDocument();
    await userEvent.click(within(region).getByRole("button", { name: "Add an external" }));
    expect(screen.getByRole("dialog", { name: "Add external" })).toBeInTheDocument();
    unmount();

    // Without an add handler the explanation stays, the button goes.
    panel();
    const bare = await screen.findByRole("region", { name: "Externals" });
    expect(within(bare).queryByRole("button", { name: "Add an external" })).not.toBeInTheDocument();
  });

  it("reports a list that could not be read and retries", async () => {
    api.externals.mockRejectedValueOnce(new Error("unimplemented")).mockResolvedValue({ externals: [lib], warnings: [] });
    panel();
    expect(screen.getByText("Loading externals…")).toBeInTheDocument();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not read the externals: unimplemented");
    await userEvent.click(within(alert).getByRole("button", { name: /Retry/ }));
    expect(await screen.findByText("vendor/lib")).toBeInTheDocument();
  });

  it("lists path, pin, state and the actions each row allows", async () => {
    panel();
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(within(region).getByText("(3)")).toBeInTheDocument();
    expect(within(region).getByText("2 need attention")).toBeInTheDocument();
    expect(within(region).getByText(".nipaexternals has local changes")).toBeInTheDocument();
    expect(within(region).getByText("vendor/lib")).toBeInTheDocument();
    expect(within(region).getByText("commit c1aaaaaaaa · at c1aaaaaaaa")).toBeInTheDocument();
    expect(within(region).getByText("no pin · not checked out")).toBeInTheDocument();
    expect(within(region).getByText("ok")).toBeInTheDocument();
    expect(within(region).getByText("moved")).toHaveAttribute("title", "checked out at c9");
    expect(within(region).getByText("checked out at c9")).toBeInTheDocument();
    expect(within(region).getByText("missing")).toBeInTheDocument();

    expect(within(region).getByRole("button", { name: "Sync vendor/lib" })).toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: "Pin vendor/lib to its checked-out commit" })).not.toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Pin art/shared to its checked-out commit" })).toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Open vendor/lib as a repository" })).toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: "Open tools as a repository" })).not.toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: "Pin tools to its checked-out commit" })).not.toBeInTheDocument();
  });

  it("syncs all or one external", async () => {
    panel();
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: /Sync all/ }));
    expect(onSync).toHaveBeenCalledWith([]);
    await userEvent.click(within(region).getByRole("button", { name: "Sync art/shared" }));
    expect(onSync).toHaveBeenLastCalledWith(["art/shared"]);
  });

  it("hides sync without a handler and disables actions while busy", async () => {
    const { unmount } = panel({ sync: false });
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(within(region).queryByRole("button", { name: /Sync/ })).not.toBeInTheDocument();
    unmount();
    panel({ busy: true });
    const busy = await screen.findByRole("region", { name: "Externals" });
    expect(within(busy).getByRole("button", { name: /Sync all/ })).toBeDisabled();
    expect(within(busy).getByRole("button", { name: "Open vendor/lib as a repository" })).toBeDisabled();
  });

  it("pins the checked-out commit and reports the outcome", async () => {
    api.pinExternals
      .mockResolvedValueOnce({ results: [{ path: "art/shared", action: "pinned", commit: "c9zzzzzzzzzzzz" }], warnings: [], failed: 0 })
      .mockResolvedValueOnce({ results: [{ path: "art/shared", action: "already pinned", commit: "c9zzzzzzzzzzzz" }], warnings: [], failed: 0 })
      .mockResolvedValueOnce({ results: [{ path: "art/shared", action: "failed", error: "pending merge" }], warnings: [], failed: 1, error: "1 external not pinned" })
      .mockResolvedValueOnce({ results: [], warnings: [], failed: 1, error: "1 external not pinned" })
      .mockRejectedValueOnce(new Error("HEAD is detached"));
    panel();
    const region = await screen.findByRole("region", { name: "Externals" });
    const pin = () => userEvent.click(within(region).getByRole("button", { name: "Pin art/shared to its checked-out commit" }));
    await pin();
    expect(api.pinExternals).toHaveBeenCalledWith("/work/game/", ["art/shared"]);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("art/shared pinned to c9zzzzzzzz. Push to share the new pin.", "success"));
    await pin();
    await waitFor(() => expect(notify).toHaveBeenCalledWith("art/shared is already pinned to c9zzzzzzzz", "success"));
    await pin();
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not pin art/shared: pending merge"));
    await pin();
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not pin art/shared: 1 external not pinned"));
    await pin();
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not pin art/shared: HEAD is detached"));
    expect(api.externals.mock.calls.length).toBeGreaterThan(1);
  });

  it("opens a nested copy as its own repository", async () => {
    api.addRepo.mockResolvedValueOnce({ root: "/work/game/vendor/lib", name: "lib", url: "", branch: "", sparse: null }).mockRejectedValueOnce(new Error("not a clone"));
    panel();
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: "Open vendor/lib as a repository" }));
    expect(api.addRepo).toHaveBeenCalledWith("/work/game/vendor/lib");
    await waitFor(() => expect(onOpenRepo).toHaveBeenCalledWith(expect.objectContaining({ root: "/work/game/vendor/lib" })));
    await userEvent.click(within(region).getByRole("button", { name: "Open art/shared as a repository" }));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not open art/shared: not a clone"));
  });

  it("refreshes when the status is re-read", async () => {
    const { rerender } = panel({ refresh: 1 });
    await screen.findByRole("region", { name: "Externals" });
    expect(api.externals).toHaveBeenCalledTimes(1);
    rerender(<ExternalsView root="/work/game/" parentUrl="" busy={false} notify={notify} refresh={2} onSync={onSync} />);
    await waitFor(() => expect(api.externals).toHaveBeenCalledTimes(2));
  });
});

describe("ExternalsView editing", () => {
  const bumpable = ext({ path: "vendor/lib", commit: "c1aaaaaaaaaaaa", branch: "main", pin: "commit c1aaaaaaaa", checkedOut: "c1aaaaaaaaaaaa", state: "modified" });

  it("adds, edits and changes the version through the dialog", async () => {
    panel({ edit: true });
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: /^Add/ }));
    let dialog = screen.getByRole("dialog", { name: "Add external" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Other URL…" }));
    await userEvent.type(within(dialog).getByRole("textbox", { name: "URL" }), "/tools/engine");
    await userEvent.click(within(dialog).getByRole("button", { name: "Use this URL" }));
    await userEvent.type(within(dialog).getByRole("textbox", { name: "Path in this repository" }), "vendor/engine");
    await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));
    expect(onAdd).toHaveBeenCalledWith({ path: "vendor/engine", url: "/tools/engine" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    await userEvent.click(within(region).getByRole("button", { name: "Edit art/shared" }));
    dialog = screen.getByRole("dialog", { name: "Edit external art/shared" });
    expect(within(dialog).getByRole("textbox", { name: "Path in this repository" })).toBeDisabled();
    await userEvent.click(within(dialog).getByRole("button", { name: "Save and sync" }));
    expect(onEdit).toHaveBeenCalledWith({ path: "art/shared", url: "https://nipa.test/org/lib", commit: "c1" });

    await userEvent.click(within(region).getByRole("button", { name: "Change the version of vendor/lib" }));
    dialog = screen.getByRole("dialog", { name: "Change version of vendor/lib" });
    expect(within(dialog).queryByRole("textbox", { name: "Path in this repository" })).not.toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Change version" }));
    expect(onEdit).toHaveBeenLastCalledWith({ path: "vendor/lib", url: "https://nipa.test/org/lib" });
  });

  it("cancels the dialog with the button or Escape", async () => {
    panel({ edit: true });
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: /^Add/ }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await userEvent.click(within(region).getByRole("button", { name: "Edit vendor/lib" }));
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(onAdd).not.toHaveBeenCalled();
    expect(onEdit).not.toHaveBeenCalled();
  });

  it("bumps all or one pinned external with a branch", async () => {
    api.externals.mockResolvedValue({ externals: [bumpable, missing], warnings: [] });
    panel({ edit: true });
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: /Bump all/ }));
    expect(onBump).toHaveBeenCalledWith([]);
    await userEvent.click(within(region).getByRole("button", { name: "Bump vendor/lib to the latest commit of main" }));
    expect(onBump).toHaveBeenLastCalledWith(["vendor/lib"]);
    expect(within(region).queryByRole("button", { name: /Bump tools/ })).not.toBeInTheDocument();
  });

  it("hides Bump all without a bumpable entry", async () => {
    panel({ edit: true });
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(within(region).queryByRole("button", { name: /Bump all/ })).not.toBeInTheDocument();
  });

  it("force-syncs after a confirmation", async () => {
    api.externals.mockResolvedValue({ externals: [bumpable, lib], warnings: [] });
    panel();
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(within(region).getAllByRole("button", { name: /^Force sync/ })).toHaveLength(1);
    await userEvent.click(within(region).getByRole("button", { name: "Force sync vendor/lib" }));
    const dialog = screen.getByRole("alertdialog", { name: "Force sync vendor/lib?" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(onSync).not.toHaveBeenCalled();
    await userEvent.click(within(region).getByRole("button", { name: "Force sync vendor/lib" }));
    await userEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Overwrite and sync" }));
    expect(onSync).toHaveBeenCalledWith(["vendor/lib"], true);
  });

  it("removes an external, keeping or deleting the nested copy", async () => {
    api.removeExternal
      .mockResolvedValueOnce({ path: "vendor/lib", action: "removed" })
      .mockResolvedValueOnce({ path: "vendor/lib", action: "kept", detail: "it has local changes" })
      .mockRejectedValueOnce(new Error("HEAD is detached"));
    panel({ edit: true });
    const region = await screen.findByRole("region", { name: "Externals" });
    const remove = async (keep: boolean, confirm = true) => {
      await userEvent.click(within(region).getByRole("button", { name: "Remove vendor/lib" }));
      const dialog = screen.getByRole("alertdialog", { name: "Remove external vendor/lib?" });
      const box = within(dialog).getByRole("checkbox", { name: "Keep the nested copy's files on disk" });
      expect(box).not.toBeChecked();
      if (keep) await userEvent.click(box);
      await userEvent.click(within(dialog).getByRole("button", { name: confirm ? "Remove" : "Cancel" }));
    };
    await remove(false, false);
    expect(api.removeExternal).not.toHaveBeenCalled();
    await remove(false);
    expect(api.removeExternal).toHaveBeenCalledWith("/work/game/", "vendor/lib", false);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("vendor/lib removed. Push to share the new .nipaexternals.", "success"));
    await remove(true);
    expect(api.removeExternal).toHaveBeenLastCalledWith("/work/game/", "vendor/lib", true);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("vendor/lib removed from .nipaexternals; its files were kept: it has local changes", "success"));
    await remove(false);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not remove vendor/lib: HEAD is detached"));
  });

  it("offers no edits on an external declared inside another one", async () => {
    const outer = ext({ path: "vendor/lib", commit: "c1", branch: "main", checkedOut: "c2", state: "moved" });
    const inner = ext({ path: "vendor/lib/sub", commit: "c1", branch: "main", checkedOut: "c2", state: "moved" });
    api.externals.mockResolvedValue({ externals: [outer, inner], warnings: [] });
    panel({ edit: true });
    const region = await screen.findByRole("region", { name: "Externals" });
    await within(region).findByText("vendor/lib/sub");
    expect(within(region).getByText("Declared inside vendor/lib: Sync all updates it; open vendor/lib as a repository to change it.")).toBeInTheDocument();
    for (const name of ["Edit", "Change the version of", "Remove", "Pin"]) {
      expect(within(region).queryAllByRole("button", { name: new RegExp(`^${name}.*vendor/lib/sub`) })).toHaveLength(0);
    }
    expect(within(region).queryByRole("button", { name: /^Bump vendor\/lib\/sub/ })).not.toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Edit vendor/lib" })).toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Pin vendor/lib to its checked-out commit" })).toBeInTheDocument();
    expect(within(region).getByRole("button", { name: /^Remove vendor\/lib$/ })).toBeInTheDocument();
    expect(within(region).getByRole("button", { name: /^Bump vendor\/lib to/ })).toBeInTheDocument();
    // Its own sync is refused by the daemon: Sync all reaches it.
    expect(within(region).queryByRole("button", { name: "Sync vendor/lib/sub" })).not.toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: "Force sync vendor/lib/sub" })).not.toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Sync vendor/lib" })).toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Force sync vendor/lib" })).toBeInTheDocument();
  });

  it("hides Remove, Add, Edit and Change version without the edit handlers", async () => {
    panel();
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(within(region).queryByRole("button", { name: /^Remove/ })).not.toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: /^Add/ })).not.toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: /^Edit/ })).not.toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: /^Change the version/ })).not.toBeInTheDocument();
  });

  it("shows a nested copy's changed files on demand", async () => {
    let resolve: (v: unknown) => void = () => {};
    api.externalsStatus.mockReturnValueOnce(new Promise((r) => (resolve = r)));
    panel();
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(api.externalsStatus).not.toHaveBeenCalled();
    await userEvent.click(within(region).getByRole("button", { name: "Show changed files in vendor/lib" }));
    expect(api.externalsStatus).toHaveBeenCalledWith("/work/game/");
    const files = within(region).getByRole("group", { name: "Changed files in vendor/lib" });
    expect(within(files).getByText("Reading files")).toBeInTheDocument();
    const status = {
      externals: [
        { ...lib, files: { staged: ["s.txt"], modified: ["m.txt"], deleted: [], untracked: ["u.txt"], missing: [], conflicts: ["c.txt"] } },
        { ...moved, files: { staged: [], modified: [], deleted: [], untracked: [], missing: [], conflicts: [] } },
      ],
      warnings: [],
    };
    api.externalsStatus.mockResolvedValue(status);
    resolve(status);
    expect(await within(files).findByText("m.txt")).toBeInTheDocument();
    expect(within(files).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["Cc.txt", "As.txt", "Mm.txt", "?u.txt"]);
    await userEvent.click(within(region).getByRole("button", { name: "Show changed files in art/shared" }));
    await waitFor(() => expect(within(region).getByRole("group", { name: "Changed files in art/shared" })).toHaveTextContent("No local changes"));
    await userEvent.click(within(region).getByRole("button", { name: "Show changed files in vendor/lib" }));
    expect(within(region).queryByRole("group", { name: "Changed files in vendor/lib" })).not.toBeInTheDocument();
  });

  it("says so when a copy has no file status, and collapses a copy that went missing", async () => {
    const broken = ext({ path: "vendor/other", commit: "c1", pin: "commit c1", checkedOut: "c1", state: "error", detail: "holds a working copy of org/x" });
    api.externals.mockResolvedValue({ externals: [lib, broken], warnings: [] });
    api.externalsStatus.mockResolvedValue({ externals: [lib, broken], warnings: [] });
    const { rerender } = panel({ refresh: 1 });
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: "Show changed files in vendor/other" }));
    const files = within(region).getByRole("group", { name: "Changed files in vendor/other" });
    expect(await within(files).findByText("No file status for this external")).toBeInTheDocument();
    expect(within(files).queryByText("Reading files")).not.toBeInTheDocument();

    api.externals.mockResolvedValue({ externals: [lib, { ...broken, checkedOut: undefined, state: "missing" }], warnings: [] });
    rerender(<ExternalsView root="/work/game/" parentUrl="" busy={false} notify={notify} refresh={2} onSync={onSync} onOpenRepo={onOpenRepo} />);
    await waitFor(() => expect(within(region).queryByRole("group", { name: "Changed files in vendor/other" })).not.toBeInTheDocument());
  });

  it("keeps bump, force sync and remove out of simple mode, but not add, edit and version", async () => {
    const pinned = ext({ path: "vendor/lib", commit: "c1aaaaaaaaaaaa", branch: "main", pin: "commit c1aaaaaaaa", checkedOut: "c1aaaaaaaaaaaa", state: "modified" });
    api.externals.mockResolvedValue({ externals: [pinned], warnings: [] });
    setMode("simple");
    panel({ edit: true });
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(within(region).getByRole("button", { name: /Sync all/ })).toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: /Bump/ })).not.toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: /^Force sync/ })).not.toBeInTheDocument();
    expect(within(region).queryByRole("button", { name: /^Remove/ })).not.toBeInTheDocument();
    expect(within(region).getByRole("button", { name: /^Add/ })).toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Edit vendor/lib" })).toBeInTheDocument();
    expect(within(region).getByRole("button", { name: "Change the version of vendor/lib" })).toBeInTheDocument();
  });

  it("re-reads the files when the list changes or a row is opened, not on every poll", async () => {
    api.externalsStatus.mockResolvedValue({ externals: [lib, moved], warnings: [] });
    const props = { root: "/work/game/", parentUrl: "", busy: false, notify, onSync, onOpenRepo };
    const { rerender } = renderWithProviders(<ExternalsView {...props} refresh={1} />);
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: "Show changed files in vendor/lib" }));
    await waitFor(() => expect(api.externalsStatus).toHaveBeenCalledTimes(1));

    // A poll with an unchanged list re-reads only the list.
    rerender(<ExternalsView {...props} refresh={2} />);
    await waitFor(() => expect(api.externals).toHaveBeenCalledTimes(2));
    rerender(<ExternalsView {...props} refresh={3} />);
    await waitFor(() => expect(api.externals).toHaveBeenCalledTimes(3));
    expect(api.externalsStatus).toHaveBeenCalledTimes(1);

    // A changed list re-reads the files too.
    api.externals.mockResolvedValue({ externals: [{ ...lib, state: "modified" }, moved, missing], warnings: [] });
    rerender(<ExternalsView {...props} refresh={4} />);
    await waitFor(() => expect(api.externalsStatus).toHaveBeenCalledTimes(2));

    // Opening another row reads them afresh; closing one does not.
    await userEvent.click(within(region).getByRole("button", { name: "Show changed files in art/shared" }));
    await waitFor(() => expect(api.externalsStatus).toHaveBeenCalledTimes(3));
    await userEvent.click(within(region).getByRole("button", { name: "Show changed files in art/shared" }));
    expect(api.externalsStatus).toHaveBeenCalledTimes(3);
  });

  it("reports a failed file status", async () => {
    api.externalsStatus.mockRejectedValueOnce(new Error("locked"));
    panel();
    const region = await screen.findByRole("region", { name: "Externals" });
    await userEvent.click(within(region).getByRole("button", { name: "Show changed files in vendor/lib" }));
    expect(await within(region).findByText("Could not read the files: locked")).toBeInTheDocument();
  });
});

describe("external helpers", () => {
  it("labels states and decides the actions", () => {
    for (const [state, label] of [
      ["ok", "ok"],
      ["missing", "missing"],
      ["moved", "moved"],
      ["modified", "modified"],
      ["not pinned", "not pinned"],
      ["optional", "optional"],
      ["out of date", "out of date"],
      ["outside sparse", "outside sparse"],
      ["no access", "no access"],
      ["error", "error"],
      ["strange", "strange"],
    ])
      expect(stateLabel(state)).toBe(label);
    expect(canOpen(ext({ checkedOut: "c1", state: "modified" }))).toBe(true);
    expect(canOpen(ext({ checkedOut: "c1", state: "no access" }))).toBe(false);
    expect(canOpen(ext({ state: "ok" }))).toBe(false);
    expect(canPin(ext({ checkedOut: "c1", commit: "c1" }))).toBe(false);
    expect(canPin(ext({ checkedOut: "c2", commit: "c1", state: "moved" }))).toBe(true);
    expect(canPin(ext({ checkedOut: "c2", float: true, state: "ok" }))).toBe(true);
    expect(externalRoot("/work/game/", "vendor/lib")).toBe("/work/game/vendor/lib");
    expect(externalRoot("C:\\work\\game", "lib")).toBe("C:\\work\\game/lib");
    expect(externalRoot("C:\\work\\game\\//", "lib")).toBe("C:\\work\\game/lib");
    expect(externalRoot("/", "lib")).toBe("/lib");
  });

  it("decides bump and force, lists files and describes removals", () => {
    expect(canBump(ext({ branch: "main", commit: "c1" }))).toBe(true);
    expect(canBump(ext({ branch: "main", float: true }))).toBe(false);
    expect(canBump(ext({ tag: "v1", commit: "c1" }))).toBe(false);
    expect(canForce(ext({ checkedOut: "c1", state: "moved" }))).toBe(true);
    expect(canForce(ext({ checkedOut: "c1", state: "ok" }))).toBe(false);
    expect(canForce(ext({ state: "modified" }))).toBe(false);
    expect(fileRows({ staged: [], modified: [], deleted: ["d"], untracked: [], missing: ["x"], conflicts: [] })).toEqual([
      { code: "D", path: "d" },
      { code: "!", path: "x" },
    ]);
    expect(describeRemove({ path: "", action: "kept" }, "lib")).toBe("lib removed from .nipaexternals; its files were kept on disk.");
    expect(describeRemove({ path: "lib", action: "removed" }, "x")).toBe("lib removed. Push to share the new .nipaexternals.");
  });
});
