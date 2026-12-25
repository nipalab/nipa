import { act, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { FileDiff, FileSide } from "@/api/desktop";
import { setSvgView } from "@/lib/svg";

vi.mock("@/api/desktop", () => ({ desktop: { svgDiff: vi.fn(() => new Promise(() => {})) } }));

import { renderWithProviders } from "@/test/render";
import { DiffViewer, viewerFor } from "./DiffViewer";
import { SvgDiff } from "./SvgDiff";
import { TextDiff } from "./TextDiff";

const side = (over: Partial<FileSide> = {}): FileSide => ({ path: "a.txt", mode: 420, size: 10, binary: false, hash: "", ...over });

const diff = (over: Partial<FileDiff>): FileDiff => ({
  path: "a.txt",
  status: "modified",
  kind: "text",
  old: side(),
  new: side(),
  additions: 0,
  deletions: 0,
  hunks: [],
  ...over,
});

const show = (d: FileDiff) => renderWithProviders(<DiffViewer root="/r" diff={d} layout="unified" onLayout={vi.fn()} />);

describe("DiffViewer notices", () => {
  it.each([
    [{ contentUnavailable: true }, "Content not available"],
    [{ hunksOmitted: true, old: null, new: side({ size: 5 << 20 }) }, "This diff is too large to show"],
    [{ status: "deleted", new: null }, "File deleted"],
    [{ status: "renamed", oldPath: "b.txt", similarity: 100 }, "File renamed"],
    [{ new: side({ mode: 493 }) }, "File mode changed"],
    [{ hunks: null }, "Empty file"],
    [{ kind: "scene", hunks: null, old: side({ size: 0 }), new: side({ size: 0 }) }, "Empty file"],
  ] as [Partial<FileDiff>, string][])("explains %o", (over, title) => {
    show(diff(over));
    expect(screen.getByText(title)).toBeInTheDocument();
  });

  it("shows renames, sizes and mode changes", () => {
    show(diff({ status: "renamed", oldPath: "b.txt", similarity: 87 }));
    expect(screen.getByText("b.txt")).toBeInTheDocument();
    expect(screen.getByText("87% similar")).toBeInTheDocument();
    expect(screen.getAllByText("10 B")).toHaveLength(2);
  });

  it("marks approximate counts", () => {
    show(diff({ hunksOmitted: true, countsApproximate: true, additions: 12, deletions: 3 }));
    expect(screen.getByText("~+12")).toBeInTheDocument();
    expect(screen.getByText("~−3")).toBeInTheDocument();
    expect(screen.getByTitle(/Estimated: the file is too large to diff/)).toBeInTheDocument();
  });

  it("says when only the line endings changed and keeps the hunks", () => {
    const line = { kind: "added", old: 0, new: 1, text: "same text" };
    show(diff({ lineEndings: "LF -> CRLF", additions: 1, hunks: [{ oldStart: 0, oldLines: 0, newStart: 1, newLines: 1, lines: [line] }] }));
    expect(screen.getByText("Only line endings changed (LF → CRLF)")).toBeInTheDocument();
    expect(screen.getByText("same text")).toBeInTheDocument();
  });

  it("shows exact counts without a marker", () => {
    show(diff({ additions: 2, deletions: 1 }));
    expect(screen.getByText("+2")).toBeInTheDocument();
    expect(screen.getByText("−1")).toBeInTheDocument();
    expect(screen.queryByTitle(/Estimated/)).not.toBeInTheDocument();
  });

  it("describes binary kinds and missing sides", () => {
    show(diff({ kind: "opaque", status: "added", untracked: true, old: null, new: side({ binary: true, size: 2048 }) }));
    expect(screen.getByText("Binary file")).toBeInTheDocument();
    expect(screen.getByText("—")).toBeInTheDocument();
    expect(screen.getByLabelText("New, not tracked yet")).toBeInTheDocument();
  });

  it("falls back for unknown kinds and statuses", () => {
    show(diff({ kind: "mystery", status: "copied", old: side({ binary: true }), new: null }));
    expect(screen.getByText("Binary file")).toBeInTheDocument();
    expect(screen.getByLabelText("copied")).toBeInTheDocument();
  });

  it("omits sizes when both sides are missing", () => {
    show(diff({ kind: "audio", old: null, new: null, contentUnavailable: true }));
    expect(screen.queryByText("Before")).not.toBeInTheDocument();
  });
});

describe("DiffViewer SVG routing", () => {
  const hunks = [{ oldStart: 1, oldLines: 1, newStart: 1, newLines: 1, lines: [{ kind: "added", old: 0, new: 1, text: "<svg/>" }] }];

  it("sends .svg files to the SVG viewer instead of the text diff", () => {
    expect(viewerFor(diff({ path: "logo.svg", hunks }))).toBe(SvgDiff);
    expect(viewerFor(diff({ path: "logo.xml", hunks }))).toBe(TextDiff);
  });

  it("shows the text tools only while the SVG source is shown", () => {
    act(() => setSvgView("source"));
    show(diff({ path: "logo.svg", hunks, additions: 1 }));
    expect(screen.getByRole("group", { name: "Diff layout" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Source" })).toHaveAttribute("aria-pressed", "true");
    act(() => setSvgView("preview"));
    expect(screen.queryByRole("group", { name: "Diff layout" })).not.toBeInTheDocument();
  });
});
