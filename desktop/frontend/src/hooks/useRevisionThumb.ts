import { useQuery } from "@tanstack/react-query";
import { desktop } from "@/api/desktop";
import { withAbort } from "@/lib/abort";
import { isSvgPath, useSvgUrl } from "@/lib/svg";

export type RevisionThumb = { src: string | null; isPending: boolean; isError: boolean };

// useRevisionThumb is the small preview of a file at a pushed revision: a
// decoded image through ImageDiff, or for SVG the markup as a Blob URL
// (revoked when the thumbnail goes away), rendered by the webview.
export function useRevisionThumb(root: string, path: string, commit: string): RevisionThumb {
  const svg = isSvgPath(path);
  const ref = { source: "revision", revision: commit, path };
  const image = useQuery({
    queryKey: ["commit", root, commit, path, "thumb"],
    queryFn: ({ signal }) => withAbort(signal, desktop.imageDiff(root, null, ref, { maxSize: 128 })),
    enabled: !svg,
    staleTime: Infinity,
    retry: false,
  });
  // "svg-thumb", not "svg": the SVG viewer caches the commit diff (both
  // sides) under viewerKey(..., "svg"), and this one-sided fetch must not
  // stand in for it.
  const markup = useQuery({
    queryKey: ["commit", root, commit, path, "svg-thumb"],
    queryFn: ({ signal }) => withAbort(signal, desktop.svgDiff(root, null, ref)),
    enabled: svg,
    staleTime: Infinity,
    retry: false,
  });
  const svgUrl = useSvgUrl(svg ? markup.data?.new?.text : null);
  if (svg) return { src: svgUrl, isPending: markup.isPending, isError: markup.isError };
  const info = image.data?.new;
  return { src: info && !info.hdr && info.src ? info.src : null, isPending: image.isPending, isError: image.isError };
}
