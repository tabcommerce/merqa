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

// The market cannot sell the location's catalog: reads answer a retail preview, a location alone answers the real cart.
const blockedText = 'Le catalogue de ce lieu n’est pas disponible sur ce marché.'
function market({ shown = [], real = order.cart.items, refuse = false }: { shown?: any[]; real?: any[]; refuse?: boolean } = {}) {
  let blocked = true
  const calls: any[] = []
  const cart = order.cart
  const base = { ...order, payment_methods: ['company_terms'], shipping_packages: [delivery], company_location_id: '7' }
  const preview = { ...base, cart: { ...cart, items: shown }, needs_shipping: shown.length > 0, payment_methods: [], shipping_packages: [], shipping_address: { ...fixed.address, company: 'ABC' }, problems: [{ code: 'company_catalog_unavailable', message: blockedText }] }
  let now: Record<string, any> = { ...base, cart: { ...cart, items: real }, needs_shipping: real.length > 0, shipping_address: {} }
  vi.stubGlobal('fetch', vi.fn(async (url: string, options?: RequestInit) => {
    const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
    if (String(url).includes('/v1/account')) return json({ data: account })
    if (!options?.method || options.method === 'GET') return json({ data: blocked ? preview : now })
    const body = JSON.parse(String(options.body))
    calls.push({ method: options.method, ...body })
    if (blocked && (refuse || !('company_location_id' in body) || 'shipping_address' in body || 'billing_address' in body)) return json({ error: { code: 'cart_changed', message: blockedText } }, 409)
    blocked = false
    now = { ...now, ...body }
    return json({ data: now })
  }))
  return calls
}
const page = async () => {
  const store = createStore({ home_url: '/', cart_url: '/cart/', locale: 'en', strings: words(), form: form as any })
  await draw(store)
  await act(async () => { await settle() })
  return store
}
const pick = async (id: string) => act(async () => {
  const select = host.querySelector<HTMLSelectElement>('#company-location')!
  select.value = id
  select.dispatchEvent(new Event('change', { bubbles: true }))
  await settle()
  await settle()
})

it('a market that hides every item of a company’s cart says so, on arrival and after a reload, never that the cart is empty', async () => {
  const calls = market()
  for (let visit = 0; visit < 2; visit++) {
    const store = await page()
    expect(host.querySelector('[role=alert]')!.textContent).toContain(blockedText)
    expect(host.textContent).not.toContain(store.t('empty'))
    expect(host.querySelector<HTMLAnchorElement>('.merqa-co-banner a')!.getAttribute('href')).toBe('/cart/')
    expect(host.querySelector<HTMLSelectElement>('#company-location')!.value).toBe('7')
    expect([...host.querySelectorAll('#company-location option')].map((o) => (o as HTMLOptionElement).value)).toEqual(['', '7', '8', '9', '10'])
    expect(host.querySelector('#merqa-co-form, #merqa-co-submit')).toBeNull()
    await store.submit()
    act(() => render(null, host))
  }
  expect(calls).toEqual([])
})

it('from that preview, a personal order or another location brings the items and the form back', async () => {
  for (const [id, street] of [['', undefined], ['9', 'Warehouse']] as const) {
    const calls = market()
    const store = await page()
    await pick(id)
    expect(calls[0]).toEqual({ method: 'PUT', company_location_id: id })
    expect(store.view.value).toBe('form')
    expect(host.textContent).not.toContain(blockedText)
    expect(host.textContent).toContain('Cup')
    expect(ship(store).address_1).toBe(street)
    expect(store.billingSame.value).toBe(id === '')
    if (id) {
      expect(bill(store).address_1).toBe('Accounts')
      expect(calls[1]).toMatchObject({ shipping_address: { address_1: 'Warehouse' }, billing_address: { address_1: 'Accounts' } })
    } else {
      expect(calls).toHaveLength(1)
      expect(JSON.stringify([ship(store), bill(store)])).not.toMatch(/ABC|Warehouse/)
    }
    act(() => render(null, host))
  }
})

it('from that preview, with or without items shown, a cart that holds nothing is the ordinary empty cart and hears of no address', async () => {
  const shown = order.cart.items
  for (const items of [[], shown]) for (const id of ['', '9']) {
    const calls = market({ shown: items, real: [] })
    const store = await page()
    if (items.length) store.setField('shipping_address', 'address_1', 'Annex')
    const choosing = pick(id)
    store.fieldChanged('shipping_address', 'city') // typed on while the store answers
    await choosing
    await act(async () => { await new Promise((r) => setTimeout(r, 450)) })
    expect(calls).toEqual([{ method: 'PUT', company_location_id: id }])
    expect(store.view.value).toBe('empty')
    expect(host.textContent).toContain(store.t('empty'))
    expect(host.textContent).not.toContain(blockedText)
    expect(host.querySelector('#company-location, #merqa-co-form')).toBeNull()
    act(() => render(null, host))
  }
})

it('a refused choice keeps the preview, its reason and the way back', async () => {
  market({ refuse: true })
  const store = await page()
  await pick('8')
  expect(store.view.value).toBe('empty')
  expect(host.querySelector<HTMLSelectElement>('#company-location')!.value).toBe('7')
  expect(host.querySelector('[role=alert]')!.textContent).toContain(blockedText)
  expect(host.querySelector('.merqa-co-banner a')).toBeTruthy()
  vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('offline') }))
  await pick('')
  expect(store.view.value).toBe('empty')
  expect(host.querySelector('.merqa-co-banner a')).toBeTruthy()
  act(() => store.say(''))
  expect(host.querySelector('[role=alert]')!.textContent).toContain(blockedText)
})

it('a preview that still shows items keeps the form but sends no order and no address, until another choice is made', async () => {
  const calls = market({ shown: order.cart.items })
  const store = await page()
  expect(host.querySelector('[role=alert]')!.textContent).toContain(blockedText)
  expect(host.querySelector<HTMLButtonElement>('#merqa-co-submit')!.disabled).toBe(true)
  expect(host.querySelector<HTMLButtonElement>('.merqa-co-paybar button')!.disabled).toBe(true)
  await act(async () => { store.setField('shipping_address', 'first_name', 'Ann'); store.fieldChanged('shipping_address', 'city'); await store.submit(); await new Promise((r) => setTimeout(r, 450)) })
  expect(calls).toEqual([])
  await pick('8')
  expect(calls[0]).toEqual({ method: 'PUT', company_location_id: '8' })
  expect(host.textContent).not.toContain(blockedText)
  expect(host.querySelector<HTMLButtonElement>('#merqa-co-submit')!.disabled).toBe(false)
  expect(ship(store)).toMatchObject({ company: 'ABC', first_name: 'Ann' })
  expect(ship(store).address_1).toBeFalsy()
  await pick('7')
  expect(ship(store).address_1).toBe('Warehouse')
})

it('an empty cart without that problem stays the ordinary empty page', async () => {
  order.cart = { ...order.cart, items: [] }
  const store = await page()
  expect(host.textContent).toContain(store.t('empty'))
  expect(host.querySelector('#company-location')).toBeNull()
  expect(sent).toEqual([])
})

it('from that preview, a choice refused because the quote ended opens the personal cart it left', async () => {
  market()
  const store = await page()
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
  const mine = { ...order, shipping_address: {}, payment_methods: ['company_terms'], shipping_packages: [delivery] }
  vi.stubGlobal('fetch', vi.fn(async (_: string, options?: RequestInit) => options?.method === 'PUT' ? json({ error: { code: 'cart_changed', message: 'Review your cart.' } }, 409) : json({ data: mine })))
  await pick('8')
  expect(store.view.value).toBe('form')
  expect(store.location.value).toBeUndefined()
  expect(store.billingSame.value).toBe(true)
  expect(ship(store).address_1).toBeFalsy()
  expect(host.querySelector('[role=alert]')!.textContent).toContain('Review your cart.')
  expect(host.textContent).not.toContain(blockedText)
})

it('an email typed while a switch to the personal order is answered stays; untouched, the personal one comes back', async () => {
  for (const preview of [false, true]) for (const typed of ['new@example.com', '', undefined]) {
    order.billing_address = { country: 'US', email: 'old@example.com' }
    Object.assign(order, { company_location_id: undefined, shipping_address: home })
    const store = await start()
    await store.chooseCompany('7')
    store.setField('billing_address', 'email', 'work@example.com')
    if (preview) store.checkout.value = { ...store.checkout.value!, problems: [{ code: 'company_catalog_unavailable', message: blockedText }] }
    const reply = fetch
    vi.stubGlobal('fetch', vi.fn(async (url: string, options?: RequestInit) => {
      if (options?.method === 'PUT' && 'company_location_id' in JSON.parse(String(options.body)) && typed !== undefined) store.setField('billing_address', 'email', typed)
      return reply(url, options)
    }))
    await store.chooseCompany('')
    expect(bill(store).email).toBe(typed ?? 'old@example.com')
    expect(ship(store).address_1).not.toBe('Warehouse')
    vi.stubGlobal('fetch', reply)
  }
})

const stripe = { id: 'merqa_stripe', title: 'Card', description: '', has_fields: true, component: 'stripe', config: { publishable_key: 'pk', stripe_generation: 'g1', checkout_generation: 'g1' } }
const net7 = { ...fixed, terms: 7 }
/** Net 7 with a 25% deposit on a $168 order; `offered` is what the server lists for it. */
async function cardDeposit(offered: string[], over: Record<string, any> = {}) {
  const amounts: number[] = []
  const field = { on(event: string, run: () => void) { if (event === 'ready') setTimeout(run) }, mount: vi.fn(), destroy() {} }
  const elements = { create: () => field, submit: async () => ({}), update: (o: any) => amounts.push(o.amount) }
  window.Stripe = (() => ({ elements: (o: any) => { amounts.push(o.amount); return elements }, createPaymentMethod: async () => ({ paymentMethod: { id: 'pm_1' } }) })) as any
  Object.assign(order, {
    company_locations: [net7], company_location_id: '7', company_deposit: { percent: 25, amount: 4200, balance: 12600, terms: 7 }, payment_methods: offered, shipping_packages: [delivery],
    shipping_address: { ...fixed.address, first_name: 'Ann' }, billing_address: { email: 'ann@example.com' }, cart: { ...order.cart, total: 16800 }, ...over,
  })
  const store = createStore({ home_url: '/', cart_url: '/cart/', locale: 'en', strings: words(), form: { ...form, payment_methods: [stripe, { id: 'bacs', title: 'Transfer', description: '', has_fields: false }] } as any })
  await draw(store)
  await act(async () => { await settle() })
  const posted: any[] = []
  const reply = fetch
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method !== 'POST') return reply(url, init)
    posted.push(JSON.parse(String(init.body)))
    return new Response(JSON.stringify({ data: { order: { number: '5' }, payment: { status: 'awaiting_payment' } } }), { headers: { 'Content-Type': 'application/json' } })
  }))
  const choose = async (id: string) => {
    await act(async () => { host.querySelector<HTMLInputElement>(`input[value=${id}]`)!.click(); await settle() })
    await act(async () => { await settle() }) // the chosen panel's fields mount
  }
  return { store, posted, choose, amounts, methods: () => store.methods.value.map((m) => m.id) }
}

it('Net 7 with a deposit: the card the server offers charges the deposit, the order keeps its whole total', async () => {
  const { store, posted, choose, amounts, methods } = await cardDeposit(['merqa_stripe', 'company_terms'])
  expect(methods()).toEqual(['company_terms', 'merqa_stripe'])
  const step = () => host.querySelector('[data-step=payment]')!.textContent!
  const submit = () => host.querySelector('#merqa-co-submit')!.textContent!
  expect(step()).toContain('Nothing is charged online.')
  expect(submit()).toBe('Complete order · $168.00')

  await choose('merqa_stripe')
  expect(amounts.length).toBeGreaterThan(0)
  expect([...new Set(amounts)]).toEqual([4200])
  expect(step()).not.toContain('Nothing is charged online.')
  expect(step()).toContain('Terms for the remaining balance: Net 7 days.')
  expect(submit()).toContain('$42.00')
  expect(submit()).not.toContain('$168.00')
  expect(host.querySelector('.merqa-co-paybar')!.textContent).toContain('Deposit due$42.00')
  expect(host.querySelector('.merqa-co-grand')!.textContent).toContain('$168.00')

  await act(async () => { await store.submit() })
  expect(posted[0]).toMatchObject({ payment_method: 'merqa_stripe', expected_total: 16800, company_location_id: '7', company_revision: '1' })
  expect(posted[0].payment_data).toEqual([
    { key: 'merqa_payment_method', value: 'pm_1' }, { key: 'merqa_stripe_generation', value: 'g1' }, { key: 'merqa_checkout_generation', value: 'g1' },
    { key: 'amount_due', value: '4200' }, { key: 'payment_part', value: 'deposit' },
  ])
  expect(host.textContent).toContain('Your order number is 5.')
})

it('the deposit can still be paid to the store as before', async () => {
  const { store, posted } = await cardDeposit(['company_terms', 'merqa_stripe'])
  await act(async () => { await store.submit() })
  expect(posted[0]).toMatchObject({ payment_method: 'company_terms', expected_total: 16800 })
  expect(posted[0].payment_data).toBeUndefined()
})

it('offers no card the server does not, nor one for an order to review or without a deposit', async () => {
  for (const [offered, over] of [
    [['company_terms'], {}],
    [['company_terms', 'merqa_stripe'], { company_locations: [{ ...net7, review: true }] }],
    [['company_terms', 'merqa_stripe'], { company_deposit: undefined }],
    [['company_terms', 'bacs'], {}],
  ] as [string[], Record<string, any>][]) {
    const { methods } = await cardDeposit(offered, over)
    expect(methods()).toEqual(['company_terms'])
    act(() => render(null, host))
  }
})

it('stops when the deposit or the chosen card changes at the last read: nothing is charged, nor ordered another way', async () => {
  for (const change of [{ company_deposit: { percent: 25, amount: 4300, balance: 12500, terms: 7 } }, { payment_methods: ['company_terms'] }]) {
    const { store, posted, choose } = await cardDeposit(['company_terms', 'merqa_stripe'])
    await choose('merqa_stripe')
    Object.assign(order, change)
    await act(async () => { await store.submit() })
    expect(posted).toEqual([])
    expect(store.busy.value).toBe(false)
    expect(store.banner.value).toBeTruthy()
    act(() => render(null, host))
  }
})

it('shows the addresses as the store read them after an ordinary switch', async () => {
  const store = await start()
  const reply = fetch
  vi.stubGlobal('fetch', vi.fn(async (url: string, options?: RequestInit) => {
    const res = await reply(url, options)
    if (options?.method !== 'PUT') return res
    const { data } = await res.json()
    return new Response(JSON.stringify({ data: { ...data, shipping_address: { ...data.shipping_address, address_1: 'WAREHOUSE 1' }, billing_address: { ...data.billing_address, address_1: 'ACCOUNTS 1' } } }), { headers: { 'Content-Type': 'application/json' } })
  }))
  await store.chooseCompany('9')
  expect(ship(store).address_1).toBe('WAREHOUSE 1')
  expect(bill(store).address_1).toBe('ACCOUNTS 1')
})
