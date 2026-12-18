import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

/** Each stylesheet's logo rules must keep the img's width attribute (the theme logo_width): `width: auto` would show a wide logo at its natural size. */
const logoRules = (css: string, selector: string) =>
  [...css.replace(/\/\*[\s\S]*?\*\//g, '').matchAll(/([^{}]+)\{([^}]*)\}/g)]
    .filter(([, sel]) => sel!.includes(selector))
    .map(([, sel, body]) => ({
      base: sel!.split(',').some((part) => part.trim() === selector),
      body: body!,
    }))

describe('logo size', () => {
  it.each([
    ['checkout', new URL('./checkout.css', import.meta.url), '.merqa-co-logo'],
    ['customer account', new URL('../../../customer-account/src/styles.css', import.meta.url), '.merqa-ac-logo'],
    ['sign-in', new URL('../../../customer-account/src/styles.css', import.meta.url), '.merqa-ac-auth__logo img'],
  ])('%s honours the width attribute and caps both dimensions', (_, file, selector) => {
    const rules = logoRules(readFileSync(file, 'utf8'), selector)
    expect(rules.some((rule) => rule.base)).toBe(true)
    for (const { base, body } of rules) {
      expect(body).not.toMatch(/(^|;|\s)width\s*:\s*auto/)
      // Alignment overrides inherit the logo's size from the base selector.
      if (!base && /^\s*object-position\s*:[^;{}]+;?\s*$/.test(body)) continue
      expect(body).toMatch(/max-height:/)
      expect(body).toMatch(/max-width:/)
      expect(body).toMatch(/object-fit:\s*contain/)
    }
  })
})
