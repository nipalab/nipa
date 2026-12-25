import type { LineEndingFiles, LineEndingReport } from "@/api/desktop";
import { translate } from "@/i18n";

export type EndingWarning = { kind: "mixed" | "toCrlf" | "toLf"; text: string; examples: string[]; more: number };

// endingWarnings words what a stage or push found about line endings, one
// entry per kind.
export function endingWarnings(report?: LineEndingReport | null): EndingWarning[] {
  const kinds: [EndingWarning["kind"], LineEndingFiles | null | undefined, string][] = [
    ["mixed", report?.mixed, "lineEndings.mixed"],
    ["toCrlf", report?.toCrlf, "lineEndings.toCrlf"],
    ["toLf", report?.toLf, "lineEndings.toLf"],
  ];
  return kinds.flatMap(([kind, files, key]) => {
    if (!files?.count) return [];
    const examples = files.examples ?? [];
    return [{ kind, text: translate(key, { count: files.count }), examples, more: files.count - examples.length }];
  });
}

// withEndings adds the line ending warnings to an operation's message; text
// itself when there are none.
export function withEndings(text: string, report?: LineEndingReport | null): string {
  const warnings = endingWarnings(report).map((w) => {
    const paths = w.examples.join(", ") + (w.more > 0 ? ` (+${w.more})` : "");
    return translate("lineEndings.withPaths", { warning: w.text, paths });
  });
  return warnings.length > 0 ? translate("lineEndings.message", { text, warnings: warnings.join("; ") }) : text;
}

const MIXED = "mixed LF/CRLF";

// describeEndingsChange words the daemon's line ending change of a file, such
// as "LF -> CRLF" or "still mixed LF/CRLF".
export function describeEndingsChange(change: string): string {
  if (change.startsWith("still ")) return translate("lineEndings.onlyStillMixed");
  const [from, to] = change.split(" -> ").map((s) => (s === MIXED ? translate("lineEndings.mixedStyle") : s));
  return translate("lineEndings.onlyChanged", { from, to });
}
