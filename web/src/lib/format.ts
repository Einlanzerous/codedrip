import type { CardKind, ThreadMode } from '@/api/types'

/** The 7-character abbreviation of a commit or blob SHA, as the frames show it. */
export function shortSha(sha: string | null | undefined): string {
  return (sha ?? '').slice(0, 7)
}

const MIN = 60_000
const HOUR = 60 * MIN
const DAY = 24 * HOUR

/** "12 min ago", "1 h ago", "yesterday", "3 days ago", "2 weeks ago", "3 months ago". */
export function relativeTime(iso: string | null | undefined, now: number = Date.now()): string {
  if (!iso) return 'never'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return 'never'
  const diff = Math.max(0, now - t)
  if (diff < MIN) return 'just now'
  if (diff < HOUR) return `${Math.floor(diff / MIN)} min ago`
  if (diff < DAY) return `${Math.floor(diff / HOUR)} h ago`
  const days = Math.floor(diff / DAY)
  if (days === 1) return 'yesterday'
  if (days < 14) return `${days} days ago`
  if (days < 60) return `${Math.floor(days / 7)} weeks ago`
  const months = Math.floor(days / 30)
  if (months < 12) return `${months} months ago`
  return `${Math.floor(days / 365)} years ago`
}

const UNIT_SHORT: Record<string, string> = {
  min: 'm',
  mins: 'm',
  minute: 'm',
  minutes: 'm',
  h: 'h',
  hour: 'h',
  hours: 'h',
  day: 'd',
  days: 'd',
  week: 'w',
  weeks: 'w',
  month: 'mo',
  months: 'mo',
  year: 'y',
  years: 'y',
}

/** The phone frame's compact form of an FSRS interval label: "10 min" -> "10m", "4 days" -> "4d". */
export function compactInterval(label: string): string {
  const m = /^\s*(\d+(?:\.\d+)?)\s*([A-Za-z]+)\s*$/.exec(label)
  if (!m) return label
  const unit = UNIT_SHORT[(m[2] ?? '').toLowerCase()]
  return unit ? `${m[1]}${unit}` : label
}

/** "last Good, 9 days" style history line for the grounding pane. */
export function historyText(h: { reviews: number; last_rating: string; last_interval_days: number }): string {
  if (h.reviews === 0) return 'Not reviewed yet'
  const noun = h.reviews === 1 ? 'review' : 'reviews'
  const rating = h.last_rating ? `${h.last_rating.charAt(0).toUpperCase()}${h.last_rating.slice(1)}` : ''
  const d = h.last_interval_days
  const days = d <= 0 ? 'today' : d === 1 ? '1 day' : `${d} days`
  return `${h.reviews} ${noun} · last ${rating || 'rated'}, ${days}`
}

export function pct(v: number | null | undefined): string {
  return v === null || v === undefined ? '—' : `${Math.round(v * 100)}%`
}

/** Weekday name of a YYYY-MM-DD date, read as a calendar date (no timezone shift). */
export function weekday(date: string, locale = 'en-US'): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(date)
  if (!m) return ''
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), 12)
  return d.toLocaleDateString(locale, { weekday: 'long' })
}

export function longDate(date: string, locale = 'en-US'): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(date)
  if (!m) return ''
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), 12)
  return d.toLocaleDateString(locale, { weekday: 'long', month: 'short', day: 'numeric' })
}

export function shortDate(iso: string | null | undefined, locale = 'en-US'): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleDateString(locale, { month: 'short', day: 'numeric' })
}

export const KIND_LABEL: Record<CardKind, string> = {
  recall: 'Recall',
  explain_why: 'Explain the why',
  spot_risk: 'Spot the risk',
  trace_path: 'Trace the path',
  trade_off: 'Trade-off',
}

export function kindLabel(kind: CardKind | undefined): string {
  return kind ? (KIND_LABEL[kind] ?? kind) : ''
}

export const MODE_LABEL: Record<ThreadMode, string> = {
  explain: 'Explain this to me',
  deeper: 'Go deeper on a topic',
  revisit: 'Revisit a decision',
}

/** "gemma/gemma4:31b" -> "gemma4:31b", for the footer lines. */
export function modelName(label: string | undefined): string {
  if (!label) return 'unknown'
  const i = label.indexOf('/')
  return i >= 0 ? label.slice(i + 1) : label
}
