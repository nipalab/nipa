import { describe, expect, it } from "vitest";
import { hasMarkers } from "./conflicts";
import { restoreEndings, shownText } from "./lineEndings";

describe("shownText", () => {
  it("shows every line break as LF", () => {
    expect(shownText("a\r\nb\rc\n\r\r\nd")).toBe("a\nb\nc\n\n\nd");
  });
});

describe("restoreEndings", () => {
  const cases: [string, string, string, string][] = [
    ["an untouched mixed text", "a\r\nb\nc\rd", "a\nb\nc\nd", "a\r\nb\nc\rd"],
    ["new lines of a CRLF file", "a\r\nb\r\n", "0\na\nx\ny\nb\nz\n", "0\r\na\r\nx\r\ny\r\nb\r\nz\r\n"],
    ["pasted CRLF text in an LF file", "a\nb\n", "a\nx\r\ny\r\nb\n", "a\nx\ny\nb\n"],
    ["a missing final newline", "a\r\nb", "a\r\nb\nc", "a\r\nb\r\nc"],
    ["a removed final newline", "a\r\nb\r\n", "a\nb", "a\r\nb"],
    ["an edited line of a mixed file", "a\r\nb\nc\r\n", "a!\nb\nc\n", "a!\r\nb\nc\r\n"],
    ["a new line after an LF line of a mixed file", "a\r\nb\nc\r\n", "a\nb\nnew\nc\n", "a\r\nb\nnew\nc\r\n"],
    ["a line split in two", "ab\r\nc\n", "a\nb\nc\n", "a\r\nb\r\nc\n"],
    ["two joined lines", "a\nb\r\nc\n", "ab\nc\n", "ab\r\nc\n"],
    ["a deleted line", "a\r\nb\nc\r\n", "a\nc\n", "a\r\nc\r\n"],
    ["edits at both ends", "a\r\nb\nc\r\nd\ne\r\n", "A\nb\nc\nd\nx\nE\n", "A\r\nb\nc\r\nd\nx\nE\r\n"],
    ["a line added at each end", "a\r\nb\n", "0\na\nb\nc\n", "0\r\na\r\nb\nc\n"],
    ["lines added and removed around kept ones", "a\nk1\r\nb\nk2\r\nc\n", "k1\nx\ny\nk2\nz\n", "k1\r\nx\ny\nk2\r\nz\n"],
    ["a lone CR next to an edit", "a\rb\r\nc\r\n", "a\nb\nc!\n", "a\rb\r\nc!\r\n"],
    ["a new line after a lone CR", "a\r\nb\rc\r\n", "a\nb\nnew\nc\n", "a\r\nb\rnew\r\nc\r\n"],
    ["a lone CR that ends up before an empty LF line", "b\rb\nx", "b\n\n\nx", "b\n\n\nx"],
    ["the same between other endings", "a\r\n\nb\r\r\n\r\nx", "q\nw\n\n\nb\n\n\n\n\nx", "q\r\nw\r\n\n\nb\n\n\n\r\n\r\nx"],
    ["a chain of lone CRs before an empty LF line", "a\r\rb\nc\n", "a\n\n\nc\n", "a\n\n\nc\n"],
    ["a lone CR before an empty CRLF line", "a\rb\r\nc", "a\n\nc", "a\r\r\nc"],
    ["emptied lines of a file with only lone CRs", "a\rb\rc\r", "a\n\n\n", "a\r\r\r"],
    ["a file with only lone CRs", "a\rb", "a\nx\nb", "a\rx\rb"],
    ["a file without any line break", "ab", "a\nb", "a\nb"],
    ["everything replaced in a CRLF file", "a\r\nb\r\n", "x\ny\nz\nw", "x\r\ny\r\nz\r\nw"],
    ["everything deleted", "a\r\nb\r\n", "", ""],
    ["text typed into an empty file", "", "a\nb\n", "a\nb\n"],
  ];
  it.each(cases)("handles %s", (_, original, edited, want) => {
    expect(restoreEndings(original, edited)).toBe(want);
  });

  it("always keeps the edited text, a uniform style, and the lines in common", () => {
    let seed = 7;
    const random = (n: number) => (seed = (seed * 1103515245 + 12345) % 2147483648) % n;
    const breaks = ["\n", "\r\n", "\r"];
    for (let round = 0; round < 3000; round++) {
      const style = random(4);
      const original = Array.from({ length: random(9) }, (_, i) => `${i}` + breaks[style < 3 ? style : random(3)]).join("");
      const lines = shownText(original).split("\n");
      for (let n = random(4); n > 0; n--) lines.splice(random(lines.length + 1), random(3), ...Array.from({ length: random(3) }, () => "new"));
      const edited = lines.join("\n");
      const got = restoreEndings(original, edited);
      expect(shownText(got)).toBe(edited);
      if (style < 3 && original !== "") expect(new Set(got.match(/\r\n|\r|\n/g) ?? [breaks[style]])).toEqual(new Set([breaks[style]]));
      // Lines are numbered, so a kept one is found by its text.
      for (const line of got.match(/\d(\r\n|\r|\n)/g) ?? []) expect(original).toContain(line);
    }
  });

  it("never changes the edited text, whatever the endings around it", () => {
    let seed = 372;
    const random = (n: number) => (seed = (seed * 48271) % 2147483647) % n;
    const pick = <T,>(from: T[]) => from[random(from.length)];
    const words = ["", "", "a", "b", "<<<<<<< ours"];
    const styles = [["\n"], ["\r\n"], ["\r"], ["\n", "\r"], ["\r\n", "\r"], ["\n", "\r\n", "\r"]];
    for (let round = 0; round < 20_000; round++) {
      const style = pick(styles);
      const original = Array.from({ length: random(8) }, () => pick(words) + pick(style)).join("") + pick(["", "x"]);
      const lines = shownText(original).split("\n");
      for (let n = random(5); n > 0; n--) lines.splice(random(lines.length + 1), random(3), ...Array.from({ length: random(3) }, () => pick(words)));
      const edited = lines.join("\n");
      const got = restoreEndings(original, edited);
      if (shownText(got) !== edited) expect({ original, edited, got }).toBe("the edited text");
      expect(restoreEndings(original, shownText(original))).toBe(original);
      if (original.includes("\n") && style.length === 1) expect(got).toBe(edited.replaceAll("\n", style[0]));
      // What reads as a marker line in the result is one in the text box too.
      if (hasMarkers(got)) expect(hasMarkers(edited)).toBe(true);
      if (!got.replaceAll("\r\n", "\n").includes("\r")) expect(hasMarkers(got)).toBe(hasMarkers(edited));
    }
  });

  it("stays quick and right in a large file, however much changed", () => {
    const lines = Array.from({ length: 100_000 }, (_, i) => `line ${i}`);
    const original = lines.map((l, i) => l + (i % 2 ? "\n" : "\r\n")).join("");
    const edited = ["first", ...lines, "last", ""].join("\n");
    expect(restoreEndings(original, edited)).toBe("first\r\n" + original + "last\n");
    const rewritten = lines.map((l) => l + "!").join("\n") + "\n";
    expect(restoreEndings(original, rewritten)).toBe(original.replace(/(?=\r?\n)/g, (_, at: number) => (original[at - 1] === "\r" ? "" : "!")));
  });
});
