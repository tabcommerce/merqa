// @vitest-environment jsdom
// The subscription checkout: the cart checkout's own page, form and test fields, with the store's quote and submit.
// Every gateway gets the same page, terms, agreement and results: only the payment method's own area differs. With the
// built-in test gateway a visitor needs no account first, and only the chosen result leaves the page.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { createStore, type PageConfig } from '../page/store'
import { defaults } from '../strings'
import { purchaseStrings } from './strings'

const planId = '33e15bae-7acc-401d-b803-acd73d2c9cf0'
const contract = '7a1c0f3e-92b4-4d5a-8c6e-1f2a3b4c5d6e'
const query = new URLSearchParams({ purchase_plan: planId, quantity: '2', product_id: '24' })
const plan = { id: planId, product_id: 24, product_title: 'Coffee', variant_id: 0, unit: 1000, subtotal: 2000, weeks: 4, discount_bps: 0, currency: 'USD' }
const quote = { plan_id: planId, quantity: 2, weeks: 4, discount_bps: 0, quote_digest: 'digest', unit: 1000, shipping: 500, tax: 0, total: 2500, currency: 'USD', terms: 'Skip, pause or cancel before your next scheduled order.', next_due_at: '2027-01-17T09:00:00Z' }
const address = { first_name: 'Ada', address_1: '1 Example Road' }
const email = 'grace@example.com'
const field = (key: string, index: number) => ({ key, label: key, type: key === 'country' ? 'country' : 'text', required: true, hidden: false, index })
const testMethod = { id: 'merqa_test', title: 'Test payment', description: '', has_fields: true, component: 'test', config: { test_mode: true } }
const stripeMethod = { id: 'merqa_stripe', title: 'Card', description: '', has_fields: true, component: 'stripe', config: { publishable_key: '' } }
const config = (method: object, signed_in = false) => ({
  home_url: '/', cart_url: '/cart', locale: 'en', signed_in,
  form: { countries: [{ code: 'US', name: 'United States', states: [] }], shipping_countries: ['US'], payment_methods: [method], address_locale: {},
    fields: { contact: [{ ...field('email', 1), type: 'email', autocomplete: 'email' }], order: [], address: [field('country', 1), field('first_name', 2), field('address_1', 3)] } },
}) as unknown as PageConfig

type Reply = { status: number; body?: unknown }
const contracts = 'account/purchase-contracts'
const placed: Reply = { status: 200, body: { data: { order: { number: '1005' }, payment: { status: 'success' } } } }
const refused = (status: number, code: string): Reply => ({ status, body: { error: { code, message: 'English from the store' } } })
let calls: { method: string; path: string; body: any }[]
let replies: Record<string, (Reply | Promise<Reply>)[]>
let host: HTMLElement

beforeEach(() => {
  calls = []
  replies = {}
  history.replaceState(null, '', '/checkout?' + query)
  Element.prototype.scrollIntoView = () => {}
  window.matchMedia = ((media: string) => ({ media, matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    const path = String(url).split('/api/storefront/v1/')[1]!.split('?')[0]!
    const method = init?.method || 'GET'
    calls.push({ method, path, body: init?.body ? JSON.parse(String(init.body)) : undefined })
    const defaults: Record<string, Reply> = {
      'GET purchase-plans': { status: 200, body: { data: { plans: [plan] } } },
      'POST account/sample-session': { status: 200, body: { data: {} } },
      ['POST ' + contracts + '/quote']: { status: 200, body: { data: quote } },
      ['POST ' + contracts + '/checkout']: placed,
      ['GET ' + contracts]: { status: 200, body: { data: { contracts: [{ id: contract, orders: ['1005'], status: 'active', first_paid: true, block_reason: '' }] } } },
    }
    const queued = replies[method + ' ' + path]
    const reply = queued?.length ? await queued.shift()! : defaults[method + ' ' + path] || { status: 404, body: {} }
    return new Response(JSON.stringify(reply.body ?? {}), { status: reply.status, headers: { 'Content-Type': 'application/json' } })
  }))
  host = document.body.appendChild(document.createElement('div'))
})
afterEach(() => { act(() => render(null, host)); host.remove(); vi.unstubAllGlobals() })

const settle = () => act(async () => { for (let i = 0; i < 8; i++) await new Promise(resolve => setTimeout(resolve)) })
const open = async (page: PageConfig) => {
  const { PurchaseCheckout } = await import('./Checkout')
  act(() => render(h(PurchaseCheckout, { config: page, query, root: host, skeleton: '' }), host))
  // The plan, then the customer's own account.
  await settle()
  await settle()
}
const $ = <E extends HTMLElement = HTMLInputElement>(selector: string) => host.querySelector<E>(selector)!
const type = (selector: string, value: string) => act(() => { const input = $(selector); input.value = value; input.dispatchEvent(new Event('input', { bubbles: true })) })
const submit = async () => { act(() => { $('form').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) }); await settle() }
const priced = async () => { await act(async () => { await new Promise(resolve => setTimeout(resolve, 410)) }); await settle() }
const at = (group: string, key: string) => '#merqa-' + group + '_address-' + key
const fillAddress = async () => { type('[name=email]', email); for (const [key, value] of Object.entries(address)) type(at('shipping', key), value); await priced() }
const toggle = (selector: string) => act(() => $(selector).click())
const sameBilling = '.merqa-co-billing input[type=checkbox]'
const consent = '.merqa-co-ack input'
const card = (number: string) => { type('#merqa-test-number', number); type('#merqa-test-name', 'Grace Sample'); type('#merqa-test-expiry', '12/49'); type('#merqa-test-cvv', '987') }
const agree = () => act(() => { const box = $(consent); if (!box.checked) box.click() })
const sent = (path: string) => calls.filter(call => call.path === path)
const alert = () => $('.merqa-co-banner-slot .merqa-co-banner')?.textContent
const problem = (id: string) => $('#' + id + '-error')?.textContent

test('a visitor fills in a blank address at once, and gets an automatic quote only after completing it', async () => {
  await open(config(testMethod))
  expect($('[name=first_name]').value).toBe('')
  expect($('#merqa-test-number')).toBeTruthy()
  type(at('shipping', 'first_name'), 'Ada')
  await priced()
  expect(calls.map(call => call.path)).toEqual(['purchase-plans'])
  await fillAddress()
  expect(calls.slice(1).map(call => call.method + ' ' + call.path)).toEqual(['POST account/sample-session', 'POST ' + contracts + '/quote'])
  expect(sent('account/sample-session')[0]!.body).toEqual({})
  expect(sent(contracts + '/quote')[0]!.body).toMatchObject({ plan_id: planId, quantity: 2, address: { ...address, country: 'US' } })
})

test('the ordinary test card pays, and only its result is sent', async () => {
  await open(config(testMethod))
  await fillAddress()
  expect($('#merqa-test-note').textContent).toContain('No money will be charged')
  // The test gateway keeps no card, charges nothing and sends no mail: the page never says otherwise.
  expect(host.textContent).not.toMatch(/save my card|charge it|we’ll email you|72 hours/i)
  card('1'); agree()
  await submit()
  const body = sent(contracts + '/checkout')[0]!.body
  expect(body).toMatchObject({ payment_method: 'merqa_test:1', accept_recurring: true, quote_digest: 'digest' })
  expect(JSON.stringify(body)).not.toMatch(/Grace|12\/49|987/)
  expect(JSON.stringify(history.state)).not.toMatch(/Ada|Example Road|merqa_test|Grace|example\.com/)
  expect(history.state.purchaseOutcome).toEqual({ state: 'active', number: '1005', contract })
  expect(host.textContent).toContain(defaults.thank_you)
  expect(host.textContent).not.toMatch(/email you|charge/i)
  expect($<HTMLAnchorElement>('.merqa-co-button-link').getAttribute('href')).toBe('/account/orders?view=subscriptions&subscription=' + contract)
})

test('a simulated refusal stays on the form with its fields, and the next try is a new one', async () => {
  replies['POST ' + contracts + '/checkout'] = [refused(402, 'payment_failed'), refused(422, 'checkout_unavailable')]
  await open(config(testMethod))
  await fillAddress()
  card('2'); agree()
  await submit()
  expect(alert()).toContain('Your payment was declined.')
  expect(history.state?.purchaseSent).toBeFalsy()
  expect($('#merqa-test-name').value).toBe('Grace Sample')
  expect($('#merqa-test-name').disabled).toBe(false)
  type('#merqa-test-number', '3')
  await submit()
  expect(alert()).toContain('The payment was not completed. You can try again.')
  type('#merqa-test-number', '1')
  await submit()
  const tries = sent(contracts + '/checkout').map(call => call.body)
  expect(tries.map(body => body.payment_method)).toEqual(['merqa_test:2', 'merqa_test:3', 'merqa_test:1'])
  expect(new Set(tries.map(body => body.idempotency_key)).size).toBe(3)
  expect(history.state.purchaseOutcome.state).toBe('active')
})

test('the test fields are checked before anything is sent, and come back after the address is edited', async () => {
  await open(config(testMethod))
  await fillAddress()
  agree()
  await submit()
  expect(alert()).toContain('Use test card number 1, 2 or 3.')
  expect(sent(contracts + '/checkout')).toHaveLength(0)
  card('1')
  type(at('shipping', 'address_1'), '2 New Road')
  await submit()
  expect(sent(contracts + '/checkout')).toHaveLength(0)
  await priced()
  expect($('#merqa-test-name').value).toBe('Grace Sample')
  expect($(consent).checked).toBe(false)
  agree()
  await submit()
  expect(sent(contracts + '/checkout')).toHaveLength(1)
  expect(sent(contracts + '/checkout')[0]!.body.address.address_1).toBe('2 New Road')
})

test('a session that cannot start asks for no quote, and an expired one is replaced with a new quote', async () => {
  replies['POST account/sample-session'] = [{ status: 503 }, { status: 404 }]
  replies['POST ' + contracts + '/checkout'] = [{ status: 401 }]
  await open(config(testMethod))
  await fillAddress()
  expect(alert()).toContain('We could not reach the store.')
  await submit()
  expect(alert()).toContain(purchaseStrings.en.purchase_unavailable)
  expect(sent(contracts + '/quote')).toHaveLength(0)
  await submit()
  card('1'); agree()
  await submit()
  expect(sent('account/sample-session')).toHaveLength(4)
  expect(host.textContent).toContain(purchaseStrings.en.purchase_refreshed)
  agree()
  await submit()
  expect(history.state.purchaseOutcome.state).toBe('active')
})

test('a Stripe Test store still asks for an account first and never opens a sample session', async () => {
  await open(config(stripeMethod))
  expect(host.textContent).toContain(purchaseStrings.en.purchase_login)
  expect($('form')).toBeNull()
  act(() => render(null, host))
  await open(config(stripeMethod, true))
  expect(calls.map(call => call.path)).toEqual(expect.arrayContaining([contracts, 'account/addresses']))
  await fillAddress()
  expect(sent('account/sample-session')).toHaveLength(0)
  expect(host.textContent).toContain(purchaseStrings.en.purchase_test)
  expect(host.textContent).toContain(purchaseStrings.en.purchase_notice)
  expect($('#merqa-test-number')).toBeNull()
})

test('a delayed price for the previous address cannot replace the current quote or consent', async () => {
  let finish!: (reply: Reply) => void
  replies['POST ' + contracts + '/quote'] = [new Promise<Reply>(resolve => { finish = resolve })]
  await open(config(testMethod))
  card('1')
  await fillAddress()
  expect(sent(contracts + '/quote')).toHaveLength(1)
  type(at('shipping', 'address_1'), '3 Current Road')
  await priced()
  agree()
  finish({ status: 200, body: { data: { ...quote, quote_digest: 'stale', total: 9900 } } })
  await settle()
  await submit()
  expect(sent(contracts + '/checkout').map(x => x.body.quote_digest)).toEqual(['digest'])
  expect(sent('account/sample-session')).toHaveLength(1)
})

// ----- One page for both checkouts -----

/** What the shopper meets in order: sections, inputs, choices and buttons, without their amounts. */
const outline = () => [...host.querySelectorAll('[data-step], #merqa-co-form input, #merqa-co-form textarea, #merqa-co-form button, .merqa-co-aside summary, .merqa-co-aside dt, .merqa-co-grand__label')]
  .filter(node => !node.closest('.merqa-co-ack'))
  .map(node => [node.tagName, node.getAttribute('data-step'), node.id || node.getAttribute('name') || node.textContent, node.className].join('|'))

test('the subscription is drawn by the cart checkout’s own page: the same sections, fields and layout', async () => {
  const cart = {
    cart: { currency: 'USD', currency_decimals: 2, items: [{ key: 'a', title: 'Coffee', quantity: 2, total: 2000 }], subtotal: 2000, discounts: [], shipping_total: 0, tax_total: 0, total: 2000, note: '' },
    needs_shipping: true, billing_address: {}, shipping_address: {}, shipping_packages: [], payment_methods: ['merqa_test'], problems: [],
  }
  replies['GET checkout'] = [{ status: 200, body: { data: cart } }]
  const page = { ...config(testMethod), newsletter: true }
  const { App } = await import('../page/App')
  act(() => render(h(App, { store: createStore(page), root: host, skeleton: '' }), host))
  await settle()
  const ordinary = outline()
  expect(ordinary.length).toBeGreaterThan(12)
  act(() => render(null, host))
  await open(page)
  expect(outline()).toEqual(ordinary)
  expect($('#merqa-co-coupon')).toBeNull()
})

test('a missing or wrong email stops at its field, and nothing is sent', async () => {
  await open(config(testMethod))
  await fillAddress()
  card('1'); agree()
  for (const [typed, message] of [['', defaults.enter_field!.replace('{field}', 'email')], ['grace@', defaults.bad_email!]] as const) {
    type('[name=email]', typed)
    await submit()
    expect(problem('merqa-billing_address-email')).toBe(message)
    expect(sent(contracts + '/checkout')).toHaveLength(0)
  }
  // The email is not part of the price: correcting it asks for no new quote and keeps the consent.
  type('[name=email]', email)
  await priced()
  expect(sent(contracts + '/quote')).toHaveLength(1)
  expect($(consent).checked).toBe(true)
  await submit()
  expect(sent(contracts + '/checkout')).toHaveLength(1)
})

test('the email and the note go with the order alone, never with the session, the quote or the cart', async () => {
  await open(config(testMethod))
  await fillAddress()
  act(() => $('.merqa-co-extra button').click())
  const note = $<HTMLTextAreaElement>('textarea')
  expect(note.maxLength).toBe(2000)
  act(() => { note.value = '  Leave it at the door. '; note.dispatchEvent(new Event('input', { bubbles: true })) })
  card('1'); agree()
  await submit()
  const body = sent(contracts + '/checkout')[0]!.body
  expect(body).toMatchObject({ contact_email: email, customer_note: 'Leave it at the door.', address: { ...address, country: 'US' } })
  expect(body).not.toHaveProperty('billing_address')
  expect(body.address).not.toHaveProperty('email')
  for (const call of calls.filter(call => call.path !== contracts + '/checkout')) {
    expect(JSON.stringify(call)).not.toContain(email)
    expect(call.path).not.toMatch(/^(cart|checkout)/)
  }
  expect(JSON.stringify(history.state)).not.toMatch(/example\.com|door/)
})

test('another billing address is priced and sent with the order, and changes the agreement', async () => {
  await open(config(testMethod))
  await fillAddress()
  card('1'); agree()
  toggle(sameBilling)
  await priced()
  // Nothing to price until the billing address is complete, and nothing to pay either.
  expect(sent(contracts + '/quote')).toHaveLength(1)
  await submit()
  expect(problem('merqa-billing_address-first_name')).toBe(defaults.enter_field!.replace('{field}', 'first_name'))
  expect(sent(contracts + '/checkout')).toHaveLength(0)
  type(at('billing', 'first_name'), 'Lin')
  type(at('billing', 'address_1'), '9 Invoice Street')
  await priced()
  const billing_address = { country: 'US', first_name: 'Lin', address_1: '9 Invoice Street' }
  expect(sent(contracts + '/quote')[1]!.body).toMatchObject({ address, billing_address })
  expect(sent(contracts + '/quote')[1]!.body.billing_address).toEqual(billing_address)
  expect($(consent).checked).toBe(false)
  agree()
  await submit()
  expect(sent(contracts + '/checkout')[0]!.body).toMatchObject({ address, billing_address, contact_email: email })
  expect(sent(contracts + '/checkout')[0]!.body.billing_address).toEqual(billing_address)
})

test('the delivery option carries the store’s name for it, or the page’s own word', async () => {
  replies['POST ' + contracts + '/quote'] = [{ status: 200, body: { data: { ...quote, shipping_method_name: 'Tracked parcel' } } }]
  await open(config(testMethod))
  expect($('#merqa-co-shipping').textContent).toBe(defaults.no_shipping)
  await fillAddress()
  expect($('#merqa-co-shipping').textContent).toContain('Tracked parcel')
  type(at('shipping', 'address_1'), '2 New Road')
  await priced()
  expect($('#merqa-co-shipping .merqa-co-tile__title').textContent).toBe(defaults.shipping)
})

test.each([
  ['invalid_purchase', [], true],
  ['unprocessable_entity', [{ field: 'body.contact_email', message: 'expected length <= 254' }], true],
  ['unprocessable_entity', [{ field: 'body.customer_note', message: 'expected length <= 2000' }], false],
])('a 422 %s keeps the form open and is never an unknown payment', async (code, details, atEmail) => {
  replies['POST ' + contracts + '/checkout'] = [{ status: 422, body: { error: { code, message: 'English from the store', details } } }]
  await open(config(testMethod))
  await fillAddress()
  card('1'); agree()
  await submit()
  if (atEmail) expect(problem('merqa-billing_address-email')).toBe(defaults.bad_email)
  else expect(alert()).toBe(defaults.fix_fields)
  expect(history.state?.purchaseSent).toBeFalsy()
  expect($(consent).checked).toBe(true)
  await submit()
  expect(history.state.purchaseOutcome.state).toBe('active')
})

test('an email longer than the store takes is refused on the page', async () => {
  await open(config(testMethod))
  await fillAddress()
  card('1'); agree()
  type('[name=email]', 'a'.repeat(250) + '@example.com')
  await submit()
  expect(problem('merqa-billing_address-email')).toBe(defaults.bad_email)
  expect(sent(contracts + '/checkout')).toHaveLength(0)
})

test('the product’s picture is drawn as on a cart line, with the placeholder only without one', async () => {
  replies['GET purchase-plans'] = [{ status: 200, body: { data: { plans: [{ ...plan, image: '/media/coffee.jpg' }] } } }]
  await open(config(testMethod))
  expect($('.merqa-co-item__media img').getAttribute('src')).toBe('/media/coffee.jpg')
  expect($('.merqa-co-item__placeholder')).toBeNull()
  act(() => render(null, host))
  await open(config(testMethod))
  expect($('.merqa-co-item__placeholder')).toBeTruthy()
})

test('a price that moved since the page opened is read again, so the line agrees with the total', async () => {
  replies['GET purchase-plans'] = [{ status: 200, body: { data: { plans: [plan] } } }, { status: 200, body: { data: { plans: [{ ...plan, unit: 1200, subtotal: 2400 }] } } }]
  replies['POST ' + contracts + '/quote'] = [{ status: 200, body: { data: { ...quote, unit: 1200, total: 2900 } } }]
  await open(config(testMethod))
  expect($('.merqa-co-item__price').textContent).toBe('$20.00')
  await fillAddress()
  expect($('.merqa-co-item__price').textContent).toBe('$24.00')
  expect($('.merqa-co-totals dd').textContent).toBe('$24.00')
  expect($('.merqa-co-grand__amount').textContent).toBe('USD$29.00')
  // The plan still says the old price: no line amount is claimed beside the new total.
  replies['POST ' + contracts + '/quote'] = [{ status: 200, body: { data: { ...quote, unit: 1500, total: 3500 } } }]
  type(at('shipping', 'address_1'), '2 New Road')
  await priced()
  expect($('.merqa-co-item__price').textContent).toBe('')
  expect($('.merqa-co-aside').textContent).not.toContain(defaults.subtotal)
  expect($('.merqa-co-grand__amount').textContent).toBe('USD$35.00')
})

test('a quote that failed on the way is asked for again from its own message', async () => {
  replies['POST ' + contracts + '/quote'] = [{ status: 503 }]
  await open(config(testMethod))
  await fillAddress()
  expect(alert()).toContain(defaults.network)
  act(() => $('.merqa-co-banner-slot button').click())
  await settle()
  expect(alert()).toBeUndefined()
  expect($('.merqa-co-grand__amount').textContent).toBe('USD$25.00')
})

test('news is asked for only once the order exists', async () => {
  replies['POST ' + contracts + '/checkout'] = [refused(402, 'payment_failed')]
  await open({ ...config(testMethod), newsletter: true })
  await fillAddress()
  toggle('#merqa-co-news')
  card('2'); agree()
  await submit()
  expect(sent('forms/subscribe')).toHaveLength(0)
  type('#merqa-test-number', '1')
  await submit()
  expect(sent('forms/subscribe')[0]!.body).toMatchObject({ email, consent: true })
})

test('a changed total is shown beside the old one and asks for consent again', async () => {
  replies['POST ' + contracts + '/checkout'] = [refused(409, 'purchase_changed')]
  await open(config(testMethod))
  await fillAddress()
  replies['POST ' + contracts + '/quote'] = [{ status: 200, body: { data: { ...quote, quote_digest: 'second', shipping: 700, total: 2700 } } }]
  card('1'); agree()
  await submit()
  expect($('.merqa-co-purchase__revised').textContent).toContain('Was $25.00')
  expect($(consent).checked).toBe(false)
  await submit()
  expect(sent(contracts + '/checkout')).toHaveLength(1)
  agree()
  await submit()
  expect(sent(contracts + '/checkout')[1]!.body.quote_digest).toBe('second')
})

test('the account’s email is offered on a Stripe Test store, never a sample session’s made-up one', async () => {
  const saved = (): Reply => ({ status: 200, body: { data: { billing: { email: 'account@example.com' }, shipping: { ...address, country: 'US' } } } })
  replies['GET account/addresses'] = [saved(), saved()]
  await open(config(testMethod, true))
  expect($(at('shipping', 'first_name')).value).toBe('Ada')
  expect($('[name=email]').value).toBe('')
  act(() => render(null, host))
  await open(config(stripeMethod, true))
  expect($('[name=email]').value).toBe('account@example.com')
})

test('a Stripe Test card pays from the shared payment section, and only its test token is sent', async () => {
  const destroy = vi.fn()
  const mount = vi.fn()
  vi.stubGlobal('Stripe', () => ({ elements: () => ({ create: () => ({ mount, destroy }) }), createPaymentMethod: async () => ({ paymentMethod: { id: 'pm_1' } }) }))
  await open(config({ ...stripeMethod, config: { publishable_key: 'pk_test_1' } }, true))
  expect($('[data-step=payment]').contains(mount.mock.calls[0]![0])).toBe(true)
  await fillAddress()
  await submit()
  expect(problem('merqa-acknowledgement-purchase')).toBe(defaults.acknowledgement_required)
  agree()
  await submit()
  expect(mount).toHaveBeenCalledOnce()
  expect(sent(contracts + '/checkout')[0]!.body).toMatchObject({ payment_method: 'pm_1', contact_email: email })
  expect(destroy).toHaveBeenCalledOnce()
})

// ----- One page for every gateway -----

const stripeCard = { ...stripeMethod, config: { publishable_key: 'pk_test_1' } }
const stubStripe = () => vi.stubGlobal('Stripe', () => ({ elements: () => ({ create: () => ({ mount() {}, destroy() {} }) }), createPaymentMethod: async () => ({ paymentMethod: { id: 'pm_1' } }) }))
/** The page without the payment method's own area: its note and its fields. */
const shared = () => {
  const page = host.cloneNode(true) as HTMLElement
  page.querySelectorAll('[data-step=payment] .merqa-co-testnote, [data-step=payment] .merqa-co-tiles').forEach(node => node.remove())
  return page
}
const panel = () => $('[data-step=payment] .merqa-co-payment-panel').textContent!

test.each([
  ['active', 'active', true],
  ['paid', 'pending', false],
])('both gateways draw the same page from the first price to the %s result', async (state, status, first_paid) => {
  const visit = async (method: object) => {
    const row = { id: contract, orders: ['1005'], status, first_paid, block_reason: '', product_id: 24, variant_id: 0 }
    replies['GET ' + contracts] = [1, 2, 3].map(() => ({ status: 200, body: { data: { contracts: [row] } } }))
    replies['POST ' + contracts + '/checkout'] = [refused(409, 'purchase_changed')]
    replies['POST ' + contracts + '/quote'] = [quote, { ...quote, quote_digest: 'second', shipping: 700, total: 2700, terms: 'New terms.' }].map(data => ({ status: 200, body: { data } }))
    history.replaceState(null, '')
    stubStripe()
    await open(config(method, true))
    const seen = [shared()]
    await fillAddress()
    seen.push(shared())
    if (method === testMethod) card('1')
    agree()
    await submit()
    seen.push(shared())
    agree()
    await submit()
    expect(history.state.purchaseOutcome.state).toBe(state)
    seen.push(shared())
    act(() => render(null, host))
    return seen
  }
  const test = await visit(testMethod)
  const stripe = await visit(stripeCard)
  expect(test.map(page => page.innerHTML)).toEqual(stripe.map(page => page.innerHTML))
  // Outside the payment method nothing calls itself a test, and nothing speaks for the card.
  for (const page of test) expect(page.textContent).not.toMatch(/\btest|demo|sample|simulat|save my card|72 hours/i)
  expect(test[1]!.textContent).toContain(quote.terms)
  expect(test[2]!.textContent).toContain('Was $25.00')
  expect(test[3]!.querySelector('.merqa-co-purchase__recap')!.textContent).toContain('$27.00')
})

test.each([['test', testMethod], ['Stripe', stripeCard]])('the %s page shows the store’s terms directly above one clear agreement, without other ways out', async (_, method) => {
  stubStripe()
  await open(config(method, true))
  await fillAddress()
  const pay = $('.merqa-co-pay')
  expect(pay.firstElementChild!.textContent).toBe(quote.terms)
  expect(pay.firstElementChild!.nextElementSibling!.contains($(consent))).toBe(true)
  expect($(consent).required).toBe(true)
  expect($('.merqa-co-ack label').textContent).toBe(purchaseStrings.en.purchase_agree + ' Every 4 weeks · Expected total: $25.00 · Term: until you cancel')
  expect(host.textContent).not.toContain(purchaseStrings.en.purchase_terms)
  // Managing subscriptions is offered with the warning about a second one, and after the order.
  expect(host.querySelector('a[href*=subscriptions]')).toBeNull()
  expect(host.textContent).not.toContain(purchaseStrings.en.purchase_manage)
})

test('the customer who already has this subscription can still go and manage it', async () => {
  replies['GET ' + contracts] = [{ status: 200, body: { data: { contracts: [{ id: contract, orders: [], status: 'active', product_id: 24 }] } } }]
  await open(config(testMethod, true))
  expect($('.merqa-co-banner--info').textContent).toContain(purchaseStrings.en.purchase_existing)
  expect($('.merqa-co-banner--info a').getAttribute('href')).toBe('/account/orders?view=subscriptions')
})

test('the Stripe card states its own authorization and reminder for the current quote', async () => {
  stubStripe()
  await open(config(stripeCard, true))
  expect(panel()).toBe(purchaseStrings.en.purchase_test)
  await fillAddress()
  expect(panel()).toContain('Save my card and charge it every 4 weeks until I cancel. I authorize up to $10.00 per item, $5.00 for shipping and $25.00 in total per delivery')
  expect(panel()).toContain(purchaseStrings.en.purchase_notice)
  // A new quote is authorized anew, for its own amounts.
  replies['POST ' + contracts + '/checkout'] = [refused(409, 'purchase_changed')]
  replies['POST ' + contracts + '/quote'] = [{ status: 200, body: { data: { ...quote, quote_digest: 'second', shipping: 700, total: 2700 } } }]
  agree()
  await submit()
  expect($(consent).checked).toBe(false)
  expect(panel()).toContain('$7.00 for shipping and $27.00 in total')
  expect(panel()).not.toContain('$25.00')
  // Without a price there is nothing to authorize.
  type(at('shipping', 'address_1'), '')
  expect(panel()).toBe(purchaseStrings.en.purchase_test)
})
