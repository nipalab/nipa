import { describe, expect, it } from "vitest";
import { checkedOutAt, checkedOutAtTitle, detachedLabel, detachedOf, headIsAt, revertBlocked, viewingDetached } from "./detached";

describe("detached head wording", () => {
  it("reads the head from a change set", () => {
    expect(detachedOf(undefined)).toBeUndefined();
    expect(detachedOf({})).toBeUndefined();
    expect(detachedOf({ detached: "v1" })).toEqual({ name: "v1", kind: "tag" });
    expect(detachedOf({ detached: "4fz1k9q2abcdef", detachedKind: "commit" })).toEqual({ name: "4fz1k9q2abcdef", kind: "commit" });
  });

  it("names a tag", () => {
    const tag = { name: "v1.2", kind: "tag" as const };
    expect(detachedLabel(tag)).toBe("v1.2");
    expect(checkedOutAt(tag)).toBe("Checked out at tag v1.2: switch back to a branch to update");
    expect(checkedOutAtTitle(tag, "main")).toBe("Checked out at tag v1.2; the clone's branch is main");
    expect(headIsAt(tag)).toBe("HEAD is at tag v1.2. Switch to a branch to push.");
    expect(viewingDetached(tag)).toBe("Viewing tag v1.2");
    expect(revertBlocked(tag)).toBe("Switch back to a branch to revert (checked out at tag v1.2)");
  });

  it("names a commit by its short id", () => {
    const commit = { name: "4fz1k9q2abcdefgh", kind: "commit" as const };
    expect(detachedLabel(commit)).toBe("4fz1k9q2ab");
    expect(checkedOutAt(commit)).toBe("Checked out at commit 4fz1k9q2ab: switch back to a branch to update");
    expect(checkedOutAtTitle(commit, "main")).toBe("Checked out at commit 4fz1k9q2ab; the clone's branch is main");
    expect(headIsAt(commit)).toBe("HEAD is at commit 4fz1k9q2ab. Switch to a branch to push.");
    expect(viewingDetached(commit)).toBe("Viewing commit 4fz1k9q2ab");
    expect(revertBlocked(commit)).toBe("Switch back to a branch to revert (checked out at commit 4fz1k9q2ab)");
  });
});
