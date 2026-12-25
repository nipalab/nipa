import { describe, expect, it } from "vitest";
import { withSkipped } from "./skipped";

describe("withSkipped", () => {
  it("keeps the message when nothing was skipped", () => {
    expect(withSkipped("Done")).toBe("Done");
    expect(withSkipped("Done", null)).toBe("Done");
    expect(withSkipped("Done", [])).toBe("Done");
  });

  it("names a few skipped paths and counts the rest", () => {
    expect(withSkipped("Done", ["art/aux.txt"])).toBe("Done. 1 path was skipped because Windows cannot store its name: art/aux.txt");
    expect(withSkipped("Done", ["a:b", "aux/", "con", "nul", "q?"])).toBe("Done. 5 paths were skipped because Windows cannot store their names: a:b, aux/, con (+2)");
  });
});
