export interface Mention {
  /** As typed, "@source" or "@source/path". */
  raw: string
  /** What the API takes: "source" or "source/path". */
  value: string
  source: string
  path: string
  /** Whether `source` is one of the estate's source ids. */
  known: boolean
}

const MENTION = /(^|\s)@([A-Za-z0-9._-]+)((?:\/[^\s@]*)?)/g

/** Finds the `@source` and `@source/path` mentions typed into a message. */
export function parseMentions(text: string, sourceIds: readonly string[]): Mention[] {
  const out: Mention[] = []
  const seen = new Set<string>()
  for (const m of text.matchAll(MENTION)) {
    const source = (m[2] ?? '').replace(/[.]+$/, '')
    const path = (m[3] ?? '').replace(/^\//, '').replace(/[.,;:!?)]+$/, '')
    const value = path ? `${source}/${path}` : source
    if (seen.has(value)) continue
    seen.add(value)
    out.push({ raw: `@${value}`, value, source, path, known: sourceIds.includes(source) })
  }
  return out
}

/** The `@fragment` being typed at the end of the text, or null. Used for completion. */
export function mentionQuery(text: string): string | null {
  const m = /(?:^|\s)@([A-Za-z0-9._-]*)$/.exec(text)
  return m ? (m[1] ?? '') : null
}

/** Replaces the trailing `@fragment` with a completed `@source `. */
export function completeMention(text: string, source: string): string {
  return text.replace(/(^|\s)@[A-Za-z0-9._-]*$/, `$1@${source} `)
}

/** Removes one mention (by its raw text) from the message. */
export function removeMention(text: string, raw: string): string {
  const escaped = raw.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  return text.replace(new RegExp(`(^|\\s)${escaped}(?=\\s|$)`), '$1').replace(/ {2,}/g, ' ').trimStart()
}
