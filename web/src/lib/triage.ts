import type { Item } from '@/api/types'

/**
 * Why an item cannot be approved, or null when it can. A blocked item, or one with
 * any failed grounding check, is never approvable (CLAUDE.md invariant 1); the API
 * refuses it too, with the `blocked` code, and the UI mirrors that so the button is
 * disabled and the reason is on screen instead of behind a failed click.
 */
export function approveBlock(item: Pick<Item, 'state' | 'block_reason' | 'checks'>): string | null {
  const failed = item.checks.find((c) => c.outcome === 'fail')
  if (item.state === 'blocked' || failed) {
    return item.block_reason || failed?.detail || failed?.title || 'It failed a grounding check, so it cannot be approved.'
  }
  return null
}

export type ItemStatus = { label: string; tone: 'ok' | 'warn' | 'bad' }

/** The right-hand word on a triage list row: ready, blocked, "1 inferred", stale, flagged. */
export function itemStatus(item: Pick<Item, 'state' | 'claims'>): ItemStatus {
  if (item.state === 'blocked') return { label: 'blocked', tone: 'bad' }
  if (item.state === 'stale') return { label: 'stale', tone: 'warn' }
  if (item.state === 'flagged') return { label: 'flagged', tone: 'bad' }
  const inferred = item.claims.filter((c) => c.status === 'inferred').length
  if (inferred > 0) return { label: `${inferred} inferred`, tone: 'warn' }
  return { label: 'ready', tone: 'ok' }
}
