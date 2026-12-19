import { useEffect, useState, useSyncExternalStore } from "react";
import type { SvgSide } from "@/api/desktop";
import { readSetting, writeSetting } from "@/lib/settings";

// SVG files stay "text" for the daemon; the desktop app recognises them by
// extension and shows a rendered preview next to the source diff.
export const isSvgPath = (path: string) => /\.svg$/i.test(path);

// Browsers size an SVG without usable width/height/viewBox at 300×150.
export const DEFAULT_SVG_SIZE = { width: 300, height: 150 };

// CSS absolute units in px, as the SVG spec defines them.
const UNITS: Record<string, number> = { "": 1, px: 1, pt: 4 / 3, pc: 16, in: 96, cm: 96 / 2.54, mm: 96 / 25.4, q: 96 / 101.6 };

// svgLength turns a width/height attribute into px. Relative lengths
// (percentages, em, ex) and anything unparsable give null.
export function svgLength(value: string | undefined): number | null {
  const m = /^([+]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?)\s*([a-z]*)$/i.exec((value ?? "").trim());
  if (!m) return null;
  const unit = UNITS[m[2].toLowerCase()];
  const n = Number(m[1]) * (unit ?? Number.NaN);
  return Number.isFinite(n) && n > 0 ? n : null;
}

// svgSize is the size the SVG renders at in an <img>: explicit width and
// height, one of them with the viewBox aspect ratio, the viewBox size, or
// the browser default.
export function svgSize(side: Pick<SvgSide, "width" | "height" | "viewBox"> | null): { width: number; height: number } {
  if (!side) return DEFAULT_SVG_SIZE;
  const w = svgLength(side.width);
  const h = svgLength(side.height);
  const box = side.viewBox;
  const ratio = box ? box.width / box.height : null;
  if (w && h) return { width: w, height: h };
  if (w) return { width: w, height: ratio ? w / ratio : DEFAULT_SVG_SIZE.height };
  if (h) return { width: ratio ? h * ratio : DEFAULT_SVG_SIZE.width, height: h };
  if (box) return { width: box.width, height: box.height };
  return DEFAULT_SVG_SIZE;
}

const round = (n: number) => String(Math.round(n * 100) / 100);

export const formatSvgSize = (size: { width: number; height: number }) => `${round(size.width)} × ${round(size.height)}`;

export const formatViewBox = (side: SvgSide | null) => (side?.viewBox ? [side.viewBox.minX, side.viewBox.minY, side.viewBox.width, side.viewBox.height].map(round).join(" ") : "—");

// svgBlobUrl wraps markup as an image Blob URL. The webview loads it through
// <img>, where an SVG runs no script and fetches nothing, so untrusted
// markup never reaches the DOM. The caller revokes the URL.
export const svgBlobUrl = (text: string): string => URL.createObjectURL(new Blob([text], { type: "image/svg+xml" }));

// useSvgUrl holds a Blob URL for the markup while the component shows it
// and revokes it when the markup changes or the component unmounts.
export function useSvgUrl(text: string | null | undefined): string | null {
  const [url, setUrl] = useState<string | null>(null);
  useEffect(() => {
    if (!text) {
      setUrl(null);
      return;
    }
    const next = svgBlobUrl(text);
    setUrl(next);
    return () => URL.revokeObjectURL(next);
  }, [text]);
  return url;
}

// The viewer opens on the rendered preview or the source diff; the choice is
// global so the diff header (blame, layout) follows it.
export type SvgView = "preview" | "source";
export const SVG_VIEW_KEY = "nipa.svgView";

const listeners = new Set<() => void>();
const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};

export const readSvgView = (): SvgView => (readSetting(SVG_VIEW_KEY) === "source" ? "source" : "preview");

export function setSvgView(view: SvgView) {
  writeSetting(SVG_VIEW_KEY, view === "preview" ? null : view);
  listeners.forEach((l) => l());
}

export const useSvgView = (): SvgView => useSyncExternalStore(subscribe, readSvgView);

export type SvgBackground = "checker" | "light" | "dark";
export const SVG_BACKGROUND_KEY = "nipa.svgBackground";

export function readSvgBackground(): SvgBackground {
  const v = readSetting(SVG_BACKGROUND_KEY);
  return v === "light" || v === "dark" ? v : "checker";
}

export const writeSvgBackground = (bg: SvgBackground) => writeSetting(SVG_BACKGROUND_KEY, bg === "checker" ? null : bg);
