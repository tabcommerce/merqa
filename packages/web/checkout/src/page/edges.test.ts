// One hairline at a time: neighbouring blocks never both draw the line between them, and a focused or
// invalid control keeps its own 1px border instead of stacking a second solid one around it.
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const read = (file: string) => readFileSync(new URL(file, import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
const page = read('./checkout.css')
const sheets = { page, purchase: read('../purchase/purchase.css'), element: read('../element/element.css') }
/** Every rule whose selector list ends a compound with `selector`, media queries included. */
const rules = (css: string, selector: string) =>
  [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].filter(([, s]) => s!.split(',').some((part) => part.trim().endsWith(selector))).map(([, , body]) => body!)

describe('checkout edges', () => {
  it('draws one line between the header and the order summary under it', () => {
    expect(rules(page, '.merqa-co-header').join()).toContain('border-block-end: 1px solid')
    const stacked = rules(page, '.merqa-co-aside').filter((body) => body.includes('order: -1'))
    expect(stacked).toHaveLength(2) // one column, and narrow screens
    for (const body of stacked) {
      expect(body).toContain('border-block-end: 1px solid')
      expect(body).not.toMatch(/border-block(-start)?:/)
    }
  })

  it.each(Object.entries(sheets))('%s: rings are translucent halos, never a second solid border', (_, css) => {
    const spreads = [...css.matchAll(/box-shadow:\s*0 0 0 \S+ ([^;}]+)/g)].map((m) => m[1]!.trim())
    expect(spreads.length).toBeGreaterThan(0)
    for (const color of spreads) expect(color).toMatch(/^var\(--(co-ring|co-error-ring|merqa-pay-ring)\)$/)
    for (const [, value] of css.matchAll(/--(?:co-ring|co-error-ring|merqa-pay-ring):\s*([^;]+);/g)) expect(value).toMatch(/transparent\)$/)
  })

  it('keeps keyboard focus visible on fields, choices and in forced colours', () => {
    for (const css of [page, sheets.element]) {
      const focus = rules(css, '.merqa-co-input:focus').join()
      expect(focus).toMatch(/border-color: var\(--(co|merqa-pay)-accent\)/)
      expect(focus).toContain('outline: 2px solid transparent')
      expect(rules(css, '.merqa-co-tile__input:focus-visible ~ .merqa-co-tile__mark').join()).toMatch(/outline: 2px solid var/)
    }
  })

  it('keeps 16px inputs, so phones do not zoom', () => {
    expect(rules(page, '.merqa-co-textarea').join()).toContain('font-size: 16px')
    expect(rules(sheets.element, '.merqa-co-input').join()).toContain('font-size: max(16px, 1em)')
  })
})
