// @vitest-environment jsdom
// Files only: the store waives the buyer's name and street when the order is free or settled by the store itself, and
// requires them otherwise (cart Submit). The page asks for exactly what the store then checks.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { words } from '../test-words'
import { createStore, type Store } from './store'

const personal = ['address_1', 'first_name', 'last_name']
const field = (key: string) => ({ key, label: key, type: 'text', required: personal.includes(key), hidden: false, index: 1 })
const methods = [{ id: 'bacs', title: 'Transfer', description: '', has_fields: false }, { id: 'merqa_paypal', title: 'PayPal', description: '', has_fields: false, component: 'paypal' }]
const form = {
  countries: [{ code: 'US', name: 'United States', states: [] }], shipping_countries: ['US'], payment_methods: methods, address_locale: {},
  fields: { order: [], contact: [{ ...field('email'), type: 'email' }], address: ['country', ...personal, 'phone', 'city'].map(field) },
}
const place = { id: '8', company: 'ABC', name: 'Site', terms: 30, review: false, flexible: true, revision: '1', address: {} }

let order: Record<string, any>
let sent: any[]
let host: HTMLElement
beforeEach(() => {
  sent = []
  order = {
    cart: { items: [{ key: 'a', title: 'Guide', quantity: 1, total: 1000 }], discounts: [], subtotal: 1000, shipping_total: 0, tax_total: 0, currency: 'USD', total: 1000, currency_decimals: 2 },
    digital_only: true, needs_shipping: false, needs_payment: true, billing_address: { email: 'ann@example.com' }, shipping_address: {}, shipping_packages: [], payment_methods: ['bacs', 'merqa_paypal'], problems: [], company_locations: [],
  }
  Element.prototype.scrollIntoView = () => {}
  window.matchMedia = ((media: string) => ({ media, matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  vi.stubGlobal('fetch', vi.fn(async (_: string, options?: RequestInit) => {
    if (options?.method === 'POST') sent.push(JSON.parse(String(options.body)))
    return new Response(JSON.stringify({ data: order }), { headers: { 'Content-Type': 'application/json' } })
  }))
  host = document.body.appendChild(document.createElement('div'))
})
afterEach(() => { act(() => render(null, host)); host.remove(); vi.unstubAllGlobals() })

async function page(): Promise<Store> {
  const store = createStore({ home_url: '/', cart_url: '/cart/', locale: 'en', strings: words(), form: form as any })
  const { App } = await import('./App')
  await act(async () => { render(h(App, { store, root: host, skeleton: '' }), host) })
  await act(() => new Promise<void>((r) => setTimeout(r, 20)))
  return store
}
const input = (key: string) => host.querySelector<HTMLInputElement>('#merqa-billing_address-' + key)
const asked = () => personal.filter((key) => input(key) && !input(key)!.disabled)

it.each([['on payment terms', { terms: 30 }], ['awaiting approval', { terms: 0, review: true }]])('a company order %s asks for the name and street', async (_, policy) => {
  Object.assign(order, { needs_payment: false, payment_methods: ['company_terms'], company_locations: [{ ...place, ...policy }], company_location_id: '8' })
  const store = await page()
  expect(asked()).toEqual(personal)
  await act(async () => { await store.submit() })
  for (const key of personal) expect(input(key)!.getAttribute('aria-invalid'), key).toBe('true')
  expect(sent).toEqual([])
})

it('a personal order asks a provider’s buyer for them, and nobody when it is free or settled by the store', async () => {
  const store = await page()
  expect(asked()).toEqual([])
  await act(async () => { store.payment.value = 'merqa_paypal' })
  expect(asked()).toEqual(personal)
  await act(async () => { store.checkout.value = { ...store.checkout.value!, needs_payment: false, cart: { ...store.checkout.value!.cart, total: 0 } } })
  expect(asked()).toEqual([])
})

it('a free company order leaves them out, as the store does', async () => {
  Object.assign(order, { needs_payment: false, payment_methods: ['company_terms'], company_locations: [place], company_location_id: '8', cart: { ...order.cart, total: 0 } })
  await page()
  expect(asked()).toEqual([])
})
