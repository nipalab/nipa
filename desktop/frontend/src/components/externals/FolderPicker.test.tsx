import { useState } from "react";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { RemoteListing } from "@/api/desktop";
import { renderWithProviders } from "@/test/render";
import { FolderPicker } from "./FolderPicker";

const tree: Record<string, RemoteListing> = {
  "": { dirs: [{ name: "src", path: "src" }, { name: "docs", path: "docs" }], files: 1, fileBytes: 1 },
  src: { dirs: [{ name: "core", path: "src/core" }], files: 0, fileBytes: 0 },
  "src/core": { dirs: [], files: 2, fileBytes: 2 },
};

function Harness({ load, initial = "" }: { load: (p: string) => Promise<RemoteListing>; initial?: string }) {
  const [value, setValue] = useState(initial);
  return (
    <>
      <FolderPicker load={load} cacheKey={["k"]} value={value} onChange={setValue} />
      <output aria-label="chosen">{value}</output>
    </>
  );
}

describe("FolderPicker", () => {
  it("browses one level at a time and picks one folder", async () => {
    const load = vi.fn(async (p: string) => tree[p]);
    renderWithProviders(<Harness load={load} />);
    expect(screen.getByText("Loading…")).toBeInTheDocument();
    expect(await screen.findByRole("radio", { name: "src" })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "The whole project" })).toBeChecked();
    expect(load).toHaveBeenCalledTimes(1);

    await userEvent.click(screen.getByRole("button", { name: "Expand src" }));
    await userEvent.click(await screen.findByRole("radio", { name: "src/core" }));
    expect(screen.getByLabelText("chosen")).toHaveTextContent("src/core");
    await userEvent.click(screen.getByRole("button", { name: "Expand src/core" }));
    expect(await screen.findByText("No subfolders")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Collapse src" }));
    expect(screen.queryByRole("radio", { name: "src/core" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("radio", { name: "The whole project" }));
    expect(screen.getByLabelText("chosen")).toBeEmptyDOMElement();
  });

  it("opens the folders on the way to the chosen one and shows load errors", async () => {
    const load = vi.fn(async (p: string) => {
      if (p === "docs") throw new Error("no permission");
      return tree[p];
    });
    renderWithProviders(<Harness load={load} initial="src/core" />);
    expect(await screen.findByRole("radio", { name: "src/core" })).toBeChecked();
    await userEvent.click(screen.getByRole("button", { name: "Expand docs" }));
    await waitFor(() => expect(screen.getByText("no permission")).toBeInTheDocument());
  });
});
