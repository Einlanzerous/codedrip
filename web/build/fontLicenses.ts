// The bundled fonts are SIL OFL 1.1, which asks that the licence and the
// copyright notice travel with the font files. This build plugin writes them,
// verbatim from each package, to /licenses/fonts.txt in the built app.
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import type { Plugin } from 'vite'

export const FONT_PACKAGES = [
  { pkg: '@fontsource-variable/space-grotesk', family: 'Space Grotesk' },
  { pkg: '@fontsource-variable/inter', family: 'Inter' },
  { pkg: '@fontsource-variable/jetbrains-mono', family: 'JetBrains Mono' },
] as const

export const FONT_LICENSES_PATH = 'licenses/fonts.txt'

/** The notice text; `from` is a file whose node_modules resolve the packages. */
export function fontLicenseText(from: string): string {
  const require = createRequire(from)
  const parts = FONT_PACKAGES.map(({ pkg, family }) => {
    const text = readFileSync(require.resolve(`${pkg}/LICENSE`), 'utf8').trim()
    return `${family} (${pkg})\n${'='.repeat(family.length + pkg.length + 3)}\n\n${text}\n`
  })
  return `Fonts bundled with CodeDrip, and their licences.\n\n${parts.join('\n\n')}`
}

export function fontLicenses(from: string): Plugin {
  return {
    name: 'codedrip-font-licenses',
    apply: 'build',
    generateBundle() {
      this.emitFile({ type: 'asset', fileName: FONT_LICENSES_PATH, source: fontLicenseText(from) })
    },
  }
}
