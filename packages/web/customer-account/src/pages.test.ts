// @vitest-environment jsdom
// The pages as a customer uses them: buying again for somebody, an order's files, signing in, moving between pages.
import { ToastProvider } from '@project-w/storefront-ui'
import { act, createElement, type ReactElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import type { PurchaseFile } from '../../downloads'
import { type Account, type AccountApi, ApiError, type Cart, type CompanyLocation, type Order } from './api'
import { App } from './App'
import { configFrom } from './config'
import { sampleApi } from './sample'
import { Ctx, type AppContext } from './context'
import { translator } from './strings'
import { AuthView } from './views/Auth'
import { BuyAgain } from './views/BuyAgain'
import { OrderView } from './views/Order'

const shared = vi.hoisted(() => ({ api: {} as Record<string, unknown> }))
vi.mock('./api', async (original) => ({ ...(await original<typeof import('./api')>()), createApi: () => shared.api }))

let root: Root, host: HTMLElement, went: string[]
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  window.matchMedia = ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as never
  window.scrollTo = () => {}
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as never
  document.body.innerHTML = '<header class="merqa-ac-header"><div id="merqa-account-nav"></div></header><div id="merqa-account"></div>'
  host = document.getElementById('merqa-account')!
  root = createRoot(host)
  went = []
})
afterEach(async () => { await act(async () => root.unmount()) })

const depot: CompanyLocation = { id: '7', company: 'ABC', name: 'Depot', role: 'ordering', terms: 30, review: false, flexible: false, address: {} }
const site: CompanyLocation = { ...depot, id: '8', name: 'Site' }
const customer = { id: 1, email: 'ann@example.test', first_name: 'Ann', last_name: 'Lee', display_name: 'Ann' }
const line = { id: 1, product_id: 11, variation_id: 0, name: 'Linen shirt', sku: '', quantity: 2, subtotal: 2000, total: 2000, image: '', attributes: [], refunded_quantity: 0, returned_quantity: 0, review: 'none' as const }
const order = (over: Partial<Order> = {}): Order => ({
  id: '', number: '1001', status: 'completed', status_name: 'Completed', created_at: '2026-12-01T10:00:00Z', currency: 'USD', currency_decimals: 2, payment_state: 'paid',
  totals: { subtotal: 2000, discount: 0, shipping: 0, tax: 0, total: 2000, refunded: 0 }, line_items: [line], shipments: [], returns: [], refunds: [], replacement_for: null,
  billing_address: {}, shipping_address: {}, updates: [], service_requests: { can_return: false, can_cancel: false, requests: [] }, pay_url: '', ...over,
})
const purchase = { location_id: '7', company: 'ABC', location: 'Depot', terms: 30, review: false }
const cart = (over: Partial<Cart> = {}): Cart => ({ currency: 'USD', currency_decimals: 2, items: [], ...over })

async function draw(view: ReactElement, api: Partial<AccountApi>, account: Partial<Account> = {}) {
  const value = {
    // A preview never leaves the page, so what would open the cart closes the dialog instead.
    config: { ...configFrom({ locale: 'en' }), preview: true }, t: translator({}, 'en'), api, navigate: (to: string) => went.push(to), setAccount: vi.fn(),
    account: { signed_in: true, customer, ...account }, location: { pathname: '/account', search: '' },
  } as unknown as AppContext
  await act(async () => root.render(createElement(Ctx.Provider, { value }, createElement(ToastProvider, null, view))))
}
const page = () => document.body.textContent!
const button = (name: string) => [...document.querySelectorAll('button')].filter((b) => b.textContent!.includes(name)).pop()!
const press = (el: HTMLElement) => act(async () => { el.click() })
const choices = () => [...document.querySelectorAll<HTMLInputElement>('input[type=radio]')].map((r) => (r.checked ? '*' : '') + r.closest('label')!.textContent)

it('buys again for the location of the order, and says which prices moved', async () => {
  const now = cart({ company_location_id: '7', items: [{ id: 11, quantity: 2, subtotal: 2600 }] })
  const addToCart = vi.fn(async (lines: never[]) => ({ added: lines, cart: now }))
  await draw(createElement(BuyAgain, { id: '5', order: order({ company_purchase: purchase }) }), { cart: async () => cart(), addToCart } as never, { company_locations: [site, depot] })
  await press(button('Buy again'))
  expect(choices()).toEqual(['*ABC · Depot', 'ABC · Site', 'Personal order'])
  expect(page()).toContain('Current prices apply')
  await press(button('Add to cart'))
  expect(addToCart).toHaveBeenCalledWith([line], '7')
  for (const text of ['Added to your cart', 'Price changes', 'Linen shirt', '$10.00', '$13.00', 'View cart']) expect(page()).toContain(text)
  expect((document.activeElement as HTMLElement).className).toContain('merqa-ac-result')
})

it('asks again when the customer lost the location, and never picks a personal order for them', async () => {
  const addToCart = vi.fn()
  await draw(createElement(BuyAgain, { id: '5', order: order({ company_purchase: purchase }) }), { cart: async () => cart(), addToCart } as never, { company_locations: [site] })
  await press(button('Buy again'))
  expect(choices()).toEqual(['ABC · Site', 'Personal order'])
  expect(page()).toContain('You can no longer order for ABC · Depot')
  expect(button('Add to cart').disabled).toBe(true)
  expect(addToCart).not.toHaveBeenCalled()
})

it('names whose items the cart holds before it changes the buyer, and a refusal chooses nobody else', async () => {
  const addToCart = vi.fn(async () => { throw new ApiError(409, 'cart_changed', '') })
  await draw(createElement(BuyAgain, { id: '5', order: order({ company_purchase: purchase }) }), { cart: async () => cart({ items: [{ id: 3, quantity: 1, subtotal: 100 }] }), addToCart } as never, { company_locations: [depot] })
  await press(button('Buy again'))
  expect(page()).toContain('Your cart already has items for Personal order')
  await press(button('Switch and add to cart'))
  expect(page()).toContain('You can’t order for ABC · Depot right now')
  expect(choices()).toEqual(['ABC · Depot', 'Personal order'])
  expect(addToCart).toHaveBeenCalledTimes(1)
})

it('stops when the store drops the buyer halfway', async () => {
  const addToCart = async () => { throw new ApiError(409, 'buyer_changed', '') }
  await draw(createElement(BuyAgain, { id: '5', order: order({ company_purchase: purchase }) }), { cart: async () => cart(), addToCart } as never, { company_locations: [depot] })
  await press(button('Buy again'))
  await press(button('Add to cart'))
  expect(page()).toContain('Your cart is no longer for ABC · Depot')
  expect(button('View cart')).toBeTruthy()
  expect(choices()).toEqual([])
})

const file = (over: Partial<PurchaseFile> = {}): PurchaseFile => ({ id: 'f', title: 'Guide', name: 'guide.pdf', bytes: 2048, number: '1001', revision: 1, used: 0, max_downloads: 0, status: 'ready', proof: 'p', ...over })
const digital = { ...line, digital: true, virtual: true }

it('shows the files of this order alone, asked for by its address, and none without a number', async () => {
  const downloads = vi.fn(async () => [file(), file({ id: 'g', name: 'other.pdf', number: '1000' })])
  const api = { downloads, attachments: async () => [] } as Partial<AccountApi>
  await draw(createElement(OrderView, { id: '5' }), { ...api, order: async () => order({ line_items: [digital] }) })
  expect(downloads).toHaveBeenCalledWith({ order: '5' })
  expect(page()).toContain('guide.pdf')
  expect(page()).not.toContain('other.pdf')
  await act(async () => root.render(null))
  await draw(createElement(OrderView, { id: '5' }), { ...api, order: async () => order({ number: '', line_items: [digital] }) })
  expect(page()).toContain('No files found for this purchase.')
  expect(page()).not.toMatch(/guide\.pdf|other\.pdf/)
})

it('tells a digital order that was never paid from one being confirmed, failed, refunded or cancelled', async () => {
  const downloads = vi.fn()
  for (const [over, text, not] of [
    [{ status: 'pending', payment_state: 'none' }, 'ready to download once this order is paid', 'confirming'],
    [{ status: 'pending', payment_state: 'processing' }, 'We’re confirming your payment', 'once this order is paid'],
    [{ status: 'failed', payment_state: 'failed' }, 'The payment didn’t go through, so your files', 'pay again'],
    [{ status: 'refunded', payment_state: 'refunded' }, 'Its files are no longer available', 'pay again'],
    [{ status: 'cancelled', payment_state: 'none' }, 'Its files aren’t available', 'pay again'],
  ] as [Partial<Order>, string, string][]) {
    await act(async () => root.render(null))
    await draw(createElement(OrderView, { id: '5' }), { downloads, attachments: async () => [], order: async () => order({ line_items: [digital], ...over }) })
    expect(page(), over.status).toContain(text)
    expect(page(), over.status).not.toContain(not)
  }
  expect(downloads).not.toHaveBeenCalled()
})

it('hides attachments when there are none, and tries a failed load again', async () => {
  const attachments = vi.fn(async (): Promise<never[]> => [])
  await draw(createElement(OrderView, { id: '5' }), { attachments, order: async () => order() })
  expect(attachments).toHaveBeenCalledWith('5')
  expect(page()).not.toContain('Attachments')
  await act(async () => root.render(null))
  attachments.mockRejectedValueOnce(new ApiError(503, 'account_unavailable', '')).mockResolvedValueOnce([{ id: 'a', name: 'invoice.pdf', line_title: 'Linen shirt', version: 1, revision: 1, bytes: 10, mime: '' }] as never)
  await draw(createElement(OrderView, { id: '5' }), { attachments, order: async () => order() })
  expect(document.querySelector('[role=alert]')).toBeTruthy()
  await press(button('Try again'))
  expect(page()).toContain('invoice.pdf')
  expect(document.querySelector('[role=alert]')).toBeNull()
})

it('sends a service request to the order’s address, from a field that has the focus', async () => {
  const requests = { can_return: true, can_cancel: false, requests: [] }
  const requestService = vi.fn(async () => order({ service_requests: requests }))
  await draw(createElement(OrderView, { id: '5' }), { requestService, attachments: async () => [], order: async () => order({ service_requests: requests }) })
  await press(button('Request a return'))
  expect(document.activeElement!.tagName).toBe('TEXTAREA')
  await press(button('Cancel'))
  expect(document.activeElement).toBe(button('Request a return'))
  await press(button('Request a return'))
  await press(button('Send request'))
  expect(requestService).toHaveBeenCalledWith('5', expect.objectContaining({ kind: 'return' }))
})

const type = (el: HTMLInputElement, value: string) => act(async () => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, value)
  el.dispatchEvent(new Event('input', { bubbles: true }))
})

it('signs in with one form, and gives the code field back after a wrong code', async () => {
  const signIn = vi.fn(async () => {
    // A browser drops the focus of a field that is turned off; jsdom keeps it.
    ;(document.activeElement as HTMLElement).blur()
    throw new ApiError(422, 'invalid_code', '')
  })
  await draw(createElement(AuthView, {}), { sendCode: async () => ({ resend_after: 60 }), signIn } as never, { signed_in: false, customer: null })
  expect(document.querySelectorAll('form')).toHaveLength(1)
  await type(document.querySelector('input')!, 'ann@example.test')
  await press(button('Continue'))
  await type(document.querySelector('input')!, '123456')
  expect(signIn).toHaveBeenCalledWith('ann@example.test', '123456')
  expect(page()).toContain('That code is incorrect')
  expect(document.activeElement).toBe(document.querySelector('input'))
})

it('gives every page its name and the focus, downloads among them, and a page of the list its own', async () => {
  const rows = (n: number) => ({ page: n, pages: 2, total: 2, orders: [{ id: String(n), number: String(n), created_at: '2026-12-01T10:00:00Z', status: 'completed', status_name: '', total: 100, currency: 'USD', currency_decimals: 2, total_formatted: '', item_count: 1, needs_payment: false, pay_url: '', items: [], shipment_state: 'none' }] })
  shared.api = { state: async () => ({ signed_in: true, customer, has_downloads: true }), orders: async (n: number) => rows(n), downloads: async () => [file()] }
  window.history.replaceState(null, '', '/account/orders')
  await act(async () => root.render(createElement(App, { config: configFrom({ locale: 'en' }) })))
  expect(document.querySelector('[aria-label="Order #1"]')!.textContent).toBe('#1')
  await press(document.querySelector<HTMLElement>('[aria-current=page] ~ button')!)
  expect(document.querySelector('[aria-label="Order #2"]')!.textContent).toBe('#2')
  expect(document.activeElement!.tagName + document.activeElement!.textContent).toBe('H1Orders')
  await press([...document.querySelectorAll<HTMLElement>('a')].find((a) => a.textContent === 'Downloads')!)
  expect(document.querySelector('main h1')!.textContent).toBe('Downloads')
  expect(document.activeElement).toBe(document.querySelector('main h1'))
  expect(page()).toContain('guide.pdf')
})

it('names the section on screen in the phone’s menu button, which opens the way to every other', async () => {
  window.matchMedia = ((query: string) => ({ matches: true, media: query, addEventListener() {}, removeEventListener() {} })) as never
  shared.api = { state: async () => ({ signed_in: true, customer }), orders: async () => ({ orders: [], page: 1, pages: 1, total: 0 }), wishlist: async () => ({ items: [], full: false, currency: 'USD', currency_decimals: 2 }) }
  window.history.replaceState(null, '', '/account/orders')
  await act(async () => root.render(createElement(App, { config: configFrom({ locale: 'en' }) })))
  const menu = () => document.querySelector<HTMLElement>('.merqa-ac-menu-button')!
  expect(menu().textContent).toBe('AOrders')
  expect(menu().getAttribute('aria-label')).toBe('Orders · Account menu')
  await press(menu())
  await press([...document.querySelectorAll<HTMLElement>('[role=menuitem]')].find((i) => i.textContent === 'Wishlist')!)
  expect(menu().textContent).toBe('AWishlist')
})

it('previews personal and company orders together, and opens each of them', async () => {
  const sample = sampleApi(true)
  const { orders: rows, total } = await sample.orders(1)
  expect(rows).toHaveLength(total)
  expect(rows.map((o) => Date.parse(o.created_at))).toEqual(rows.map((o) => Date.parse(o.created_at)).sort((a, b) => b - a))
  const { company_locations } = await sample.state()
  for (const row of rows) {
    const o = await sample.order(row.id)
    expect([o.number, o.totals.total, o.company_purchase]).toEqual([row.number, row.total, row.company_purchase])
    if (row.company_purchase) expect(company_locations!.map((l) => l.id)).toContain(row.company_purchase.location_id)
    if (row.company_deposit) expect(row.company_deposit.amount + row.company_deposit.balance).toBe(row.total)
  }
  vi.useFakeTimers()
  try {
    await draw(createElement(OrderView, { id: '10004' }), sample, { company_locations })
    // Attachments load only after React renders the order response.
    await act(async () => { await vi.runOnlyPendingTimersAsync() })
    await act(async () => { await vi.runOnlyPendingTimersAsync() })
  } finally {
    vi.useRealTimers()
  }
  for (const text of ['PO-2031', 'Portland warehouse', 'Net 30 days', '$1,803.75', 'Pay balance']) expect(page()).toContain(text)
  expect((await sampleApi(false).state()).company_locations).toBeUndefined()
})
