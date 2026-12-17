import { useSyncExternalStore } from "react";
import { readSetting, writeSetting } from "@/lib/settings";
import type { ChangesViewMode } from "@/lib/changeTree";

// The Changes tab shows its files as a flat list or a folder tree; the choice
// is global and shared by the view's toggle and the command palette.
export const CHANGES_VIEW_KEY = "nipa.changesView";

const listeners = new Set<() => void>();
const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};

export const readChangesView = (): ChangesViewMode => (readSetting(CHANGES_VIEW_KEY) === "tree" ? "tree" : "list");

export function setChangesView(mode: ChangesViewMode) {
  writeSetting(CHANGES_VIEW_KEY, mode);
  listeners.forEach((l) => l());
}

export const toggleChangesView = () => setChangesView(readChangesView() === "tree" ? "list" : "tree");

export const useChangesView = (): ChangesViewMode => useSyncExternalStore(subscribe, readChangesView);
