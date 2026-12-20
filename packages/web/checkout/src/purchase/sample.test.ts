// @vitest-environment jsdom
// The sample store's subscription checkout: the same page, address form and test fields as the other checkouts, with the
// store's own quote and submit. A visitor needs no account first, and only the simulated result leaves the page.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { PageConfig } from '../page/store'
import { purchaseStrings, sampleStrings } from './strings'

const planId = '33e15bae-7acc-401d-b803-acd73d2c9cf0'
const contract = '7a1c0f3e-92b4-4d5a-8c6e-1f2a3b4c5d6e'
const query = new URLSearchParams({ purchase_plan: planId, quantity: '2', product_id: '24' })
const plan = { id: planId, product_id: 24, product_title: 'Coffee', variant_id: 0, unit: 1000, subtotal: 2000, weeks: 4, discount_bps: 0, currency: 'USD' }
const quote = { plan_id: planId, quantity: 2, weeks: 4, discount_bps: 0, quote_digest: 'digest', unit: 1000, shipping: 500, tax: 0, total: 2500, currency: 'USD', terms: '', next_due_at: '2027-01-17T09:00:00Z' }
const address = { first_name: 'Ada', address_1: '1 Example Road' }
const field = (key: string, index: number) => ({ key, label: key, type: key === 'country' ? 'country' : 'text', required: true, hidden: false, index })
const testMethod = { id: 'merqa_test', title: 'Test payment', description: '', has_fields: true, component: 'test', config: { test_mode: true } }
const stripeMethod = { id: 'merqa_stripe', title: 'Card', description: '', has_fields: true, component: 'stripe', config: { publishable_key: '' } }
const config = (method: object, signed_in = false) => ({
  home_url: '/', cart_url: '/cart', locale: 'en', signed_in,
  form: { countries: [{ code: 'US', name: 'United States', states: [] }], shipping_countries: ['US'], payment_methods: [method], address_locale: {},
    fields: { contact: [], order: [], address: [field('country', 1), field('first_name', 2), field('address_1', 3)] } },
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
  await settle()
}
const $ = <E extends HTMLElement = HTMLInputElement>(selector: string) => host.querySelector<E>(selector)!
const type = (selector: string, value: string) => act(() => { const input = $(selector); input.value = value; input.dispatchEvent(new Event('input', { bubbles: true })) })
const submit = async () => { act(() => { $('form').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) }); await settle() }
const priced = async () => { await act(async () => { await new Promise(resolve => setTimeout(resolve, 410)) }); await settle() }
const fillAddress = async () => { for (const [key, value] of Object.entries(address)) type('[name=' + key + ']', value); await priced() }
const card = (number: string) => { type('#merqa-test-number', number); type('#merqa-test-name', 'Grace Sample'); type('#merqa-test-expiry', '12/49'); type('#merqa-test-cvv', '987') }
const agree = () => act(() => { const box = $('input[type=checkbox]'); if (!box.checked) box.click() })
const sent = (path: string) => calls.filter(call => call.path === path)
const alert = () => $('[role=alert].merqa-co-banner')?.textContent

test('a visitor fills in a blank address at once, and gets an automatic quote only after completing it', async () => {
  await open(config(testMethod))
  expect($('[name=first_name]').value).toBe('')
  expect($('#merqa-test-number')).toBeTruthy()
  type('[name=first_name]', 'Ada')
  await priced()
  expect(calls.map(call => call.path)).toEqual(['purchase-plans'])
  expect($('.merqa-co-testnote').textContent).toContain(sampleStrings.en.sample_address)
  await fillAddress()
  expect(calls.slice(1).map(call => call.method + ' ' + call.path)).toEqual(['POST account/sample-session', 'POST ' + contracts + '/quote'])
  expect(sent('account/sample-session')[0]!.body).toEqual({})
  expect(sent(contracts + '/quote')[0]!.body).toMatchObject({ plan_id: planId, quantity: 2, address: { ...address, country: 'US' } })
})

test('the ordinary test card pays, and only its result is sent', async () => {
  await open(config(testMethod))
  await fillAddress()
  expect($('#merqa-test-note').textContent).toContain('No money will be charged')
  expect(host.textContent).toContain(sampleStrings.en.sample_consent)
  // Nothing on the test page promises a real or automatic charge.
  for (const key of ['purchase_test', 'purchase_notice', 'purchase_next'] as const) expect(host.textContent).not.toContain(purchaseStrings.en[key])
  expect(host.textContent).not.toMatch(/charge it every|Expected total/)
  card('1'); agree()
  await submit()
  const body = sent(contracts + '/checkout')[0]!.body
  expect(body).toMatchObject({ payment_method: 'merqa_test:1', accept_recurring: true, quote_digest: 'digest' })
  expect(JSON.stringify(body)).not.toMatch(/Grace|12\/49|987/)
  expect(JSON.stringify(history.state)).not.toMatch(/Ada|Example Road|merqa_test|Grace/)
  expect(history.state.purchaseOutcome).toEqual({ state: 'active', number: '1005', contract })
  expect(host.textContent).toContain(sampleStrings.en.sample_done)
  expect(host.textContent).not.toContain(purchaseStrings.en.purchase_active)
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
  type('[name=address_1]', '2 New Road')
  await submit()
  expect(sent(contracts + '/checkout')).toHaveLength(0)
  await priced()
  expect($('#merqa-test-name').value).toBe('Grace Sample')
  expect($('input[type=checkbox]').checked).toBe(false)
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

test('the sample words exist in English and German and carry no placeholder', () => {
  expect(Object.keys(sampleStrings.de)).toEqual(Object.keys(sampleStrings.en))
  for (const words of Object.values(sampleStrings)) for (const text of Object.values(words)) expect(text).not.toMatch(/[{}]/)
})

test('a delayed price for the previous address cannot replace the current quote or consent', async () => {
  let finish!: (reply: Reply) => void
  replies['POST ' + contracts + '/quote'] = [new Promise<Reply>(resolve => { finish = resolve })]
  await open(config(testMethod))
  card('1')
  await fillAddress()
  expect(sent(contracts + '/quote')).toHaveLength(1)
  type('[name=address_1]', '3 Current Road')
  await priced()
  agree()
  finish({ status: 200, body: { data: { ...quote, quote_digest: 'stale', total: 9900 } } })
  await settle()
  await submit()
  expect(sent(contracts + '/checkout').map(x => x.body.quote_digest)).toEqual(['digest'])
  expect(sent('account/sample-session')).toHaveLength(1)
})
