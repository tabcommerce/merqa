// The checkout's colours come from the brand's per-surface palette (checkout-layout.md
// "Branding colours"): every colour in checkout.css is a --merqa-<surface>-<role> (with the
// default palette as its fallback) or mixed from the page's --co-* names, never a fixed neutral.
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const css = readFileSync(new URL('./checkout.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')

describe('checkout.css surfaces', () => {
  it('holds no fixed colour outside the palette fallbacks', () => {
    const fixed = css.split('\n').flatMap((line, i) => {
      // Fallbacks of the palette's variables, the editor's own selection marks, the button's hover darkening and the shade behind the choice sheet
      // (it dims light and dark stores alike, so it cannot be mixed from their colours) are allowed.
      const rest = line.replace(/var\(--merqa-[a-z0-9-]+, #[0-9a-fA-F]{3,8}\)/g, '').replace(/\.merqa-pv-[a-z]+ \{[^}]*\}/g, '').replace(/86%, #000000\)/g, '').replace('::backdrop { background: rgb(0 0 0 / 0.4);', '')
      return /#[0-9a-fA-F]{3,8}\b|rgba?\(/.test(rest) ? [`${i + 1}: ${line.trim()}`] : []
    })
    expect(fixed).toEqual([])
  })

  it('maps each surface onto the page names', () => {
    for (const [selector, surface] of [['body.merqa-co-body, .merqa-co-paybar', 'main'], ['.merqa-co-header', 'header'], ['.merqa-co-aside', 'summary'], ['.merqa-co-footer', 'footer']]) {
      const block = css.slice(css.indexOf(selector + ' {'))
      expect(block.slice(0, block.indexOf('}'))).toContain(`--co-page: var(--merqa-${surface}-bg`)
      expect(block.slice(0, block.indexOf('}'))).toContain(`--co-ink: var(--merqa-${surface}-text`)
    }
  })

  const rule = (selector: string) => css.split('\n' + selector + ' {')[1]?.split('}')[0] ?? ''

  it('draws the footer row alike, wrapping on a narrow screen', () => {
    expect(rule('.merqa-co-footer__links')).toMatch(/flex-wrap: wrap/)
    const item = rule('.merqa-co-footer__links :is(a, button)')
    for (const look of [/font: inherit/, /color: var\(--co-ink-2\)/, /text-decoration: underline/, /background: none/, /border: 0/]) expect(item).toMatch(look)
    // Without scripts the links stand in the footer (noscript) and the button that would do nothing goes.
    expect(css).toMatch(/@media \(scripting: none\) \{ \.merqa-co-footer__links button \{ display: none; \} \}/)
  })

  it('shows the chosen policy alone, each with its own scroll, inside any screen', () => {
    const box = rule('.merqa-co-policy-dialog')
    for (const look of [/max-width: calc\(100% - 32px\)/, /max-height: calc\(100% - 32px\)/]) expect(box).toMatch(look)
    expect(rule('.merqa-co-policy-dialog > section')).toMatch(/overflow: auto[^}]*overflow-wrap: anywhere/)
    // Nothing behind the dialog scrolls, and a page drawn right to left needs nothing of its own.
    expect(css).toMatch(/html:has\([^{]*\.merqa-co-policy-dialog\[open\][^{]*\{ overflow: hidden/)
    expect(css.split('\n').filter(line => line.includes('policy-dialog')).join()).not.toMatch(/\b(left|right)\b/)
    // The store has seven kinds of policy (settings_fields.go); the native select picks by position. One beyond the list
    // would leave every text in sight rather than none.
    const hide = css.split('\n').find(line => /policy-dialog:has\(.*display: none/.test(line))!
    const places = Number(/nth-child\(-n \+ (\d+)\):checked/.exec(hide)![1])
    expect(places).toBeGreaterThanOrEqual(7)
    for (let i = 1; i <= places; i++) expect(css).toContain(`.merqa-co-policy-dialog:has(option:nth-child(${i}):checked) > section:nth-of-type(${i})`)
  })
})
