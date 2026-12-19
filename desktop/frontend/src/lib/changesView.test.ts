import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { readSetting, writeSetting } from "@/lib/settings";
import { CHANGES_VIEW_KEY, MR_FILES_VIEW_KEY, readChangesView, readMergeRequestFilesView, setChangesView, setMergeRequestFilesView, toggleChangesView, useChangesView, useMergeRequestFilesView } from "./changesView";

describe("changes view mode", () => {
  it("defaults to the list and ignores unknown values", () => {
    expect(readChangesView()).toBe("list");
    writeSetting(CHANGES_VIEW_KEY, "grid");
    expect(readChangesView()).toBe("list");
  });

  it("stores and toggles the mode and updates subscribers", () => {
    const { result, unmount } = renderHook(() => useChangesView());
    expect(result.current).toBe("list");
    act(() => toggleChangesView());
    expect(result.current).toBe("tree");
    expect(readSetting(CHANGES_VIEW_KEY)).toBe("tree");
    act(() => toggleChangesView());
    expect(result.current).toBe("list");
    act(() => setChangesView("tree"));
    expect(result.current).toBe("tree");
    unmount();
  });

  it("keeps the merge request file list's mode apart, defaulting to the tree", () => {
    expect(readMergeRequestFilesView()).toBe("tree");
    writeSetting(MR_FILES_VIEW_KEY, "grid");
    expect(readMergeRequestFilesView()).toBe("tree");
    const { result, unmount } = renderHook(() => useMergeRequestFilesView());
    act(() => setMergeRequestFilesView("list"));
    expect(result.current).toBe("list");
    expect(readSetting(MR_FILES_VIEW_KEY)).toBe("list");
    expect(readChangesView()).toBe("list");
    unmount();
  });
});
