// The account center's colours come from the brand's per-surface palette
// (customer-account-pages.md): header, page, cards and sign-in each map --merqa-<surface>-* onto
// --ac-*, the kit's tokens are set from those, and no rule holds a fixed neutral.
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const css = readFileSync(new URL('./styles.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')

describe('account styles surfaces', () => {
  it('holds no fixed colour outside the palette fallbacks', () => {
    const fixed = css.split('\n').flatMap((line, i) => {
      if (line.startsWith('@import')) return []
      const rest = line.replace(/var\(--merqa-[a-z0-9-]+, #[0-9a-fA-F]{3,8}\)/g, '').replace(/\.merqa-pv-[a-z]+ \{[^}]*\}/g, '')
      return /#[0-9a-fA-F]{3,8}\b|rgba?\(/.test(rest) ? [`${i + 1}: ${line.trim()}`] : []
    })
    expect(fixed).toEqual([])
  })

  it('gives the header, page, cards and sign-in their own surface', () => {
    for (const [selector, surface] of [['.merqa-ac-header {', 'ac-header'], ['body.merqa-ac-body {', 'ac-main'], ['.loom-Toast {', 'ac-section'], ['body.merqa-ac-body--auth {', 'signin']] as [string, string][]) {
      const block = css.slice(css.indexOf(selector))
      expect(block.slice(0, block.indexOf('}'))).toContain(`--ac-bg: var(--merqa-${surface}-bg`)
    }
    // The kit's toast is an ink card: the section text colour must not reach it.
    expect(css).toMatch(/\.loom-Toast\.loom-Toast--dark \{ color: var\(--p-color-text-inverse\); \}/)
    // Cards draw the section colours, not white.
    for (const card of ['order-card', 'product']) expect(css).toMatch(new RegExp(`\\.merqa-ac-${card} \\{[^}]*background: var\\(--ac-bg\\)`))
  })
})
