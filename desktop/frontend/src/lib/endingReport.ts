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

// StagedEndings is a stage's report with the files it may be about.
export type StagedEndings = { report: LineEndingReport; files: string[] };

// stagedEndings pairs a report with the files it names, or with every staged
// file when it names only some of them.
export function stagedEndings(report: LineEndingReport, staged: string[]): StagedEndings {
  const warnings = endingWarnings(report);
  if (warnings.some((w) => w.more > 0)) return { report, files: staged };
  const named = new Set(warnings.flatMap((w) => w.examples));
  return { report, files: staged.filter((p) => named.has(p)) };
}

// coversAny reports whether a stage of paths (files or folders, "." for the
// whole repository) checks any of files again.
export function coversAny(paths: string[], files: string[]): boolean {
  return paths.some((path) => {
    const p = path.replace(/\/+$/, "");
    return p === "" || p === "." ? files.length > 0 : files.some((f) => f === p || f.startsWith(p + "/"));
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
