import type { Rating } from '@/api/types'

export const RATINGS: Rating[] = ['again', 'hard', 'good', 'easy']

export type ReviewKeyAction = { type: 'reveal' } | { type: 'rate'; rating: Rating } | null

export interface KeyEventLike {
  key: string
  ctrlKey?: boolean
  metaKey?: boolean
  altKey?: boolean
  target?: { tagName?: string; isContentEditable?: boolean } | null
}

const TYPING = new Set(['TEXTAREA', 'INPUT', 'SELECT'])
const ACTIVATES_ON_SPACE = new Set(['BUTTON', 'A', 'SUMMARY'])

/**
 * What a keypress does in a review session: Space reveals the answer, 1 to 4 rate
 * (only once the answer is shown). Nothing fires while the user types in a field,
 * with a modifier held, or while a rating is being saved. Space is left alone on a
 * focused button, which it already activates.
 */
export function reviewKeyAction(e: KeyEventLike, state: { revealed: boolean; busy: boolean }): ReviewKeyAction {
  if (e.ctrlKey || e.metaKey || e.altKey) return null
  const tag = (e.target?.tagName ?? '').toUpperCase()
  if (TYPING.has(tag) || e.target?.isContentEditable) return null
  if (state.busy) return null
  if (e.key === ' ' || e.key === 'Spacebar') {
    if (state.revealed || ACTIVATES_ON_SPACE.has(tag)) return null
    return { type: 'reveal' }
  }
  if (!state.revealed) return null
  const n = ['1', '2', '3', '4'].indexOf(e.key)
  if (n < 0) return null
  return { type: 'rate', rating: RATINGS[n] as Rating }
}
