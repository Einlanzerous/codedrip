import { describe, expect, it } from 'vitest'
import { routes } from './router'

describe('router', () => {
  it('declares the six top-level routes', () => {
    expect(routes.map((r) => r.path)).toEqual(['/', '/review', '/stats', '/triage', '/chat', '/estate'])
  })
})
