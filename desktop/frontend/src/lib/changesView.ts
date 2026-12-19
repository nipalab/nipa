import { useSyncExternalStore } from "react";
import { readSetting, writeSetting } from "@/lib/settings";
import type { ChangesViewMode } from "@/lib/changeTree";

// A file list shows its files as a flat list or a folder tree. Each choice is
// global: the Changes tab's is shared by its toggle and the command palette,
// the merge request Files tab keeps its own.
export const CHANGES_VIEW_KEY = "nipa.changesView";
export const MR_FILES_VIEW_KEY = "nipa.mrFilesView";

function viewModeStore(key: string, fallback: ChangesViewMode) {
  const listeners = new Set<() => void>();
  const subscribe = (l: () => void) => {
    listeners.add(l);
    return () => listeners.delete(l);
  };
  const read = (): ChangesViewMode => {
    const v = readSetting(key);
    return v === "tree" || v === "list" ? v : fallback;
  };
  const set = (mode: ChangesViewMode) => {
    writeSetting(key, mode);
    listeners.forEach((l) => l());
  };
  const use = (): ChangesViewMode => useSyncExternalStore(subscribe, read);
  return { read, set, use };
}

const changes = viewModeStore(CHANGES_VIEW_KEY, "list");

export const readChangesView = changes.read;
export const setChangesView = changes.set;
export const toggleChangesView = () => setChangesView(readChangesView() === "tree" ? "list" : "tree");
export const useChangesView = changes.use;

// The merge request file list defaults to the tree.
const mrFiles = viewModeStore(MR_FILES_VIEW_KEY, "tree");

export const readMergeRequestFilesView = mrFiles.read;
export const setMergeRequestFilesView = mrFiles.set;
export const useMergeRequestFilesView = mrFiles.use;
