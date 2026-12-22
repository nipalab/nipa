import { startTransition, useEffect, useMemo, useState } from 'react'
import type { DiffHunkResponse } from '../../api/models'
import type { DiffTokens } from './highlight'
import { languageFor } from './language'

// Past these sizes a file's diff stays plain: tokenizing it, and the extra
// elements the colours need, would make the page sluggish. A very long line is
// usually minified code, where the regex grammars are slowest.
export const MAX_HIGHLIGHT_LINES = 3000
export const MAX_HIGHLIGHT_CHARS = 200_000
export const MAX_HIGHLIGHT_LINE_CHARS = 2000

export function canHighlight(hunks: DiffHunkResponse[], path: string): boolean {
  if (languageFor(path) === 'plain') return false
  let lines = 0
  let chars = 0
  for (const hunk of hunks) {
    lines += hunk.lines.length
    if (lines > MAX_HIGHLIGHT_LINES) return false
    for (const line of hunk.lines) {
      if (line.text.length > MAX_HIGHLIGHT_LINE_CHARS) return false
      chars += line.text.length
    }
    if (chars > MAX_HIGHLIGHT_CHARS) return false
  }
  return lines > 0
}

type Highlighter = (hunks: DiffHunkResponse[], path: string) => DiffTokens

let loaded: Highlighter | null = null

async function loadHighlighter(): Promise<Highlighter> {
  loaded = (await import('./highlight')).highlightHunks
  return loaded
}

// useDiffHighlight returns the syntax colours of a file's hunks, or null while
// Prism loads, when it is not enabled and when the file should stay plain. The
// diff is readable without it, so a failed load is not an error.
export function useDiffHighlight(hunks: DiffHunkResponse[], path: string, enabled = true): DiffTokens | null {
  const wanted = useMemo(() => enabled && canHighlight(hunks, path), [enabled, hunks, path])
  const [highlighter, setHighlighter] = useState<Highlighter | null>(() => loaded)

  useEffect(() => {
    if (!wanted || highlighter) return
    let active = true
    loadHighlighter().then(
      (next) => {
        // A transition keeps the page responsive while many files get coloured.
        if (active) startTransition(() => setHighlighter(() => next))
      },
      () => undefined,
    )
    return () => {
      active = false
    }
  }, [wanted, highlighter])

  return useMemo(() => (wanted && highlighter ? highlighter(hunks, path) : null), [wanted, highlighter, hunks, path])
}
