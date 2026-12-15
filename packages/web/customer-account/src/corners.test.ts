// The account center's corners are not branded (customer-account-pages.md "Brand"): it keeps the component kit's
// rounded corners (its radius tokens, 8px fields and 12px cards) under every theme, so a square theme
// cannot leave square order cards beside the kit's rounded cards of an order's page.
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const css = readFileSync(new URL('./styles.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')

describe('account styles corners', () => {
  it('never reads the theme radius', () => {
    expect(css).not.toContain('--merqa-radius')
  })

  it('leaves the radius tokens to the kit', () => {
    expect(css.match(/--p-border-radius-[a-z0-9-]+\s*:/g) ?? []).toEqual([])
  })

  it('draws its own cards on the card radius', () => {
    for (const selector of ['.merqa-ac-order-card {', '.merqa-ac-product {']) {
      const block = css.slice(css.indexOf(selector))
      expect(block.slice(0, block.indexOf('}'))).toContain('border-radius: var(--p-border-radius-300')
    }
  })
})
