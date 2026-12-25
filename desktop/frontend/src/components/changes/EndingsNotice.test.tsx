import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { EndingsNotice } from "./EndingsNotice";

const report = { mixed: { count: 1, examples: ["a.txt"] }, toLf: { count: 1, examples: ["b.txt"] } };
const staged = (...paths: string[]) => paths.map((path) => ({ path, status: "modified", kind: "text" }));

describe("EndingsNotice", () => {
  it("drops the kinds whose files are not staged any more", () => {
    const props = { report, onSelect: vi.fn(), onDismiss: vi.fn() };
    const { rerender, container } = render(<EndingsNotice {...props} staged={staged("a.txt", "b.txt")} />);
    expect(screen.getByText("1 file mixes LF and CRLF line endings")).toBeInTheDocument();
    expect(screen.getByText("1 file changed line endings from CRLF to LF")).toBeInTheDocument();
    rerender(<EndingsNotice {...props} staged={staged("b.txt")} />);
    expect(screen.queryByText("1 file mixes LF and CRLF line endings")).not.toBeInTheDocument();
    expect(screen.getByText("1 file changed line endings from CRLF to LF")).toBeInTheDocument();
    rerender(<EndingsNotice {...props} staged={[]} />);
    expect(container).toBeEmptyDOMElement();
  });
});
