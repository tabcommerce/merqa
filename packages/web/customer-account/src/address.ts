import type { Address, Country, OrderAddress, OrderPickup } from './api'

const fields = ['first_name', 'last_name', 'company', 'address_1', 'address_2', 'city', 'state', 'postcode', 'country', 'phone', 'email'] as const

export function statesFor(countries: Country[], code: string | undefined) {
  return countries.find((c) => c.code === code)?.states ?? []
}

/** changeCountry sets the country, keeping the state only when it belongs to it. */
export function changeCountry(address: Address, code: string, countries: Country[]): Address {
  const next = { ...address, country: code }
  const states = statesFor(countries, code)
  const came = statesFor(countries, address.country)
  if (states.length ? !states.some((s) => s.code === address.state) : came.length > 0) next.state = ''
  return next
}

/** toPayload is the address in Woo's fields as the shopper typed it; only billing has an email. */
export function toPayload(address: Address, type: 'billing' | 'shipping'): Address {
  const out: Address = {}
  for (const f of fields) {
    if (f === 'email' && type !== 'billing') continue
    const v = address[f]
    if (v !== undefined) out[f] = v.trim()
  }
  return out
}

/** isEmpty: nothing but perhaps a default country. */
export function isEmpty(address: Address): boolean {
  return !fields.some((f) => f !== 'country' && f !== 'email' && address[f]?.trim())
}

/** addressLines is the address for display, with country and state names. */
export function addressLines(address: Address & { state_code?: string; country_code?: string }, countries: Country[]): string[] {
  const code = address.country_code || address.country
  const country = countries.find((c) => c.code === code)
  const state = country?.states.find((s) => s.code === (address.state_code || address.state))?.name ?? address.state
  return [
    [address.first_name, address.last_name].filter(Boolean).join(' '),
    address.company,
    address.address_1,
    address.address_2,
    [address.city, [state, address.postcode].filter(Boolean).join(' ')].filter(Boolean).join(', '),
    country?.name ?? address.country,
    address.phone,
  ].filter((line): line is string => Boolean(line && line.trim()))
}

/** sameAddress: both addresses are the same place (email aside), so billing can read "Same as shipping address". */
export function sameAddress(a: Address & { state_code?: string; country_code?: string }, b: Address & { state_code?: string; country_code?: string }): boolean {
  const tidy = (x: typeof a) => Object.fromEntries(Object.entries(x).map(([k, v]) => [k, typeof v === 'string' ? v.trim().replace(/\s+/g, ' ') : v])) as typeof a
  const lines = (x: typeof a) => addressLines(tidy(x), [])
  const one = lines(a)
  const two = lines(b)
  return !isEmpty(a) && one.length === two.length && one.every((l, i) => l === two[i])
}

// Where the house number comes first, and where the town comes before the postcode (as the checkout's pickup list).
const NUMBER_FIRST = ['FR', 'GB', 'IE', 'LU', 'MC', 'US', 'CA', 'AU', 'NZ']
const TOWN_FIRST = ['GB', 'IE', 'US', 'CA', 'AU']

/**
 * Where an order goes, for its details: a pickup order's point and the person collecting it (its shipping address is
 * the point, never to be read as the shopper's own address, and billing never "same as shipping"), else the address.
 */
export function orderDelivery(o: { shipping_address: OrderAddress; billing_address: OrderAddress; pickup_point?: OrderPickup | null }, countries: Country[]) {
  const p = o.pickup_point
  if (!p) {
    const lines = addressLines(o.shipping_address, countries)
    return { pickup: false, lines, collector: '', same: lines.length > 0 && sameAddress(o.billing_address, o.shipping_address) }
  }
  const street = (NUMBER_FIRST.includes(p.country) ? [p.house_number, p.street] : [p.street, p.house_number]).filter(Boolean).join(' ')
  const town = (TOWN_FIRST.includes(p.country) ? [p.city, p.postcode] : [p.postcode, p.city]).filter(Boolean).join(' ')
  const a = o.shipping_address
  return { pickup: true, lines: [p.name, p.carrier_name, [street, town].filter(Boolean).join(', ')].filter(Boolean), collector: [a.first_name, a.last_name].filter(Boolean).join(' '), same: false }
}
