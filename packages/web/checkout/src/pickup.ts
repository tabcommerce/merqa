// Pickup point delivery at checkout (packages/contracts/pickup-points.md "Shopper-facing Storefront API"): the
// picker's rules, free of the DOM so pickup.test.ts can prove them. A pickup rate is a priced shipping option like
// any other; the shopper chooses a point under it, and the page never places an order on it without one.
import type { T } from './strings'
import type { Answer, Checkout, PickupPoint, Rate } from './types'

export type Refusal = 'not_found' | 'limited' | 'unavailable' | 'gone' | 'closed' | 'again' | 'post_number' | 'tax_area'
export type Found = { rate_id: string; country: string; postcode: string; city: string; points: PickupPoint[] }

export const isPickup = (rate: Rate) => Boolean(rate.pickup)

/** The selected pickup rates, one per package that has one. */
export const selectedPickups = (c: Pick<Checkout, 'needs_shipping' | 'shipping_packages'>) =>
  c.needs_shipping ? (c.shipping_packages || []).flatMap((p) => p.rates.filter((r) => r.selected && isPickup(r)).map((rate) => ({ packageId: String(p.package_id), rate }))) : []

/** Selected pickup rates still without a point: the order cannot be placed until each has one. */
export const missingPoints = (c: Pick<Checkout, 'needs_shipping' | 'shipping_packages'>) => selectedPickups(c).filter((p) => !p.rate.pickup!.point)

/** The search names the rate and a place: postcode and town only, never a street or a name (the API's lengths). */
export function searchPath(rateId: string, postcode?: string, city?: string) {
  const q = new URLSearchParams({ rate_id: rateId })
  const code = (postcode || '').trim().slice(0, 12)
  const town = (city || '').trim().slice(0, 80)
  if (code) q.set('postcode', code)
  if (town) q.set('city', town)
  return 'checkout/pickup-points?' + q.toString()
}

/** A search or selection answer: its data, or the refusal the picker shows in its own words. */
export function answer(res: Answer): { kind: 'ok'; data: any } | { kind: Refusal } {
  if (res.status === 200 && res.body && res.body.data) return { kind: 'ok', data: res.body.data }
  const error = (res.body && res.body.error) || {}
  const fields: string[] = ((error.details || []) as { field?: string }[]).map((d) => String(d.field || '').replace(/^body\./, ''))
  switch (error.code) {
    case 'pickup_location_not_found': return { kind: 'not_found' }
    case 'pickup_search_limited': return { kind: 'limited' }
    case 'pickup_rate_unavailable': return { kind: 'gone' }
    case 'pickup_point_unavailable': return { kind: 'closed' }
    case 'pickup_point_required': return { kind: 'again' }
    case 'pickup_point_tax_area': return { kind: 'tax_area' }
    case 'invalid_post_number': return { kind: 'post_number' }
    case 'unprocessable_entity': return { kind: fields.includes('post_number') ? 'post_number' : 'again' }
  }
  return { kind: res.status === 429 ? 'limited' : 'unavailable' }
}

const REFUSALS: Record<Refusal, string> = {
  not_found: 'pickup_not_found', limited: 'pickup_limited', unavailable: 'pickup_unavailable', gone: 'pickup_gone',
  closed: 'pickup_point_closed', again: 'pickup_again', post_number: 'pickup_post_number_invalid', tax_area: 'pickup_tax_area',
}
export const refusalText = (t: T, kind: Refusal) => t(REFUSALS[kind])

/** A chosen point is checked again right before the order when it is older than this (or chosen before the page loaded). */
export const STALE_AFTER = 10 * 60 * 1000
export const needsCheck = (chosenAt: number | undefined, now: number) => !chosenAt || now - chosenAt > STALE_AFTER
/** After that check: the order goes on when the point holds, or when it could not be asked (the store's 30 minutes decide). */
export const goesOn = (kind: 'ok' | Refusal) => kind === 'ok' || kind === 'unavailable' || kind === 'limited'

/** Whether the point asks for the carrier's customer number (DHL's post number for lockers) and how. */
export const postNumberField = (p: Pick<PickupPoint, 'post_number' | 'carrier'>) =>
  ({ asked: p.post_number !== 'none', required: p.post_number === 'required', hint: p.post_number !== 'none' && p.carrier === 'dhl' })

/** What is wrong with a typed post number, in the page's words; '' when it can be sent. */
export function postNumberError(t: T, p: Pick<PickupPoint, 'post_number' | 'carrier'>, value: string) {
  const v = value.trim()
  if (p.post_number === 'none' || (!v && p.post_number === 'optional')) return ''
  if (!v) return t('pickup_post_number_missing')
  if (p.carrier === 'dhl') return /^\d{6,10}$/.test(v) ? '' : t('pickup_post_number_digits')
  return /^[A-Za-z0-9 -]{1,20}$/.test(v) ? '' : t('pickup_post_number_invalid')
}

/** The selection: the package's rate and point, with the post number only where the point asks for one. */
export function selectBody(packageId: string | number, rate: Pick<Rate, 'rate_id'>, p: Pick<PickupPoint, 'id' | 'post_number' | 'post_number_value'>, typed?: string) {
  const body: Record<string, string> = { package_id: String(packageId), rate_id: rate.rate_id, point_id: p.id }
  const number = (typed ?? p.post_number_value ?? '').trim()
  if (p.post_number !== 'none' && number) body.post_number = number
  return body
}

// ----- Words and formats in the page's language -----

export const carriers = (rate: Rate, locale: string) => {
  const names = (rate.pickup?.carriers || []).map((c) => c.name).filter(Boolean)
  try { return new Intl.ListFormat(locale, { style: 'short', type: 'unit' }).format(names) } catch { return names.join(', ') }
}
/** How many parcels the order reaches the point in (one per stock location the store ships from); 1 when not said. */
export const parcels = (rate: Pick<Rate, 'pickup'>) => Math.max(1, Math.floor(Number(rate.pickup?.parcels) || 1))
/** "2 parcels" for an order of several; '' for one. */
export const parcelsText = (t: T, rate: Pick<Rate, 'pickup'>) => (parcels(rate) > 1 ? t('pickup_parcels', { count: parcels(rate) }) : '')

/**
 * The option's line under its name: what it is and which carriers it covers (the carriers alone when its name says it),
 * and the parcels when there are several.
 */
export const optionLine = (t: T, rate: Rate, locale: string) =>
  [rate.name.toLowerCase().includes(t('pickup_label').toLowerCase()) ? carriers(rate, locale) : t('pickup_option', { carriers: carriers(rate, locale) }), parcelsText(t, rate)].filter(Boolean).join(' · ')

const TYPES = ['locker', 'shop', 'post_office', 'depot']
export const typeText = (t: T, type: string) => t('pickup_type_' + (TYPES.includes(type) ? type : 'shop'))

// Where the house number comes first, and where the town comes before the postcode.
const NUMBER_FIRST = ['FR', 'GB', 'IE', 'LU', 'MC', 'US', 'CA', 'AU', 'NZ']
const TOWN_FIRST = ['GB', 'IE', 'US', 'CA', 'AU']
/** The point's street and town in its country's order: "Invalidenstraße 1, 10115 Berlin", "12 rue de Rivoli, 75001 Paris". */
export function pointLine(p: Pick<PickupPoint, 'street' | 'house_number' | 'postcode' | 'city' | 'country'>) {
  const parts = NUMBER_FIRST.includes(p.country) ? [p.house_number, p.street] : [p.street, p.house_number]
  const town = TOWN_FIRST.includes(p.country) ? [p.city, p.postcode] : [p.postcode, p.city]
  return [parts.filter(Boolean).join(' '), town.filter(Boolean).join(' ')].filter(Boolean).join(', ')
}

export function distance(m: number | null | undefined, locale: string) {
  if (m == null || !Number.isFinite(m)) return ''
  const km = m >= 1000
  const value = km ? m / 1000 : Math.round(m)
  try {
    return new Intl.NumberFormat(locale, { style: 'unit', unit: km ? 'kilometer' : 'meter', unitDisplay: 'short', maximumFractionDigits: km && m < 10000 ? 1 : 0 }).format(value)
  } catch { return km ? value.toFixed(1) + ' km' : value + ' m' }
}

/** "08:00" in the locale's clock: 24-hour or 12-hour as the locale has it. */
export function clock(hhmm: string, locale: string) {
  const [h, m] = hhmm.split(':').map(Number)
  const d = new Date(2024, 0, 1, (h || 0) % 24, m || 0)
  try { return new Intl.DateTimeFormat(locale, { hour: 'numeric', minute: '2-digit' }).format(d) } catch { return hhmm }
}

/** One day's hours: its times, "Open 24 hours" or "Closed". */
export function dayHours(t: T, hours: PickupPoint['opening_hours'], day: number, locale: string) {
  const list = (hours || []).filter((h) => h.day === day).sort((a, b) => a.open.localeCompare(b.open))
  if (!list.length) return t('pickup_closed')
  if (list.some((h) => h.open === '00:00' && h.close === '24:00')) return t('pickup_24h')
  const spans = list.map((h) => clock(h.open, locale) + '–' + clock(h.close, locale))
  try { return new Intl.ListFormat(locale, { style: 'short', type: 'unit' }).format(spans) } catch { return spans.join(', ') }
}

/** Today's hours at a glance; nothing when the carrier gave no hours. */
export function today(t: T, hours: PickupPoint['opening_hours'], now: Date, locale: string) {
  if (!hours || !hours.length) return ''
  const day = now.getDay() || 7
  const text = dayHours(t, hours, day, locale)
  if (text === t('pickup_closed')) return t('pickup_closed_today')
  return text === t('pickup_24h') ? text : t('pickup_today', { hours: text })
}

const SUNDAY = ['US', 'CA', 'MX', 'BR', 'JP', 'KR', 'TW', 'HK', 'IL', 'IN', 'PH', 'SA', 'ZA']
const SATURDAY = ['EG', 'DZ', 'IQ', 'JO', 'KW', 'LY', 'OM', 'QA', 'SD', 'SY', 'AE', 'BH']
export const firstDayOfRegion = (region: string) => (SUNDAY.includes(region) ? 7 : SATURDAY.includes(region) ? 6 : 1)

/** The days of the week (1 Monday … 7 Sunday), from the locale's first day. */
export function week(locale: string): number[] {
  let first = 1
  try {
    const l = new Intl.Locale(locale).maximize() as Intl.Locale & { getWeekInfo?: () => { firstDay: number }; weekInfo?: { firstDay: number } }
    first = (l.getWeekInfo ? l.getWeekInfo() : l.weekInfo)?.firstDay || firstDayOfRegion(l.region || '')
  } catch { /* an unknown tag: Monday */ }
  return Array.from({ length: 7 }, (_, i) => ((first - 1 + i) % 7) + 1)
}

/** The weekday's name in the locale (1 is Monday; 1 January 2024 was one). */
export function dayName(day: number, locale: string) {
  try { return new Intl.DateTimeFormat(locale, { weekday: 'long' }).format(new Date(2024, 0, day)) } catch { return String(day) }
}

/**
 * Pickup choices the store dropped without the shopper (the cart got heavier than the carrier takes, the merchant
 * switched the option off, a submit found the rate gone): a point that is now null on the same option ('point'), or
 * the option no longer the package's choice ('option'). A new shipping country drops the point by the shopper's own
 * hand and is not reported.
 */
export function lostPickups(prev: Pick<Checkout, 'needs_shipping' | 'shipping_packages'>, next: Pick<Checkout, 'needs_shipping' | 'shipping_packages' | 'shipping_address'>) {
  const out: { packageId: string; kind: 'point' | 'option'; point: PickupPoint }[] = []
  for (const { packageId, rate } of selectedPickups(prev)) {
    const was = rate.pickup!.point
    if (!was || !next.needs_shipping) continue
    if ((next.shipping_address?.country || was.country) !== was.country) continue
    const now = (next.shipping_packages || []).find((p) => String(p.package_id) === packageId)?.rates.find((r) => r.selected)
    if (now && now.rate_id === rate.rate_id) { if (!now.pickup?.point) out.push({ packageId, kind: 'point', point: was }) }
    else out.push({ packageId, kind: 'option', point: was })
  }
  return out
}

/**
 * A limited answer, often other shoppers' traffic at the store, is asked once more before the shopper sees it: after the
 * wait the store names (details[].details.retry_after, when the refusing limit reopens), or RETRY_AFTER when it names
 * none. A wait over MAX_RETRY_AFTER is not sat through: the shopper sees the refusal at once.
 */
export const RETRY_AFTER = 3000
export const MAX_RETRY_AFTER = 30_000
export function retryWait(res: Answer): number | null {
  const details: { details?: { retry_after?: unknown } }[] = res.body?.error?.details || []
  const named = details.map((d) => Number(d?.details?.retry_after)).find((n) => Number.isFinite(n) && n > 0)
  if (named === undefined) return RETRY_AFTER
  const ms = Math.ceil(named) * 1000
  return ms > MAX_RETRY_AFTER ? null : ms
}
export async function retryLimited(call: () => Promise<Answer>, wait: (ms: number) => Promise<void>) {
  const first = await call()
  if (answer(first).kind !== 'limited') return first
  const ms = retryWait(first)
  if (ms === null) return first
  await wait(ms)
  return call()
}
