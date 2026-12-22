import type { CSSProperties } from 'react'
import { Prism } from 'prism-react-renderer'
import type { DiffHunkResponse, DiffLineResponse } from '../../api/models'
import { languageFor } from './language'
import { githubDarkTheme } from './prismTheme'

// This module pulls in Prism. Diffs load it on demand through useDiffHighlight;
// import only its types elsewhere.

export interface CodeSegment {
  text: string
  style?: CSSProperties
}

// A context line belongs to both sides and may be coloured differently on each
// (a comment opened by an added line, say), so the sides are kept apart.
export interface DiffTokens {
  old: Map<DiffLineResponse, CodeSegment[]>
  new: Map<DiffLineResponse, CodeSegment[]>
}

type PrismTokens = ReturnType<typeof Prism.tokenize>

const typeStyles = new Map<string, CSSProperties>()
for (const entry of githubDarkTheme.styles) {
  for (const type of entry.types) {
    typeStyles.set(type, { ...typeStyles.get(type), ...(entry.style as CSSProperties) })
  }
}

// Equal styles share one object, so neighbouring tokens that look the same can
// be merged into one element by comparing references.
const stylesByTypes = new Map<string, CSSProperties | undefined>()
const internedStyles = new Map<string, CSSProperties>()

function styleFor(types: string[]): CSSProperties | undefined {
  const key = types.join(' ')
  if (stylesByTypes.has(key)) return stylesByTypes.get(key)
  const merged: CSSProperties = Object.assign({}, ...types.map((type) => typeStyles.get(type)))
  if (merged.color === githubDarkTheme.plain.color) delete merged.color
  const id = JSON.stringify(merged)
  const style = id === '{}' ? undefined : (internedStyles.get(id) ?? merged)
  if (style) internedStyles.set(id, style)
  stylesByTypes.set(key, style)
  return style
}

// highlightLines tokenizes code as a whole, so constructs spanning lines keep
// their colour, and returns the segments of each line. Their text joins back to
// exactly the input.
export function highlightLines(code: string, language: string): CodeSegment[][] {
  const grammar = Prism.languages[language]
  if (!grammar) return code.split('\n').map((text) => [{ text }])

  const env = { code, grammar, language, tokens: [] as PrismTokens }
  Prism.hooks.run('before-tokenize', env)
  env.tokens = Prism.tokenize(env.code, env.grammar)
  Prism.hooks.run('after-tokenize', env)

  const lines: CodeSegment[][] = [[]]
  const append = (text: string, style: CSSProperties | undefined) => {
    text.split('\n').forEach((part, index) => {
      if (index > 0) lines.push([])
      if (part === '') return
      const line = lines[lines.length - 1]
      const last = line[line.length - 1]
      if (last && last.style === style) last.text += part
      else line.push({ text: part, style })
    })
  }
  const walk = (tokens: PrismTokens, types: string[]) => {
    for (const token of tokens) {
      if (typeof token === 'string') {
        append(token, styleFor(types))
        continue
      }
      const next = types.concat(token.type, token.alias ?? [])
      walk(Array.isArray(token.content) ? (token.content as PrismTokens) : [token.content as string], next)
    }
  }
  walk(env.tokens, [])
  return lines
}

function highlightSide(
  lines: DiffLineResponse[],
  language: string,
  into: Map<DiffLineResponse, CodeSegment[]>,
) {
  const highlighted = highlightLines(lines.map((line) => line.text).join('\n'), language)
  lines.forEach((line, index) => {
    const segments = highlighted[index]
    // Colour is optional, the text is not: never show a line that differs.
    if (segments?.map((segment) => segment.text).join('') === line.text) into.set(line, segments)
  })
}

export function highlightHunks(hunks: DiffHunkResponse[], path: string): DiffTokens {
  const language = languageFor(path)
  const tokens: DiffTokens = { old: new Map(), new: new Map() }
  for (const hunk of hunks) {
    highlightSide(hunk.lines.filter((line) => line.kind !== 'add'), language, tokens.old)
    highlightSide(hunk.lines.filter((line) => line.kind !== 'remove'), language, tokens.new)
  }
  return tokens
}
