import { act, screen } from "@testing-library/react";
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
