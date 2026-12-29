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

/** One rule of checkout.css, by its whole selector. */
const rule = (selector: string) => page.split('\n' + selector + ' {')[1]?.split('}')[0] ?? ''

describe('checkout words and controls', () => {
  it('wraps long words and names instead of cutting them', () => {
    expect(rule('.merqa-co-pill span')).not.toMatch(/nowrap|ellipsis/)
    for (const selector of ['.merqa-co-pill span', '.merqa-co-totals dt', '.merqa-co-tile__body', '.merqa-co-coupon-tag']) expect(rule(selector), selector).toContain('overflow-wrap: anywhere')
  })

  it('draws a link and a button of one kind alike', () => {
    expect(rule('.merqa-co-submit')).toMatch(/text-decoration: none/)
    for (const selector of ['.merqa-co-submit', '.merqa-co-button-link']) expect(rule(selector)).toMatch(/text-align: center/)
    expect(page).toMatch(/\.merqa-co-button-link:hover/)
    expect(rule('.merqa-co-button-link--btn')).toContain('font-weight: 500')
  })

  it('keeps a focused field clear of the pay bar, and small controls big enough to touch', () => {
    expect(page).toMatch(/html:has\(\.merqa-co-paybar\.is-visible\) \{ scroll-padding-block-end: \d+px/)
    expect(page).toMatch(/@media \(pointer: coarse\) \{[^@]*\.merqa-co-coupon-tag[^@]*min-height: 44px/)
  })

  it('keeps amounts on one line beside a long label, and the footer off a phone’s edge', () => {
    for (const selector of ['.merqa-co-summary__total', '.merqa-co-grand__amount']) expect(rule(selector), selector).toContain('white-space: nowrap')
    expect(rule('.merqa-co-summary__label')).toContain('flex-wrap: wrap')
    expect(rule('body > .merqa-co-footer')).toContain('max(16px, var(--merqa-footer-pad, 0px))')
  })

  it('holds the discount field’s place while the page loads', () => {
    expect(rule('.merqa-co-coupon-toggle')).toMatch(/height: 46px/)
  })
})
