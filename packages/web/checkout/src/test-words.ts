// For tests only: a page's strings as the server sends them (packages/go/domain/storefront/checkout/wording), from the same
// sources: the default theme's locales and the platform's supplement to them.
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { translator } from './strings'

const go = join(dirname(fileURLToPath(import.meta.url)), '../../../go')
const locales = join(go, 'starter/theme/locales')
const read = (path: string) => JSON.parse(readFileSync(path, 'utf8'))
const supplement: Record<string, Record<string, string>> = read(join(go, 'domain/storefront/checkout/wording/supplement.json'))
const files: Record<string, string> = Object.fromEntries(readdirSync(locales)
  .filter(name => name.endsWith('.json') && !name.includes('schema')).map(name => [name.slice(0, 2), name]))

/** The 16 languages of the platform's words. */
export const languages = Object.keys(files)

export function words(lang = 'en'): Record<string, string> {
  const { checkout, order_received, customer } = read(join(locales, files[lang]!))
  const prefixed = (prefix: string, list: Record<string, string>) => Object.fromEntries(Object.entries(list).map(([key, text]) => [prefix + key, text]))
  const orderWords = Object.fromEntries(Object.entries<string>(customer.order).filter(([key]) => key.startsWith('status_') || key === 'net_payment'))
  return {
    ...checkout, ...prefixed('receipt_', order_received), ...prefixed('receipt_', orderWords),
    ...Object.fromEntries(Object.entries(supplement[lang]!).map(([key, text]) => [key.replace('checkout.', '').replace('order_received.', 'receipt_'), text])),
  }
}

export const t = translator(words(), 'en-US')
export const de = translator(words('de'), 'de-DE')
