export interface RichPart {
  t: string
  code: boolean
}

export type RichBlock = RichPart[]

/**
 * A deliberately minimal formatter for model-written text: paragraphs (blank-line
 * separated) and `inline code`. Everything else is text. The parts are rendered as
 * Vue text nodes, never as HTML.
 */
export function parseRich(body: string): RichBlock[] {
  return body
    .replace(/\r\n/g, '\n')
    .split(/\n{2,}/)
    .map((p) => p.trim())
    .filter((p) => p !== '')
    .map((p) => {
      const parts: RichPart[] = []
      const segs = p.split('`')
      // An odd number of backticks leaves the last run unclosed: keep it as text.
      const closed = segs.length % 2 === 1 ? segs.length : segs.length - 1
      segs.forEach((s, i) => {
        if (s === '') return
        const code = i % 2 === 1 && i < closed
        parts.push({ t: code ? s : i % 2 === 1 ? `\`${s}` : s, code })
      })
      return parts
    })
}
