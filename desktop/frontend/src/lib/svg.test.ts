import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readSetting, writeSetting } from "@/lib/settings";
import {
  DEFAULT_SVG_SIZE,
  formatSvgSize,
  formatViewBox,
  isSvgPath,
  readSvgBackground,
  readSvgView,
  setSvgView,
  SVG_BACKGROUND_KEY,
  SVG_VIEW_KEY,
  svgBlobUrl,
  svgLength,
  svgSize,
  useSvgUrl,
  useSvgView,
  writeSvgBackground,
} from "./svg";

const box = { minX: 0, minY: 0, width: 200, height: 100 };

describe("svg helpers", () => {
  it("recognises SVG paths", () => {
    expect(isSvgPath("ui/logo.svg")).toBe(true);
    expect(isSvgPath("ui/LOGO.SVG")).toBe(true);
    expect(isSvgPath("ui/logo.svgz")).toBe(false);
    expect(isSvgPath("svg/readme.md")).toBe(false);
  });

  it.each([
    ["64", 64],
    [" 32px ", 32],
    ["1.5e1", 15],
    [".5in", 48],
    ["12pt", 16],
    ["1pc", 16],
    ["2.54cm", 96],
    ["25.4mm", 96],
    ["101.6Q", 96],
    ["10", 10],
    ["10.", 10],
    ["+3pt", 4],
    ["1e2px", 100],
    ["1E-1in", 9.6],
    [" 12 px ", 12],
    ["\t7\n", 7],
    ["1.2.3", null],
    ["1e", null],
    [".", null],
    ["+", null],
    ["++1", null],
    ["1 2", null],
    ["10%", null],
    ["50%", null],
    ["2em", null],
    ["0", null],
    ["-4", null],
    ["abc", null],
    ["", null],
    [undefined, null],
  ])("converts the length %s", (value, want) => {
    const got = svgLength(value as string | undefined);
    if (want === null) expect(got).toBeNull();
    else expect(got).toBeCloseTo(want);
  });

  it("sizes an SVG like the browser does", () => {
    expect(svgSize(null)).toEqual(DEFAULT_SVG_SIZE);
    expect(svgSize({ width: "10", height: "20", viewBox: box })).toEqual({ width: 10, height: 20 });
    expect(svgSize({ width: "50", viewBox: box })).toEqual({ width: 50, height: 25 });
    expect(svgSize({ height: "50", viewBox: box })).toEqual({ width: 100, height: 50 });
    expect(svgSize({ width: "50", viewBox: null })).toEqual({ width: 50, height: 150 });
    expect(svgSize({ height: "50", viewBox: null })).toEqual({ width: 300, height: 50 });
    expect(svgSize({ width: "100%", viewBox: box })).toEqual({ width: 200, height: 100 });
    expect(svgSize({ viewBox: null })).toEqual(DEFAULT_SVG_SIZE);
  });

  it("formats sizes and view boxes", () => {
    expect(formatSvgSize({ width: 1 / 3, height: 20 })).toBe("0.33 × 20");
    expect(formatViewBox({ path: "a.svg", size: 1, text: "", viewBox: { minX: -1, minY: 0.5, width: 10, height: 20 } })).toBe("-1 0.5 10 20");
    expect(formatViewBox({ path: "a.svg", size: 1, text: "", viewBox: null })).toBe("—");
    expect(formatViewBox(null)).toBe("—");
  });
});

describe("svg blob URLs", () => {
  const create = vi.fn((_b: Blob) => "blob:one");
  const revoke = vi.fn();
  beforeEach(() => {
    let n = 0;
    create.mockImplementation(() => `blob:${++n}`);
    Object.assign(URL, { createObjectURL: create, revokeObjectURL: revoke });
  });
  afterEach(() => vi.clearAllMocks());

  it("wraps markup as an SVG image blob", () => {
    expect(svgBlobUrl("<svg/>")).toBe("blob:1");
    const blob = create.mock.calls[0][0];
    expect(blob.type).toBe("image/svg+xml");
  });

  it("revokes the URL when the markup changes or the component goes away", () => {
    const { result, rerender, unmount } = renderHook(({ text }: { text: string | null }) => useSvgUrl(text), { initialProps: { text: "<svg/>" as string | null } });
    expect(result.current).toBe("blob:1");
    rerender({ text: "<svg id='b'/>" });
    expect(revoke).toHaveBeenCalledWith("blob:1");
    expect(result.current).toBe("blob:2");
    rerender({ text: null });
    expect(revoke).toHaveBeenCalledWith("blob:2");
    expect(result.current).toBeNull();
    rerender({ text: "<svg/>" });
    unmount();
    expect(revoke).toHaveBeenCalledWith("blob:3");
  });
});

describe("svg settings", () => {
  afterEach(() => {
    setSvgView("preview");
    writeSvgBackground("checker");
  });

  it("opens on the preview and shares the view", () => {
    expect(readSvgView()).toBe("preview");
    const { result } = renderHook(() => useSvgView());
    act(() => setSvgView("source"));
    expect(result.current).toBe("source");
    expect(readSetting(SVG_VIEW_KEY)).toBe("source");
    act(() => setSvgView("preview"));
    expect(readSetting(SVG_VIEW_KEY)).toBeNull();
  });

  it("keeps the background choice", () => {
    expect(readSvgBackground()).toBe("checker");
    writeSvgBackground("dark");
    expect(readSvgBackground()).toBe("dark");
    writeSvgBackground("light");
    expect(readSvgBackground()).toBe("light");
    writeSetting(SVG_BACKGROUND_KEY, "purple");
    expect(readSvgBackground()).toBe("checker");
  });
});
