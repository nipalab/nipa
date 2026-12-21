import { Activity, Boxes, FileDiff, Folders, GitMerge, GitPullRequest, History, Info, Lock, Tags } from "lucide-react";
import { translate } from "@/i18n";

export type TabId = "files" | "changes" | "conflicts" | "history" | "externals" | "branches" | "mrs" | "locks" | "activity" | "details";

export const tabs: { id: TabId; label: string; Icon: typeof FileDiff }[] = [
  { id: "files", label: translate("tabs.files"), Icon: Folders },
  { id: "changes", label: translate("tabs.changes"), Icon: FileDiff },
  { id: "conflicts", label: translate("tabs.conflicts"), Icon: GitMerge },
  { id: "history", label: translate("tabs.history"), Icon: History },
  { id: "externals", label: translate("tabs.externals"), Icon: Boxes },
  { id: "branches", label: translate("tabs.branchesTags"), Icon: Tags },
  { id: "mrs", label: translate("tabs.mergeRequests"), Icon: GitPullRequest },
  { id: "locks", label: translate("tabs.locks"), Icon: Lock },
  { id: "activity", label: translate("tabs.activity"), Icon: Activity },
  { id: "details", label: translate("tabs.details"), Icon: Info },
];

// hasOpenConflicts tells whether the Conflicts tab is shown: a merge or
// revert is waiting with conflicted files.
export const hasOpenConflicts = (changes?: { pending?: string; conflicts: string[] }): boolean => !!changes?.pending && changes.conflicts.length > 0;

// visibleTabs is the tab strip in order; Mod+1–9 index into it.
// Simple mode keeps the tabs an artist or designer needs day to day; the
// Externals tab is in every mode.
export const simpleTabIds: TabId[] = ["files", "changes", "locks", "history", "externals"];

export const visibleTabs = (conflicts: boolean, simple = false) =>
  tabs.filter((t) => (t.id === "conflicts" ? conflicts : !simple || simpleTabIds.includes(t.id)));

// RepoAction is something a palette or shortcut asks the repository view to
// do; target names the branch or tag for switch and checkout-tag, and the
// issue key for issue-branch.
export type RepoAction = "update" | "focus-message" | "switch" | "checkout-tag" | "new-mr" | "lock" | "refresh" | "issue-branch";

// Intent asks the view to show a tab (and a merge request, commit or file)
// or to run an action; seq changes for every request so the same target can
// be opened twice.
export type Intent = { tab: string; number?: number; commit?: string; path?: string; branch?: string; action?: RepoAction; target?: string; seq: number };
