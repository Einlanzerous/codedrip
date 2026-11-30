import { describe, expect, it } from 'vitest'
import type { User } from '@/api'
import { showsOwnerUI, signedInText } from './access'

const local: User = { id: 'local', email: '', owner: true, via: 'local' }
const ownerViaAccess: User = { id: 'local', email: 'owner@example.com', owner: true, via: 'access' }
const learner: User = { id: 'alice@example.com', email: 'alice@example.com', owner: false, via: 'access' }

describe('showsOwnerUI', () => {
  it('shows the owner actions to the owner on either path', () => {
    expect(showsOwnerUI(local)).toBe(true)
    expect(showsOwnerUI(ownerViaAccess)).toBe(true)
  })

  it('hides them from a learner, and until /me has answered', () => {
    expect(showsOwnerUI(learner)).toBe(false)
    expect(showsOwnerUI(null)).toBe(false)
    expect(showsOwnerUI(undefined)).toBe(false)
  })
})

describe('signedInText', () => {
  it("says the local path is the owner's deck", () => {
    expect(signedInText(local)).toEqual({ who: 'Local', note: "this is the owner's deck" })
  })

  it('names an Access user, owner or not, and says the progress is theirs', () => {
    expect(signedInText(learner)).toEqual({ who: 'alice@example.com', note: 'your progress is your own' })
    expect(signedInText(ownerViaAccess)).toEqual({ who: 'owner@example.com', note: 'your progress is your own' })
  })

  it('says nothing before /me answers', () => {
    expect(signedInText(null)).toBeNull()
  })
})
