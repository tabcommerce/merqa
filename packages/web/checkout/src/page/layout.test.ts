// @vitest-environment jsdom
// What every layout of the checkout pages shares: a summary that folds on a phone and says its total, states drawn in
// the page's own type, and fields that say what is wrong with them.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { sampleOrder } from '../receipt/model'
import { words } from '../test-words'

const cod = { id: 'cod', title: 'Cash on delivery', description: '', has_fields: false }
const form = { countries: [], shipping_countries: [], address_locale: {}, payment_methods: [cod], fields: { contact: [], address: [], order: [] } }
const order = {
  number: '1042', currency: 'USD', currency_decimals: 2, email: 'ann@example.com', billing_address: {},
  totals: { subtotal: 10000, discount: 0, shipping: 0, tax: 0, total: 10000, refunded: 0 },
  line_items: [{ name: 'Mug', quantity: 2, subtotal: 10000, total: 10000, image: '', attributes: [] }],
}
let host: HTMLElement
let data: unknown
let wide = false
beforeEach(() => {
  vi.resetModules()
  wide = false
  Element.prototype.scrollIntoView = () => {}
  window.matchMedia = ((media: string) => ({ media, matches: wide === media.includes('min-width'), addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  vi.stubGlobal('fetch', vi.fn(async (url: string) => new Response(JSON.stringify({ data: /attachments|downloads/.test(String(url)) ? [] : data }), { headers: { 'Content-Type': 'application/json' } })))
  host = document.body.appendChild(document.createElement('div'))
})
afterEach(() => { act(() => render(null, host)); host.remove(); vi.unstubAllGlobals() })

async function draw(config: Record<string, unknown> = {}) {
  const [{ App }, { createStore }] = [await import('./App'), await import('./store')]
  const store = createStore({ home_url: '/', cart_url: '/cart/', locale: 'en', strings: words(), form, ...config } as any)
  await act(async () => { render(h(App, { store, root: host, skeleton: '' }), host) })
  await act(() => new Promise<void>((r) => setTimeout(r, 20)))
  return store
}
const pay = (extra: Record<string, unknown> = {}) => draw({ pay: { key: 'k', state: 'pay', order, payment_methods: [cod], ...extra } })
const cart = () => {
  data = {
    cart: { items: [{ key: 'a', title: 'Mug', quantity: 2, total: 1000 }], discounts: [], subtotal: 1000, shipping_total: 0, tax_total: 0, currency: 'USD', total: 1000, currency_decimals: 2 },
    needs_shipping: false, needs_payment: true, billing_address: {}, shipping_address: {}, shipping_packages: [], payment_methods: ['cod'], problems: [],
    company_locations: [{ id: '8', company: 'ABC', name: 'Site', terms: 30, review: false, flexible: true, revision: '1', address: {} }], company_location_id: '8',
  }
  return draw()
}
const details = () => host.querySelector<HTMLDetailsElement>('details.merqa-co-summary')!
const bar = () => host.querySelector('.merqa-co-summary__bar')!

it('folds the pay page’s summary on a phone, so paying comes first', async () => {
  await pay()
  expect(details().open).toBe(false)
  expect(bar().querySelector('.merqa-co-summary__chevron')).toBeTruthy()
  expect(bar().textContent).toContain('2 items')
})

it('keeps the pay page’s summary open beside the form on a wide screen', async () => {
  wide = true
  await pay()
  expect(details().open).toBe(true)
  expect(host.querySelector('.merqa-co-summary__lead')!.textContent).toContain('$100.00')
})

it('names the folded summary with the amount it shows', async () => {
  await cart()
  expect(bar().getAttribute('aria-label')).toMatch(/Show order summary.*2 items.*\$10\.00/)
  act(() => render(null, host))
  await pay()
  expect(bar().getAttribute('aria-label')).toMatch(/Show order summary.*2 items.*\$100\.00/)
  act(() => render(null, host))
  data = { state: 'order', order: sampleOrder('USD', 2, { first: 'Mug', second: 'Plate', rate: 'Standard', payment: 'Card' }) }
  const [{ App }, { createStore }] = [await import('../receipt/App'), await import('../receipt/store')]
  await act(async () => { render(h(App, { store: createStore({ home_url: '/', locale: 'en', strings: words() }, 'k'), root: host, skeleton: '' }), host) })
  await act(() => new Promise<void>((r) => setTimeout(r, 20)))
  expect(bar().getAttribute('aria-label')).toMatch(/Show order summary.*3 items.*\$89\.00/)
})

it('says a quantity as words, not a bare number', async () => {
  await cart()
  const quantity = host.querySelector('.merqa-co-item__qty')!
  expect(quantity.getAttribute('aria-label')).toBe('Quantity 2')
  expect(quantity.getAttribute('role')).toBe('img') // A plain span takes no name.
})

it('draws the company choice as the page’s other selects, its notes as notes', async () => {
  await cart()
  const field = host.querySelector('#company-location')!.closest('.merqa-co-field')!
  expect(field.querySelector('.merqa-co-select__icon')).toBeTruthy()
  const terms = [...host.querySelectorAll('[data-step=company] p')]
  expect(terms.length).toBeGreaterThan(0)
  for (const p of terms) expect(p.className).toContain('merqa-co-hint')
})

it('sets the payment check’s title in the store’s type', async () => {
  const store = await pay()
  await act(async () => { store.checking.value = true })
  expect(host.querySelector('.merqa-co-checking h1')!.className).toContain('merqa-co-title')
})

it('ties a refused order email to its message', async () => {
  await pay({ state: 'verify_email', failed: true })
  const input = host.querySelector('#merqa-pay-email')!
  expect(input.getAttribute('aria-invalid')).toBe('true')
  expect(document.getElementById(input.getAttribute('aria-describedby')!)!.textContent).toContain('doesn’t match')
})

it('names the page for a screen reader, as its tab does', async () => {
  document.title = 'Checkout · Shop'
  await cart()
  expect(host.querySelector('h1')!.textContent).toBe('Checkout · Shop')
})
