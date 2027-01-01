import { lazy, Suspense, type ComponentType } from "react";
import { ArrowRight, Columns2, Rows3, WrapText } from "lucide-react";
import type { FileDiff } from "@/api/desktop";
import { AudioDiff } from "@/components/changes/AudioDiff";
import { BlameToggle } from "@/components/changes/BlameToggle";
import { FileIcon, StatusLetter } from "@/components/changes/FileIcon";
import { FontDiff } from "@/components/changes/FontDiff";
import { ImageDiff } from "@/components/changes/ImageDiff";
import { MetaDiff, Notice } from "@/components/changes/Notices";
import { SceneDiff } from "@/components/changes/SceneDiff";
import { SvgDiff } from "@/components/changes/SvgDiff";
import { TableDiff } from "@/components/changes/TableDiff";
import { TextDiff, type DiffLayout, type DiscardLines, type LineComments, type LineTools } from "@/components/changes/TextDiff";
import { VideoDiff } from "@/components/changes/VideoDiff";
import { useTextTools } from "@/hooks/useTextTools";
import { describeEndingsChange } from "@/lib/endingReport";
import { hasEmbeddedThumbnail } from "@/lib/files";
import { isSvgPath, useSvgView } from "@/lib/svg";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";

const ModelDiff = lazy(() => import("@/components/changes/ModelDiff").then((m) => ({ default: m.ModelDiff })));

type ViewerProps = { root: string; diff: FileDiff; layout: DiffLayout; comments?: LineComments; tools?: LineTools };

const isText = (d: FileDiff) => !d.old?.binary && !d.new?.binary;

// viewerFor picks the viewer for a change: visual viewers for images (and the
// thumbnails .blend and Unreal files embed), models, audio, video, fonts,
// SVG (rendered preview with the source diff a toggle away), tables and
// scenes, the text diff, or metadata for anything else.
export function viewerFor(diff: FileDiff): ComponentType<ViewerProps> {
  if (diff.contentUnavailable) return Notice;
  if (diff.kind === "image" && (diff.old || diff.new)) return ImageDiff;
  if (diff.kind === "model" && (diff.old || diff.new)) return ModelDiff;
  if (diff.kind === "audio" && (diff.old || diff.new)) return AudioDiff;
  if (diff.kind === "video" && (diff.old || diff.new)) return VideoDiff;
  if (diff.kind === "font" && (diff.old || diff.new)) return FontDiff;
  if (hasEmbeddedThumbnail(diff.path) && (diff.old || diff.new)) return ImageDiff;
  if (isSvgPath(diff.path) && (diff.old?.size || diff.new?.size)) return SvgDiff;
  if (diff.kind === "table" && (diff.old?.size || diff.new?.size)) return TableDiff;
  if (diff.kind === "scene" && (diff.old?.size || diff.new?.size)) return SceneDiff;
  if (diff.hunksOmitted) return Notice;
  if (isText(diff) && (diff.hunks ?? []).length > 0) return TextDiff;
  if (isText(diff)) return Notice;
  return MetaDiff;
}

// useShowsText tells whether a viewer currently shows the text diff, which
// is what the blame toggle and the layout buttons apply to.
export function useShowsText(Viewer: ComponentType<ViewerProps>): boolean {
  const svgView = useSvgView();
  return Viewer === TextDiff || (Viewer === SvgDiff && svgView === "source");
}

type DiffViewerProps = {
  root: string;
  diff: FileDiff;
  layout: DiffLayout;
  onLayout: (layout: DiffLayout) => void;
  comments?: LineComments;
  // discard is set for working changes that can be discarded in part.
  discard?: DiscardLines;
};

export function DiffViewer({ root, diff, layout, onLayout, comments, discard }: DiffViewerProps) {
  const { t } = useTranslation();
  const Viewer = viewerFor(diff);
  const showsText = useShowsText(Viewer);
  const tools = useTextTools(root, diff, showsText);
  const approx = diff.countsApproximate ? "~" : "";
  return (
    <div className="flex h-full min-w-0 flex-col">
      <div className="flex h-10 shrink-0 items-center gap-2 border-b border-border px-4">
        <FileIcon kind={diff.kind} />
        <span className="min-w-0 flex-1 truncate text-[12px] font-medium" title={diff.path}>
          {diff.oldPath ? (
            <>
              <span className="text-muted-foreground">{diff.oldPath}</span>
              <ArrowRight className="mx-1 inline size-3 text-muted-foreground" />
            </>
          ) : null}
          {diff.path}
        </span>
        {diff.similarity ? <span className="text-[11px] text-muted-foreground">{t("diffViewer.similar", { percent: diff.similarity })}</span> : null}
        {(diff.additions > 0 || diff.deletions > 0) && (
          <span className="font-mono text-[11px]" title={diff.countsApproximate ? t("diffViewer.approxCounts") : undefined}>
            <span className="text-success">
              {approx}+{diff.additions}
            </span>{" "}
            <span className="text-danger">
              {approx}−{diff.deletions}
            </span>
          </span>
        )}
        <StatusLetter status={diff.untracked ? "untracked" : diff.status} />
        <BlameToggle tools={tools} />
        {((showsText && (diff.hunks ?? []).length > 0) || ((Viewer === TableDiff || Viewer === SceneDiff) && (diff.hunks ?? []).length > 0)) && (
          <div className="ml-1 flex rounded-md border border-border p-0.5" role="group" aria-label={t("diffViewer.diffLayout")}>
            <LayoutButton active={layout === "unified"} label={t("diffViewer.unified")} onClick={() => onLayout("unified")} Icon={Rows3} />
            <LayoutButton active={layout === "split"} label={t("diffViewer.split")} onClick={() => onLayout("split")} Icon={Columns2} />
          </div>
        )}
      </div>
      {diff.lineEndings && (
        <p className="flex shrink-0 items-center gap-2 border-b border-border bg-muted px-4 py-1.5 text-[11px] text-muted-foreground">
          <WrapText className="size-3.5 shrink-0" />
          {describeEndingsChange(diff.lineEndings)}
        </p>
      )}
      <div className="min-h-0 flex-1">
        <Suspense fallback={null}>
          <Viewer root={root} diff={diff} layout={layout} comments={comments} tools={{ ...tools, discard }} />
        </Suspense>
      </div>
    </div>
  );
}

function LayoutButton({ active, label, onClick, Icon }: { active: boolean; label: string; onClick: () => void; Icon: typeof Rows3 }) {
  return (
    <button
      type="button"
      aria-pressed={active}
      title={label}
      onClick={onClick}
      className={cn("flex size-6 items-center justify-center rounded text-muted-foreground hover:text-foreground", active && "bg-muted text-foreground")}
    >
      <Icon className="size-3.5" />
      <span className="sr-only">{label}</span>
    </button>
  );
}
