import { describe, expect, it } from 'vitest'
import { splitNumbers, splitQuote } from './highlight'

const hl = (text: string) => splitNumbers(text).filter((p) => p.hl).map((p) => p.t)

describe('splitNumbers', () => {
  it('splits plain text and numbers, keeping every character', () => {
    const text = 'Traefik has 3 entrypoints, and only traffic through the tunnel.'
    const parts = splitNumbers(text)
    expect(parts.map((p) => p.t).join('')).toBe(text)
    expect(parts.filter((p) => p.hl).map((p) => p.t)).toEqual(['3'])
    expect(parts[0]).toEqual({ t: 'Traefik has ', hl: false })
  })

  it('takes a percent sign into the stroke', () => {
    expect(hl('73% of Argosy’s commits')).toEqual(['73%'])
    expect(hl('87.5% recall')).toEqual(['87.5%'])
  })

  it('takes a leading colon, so a port is one stroke', () => {
    expect(hl('Anything that reaches :443 directly')).toEqual([':443'])
    expect(hl('WAN :443 and :8443')).toEqual([':443', ':8443'])
  })

  it('keeps decimals and thousands groups together', () => {
    expect(hl('version 3.14 of 1,024 files')).toEqual(['3.14', '1,024'])
  })

  it('does not swallow a sentence-ending full stop', () => {
    expect(hl('There are 3.')).toEqual(['3'])
    expect(splitNumbers('There are 3.').at(-1)).toEqual({ t: '.', hl: false })
  })

  it('returns nothing for empty text and no strokes for text without digits', () => {
    expect(splitNumbers('')).toEqual([])
    expect(hl('no numbers here')).toEqual([])
  })
})

describe('splitQuote', () => {
  const text = 'entryPoints:\n  websecure:\n    address: ":443"\n  internal:'
  it('finds the quote inside the excerpt', () => {
    const s = splitQuote(text, 'websecure:\n    address: ":443"')
    expect(s.before).toBe('entryPoints:\n  ')
    expect(s.quote).toBe('websecure:\n    address: ":443"')
    expect(s.after).toBe('\n  internal:')
  })
  it('marks nothing when the quote is not in the text', () => {
    expect(splitQuote(text, 'nope')).toEqual({ before: text, quote: '', after: '' })
    expect(splitQuote(text, '')).toEqual({ before: text, quote: '', after: '' })
  })
})
