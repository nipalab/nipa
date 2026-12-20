import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { ChangeSet, FileChange } from "@/api/desktop";
import { renderWithProviders } from "@/test/render";
import { buildRows, FileList, stickyHeader } from "./FileList";

const file = (path: string): FileChange => ({ path, status: "modified", kind: "text" }) as FileChange;

const changes = (staged: number, unstaged: number): ChangeSet =>
  ({
    staged: Array.from({ length: staged }, (_, i) => file(`staged/${i}.txt`)),
    unstaged: Array.from({ length: unstaged }, (_, i) => file(`work/${i}.txt`)),
  }) as ChangeSet;

const list = (set: ChangeSet, over: Partial<Parameters<typeof FileList>[0]> = {}) => {
  const props = { onSelect: vi.fn(), onStage: vi.fn(), onUnstage: vi.fn(), onDiscard: vi.fn(), ...over };
  renderWithProviders(<FileList changes={set} selected={null} busy={false} {...props} />);
  return props;
};

describe("stickyHeader", () => {
  it("picks the last header at or before the first visible row", () => {
    expect(stickyHeader([0, 5], 0)).toBe(0);
    expect(stickyHeader([0, 5], 4)).toBe(0);
    expect(stickyHeader([0, 5], 5)).toBe(5);
    expect(stickyHeader([0, 5], 40)).toBe(5);
    expect(stickyHeader([], 3)).toBe(-1);
  });
});

describe("FileList", () => {
  it("builds a header per non-empty section", () => {
    const rows = buildRows(changes(2, 0));
    expect(rows.map((r) => r.type)).toEqual(["header", "file", "file"]);
  });

  it("pins the staged header while its files scroll", () => {
    list(changes(200, 3));
    const header = screen.getByRole("button", { name: "Unstage all" }).closest("[data-pinned]");
    expect(header).not.toBeNull();
    expect((header as HTMLElement).style.position).toBe("sticky");
  });

  it("keeps the pinned header after scrolling far down", () => {
    list(changes(200, 3));
    const box = screen.getByRole("listbox");
    box.scrollTop = 28 * 150;
    fireEvent.scroll(box);
    const header = screen.getByRole("button", { name: "Unstage all" }).closest("[data-pinned]");
    expect(header).not.toBeNull();
  });

  it("stages and unstages whole sections", async () => {
    const props = list(changes(1, 2));
    await userEvent.click(screen.getByRole("button", { name: "Stage all" }));
    expect(props.onStage).toHaveBeenCalledWith(["work/0.txt", "work/1.txt"]);
    await userEvent.click(screen.getByRole("button", { name: "Unstage all" }));
    expect(props.onUnstage).toHaveBeenCalledWith(["staged/0.txt"]);
  });
});

describe("FileList tree", () => {
  const tree: ChangeSet = {
    staged: [file("src/game/player.go")],
    unstaged: [file("art/ui/icon.png"), file("art/hero.png"), file("notes.txt")],
  } as ChangeSet;

  const treeList = (over: Partial<Parameters<typeof FileList>[0]> = {}) => list(tree, { mode: "tree", onToggleFolder: vi.fn(), ...over });
  const option = (path: string) => screen.getByRole("option", { name: new RegExp(path.split("/").pop()!.replace(".", "\\.")) });

  it("renders folders with counts and indented files without the folder text", () => {
    treeList();
    expect(screen.getByRole("button", { name: "Collapse src/game" })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: "Collapse art" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Collapse ui" })).toBeInTheDocument();
    const hero = screen.getByTitle("art/hero.png");
    expect(hero.textContent).not.toContain("art");
    expect(hero.style.paddingLeft).toBe("46px");
    expect(screen.getByTitle("notes.txt").style.paddingLeft).toBe("34px");
    expect(screen.getByTitle("art").textContent).toContain("2");
  });

  it("keeps the folder text in list mode", () => {
    list(tree);
    expect(screen.getByTitle("art/hero.png").textContent).toContain("art");
    expect(screen.queryByRole("button", { name: /Collapse/ })).toBeNull();
  });

  it("stages and unstages every file of a folder", async () => {
    const props = treeList();
    await userEvent.click(screen.getByRole("checkbox", { name: "Stage everything in art" }));
    expect(props.onStage).toHaveBeenCalledWith(["art/ui/icon.png", "art/hero.png"]);
    const staged = screen.getByRole("checkbox", { name: "Unstage everything in src/game" });
    expect(staged).toBeChecked();
    await userEvent.click(staged);
    expect(props.onUnstage).toHaveBeenCalledWith(["src/game/player.go"]);
    expect(props.onToggleFolder).not.toHaveBeenCalled();
  });

  it("disables folder checkboxes while busy", () => {
    renderWithProviders(<FileList changes={tree} selected={null} busy mode="tree" onSelect={vi.fn()} onStage={vi.fn()} onUnstage={vi.fn()} onDiscard={vi.fn()} />);
    expect(screen.getByRole("checkbox", { name: "Stage everything in art" })).toBeDisabled();
  });

  it("collapses and expands folders from the chevron and the row", async () => {
    const props = treeList({ collapsed: new Set(["u:art"]) });
    expect(screen.queryByTitle("art/hero.png")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Expand art" }));
    expect(props.onToggleFolder).toHaveBeenCalledWith("u:art");
    // The toggle button spans the row, so clicking its label toggles too.
    const row = screen.getByTitle("src/game");
    expect(within(row).getAllByRole("button")).toHaveLength(1);
    await userEvent.click(within(row).getByText("src/game"));
    expect(props.onToggleFolder).toHaveBeenLastCalledWith("s:src/game");
    expect(props.onToggleFolder).toHaveBeenCalledTimes(2);
  });

  it("moves with the arrow keys over files only, in tree order", async () => {
    const onSelect = vi.fn();
    treeList({ selected: { path: "src/game/player.go", staged: true }, onSelect });
    screen.getByRole("listbox").focus();
    await userEvent.keyboard("{ArrowDown}");
    expect(onSelect).toHaveBeenLastCalledWith({ path: "art/ui/icon.png", staged: false });
    await userEvent.keyboard("{ArrowUp}");
    expect(onSelect).toHaveBeenLastCalledWith({ path: "src/game/player.go", staged: true });
    expect(option("player.go")).toHaveAttribute("aria-selected", "true");
  });

  it("keeps arrow-key navigation while a folder toggle has focus", async () => {
    const onSelect = vi.fn();
    const props = treeList({ selected: { path: "src/game/player.go", staged: true }, onSelect });
    screen.getByRole("button", { name: "Collapse art" }).focus();
    await userEvent.keyboard("{ArrowDown}");
    expect(onSelect).toHaveBeenLastCalledWith({ path: "art/ui/icon.png", staged: false });
    expect(props.onToggleFolder).not.toHaveBeenCalled();
  });

  it("moves past a collapsed folder from a file it hides", async () => {
    const onSelect = vi.fn();
    treeList({ selected: { path: "art/hero.png", staged: false }, collapsed: new Set(["u:art"]), onSelect });
    screen.getByRole("listbox").focus();
    await userEvent.keyboard("{ArrowDown}");
    expect(onSelect).toHaveBeenLastCalledWith({ path: "notes.txt", staged: false });
  });

  it("collapses the selected file's folder with Left and opens it with Right", async () => {
    const onToggleFolder = vi.fn();
    const { unmount } = renderWithProviders(
      <FileList changes={tree} selected={{ path: "art/hero.png", staged: false }} busy={false} mode="tree" onToggleFolder={onToggleFolder} onSelect={vi.fn()} onStage={vi.fn()} onUnstage={vi.fn()} onDiscard={vi.fn()} />,
    );
    screen.getByRole("listbox").focus();
    await userEvent.keyboard("{ArrowLeft}");
    expect(onToggleFolder).toHaveBeenLastCalledWith("u:art");
    await userEvent.keyboard("{ArrowRight}");
    expect(onToggleFolder).toHaveBeenCalledTimes(1);
    unmount();

    renderWithProviders(
      <FileList changes={tree} selected={{ path: "art/hero.png", staged: false }} busy={false} mode="tree" collapsed={new Set(["u:art"])} onToggleFolder={onToggleFolder} onSelect={vi.fn()} onStage={vi.fn()} onUnstage={vi.fn()} onDiscard={vi.fn()} />,
    );
    screen.getByRole("listbox").focus();
    await userEvent.keyboard("{ArrowRight}");
    expect(onToggleFolder).toHaveBeenLastCalledWith("u:art");
    await userEvent.keyboard("{ArrowLeft}");
    expect(onToggleFolder).toHaveBeenCalledTimes(2);
  });

  it("ignores Left and Right without a selection or in list mode", async () => {
    const onToggleFolder = vi.fn();
    treeList({ onToggleFolder });
    screen.getByRole("listbox").focus();
    await userEvent.keyboard("{ArrowLeft}{ArrowRight}");
    expect(onToggleFolder).not.toHaveBeenCalled();
  });

  it("pins section headers in tree mode", () => {
    list({ staged: Array.from({ length: 200 }, (_, i) => file(`dir${i % 3}/${i}.txt`)), unstaged: [file("a.txt")] } as ChangeSet, { mode: "tree" });
    const box = screen.getByRole("listbox");
    box.scrollTop = 28 * 150;
    fireEvent.scroll(box);
    const header = screen.getByRole("button", { name: "Unstage all" }).closest("[data-pinned]");
    expect(header).not.toBeNull();
  });
});

describe("FileList ignore menu", () => {
  const set = {
    staged: [
      { path: "staged/new.txt", status: "added", kind: "text" },
      { path: "staged/mod.txt", status: "modified", kind: "text" },
      { path: "dist/a.js", status: "added", kind: "text" },
    ],
    unstaged: [
      { path: "new.log", status: "untracked", kind: "text" },
      { path: "edit.txt", status: "modified", kind: "text" },
      { path: "logs/a.txt", status: "untracked", kind: "text" },
      { path: "logs/keep.txt", status: "modified", kind: "text" },
    ],
  } as ChangeSet;

  it("offers shared and local ignore on an untracked file", async () => {
    const onIgnore = vi.fn();
    list(set, { onIgnore });
    fireEvent.contextMenu(screen.getByTitle("new.log"), { clientX: 20, clientY: 30 });
    const menu = screen.getByRole("menu");
    expect(within(menu).getAllByRole("menuitem").map((m) => m.textContent)).toEqual(["Add to .nipaignore", "Add to .nipa/ignore (local only)"]);
    await userEvent.click(within(menu).getByRole("menuitem", { name: "Add to .nipaignore" }));
    expect(onIgnore).toHaveBeenCalledWith({ path: "new.log", dir: false, local: false, unstage: [] });
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();

    fireEvent.contextMenu(screen.getByTitle("new.log"), { clientX: 20, clientY: 30 });
    await userEvent.click(screen.getByRole("menuitem", { name: "Add to .nipa/ignore (local only)" }));
    expect(onIgnore).toHaveBeenLastCalledWith({ path: "new.log", dir: false, local: true, unstage: [] });
  });

  it("offers ignore and unstage on staged new files only", async () => {
    const onIgnore = vi.fn();
    list(set, { onIgnore });
    fireEvent.contextMenu(screen.getByTitle("staged/new.txt"), { clientX: 1, clientY: 2 });
    expect(screen.getByRole("menu")).toHaveTextContent("Add to .nipaignore and unstage");
    await userEvent.click(screen.getByRole("menuitem", { name: "Add to .nipaignore and unstage" }));
    expect(onIgnore).toHaveBeenCalledWith({ path: "staged/new.txt", dir: false, local: false, unstage: ["staged/new.txt"] });

    fireEvent.contextMenu(screen.getByTitle("staged/mod.txt"), { clientX: 1, clientY: 2 });
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("offers folder ignore in tree mode and unstages staged new files", async () => {
    const onIgnore = vi.fn();
    list(set, { mode: "tree", onIgnore, onToggleFolder: vi.fn() });
    fireEvent.contextMenu(screen.getByTitle("logs"), { clientX: 5, clientY: 6 });
    const menu = screen.getByRole("menu");
    expect(within(menu).getByRole("menuitem", { name: "Add folder to .nipaignore" })).toHaveAttribute("title", "Tracked changes inside stay listed");
    await userEvent.click(within(menu).getByRole("menuitem", { name: "Add folder to .nipa/ignore (local only)" }));
    expect(onIgnore).toHaveBeenCalledWith({ path: "logs", dir: true, local: true, unstage: [] });

    fireEvent.contextMenu(screen.getByTitle("dist"), { clientX: 5, clientY: 6 });
    await userEvent.click(screen.getByRole("menuitem", { name: "Add folder to .nipaignore and unstage" }));
    expect(onIgnore).toHaveBeenLastCalledWith({ path: "dist", dir: true, local: false, unstage: ["dist/a.js"] });
  });

  it("hides the ignore actions for tracked edits and ignore files", () => {
    list(set, { onIgnore: vi.fn() });
    fireEvent.contextMenu(screen.getByTitle("edit.txt"), { clientX: 1, clientY: 1 });
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });
});
