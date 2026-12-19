import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { FileDiff, SvgSide } from "@/api/desktop";
import { readSetting } from "@/lib/settings";
import { setSvgView, SVG_BACKGROUND_KEY, writeSvgBackground } from "@/lib/svg";
import { renderWithProviders } from "@/test/render";

const api = vi.hoisted(() => ({ svgDiff: vi.fn(), blame: vi.fn() }));
vi.mock("@/api/desktop", () => ({ desktop: api }));

import { DiffViewer, viewerFor } from "./DiffViewer";
import { SvgCompareView, SvgDiff } from "./SvgDiff";

const OLD = `<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20"><rect width="40" height="20"/></svg>`;
const NEW = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 80 40"><circle r="4"/></svg>`;

const side = (over: Partial<SvgSide> = {}): SvgSide => ({ path: "ui/logo.svg", size: OLD.length, text: OLD, width: "40", height: "20", viewBox: null, ...over });

const diff = (over: Partial<FileDiff> = {}): FileDiff => ({
  path: "ui/logo.svg",
  status: "modified",
  kind: "text",
  old: { path: "ui/logo.svg", mode: 420, size: 100, binary: false, hash: "a" },
  new: { path: "ui/logo.svg", mode: 420, size: 120, binary: false, hash: "b" },
  additions: 1,
  deletions: 1,
  hunks: [
    {
      oldStart: 1,
      oldLines: 1,
      newStart: 1,
      newLines: 1,
      lines: [
        { kind: "removed", old: 1, new: 0, text: "<rect-line/>" },
        { kind: "added", old: 0, new: 1, text: "<circle-line/>" },
      ],
    },
  ],
  ...over,
});

const created: string[] = [];
const revoked: string[] = [];

beforeEach(() => {
  created.length = 0;
  revoked.length = 0;
  Object.assign(URL, {
    createObjectURL: vi.fn(() => {
      created.push(`blob:${created.length + 1}`);
      return created[created.length - 1];
    }),
    revokeObjectURL: vi.fn((u: string) => revoked.push(u)),
  });
});

afterEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  act(() => setSvgView("preview"));
  writeSvgBackground("checker");
});

const show = (d: FileDiff = diff()) => renderWithProviders(<DiffViewer root="/r" diff={d} layout="unified" onLayout={vi.fn()} />);

describe("viewerFor", () => {
  it("routes SVG files with content to the SVG viewer", () => {
    expect(viewerFor(diff())).toBe(SvgDiff);
    expect(viewerFor(diff({ status: "added", old: null }))).toBe(SvgDiff);
    expect(viewerFor(diff({ hunksOmitted: true }))).toBe(SvgDiff);
    expect(viewerFor(diff({ path: "ui/logo.txt" }))).not.toBe(SvgDiff);
    expect(viewerFor(diff({ old: { path: "a", mode: 420, size: 0, binary: false, hash: "" }, new: { path: "a", mode: 420, size: 0, binary: false, hash: "" } }))).not.toBe(SvgDiff);
    expect(viewerFor(diff({ contentUnavailable: true }))).not.toBe(SvgDiff);
  });
});

describe("SvgDiff", () => {
  it("opens on the rendered preview of both versions through blob images", async () => {
    api.svgDiff.mockResolvedValue({ old: side(), new: side({ text: NEW, width: "", height: "", viewBox: { minX: 0, minY: 0, width: 80, height: 40 } }) });
    const { container, unmount } = show();
    const before = await screen.findByRole("img", { name: "Before" });
    const after = screen.getByRole("img", { name: "After" });
    expect(api.svgDiff).toHaveBeenCalledWith("/r", { source: "snapshot", path: "ui/logo.svg" }, { source: "working", path: "ui/logo.svg" });
    expect(before.getAttribute("src")).toMatch(/^blob:/);
    expect(after.getAttribute("src")).toMatch(/^blob:/);
    expect(container.querySelector('circle[r="4"], rect[width="40"]')).toBeNull();
    expect(screen.getByRole("button", { name: "Preview" })).toHaveAttribute("aria-pressed", "true");
    const table = screen.getByRole("table", { name: "SVG details" });
    expect(within(table).getAllByText("40 × 20")).toHaveLength(2);
    expect(within(table).getByText("80 × 40")).toBeInTheDocument();
    expect(within(table).getByText("0 0 80 40")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Diff layout" })).not.toBeInTheDocument();
    unmount();
    expect(revoked.sort()).toEqual([...created].sort());
  });

  it("switches compare modes, background and zoom", async () => {
    api.svgDiff.mockResolvedValue({ old: side(), new: side({ text: NEW }) });
    show();
    await screen.findByRole("img", { name: "Before" });
    await userEvent.click(screen.getByRole("button", { name: "Swipe" }));
    expect(localStorage.getItem("nipa.svgMode")).toBe("swipe");
    fireEvent.change(screen.getByLabelText("Swipe position"), { target: { value: "30" } });
    expect(screen.getByRole("img", { name: "After" }).parentElement!.style.clipPath).toBe("inset(0 0 0 30%)");
    await userEvent.click(screen.getByRole("button", { name: "Onion skin" }));
    fireEvent.change(screen.getByLabelText("After opacity"), { target: { value: "20" } });
    expect(screen.getByRole("img", { name: "After" }).parentElement!.style.opacity).toBe("0.2");
    await userEvent.click(screen.getByRole("button", { name: "Side by side" }));
    expect(screen.getAllByTestId("image-pane")).toHaveLength(2);

    await userEvent.click(screen.getByRole("button", { name: "Light" }));
    expect(screen.getAllByTestId("image-pane")[0]).toHaveClass("bg-white");
    expect(readSetting(SVG_BACKGROUND_KEY)).toBe("light");
    await userEvent.click(screen.getByRole("button", { name: "Dark" }));
    expect(screen.getAllByTestId("image-pane")[0]).toHaveClass("bg-black");
    await userEvent.click(screen.getByRole("button", { name: "Checkerboard" }));
    expect(screen.getAllByTestId("image-pane")[0]).toHaveClass("checkerboard");

    await userEvent.click(screen.getByRole("button", { name: "Actual size" }));
    expect(screen.getByLabelText("Zoom level")).toHaveTextContent("100%");
    await userEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    expect(screen.getByLabelText("Zoom level")).not.toHaveTextContent("100%");
    await userEvent.click(screen.getByRole("button", { name: "Fit" }));
    expect(screen.getByRole("button", { name: "Fit" })).toHaveAttribute("aria-pressed", "true");
  });

  it("restores the stored compare mode", async () => {
    localStorage.setItem("nipa.svgMode", "onion");
    api.svgDiff.mockResolvedValue({ old: side(), new: side({ text: NEW }) });
    show();
    expect(await screen.findByLabelText("After opacity")).toBeInTheDocument();
  });

  it("shows a single side for added and deleted files", async () => {
    api.svgDiff.mockResolvedValue({ old: null, new: side({ text: NEW }) });
    show(diff({ status: "added", old: null }));
    expect(await screen.findByText("Added")).toBeInTheDocument();
    expect(api.svgDiff).toHaveBeenCalledWith("/r", null, { source: "working", path: "ui/logo.svg" });
    expect(screen.queryByRole("group", { name: "Compare mode" })).not.toBeInTheDocument();
  });

  it("notes unreadable and oversized sides", () => {
    renderWithProviders(<SvgCompareView compare={{ old: side({ text: "", tooLarge: true, error: "the SVG is too large to preview", size: 9 << 20 }), new: null }} />);
    expect(screen.getByText("Deleted")).toBeInTheDocument();
    expect(screen.getByText("Too large to preview")).toBeInTheDocument();
    expect(screen.getByText("Before: the SVG is too large to preview")).toBeInTheDocument();
    expect(screen.getByText(/^9(\.0)? MB$/)).toBeInTheDocument();
  });

  it("renders a side with a parse error and says why", () => {
    renderWithProviders(<SvgCompareView compare={{ old: side(), new: side({ text: "<html/>", error: "the root element is <html>, not <svg>", width: "", height: "" }) }} />);
    expect(screen.getByRole("img", { name: "After" })).toBeInTheDocument();
    expect(screen.getByText("After: the root element is <html>, not <svg>")).toBeInTheDocument();
    expect(screen.getByText("— × —")).toBeInTheDocument();
  });

  it("shows an empty side without an image", () => {
    renderWithProviders(<SvgCompareView compare={{ old: null, new: side({ text: "" }) }} />);
    expect(screen.getByText("Nothing to show")).toBeInTheDocument();
  });

  it("reports a failed read and an empty answer, keeping the source a click away", async () => {
    api.svgDiff.mockRejectedValueOnce(new Error("daemon down"));
    const { unmount } = show();
    expect(await screen.findByText("The SVG could not be read: daemon down")).toBeInTheDocument();
    unmount();
    api.svgDiff.mockResolvedValueOnce(null);
    show();
    expect(await screen.findByText("There is no preview for this SVG.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Source" }));
    expect(document.body.textContent).toContain("<circle-line/>");
  });

  it("shows the source diff with the text tools", async () => {
    api.svgDiff.mockResolvedValue({ old: side(), new: side({ text: NEW }) });
    show();
    await screen.findByRole("img", { name: "Before" });
    await userEvent.click(screen.getByRole("button", { name: "Source" }));
    expect(screen.getByRole("button", { name: "Source" })).toHaveAttribute("aria-pressed", "true");
    expect(document.body.textContent).toContain("<rect-line/>");
    expect(screen.getByRole("group", { name: "Diff layout" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Blame/ })).toBeInTheDocument();
    expect(screen.queryByRole("img", { name: "Before" })).not.toBeInTheDocument();
    expect(readSetting("nipa.svgView")).toBe("source");
    await userEvent.click(screen.getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(screen.getByRole("img", { name: "Before" })).toBeInTheDocument());
  });

  it("explains a source that is too large to diff", async () => {
    act(() => setSvgView("source"));
    show(diff({ hunksOmitted: true, hunks: null }));
    expect(screen.getByText("This diff is too large to show")).toBeInTheDocument();
    expect(api.svgDiff).not.toHaveBeenCalled();
  });
});
