import type { DiffHunk } from "@/api/desktop";
import { translate } from "@/i18n";

export type LineKind = "context" | "added" | "removed";

export type UnifiedRow =
  | { type: "hunk"; header: string }
  | { type: "line"; kind: LineKind; old: number; new: number; text: string; noNewline: boolean };

export type SplitCell = { kind: LineKind; line: number; text: string; noNewline: boolean } | null;

export type SplitRow = { type: "hunk"; header: string } | { type: "pair"; left: SplitCell; right: SplitCell };

export function hunkHeader(h: DiffHunk): string {
  return translate("diff.text", { oldStart: h.oldStart, oldLines: h.oldLines, newStart: h.newStart, newLines: h.newLines });
}

const kindOf = (kind: string): LineKind => (kind === "added" || kind === "removed" ? kind : "context");

export function unifiedRows(hunks: DiffHunk[]): UnifiedRow[] {
  const rows: UnifiedRow[] = [];
  for (const h of hunks) {
    rows.push({ type: "hunk", header: hunkHeader(h) });
    for (const l of h.lines ?? []) {
      rows.push({ type: "line", kind: kindOf(l.kind), old: l.old, new: l.new, text: l.text, noNewline: !!l.noNewline });
    }
  }
  return rows;
}

// splitRows pairs each run of removed lines with the added run that follows,
// the way side-by-side diff viewers line up an edited block.
export function splitRows(hunks: DiffHunk[]): SplitRow[] {
  const rows: SplitRow[] = [];
  for (const h of hunks) {
    rows.push({ type: "hunk", header: hunkHeader(h) });
    let removed: SplitCell[] = [];
    let added: SplitCell[] = [];
    const flush = () => {
      for (let i = 0; i < Math.max(removed.length, added.length); i++) {
        rows.push({ type: "pair", left: removed[i] ?? null, right: added[i] ?? null });
      }
      removed = [];
      added = [];
    };
    for (const l of h.lines ?? []) {
      const kind = kindOf(l.kind);
      const noNewline = !!l.noNewline;
      if (kind === "removed") {
        if (added.length > 0) flush();
        removed.push({ kind, line: l.old, text: l.text, noNewline });
      } else if (kind === "added") {
        added.push({ kind, line: l.new, text: l.text, noNewline });
      } else {
        flush();
        rows.push({
          type: "pair",
          left: { kind, line: l.old, text: l.text, noNewline },
          right: { kind, line: l.new, text: l.text, noNewline },
        });
      }
    }
    flush();
  }
  return rows;
}

// LineSelection names changed lines the way the daemon takes them: removed
// lines by their old number, added ones by their new number.
export type LineSelection = { oldLines: number[]; newLines: number[] };

// Discardable is what can be discarded at one changed line: the block of
// adjacent changes it belongs to and, in a block of several, the line alone.
export type Discardable = { block: LineSelection; line?: LineSelection };

export const lineKey = (kind: LineKind, old: number, next: number) => (kind === "removed" ? `o${old}` : `n${next}`);

// discardables maps every changed line (lineKey) to what can be discarded
// there. A line is offered alone when it is clear what it stands against: the
// block only adds, only removes, or replaces as many lines as it removes.
export function discardables(hunks: DiffHunk[]): Map<string, Discardable> {
  const out = new Map<string, Discardable>();
  for (const h of hunks) {
    let removed: number[] = [];
    let added: number[] = [];
    const flush = () => {
      const block = { oldLines: removed, newLines: added };
      const rows = Math.max(removed.length, added.length);
      const paired = rows > 1 && (removed.length === added.length || removed.length === 0 || added.length === 0);
      for (let i = 0; i < rows; i++) {
        const line = paired ? { oldLines: removed.slice(i, i + 1), newLines: added.slice(i, i + 1) } : undefined;
        if (i < removed.length) out.set(`o${removed[i]}`, { block, line });
        if (i < added.length) out.set(`n${added[i]}`, { block, line });
      }
      removed = [];
      added = [];
    };
    for (const l of h.lines ?? []) {
      const kind = kindOf(l.kind);
      if (kind === "removed") removed.push(l.old);
      else if (kind === "added") added.push(l.new);
      else flush();
    }
    flush();
  }
  return out;
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let value = n / 1024;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return translate("diff.text2", { value: value.toFixed(value < 10 ? 1 : 0), value2: units[unit] });
}

export function splitPath(path: string): { dir: string; name: string } {
  const i = path.lastIndexOf("/");
  return i < 0 ? { dir: "", name: path } : { dir: path.slice(0, i + 1), name: path.slice(i + 1) };
}
