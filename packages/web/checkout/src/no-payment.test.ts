// N-5 (s6 regression): a store with no payment method sent payment_methods as null, checkout.js threw
// "Cannot read properties of null (reading 'filter')" and the page stayed on its skeleton. The page now
// reads a missing list as none and draws the form, which says no payment method is available.
import { afterEach, expect, it, vi } from 'vitest'
import * as M from './model'
import { createStore } from './page/store'

afterEach(() => vi.unstubAllGlobals())

const form = (payment_methods: unknown) =>
  ({ countries: [{ code: 'CN', name: 'China', states: [] }], shipping_countries: ['CN'], payment_methods, fields: { address: [], order: [], contact: [] }, address_locale: {} }) as any

const checkout = (payment_methods: unknown) => ({
  cart: { currency: 'EUR', currency_decimals: 2, items: [{ key: 'a', title: 'Linen shirt', quantity: 1, total: 7021, image: '' }], subtotal: 7021, discounts: [], shipping_total: 0, tax_total: 0, total: 7021 },
  needs_shipping: false, billing_address: { country: 'CN' }, shipping_address: { country: 'CN' }, shipping_packages: [], payment_methods, problems: [],
})

it('reads a null or missing payment method list as none', () => {
  const hosts = () => true
  for (const offered of [null, undefined, []]) {
    expect(M.paymentMethods(form(offered), { payment_methods: ['cod'] } as any, hosts)).toEqual([])
    expect(M.paymentMethods(form([{ id: 'cod', title: 'Cash', has_fields: false }]), { payment_methods: offered } as any, hosts)).toEqual([])
    expect(M.localizeForm(form(offered), (k) => k).payment_methods).toEqual([])
    expect(M.payMethods(offered as any, hosts)).toEqual([])
  }
  expect(M.paymentMethods(form([{ id: 'cod', title: 'Cash', has_fields: false }]), { payment_methods: ['cod'] } as any, hosts).map((m) => m.id)).toEqual(['cod'])
})

it('draws the checkout form without a payment method instead of failing on the skeleton', async () => {
  for (const [inForm, inCart] of [[null, null], [[], []], [undefined, null]]) {
    vi.stubGlobal('window', { location: { pathname: '/checkout/', href: 'https://shop.test/checkout/', search: '' } })
    vi.stubGlobal('document', { dispatchEvent: () => true })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ data: checkout(inCart) }), { status: 200, headers: { 'Content-Type': 'application/json' } })))
    const store = createStore({ home_url: '/', cart_url: '/cart/', locale: 'zh-CN', locale_code: 'zh_CN', form: form(inForm) })
    await store.start()
    expect(store.view.value).toBe('form')
    expect(store.methods.value).toEqual([])
  }
})

it('a preview without payment methods draws the form', async () => {
  vi.stubGlobal('window', { location: { pathname: '/checkout' } })
  vi.stubGlobal('fetch', vi.fn())
  const store = createStore({ home_url: '/', cart_url: '/cart', preview: { session: 'p', adminOrigin: '', currency: 'EUR', currency_decimals: 2 }, form: form(null) })
  await store.start()
  expect(store.view.value).toBe('form')
  expect(store.methods.value).toEqual([])
})
