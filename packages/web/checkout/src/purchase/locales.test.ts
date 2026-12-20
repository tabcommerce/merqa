// The subscription checkout's words (strings.ts) in the default theme's 16 languages. The Storefront passes a theme's
// checkout.* values to the page as written (pages/checkout.go) and the page fills {name} only, so a Liquid-style
// {{ name }}, which the account's customer.* strings use, would reach the customer unfilled.
import { readdirSync, readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import { money } from '../model'
import { translator } from '../strings'
import { purchaseStrings } from './strings'

const dir = new URL('../../../../go/starter/theme/locales/', import.meta.url)
// Released themes also contain the former review step and outcome words. Keep checking those
// translations without shipping obsolete prompts in the page's fallbacks. The agreement, which no
// theme ships yet, uses the page defaults for English and German and the server for other languages.
const shipped = ({ purchase_agree: _, ...words }: Record<string, string>) => words
const english: Record<string, string> = {
  ...shipped(purchaseStrings.en),
  purchase_consent_required: 'Tick the box to authorize these payments.',
  purchase_active: 'Your first order is paid. We’ll email you before each future payment.',
  purchase_preview: 'Enter your address to see shipping, tax and the total due today.',
  purchase_review: 'Review delivery and total',
  purchase_edit: 'Edit address',
  purchase_card_loading: 'The card field is still loading. Try again in a moment.',
}
const german: Record<string, string> = {
  ...shipped(purchaseStrings.de),
  purchase_consent_required: 'Setzen Sie das Häkchen, um diese Zahlungen zu erlauben.',
  purchase_active: 'Ihre erste Bestellung ist bezahlt. Vor jeder weiteren Zahlung erhalten Sie eine E-Mail.',
  purchase_preview: 'Geben Sie Ihre Adresse ein, um Versandkosten, Steuern und den heute fälligen Gesamtbetrag zu sehen.',
  purchase_review: 'Lieferung und Gesamtbetrag prüfen',
  purchase_edit: 'Adresse ändern',
  purchase_card_loading: 'Das Kartenfeld wird noch geladen. Versuchen Sie es gleich noch einmal.',
}
const keys = Object.keys(english)
const files = readdirSync(dir).filter(name => name.endsWith('.json') && !name.includes('schema')).sort()
const checkout = (file: string): Record<string, string> => JSON.parse(readFileSync(new URL(file, dir), 'utf8')).checkout
const code = (file: string) => file.replace('.json', '').replace('en.default', 'en')
const marks = (text: string) => [...new Set(text.match(/\{\w+\}/g) ?? [])].sort()
const times = (text: string, part: string) => text.split(part).length - 1

// {count} is the weeks between deliveries (4, 6 or 8). Polish and Czech count them in more forms than one and other
// (packages/go/starter/locales_test.go pluralCounts).
const weeks = [4, 6, 8]
const counted = keys.filter(key => english[key]!.includes('{count}'))
const forms: Record<string, string[]> = { pl: ['few', 'many'], cs: ['few'] }
const base = (key: string) => (keys.includes(key) ? key : key.replace(/_(few|many)$/, ''))

// The page's strings as the Storefront sends them: the theme's English under the page language (settings.LoadLocale).
const page = (file: string) => translator({ ...checkout('en.default.json'), ...checkout(file) }, code(file), purchaseStrings)

// What the page puts in each placeholder, formatted for the page language as Checkout.tsx formats it.
function values(locale: string, count: number): Record<string, string | number> {
  const amount = (minor: number) => money(minor, 'USD', 2, locale)
  return {
    count, id: 7, unit: amount(2560), shipping: amount(500), total: amount(6182), amount: amount(6182), value: amount(5620),
    percent: new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 0 }).format(0.05),
  }
}

test('the theme ships every subscription checkout word in each of its 16 languages', () => {
  expect(files).toHaveLength(16)
  expect(counted).toEqual(['purchase_frequency', 'purchase_consent'])
  for (const file of files) {
    const words = Object.entries(checkout(file)).filter(([key]) => key.startsWith('purchase_'))
    const extra = counted.flatMap(key => (forms[code(file)] ?? []).map(form => key + '_' + form))
    expect(words.map(([key]) => key).sort(), file).toEqual([...keys, ...extra].sort())
    for (const [key, text] of words) {
      const source = english[base(key)]!
      expect(text.trim(), `${file} ${key}`).toBe(text)
      expect(text, `${file} ${key}`).not.toBe('')
      expect(marks(text), `${file} ${key}`).toEqual(marks(source))
      // Nothing but {name}: no {{ name }}, no { name }, no stray brace.
      expect(text.replace(/\{\w+\}/g, ''), `${file} ${key}`).not.toMatch(/[{}]/)
      if (file === 'en.default.json') expect(text, key).toBe(source)
      else expect(text, `${file} ${key} is still English`).not.toBe(source)
      if (file === 'de.json') expect(text, key).toBe(german[key])
    }
  }
})

test('each language fills every placeholder with the page’s values', () => {
  for (const file of files) {
    const t = page(file)
    const own = checkout(file)
    for (const key of keys) {
      for (const count of counted.includes(key) ? weeks : [4]) {
        const all = values(code(file), count)
        const vars = Object.fromEntries(marks(english[key]!).map(mark => [mark.slice(1, -1), all[mark.slice(1, -1)]!]))
        const shown = t(key, vars)
        expect(shown, `${file} ${key}`).not.toMatch(/[{}]/)
        for (const value of Object.values(vars)) expect(shown, `${file} ${key}`).toContain(String(value))
        if (!Object.keys(vars).length) expect(shown, `${file} ${key}`).toBe(own[key])
      }
    }
  }
})

test('the consent states the schedule and each limit once, in every language', () => {
  for (const file of files) {
    for (const count of weeks) {
      const { unit, shipping, total } = values(code(file), count)
      const consent = page(file)('purchase_consent', { count, unit: unit!, shipping: shipping!, total: total! })
      expect(consent, file).toContain(String(count))
      for (const limit of [unit, shipping, total]) expect(times(consent, String(limit)), `${file} ${limit}`).toBe(1)
    }
  }
})

test('Polish and Czech count the weeks in their own plural forms', () => {
  const pl = page('pl.json'), cs = page('cs.json')
  expect(weeks.map(count => pl('purchase_frequency', { count }))).toEqual(['Co 4 tygodnie', 'Co 6 tygodni', 'Co 8 tygodni'])
  expect(weeks.map(count => cs('purchase_frequency', { count }))).toEqual(['Každé 4 týdny', 'Každých 6 týdnů', 'Každých 8 týdnů'])
  const limits = { unit: 'A', shipping: 'B', total: 'C' }
  expect(pl('purchase_consent', { count: 4, ...limits })).toContain('co 4 tygodnie')
  expect(pl('purchase_consent', { count: 6, ...limits })).toContain('co 6 tygodni ')
  expect(cs('purchase_consent', { count: 4, ...limits })).toContain('každé 4 týdny')
  expect(cs('purchase_consent', { count: 8, ...limits })).toContain('každých 8 týdnů')
  // The forms differ in the weeks only: the limits read the same whatever the schedule.
  const rest = (text: string) => text.slice(text.indexOf('. '))
  for (const [file, list] of Object.entries({ 'pl.json': forms.pl!, 'cs.json': forms.cs! })) {
    const words = checkout(file)
    for (const form of list) expect(rest(words['purchase_consent_' + form]!), file + ' ' + form).toBe(rest(words.purchase_consent!))
  }
  // A language that ships one form reads it for every count: Arabic's few (3 to 10) has no key of its own.
  expect(page('ar.json')('purchase_frequency', { count: 4 })).toBe('كل 4 أسابيع')
  expect(page('en.default.json')('purchase_frequency', { count: 6 })).toBe('Every 6 weeks')
})

test('the page fills {name} only, so double braces would reach the customer', () => {
  const t = translator({ purchase_frequency: 'Every {{ count }} weeks', purchase_pay: 'Subscribe and pay {{amount}}' }, 'en', purchaseStrings)
  expect(t('purchase_frequency', { count: 4 })).toBe('Every {{ count }} weeks')
  expect(t('purchase_pay', { amount: '$61.82' })).toBe('Subscribe and pay {$61.82}')
})

test('a theme without these words reads the platform’s English, and German on a German page', () => {
  for (const key of Object.keys(shipped(purchaseStrings.en))) {
    expect(translator({}, 'fr', purchaseStrings)(key, {}), key).toBe(english[key]!.replace(/\{\w+\}/g, ''))
    expect(translator(undefined, 'de-AT', purchaseStrings)(key, {}), key).toBe(german[key]!.replace(/\{\w+\}/g, ''))
  }
})

test('theme agreements take precedence over the built-in translations', () => {
  const theme = { purchase_agree: 'D’accord.' }
  expect(translator(theme, 'fr-CA', purchaseStrings)('purchase_agree')).toBe(theme.purchase_agree)
  expect(translator(undefined, 'de-AT', purchaseStrings)('purchase_agree')).toBe(purchaseStrings.de.purchase_agree)
  expect(translator(undefined, 'ro', purchaseStrings)('purchase_agree')).toBe(purchaseStrings.en.purchase_agree)
})
