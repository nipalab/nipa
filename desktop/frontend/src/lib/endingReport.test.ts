import { describe, expect, it } from "vitest";
import { coversAny, describeEndingsChange, endingWarnings, stagedEndings, withEndings } from "./endingReport";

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

describe("stagedEndings", () => {
  it("is about the named files, or all staged ones when some are not named", () => {
    const staged = ["a", "b", "c", "d", "e"];
    const whole = { mixed: { count: 1, examples: ["a"] }, toLf: { count: 1, examples: ["d"] } };
    expect(stagedEndings(whole, staged)).toEqual({ report: whole, files: ["a", "d"] });
    const partial = { mixed: { count: 1, examples: ["a"] }, toLf: { count: 4, examples: ["b", "c", "d"] } };
    expect(stagedEndings(partial, staged)).toEqual({ report: partial, files: staged });
  });
});

describe("coversAny", () => {
  it("matches files, folders and the whole repository", () => {
    const files = ["src/a.txt", "b.txt"];
    for (const path of ["b.txt", "src", "src/", ".", ""]) expect(coversAny([path], files)).toBe(true);
    expect(coversAny(["sr", "a.txt", "src/a", "b.txt/x"], files)).toBe(false);
    expect(coversAny(["z", "src"], files)).toBe(true);
    expect(coversAny([], files)).toBe(false);
    expect(coversAny(["."], [])).toBe(false);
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
