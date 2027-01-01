import { memo, useMemo, useRef, type ReactNode } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { ExternalLink, ListX, MessageSquarePlus, Undo2 } from "lucide-react";
import type { FileDiff } from "@/api/desktop";
import type { BlameCell, BlameCells } from "@/lib/blame";
import { discardables, lineKey, splitRows, unifiedRows, type Discardable, type LineSelection, type SplitCell, type SplitRow, type UnifiedRow } from "@/lib/diff";
import { highlightLine, languageFor, MAX_HIGHLIGHT_LINE_CHARS } from "@/lib/highlight";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

export type DiffLayout = "unified" | "split";

// LineAnchor names a diff line the way the server anchors review comments:
// removed lines by their old number, every other line by its new number.
export type LineAnchor = { oldLine: number; newLine: number };

// LineComments lets a caller show threads under diff lines and start new
// ones; render returns null for lines without anything to show.
export type LineComments = { render: (anchor: LineAnchor) => ReactNode; onAdd?: (anchor: LineAnchor) => void };

const anchorOf = (kind: string, oldLine: number, newLine: number): LineAnchor => (kind === "removed" ? { oldLine, newLine: 0 } : { oldLine: 0, newLine });

function AddComment({ anchor, comments }: { anchor: LineAnchor; comments?: LineComments }) {
  const { t } = useTranslation();
  if (!comments?.onAdd) return null;
  return (
    <button
      type="button"
      aria-label={anchor.newLine ? translate("textDiff.commentOnLine", { newLine: anchor.newLine }) : translate("textDiff.commentOnRemovedLine", { oldLine: anchor.oldLine })}
      title={t("textDiff.commentOnThisLine")}
      onClick={() => comments.onAdd?.(anchor)}
      className="absolute left-0.5 top-0.5 hidden rounded bg-accent p-0.5 text-white group-hover:block focus:block"
    >
      <MessageSquarePlus className="size-3" />
    </button>
  );
}

// DiscardPart lets a viewer of working changes discard some of them: lines of
// a text, or one property of a scene object.
export type DiscardPart = { run: (lines: LineSelection) => void; property?: (object: string, property: string) => void; disabled?: boolean };

// LineTools are the per-line extras of a text viewer: the blame gutter on
// the new side, opening the working file at a line and discarding changes.
export type LineTools = { blame?: BlameCells; onSelectCommit?: (id: string) => void; onOpenLine?: (line: number) => void; discard?: DiscardPart };

function BlameGutter({ cell, onSelect }: { cell?: BlameCell; onSelect?: (id: string) => void }) {
  const base = "w-44 shrink-0 select-none truncate border-r border-border px-2 text-left font-sans text-[11px] leading-5";
  if (!cell) return <span className={base} aria-hidden />;
  const tone = cell.uncommitted ? "text-warning" : "text-muted-foreground";
  const commit = cell.commit;
  if (commit && onSelect) {
    return (
      <button type="button" title={cell.title} aria-label={translate("textDiff.showTheCommitThatLast", { value: cell.title.split("\n", 1)[0] })} onClick={() => onSelect(commit.id)} className={cn(base, tone, "hover:bg-muted hover:text-foreground")}>
        {cell.label}
      </button>
    );
  }
  return (
    <span title={cell.title} className={cn(base, tone)}>
      {cell.label}
    </span>
  );
}

function OpenLine({ line, tools }: { line: number; tools?: LineTools }) {
  const { t } = useTranslation();
  const open = tools?.onOpenLine;
  if (!open || !line) return null;
  return (
    <button
      type="button"
      aria-label={translate("textDiff.openInEditorAtLine", { line })}
      title={t("textDiff.openInEditorAtThis")}
      onClick={() => open(line)}
      className="absolute right-1 top-0.5 hidden rounded bg-muted p-0.5 text-muted-foreground hover:text-foreground group-hover:block focus:block"
    >
      <ExternalLink className="size-3" />
    </button>
  );
}

function DiscardButtons({ at, line, discard }: { at?: Discardable; line: number; discard?: DiscardPart }) {
  const { t } = useTranslation();
  if (!at || !discard) return null;
  const several = Math.max(at.block.oldLines.length, at.block.newLines.length) > 1;
  const style = "rounded bg-muted p-0.5 text-muted-foreground hover:text-danger disabled:opacity-50";
  return (
    <span className="absolute right-7 top-0.5 flex gap-1 opacity-0 focus-within:opacity-100 group-hover:opacity-100">
      {at.line && (
        <button type="button" disabled={discard.disabled} aria-label={translate("textDiff.discardLine", { line })} title={t("textDiff.discardThisLine")} onClick={() => discard.run(at.line!)} className={style}>
          <Undo2 className="size-3" />
        </button>
      )}
      <button
        type="button"
        disabled={discard.disabled}
        aria-label={translate(several ? "textDiff.discardBlock" : "textDiff.discardChange", { line })}
        title={several ? t("textDiff.discardThisBlock") : t("textDiff.discardThisChange")}
        onClick={() => discard.run(at.block)}
        className={style}
      >
        {several ? <ListX className="size-3" /> : <Undo2 className="size-3" />}
      </button>
    </span>
  );
}

const ROW_HEIGHT = 20;

const lineTone = {
  added: "bg-success/12",
  removed: "bg-danger/12",
  context: "",
};

const gutterTone = {
  added: "bg-success/20 text-success",
  removed: "bg-danger/20 text-danger",
  context: "text-muted-foreground/70",
};

// Code memoizes the highlighted markup so virtualizer re-renders on scroll do
// not rebuild it. A very long line is left unwrapped and unhighlighted: wrapped
// into thousands of visual rows it would stall layout, and minified lines are
// where highlighting is slowest.
const Code = memo(function Code({ text, language, noNewline }: { text: string; language?: string; noNewline: boolean }) {
  const { t } = useTranslation();
  const html = useMemo(() => highlightLine(text, language), [text, language]);
  const long = text.length > MAX_HIGHLIGHT_LINE_CHARS;
  return (
    <span className={cn("min-w-0 flex-1 px-2", long ? "whitespace-pre" : "whitespace-pre-wrap break-all")}>
      <span dangerouslySetInnerHTML={{ __html: html }} />
      {noNewline && (
        <span className="ml-2 select-none text-[10px] text-muted-foreground" title={t("textDiff.noNewlineAtEndOf")}>
          ⏎̸
        </span>
      )}
    </span>
  );
});

function HunkRow({ header }: { header: string }) {
  return <div className="flex h-full items-center bg-accent-soft/60 px-3 font-mono text-[11px] text-muted-foreground">{header}</div>;
}

function UnifiedLine({ row, language, comments, tools, changes }: { row: Extract<UnifiedRow, { type: "line" }>; language?: string; comments?: LineComments; tools?: LineTools; changes?: Map<string, Discardable> }) {
  const sign = row.kind === "added" ? "+" : row.kind === "removed" ? "−" : " ";
  const anchor = anchorOf(row.kind, row.old, row.new);
  return (
    <>
      <div className={cn("group relative flex min-h-full", lineTone[row.kind])}>
        {tools?.blame && <BlameGutter cell={row.new ? tools.blame.get(row.new) : undefined} onSelect={tools.onSelectCommit} />}
        <AddComment anchor={anchor} comments={comments} />
        <OpenLine line={row.new} tools={tools} />
        {row.kind !== "context" && <DiscardButtons at={changes?.get(lineKey(row.kind, row.old, row.new))} line={row.new || row.old} discard={tools?.discard} />}
        <span className={cn("w-12 shrink-0 select-none pr-2 text-right", gutterTone[row.kind])}>{row.old || ""}</span>
        <span className={cn("w-12 shrink-0 select-none pr-2 text-right", gutterTone[row.kind])}>{row.new || ""}</span>
        <span className={cn("w-4 shrink-0 select-none text-center", gutterTone[row.kind])}>{sign}</span>
        <Code text={row.text} language={language} noNewline={row.noNewline} />
      </div>
      {comments?.render(anchor)}
    </>
  );
}

const splitAnchor = (cell: SplitCell, side: "old" | "new"): LineAnchor | null => {
  if (!cell) return null;
  if (side === "old") return cell.kind === "removed" ? { oldLine: cell.line, newLine: 0 } : null;
  return { oldLine: 0, newLine: cell.line };
};

function SplitHalf({ cell, language, side, comments, tools, at }: { cell: SplitCell; language?: string; side: "old" | "new"; comments?: LineComments; tools?: LineTools; at?: Discardable }) {
  const blame = side === "new" ? tools?.blame : undefined;
  if (!cell) return <div className={cn("flex w-1/2 min-w-0 bg-muted/50", side === "old" && "border-r border-border")}>{blame && <BlameGutter />}</div>;
  const anchor = splitAnchor(cell, side);
  const long = cell.text.length > MAX_HIGHLIGHT_LINE_CHARS;
  return (
    <div className={cn("group relative flex w-1/2 min-w-0", long && "overflow-x-auto", lineTone[cell.kind], side === "old" && "border-r border-border")}>
      {blame && <BlameGutter cell={blame.get(cell.line)} onSelect={tools?.onSelectCommit} />}
      {anchor && <AddComment anchor={anchor} comments={comments} />}
      {side === "new" && <OpenLine line={cell.line} tools={tools} />}
      <DiscardButtons at={at} line={cell.line} discard={tools?.discard} />
      <span className={cn("w-12 shrink-0 select-none pr-2 text-right", gutterTone[cell.kind])}>{cell.line || ""}</span>
      <Code text={cell.text} language={language} noNewline={cell.noNewline} />
    </div>
  );
}

function SplitLine({ row, language, comments, tools, changes }: { row: Extract<SplitRow, { type: "pair" }>; language?: string; comments?: LineComments; tools?: LineTools; changes?: Map<string, Discardable> }) {
  // The new side offers the discard, the old one only where nothing took the
  // place of a removed line.
  const at = (cell: SplitCell) => (cell && cell.kind !== "context" ? changes?.get(lineKey(cell.kind, cell.line, cell.line)) : undefined);
  const left = splitAnchor(row.left, "old");
  const right = splitAnchor(row.right, "new");
  return (
    <>
      <div className="flex min-h-full">
        <SplitHalf cell={row.left} language={language} side="old" comments={comments} tools={{ discard: tools?.discard }} at={row.right ? undefined : at(row.left)} />
        <SplitHalf cell={row.right} language={language} side="new" comments={comments} tools={tools} at={at(row.right)} />
      </div>
      {left && comments?.render(left)}
      {right && comments?.render(right)}
    </>
  );
}

export function TextDiff({ diff, layout, comments, tools }: { diff: FileDiff; layout: DiffLayout; comments?: LineComments; tools?: LineTools }) {
  const hunks = diff.hunks ?? [];
  const rows = useMemo(() => (layout === "split" ? splitRows(hunks) : unifiedRows(hunks)), [hunks, layout]);
  const discarding = !!tools?.discard;
  const changes = useMemo(() => (discarding ? discardables(hunks) : undefined), [hunks, discarding]);
  const language = languageFor(diff.path);
  const parent = useRef<HTMLDivElement>(null);
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => parent.current,
    estimateSize: () => ROW_HEIGHT,
    overscan: 30,
    initialRect: { width: 800, height: 800 },
  });

  return (
    <div ref={parent} className="hljs-scope h-full overflow-auto select-text font-mono text-[12px] leading-5" role="table" aria-label={translate("textDiff.diffOf", { path: diff.path })}>
      <div style={{ height: virtualizer.getTotalSize(), position: "relative" }}>
        {virtualizer.getVirtualItems().map((item) => {
          const row = rows[item.index];
          return (
            <div
              key={item.key}
              ref={virtualizer.measureElement}
              data-index={item.index}
              role="row"
              style={{ position: "absolute", top: 0, left: 0, right: 0, minHeight: ROW_HEIGHT, transform: `translateY(${item.start}px)` }}
            >
              {row.type === "hunk" ? (
                <HunkRow header={row.header} />
              ) : row.type === "line" ? (
                <UnifiedLine row={row} language={language} comments={comments} tools={tools} changes={changes} />
              ) : (
                <SplitLine row={row} language={language} comments={comments} tools={tools} changes={changes} />
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
