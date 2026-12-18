import { describe, expect, it, vi } from 'vitest'

import { kitWords, translator } from './strings'
import { VISIBLE_LINES, foldedLines, lineOptions, money, newKey, reviewEntry, withdrawalHref } from './format'

describe('format', () => {
  it('withdrawal shortcut only links to a same-site path', () => {
    expect(withdrawalHref('/de/withdrawal/?order=DE-42')).toBe('/de/withdrawal/?order=DE-42')
    expect(withdrawalHref('/withdrawal/?order=1001')).toBe('/withdrawal/?order=1001')
    // A market with the function off sends no link; anything that could leave the store is no link either.
    for (const bad of [undefined, '', 'https://evil.test/withdrawal/', '//evil.test/withdrawal/', '/\\evil.test', 'javascript:alert(1)', ' /withdrawal/']) expect(withdrawalHref(bad)).toBeNull()
  })

  it('formats amounts in minor units', () => {
    expect(money(2700, 'EUR', 2, 'en-US')).toBe('€27.00')
    expect(money(1234, 'JPY', 0, 'en-US')).toBe('¥1,234')
    expect(money(500, 'XXX-bad', 2, 'en-US')).toBe('XXX-bad 5.00')
  })

  it('keeps a currency symbol in its own order in a right-to-left language', () => {
    // "US$" beside an Arabic number would otherwise show as "$US": the symbol is isolated left to right.
    expect(money(5620, 'USD', 2, 'ar')).toContain('\u2066US$\u2069')
    expect(money(5620, 'USD', 2, 'ar-SA')).toContain('\u2066US$\u2069')
    expect(money(5620, 'USD', 2, 'ar').replace(/[\u2066\u2069]/g, '')).toBe(new Intl.NumberFormat('ar', { style: 'currency', currency: 'USD' }).format(56.2))
    // Left-to-right languages get the formatter's own text, nothing added.
    expect(money(5620, 'USD', 2, 'zh-CN')).toBe('US$56.20')
    expect(money(5620, 'USD', 2, 'pl')).not.toMatch(/[\u2066\u2069]/)
  })

  it('folds long orders after the first lines, never a single one', () => {
    expect(VISIBLE_LINES).toBe(5)
    expect(foldedLines(0)).toBe(0)
    expect(foldedLines(5)).toBe(0)
    expect(foldedLines(6)).toBe(0)
    expect(foldedLines(7)).toBe(2)
    expect(foldedLines(20)).toBe(15)
    expect(foldedLines(80)).toBe(75)
  })

  // WEB-12: Safari before 15.4 has no crypto.randomUUID; order pages must still send requests.
  it('newKey works without crypto.randomUUID', () => {
    vi.stubGlobal('crypto', { getRandomValues: (bytes: Uint8Array) => bytes.fill(7) })
    try {
      const a = newKey()
      const b = newKey()
      expect(a).toMatch(/^[0-9a-f-]{36}$/)
      expect(a).toBe(b) // the stub returns fixed bytes; real bytes differ
    } finally {
      vi.unstubAllGlobals()
    }
    vi.stubGlobal('crypto', undefined)
    try {
      expect(newKey()).not.toBe(newKey())
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('names a line\'s options, leaving out what its title already says', () => {
    const line = (name: string, attributes: { name: string; value: string }[]) => ({ name, attributes })
    expect(lineOptions(line('Linen shirt', [{ name: 'Size', value: 'M' }, { name: 'Color', value: 'Sand' }]))).toEqual(['Size: M', 'Color: Sand'])
    expect(lineOptions(line('Linen shirt - Sand', [{ name: 'Size', value: 'M' }, { name: 'Color', value: 'Sand' }]))).toEqual(['Size: M'])
    // A value without a name (or an empty value) still reads sensibly.
    expect(lineOptions(line('Mug', [{ name: '', value: 'Large' }, { name: 'Engraving', value: '' }]))).toEqual(['Large'])
  })

  // customer-account-pages.md "Product review entry": the composer on the store's own /reviews/ path,
  // naming the order by its number and the product by its id; nothing for a line that takes no review.
  it('links a line that takes a review to the composer for that order and product', () => {
    expect(reviewEntry('MQ-1001', { product_id: 42, review: 'write' })).toEqual({ href: '/reviews/?order=MQ-1001&product=42', label: 'order.write_review' })
    expect(reviewEntry('#1/2 ', { product_id: 7, review: 'edit' })).toEqual({ href: '/reviews/?order=%231%2F2+&product=7', label: 'order.edit_review' })
    expect(reviewEntry('1001', { product_id: 42, review: 'none' })).toBeNull()
    expect(reviewEntry('1001', { product_id: 0, review: 'write' })).toBeNull()
    // A Storefront that does not send it offers nothing.
    expect(reviewEntry('1001', { product_id: 42 })).toBeNull()
  })
})

describe('translator', () => {
  it("counts take the language's plural form", () => {
    const theme = { 'account.items': '{{ count }} produktu', 'account.items_few': '{{ count }} produkty', 'account.items_many': '{{ count }} produktów' }
    const pl = translator(theme, 'pl-PL')
    expect([2, 5, 13, 23, 1.5].map((count) => pl('account.items', { count }))).toEqual(['2 produkty', '5 produktów', '13 produktów', '23 produkty', '1.5 produktu'])
    expect(translator(theme, 'en')('account.items', { count: 5 })).toBe('5 produktu')
    expect(translator({}, 'pl')('account.items', { count: 5 })).toBe('5 items')
  })
})

describe('kitWords', () => {
  it('gives the kit the theme’s customer.kit words under its own names, and nothing else', () => {
    expect(kitWords({ 'kit.modal_close': 'Dialog schließen', 'kit.pagination_page': 'Seite {page}', 'account.next': 'Weiter' })).toEqual({ 'modal.close': 'Dialog schließen', 'pagination.page': 'Seite {page}' })
  })
})
