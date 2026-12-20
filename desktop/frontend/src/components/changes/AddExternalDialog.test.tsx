import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderWithProviders } from "@/test/render";
import { AddExternalDialog, emptyForm, formReady, splitSparse, toNewExternal } from "./AddExternalDialog";

describe("add external form", () => {
  it("needs a path, a URL and the version its kind asks for", () => {
    expect(formReady(emptyForm)).toBe(false);
    const base = { ...emptyForm, path: " lib ", url: "../lib" };
    expect(formReady(base)).toBe(true);
    expect(formReady({ ...base, kind: "branch" })).toBe(false);
    expect(formReady({ ...base, kind: "branch", ref: " " })).toBe(false);
    expect(formReady({ ...base, kind: "branch", ref: "main" })).toBe(true);
    expect(formReady({ ...base, url: " " })).toBe(false);
  });

  it("maps every kind to the add input", () => {
    const base = { ...emptyForm, path: " lib ", url: " ../lib ", ref: " main " };
    expect(toNewExternal(base)).toEqual({ path: "lib", url: "../lib" });
    expect(toNewExternal({ ...base, kind: "branch" })).toEqual({ path: "lib", url: "../lib", branch: "main" });
    expect(toNewExternal({ ...base, kind: "float" })).toEqual({ path: "lib", url: "../lib", branch: "main", float: true });
    expect(toNewExternal({ ...base, kind: "tag" })).toEqual({ path: "lib", url: "../lib", tag: "main" });
    expect(toNewExternal({ ...base, kind: "commit", root: " src ", sparse: ",a, b ,,", optional: true })).toEqual({
      path: "lib",
      url: "../lib",
      commit: "main",
      root: "src",
      sparse: ["a", "b"],
      optional: true,
    });
    expect(splitSparse(" , ")).toEqual([]);
  });

  it("labels the version field by kind and submits a floating branch", async () => {
    const onAdd = vi.fn();
    renderWithProviders(<AddExternalDialog onAdd={onAdd} onCancel={() => {}} />);
    await userEvent.type(screen.getByRole("textbox", { name: "Path in this repository" }), "lib");
    await userEvent.type(screen.getByRole("textbox", { name: "URL" }), "/org/lib");
    for (const [kind, field] of [
      [/Commit/, "Commit id or hash"],
      [/Branch/, "Branch name"],
      [/Follow a branch/, "Branch name"],
    ] as const) {
      await userEvent.click(screen.getByRole("combobox", { name: "Version" }));
      await userEvent.click(screen.getByRole("option", { name: kind }));
      expect(screen.getByRole("textbox", { name: field })).toBeInTheDocument();
    }
    await userEvent.type(screen.getByRole("textbox", { name: "Branch name" }), "dev{Enter}");
    expect(onAdd).toHaveBeenCalledWith({ path: "lib", url: "/org/lib", branch: "dev", float: true });
  });

  it("does not submit while busy", async () => {
    const onAdd = vi.fn();
    renderWithProviders(<AddExternalDialog busy onAdd={onAdd} onCancel={() => {}} />);
    await userEvent.type(screen.getByRole("textbox", { name: "Path in this repository" }), "lib");
    await userEvent.type(screen.getByRole("textbox", { name: "URL" }), "/org/lib");
    expect(screen.getByRole("button", { name: "Add" })).toBeDisabled();
  });
});
