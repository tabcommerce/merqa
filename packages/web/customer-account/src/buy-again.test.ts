import { expect, it, vi } from 'vitest'

import { createApi, type CompanyLocation, type Order } from './api'
import { buyers, priceChanges } from './buy-again'

const depot = { id: '7', company: 'ABC', name: 'Depot' } as CompanyLocation
const site = { id: '8', company: 'ABC', name: 'Site' } as CompanyLocation
const purchase = { location_id: '7', company: 'ABC', location: 'Depot', terms: 30, review: false }

it('starts from whoever the order was for, and never falls back to a personal order', () => {
  expect(buyers(purchase, [site, depot])).toEqual({ options: ['7', '8', ''], initial: '7', lost: '' })
  expect(buyers(purchase, [site])).toEqual({ options: ['8', ''], initial: null, lost: 'ABC · Depot' })
  expect(buyers(purchase, [])).toEqual({ options: [''], initial: null, lost: 'ABC · Depot' })
  expect(buyers(null, [depot])).toEqual({ options: ['', '7'], initial: '', lost: '' })
  // Nothing to choose: a customer who only shops for themselves.
  expect(buyers(null, undefined)).toBeNull()
})

const line = (over: object) => ({ product_id: 5, variation_id: 12, name: 'Cup', quantity: 2, subtotal: 2000, ...over })
const order = (lines: object[], over: object = {}) => ({ currency: 'USD', currency_decimals: 2, line_items: lines, ...over }) as unknown as Order
const cart = (items: object[], over: object = {}) => ({ currency: 'USD', currency_decimals: 2, items, ...over }) as never

it('compares the price of one unit with the order’s, only where the two can be compared', () => {
  const now = cart([{ id: 12, quantity: 5, subtotal: 6000 }, { id: 6, quantity: 1, subtotal: 700 }])
  expect(priceChanges(order([line({}), line({ product_id: 6, variation_id: 0, name: 'Mat', quantity: 1, subtotal: 700 })]), now)).toEqual([{ name: 'Cup', before: 1000, after: 1200 }])
  expect(priceChanges(order([line({})], { currency: 'EUR' }), now)).toEqual([])
  expect(priceChanges(order([line({})], { tax_included: true }), now)).toEqual([])
  expect(priceChanges(order([line({ quantity: 0 })]), now)).toEqual([])
  // Three for 10.00 is the same price in both, not a change by rounding.
  expect(priceChanges(order([line({ quantity: 3, subtotal: 1000 })]), cart([{ id: 12, quantity: 6, subtotal: 2000 }]))).toEqual([])
})

type Call = { method: string; path: string; body: any }
function shop(answer: (call: Call, n: number) => [number, unknown]) {
  const calls: Call[] = []
  const send = vi.fn(async (url: string, init: RequestInit) => {
    const call = { method: init.method!, path: url.replace('/api/storefront/v1', '').split('?')[0]!, body: init.body ? JSON.parse(String(init.body)) : undefined }
    const [status, body] = answer(call, calls.push(call))
    return new Response(JSON.stringify(status < 400 ? { data: body } : { error: body }), { status })
  })
  return { calls, api: createApi({ market: '', locale_code: '' }, { fetch: send as unknown as typeof fetch, onSignedOut: () => {} }) }
}
const lines = [{ product_id: 5, variation_id: 12, quantity: 2 }, { product_id: 6, variation_id: 0, quantity: 1 }]

it('selects the location before it adds anything', async () => {
  const { api, calls } = shop((c) => [200, c.method === 'PUT' ? { cart: { company_location_id: '7', items: [] } } : c.method === 'GET' ? { items: [] } : { company_location_id: '7', items: [{}] }])
  const done = await api.addToCart(lines, '7')
  expect(calls.map((c) => c.method + ' ' + c.path)).toEqual(['GET /cart', 'PUT /checkout/customer', 'POST /cart/items', 'POST /cart/items'])
  expect(calls[1]!.body).toEqual({ company_location_id: '7' })
  expect(done.added).toEqual(lines)
})

it('leaves a cart that is already for the buyer alone', async () => {
  const { api, calls } = shop(() => [200, { items: [] }])
  await api.addToCart(lines, '')
  expect(calls.map((c) => c.method)).toEqual(['GET', 'POST', 'POST'])
})

it('adds nothing when the store refuses the location, or answers with another buyer', async () => {
  const refused = shop((c) => c.method === 'PUT' ? [409, { code: 'cart_changed' }] : [200, { items: [] }])
  await expect(refused.api.addToCart(lines, '7')).rejects.toMatchObject({ code: 'cart_changed' })
  const ignored = shop((c) => [200, c.method === 'PUT' ? { cart: { items: [] } } : { items: [] }])
  await expect(ignored.api.addToCart(lines, '7')).rejects.toMatchObject({ code: 'cart_changed' })
  for (const { calls } of [refused, ignored]) expect(calls.some((c) => c.method === 'POST')).toBe(false)
})

it('stops at once when the cart stops being for the chosen location', async () => {
  const { api, calls } = shop((c) => [200, c.method === 'PUT' ? { cart: { company_location_id: '7' } } : { items: [] }])
  await expect(api.addToCart(lines, '7')).rejects.toMatchObject({ code: 'buyer_changed' })
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

it('repeats a call only after the store dropped an expired cart, and skips what it cannot sell', async () => {
  const { api, calls } = shop((c, n) => n === 1 ? [409, { code: 'cart_expired' }] : c.body.id === 6 ? [404, { code: 'product_unavailable' }] : [200, { items: [] }])
  expect((await api.addToCart(lines)).added).toEqual([lines[0]])
  expect(calls.map((c) => c.body.id)).toEqual([12, 12, 6])
})
