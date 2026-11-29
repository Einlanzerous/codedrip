import { describe, expect, it } from 'vitest'
import { reviewKeyAction } from './keys'

const idle = { revealed: false, busy: false }
const shown = { revealed: true, busy: false }

describe('reviewKeyAction', () => {
  it('reveals on Space before the answer is shown, and not after', () => {
    expect(reviewKeyAction({ key: ' ' }, idle)).toEqual({ type: 'reveal' })
    expect(reviewKeyAction({ key: ' ' }, shown)).toBeNull()
  })

  it('rates with 1 to 4 only after the reveal', () => {
    for (const k of ['1', '2', '3', '4']) expect(reviewKeyAction({ key: k }, idle)).toBeNull()
    expect(reviewKeyAction({ key: '1' }, shown)).toEqual({ type: 'rate', rating: 'again' })
    expect(reviewKeyAction({ key: '2' }, shown)).toEqual({ type: 'rate', rating: 'hard' })
    expect(reviewKeyAction({ key: '3' }, shown)).toEqual({ type: 'rate', rating: 'good' })
    expect(reviewKeyAction({ key: '4' }, shown)).toEqual({ type: 'rate', rating: 'easy' })
    expect(reviewKeyAction({ key: '5' }, shown)).toBeNull()
  })

  it('ignores keys typed into the answer field', () => {
    const typing = { tagName: 'TEXTAREA' }
    expect(reviewKeyAction({ key: ' ', target: typing }, idle)).toBeNull()
    expect(reviewKeyAction({ key: '2', target: typing }, shown)).toBeNull()
    expect(reviewKeyAction({ key: '2', target: { tagName: 'INPUT' } }, shown)).toBeNull()
    expect(reviewKeyAction({ key: '2', target: { tagName: 'DIV', isContentEditable: true } }, shown)).toBeNull()
  })

  it('leaves Space to a focused button, which it already presses', () => {
    expect(reviewKeyAction({ key: ' ', target: { tagName: 'BUTTON' } }, idle)).toBeNull()
    expect(reviewKeyAction({ key: '3', target: { tagName: 'BUTTON' } }, shown)).toEqual({ type: 'rate', rating: 'good' })
  })

  it('ignores shortcuts with a modifier and keys while a rating is saving', () => {
    expect(reviewKeyAction({ key: '1', ctrlKey: true }, shown)).toBeNull()
    expect(reviewKeyAction({ key: '1', metaKey: true }, shown)).toBeNull()
    expect(reviewKeyAction({ key: '1' }, { revealed: true, busy: true })).toBeNull()
  })
})
