import { afterEach, describe, expect, it } from 'vitest'

import { contextKey, createTranslator, currentLocale, inSentence, msg, setTranslator, t } from './translate'

afterEach(() => setTranslator(createTranslator('en', {})))

describe('translator', () => {
  it('translates with placeholders plurals and context', () => {
    const de = createTranslator('de', {
      Save: 'Speichern',
      'Pay {amount}': '{amount} bezahlen',
      '{count} items': { one: '{count} Artikel', other: '{count} Artikel insgesamt' },
      [contextKey('Open', 'order status')]: 'Offen',
      Open: 'Öffnen',
    })
    expect(de.t('Save')).toBe('Speichern')
    expect(de.t('Pay {amount}', { amount: '12,00 €' })).toBe('12,00 € bezahlen')
    expect(de.t.plural('{count} item', '{count} items', 1)).toBe('1 Artikel')
    expect(de.t.plural('{count} item', '{count} items', 3)).toBe('3 Artikel insgesamt')
    expect(de.t('Open')).toBe('Öffnen')
    expect(de.t('Open', undefined, { context: 'order status' })).toBe('Offen')
    // Counts are formatted for the locale.
    expect(de.t.plural('{count} item', '{count} items', 1200)).toBe('1.200 Artikel insgesamt')

    // French uses "one" for 0 and 1; a missing category falls back to "other".
    const fr = createTranslator('fr', { '{count} items': { one: '{count} article', other: '{count} articles' } })
    expect(fr.t.plural('{count} item', '{count} items', 0)).toBe('0 article')
    expect(fr.t.plural('{count} item', '{count} items', 1000000)).toBe('1\u202f000\u202f000 articles') // narrow no-break spaces

    // Chinese has only "other".
    const zh = createTranslator('zh-CN', { '{count} items': { other: '{count} 件商品' } })
    expect(zh.t.plural('{count} item', '{count} items', 1)).toBe('1 件商品')

    // An absent message reads in English; unknown placeholders stay visible.
    expect(de.t('Discard')).toBe('Discard')
    expect(de.t.plural('{count} order', '{count} orders', 1)).toBe('1 order')
    expect(de.t.plural('{count} order', '{count} orders', 2)).toBe('2 orders')
    expect(de.t('Hello {name}')).toBe('Hello {name}')
  })

  it('switches the global translator', () => {
    expect(currentLocale()).toBe('en')
    expect(t('Save')).toBe('Save')
    setTranslator(createTranslator('fr', { Save: 'Enregistrer' }))
    expect(currentLocale()).toBe('fr')
    expect(t('Save')).toBe('Enregistrer')
    expect(t.plural('{count} day', '{count} days', 2)).toBe('2 days')
    expect(inSentence('Shipping address')).toBe('shipping address')
    expect(inSentence('SEO title')).toBe('SEO title')
    setTranslator(createTranslator('de', {}))
    expect(inSentence('Lieferadresse')).toBe('Lieferadresse')
    setTranslator(createTranslator('zh-CN', {}))
    expect(inSentence('Button')).toBe('Button')
    setTranslator(createTranslator('en', {}))
    // msg marks text for the catalog without translating it.
    expect(msg('Orders')).toBe('Orders')
  })
})
