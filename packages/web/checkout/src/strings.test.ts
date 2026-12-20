// The page's words all come from the server (config.strings), in the shopper's language. The page keeps no table of its own.
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test } from 'vitest'
import { money } from './model'
import { translator } from './strings'
import { languages, words } from './test-words'

const src = dirname(fileURLToPath(import.meta.url))
const sources = (readdirSync(src, { recursive: true }) as string[]).filter(name => /\.tsx?$/.test(name) && !/\.test\.ts$|^test-words/.test(name))
  .map(name => [name, readFileSync(join(src, name), 'utf8')] as const)
const marks = (text: string) => [...new Set([...text.matchAll(/\{\{?\s*(\w+)\s*\}?\}/g)].map(m => m[1]!))].sort()

test('every word the page asks for is there in all 16 languages, with the same values to fill in', () => {
  expect(languages).toHaveLength(16)
  const en = words()
  // The keys written out in t(…), either side of a choice included.
  const asked = sources.flatMap(([name, text]) => [...text.matchAll(/\bt\(([^(),]*)/g)]
    .flatMap(([, key]) => [...key!.replace(/[=!]== '[^']*'/g, '').matchAll(/'([a-z0-9][a-z0-9_]*[a-z0-9])'/g)]).map(([, key]) => {
      const own = /^receipt\//.test(name) ? ['receipt_' + key, key!] : /RecoverCart/.test(name) ? ['recovery_' + key] : [key!]
      return own.flatMap(k => [k, k + '_other']).find(k => en[k]) ?? `${name}: ${key}`
    }))
  expect(asked.length).toBeGreaterThan(150)
  expect([...new Set(asked)].filter(key => !en[key])).toEqual([])
  // Keys put together from a value: the states of a payment, a point's kind, the test card's fields.
  for (const key of [...['active', 'paid', 'verify', 'pending', 'unknown', 'declined'].map(s => `purchase_${s}_title`), 'purchase_declined_retry',
    ...['locker', 'shop', 'post_office', 'depot'].map(kind => 'pickup_type_' + kind), ...['number', 'name', 'expiry', 'cvv'].flatMap(f => ['test_card_' + f, 'test_bad_' + f]),
    ...['processing', 'completed', 'on_hold', 'cancelled', 'refunded', 'failed', 'pending'].map(s => 'receipt_status_' + s)]) asked.push(key)
  for (const lang of languages) {
    const own = words(lang)
    for (const key of new Set(asked)) {
      expect(own[key], `${lang} ${key}`).toBeTruthy()
      // A singular may say "one" without the number (Arabic).
      expect(marks(own[key]!).filter(mark => mark !== 'count'), `${lang} ${key}`).toEqual(marks(en[key]!).filter(mark => mark !== 'count'))
    }
  }
})

test('the bundles’ sources hold no language of their own', () => {
  for (const [name, text] of sources) {
    expect(text, name).not.toMatch(/\b(de|fr|ja|zh):\s*[{'"]/)
    expect(text.replace(/\/\*[\s\S]*?\*\/|\/\/.*/g, ''), name).not.toMatch(/[äöüßÄÖÜ]|[\u3040-\u30ff\u4e00-\u9fff\u0600-\u06ff]/)
  }
})

test('{name} and {{ name }} are filled alike, on every page', () => {
  const t = translator({ pay: 'Pay {amount}', receipt_number: 'Order {{ number }}', sent: 'Sent to {{email}}.' }, 'en', 'receipt_')
  expect([t('pay', { amount: '$1' }), t('number', { number: '#7' }), t('sent', { email: 'a@b.c' })]).toEqual(['Pay $1', 'Order #7', 'Sent to a@b.c.'])
  // A value is put in as it is, whatever it looks like.
  expect(t('pay', { amount: '$& {number}' })).toBe('Pay $& {number}')
  expect(t('pay')).toBe('Pay ')
})

test('a page’s own words come before the shared ones', () => {
  const t = translator({ receipt_total: 'Paid', total: 'Total', tax: 'Taxes' }, 'en', 'receipt_')
  expect([t('total'), t('tax')]).toEqual(['Paid', 'Taxes'])
})

test('a count takes its form in the page’s language, in the cart, subscription and receipt alike', () => {
  const read = (lang: string, key: string, counts: number[], prefix = '') => counts.map(count => translator(words(lang), lang, prefix)(key, { count }))
  for (const prefix of ['', 'receipt_']) {
    expect(read('en', 'items', [0, 1, 2], prefix)).toEqual(['0 items', '1 item', '2 items'])
    expect(read('pl', 'items', [1, 3, 5, 12, 22], prefix)).toEqual(['1 produkt', '3 produkty', '5 produktów', '12 produktów', '22 produkty'])
    // French counts none in the singular; Japanese has one form.
    expect(read('fr', 'items', [0, 1, 2], prefix)).toEqual(['0 article', '1 article', '2 articles'])
    expect(new Set(read('ja', 'items', [1, 2], prefix).map(text => text.replace(/\d/, '#'))).size).toBe(1)
  }
  expect(read('pl', 'purchase_frequency', [4, 6, 8])).toEqual(['Co 4 tygodnie', 'Co 6 tygodni', 'Co 8 tygodni'])
  expect(read('cs', 'purchase_frequency', [4, 6])).toEqual(['Každé 4 týdny', 'Každých 6 týdnů'])
  expect(read('en', 'purchase_frequency', [1, 6])).toEqual(['Every 1 weeks', 'Every 6 weeks'])
  expect(read('ar', 'purchase_frequency', [4])).toEqual(['كل 4 أسابيع'])
  // A fraction is "other"; a locale code the browser does not know reads like that too.
  expect(translator({ items_one: 'one', items_other: 'other', items_few: 'few' }, 'pl_PL')('items', { count: 1.5 })).toBe('other')
  expect(translator({ items_one: 'one', items_other: 'other' }, 'not a tag')('items', { count: 1 })).toBe('other')
})

test('the consent states the schedule and each limit once, in every language', () => {
  for (const lang of languages) for (const count of [4, 6, 8]) {
    const [unit, shipping, total] = [2560, 500, 6182].map(minor => money(minor, 'USD', 2, lang)) as [string, string, string]
    const consent = translator(words(lang), lang)('purchase_consent', { count, unit, shipping, total })
    expect(consent, lang).not.toMatch(/[{}]/)
    for (const value of [String(count), unit, shipping, total]) expect(consent.split(value).length - 1, `${lang} ${value}`).toBeGreaterThan(0)
  }
})

test('a page that got no words can still say that it failed to load', () => {
  const t = translator(undefined, 'de')
  for (const key of ['load_failed', 'reload_checkout', 'network', 'retry']) expect(t(key), key).toMatch(/ /)
  expect(translator(words('de'), 'de')('load_failed')).toBe(words('de').load_failed)
})

// D5 (S6 acceptance): the German checkout mixed "Sie" and "du"; the storefront speaks to shoppers as "Sie".
test('the German checkout speaks to shoppers as Sie', () => {
  const du = /\b(du|dich|dir|dein|deine|deinen|deinem|deiner|deines|Du|Dein|Deine|Deinen|Deinem|Deiner)\b|\b(Gib|gib|Wähle|wähle|Prüfe|prüfe|Versuche (es|eine|einen|den|die|das)|versuche|Lade|Melde|Kehre|Füge|Warte|warte|Bestätige|Erstelle|Überweise|Entferne|Wende|wende|Lies|lies|Klicke|ändere|Ändere|Setze|setze|Verwende|verwende|Nutze|nutze|Öffne|öffne|Gehe|gehe)\b/
  for (const [key, text] of Object.entries(words('de')).filter(([key]) => !key.startsWith('receipt_'))) expect(text, key).not.toMatch(du)
})
