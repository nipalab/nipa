import { describe, expect, it } from "vitest";
import { describeEndingsChange, endingWarnings, withEndings } from "./endingReport";

describe("endingWarnings", () => {
  it("is empty without a report", () => {
    expect(endingWarnings()).toEqual([]);
    expect(endingWarnings(null)).toEqual([]);
    expect(endingWarnings({ mixed: { count: 0, examples: [] } })).toEqual([]);
  });

  it("words every kind and counts the files it does not name", () => {
    expect(endingWarnings({ mixed: { count: 5, examples: ["a", "b", "c"] }, toCrlf: { count: 1, examples: ["d"] }, toLf: { count: 2, examples: null } })).toEqual([
      { kind: "mixed", text: "5 files mix LF and CRLF line endings", examples: ["a", "b", "c"], more: 2 },
      { kind: "toCrlf", text: "1 file changed line endings from LF to CRLF", examples: ["d"], more: 0 },
      { kind: "toLf", text: "2 files changed line endings from CRLF to LF", examples: [], more: 2 },
    ]);
  });
});

describe("withEndings", () => {
  it("adds the warnings to a message", () => {
    expect(withEndings("Pushed")).toBe("Pushed");
    expect(withEndings("Pushed", { mixed: { count: 1, examples: ["x"] }, toLf: { count: 4, examples: ["a", "b", "c"] } })).toBe(
      "Pushed. 1 file mixes LF and CRLF line endings: x; 4 files changed line endings from CRLF to LF: a, b, c (+1)",
    );
  });
});

describe("describeEndingsChange", () => {
  it("words the change", () => {
    expect(describeEndingsChange("LF -> CRLF")).toBe("Only line endings changed (LF → CRLF)");
    expect(describeEndingsChange("mixed LF/CRLF -> LF")).toBe("Only line endings changed (mixed → LF)");
    expect(describeEndingsChange("still mixed LF/CRLF")).toBe("Only line endings changed (still a mix of LF and CRLF)");
  });
});
