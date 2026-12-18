import type { CustomerField } from './api'

/** Languages written right to left, where a Latin currency code and its sign would part ways ("$US"). */
const RTL = /^(?:ar|fa|he|ur)(?:[-_]|$)/i

/**
 * money formats minor units in currency for the page locale. In a right-to-left language the currency symbol is
 * isolated in its own direction, so "US$" keeps its order beside the number.
 */
export function money(amount: number, currency: string, decimals: number, locale: string): string {
  const value = amount / 10 ** decimals
  try {
    const format = new Intl.NumberFormat(locale, { style: 'currency', currency, minimumFractionDigits: decimals, maximumFractionDigits: decimals })
    if (!RTL.test(locale)) return format.format(value)
    return format.formatToParts(value).map((part) => (part.type === 'currency' ? `\u2066${part.value}\u2069` : part.value)).join('')
  } catch {
    return `${currency} ${value.toFixed(decimals)}`
  }
}

export function date(value: string, locale: string): string {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  try {
    return new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).format(d)
  } catch {
    return d.toISOString().slice(0, 10)
  }
}

/** newKey is an idempotency key for one request attempt (reused on retry): a v4 UUID, also where
 * crypto.randomUUID is missing (Safari before 15.4). */
export function newKey(): string {
  const c = (globalThis as { crypto?: Partial<Crypto> }).crypto
  if (typeof c?.randomUUID === 'function') return c.randomUUID()
  const bytes = new Uint8Array(16)
  if (typeof c?.getRandomValues === 'function') c.getRandomValues(bytes)
  else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
  bytes[6] = (bytes[6]! & 0x0f) | 0x40
  bytes[8] = (bytes[8]! & 0x3f) | 0x80
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

/** Order lines shown before the rest fold away; one extra line is shown rather than folded. */
export const VISIBLE_LINES = 5

/** foldedLines is how many of an order's lines start folded. */
export function foldedLines(count: number): number {
  return count > VISIBLE_LINES + 1 ? count - VISIBLE_LINES : 0
}

/** fieldValue shows a customer field as text in the page locale. */
export function fieldValue(field: CustomerField, locale: string): string {
  if (typeof field.value === 'boolean') return field.value ? '✓' : '—'
  if (field.type === 'date' || field.type === 'date_time') {
    const d = new Date(field.value)
    if (!Number.isNaN(d.getTime())) return new Intl.DateTimeFormat(locale, field.type === 'date' ? { dateStyle: 'medium', timeZone: 'UTC' } : { dateStyle: 'medium', timeStyle: 'short' }).format(d)
  }
  if (field.type === 'number_integer' || field.type === 'number_decimal') {
    const n = Number(field.value)
    if (Number.isFinite(n)) return new Intl.NumberFormat(locale).format(n)
  }
  return field.value
}

/** lineOptions is a line's options as "Size: M", leaving out values its title already says (as the checkout does). */
export function lineOptions(line: { name: string; attributes: { name: string; value: string }[] }): string[] {
  return line.attributes
    .filter((a) => a.value && !line.name.includes(a.value))
    .map((a) => (a.name ? `${a.name}: ${a.value}` : a.value))
}

/**
 * reviewEntry is a line's way into the review composer (customer-account-pages.md "Product review
 * entry"): /reviews/ with the order number and the product, labelled to write or edit the review;
 * null when the line takes none. /reviews/ is the store's own path in every market.
 */
export function reviewEntry(orderNumber: string, line: { product_id: number; review?: string }): { href: string; label: string } | null {
  if (!line.product_id || (line.review !== 'write' && line.review !== 'edit')) return null
  const query = new URLSearchParams({ order: orderNumber, product: String(line.product_id) })
  return { href: '/reviews/?' + query.toString(), label: line.review === 'write' ? 'order.write_review' : 'order.edit_review' }
}

/**
 * The order's withdrawal shortcut (withdrawal.md): a path on this store, or none (the market has the function
 * off). Anything that could leave the store is no link.
 */
export function withdrawalHref(url: string | undefined): string | null {
  return url && url.startsWith('/') && !url.startsWith('//') && !url.startsWith('/\\') ? url : null
}
