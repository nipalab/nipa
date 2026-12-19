import { useEffect, useMemo, useRef, useState, type CSSProperties, type PointerEvent, type ReactNode, type RefObject, type WheelEvent } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Columns2, EyeOff, Flame, Folder, Layers, Loader2, Maximize, Repeat, SquareSplitHorizontal, ZoomIn, ZoomOut } from "lucide-react";
import { desktop, type FileDiff, type ImageCompare, type ImageInfo, type ImageLayer, type ImageRef, type ImageStats } from "@/api/desktop";
import { MetaDiff } from "@/components/changes/Notices";
import { formatBytes } from "@/lib/diff";
import { allChannels, clampZoom, fitZoom, formatPercent, heatmap, isolateChannels, stepZoom, type Channels, type Pixels } from "@/lib/imageCompare";
import { tonemap, unpackHdr, type ToneMap } from "@/lib/hdr";
import { diffLayers, type LayerStatus } from "@/lib/layers";
import { drawPixels, loadPixels } from "@/lib/pixels";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate , locale } from "@/i18n";
import { withAbort } from "@/lib/abort";

export type CompareMode = "side" | "swipe" | "onion" | "difference" | "blink";

const modes: { id: CompareMode; label: string; Icon: typeof Columns2 }[] = [
  { id: "side", label: translate("imageDiff.sideBySide"), Icon: Columns2 },
  { id: "swipe", label: translate("imageDiff.swipe"), Icon: SquareSplitHorizontal },
  { id: "onion", label: translate("imageDiff.onionSkin"), Icon: Layers },
  { id: "difference", label: translate("imageDiff.difference"), Icon: Flame },
  { id: "blink", label: translate("imageDiff.blink"), Icon: Repeat },
];

const modeKey = "nipa.imageMode";
const blinkMs = 700;

// imageRefs maps a change onto its two file versions: a commit's parent and
// commit revisions (or the blob sources a shelf names), or for the working
// copy the last synced snapshot before and the working file after.
export function imageRefs(diff: FileDiff): { old: ImageRef | null; next: ImageRef | null } {
  const oldPath = diff.old?.path || diff.oldPath || diff.path;
  const newPath = diff.new?.path || diff.path;
  if (diff.newRevision) {
    return {
      old: diff.old ? { source: diff.oldSource || "revision", revision: diff.oldRevision, path: oldPath } : null,
      next: diff.new ? { source: diff.newSource || "revision", revision: diff.newRevision, path: newPath } : null,
    };
  }
  return {
    old: diff.old ? { source: "snapshot", path: oldPath } : null,
    next: diff.new ? { source: "working", path: newPath } : null,
  };
}

// viewerKey caches a viewer's data per file version: working-copy keys are
// invalidated when files change, commit keys never go stale.
export function viewerKey(root: string, diff: FileDiff, kind: string): unknown[] {
  if (diff.newSource) return ["shelf", root, diff.oldSource ?? "", diff.newRevision, diff.path, kind];
  return diff.newRevision ? ["commit", root, diff.newRevision, diff.path, kind] : ["diff", root, diff.path, kind];
}

const sameKey = (a: readonly unknown[] | undefined, b: unknown[]) => !!a && b.every((v, i) => a[i] === v);

export type Surface = { level: number; face: number };

export function ImageDiff({ root, diff }: { root: string; diff: FileDiff }) {
  const { t } = useTranslation();
  const { old, next } = imageRefs(diff);
  const [picked, setPicked] = useState({ path: diff.path, level: 0, face: 0 });
  const surface = picked.path === diff.path ? picked : { level: 0, face: 0 };
  const query = useQuery({
    queryKey: [...viewerKey(root, diff, "image"), surface.level, surface.face],
    queryFn: ({ signal }) => withAbort(signal, desktop.imageDiff(root, old, next, { level: surface.level, face: surface.face })),
    placeholderData: (prev, prevQuery) => (sameKey(prevQuery?.queryKey, viewerKey(root, diff, "image")) ? keepPreviousData(prev) : undefined),
    staleTime: 30_000,
  });
  if (query.isPending) {
    return (
      <div className="flex h-full items-center justify-center gap-2 text-xs text-muted-foreground">
        <Loader2 className="size-4 animate-spin" /> {t("imageDiff.decodingImage")}
      </div>
    );
  }
  if (query.isError) return <MetaDiff diff={diff} detail={translate("imageDiff.thePreviewFailed", { value: String((query.error as Error)?.message ?? query.error) })} />;
  const data = query.data;
  if (!data || data.unsupported || (!data.old && !data.new)) {
    return <MetaDiff diff={diff} detail={data?.unsupported || translate("imageDiff.thereIsNoPreviewFor")} />;
  }
  return <ImageCompareView compare={data} surface={surface} onSurface={(sel) => setPicked({ path: diff.path, ...sel })} />;
}

function usePixels(src: string | undefined): Pixels | null {
  const [pixels, setPixels] = useState<Pixels | null>(null);
  useEffect(() => {
    setPixels(null);
    if (!src) return;
    let live = true;
    loadPixels(src).then(
      (p) => live && setPixels(p),
      () => live && setPixels(null),
    );
    return () => {
      live = false;
    };
  }, [src]);
  return pixels;
}

export function useBoxSize(ref: RefObject<HTMLElement | null>) {
  const [size, setSize] = useState({ width: 0, height: 0 });
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => setSize({ width: el.clientWidth, height: el.clientHeight });
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [ref]);
  return size;
}

function readMode(): CompareMode {
  try {
    const stored = localStorage.getItem(modeKey);
    return modes.find((m) => m.id === stored)?.id ?? "side";
  } catch {
    return "side";
  }
}

const faceNames = ["+X", "−X", "+Y", "−Y", "+Z", "−Z"];

function faceLabel(face: number, cube: boolean): string {
  if (!cube) return translate("imageDiff.layer", { face });
  const name = faceNames[face % 6];
  return face >= 6 ? translate("imageDiff.layer2", { value: Math.floor(face / 6), name }) : name;
}

type CompareProps = { compare: ImageCompare; surface?: Surface; onSurface?: (s: Surface) => void };

export function ImageCompareView({ compare, surface = { level: 0, face: 0 }, onSurface }: CompareProps) {
  const { t } = useTranslation();
  const { old, new: next, stats } = compare;
  const both = !!old && !!next;
  const [storedMode, setStoredMode] = useState<CompareMode>(readMode);
  const mode = both ? storedMode : null;
  const [channels, setChannels] = useState<Channels>(allChannels);
  const [swipe, setSwipe] = useState(50);
  const [opacity, setOpacity] = useState(50);
  const [tolerance, setTolerance] = useState(0);
  const [blinkNew, setBlinkNew] = useState(true);

  const [exposure, setExposure] = useState(0);
  const [curve, setCurve] = useState<ToneMap>("clamp");

  const oldPixels = useDisplayPixels(old, exposure, curve);
  const newPixels = useDisplayPixels(next, exposure, curve);
  const oldView = useMemo(() => oldPixels && isolateChannels(oldPixels, channels), [oldPixels, channels]);
  const newView = useMemo(() => newPixels && isolateChannels(newPixels, channels), [newPixels, channels]);
  const levels = Math.max(old?.levels ?? 1, next?.levels ?? 1);
  const faces = Math.max(old?.faces ?? 1, next?.faces ?? 1);
  const cube = !!(old?.cube || next?.cube);
  const hdr = !!(old?.hdr || next?.hdr);
  const baseWidth = Math.max(old ? old.width << old.level : 0, next ? next.width << next.level : 0);
  const baseHeight = Math.max(old ? old.height << old.level : 0, next ? next.height << next.level : 0);
  const heat = useMemo(
    () => (mode === "difference" && oldView && newView ? heatmap(oldView, newView, tolerance) : null),
    [mode, oldView, newView, tolerance],
  );

  useEffect(() => {
    if (mode !== "blink") return;
    const id = setInterval(() => setBlinkNew((v) => !v), blinkMs);
    return () => clearInterval(id);
  }, [mode]);

  const stageRef = useRef<HTMLDivElement>(null);
  const box = useBoxSize(stageRef);
  const width = Math.max(old?.width ?? 0, next?.width ?? 0);
  const height = Math.max(old?.height ?? 0, next?.height ?? 0);
  const paneBox = mode === "side" ? { width: box.width / 2, height: box.height } : box;
  const { zoom, scale, zoomTo, fit, pan, frame } = useViewport(fitZoom(paneBox, { width, height }), width, height);

  const chooseMode = (m: CompareMode) => {
    setStoredMode(m);
    try {
      localStorage.setItem(modeKey, m);
    } catch {
      return;
    }
  };
  const layer = (info: ImageInfo, pixels: Pixels | null, label: string, style?: CSSProperties) => (
    <Layer info={info} pixels={pixels} scale={scale} label={label} style={style} />
  );

  let stage: ReactNode;
  if (mode === "side") {
    stage = (
      <div className="grid h-full grid-cols-2 divide-x divide-border">
        <Pane label={t("imageDiff.before")} frame={frame} pan={pan}>
          {layer(old!, oldView, translate("imageDiff.before"))}
        </Pane>
        <Pane label={t("imageDiff.after")} frame={frame} pan={pan}>
          {layer(next!, newView, translate("imageDiff.after"))}
        </Pane>
      </div>
    );
  } else if (mode === "swipe") {
    stage = (
      <Pane frame={frame} pan={pan}>
        {layer(old!, oldView, translate("imageDiff.before"))}
        {layer(next!, newView, translate("imageDiff.after"), { clipPath: `inset(0 0 0 ${swipe}%)` })}
        <div className="pointer-events-none absolute inset-y-0 w-px bg-accent" style={{ left: `${swipe}%` }} />
      </Pane>
    );
  } else if (mode === "onion") {
    stage = (
      <Pane frame={frame} pan={pan}>
        {layer(old!, oldView, translate("imageDiff.before"))}
        {layer(next!, newView, translate("imageDiff.after"), { opacity: opacity / 100 })}
      </Pane>
    );
  } else if (mode === "difference") {
    stage = (
      <Pane frame={frame} pan={pan}>
        <PixelCanvas pixels={heat?.pixels ?? null} label={t("imageDiff.difference")} className="absolute inset-0 size-full" pixelated={scale * width > 1.5 * (heat?.pixels.width ?? width)} />
        {stats && !stats.sizeChanged && stats.boundsWidth > 0 && <Bounds stats={stats} width={width} height={height} />}
      </Pane>
    );
  } else if (mode === "blink") {
    stage = (
      <Pane label={blinkNew ? translate("imageDiff.after") : translate("imageDiff.before")} frame={frame} pan={pan}>
        {blinkNew ? layer(next!, newView, translate("imageDiff.after")) : layer(old!, oldView, translate("imageDiff.before"))}
      </Pane>
    );
  } else {
    const info = (next ?? old)!;
    stage = (
      <Pane label={next ? translate("imageDiff.added") : translate("imageDiff.deleted")} frame={frame} pan={pan}>
        {layer(info, next ? newView : oldView, next ? translate("imageDiff.after") : translate("imageDiff.before"))}
      </Pane>
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-10 shrink-0 items-center gap-2 overflow-x-auto border-b border-border px-3 text-xs">
        {both && (
          <div className="flex rounded-md border border-border p-0.5" role="group" aria-label={t("imageDiff.compareMode")}>
            {modes.map(({ id, label, Icon }) => (
              <ToolButton key={id} active={mode === id} label={label} onClick={() => chooseMode(id)}>
                <Icon className="size-3.5" />
              </ToolButton>
            ))}
          </div>
        )}
        <div className="flex rounded-md border border-border p-0.5" role="group" aria-label={t("imageDiff.channels")}>
          {(["r", "g", "b", "a"] as const).map((c) => (
            <ToolButton key={c} active={channels[c]} label={translate("imageDiff.channel", { toUpperCase: c.toUpperCase() })} onClick={() => setChannels((ch) => ({ ...ch, [c]: !ch[c] }))}>
              <span className="font-mono text-[11px] font-semibold">{c.toUpperCase()}</span>
            </ToolButton>
          ))}
        </div>
        {mode === "swipe" && <Slider label={t("imageDiff.swipePosition")} value={swipe} onChange={setSwipe} />}
        {mode === "onion" && <Slider label={t("imageDiff.afterOpacity")} value={opacity} onChange={setOpacity} />}
        {mode === "difference" && <Slider label={t("imageDiff.tolerance")} value={tolerance} max={255} onChange={setTolerance} />}
        {mode === "difference" && heat && heat.total > 0 && (
          <span className="whitespace-nowrap text-muted-foreground">{t("imageDiff.aboveTolerance", { percent: formatPercent(heat.changed / heat.total) })}</span>
        )}
        <div className="ml-auto flex items-center gap-0.5">
          {stats &&
            (stats.sizeChanged ? (
              <span className="mr-2 whitespace-nowrap rounded-full bg-muted px-2 py-0.5 font-medium">{t("imageDiff.resized")}</span>
            ) : (
              <span className="mr-2 whitespace-nowrap rounded-full bg-muted px-2 py-0.5 font-medium" title={t("imageDiff.pixelsTitle", { changed: stats.changedPixels.toLocaleString(locale()), total: stats.totalPixels.toLocaleString(locale()) })}>
                {t("imageDiff.percentChanged", { percent: formatPercent(stats.changedRatio) })}
              </span>
            ))}
          <ZoomControls zoom={zoom} scale={scale} zoomTo={zoomTo} fit={fit} />
        </div>
      </div>
      {(levels > 1 || faces > 1 || hdr) && (
        <div className="flex h-9 shrink-0 items-center gap-4 overflow-x-auto border-b border-border px-3 text-xs" role="toolbar" aria-label={t("imageDiff.texture")}>
          {levels > 1 && (
            <Picker
              label={t("imageDiff.mipLevel")}
              value={surface.level}
              onChange={(level) => onSurface?.({ ...surface, level })}
              options={Array.from({ length: levels }, (_, l) => [l, translate("imageDiff.mip", { l, value: Math.max(1, baseWidth >> l), value2: Math.max(1, baseHeight >> l) })])}
            />
          )}
          {faces > 1 && (
            <Picker
              label={cube ? translate("imageDiff.face") : translate("imageDiff.layer3")}
              value={surface.face}
              onChange={(face) => onSurface?.({ ...surface, face })}
              options={Array.from({ length: faces }, (_, f) => [f, faceLabel(f, cube)])}
            />
          )}
          {hdr && (
            <>
              <Slider label={t("imageDiff.exposure")} value={exposure} min={-8} max={8} step={0.25} onChange={setExposure} />
              <button type="button" className="w-16 whitespace-nowrap font-mono tabular-nums text-muted-foreground hover:text-foreground" title={t("imageDiff.resetExposure")} onClick={() => setExposure(0)}>
                {exposure > 0 ? "+" : ""}
                {exposure.toFixed(2)} EV
              </button>
              <Picker
                label={t("imageDiff.toneMap")}
                value={curve}
                onChange={setCurve}
                options={[
                  ["clamp", "Clamp"],
                  ["reinhard", "Reinhard"],
                  ["aces", "ACES"],
                ]}
              />
            </>
          )}
        </div>
      )}
      {(old?.thumbnail || next?.thumbnail) && (
        <p role="note" className="shrink-0 border-b border-border px-3 py-1.5 text-[11px] text-muted-foreground">
          {t("imageDiff.thumbnailOnlyThisIsThe")}
        </p>
      )}
      <div ref={stageRef} className="min-h-0 flex-1">
        {stage}
      </div>
      <MetaTable old={old} next={next} stats={stats} />
    </div>
  );
}

// useViewport is the shared pan and zoom of the compare stages: the fit
// scale until the user zooms, wheel zoom, drag to pan, and the frame style
// that centers content of width × height at the current offset.
export function useViewport(fitScale: number, width: number, height: number) {
  const [zoom, setZoom] = useState<number | null>(null);
  const [offset, setOffset] = useState({ x: 0, y: 0 });
  const scale = zoom ?? fitScale;
  const zoomTo = (z: number) => {
    const target = clampZoom(z);
    setOffset((o) => ({ x: (o.x * target) / scale, y: (o.y * target) / scale }));
    setZoom(target);
  };
  const fit = () => {
    setZoom(null);
    setOffset({ x: 0, y: 0 });
  };
  const drag = useRef<{ x: number; y: number } | null>(null);
  const pan: PanHandlers = {
    onPointerDown: (e: PointerEvent<HTMLDivElement>) => {
      drag.current = { x: e.clientX - offset.x, y: e.clientY - offset.y };
      e.currentTarget.setPointerCapture?.(e.pointerId);
    },
    onPointerMove: (e: PointerEvent<HTMLDivElement>) => {
      if (drag.current) setOffset({ x: e.clientX - drag.current.x, y: e.clientY - drag.current.y });
    },
    onPointerUp: () => {
      drag.current = null;
    },
    onWheel: (e: WheelEvent<HTMLDivElement>) => zoomTo(scale * (e.deltaY < 0 ? 1.15 : 1 / 1.15)),
  };
  const frame: CSSProperties = {
    width: width * scale,
    height: height * scale,
    transform: `translate(calc(-50% + ${offset.x}px), calc(-50% + ${offset.y}px))`,
  };
  return { zoom, scale, zoomTo, fit, pan, frame };
}

export function ZoomControls({ zoom, scale, zoomTo, fit }: { zoom: number | null; scale: number; zoomTo: (z: number) => void; fit: () => void }) {
  const { t } = useTranslation();
  return (
    <>
      <ToolButton label={t("imageDiff.zoomOut")} onClick={() => zoomTo(stepZoom(scale, -1))}>
        <ZoomOut className="size-3.5" />
      </ToolButton>
      <span className="w-12 text-center font-mono tabular-nums" aria-label={t("imageDiff.zoomLevel")}>
        {Math.round(scale * 100)}%
      </span>
      <ToolButton label={t("imageDiff.zoomIn")} onClick={() => zoomTo(stepZoom(scale, 1))}>
        <ZoomIn className="size-3.5" />
      </ToolButton>
      <ToolButton label={t("imageDiff.actualSize")} onClick={() => zoomTo(1)}>
        <span className="font-mono text-[11px]">1:1</span>
      </ToolButton>
      <ToolButton label={t("imageDiff.fit")} active={zoom === null} onClick={fit}>
        <Maximize className="size-3.5" />
      </ToolButton>
    </>
  );
}

export type PanHandlers = {
  onPointerDown: (e: PointerEvent<HTMLDivElement>) => void;
  onPointerMove: (e: PointerEvent<HTMLDivElement>) => void;
  onPointerUp: () => void;
  onWheel: (e: WheelEvent<HTMLDivElement>) => void;
};

export function Pane({ label, frame, pan, background = "checkerboard", children }: { label?: string; frame: CSSProperties; pan: PanHandlers; background?: string; children: ReactNode }) {
  return (
    <div className={cn(background, "relative h-full cursor-grab touch-none overflow-hidden active:cursor-grabbing")} data-testid="image-pane" {...pan}>
      <div className="absolute left-1/2 top-1/2" style={frame} data-testid="image-frame">
        {children}
      </div>
      {label && <span className="pointer-events-none absolute left-2 top-2 rounded bg-background/80 px-1.5 py-0.5 text-[11px] font-medium shadow-sm">{label}</span>}
    </div>
  );
}

function Layer({ info, pixels, scale, label, style }: { info: ImageInfo; pixels: Pixels | null; scale: number; label: string; style?: CSSProperties }) {
  const box: CSSProperties = { width: info.width * scale, height: info.height * scale, ...style };
  const pixelated = info.previewWidth > 0 && (info.width * scale) / info.previewWidth > 1.5;
  return (
    <div className="absolute left-0 top-0" style={box}>
      <PixelCanvas pixels={pixels} label={label} className="size-full" pixelated={pixelated} />
    </div>
  );
}

function PixelCanvas({ pixels, label, className, pixelated }: { pixels: Pixels | null; label: string; className?: string; pixelated: boolean }) {
  const ref = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    if (ref.current && pixels) drawPixels(ref.current, pixels);
  }, [pixels]);
  return <canvas ref={ref} role="img" aria-label={label} className={className} style={{ imageRendering: pixelated ? "pixelated" : "auto" }} />;
}

function Bounds({ stats, width, height }: { stats: ImageStats; width: number; height: number }) {
  const { t } = useTranslation();
  const pct = (v: number, of: number) => `${(v / of) * 100}%`;
  return (
    <div
      aria-label={t("imageDiff.changedRegion")}
      className="pointer-events-none absolute border border-dashed border-accent"
      style={{ left: pct(stats.boundsX, width), top: pct(stats.boundsY, height), width: pct(stats.boundsWidth, width), height: pct(stats.boundsHeight, height) }}
    />
  );
}

export function ToolButton({ active, label, onClick, children }: { active?: boolean; label: string; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={active}
      aria-label={label}
      title={label}
      onClick={onClick}
      className={cn("flex h-6 min-w-6 items-center justify-center rounded px-1 text-muted-foreground hover:text-foreground", active && "bg-muted text-foreground")}
    >
      {children}
    </button>
  );
}

type SliderProps = { label: string; value: number; min?: number; max?: number; step?: number; onChange: (v: number) => void };

export function Slider({ label, value, min = 0, max = 100, step = 1, onChange }: SliderProps) {
  return (
    <label className="flex items-center gap-2 whitespace-nowrap text-muted-foreground">
      {label}
      <input type="range" min={min} max={max} step={step} value={value} onChange={(e) => onChange(Number(e.target.value))} className="w-28 accent-[var(--accent)]" />
    </label>
  );
}

function Picker<T extends string | number>({ label, value, options, onChange }: { label: string; value: T; options: [T, string][]; onChange: (v: T) => void }) {
  return (
    <label className="flex items-center gap-2 whitespace-nowrap text-muted-foreground">
      {label}
      <select
        value={String(value)}
        onChange={(e) => onChange(options.find(([v]) => String(v) === e.target.value)![0])}
        className="h-6 rounded border border-border bg-card px-1 text-foreground"
      >
        {options.map(([v, text]) => (
          <option key={String(v)} value={String(v)}>
            {text}
          </option>
        ))}
      </select>
    </label>
  );
}

function useDisplayPixels(info: ImageInfo | null, exposure: number, curve: ToneMap): Pixels | null {
  const raw = usePixels(info?.src);
  const hdr = !!info?.hdr;
  const floats = useMemo(() => (hdr && raw ? unpackHdr(raw) : null), [hdr, raw]);
  return useMemo(() => (floats ? tonemap(floats, exposure, curve) : hdr ? null : raw), [floats, exposure, curve, hdr, raw]);
}

type Row = { label: string; value: (i: ImageInfo) => string; show?: (i: ImageInfo) => boolean };

const rows: Row[] = [
  { label: translate("imageDiff.dimensions"), value: (i) => translate("imageDiff.text", { width: i.width, height: i.height }) },
  { label: translate("imageDiff.format"), value: (i) => i.format.toUpperCase() },
  { label: translate("imageDiff.encoding"), value: (i) => i.encoding || "—", show: (i) => !!i.encoding },
  { label: translate("imageDiff.mipLevels"), value: (i) => String(i.levels), show: (i) => i.levels > 1 },
  { label: translate("imageDiff.faces"), value: (i) => String(i.faces), show: (i) => i.faces > 1 },
  { label: translate("imageDiff.bitDepth"), value: (i) => (i.bitDepth ? `${i.bitDepth}-bit` : "—") },
  { label: translate("imageDiff.alpha"), value: (i) => (i.hasAlpha ? translate("imageDiff.yes") : translate("imageDiff.no")) },
  { label: translate("imageDiff.fileSize"), value: (i) => formatBytes(i.size) },
];

function MetaTable({ old, next, stats }: { old: ImageInfo | null; next: ImageInfo | null; stats: ImageStats | null }) {
  const { t } = useTranslation();
  return (
    <div className="flex shrink-0 flex-wrap items-start gap-x-8 gap-y-2 border-t border-border px-4 py-2 text-[11px]">
      <table aria-label={t("imageDiff.imageDetails")}>
        <thead>
          <tr className="text-muted-foreground">
            <th />
            <th className="px-3 text-left font-medium">{t("imageDiff.before")}</th>
            <th className="px-3 text-left font-medium">{t("imageDiff.after")}</th>
          </tr>
        </thead>
        <tbody>
          {rows.filter((r) => !r.show || [old, next].some((i) => i && r.show!(i))).map((r) => {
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
      {(!!old?.layers?.length || !!next?.layers?.length) && <LayerList old={old?.layers ?? []} next={next?.layers ?? []} />}
      {stats && stats.sizeChanged && <p className="text-muted-foreground">{t("imageDiff.dimensionsChangedSoPixelsAre")}</p>}
      {stats && !stats.sizeChanged && (
        <dl className="grid grid-cols-[auto_auto] gap-x-3 gap-y-0.5">
          <dt className="text-muted-foreground">{t("imageDiff.changedPixels")}</dt>
          <dd className="font-mono">
            {stats.changedPixels.toLocaleString(locale())} ({formatPercent(stats.changedRatio)})
          </dd>
          <dt className="text-muted-foreground">{t("imageDiff.largestChange")}</dt>
          <dd className="font-mono">{stats.maxDelta} / 255</dd>
          <dt className="text-muted-foreground">{t("imageDiff.changedRegion")}</dt>
          <dd className="font-mono">
            {stats.boundsWidth > 0 ? translate("imageDiff.at", { boundsWidth: stats.boundsWidth, boundsHeight: stats.boundsHeight, boundsX: stats.boundsX, boundsY: stats.boundsY }) : "none"}
          </dd>
        </dl>
      )}
    </div>
  );
}

const statusStyle: Record<LayerStatus, { letter: string; className: string; label: string }> = {
  added: { letter: "A", className: "text-success", label: translate("imageDiff.added") },
  removed: { letter: "D", className: "text-danger", label: translate("imageDiff.removed") },
  changed: { letter: "M", className: "text-warning", label: translate("imageDiff.changed") },
  unchanged: { letter: "", className: "", label: translate("imageDiff.unchanged") },
};

function LayerList({ old, next }: { old: ImageLayer[]; next: ImageLayer[] }) {
  const { t } = useTranslation();
  const rows = diffLayers(old, next);
  const changed = rows.filter((r) => r.status !== "unchanged").length;
  return (
    <div className="min-w-56 max-w-md">
      <p className="mb-1 text-muted-foreground">
        {t("imageDiff.layersSummary", { summary: changed === 0 ? t("imageDiff.noLayerChanges") : t("imageDiff.layersChanged", { count: changed }) })}
      </p>
      <ul aria-label={t("imageDiff.layers")} className="max-h-28 overflow-auto">
        {rows.map((r, i) => {
          const style = statusStyle[r.status];
          return (
            <li key={i} className={cn("flex items-center gap-1.5 py-px", r.status === "removed" && "line-through opacity-70")} style={{ paddingLeft: r.layer.depth * 12 }}>
              <span className={cn("w-3 shrink-0 font-mono font-semibold", style.className)} aria-label={style.label}>
                {style.letter}
              </span>
              {r.layer.kind === "group" ? <Folder className="size-3 shrink-0 text-muted-foreground" /> : null}
              <span className="truncate">{r.layer.name}</span>
              {!r.layer.visible && <EyeOff className="size-3 shrink-0 text-muted-foreground" aria-label={t("imageDiff.hidden")} />}
              {r.changes.length > 0 && <span className="truncate text-muted-foreground">{r.changes.join(", ")}</span>}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
