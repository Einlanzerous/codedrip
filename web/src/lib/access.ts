// Who may see what. The server refuses owner-only routes with 403 whatever the
// UI shows; this only keeps a learner from being offered buttons that would be
// refused.
import type { User } from '@/api'

/**
 * Owner-only UI (Triage, flag, sync, the estate file, cards from a chat) shows
 * only once /me has said this is the owner. Until then it stays hidden, so a
 * learner never sees it flash in.
 */
export function showsOwnerUI(me: User | null | undefined): boolean {
  return me?.owner === true
}

/** The popover footer's line about who is signed in. */
export function signedInText(me: User | null | undefined): { who: string; note: string } | null {
  if (!me) return null
  if (me.via === 'local') return { who: 'Local', note: "this is the owner's deck" }
  return { who: me.email, note: 'your progress is your own' }
}
