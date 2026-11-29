export interface TextPart {
  t: string
  hl: boolean
}

// The frame's own rule (Main.dc.html): a number is an optional colon, digits, any
// number of ".digits" or ",digits" groups, and an optional percent sign. So "73%",
// ":443", "3.14" and "1,024" are one stroke each. The colon is part of the match,
// which is why a port highlights as ":443".
const NUMBER = /(:?\d+(?:[.,]\d+)*%?)/

/** Splits a fact's text into plain runs and the numbers the highlighter strokes. */
export function splitNumbers(text: string): TextPart[] {
  return text
    .split(NUMBER)
    .filter((t) => t !== '')
    .map((t) => ({ t, hl: /\d/.test(t) }))
}

export interface QuoteSplit {
  before: string
  quote: string
  after: string
}

/** Finds the quote inside the excerpt text so the grounding pane can mark it. */
export function splitQuote(text: string, quote: string): QuoteSplit {
  const q = quote.trim()
  if (!q) return { before: text, quote: '', after: '' }
  const i = text.indexOf(q)
  if (i < 0) return { before: text, quote: '', after: '' }
  return { before: text.slice(0, i), quote: q, after: text.slice(i + q.length) }
}
