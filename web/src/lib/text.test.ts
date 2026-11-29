import { describe, expect, it } from 'vitest'
import { parseRich } from './richtext'
import { completeMention, mentionQuery, parseMentions, removeMention } from './mentions'

describe('parseRich', () => {
  it('splits paragraphs and marks inline code', () => {
    const blocks = parseRich('Send `Host: argosy` to it.\n\nClose the forward.')
    expect(blocks).toHaveLength(2)
    expect(blocks[0]).toEqual([
      { t: 'Send ', code: false },
      { t: 'Host: argosy', code: true },
      { t: ' to it.', code: false },
    ])
  })
  it('keeps an unclosed backtick as text and never produces HTML', () => {
    expect(parseRich('a `b')).toEqual([[{ t: 'a ', code: false }, { t: '`b', code: false }]])
    expect(parseRich('<b>x</b>')).toEqual([[{ t: '<b>x</b>', code: false }]])
    expect(parseRich('  \n\n ')).toEqual([])
  })
})

describe('mentions', () => {
  const ids = ['drydock', 'construct-server']
  it('finds @source and @source/path and flags unknown sources', () => {
    const m = parseMentions('Look at @drydock and @construct-server/docs/net.md, also @nope', ids)
    expect(m.map((x) => x.value)).toEqual(['drydock', 'construct-server/docs/net.md', 'nope'])
    expect(m[1]).toMatchObject({ source: 'construct-server', path: 'docs/net.md', known: true })
    expect(m[2]?.known).toBe(false)
  })
  it('ignores an email address and de-duplicates', () => {
    expect(parseMentions('mail me@drydock.io', ids)).toEqual([])
    expect(parseMentions('@drydock @drydock', ids)).toHaveLength(1)
  })
  it('completes and removes a mention', () => {
    expect(mentionQuery('what about @dry')).toBe('dry')
    expect(mentionQuery('what about @dry ')).toBeNull()
    expect(completeMention('what about @dry', 'drydock')).toBe('what about @drydock ')
    expect(removeMention('what about @drydock now', '@drydock')).toBe('what about now')
  })
})
