import { useRef, useState, type CSSProperties, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Code, Columns2, Eye, Layers, Loader2, SquareSplitHorizontal } from "lucide-react";
import { desktop, type FileDiff, type SvgCompare, type SvgSide } from "@/api/desktop";
import { imageRefs, Pane, Slider, ToolButton, useBoxSize, useViewport, viewerKey, ZoomControls } from "@/components/changes/ImageDiff";
import { Notice } from "@/components/changes/Notices";
import { TextDiff, type DiffLayout, type LineComments, type LineTools } from "@/components/changes/TextDiff";
import { Notice as Note } from "@/components/changes/Toolbar";
import { withAbort } from "@/lib/abort";
import { formatBytes } from "@/lib/diff";
import { fitZoom } from "@/lib/imageCompare";
import { formatSvgSize, formatViewBox, readSvgBackground, setSvgView, svgSize, useSvgUrl, useSvgView, writeSvgBackground, type SvgBackground } from "@/lib/svg";
import { cn } from "@/lib/utils";
import { translate } from "@/i18n";
import { useTranslation } from "react-i18next";

type Props = { root: string; diff: FileDiff; layout: DiffLayout; comments?: LineComments; tools?: LineTools };

type SvgMode = "side" | "swipe" | "onion";

const modes = (): { id: SvgMode; label: string; Icon: typeof Columns2 }[] => [
  { id: "side", label: translate("imageDiff.sideBySide"), Icon: Columns2 },
  { id: "swipe", label: translate("imageDiff.swipe"), Icon: SquareSplitHorizontal },
  { id: "onion", label: translate("imageDiff.onionSkin"), Icon: Layers },
];

const backgrounds = (): { id: SvgBackground; label: string; className: string }[] => [
  { id: "checker", label: translate("svgDiff.checkerboard"), className: "checkerboard" },
  { id: "light", label: translate("svgDiff.light"), className: "bg-white" },
  { id: "dark", label: translate("svgDiff.dark"), className: "bg-black" },
];

// SvgDiff shows an SVG change rendered (Preview) or as the text diff
// (Source). The markup is only ever loaded through <img> from a Blob URL.
export function SvgDiff({ root, diff, layout, comments, tools }: Props) {
  const view = useSvgView();
  if (view === "source") {
    const text = !diff.hunksOmitted && (diff.hunks ?? []).length > 0;
    return (
      <div className="flex h-full min-h-0 flex-col">
        <div className="flex h-10 shrink-0 items-center gap-2 border-b border-border px-3 text-xs">
          <ViewToggle />
        </div>
        <div className="min-h-0 flex-1">{text ? <TextDiff diff={diff} layout={layout} comments={comments} tools={tools} /> : <Notice diff={diff} />}</div>
      </div>
    );
  }
  return <SvgPreview root={root} diff={diff} />;
}

function ViewToggle() {
  const { t } = useTranslation();
  const view = useSvgView();
  return (
    <div className="flex rounded-md border border-border p-0.5" role="group" aria-label={t("svgDiff.view")}>
      <ToolButton active={view === "preview"} label={t("svgDiff.preview")} onClick={() => setSvgView("preview")}>
        <Eye className="size-3.5" />
        <span className="ml-1">{t("svgDiff.preview")}</span>
      </ToolButton>
      <ToolButton active={view === "source"} label={t("svgDiff.source")} onClick={() => setSvgView("source")}>
        <Code className="size-3.5" />
        <span className="ml-1">{t("svgDiff.source")}</span>
      </ToolButton>
    </div>
  );
}

function SvgPreview({ root, diff }: { root: string; diff: FileDiff }) {
  const { t } = useTranslation();
  const { old, next } = imageRefs(diff);
  const query = useQuery({
    queryKey: viewerKey(root, diff, "svg"),
    queryFn: ({ signal }) => withAbort(signal, desktop.svgDiff(root, old, next)),
    staleTime: 30_000,
  });
  let body: ReactNode;
  if (query.isPending) {
    body = (
      <Centered>
        <Loader2 className="size-4 animate-spin" /> {t("svgDiff.reading")}
      </Centered>
    );
  } else if (query.isError) {
    body = <Centered>{translate("svgDiff.failed", { error: String((query.error as Error)?.message ?? query.error) })}</Centered>;
  } else if (!query.data || (!query.data.old && !query.data.new)) {
    body = <Centered>{t("svgDiff.nothing")}</Centered>;
  }
  if (body) {
    return (
      <div className="flex h-full min-h-0 flex-col">
        <div className="flex h-10 shrink-0 items-center gap-2 border-b border-border px-3 text-xs">
          <ViewToggle />
        </div>
        {body}
      </div>
    );
  }
  return <SvgCompareView compare={query.data!} />;
}

function Centered({ children }: { children: ReactNode }) {
  return <div className="flex min-h-0 flex-1 items-center justify-center gap-2 p-6 text-center text-xs text-muted-foreground">{children}</div>;
}

const modeKey = "nipa.svgMode";

function readMode(): SvgMode {
  try {
    const stored = localStorage.getItem(modeKey);
    return stored === "swipe" || stored === "onion" ? stored : "side";
  } catch {
    return "side";
  }
}

export function SvgCompareView({ compare }: { compare: SvgCompare }) {
  const { t } = useTranslation();
  const { old, new: next } = compare;
  const both = !!old && !!next;
  const [storedMode, setStoredMode] = useState<SvgMode>(readMode);
  const mode = both ? storedMode : null;
  const [background, setBackground] = useState<SvgBackground>(readSvgBackground);
  const [swipe, setSwipe] = useState(50);
  const [opacity, setOpacity] = useState(50);
  const oldUrl = useSvgUrl(old?.text);
  const newUrl = useSvgUrl(next?.text);
  const oldSize = svgSize(old);
  const newSize = svgSize(next);
  const width = Math.max(old ? oldSize.width : 0, next ? newSize.width : 0);
  const height = Math.max(old ? oldSize.height : 0, next ? newSize.height : 0);
  const stageRef = useRef<HTMLDivElement>(null);
  const box = useBoxSize(stageRef);
  const paneBox = mode === "side" ? { width: box.width / 2, height: box.height } : box;
  const { zoom, scale, zoomTo, fit, pan, frame } = useViewport(fitZoom(paneBox, { width, height }), width, height);
  const bg = backgrounds().find((b) => b.id === background)!.className;

  const chooseMode = (m: SvgMode) => {
    setStoredMode(m);
    try {
      localStorage.setItem(modeKey, m);
    } catch {
      return;
    }
  };
  const chooseBackground = (b: SvgBackground) => {
    setBackground(b);
    writeSvgBackground(b);
  };
  const layer = (side: SvgSide, url: string | null, size: { width: number; height: number }, label: string, style?: CSSProperties) => (
    <SvgLayer side={side} url={url} width={size.width * scale} height={size.height * scale} label={label} style={style} />
  );
  const before = translate("imageDiff.before");
  const after = translate("imageDiff.after");

  let stage: ReactNode;
  if (mode === "side") {
    stage = (
      <div className="grid h-full grid-cols-2 divide-x divide-border">
        <Pane label={before} frame={frame} pan={pan} background={bg}>
          {layer(old!, oldUrl, oldSize, before)}
        </Pane>
        <Pane label={after} frame={frame} pan={pan} background={bg}>
          {layer(next!, newUrl, newSize, after)}
        </Pane>
      </div>
    );
  } else if (mode === "swipe") {
    stage = (
      <Pane frame={frame} pan={pan} background={bg}>
        {layer(old!, oldUrl, oldSize, before)}
        {layer(next!, newUrl, newSize, after, { clipPath: `inset(0 0 0 ${swipe}%)` })}
        <div className="pointer-events-none absolute inset-y-0 w-px bg-accent" style={{ left: `${swipe}%` }} />
      </Pane>
    );
  } else if (mode === "onion") {
    stage = (
      <Pane frame={frame} pan={pan} background={bg}>
        {layer(old!, oldUrl, oldSize, before)}
        {layer(next!, newUrl, newSize, after, { opacity: opacity / 100 })}
      </Pane>
    );
  } else {
    const side = (next ?? old)!;
    stage = (
      <Pane label={next ? translate("imageDiff.added") : translate("imageDiff.deleted")} frame={frame} pan={pan} background={bg}>
        {layer(side, next ? newUrl : oldUrl, next ? newSize : oldSize, next ? after : before)}
      </Pane>
    );
  }

  const notices: string[] = [];
  for (const [label, s] of [
    [before, old],
    [after, next],
  ] as const) {
    if (s?.error) notices.push(translate("svgDiff.sideError", { label, error: s.error }));
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-10 shrink-0 items-center gap-2 overflow-x-auto border-b border-border px-3 text-xs">
        <ViewToggle />
        {both && (
          <div className="flex rounded-md border border-border p-0.5" role="group" aria-label={t("imageDiff.compareMode")}>
            {modes().map(({ id, label, Icon }) => (
              <ToolButton key={id} active={mode === id} label={label} onClick={() => chooseMode(id)}>
                <Icon className="size-3.5" />
              </ToolButton>
            ))}
          </div>
        )}
        <div className="flex rounded-md border border-border p-0.5" role="group" aria-label={t("svgDiff.background")}>
          {backgrounds().map((b) => (
            <ToolButton key={b.id} active={background === b.id} label={b.label} onClick={() => chooseBackground(b.id)}>
              <span className={cn("size-3.5 rounded-sm border border-border", b.className)} />
            </ToolButton>
          ))}
        </div>
        {mode === "swipe" && <Slider label={t("imageDiff.swipePosition")} value={swipe} onChange={setSwipe} />}
        {mode === "onion" && <Slider label={t("imageDiff.afterOpacity")} value={opacity} onChange={setOpacity} />}
        <div className="ml-auto flex items-center gap-0.5">
          <ZoomControls zoom={zoom} scale={scale} zoomTo={zoomTo} fit={fit} />
        </div>
      </div>
      <div ref={stageRef} className="min-h-0 flex-1">
        {stage}
      </div>
      <div className="flex shrink-0 flex-wrap items-start gap-x-8 gap-y-2 border-t border-border px-4 py-2 text-[11px]">
        <SvgMeta old={old} next={next} />
        {notices.length > 0 && (
          <div className="flex flex-col gap-1">
            {notices.map((n) => (
              <Note key={n}>{n}</Note>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

function SvgLayer({ side, url, width, height, label, style }: { side: SvgSide; url: string | null; width: number; height: number; label: string; style?: CSSProperties }) {
  const { t } = useTranslation();
  const box: CSSProperties = { width, height, ...style };
  return (
    <div className="absolute left-0 top-0" style={box}>
      {url ? (
        <img src={url} alt={label} draggable={false} className="block size-full select-none" />
      ) : (
        <span className="flex size-full items-center justify-center text-[11px] text-muted-foreground">{side.tooLarge ? t("svgDiff.tooLarge") : t("svgDiff.empty")}</span>
      )}
    </div>
  );
}

type Row = { label: string; value: (s: SvgSide) => string };

const rows = (): Row[] => [
  { label: translate("svgDiff.size"), value: (s) => formatSvgSize(svgSize(s)) },
  { label: translate("svgDiff.widthHeight"), value: (s) => `${s.width || "—"} × ${s.height || "—"}` },
  { label: translate("svgDiff.viewBox"), value: (s) => formatViewBox(s) },
  { label: translate("imageDiff.fileSize"), value: (s) => formatBytes(s.size) },
];

function SvgMeta({ old, next }: { old: SvgSide | null; next: SvgSide | null }) {
  const { t } = useTranslation();
  return (
    <table aria-label={t("svgDiff.details")}>
      <thead>
        <tr className="text-muted-foreground">
          <th />
          <th className="px-3 text-left font-medium">{t("imageDiff.before")}</th>
          <th className="px-3 text-left font-medium">{t("imageDiff.after")}</th>
        </tr>
      </thead>
      <tbody>
        {rows().map((r) => {
          const a = old ? r.value(old) : "—";
          const b = next ? r.value(next) : "—";
          return (
            <tr key={r.label}>
              <th className="pr-3 text-left font-normal text-muted-foreground">{r.label}</th>
              <td className="px-3 font-mono">{a}</td>
              <td className={cn("px-3 font-mono", old && next && a !== b && "font-semibold text-warning")}>{b}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
