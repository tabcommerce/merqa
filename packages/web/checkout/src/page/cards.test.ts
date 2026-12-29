// The Base theme's card layout (body.merqa-co-body--cards, set by the shell while the store uses it): one more stylesheet
// over the shared page. It must leave the default page alone, draw only the brand's own colours, and keep its text readable.
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const read = (file: string) => readFileSync(new URL(file, import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
const cards = read('./cards.css')
const page = read('./checkout.css')
const all = [...cards.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(([, selector, body]) => ({ selector: selector!.trim(), body: body! }))
/** Selectors split on the commas that separate them, not those inside :is(...). */
const parts = (list: string) => list.split(/,(?![^(]*\))/).map((s) => s.trim())
const bodies = (selector: string) => all.filter((r) => parts(r.selector).some((p) => p.endsWith(selector))).map((r) => r.body).join(';')

describe('card layout', () => {
  it('applies only under its body class', () => {
    expect(all.length).toBeGreaterThan(20)
    for (const { selector } of all) for (const part of parts(selector)) expect(part).toMatch(/^(body)?\.merqa-co-body--cards\b/)
    expect(page).not.toContain('body--cards')
  })

  it('holds no fixed colour and no physical side', () => {
    expect(cards).not.toMatch(/#[0-9a-fA-F]{3,8}\b|rgba?\(|\b(white|black)\b/)
    expect(cards).not.toMatch(/\b(margin|padding|border|inset)-(left|right)\b|(^|[;{\s])(left|right):/)
  })

  it('tints the page within the share palette.go checks text against', () => {
    const share = Number(/--co-canvas: color-mix\(in srgb, var\(--co-accent\) (\d+)%, var\(--co-page\)\)/.exec(cards)![1])
    expect(share).toBeGreaterThan(0)
    expect(share).toBeLessThanOrEqual(8)
  })

  it('draws every page of the family as cards: sections, summary, results and order details', () => {
    for (const name of ['.merqa-co-card', '.merqa-co-receipt', '.merqa-co-state-card', '.merqa-co-ty-box']) expect(bodies(name), name).toMatch(/border-radius: var\(--co-card-r\)/)
    // The company notes and the footer keep to the canvas, except a footer with a background of its own.
    expect(bodies('.merqa-co-footer')).toContain('--merqa-footer-pad')
  })

  it('leads the summary with the total on wide screens, where its bar is gone', () => {
    expect(bodies('.merqa-co-summary__lead')).toMatch(/display: (grid|flex)/)
    expect(page).toMatch(/\.merqa-co-summary__lead \{ display: none; \}/)
  })

  it('leaves the pay bar where the consent banner puts it', () => {
    expect(bodies('.merqa-co-paybar')).not.toMatch(/inset|bottom/)
  })

  it('never clips a list that opens over the cards', () => {
    expect(bodies('.merqa-co-card')).not.toContain('overflow')
  })
})
