import { describe, expect, it } from 'vitest'
import { compactInterval, historyText, longDate, modelName, pct, relativeTime, shortSha, weekday } from './format'

describe('shortSha', () => {
  it('abbreviates to seven characters', () => {
    expect(shortSha('4e1c0aa5d29b7f31c0de4e1c0aa5d29b7f31c0de')).toBe('4e1c0aa')
    expect(shortSha('abc')).toBe('abc')
    expect(shortSha(null)).toBe('')
    expect(shortSha(undefined)).toBe('')
  })
})

describe('relativeTime', () => {
  const now = Date.parse('2026-11-29T12:00:00Z')
  const ago = (ms: number) => new Date(now - ms).toISOString()
  it('reads the way the frames do', () => {
    expect(relativeTime(ago(20_000), now)).toBe('just now')
    expect(relativeTime(ago(12 * 60_000), now)).toBe('12 min ago')
    expect(relativeTime(ago(3_600_000), now)).toBe('1 h ago')
    expect(relativeTime(ago(30 * 3_600_000), now)).toBe('yesterday')
    expect(relativeTime(ago(3 * 86_400_000), now)).toBe('3 days ago')
    expect(relativeTime(ago(15 * 86_400_000), now)).toBe('2 weeks ago')
    expect(relativeTime(ago(90 * 86_400_000), now)).toBe('3 months ago')
    expect(relativeTime(ago(800 * 86_400_000), now)).toBe('2 years ago')
  })
  it('says never for a missing or bad timestamp, and clamps the future', () => {
    expect(relativeTime(null, now)).toBe('never')
    expect(relativeTime('nonsense', now)).toBe('never')
    expect(relativeTime(new Date(now + 60_000).toISOString(), now)).toBe('just now')
  })
})

describe('compactInterval', () => {
  it('shortens the interval labels for the phone rating bar', () => {
    expect(compactInterval('10 min')).toBe('10m')
    expect(compactInterval('4 days')).toBe('4d')
    expect(compactInterval('1 day')).toBe('1d')
    expect(compactInterval('2 weeks')).toBe('2w')
    expect(compactInterval('3 months')).toBe('3mo')
    expect(compactInterval('1 year')).toBe('1y')
  })
  it('leaves a label it does not understand alone', () => {
    expect(compactInterval('soon')).toBe('soon')
  })
})

describe('historyText', () => {
  it('writes the card history line', () => {
    expect(historyText({ reviews: 6, last_rating: 'good', last_interval_days: 9 })).toBe('6 reviews · last Good, 9 days')
    expect(historyText({ reviews: 1, last_rating: 'hard', last_interval_days: 1 })).toBe('1 review · last Hard, 1 day')
    expect(historyText({ reviews: 0, last_rating: '', last_interval_days: 0 })).toBe('Not reviewed yet')
  })
})

describe('small formatters', () => {
  it('formats percentages', () => {
    expect(pct(0.87)).toBe('87%')
    expect(pct(0.5)).toBe('50%')
    expect(pct(null)).toBe('—')
  })
  it('names the weekday of a calendar date without a timezone shift', () => {
    expect(weekday('2026-11-29')).toBe('Sunday')
    expect(longDate('2026-11-29')).toBe('Sunday, Nov 29')
    expect(weekday('bad')).toBe('')
  })
  it('drops the provider from a label', () => {
    expect(modelName('gemma/gemma4:31b')).toBe('gemma4:31b')
    expect(modelName('claude')).toBe('claude')
    expect(modelName(undefined)).toBe('unknown')
  })
})
