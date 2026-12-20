import type { DetachedKind } from "@/api/desktop";
import { translate } from "@/i18n";
import { shortId } from "@/lib/history";

// Detached is where a detached HEAD points: a tag (nipa switch --tag) or a
// commit (nipa switch --commit). name is the tag or the full commit id.
export type Detached = { name: string; kind: DetachedKind };

export const detachedOf = (c?: { detached?: string; detachedKind?: DetachedKind }): Detached | undefined =>
  c?.detached ? { name: c.detached, kind: c.detachedKind === "commit" ? "commit" : "tag" } : undefined;

// detachedLabel is the short form shown in badges: the tag name or the
// shortened commit id.
export const detachedLabel = (d: Detached): string => (d.kind === "commit" ? shortId(d.name) : d.name);

const isCommit = (d: Detached) => d.kind === "commit";

export const checkedOutAt = (d: Detached): string =>
  isCommit(d) ? translate("repoView.checkedOutAtCommit", { detached: detachedLabel(d) }) : translate("repoView.checkedOutAtTag", { detached: d.name });

export const checkedOutAtTitle = (d: Detached, branch: string): string =>
  isCommit(d)
    ? translate("repoView.checkedOutAtCommit2", { detached: detachedLabel(d), branch })
    : translate("repoView.checkedOutAtTag2", { detached: d.name, branch });

export const headIsAt = (d: Detached): string =>
  isCommit(d) ? translate("changesView.hEADIsAtCommit", { detached: detachedLabel(d) }) : translate("changesView.hEADIsAtTag", { detached: d.name });

export const viewingDetached = (d: Detached): string =>
  isCommit(d) ? translate("changesView.viewingCommit", { detached: detachedLabel(d) }) : translate("changesView.viewingTag", { detached: d.name });

export const revertBlocked = (d: Detached): string =>
  isCommit(d)
    ? translate("historyView.switchBackToABranchCommit", { detached: detachedLabel(d) })
    : translate("historyView.switchBackToABranch", { detached: d.name });
