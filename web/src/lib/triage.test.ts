import { describe, expect, it } from 'vitest'
import type { Check, Claim } from '@/api/types'
import { approveBlock, itemStatus } from './triage'

const pass = (id: string): Check => ({ id, outcome: 'pass', title: id, detail: '' })

describe('approveBlock', () => {
  it('allows an item whose checks pass', () => {
    expect(approveBlock({ state: 'proposed', checks: [pass('quote_match'), pass('claims')] })).toBeNull()
  })

  it('allows an item with a warning only', () => {
    expect(approveBlock({ state: 'proposed', checks: [{ id: 'claims', outcome: 'warn', title: '1 claim inferred', detail: 'x' }] })).toBeNull()
  })

  it('refuses a blocked item and gives its reason', () => {
    expect(approveBlock({ state: 'blocked', block_reason: 'no citation found', checks: [] })).toBe('no citation found')
  })

  it('refuses an item with a failed check even if its state says proposed', () => {
    const checks: Check[] = [{ id: 'quote_match', outcome: 'fail', title: 'Quote does not match', detail: 'Excerpt not found at the pinned SHA' }]
    expect(approveBlock({ state: 'proposed', checks })).toBe('Excerpt not found at the pinned SHA')
  })

  it('always gives some reason for a blocked item', () => {
    expect(approveBlock({ state: 'blocked', checks: [] })).toMatch(/grounding check/)
  })
})

describe('itemStatus', () => {
  const claim = (status: Claim['status']): Claim => ({ text: 't', status, citation: null })
  it('ranks blocked, stale, flagged, inferred, ready', () => {
    expect(itemStatus({ state: 'blocked', claims: [] })).toEqual({ label: 'blocked', tone: 'bad' })
    expect(itemStatus({ state: 'stale', claims: [] }).label).toBe('stale')
    expect(itemStatus({ state: 'flagged', claims: [] }).label).toBe('flagged')
    expect(itemStatus({ state: 'proposed', claims: [claim('verified'), claim('inferred')] })).toEqual({ label: '1 inferred', tone: 'warn' })
    expect(itemStatus({ state: 'proposed', claims: [claim('verified')] })).toEqual({ label: 'ready', tone: 'ok' })
  })
})
