// @vitest-environment jsdom
// A signed-in buyer ordering for a company: whose address goes where, and what the page says about the deposit and the tax.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { words } from '../test-words'
import { createStore, type Store } from './store'

const home = { country: 'US', address_1: 'Home', address_2: 'Apt 3' }
const fixed = { id: '7', company: 'ABC', name: 'Depot', terms: 30, review: false, flexible: false, revision: '1', address: { country: 'US', address_1: 'Warehouse', city: 'Reno' } }
const open = { ...fixed, id: '8', name: 'Site', flexible: true, address: {} }
const billed = { ...fixed, id: '9', name: 'Office', billing_address: { country: 'US', address_1: 'Accounts', city: 'Austin' } }
const once = { ...fixed, id: '10', name: 'New', address: {} }
const field = (key: string) => ({ key, label: key, type: 'text', required: false, hidden: false, index: 1 })
const form = {
  countries: [{ code: 'US', name: 'United States', states: [] }], shipping_countries: ['US'], payment_methods: [], address_locale: {},
  fields: { order: [], contact: [{ ...field('email'), type: 'email' }], address: ['country', 'first_name', 'last_name', 'phone', 'address_1', 'address_2', 'city'].map(field) },
}
const delivery = { package_id: '0', name: 'Shipping', rates: [{ rate_id: 'r', name: 'Standard', price: 0, selected: true }] }
const terms = { company_deposit: { percent: 30, amount: 3000, balance: 7000, terms: 30 } }

let order: Record<string, any>
let sent: any[]
let account: Record<string, any>
let host: HTMLElement
beforeEach(() => {
  sent = []
  order = {
    cart: { items: [{ key: 'a', title: 'Cup', quantity: 1, total: 10000 }], discounts: [], subtotal: 10000, shipping_total: 0, tax_total: 0, currency: 'USD', total: 10000, currency_decimals: 2 },
    needs_shipping: true, needs_payment: false, billing_address: {}, shipping_address: home, shipping_packages: [], payment_methods: [], problems: [],
    company_locations: [fixed, open, billed, once],
  }
  Element.prototype.scrollIntoView = () => {}
  window.matchMedia = ((media: string) => ({ media, matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  account = {}
  vi.stubGlobal('fetch', vi.fn(async (url: string, options?: RequestInit) => {
    if (String(url).includes('/v1/account')) return new Response(JSON.stringify({ data: account }), { headers: { 'Content-Type': 'application/json' } })
    const body = JSON.parse(String(options?.body || '{}'))
    if (options?.method === 'PUT') sent.push(body)
    order = { ...order, ...body }
    return new Response(JSON.stringify({ data: order }), { headers: { 'Content-Type': 'application/json' } })
  }))
  host = document.body.appendChild(document.createElement('div'))
})
afterEach(() => { act(() => render(null, host)); host.remove(); vi.unstubAllGlobals() })

const start = async () => {
  const store = createStore({ home_url: '/', cart_url: '/cart/', locale: 'en', strings: words(), form: form as any })
  await store.start()
  expect(store.view.value).toBe('form')
  return store
}
const draw = async (store: Store) => {
  const { App } = await import('./App')
  await act(async () => { render(h(App, { store, root: host, skeleton: '' }), host); await new Promise((r) => setTimeout(r)) })
}
const ship = (store: Store) => store.values.value.shipping_address
const bill = (store: Store) => store.values.value.billing_address

it('keeps the personal and each company delivery address separate during checkout', async () => {
  const store = await start()
  await store.chooseCompany('7')
  expect(ship(store).address_1).toBe('Warehouse')
  expect(ship(store).address_2).toBeFalsy()
  await store.chooseCompany('8')
  expect(ship(store).address_1).toBeFalsy()
  store.setField('shipping_address', 'address_1', 'Annex')
  store.purchaseOrder.value = 'Test'
  await store.chooseCompany('')
  expect(store.purchaseOrder.value).toBe('')
  expect(ship(store)).toEqual(home)
  await store.chooseCompany('8')
  expect(ship(store).address_1).toBe('Annex')
})

it('fills a location’s billing and delivery address, keeps the buyer’s contact, and gives the personal ones back', async () => {
  order.billing_address = { country: 'US', address_1: 'My bank street', email: 'ann@example.com' }
  const store = await start()
  store.billingSame.value = false
  for (const [key, value] of [['first_name', 'Ann'], ['last_name', 'Lee'], ['phone', '555']]) store.setField('shipping_address', key!, value)
  store.setField('billing_address', 'first_name', 'Bob')

  await store.chooseCompany('9')
  expect(ship(store)).toMatchObject({ company: 'ABC', address_1: 'Warehouse', first_name: 'Ann', last_name: 'Lee', phone: '555' })
  expect(bill(store)).toMatchObject({ company: 'ABC', address_1: 'Accounts', city: 'Austin', first_name: 'Bob', email: 'ann@example.com' })
  expect(store.billingSame.value).toBe(false)
  expect(store.locked('billing_address', 'address_1')).toBe(true)
  expect(store.locked('billing_address', 'first_name')).toBe(false)
  expect(sent.at(-1)).toMatchObject({ company_location_id: '9', billing_address: { address_1: 'Accounts' }, shipping_address: { address_1: 'Warehouse' } })

  // No billing address of its own: the delivery address, and nothing of the buyer's own in the hidden fields.
  await store.chooseCompany('7')
  expect(store.billingSame.value).toBe(true)
  expect(sent.at(-1).billing_address).toMatchObject({ address_1: 'Warehouse', email: 'ann@example.com' })
  expect(JSON.stringify(bill(store))).not.toMatch(/My bank street|Accounts/)

  await store.chooseCompany('')
  expect(ship(store)).toMatchObject({ address_1: 'Home', first_name: 'Ann' })
  expect(bill(store)).toMatchObject({ address_1: 'My bank street', first_name: 'Bob', email: 'ann@example.com' })
  expect(store.billingSame.value).toBe(false)
  expect(JSON.stringify([ship(store), bill(store)])).not.toMatch(/ABC|Warehouse|Accounts/)
})

it('does not carry a location’s own recipient into the personal order', async () => {
  order.company_locations = [{ ...fixed, address: { ...fixed.address, first_name: 'Dock', phone: '999' } }]
  const store = await start()
  await store.chooseCompany('7')
  expect(ship(store)).toMatchObject({ first_name: 'Dock' })
  await store.chooseCompany('')
  expect(ship(store)).toEqual(home)
})

it('a page loaded with a location chosen shows its billing address, and a personal order starts without the company’s', async () => {
  Object.assign(order, { company_location_id: '9', shipping_address: billed.address, billing_address: { email: 'ann@example.com' } })
  const store = await start()
  expect(store.billingSame.value).toBe(false)
  expect(bill(store)).toMatchObject({ address_1: 'Accounts', email: 'ann@example.com' })
  await store.chooseCompany('')
  expect(ship(store).address_1).toBeFalsy()
  expect(bill(store).address_1).toBeFalsy()
})

it('returns to the personal address when the store withdraws the location', async () => {
  Object.assign(order, { payment_methods: ['company_terms'], shipping_packages: [delivery] })
  const store = await start()
  await store.chooseCompany('7')
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ data: { ...order, company_location_id: undefined, company_locations: [], shipping_address: {} } }), { headers: { 'Content-Type': 'application/json' } })))
  await store.submit()
  expect(ship(store).address_1).toBe('Home')
})

it('takes a one-time address only for review when a location has none', async () => {
  const store = await start()
  await store.chooseCompany('10')
  expect(store.locked('shipping_address', 'address_1')).toBe(false)
  await store.chooseCompany('7')
  expect(store.locked('shipping_address', 'address_1')).toBe(true)
  await store.chooseCompany('10')
  order = { ...order, ...terms }
  await draw(store)
  expect(host.querySelector<HTMLInputElement>('#merqa-shipping_address-address_1')!.disabled).toBe(false)
  expect(host.textContent).toContain('This location has no saved delivery address.')
  expect(host.querySelector('#merqa-co-submit')!.textContent).toBe('Submit for review')
})

it('shows the server’s deposit and balance beside the whole total, paid to the store and never charged here', async () => {
  Object.assign(order, terms, { payment_methods: ['company_terms'], shipping_packages: [delivery] })
  order.cart.total = 10001 // the page splits nothing itself
  const store = await start()
  await store.chooseCompany('7')
  await draw(store)
  const summary = host.querySelector('.merqa-co-aside')!.textContent!
  expect(summary).toContain('$100.01')
  for (const text of ['Deposit (30%)', '$30.00', 'Remaining balance', '$70.00']) expect(summary).toContain(text)
  const payment = host.querySelector('[data-step=payment]')!.textContent!
  expect(payment).toContain('Nothing is charged online.')
  expect(payment).toContain('Net 30 days')
  expect(host.querySelector('#merqa-co-submit')!.textContent).not.toMatch(/^Pay/)
  expect(host.querySelector('[data-method=company_terms]')).toBeTruthy()

  order.company_locations = [{ ...fixed, review: true }]
  await act(async () => { await store.chooseCompany('7') })
  const review = host.querySelector('[data-step=payment]')!.textContent!
  expect(review).toContain('The deposit is collected only after the order is approved.')
  expect(review).not.toContain('Pay the deposit')
})

it('says why a company order has no tax, and nothing for any other order', async () => {
  order.company_reverse_charge = true
  const store = await start()
  await draw(store)
  const totals = () => host.querySelector('.merqa-co-aside .merqa-co-totals')!.textContent!
  expect(totals()).toContain('Reverse charge')
  await act(async () => { store.checkout.value = { ...store.checkout.value!, company_reverse_charge: false, company_tax_exempt: true } })
  expect(totals()).toContain('Tax exempt')
  await act(async () => { store.checkout.value = { ...store.checkout.value!, company_tax_exempt: false } })
  expect(totals()).not.toMatch(/Tax/)
  expect(host.querySelector('.merqa-co-deposit')).toBeNull()
})

const settle = () => new Promise((r) => setTimeout(r, 20))

it('entered from a cart with a location chosen: the company’s addresses, never the personal ones the cart still had', async () => {
  const mine = { country: 'US', address_1: 'My street', first_name: 'Ann', last_name: 'Lee', email: 'ann@example.com' }
  Object.assign(order, { company_location_id: '7', billing_address: mine, shipping_address: { company: 'ABC', first_name: '', last_name: '', phone: '', ...fixed.address } })
  const store = await start()
  await settle()
  expect(ship(store)).toMatchObject({ company: 'ABC', address_1: 'Warehouse', first_name: 'Ann', last_name: 'Lee' })
  expect(store.billingSame.value).toBe(true)
  expect(JSON.stringify(bill(store))).not.toContain('My street')
  // The store priced the cart for the personal billing address: it hears about the company's.
  expect(sent).toHaveLength(1)
  expect(sent[0]).toMatchObject({ billing_address: { address_1: 'Warehouse', email: 'ann@example.com' }, shipping_address: { address_1: 'Warehouse' } })
  await draw(store)
  await settle() // the page starts the store once more
  expect(host.querySelector<HTMLSelectElement>('#company-location')!.value).toBe('7')
  expect(host.querySelector('#company-po')).toBeTruthy()

  await act(async () => { await store.chooseCompany('') })
  expect(ship(store)).toMatchObject({ address_1: 'My street', first_name: 'Ann' })
  expect(ship(store).email).toBeUndefined()
  expect(bill(store)).toMatchObject({ address_1: 'My street', email: 'ann@example.com' })
  expect(JSON.stringify([ship(store), bill(store)])).not.toMatch(/ABC|Warehouse/)
  expect(host.querySelector('#company-po')).toBeNull()
})

it('entered with a flexible location: its default address is filled in and priced, one typed for it before is kept', async () => {
  const site = { ...open, address: { country: 'US', address_1: 'Dock 4', city: 'Reno' } }
  Object.assign(order, { company_locations: [site], company_location_id: '8', billing_address: {}, shipping_address: {} })
  const store = await start()
  await settle()
  expect(ship(store).address_1).toBe('Dock 4')
  expect(sent.at(-1)).toMatchObject({ shipping_address: { address_1: 'Dock 4' } })

  const typed = { country: 'US', company: 'ABC', address_1: 'Annex' }
  Object.assign(order, { billing_address: { ...typed, email: 'ann@example.com' }, shipping_address: typed })
  sent = []
  const again = await start()
  await settle()
  expect(ship(again).address_1).toBe('Annex')
  expect(sent).toEqual([])
  await again.chooseCompany('')
  expect(JSON.stringify([ship(again), bill(again)])).not.toMatch(/ABC|Annex/)
})

it('a company order is the signed-in buyer’s: their email is filled in and fixed, the personal one comes back', async () => {
  account = { signed_in: true, customer: { email: 'buyer@example.com' } }
  order.billing_address = { country: 'US', email: 'gift@example.com' }
  const store = await start()
  expect(store.locked('billing_address', 'email')).toBe(false)
  await store.chooseCompany('7')
  expect(bill(store).email).toBe('buyer@example.com')
  expect(sent.at(-1).billing_address.email).toBe('buyer@example.com')
  expect(store.locked('billing_address', 'email')).toBe(true)
  await store.chooseCompany('')
  expect(bill(store).email).toBe('gift@example.com')
  expect(store.locked('billing_address', 'email')).toBe(false)

  Object.assign(order, { company_location_id: '7', billing_address: {}, shipping_address: fixed.address })
  expect(bill(await start()).email).toBe('buyer@example.com')
})

it('submits a preselected location for review with its revision and purchase order number', async () => {
  Object.assign(order, { company_locations: [{ ...fixed, review: true }], company_location_id: '7', shipping_address: { ...fixed.address, first_name: 'Ann' }, billing_address: { email: 'ann@example.com' }, payment_methods: ['company_terms'], shipping_packages: [delivery] })
  const store = await start()
  await settle()
  await draw(store)
  expect(host.querySelector('#merqa-co-submit')!.textContent).toBe('Submit for review')
  store.purchaseOrder.value = ' PO-9 '
  const reply = fetch
  const posted: any[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, options?: RequestInit) => {
    if (options?.method !== 'POST') return reply(url, options)
    posted.push(JSON.parse(String(options.body)))
    return new Response(JSON.stringify({ data: { order: { number: '5' }, payment: { status: 'success' } } }), { headers: { 'Content-Type': 'application/json' } })
  }))
  await act(async () => { await store.submit() })
  expect(posted[0]).toMatchObject({ company_location_id: '7', company_revision: '1', purchase_order: 'PO-9', payment_method: 'company_terms', shipping_address: { address_1: 'Warehouse' } })
})

it('keeps a separate billing address typed for the company before a reload', async () => {
  Object.assign(order, { company_location_id: '7', shipping_address: { ...fixed.address, company: 'ABC' }, billing_address: { country: 'US', company: 'ABC', address_1: 'Head office', email: 'ann@example.com' } })
  const store = await start()
  await settle()
  expect(store.billingSame.value).toBe(false)
  expect(bill(store).address_1).toBe('Head office')
  expect(sent).toEqual([])
})

it('reads the locations again when the store refuses the one chosen', async () => {
  const store = await start()
  vi.stubGlobal('fetch', vi.fn(async (_: string, options?: RequestInit) => options?.method === 'PUT'
    ? new Response(JSON.stringify({ error: { code: 'cart_changed', message: 'This company location is no longer available.' } }), { status: 409, headers: { 'Content-Type': 'application/json' } })
    : new Response(JSON.stringify({ data: { ...order, company_locations: [open] } }), { headers: { 'Content-Type': 'application/json' } })))
  await store.chooseCompany('7')
  expect(store.checkout.value!.company_locations!.map((l) => l.id)).toEqual(['8'])
  expect(store.location.value).toBeUndefined()
  expect(store.banner.value).toBeTruthy()
  expect(ship(store)).toEqual(home)
})
