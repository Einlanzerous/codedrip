// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { fileURLToPath } from 'node:url'
import { FONT_PACKAGES, fontLicenseText } from './fontLicenses'

describe('fontLicenses', () => {
  it('carries the OFL text of every bundled family', () => {
    const text = fontLicenseText(fileURLToPath(new URL('../package.json', import.meta.url)))
    for (const { family } of FONT_PACKAGES) expect(text).toContain(family)
    expect(text).toContain('SIL OPEN FONT LICENSE')
  })
})
