import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { FileDiff } from "@/api/desktop";
import { MAX_HIGHLIGHT_LINE_CHARS } from "@/lib/highlight";
import { renderWithProviders } from "@/test/render";
import { TextDiff, type DiffLayout } from "./TextDiff";

const diff = (text: string): FileDiff => ({
  path: "index.html",
  status: "added",
  kind: "text",
  old: null,
  new: { path: "index.html", mode: 420, size: text.length, binary: false, hash: "" },
  additions: 1,
  deletions: 0,
  hunks: [{ oldStart: 0, oldLines: 0, newStart: 1, newLines: 1, lines: [{ kind: "added", old: 0, new: 1, text }] }],
});

const show = (text: string, layout: DiffLayout = "unified") =>
  renderWithProviders(<TextDiff diff={diff(text)} layout={layout} />);

describe("TextDiff", () => {
  it("highlights markup of short lines", () => {
    const { container } = show('<div class="x">hi</div>');
    expect(screen.getByRole("table", { name: "Diff of index.html" })).toBeInTheDocument();
    expect(container.querySelector(".hljs-tag")).not.toBeNull();
    expect(container.querySelector(".break-all")).not.toBeNull();
    expect(container.querySelector(".whitespace-pre")).toBeNull();
  });

  it("renders a very long line as escaped plain text without wrapping", () => {
    const text = `<span data-x="${"a".repeat(MAX_HIGHLIGHT_LINE_CHARS)}">`;
    const { container } = show(text);
    expect(container.querySelector(".hljs-tag")).toBeNull();
    expect(container.querySelector(".whitespace-pre")).not.toBeNull();
    expect(container.querySelector(".break-all")).toBeNull();
    expect(container.textContent).toContain(`<span data-x="${"a".repeat(MAX_HIGHLIGHT_LINE_CHARS)}">`);
    expect(container.textContent).not.toContain("&lt;span");
  });

  it("keeps long lines in split layout inside their own scrollable half", () => {
    const text = "b".repeat(MAX_HIGHLIGHT_LINE_CHARS + 1);
    const { container } = show(text, "split");
    expect(container.querySelector(".overflow-x-auto .whitespace-pre")).not.toBeNull();
    expect(container.textContent).toContain(text);
  });

  it("does not re-highlight when only the layout state rerenders", async () => {
    const highlight = await import("@/lib/highlight");
    const spy = vi.spyOn(highlight, "highlightLine");
    const file = diff("<b>hi</b>");
    const { rerender } = renderWithProviders(<TextDiff diff={file} layout="unified" />);
    expect(spy).toHaveBeenCalledTimes(1);
    act(() => {
      rerender(<TextDiff diff={file} layout="unified" />);
    });
    expect(spy).toHaveBeenCalledTimes(1);
    spy.mockRestore();
  });
});

describe("discarding lines", () => {
  const change = (lines: NonNullable<NonNullable<FileDiff["hunks"]>[number]["lines"]>): FileDiff => ({
    ...diff(""),
    status: "modified",
    hunks: [{ oldStart: 1, oldLines: 3, newStart: 1, newLines: 3, lines }],
  });
  const block = change([
    { kind: "context", old: 1, new: 1, text: "a" },
    { kind: "removed", old: 2, new: 0, text: "x: 1" },
    { kind: "removed", old: 3, new: 0, text: "y: 2" },
    { kind: "added", old: 0, new: 2, text: "x: 10" },
    { kind: "added", old: 0, new: 3, text: "y: 20" },
  ]);

  for (const layout of ["unified", "split"] as const) {
    it(`discards one line or the whole block (${layout})`, async () => {
      const run = vi.fn();
      renderWithProviders(<TextDiff diff={block} layout={layout} tools={{ discard: { run } }} />);
      await userEvent.click(screen.getAllByRole("button", { name: "Discard only the change on line 3" })[0]);
      expect(run).toHaveBeenLastCalledWith({ oldLines: [3], newLines: [3] });
      await userEvent.click(screen.getAllByRole("button", { name: "Discard the block of changes at line 2" })[0]);
      expect(run).toHaveBeenLastCalledWith({ oldLines: [2, 3], newLines: [2, 3] });
      expect(screen.queryByRole("button", { name: /line 1$/ })).not.toBeInTheDocument();
    });
  }

  it("offers a removed line on the old side of the split layout", async () => {
    const run = vi.fn();
    renderWithProviders(<TextDiff diff={change([{ kind: "removed", old: 5, new: 0, text: "gone" }])} layout="split" tools={{ discard: { run } }} />);
    await userEvent.click(screen.getByRole("button", { name: "Discard the change on line 5" }));
    expect(run).toHaveBeenCalledWith({ oldLines: [5], newLines: [] });
  });

  it("says it discards the block when its lines do not pair up", async () => {
    const run = vi.fn();
    const uneven = change([
      { kind: "removed", old: 1, new: 0, text: "a" },
      { kind: "added", old: 0, new: 1, text: "b" },
      { kind: "added", old: 0, new: 2, text: "c" },
    ]);
    renderWithProviders(<TextDiff diff={uneven} layout="unified" tools={{ discard: { run } }} />);
    expect(screen.queryByRole("button", { name: /Discard (only )?the change/ })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Discard the block of changes at line 2" }));
    expect(run).toHaveBeenCalledWith({ oldLines: [1], newLines: [1, 2] });
  });

  it("is disabled while busy and absent in read-only diffs", () => {
    const { unmount } = renderWithProviders(<TextDiff diff={block} layout="split" tools={{ discard: { run: vi.fn(), disabled: true } }} />);
    for (const b of screen.getAllByRole("button", { name: /Discard/ })) expect(b).toBeDisabled();
    unmount();
    renderWithProviders(<TextDiff diff={block} layout="split" />);
    expect(screen.queryByRole("button", { name: /Discard/ })).not.toBeInTheDocument();
  });
});
