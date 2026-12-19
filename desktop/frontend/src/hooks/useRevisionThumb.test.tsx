import type { ReactNode } from "react";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const api = vi.hoisted(() => ({ imageDiff: vi.fn(), svgDiff: vi.fn() }));
vi.mock("@/api/desktop", () => ({ desktop: api }));

import { viewerKey } from "@/components/changes/ImageDiff";
import type { FileDiff } from "@/api/desktop";
import { useRevisionThumb } from "./useRevisionThumb";

const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>{children}</QueryClientProvider>
);

beforeEach(() => {
  Object.assign(URL, { createObjectURL: vi.fn(() => "blob:thumb"), revokeObjectURL: vi.fn() });
});
afterEach(() => vi.clearAllMocks());

describe("useRevisionThumb", () => {
  it("decodes images through the image preview", async () => {
    api.imageDiff.mockResolvedValue({ old: null, new: { src: "data:image/png;base64,AA", hdr: false } });
    const { result } = renderHook(() => useRevisionThumb("/r", "art/a.png", "c1"), { wrapper });
    await waitFor(() => expect(result.current.src).toBe("data:image/png;base64,AA"));
    expect(api.imageDiff).toHaveBeenCalledWith("/r", null, { source: "revision", revision: "c1", path: "art/a.png" }, { maxSize: 128 });
    expect(api.svgDiff).not.toHaveBeenCalled();
  });

  it("skips HDR previews and reports failures", async () => {
    api.imageDiff.mockResolvedValueOnce({ old: null, new: { src: "data:x", hdr: true } });
    const hdr = renderHook(() => useRevisionThumb("/r", "art/a.exr", "c1"), { wrapper });
    await waitFor(() => expect(hdr.result.current.isPending).toBe(false));
    expect(hdr.result.current.src).toBeNull();
    api.imageDiff.mockRejectedValueOnce(new Error("gone"));
    const gone = renderHook(() => useRevisionThumb("/r", "art/b.png", "c1"), { wrapper });
    await waitFor(() => expect(gone.result.current.isError).toBe(true));
  });

  it("renders SVG markup from a revoked-on-unmount blob", async () => {
    api.svgDiff.mockResolvedValue({ old: null, new: { path: "ui/logo.svg", size: 6, text: "<svg/>", viewBox: null } });
    const { result, unmount } = renderHook(() => useRevisionThumb("/r", "ui/logo.svg", "c2"), { wrapper });
    await waitFor(() => expect(result.current.src).toBe("blob:thumb"));
    expect(api.svgDiff).toHaveBeenCalledWith("/r", null, { source: "revision", revision: "c2", path: "ui/logo.svg" });
    expect(api.imageDiff).not.toHaveBeenCalled();
    unmount();
    expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:thumb");
  });

  it("caches SVG markup apart from the SVG viewer's commit diff", async () => {
    // The thumbnail fetches only the new side (old=null); the viewer of the
    // same commit diff must not be served that one-sided result.
    api.svgDiff.mockResolvedValue({ old: null, new: { path: "ui/logo.svg", size: 6, text: "<svg/>", viewBox: null } });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const shared = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    const { result } = renderHook(() => useRevisionThumb("/r", "ui/logo.svg", "c2"), { wrapper: shared });
    await waitFor(() => expect(result.current.src).toBe("blob:thumb"));
    const diff = { path: "ui/logo.svg", newRevision: "c2" } as FileDiff;
    expect(viewerKey("/r", diff, "svg")).toEqual(["commit", "/r", "c2", "ui/logo.svg", "svg"]);
    expect(client.getQueryData(viewerKey("/r", diff, "svg"))).toBeUndefined();
    expect(client.getQueryData(["commit", "/r", "c2", "ui/logo.svg", "svg-thumb"])).toBeDefined();
  });
});
