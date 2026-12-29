// @vitest-environment jsdom
// The pay page of an order that already exists: the shared provider and flow, its own amount, agreement and words.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { pendingKey } from '../api'
import { words } from '../test-words'
import { createStore, type PayConfig, type Store } from './store'

const stripe = { id: 'merqa_stripe', title: 'Card', description: '', has_fields: true, component: 'stripe', config: { publishable_key: 'pk', stripe_generation: 'g1', checkout_generation: 'g1' } }
const paypal = { id: 'merqa_paypal', title: 'PayPal', description: '', has_fields: false, component: 'paypal', config: { checkout_generation: 'g2' } }
const cod = { id: 'cod', title: 'Cash on delivery', description: 'Pay the courier.', has_fields: false }
const order = {
  number: '1042', currency: 'USD', currency_decimals: 2, email: 'ann@example.com', billing_address: { first_name: 'Ann', country_code: 'US' },
  totals: { subtotal: 10000, discount: 0, shipping: 0, tax: 0, total: 10000, refunded: 0 },
  line_items: [{ name: 'Mug', quantity: 2, subtotal: 10000, total: 10000, image: '', attributes: [{ value: 'Blue' }],
    customization: [{ key: 'text', label: 'Engraving', value: '<b>Ann</b>' }, { key: 'art', label: 'Artwork', value: 'logo.pdf' }] }],
}
const box = { id: 'digital_delivery', required: true, text: 'Start the download now.', links: [], proof: 'p1' }

const memoryStorage = () => {
  const items = new Map<string, string>()
  return { getItem: (k: string) => items.get(k) ?? null, setItem: (k: string, v: string) => void items.set(k, v), removeItem: (k: string) => void items.delete(k) }
}

let host: HTMLElement
let sent: { path: string; body: any }[]
let answers: { status: number; body: any }[]
let elements: any
let options: any
let client: any
beforeEach(() => {
  sent = []
  answers = []
  Element.prototype.scrollIntoView = () => {}
  for (const name of ['sessionStorage', 'localStorage']) vi.stubGlobal(name, memoryStorage())
  window.matchMedia = ((media: string) => ({ media, matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  const payment = { on(event: string, run: () => void) { if (event === 'ready') setTimeout(run) }, mount: vi.fn(), destroy() {} }
  elements = { create: () => payment, submit: async () => ({}), update: vi.fn() }
  client = { elements: (o: any) => { options = o; return elements }, createPaymentMethod: async () => ({ paymentMethod: { id: 'pm_1' } }), handleNextAction: vi.fn(async () => ({})) }
  window.Stripe = () => client
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    sent.push({ path: String(url).replace('/api/storefront/v1/', ''), body: init?.body ? JSON.parse(String(init.body)) : undefined })
    const { status, body } = answers.shift() ?? { status: 200, body: { data: { state: 'pay' } } }
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
  }))
  host = document.body.appendChild(document.createElement('div'))
})
afterEach(() => { act(() => render(null, host)); host.remove(); delete window.Stripe; vi.unstubAllGlobals() })

const settle = () => new Promise<void>((r) => setTimeout(r, 20))
async function page(pay: Partial<PayConfig>): Promise<Store> {
  const store = createStore({ home_url: '/', cart_url: '/cart/', locale: 'en', strings: words(), form: { countries: [], shipping_countries: [], address_locale: {}, payment_methods: [], fields: { contact: [], address: [], order: [] } } as any,
    pay: { key: 'k', state: 'pay', order, payment_methods: [stripe], ...pay } })
  const { App } = await import('./App')
  await act(async () => { render(h(App, { store, root: host, skeleton: '' }), host) })
  await act(settle)
  return store
}
const press = () => act(async () => { host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })); await settle() })
const button = () => host.querySelector('button[type=submit]')?.textContent
const alert = () => host.querySelector('.merqa-co-banner-slot')!
const refuse = (status: number, code: string, message = '') => ({ status, body: { error: { code, message } } })

it('mounts the shared card fields for the amount due and sends it back with the agreement', async () => {
  await page({ amount_due: 2500, acknowledgements: [box] })
  expect(options).toMatchObject({ amount: 2500, currency: 'usd' })
  expect(button()).toBe('Pay now · $25.00')
  const totals = host.querySelector('.merqa-co-aside')!.textContent!
  for (const text of ['Remaining balance', '$25.00', '$100.00']) expect(totals).toContain(text)

  // An unchecked box stops here: nothing is asked of Stripe or the store.
  elements.submit = vi.fn(elements.submit)
  await press()
  expect(sent).toEqual([])
  expect(elements.submit).not.toHaveBeenCalled()
  const input = host.querySelector<HTMLInputElement>('.merqa-co-ack input')!
  expect(input.getAttribute('aria-invalid')).toBe('true')
  expect(host.querySelector('.merqa-co-ack')!.textContent).toContain('Check this box to continue.')

  await act(async () => { input.click() })
  expect(input.getAttribute('aria-invalid')).toBeNull()
  answers = [refuse(402, 'payment_failed')]
  await press()
  expect(sent[0]!.path).toBe('orders/pay')
  expect(sent[0]!.body).toMatchObject({ key: 'k', payment_method: 'merqa_stripe' })
  expect(sent[0]!.body.payment_data).toEqual([
    { key: 'merqa_payment_method', value: 'pm_1' }, { key: 'merqa_stripe_generation', value: 'g1' }, { key: 'merqa_checkout_generation', value: 'g1' },
    { key: 'digital_delivery', value: 'p1' }, { key: 'amount_due', value: '2500' },
  ])
})

it('without an amount due or agreement, pays the order’s total and sends neither', async () => {
  await page({ payment_methods: [paypal] })
  expect(button()).toBe('Continue to PayPal')
  expect(host.querySelector('.merqa-co-aside')!.textContent).not.toContain('Remaining balance')
  answers = [refuse(402, 'payment_failed')]
  await press()
  expect(sent[0]!.body.payment_data).toEqual([{ key: 'merqa_checkout_generation', value: 'g2' }])
})

it('never calls cash on delivery a payment made now', async () => {
  await page({ payment_methods: [cod, stripe] })
  expect(button()).toBe('Complete order · $100.00')
  let release = () => {}
  vi.stubGlobal('fetch', vi.fn(() => new Promise((resolve) => { release = () => resolve(new Response(JSON.stringify({ error: { code: 'payment_method_unavailable', message: 'Choose another.' } }), { status: 409, headers: { 'Content-Type': 'application/json' } })) })))
  await press()
  expect(button()).toBe('Placing your order…')
  await act(async () => { release(); await settle() })
  await act(async () => { host.querySelectorAll<HTMLInputElement>('input[name=payment_method]')[1]!.click(); await settle() })
  expect(button()).toBe('Pay now · $100.00')
})

it('says so when the order has no method to pay with, and offers no button that cannot work', async () => {
  for (const payment_methods of [undefined, [], [{ ...stripe, component: 'other' }]]) {
    await page({ payment_methods, acknowledgements: [box] })
    expect(host.querySelector('[data-payment-empty]')!.textContent).toBe('Payment options could not load. Reload the page or try again later.')
    expect(host.querySelector('button[type=submit], .merqa-co-ack')).toBeNull()
    expect(host.querySelector('.merqa-co-state-actions button')!.textContent).toBe('Reload checkout')
    expect(host.querySelector('.merqa-co-state-actions a')!.getAttribute('href')).toBe('/account/orders/1042')
    act(() => render(null, host))
  }
})

it('a changed amount or agreement asks for a reload, never for the cart', async () => {
  const store = await page({ amount_due: 2500, acknowledgements: [box] })
  for (const [answer, text] of [[refuse(409, 'total_changed', 'Your order total changed.'), 'Your order total changed.'], [refuse(422, 'acknowledgement_required'), 'The terms were updated.']] as const) {
    await act(async () => { if (!host.querySelector<HTMLInputElement>('.merqa-co-ack input')!.checked) host.querySelector<HTMLInputElement>('.merqa-co-ack input')!.click() })
    answers = [answer]
    await press()
    expect(alert().textContent).toContain(text)
    expect(alert().querySelector('button')!.textContent).toBe('Reload checkout')
    expect(alert().querySelector('a')).toBeNull()
    expect(store.busy.value).toBe(false)
  }
  expect(host.querySelector<HTMLInputElement>('.merqa-co-ack input')!.checked).toBe(false)
})

it('finishes a bank challenge through the shared provider and the order’s own resume', async () => {
  await page({})
  answers = [
    { status: 200, body: { data: { order: {}, payment: { status: 'pending', next_action: { type: 'confirm', provider: 'stripe', data: { client_secret: 'cs' } } } } } },
    refuse(402, 'payment_failed', 'Your payment was declined.'),
  ]
  await press()
  expect(client.handleNextAction).toHaveBeenCalledWith({ clientSecret: 'cs' })
  expect(sent.map((s) => s.path)).toEqual(['orders/pay', 'checkout/payment/resume'])
  expect(sent[1]!.body).toEqual({ key: 'k' })
  expect(alert().textContent).toContain('Your payment was declined.')
})

it('opened without the order’s cart, reads a finished challenge by the order’s key instead of offering to pay again', async () => {
  await page({})
  answers = [
    { status: 200, body: { data: { order: {}, payment: { status: 'pending', next_action: { type: 'confirm', provider: 'stripe', data: { client_secret: 'cs' } } } } } },
    refuse(404, 'no_payment', 'There is no payment waiting for this cart.'),
    { status: 200, body: { data: { order: { number: '1042' }, payment: { status: 'success' } } } },
  ]
  await press()
  expect(sent.map((s) => s.path)).toEqual(['orders/pay', 'checkout/payment/resume', 'orders/pay/complete'])
  expect(host.textContent).toContain('Your order number is 1042.')
})

it('back from the bank, asks about this order only and lets the shopper pay again when it was not paid', async () => {
  // Another order's trip in this browser says nothing about this one.
  localStorage.setItem(pendingKey(undefined, undefined, '7'), 'away:' + Date.now())
  await page({})
  expect(sent).toEqual([])
  act(() => render(null, host))

  localStorage.setItem(pendingKey(undefined, undefined, '1042'), 'away:' + Date.now())
  answers = [{ status: 200, body: { data: { state: 'pay' } } }, refuse(402, 'payment_failed')]
  const store = await page({ payment_methods: [stripe, paypal] })
  expect(sent.map((s) => s.path)).toEqual(['orders/pay/status', 'checkout/payment/resume'])
  expect(alert().textContent).toContain('The payment was not completed. You can try again.')
  expect(host.querySelector<HTMLElement>('.merqa-co-form-host')!.hidden).toBe(false)
  expect(store.busy.value).toBe(false)
})

it('a PayPal approval left unfinished keeps PayPal chosen', async () => {
  await page({ payment_methods: [stripe, paypal] })
  answers = [{ status: 200, body: { data: { order: {}, payment: { status: 'pending', next_action: { type: 'confirm', provider: 'paypal', data: {} } } } } }]
  await press()
  expect(host.querySelector<HTMLInputElement>('input[name=payment_method]:checked')!.value).toBe('merqa_paypal')
})

it('shows a refused payment method at the methods', async () => {
  await page({})
  answers = [{ status: 422, body: { error: { code: 'invalid_fields', message: '', details: [{ field: 'payment_method', message: 'Choose another method.' }] } } }]
  await press()
  expect(host.querySelector('#merqa-payment_method-error')!.textContent).toBe('Choose another method.')
})

const split = { percent: 25, amount: 2500, balance: 7500, terms: 7 }
it.each([
  ['deposit', 2500, false, 'Deposit due', ['$100.00', 'Remaining balance', '$75.00', 'Net 7 days']],
  ['balance', 7500, true, 'Remaining balance', ['$100.00', 'Deposit (25%)', '−$25.00']],
] as const)('a company order’s %s names itself, charges only its own amount and travels with the payment', async (part, amount, received, label, rows) => {
  await page({ order: { ...order, company_deposit: { ...split, received } }, amount_due: amount, payment_part: part })
  expect(options).toMatchObject({ amount })
  const summary = host.querySelector('.merqa-co-aside')!
  expect(summary.querySelector('.merqa-co-grand')!.textContent).toBe(`${label}USD$${amount / 100}.00`)
  for (const text of rows) expect(summary.textContent).toContain(text)
  expect(host.textContent).not.toContain('Nothing is charged online')
  expect(button()).toContain(`$${amount / 100}.00`)
  answers = [refuse(402, 'payment_failed')]
  await press()
  expect(sent[0]!.body.payment_data.slice(-2)).toEqual([{ key: 'amount_due', value: String(amount) }, { key: 'payment_part', value: part }])
})

it('an instalment is never named the total, and only a known part is sent', async () => {
  await page({ order: { ...order, company_deposit: { ...split, percent: 50, amount: 5000, balance: 5000, received: true } }, amount_due: 5000, payment_part: 'balance' })
  expect(host.querySelector('.merqa-co-grand')!.textContent).toBe('Remaining balanceUSD$50.00')
  act(() => render(null, host))
  await page({ amount_due: 10000, payment_part: 'full' as any })
  expect(host.querySelector('.merqa-co-grand')!.textContent).toBe('TotalUSD$100.00')
  answers = [refuse(402, 'payment_failed')]
  await press()
  expect(sent[0]!.body.payment_data.map((d: any) => d.key)).not.toContain('payment_part')
})

it('back from the bank with the deposit received, offers the balance instead of checking the deposit again', async () => {
  localStorage.setItem(pendingKey(undefined, undefined, '1042', 'deposit'), 'away:' + Date.now())
  const store = await page({ order: { ...order, company_deposit: { ...split, received: true } }, amount_due: 7500, payment_part: 'balance' })
  expect(sent).toEqual([])
  expect(store.checking.value).toBe(false)
})

it('a deposit already paid in another tab ends on the order, not on endless checking', async () => {
  await page({ order: { ...order, company_deposit: split }, amount_due: 2500, payment_part: 'deposit' })
  answers = [refuse(409, 'order_not_payable'), { status: 200, body: { data: { state: 'pay', payment_part: 'balance', order: { number: '1042' } } } }]
  await press()
  expect(sent.map((s) => s.path)).toEqual(['orders/pay', 'orders/pay/status'])
  expect(host.textContent).toContain('Your order number is 1042.')
})

it('shows each line’s options and customization as plain text', async () => {
  await page({})
  const item = host.querySelector('.merqa-co-item')!
  for (const text of ['Blue', 'Engraving: <b>Ann</b>', 'Artwork: logo.pdf']) expect(item.textContent).toContain(text)
  expect(item.querySelector('b')).toBeNull()
})
