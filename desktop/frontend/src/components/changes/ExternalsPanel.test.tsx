import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { External } from "@/api/desktop";
import { readSetting } from "@/lib/utils";
import { renderWithProviders } from "@/test/render";
import { canOpen, canPin, ExternalsPanel, externalRoot, stateLabel } from "./ExternalsPanel";

const api = vi.hoisted(() => ({ externals: vi.fn(), pinExternals: vi.fn(), addRepo: vi.fn() }));
vi.mock("@/api/desktop", () => ({ desktop: api }));

const ext = (over: Partial<External>): External => ({ path: "lib", url: "https://nipa.test/org/lib", pin: "commit c1", sparse: [], state: "ok", ...over });

const lib = ext({ path: "vendor/lib", commit: "c1aaaaaaaaaaaa", pin: "commit c1aaaaaaaa", checkedOut: "c1aaaaaaaaaaaa", state: "ok" });
const moved = ext({ path: "art/shared", commit: "c1", pin: "tag v1", checkedOut: "c9zzzzzzzzzzzz", state: "moved", detail: "checked out at c9" });
const missing = ext({ path: "tools", pin: "", state: "missing" });

const onSync = vi.fn();
const onOpenRepo = vi.fn();
const notify = vi.fn();
const panel = (props: { busy?: boolean; refresh?: number; sync?: boolean } = {}) =>
  renderWithProviders(
    <ExternalsPanel root="/work/game/" busy={props.busy ?? false} notify={notify} refresh={props.refresh} onSync={props.sync === false ? undefined : onSync} onOpenRepo={onOpenRepo} />,
  );

beforeEach(() => {
  vi.resetAllMocks();
  localStorage.clear();
  api.externals.mockResolvedValue({ externals: [lib, moved, missing], warnings: [".nipaexternals has local changes"] });
});

describe("ExternalsPanel", () => {
  it("renders nothing without externals or when the list fails", async () => {
    api.externals.mockResolvedValueOnce({ externals: [], warnings: [] });
    const { container, unmount } = panel();
    await waitFor(() => expect(api.externals).toHaveBeenCalledWith("/work/game/"));
    expect(container).toBeEmptyDOMElement();
    unmount();

    api.externals.mockRejectedValueOnce(new Error("unimplemented"));
    const second = panel();
    await waitFor(() => expect(api.externals).toHaveBeenCalledTimes(2));
    expect(second.container).toBeEmptyDOMElement();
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

  it("collapses and remembers it, and refreshes when the status is re-read", async () => {
    const { rerender } = panel({ refresh: 1 });
    const region = await screen.findByRole("region", { name: "Externals" });
    expect(api.externals).toHaveBeenCalledTimes(1);
    await userEvent.click(within(region).getByRole("button", { name: /Externals/ }));
    expect(within(region).queryByText("vendor/lib")).not.toBeInTheDocument();
    expect(readSetting("nipa.externals.open")).toBe("closed");
    rerender(<ExternalsPanel root="/work/game/" busy={false} notify={notify} refresh={2} onSync={onSync} />);
    await waitFor(() => expect(api.externals).toHaveBeenCalledTimes(2));
    await userEvent.click(within(region).getByRole("button", { name: /Externals/ }));
    expect(await within(region).findByText("vendor/lib")).toBeInTheDocument();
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
});
