// @ts-nocheck — fixtures are partial API shapes, as the API's own answers are.
import assert from 'node:assert/strict'
import { expect, test } from 'vitest'

import * as M from './model'
import type { CheckoutForm } from './types'
import { translator, defaults, germanDefaults } from './strings'

const field = (key, extra = {}) => ({ key, label: key, type: 'text', required: false, hidden: false, index: 0, ...extra })
const form = {
  fields: {
    contact: [field('email', { type: 'email', required: true }), field('x/news', { type: 'checkbox' })],
    address: [
      field('country', { type: 'country', required: true, index: 1 }),
      field('first_name', { required: true, index: 10, label: 'First name' }),
      field('company', { hidden: true, index: 30 }),
      field('state', { type: 'state', required: true, index: 80, label: 'State', optional_label: 'State (optional)' }),
      field('postcode', { required: true, index: 90, label: 'ZIP' }),
      field('x/vat', { label: 'VAT' }),
    ],
    order: [field('x/gift', { type: 'select', required: true, options: [{ value: 'none', label: 'No wrap' }] }), field('x/date'), field('x/message')],
  },
  countries: [
    { code: 'US', name: 'United States', states: [{ code: 'CA', name: 'California' }] },
    { code: 'GB', name: 'United Kingdom', states: [] },
  ],
  shipping_countries: ['US'],
  address_locale: { GB: { state: { label: 'County', required: false }, postcode: { label: 'Postcode', index: 5 } }, US: { postcode: { label: 'ZIP Code' } } },
  payment_methods: [
    { id: 'cod', title: 'Cash', description: '', has_fields: false },
    { id: 'bacs', title: 'Bank', description: '', has_fields: false },
    { id: 'stripe', title: 'Card', description: '', has_fields: true },
    { id: 'merqa_stripe', title: 'Credit or debit card', description: '', has_fields: true, component: 'stripe', config: { publishable_key: 'pk_test_x' } },
    { id: 'merqa_other', title: 'Other', description: '', has_fields: true, component: 'unknown' },
  ],
}


test('page model follows the checkout contract', () => {
  // Address fields per country: locale overrides, hidden fields dropped, Woo's order.
  const us = M.addressFields(form, 'US')
  assert.deepEqual(us.map((f) => f.key), ['country', 'first_name', 'state', 'postcode', 'x/vat'])
  assert.equal(us.find((f) => f.key === 'postcode').label, 'ZIP Code')
  assert.equal(us.find((f) => f.key === 'state').required, true)
  const gb = M.addressFields(form, 'GB')
  assert.deepEqual(gb.map((f) => f.key), ['country', 'postcode', 'first_name', 'state', 'x/vat'])
  // A country that renames a field also drops Woo's default optional label, so "(optional)" follows the new name.
  assert.deepEqual(gb.find((f) => f.key === 'state'), { ...field('state', { type: 'state', index: 80 }), label: 'County', required: false, optional_label: '' })
  assert.equal(us.find((f) => f.key === 'state').optional_label, 'State (optional)')
  assert.deepEqual(M.states(form, 'US'), [{ code: 'CA', name: 'California' }])
  assert.deepEqual(M.states(form, 'GB'), [])
  assert.deepEqual(M.countries(form, 'shipping').map((c) => c.code), ['US'])
  assert.deepEqual(M.countries(form, 'billing').map((c) => c.code), ['US', 'GB'])

  // Shipping counts as chosen only when every package has a selected rate.
  assert.equal(M.shippingChosen({ needs_shipping: false, shipping_packages: [] }), true)
  assert.equal(M.shippingChosen({ needs_shipping: true, shipping_packages: [] }), false)
  assert.equal(M.shippingChosen({ needs_shipping: true, shipping_packages: [{ rates: [{ selected: true }] }, { rates: [{ selected: false }] }] }), false)
  assert.equal(M.shippingChosen({ needs_shipping: true, shipping_packages: [{ rates: [{ selected: false }, { selected: true }] }] }), true)

  // Billing errors land on the delivery inputs while billing is the same as delivery.
  assert.equal(M.errorTarget(M.fieldTarget('billing_address.phone'), true), M.inputId('shipping_address', 'phone'))
  assert.equal(M.errorTarget(M.fieldTarget('billing_address.phone'), false), M.inputId('billing_address', 'phone'))
  assert.equal(M.errorTarget(M.fieldTarget('billing_address.email'), true), M.inputId('billing_address', 'email'))

  // A country change keeps the state only when the new country lists it.
  assert.equal(M.carryState(form, 'US', 'CA'), 'CA')
  assert.equal(M.carryState(form, 'US', 'NY'), '')
  assert.equal(M.carryState(form, 'GB', 'CA'), '')

  // Methods this cart can use that need no fields, or whose component the page hosts.
  const hosts = (type) => type === 'stripe'
  assert.deepEqual(M.paymentMethods(form, { payment_methods: ['bacs', 'stripe', 'merqa_stripe', 'merqa_other'] }, hosts).map((m) => m.id), ['bacs', 'merqa_stripe'])
  assert.deepEqual(M.paymentMethods(form, { payment_methods: ['bacs', 'merqa_stripe'] }, () => false).map((m) => m.id), ['bacs'])
  // A component's collected values become Woo payment_data.
  assert.deepEqual(M.paymentData({ merqa_payment_method: 'pm_1' }), [{ key: 'merqa_payment_method', value: 'pm_1' }])
  assert.deepEqual(M.paymentData(null), [])
  // A provider with modes gets back the mode its component loaded with, so Bridge can refuse a stale page.
  assert.deepEqual(M.paymentData({ merqa_payment_method: 'pm_1' }, 'test'), [{ key: 'merqa_payment_method', value: 'pm_1' }, { key: 'merqa_payment_mode', value: 'test' }])
  assert.deepEqual(M.paymentData({}, 'live'), [{ key: 'merqa_payment_mode', value: 'live' }])

  // Error paths from the API land on the inputs the page renders.
  assert.equal(M.inputId('billing_address', 'email'), M.fieldTarget('billing_address.email'))
  assert.equal(M.inputId('additional_fields', 'x/gift'), M.fieldTarget('additional_fields.x/gift'))
  assert.equal(M.inputId('shipping_address', ''), M.fieldTarget('shipping_address'))
  assert.equal(M.fieldTarget('payment_method'), M.inputId('payment_method', ''))
  assert.match(M.inputId('additional_fields', 'x/gift'), /^[a-z0-9_-]+$/)

  // The submit carries exactly the total on screen; money is in minor units.
  assert.equal(M.expectedTotal({ cart: { total: 3780 } }), 3780)
  assert.equal(M.money(3780, 'USD', 2, 'en-US'), '$37.80')
  assert.equal(M.money(1500, 'JPY', 0, 'ja-JP'), '￥1,500')

  // What the page does with each submit answer.
  const ok = { order: { id: '7', number: 'A-7', status: 'processing' }, payment: { status: 'success', redirect_url: '' } }
  assert.deepEqual(M.outcome(200, { data: ok }), { kind: 'done', order: ok.order })
  // Success goes to the order-received page: a same-origin path only.
  assert.equal(M.receivedURL({ received_url: '/eu/checkout/order-received/7/?key=wc_order_a' }), '')
  assert.equal(M.receivedURL({ received_url: '/checkout/order-received/7/?key=wc_order_a' }), '')
  for (const bad of ['//evil.test/checkouts/thank-you?key=k', 'https://evil.test/checkouts/thank-you?key=k', '/checkouts/7/thank-you?key=k', '/checkouts/thank-you/?key=k', '/cart', 'javascript:alert(1)', '', undefined]) {
    assert.equal(M.receivedURL({ received_url: bad }), '', String(bad))
  }
  assert.equal(M.receivedURL(undefined), '')
  // The key-only thank-you address (order-numbers.md), in a market too.
  assert.equal(M.receivedURL({ received_url: '/eu/de/checkouts/thank-you?key=wc_order_a%2Bb' }), '/eu/de/checkouts/thank-you?key=wc_order_a%2Bb')
  assert.equal(M.receivedURL({ received_url: '/checkouts/thank-you?key=' }), '')
  // What Woo says is wrong with the cart, shown when the page loads.
  assert.equal(M.problemsMessage({ problems: [{ code: 'out_of_stock', message: 'A is sold out.' }, { code: 'x', message: 'B changed.' }] }), 'A is sold out. B changed.')
  assert.equal(M.problemsMessage({ problems: [] }), '')
  assert.equal(M.problemsMessage({}), '')
  // Discount rows name the automatic discount, else the typed code.
  assert.equal(M.discountLabel({ code: 'welcome10', title: '' }, 'Discount'), 'WELCOME10')
  assert.equal(M.discountLabel({ code: 'merqa-auto-1', title: 'Summer 15 off' }, 'Discount'), 'Summer 15 off')
  assert.equal(M.discountLabel({}, 'Discount'), 'Discount')
  assert.deepEqual(M.outcome(200, { data: { ...ok, payment: { status: 'pending', redirect_url: 'https://pay.test/3ds' } } }), { kind: 'redirect', url: 'https://pay.test/3ds' })
  assert.deepEqual(M.outcome(200, { data: { ...ok, payment: { status: 'pending', redirect_url: 'javascript:alert(1)' } } }), { kind: 'poll' })
  assert.deepEqual(M.outcome(200, { data: { ...ok, payment: { status: 'pending', redirect_url: '' } } }), { kind: 'poll' })
  // A payment's next action goes to the component that owns it, or to the provider's page.
  const confirm = { type: 'confirm', provider: 'stripe', data: { client_secret: 'pi_1_secret_x' } }
  assert.deepEqual(M.outcome(200, { data: { ...ok, payment: { status: 'pending', redirect_url: '', next_action: confirm } } }), { kind: 'action', action: confirm, order: ok.order })
  assert.deepEqual(M.outcome(200, { data: { ...ok, payment: { status: 'pending', redirect_url: '', next_action: { type: 'redirect', provider: 'p', data: { url: 'https://pay.test/x' } } } } }), { kind: 'redirect', url: 'https://pay.test/x' })
  assert.deepEqual(M.outcome(200, { data: { ...ok, payment: { status: 'pending', redirect_url: '', next_action: { type: 'redirect', provider: 'p', data: { url: 'http://pay.test/x' } } } } }), { kind: 'poll' })
  assert.equal(M.outcome(404, { error: { code: 'no_payment', message: 'm' } }).kind, 'retry')
  // A mode switch after the page loaded: nothing was charged; the whole page reloads to pick up the new configuration.
  assert.deepEqual(M.outcome(409, { error: { code: 'payment_settings_changed', message: 'Payment settings changed — reload checkout.' } }), { kind: 'reload', message: 'Payment settings changed — reload checkout.' })
  const err = (status, code, details) => M.outcome(status, { error: { code, message: 'm', details } })
  assert.deepEqual(err(409, 'checkout_in_progress'), { kind: 'poll' })
  // Woo's own reasons are the banner: the shopper reads what is wrong, not only where (billing and delivery often share one).
  assert.deepEqual(err(422, 'invalid_fields', [{ field: 'billing_address.email', message: 'Bad' }]), { kind: 'fields', message: 'Bad', fields: [{ id: M.fieldTarget('billing_address.email'), path: 'billing_address.email', message: 'Bad' }] })
  const zip = 'The provided postcode / ZIP is not valid'
  assert.equal(err(422, 'invalid_fields', [{ field: 'billing_address.postcode', message: zip }, { field: 'shipping_address.postcode', message: zip }]).message, zip)
  assert.equal(err(422, 'invalid_fields', [{ field: 'billing_address.city', message: 'City is required.' }, { field: 'payment_method', message: 'Choose a payment method.' }]).message, 'City is required. Choose a payment method.')
  assert.equal(err(422, 'invalid_fields', []).message, 'm')
  // The schema check's wording is for developers: the page words those fields itself.
  assert.deepEqual(err(422, 'unprocessable_entity', [{ field: 'body.billing_address.city', message: 'expected length >= 1' }]), { kind: 'fields', message: '', fields: [{ id: M.fieldTarget('billing_address.city'), path: 'billing_address.city', message: '', key: 'required' }] })
  assert.equal(err(422, 'unprocessable_entity', [{ field: 'body.billing_address.email', message: "expected string to be RFC 5322 email: mail: missing '@'" }]).fields[0].key, 'bad_email')
  // A server failure's text never reaches the shopper; a refusal the store words does.
  assert.equal(M.shownMessage(500, { error: { code: 'internal_server_error', message: 'Internal Server Error' } }), '')
  assert.equal(M.shownMessage(502, { error: { message: 'Bad Gateway' } }), '')
  assert.equal(M.shownMessage(503, { error: { code: 'store_paused', message: 'This store is not taking orders right now.' } }), 'This store is not taking orders right now.')
  assert.equal(M.shownMessage(422, { error: { code: 'unprocessable_entity', message: 'validation failed' } }), '')
  assert.equal(M.shownMessage(409, { error: { code: 'out_of_stock', message: 'Wool Beanie is out of stock.' } }), 'Wool Beanie is out of stock.')
  assert.equal(M.shownMessage(0, null), '')
  for (const code of ['total_changed', 'out_of_stock', 'cart_changed']) assert.deepEqual(err(409, code), { kind: 'refresh', message: 'm' })
  for (const code of ['payment_failed', 'checkout_unavailable']) assert.equal(err(code === 'payment_failed' ? 402 : 503, code).kind, 'retry')
  assert.equal(err(409, 'cart_expired').kind, 'cart')
  assert.equal(err(400, 'cart_empty').kind, 'empty')
  assert.equal(M.outcome(502, null).kind, 'poll')

  // Polling after checkout_in_progress or a lost answer.
  assert.deepEqual(M.pollOutcome({ state: 'in_progress' }), { kind: 'wait' })
  assert.deepEqual(M.pollOutcome({ state: 'order', order: { id: '7', number: '7', status: 'processing', needs_payment: false } }), { kind: 'done', order: { id: '7', number: '7', status: 'processing', needs_payment: false } })
  assert.equal(M.pollOutcome({ state: 'order', order: { status: 'pending', needs_payment: true } }).kind, 'wait')
  assert.equal(M.pollOutcome({ state: 'order', order: { status: 'failed', needs_payment: true } }).kind, 'unpaid')
  assert.equal(M.pollOutcome({ state: 'none' }).kind, 'retry')
})

test('pay page model', () => {
  const hosts = (c) => c === 'stripe'
  assert.deepEqual(M.payMethods(form.payment_methods, hosts).map((m) => m.id), form.payment_methods.filter((m) => !m.has_fields || m.component === 'stripe').map((m) => m.id))
  assert.ok(!M.payMethods(form.payment_methods, hosts).some((m) => m.id === 'stripe' || m.id === 'merqa_other'))
  assert.deepEqual(M.payMethods(undefined, hosts), [])
  const order = { email: 'ann@example.test', billing_address: { first_name: 'Ann', last_name: 'Lee', address_1: '1 Main', city: 'SF', state: 'California', state_code: 'CA', postcode: '94105', country: 'United States (US)', country_code: 'US', phone: '' } }
  assert.deepEqual(M.payBilling(order), { first_name: 'Ann', last_name: 'Lee', company: '', address_1: '1 Main', address_2: '', city: 'SF', state: 'CA', postcode: '94105', country: 'US', phone: '', email: 'ann@example.test' })
  assert.equal(M.payBilling({}).country, '')
  assert.deepEqual(M.payPollOutcome({ state: 'paid', order: { received_url: '/checkouts/thank-you?key=wc_order_x' } }), { kind: 'done', order: { received_url: '/checkouts/thank-you?key=wc_order_x' } })
  assert.equal(M.payPollOutcome({ state: 'pay' }).kind, 'wait')
  assert.equal(M.payPollOutcome({ state: 'login_required' }).kind, 'retry')
  assert.equal(M.outcome(409, { error: { code: 'order_not_payable', message: 'm' } }).kind, 'poll')
  for (const code of ['order_access', 'no_order']) assert.equal(M.outcome(403, { error: { code, message: 'm' } }).kind, 'retry')
})

test('checkout serializes recalculation and recovers after a failed update', async () => {
  const queue = M.serialQueue()
  const calls = []
  let release
  const a = queue.run(async () => { calls.push('address'); await new Promise(r => { release = r }); throw new Error('offline') })
  const b = queue.run(async () => { calls.push('coupon'); return 20 })
  await new Promise(setImmediate)
  assert.deepEqual(calls, ['address'])
  release()
  await assert.rejects(a, /offline/)
  assert.equal(await b, 20)
  assert.deepEqual(calls, ['address', 'coupon'])
})

test('payment recovery never unlocks an unknown charge after a component error', () => {
  assert.equal(M.afterAction({kind:'poll'}, true).kind, 'poll')
  assert.equal(M.afterAction({kind:'done',order:{id:'1'}}, true).kind, 'done')
  assert.equal(M.afterAction({kind:'retry'}, true).kind, 'retry')
})

test('payment polling settles through completion without webhook and tolerates outages', async () => {
  const check = M.checkPayment
  let calls = 0
  const status = async () => ({status:200, body:{data:{state:'order', order:{id:'1',status:'pending'}}}})
  const paid = await check(status, async () => { calls++; return {status:200,body:{data:{order:{id:'1'},payment:{status:'success'}}}} }, M.pollOutcome)
  assert.equal(paid.kind, 'done'); assert.equal(calls, 1)
  assert.equal((await check(status, async()=>({status:503}), M.pollOutcome)).kind, 'wait')
  // The provider answered: nothing was paid. The reason travels with it.
  assert.deepEqual(await check(status, async()=>({status:402,body:{error:{code:'payment_failed',message:'Declined'}}}), M.pollOutcome), {kind:'unpaid', message:'Declined'})
  // A failed or cancelled order is unpaid too; an order the status cannot place stays a retry.
  assert.deepEqual(M.pollOutcome({state:'order', order:{status:'failed'}}), {kind:'unpaid'})
  assert.deepEqual(M.pollOutcome({state:'order', order:{status:'cancelled'}}), {kind:'unpaid'})
  assert.equal(M.pollOutcome({state:'none'}).kind, 'retry')
})

test('unfinished card authentication requires an explicit resume instead of reopening repeatedly', () => {
  const action = {type:'confirm',provider:'stripe',data:{client_secret:'test'}}
  const next = M.afterAction({kind:'action',action}, true)
  assert.equal(next.kind, 'resume')
  assert.deepEqual(next.action, action)
})



test('PayPal approval only follows a deliberate unified submit and polling offers a retry', async () => {
  const action = { type: 'confirm', provider: 'paypal', data: { order_id: 'ORDER1', approval_url: 'https://www.sandbox.paypal.com/checkoutnow?token=ORDER1' } }
  assert.equal(M.paypalApprovalURL(action), action.data.approval_url)
  for (const url of ['https://paypal.com.evil.test/checkoutnow?token=x', 'https://evil.test/', 'javascript:alert(1)', 'https://user@www.paypal.com/checkoutnow?token=x', 'http://www.paypal.com/checkoutnow?token=x']) {
    assert.equal(M.paypalApprovalURL({ ...action, data: { approval_url: url } }), '')
  }
  const next = await M.checkPayment(async () => ({status:200,body:{data:{state:'order',order:{status:'pending'}}}}), async () => ({status:200,body:{data:{payment:{status:'pending',next_action:action}}}}), M.pollOutcome)
  assert.equal(next.kind, 'action') // The page offers retry; it must not navigate automatically.
})

test('refresh polling offers explicit 3DS continuation without opening another challenge', async () => {
 const action = {type:'confirm',provider:'stripe',data:{client_secret:'pi_secret'}}
 const next = await M.checkPayment(async()=>({status:200,body:{data:{state:'order',order:{status:'pending'}}}}), async()=>({status:200,body:{data:{payment:{status:'pending',next_action:action}}}}), M.pollOutcome)
 assert.equal(next.kind,'resume')
 assert.equal(next.action,action)
})

test('unavailable hosted fields time out before an order is submitted', async () => {
 const bounded = M.withDeadline
 await assert.rejects(bounded(new Promise(()=>{}), 5, 'Payment unavailable'), /Payment unavailable/)
 assert.equal(await bounded(Promise.resolve('ready'), 100, 'Payment unavailable'), 'ready')
})

test('pre-origin challenge and rate rejection permit retry without payment polling', () => {
  for (const [status, code] of [[403, 'challenge_required'], [503, 'challenge_unavailable'], [429, 'rate_limited'], [503, 'store_paused']]) {
    assert.deepEqual(M.outcome(status, {error: {code, message: 'Try again'}}), {kind: 'retry', message: 'Try again'})
  }
  // A connection failure after forwarding may have created a payment: still reconcile.
  assert.equal(M.outcome(503, {error: {code: 'edge_dependency_unavailable'}}).kind, 'poll')
})

test('a payment method the store stopped offering is chosen again, without asking where an order stands', () => {
  // Refused before any order or payment: there is nothing to poll for.
  assert.deepEqual(M.outcome(409, {error: {code: 'payment_method_unavailable', message: 'This payment method is not available. Choose another one.'}}),
    {kind: 'retry', message: 'This payment method is not available. Choose another one.'})
})

test('preview checkout is a consistent sample', () => {
  for (const [currency, decimals] of [['EUR', 2], ['JPY', 0]]) {
    const c = M.previewCheckout(form, currency, decimals, ['Linen shirt', 'Wool scarf', 'Standard'])
    assert.deepEqual(c.payment_methods, form.payment_methods.map((m) => m.id))
    assert.equal(c.cart.currency, currency)
    assert.equal(c.cart.currency_decimals, decimals)
    assert.deepEqual(c.cart.items.map((i) => i.title), ['Linen shirt', 'Wool scarf'])
    assert.equal(c.cart.subtotal, c.cart.items.reduce((sum, i) => sum + i.total, 0))
    assert.equal(c.cart.total, c.cart.subtotal + c.cart.shipping_total + c.cart.tax_total)
    assert.equal(c.shipping_packages[0].rates[0].name, 'Standard')
    assert.equal(M.shippingChosen(c), true)
    assert.ok(Number.isInteger(c.cart.total) && c.cart.total > 0)
  }
  // The address starts in the page language's region when the store ships there.
  assert.equal(M.previewCheckout(form, 'USD', 2, ['a', 'b', 'c'], 'en-US').shipping_address.country, 'US')
  assert.equal(M.previewCheckout(form, 'USD', 2, ['a', 'b', 'c'], 'en-GB').shipping_address.country, undefined)
  assert.equal(M.previewCheckout(form, 'USD', 2, ['a', 'b', 'c'], 'fr').billing_address.country, undefined)
})

test('preview transport refuses reads and writes before any network or body serialization', async () => {
  let calls=0;
  const send=M.transport({preview:true,fetch:async()=>{calls++;throw new Error('network');}});
  for (const [method,path] of [['GET','checkout'],['PUT','checkout/customer'],['PUT','checkout/shipping'],['POST','cart/coupons'],['POST','checkout']]) {
    const result=await send(method,path,{toJSON(){throw new Error('private payload');}},{});
    assert.equal(result.status,405);
  }
  assert.equal(calls,0);
});


test('address combobox resolves typed and autofilled values', () => {
  const countries = [{ value: 'US', label: 'United States (US)' }, { value: 'GB', label: 'United Kingdom (UK)' }, { value: 'DE', label: 'Germany' }, { value: 'AE', label: 'United Arab Emirates' }]
  // Autofill gives a name (with or without Woo's code suffix) or a code; typing may differ in case.
  for (const [typed, want] of [['United States', 'US'], ['united states (us)', 'US'], ['US', 'US'], [' gb ', 'GB'], ['Germany', 'DE'], ['germany', 'DE']]) {
    assert.equal(M.optionMatch(countries, typed), want, typed)
  }
  // Nothing that is not an option: a partial or unknown entry resolves to nothing.
  for (const typed of ['United', 'Atlantis', '', 'U']) assert.equal(M.optionMatch(countries, typed), '', typed)
  // Filtering is by name, case-insensitive, keeping the list's order; a code finds its country too.
  assert.deepEqual(M.filterOptions(countries, 'united').map((o) => o.value), ['US', 'GB', 'AE'])
  assert.deepEqual(M.filterOptions(countries, 'de').map((o) => o.value), ['DE'])
  assert.deepEqual(M.filterOptions(countries, '').map((o) => o.value), ['US', 'GB', 'DE', 'AE'])
  // The likeliest first: the exact code or name, names starting so, words starting so, then anywhere.
  const more = [{ value: 'AU', label: 'Australia' }, { value: 'CI', label: 'Côte d’Ivoire' }, { value: 'CY', label: 'Cyprus' }, { value: 'TR', label: 'Türkiye' }, { value: 'VI', label: 'U.S. Virgin Islands' }, ...countries, { value: 'JP', label: '日本' }]
  assert.deepEqual(M.filterOptions(more, 'US').map((o) => o.value), ['US', 'AU', 'CY'])
  assert.deepEqual(M.filterOptions(more, 'aus').map((o) => o.value), ['AU'])
  assert.deepEqual(M.filterOptions(more, 'i').map((o) => o.value), ['CI', 'VI', 'AU', 'TR', 'US', 'GB', 'AE'])
  for (const [typed, want] of [["cote d'iv", 'CI'], ['turkiye', 'TR'], ['日', 'JP']]) assert.deepEqual(M.filterOptions(more, typed!).map((o) => o.value), [want], typed)
  // The country leads the address (it decides the other fields), then Woo's order.
  const ordered = M.addressFields({ ...form, fields: { ...form.fields, address: [field('first_name', { index: 10 }), field('postcode', { index: 90 }), field('country', { type: 'country', index: 40 })] } }, 'US')
  assert.deepEqual(ordered.map((f) => f.key), ['country', 'first_name', 'postcode'])
})


test('field errors sit under their inputs; only the ones with no input on screen reach the banner', () => {
  const zip = 'The provided postcode / ZIP is not valid'
  const onScreen = new Set([M.inputId('shipping_address', 'postcode'), M.inputId('payment_method', '')])
  const has = (id) => onScreen.has(id)
  // Billing is the delivery address: both complaints land on the one ZIP input, and nothing moves the page.
  assert.deepEqual(M.placeErrors([{ id: M.fieldTarget('billing_address.postcode'), message: zip }, { id: M.fieldTarget('shipping_address.postcode'), message: zip }], true, has),
    { errors: { [M.inputId('shipping_address', 'postcode')]: zip }, banner: '' })
  // A complaint about something the page does not draw is still said, in Woo's words.
  assert.deepEqual(M.placeErrors([{ id: M.fieldTarget('billing_address'), message: 'First name is required' }, { id: M.fieldTarget('additional_fields'), message: 'First name is required' }], true, has),
    { errors: {}, banner: 'First name is required' })
})

test('a card expiry reads MM/YY as it is typed', () => {
  const cases = [['', ''], ['1', '1'], ['12', '12'], ['122', '12/2'], ['1229', '12/29'], ['12/29', '12/29'], ['122945', '12/29'],
    ['4', '04'], ['429', '04/29'], ['0', '0'], ['13', '01/3'], ['12/2029', '12/29'], ['1 / 29', '01/29'], ['12 / 29', '12/29'], ['ab12x29', '12/29']]
  for (const [typed, shown] of cases) assert.equal(M.formatExpiry(typed), shown, typed)
})


test('order savings stay below subtotal and product savings stay on their item', () => {
  const product = { title: 'Shirt offer', amount: 500 }
  const display = { subtotal: 15500, lines: { shirt: [product] }, discounts: [{ title: 'Spend 150', amount: 1550 }] }
  assert.deepEqual(M.displayLine({ subtotal: 10000, total: 8550 }, 'shirt', display), { before: 10000, price: 9500, discounts: [product] })
  assert.deepEqual(M.displayLine({ subtotal: 6000, total: 5400 }, 'bag', display), { before: 6000, price: 6000, discounts: [] })
  assert.equal(M.displayLine({subtotal:10000,total:8550,prior_required:true}, 'shirt', display).before, 9500)
  assert.equal(M.displayLine({subtotal:10000,total:8550,prior_required:true,compare_at_subtotal:12000}, 'shirt', display).before, 12000)
  assert.equal(M.displayLine({subtotal:16000, total:14400}, 0).price,16000)
})

test('checkout system translations follow the selected locale and retain merchant overrides', () => {
 const german = translator(undefined, 'de-DE')
 assert.notEqual(german('contact'), defaults.contact)
 assert.notEqual(german('pay_amount', {amount:'€26,99'}), translator(undefined,'en-US')('pay_amount',{amount:'€26,99'}))
 assert.ok(german('pay_amount',{amount:'€26,99'}).includes('€26,99'))
 assert.equal(translator({contact:'Mein Kontakt'},'de_DE')('contact'),'Mein Kontakt')
 assert.deepEqual(Object.keys(germanDefaults).sort(),Object.keys(defaults).sort())
})

test('a Polish count takes its few or many form', () => {
  const words = { items_one: '{count} produkt', items_other: '{count} produktu', items_few: '{count} produkty', items_many: '{count} produktów', transit_days: '{count} dnia roboczego', transit_days_few: '{count} dni robocze', transit_days_many: '{count} dni roboczych', transit_range: '{min}–{max} dnia roboczego', transit_range_few: '{min}–{max} dni robocze', transit_range_many: '{min}–{max} dni roboczych', pickup_parcels_few: '{count} paczki', pickup_parcels_many: '{count} paczek' }
  const pl = translator(words, 'pl_PL')
  assert.deepEqual([1, 2, 4, 5, 12, 22, 25].map((count) => pl(count === 1 ? 'items_one' : 'items_other', { count })), ['1 produkt', '2 produkty', '4 produkty', '5 produktów', '12 produktów', '22 produkty', '25 produktów'])
  assert.equal(M.transitText(pl, { minimum: 3, maximum: 3 }), '3 dni robocze')
  assert.equal(M.transitText(pl, { minimum: 5, maximum: 5 }), '5 dni roboczych')
  assert.equal(M.transitText(pl, { minimum: 2, maximum: 4 }), '2–4 dni robocze')
  assert.equal(M.transitText(pl, { minimum: 3, maximum: 5 }), '3–5 dni roboczych')
  assert.equal(pl('pickup_parcels', { count: 3 }), '3 paczki')
  assert.equal(pl('pickup_parcels', { count: 6 }), '6 paczek')
  // A fraction is "other"; a language without those forms, or a locale code the browser does not know, is unchanged.
  assert.equal(pl('items_other', { count: 1.5 }), '1.5 produktu')
  for (const locale of ['en-US', 'de_DE', 'fr', 'not a tag', undefined]) assert.equal(translator(words, locale)('items_other', { count: 5 }), '5 produktu')
  assert.equal(translator(undefined, 'pl')('items_other', { count: 5 }), '5 items')
})

test('a Czech count takes its few form', () => {
  const words = { items_one: '{count} položka', items_other: '{count} položek', items_few: '{count} položky', transit_day: '{count} pracovní den', transit_days: '{count} pracovních dní', transit_days_few: '{count} pracovní dny', transit_range: '{min}–{max} pracovních dní', transit_range_few: '{min}–{max} pracovní dny', pickup_parcels: '{count} balíků', pickup_parcels_few: '{count} balíky' }
  const cs = translator(words, 'cs_CZ')
  assert.deepEqual([1, 2, 4, 5, 0, 22].map((count) => cs(count === 1 ? 'items_one' : 'items_other', { count })), ['1 položka', '2 položky', '4 položky', '5 položek', '0 položek', '22 položek'])
  assert.equal(M.transitText(cs, { minimum: 1, maximum: 1 }), '1 pracovní den')
  assert.equal(M.transitText(cs, { minimum: 3, maximum: 3 }), '3 pracovní dny')
  assert.equal(M.transitText(cs, { minimum: 5, maximum: 5 }), '5 pracovních dní')
  assert.equal(M.transitText(cs, { minimum: 2, maximum: 4 }), '2–4 pracovní dny')
  assert.equal(M.transitText(cs, { minimum: 3, maximum: 7 }), '3–7 pracovních dní')
  assert.equal(cs('pickup_parcels', { count: 3 }), '3 balíky')
  assert.equal(cs('pickup_parcels', { count: 5 }), '5 balíků')
})

test('checkout sign-in link preserves the current checkout address as return_to', () => {
 assert.equal(M.signInHref('', '/checkout?coupon=SPRING'), '/account/login?return_to=%2Fcheckout%3Fcoupon%3DSPRING')
 assert.equal(M.signInHref('/fr', '/fr/checkout'), '/fr/account/login?return_to=%2Ffr%2Fcheckout')
 assert.equal(M.signInHref('', '//evil.test/'), '/account/login')
})

test('address fields share their row by what the form shows: city, state and ZIP thirds, two of them halves, one the whole row', () => {
  expect(M.fieldWidths(['country', 'first_name', 'last_name', 'address_1', 'city', 'state', 'postcode'])).toEqual({ first_name: 'half', last_name: 'half', city: 'third', state: 'third', postcode: 'third' })
  // A country without states (or a form that hides one): no empty column is left.
  expect(M.fieldWidths(['city', 'postcode'])).toEqual({ city: 'half', postcode: 'half' })
  expect(M.fieldWidths(['first_name', 'city'])).toEqual({})
})

test('pay page status and completion carry the order key in the body, never the URL', () => {
  const who = { key: 'wc_order_k', email: 'buyer@example.test' }
  const calls = M.payFollowUps(who)
  assert.deepEqual(calls.status, ['POST', 'orders/pay/status', who])
  assert.deepEqual(calls.complete, ['POST', 'orders/pay/complete', who])
  assert.deepEqual(calls.resume, ['POST', 'checkout/payment/resume', who])
  for (const [, path] of Object.values(calls)) assert.ok(!path.includes('?') && !path.includes('wc_order_k') && !path.includes('example.test'), path)
})

test('single flight ignores a second call while the first is pending', async () => {
  let release
  let runs = 0
  const pay = M.singleFlight(async () => { runs++; await new Promise((resolve) => { release = resolve }) })
  const first = pay()
  const second = pay()
  await second
  expect(runs).toBe(1)
  release()
  await first
  const third = pay()
  expect(runs).toBe(2)
  release()
  await third
})

test('order pay refresh never reads the cart', () => {
  expect(M.refreshReadsCart({ pay: { key: 'wc_order_k' } })).toBe(false)
  expect(M.refreshReadsCart({})).toBe(true)
})

test('unconfirmed checkout polls instead of offering a retry', () => {
  expect(M.outcome(503, { error: { code: 'checkout_unconfirmed', message: 'm' } })).toEqual({ kind: 'poll' })
  expect(M.outcome(503, { error: { code: 'checkout_unavailable', message: 'm' } }).kind).toBe('retry')
})

test('transit time reads as business days', () => {
  const t = translator(undefined, 'en-US'), de = translator(undefined, 'de-DE')
  assert.equal(M.transitText(t, { minimum: 3, maximum: 5 }), '3 to 5 business days')
  assert.equal(M.transitText(t, { minimum: 2, maximum: 2 }), '2 business days')
  assert.equal(M.transitText(t, { minimum: 1, maximum: 1 }), '1 business day')
  assert.equal(M.transitText(t, null), '')
  assert.equal(M.transitText(de, { minimum: 3, maximum: 5 }), '3 bis 5 Werktage')
  // A Merqa rate shows its localized transit time and delivery details; a plugin rate keeps Woo's own text.
  assert.equal(M.rateDetail(t, { rate_id: 'merqa_shipping:1', name: 'Standard', price: 500, selected: true, delivery_time: '3 to 5 business days', description: 'Signature required', transit_time: { minimum: 3, maximum: 5 }, shipments: [] }), '3 to 5 business days · Signature required')
  assert.equal(M.rateDetail(de, { rate_id: 'merqa_shipping:1', name: 'Standard', price: 500, selected: true, delivery_time: '3 to 5 business days', description: '', transit_time: { minimum: 3, maximum: 5 }, shipments: [] }), '3 bis 5 Werktage')
  assert.equal(M.rateDetail(t, { rate_id: 'ups:2', name: 'UPS', price: 900, selected: false, delivery_time: '2 days', description: 'Ground', transit_time: null, shipments: [] }), '2 days · Ground')
})

test('split shipments list included shipments', () => {
  const t = translator(undefined, 'en-US')
  const money = (n: number) => '$' + (n / 100).toFixed(2)
  const rate = { rate_id: 'merqa_shipping:4', name: 'Standard', price: 600, selected: true, transit_time: { minimum: 5, maximum: 7 }, shipments: [
    { items: [{ key: 'a', quantity: 2 }, { key: 'b', quantity: 1 }], price: 600, included: false, transit_time: { minimum: 2, maximum: 4 } },
    { items: [{ key: 'c', quantity: 1 }], price: 0, included: true, transit_time: { minimum: 5, maximum: 7 } },
  ] }
  assert.deepEqual(M.shipmentLines(t, rate, money), [
    { label: 'Shipment 1', detail: '3 items · 2 to 4 business days', price: '$6.00' },
    { label: 'Shipment 2', detail: '1 item · 5 to 7 business days', price: 'Included' },
  ])
  // Weight rates price each shipment; a free order shows Free; one shipment needs no breakdown.
  const weight = { ...rate, price: 0, shipments: rate.shipments.map((s) => ({ ...s, price: 0, included: false, transit_time: null })) }
  assert.deepEqual(M.shipmentLines(t, weight, money).map((l) => [l.detail, l.price]), [['3 items', 'Free'], ['1 item', 'Free']])
  assert.deepEqual(M.shipmentLines(t, { ...rate, shipments: rate.shipments.slice(0, 1) }, money), [])
  assert.deepEqual(M.shipmentLines(t, { ...rate, shipments: undefined }, money), [])
})

// ----- EU legal places (checkout-layout.md "Merchant acknowledgements", "Final summary") -----

const legal = {
  order_button_label: 'zahlungspflichtig bestellen',
  policy_introduction: 'Dokumente zur Bestellung',
  policy_links: [{ type: 'terms', title: 'AGB', url: '/de/policies/terms/' }, { type: 'returns', title: 'Widerruf', url: '/de/policies/returns/' }],
  acknowledgements: [
    { id: 'terms', required: true, text: 'Ich habe die AGB gelesen.', links: [{ type: 'terms', title: 'AGB', url: '/de/policies/terms/' }], proof: 'p-terms-1' },
    { id: 'digital', required: true, text: 'Ich verlange den sofortigen Beginn.', links: [], proof: 'p-digital-1' },
    { id: 'news', required: false, text: 'Optional', links: [], proof: 'p-news-1' },
  ],
}

test('acknowledgement boxes start unchecked, block on a missing required box and send only current checked proofs', () => {
  const t = translator(undefined, 'en-US')
  // Nothing is checked until the shopper checks it: every required box is missing.
  assert.deepEqual(M.missingAcknowledgements(legal.acknowledgements, [], t('acknowledgement_required')), [
    { id: M.acknowledgementId('terms'), message: 'Check this box to continue.' },
    { id: M.acknowledgementId('digital'), message: 'Check this box to continue.' },
  ])
  assert.equal(M.acknowledgementId('terms'), M.inputId('acknowledgement', 'terms'))
  assert.deepEqual(M.missingAcknowledgements(legal.acknowledgements, ['p-terms-1', 'p-digital-1'], 'x'), [])
  // A newer checkout with a changed text has a new proof: that box starts unchecked again; an unrelated one stays.
  const changed = legal.acknowledgements.map((a) => (a.id === 'terms' ? { ...a, proof: 'p-terms-2' } : a))
  assert.deepEqual(M.keepChecked(['p-terms-1', 'p-news-1'], changed), ['p-news-1'])
  assert.deepEqual(M.keepChecked(['p-terms-1'], undefined), [])
  // Only proofs of boxes checked in this checkout, in its order; never every proof on offer.
  assert.deepEqual(M.acceptedProofs(legal.acknowledgements, ['p-news-1', 'stale', 'p-terms-1']), ['p-terms-1', 'p-news-1'])
  assert.deepEqual(M.acceptedProofs(undefined, ['p-terms-1']), [])
  // The element's body takes them from the details it was given.
  const body = M.submitBody({ ...legal, cart: { total: 100 }, needs_shipping: false, billing_address: {} }, { accepted_acknowledgements: ['p-terms-1'] }, 'cod', [])
  assert.deepEqual(body.accepted_acknowledgements, ['p-terms-1'])
  assert.equal(M.submitBody({ cart: { total: 100 }, needs_shipping: false, billing_address: {} }, {}, 'cod', []).accepted_acknowledgements, undefined)
  // A 422 for changed texts is its own answer: the page re-reads and asks again, it never polls.
  assert.deepEqual(M.outcome(422, { error: { code: 'acknowledgement_required', message: 'Woo words' } }), { kind: 'terms', message: 'Woo words' })
  assert.deepEqual(M.outcome(409, { error: { code: 'pickup_point_required', message: 'm' } }), { kind: 'pickup', message: 'm', reason: 'again' })
  assert.deepEqual(M.outcome(409, { error: { code: 'pickup_point_tax_area', message: 'm' } }), { kind: 'pickup', message: 'm', reason: 'tax_area' })
  // Policy links are links on this store or plain web addresses, nothing else.
  assert.deepEqual([M.policyHref('/de/policies/terms/'), M.policyHref('https://shop.example/agb'), M.policyHref('javascript:alert(1)'), M.policyHref('//evil.example/')], ['/de/policies/terms/', 'https://shop.example/agb', '', ''])
})

test('a changed button or total at the final refresh says what changed', () => {
  const t = translator(undefined, 'en-US'), de = translator(undefined, 'de-DE')
  const money = (n) => '€' + (n / 100).toFixed(2)
  const before = { total: 3132, label: 'Kaufen' }
  const after = (total, label) => ({ cart: { total }, order_button_label: label })
  assert.equal(M.moved(before, after(3132, 'Kaufen')), false)
  assert.equal(M.moved(before, after(3532, 'Kaufen')), true)
  assert.equal(M.moved(before, after(3132, 'zahlungspflichtig bestellen')), true)
  assert.equal(M.moved({ total: 3132 }, after(3132, undefined)), false)
  assert.equal(M.pressAgain(t, before, after(3532, 'Kaufen'), money), 'Your total is now €35.32. Check your order, then press the button again.')
  assert.equal(M.pressAgain(t, before, after(3132, 'zahlungspflichtig bestellen'), money), 'Check your order, then press “zahlungspflichtig bestellen” again.')
  assert.equal(M.pressAgain(t, before, after(3132, undefined), money), 'Check your order, then press the button again.')
  assert.equal(M.pressAgain(de, before, after(3132, 'zahlungspflichtig bestellen'), money), 'Prüfen Sie Ihre Bestellung und klicken Sie dann erneut auf „zahlungspflichtig bestellen“.')
})

test('the final review lists items with their characteristics, delivery and term, then shipping, fees, tax and total', () => {
  const t = translator(undefined, 'en-US')
  const checkout = {
    ...legal, show_final_summary: true, needs_shipping: true,
    fees: [{ name: 'Cash handling', total: 200, tax: 38 }],
    shipping_packages: [{ package_id: 0, name: '', rates: [{ rate_id: 'r', name: 'Std', price: 490, selected: true, taxes: 93 }], items: [{ key: 'b', name: 'Box - Large' }] }],
    cart: {
      currency: 'EUR', currency_decimals: 2, subtotal: 6000, shipping_total: 490, tax_total: 950, total: 7140, discounts: [{ code: 'spring', amount: 500 }],
      items: [
        { key: 'a', title: 'Coffee subscription', quantity: 1, total: 2000, subtotal: 2000, characteristics: 'Whole beans, 500 g\nCancel any time.', delivery_time: { text: '2–3 days', varies: false },
          subscription: { billing_period: 'month', billing_interval: 1, subscription_length: 12, trial_period: 'week', trial_length: 2 } },
        { key: 'b', title: 'Box', quantity: 2, total: 4000, subtotal: 4000, delivery_time: { varies: true }, subscription: { billing_period: 'year', billing_interval: 1, subscription_length: 0 } },
      ],
    },
  }
  const review = M.reviewLines(t, checkout, { ready: true, locale: 'en' })
  assert.deepEqual(review.items, [
    { key: 'a', title: 'Coffee subscription', quantity: 1, variant: '', characteristics: 'Whole beans, 500 g\nCancel any time.', delivery: 'Delivery time 2–3 days',
      term: 'Billing period: 1 month · Term: 12 months · Free trial: 2 weeks', price: 2000 },
    { key: 'b', title: 'Box', quantity: 2, variant: 'Large', characteristics: '', delivery: 'Choose an option for its delivery time', term: 'Billing period: 1 year · Term: until you cancel', price: 4000 },
  ])
  assert.deepEqual(review.rows, [
    { label: 'Subtotal', amount: 6000 }, { label: 'SPRING', amount: -500 }, { label: 'Shipping', amount: 490, kind: 'shipping' },
    { label: 'Cash handling', amount: 200 }, { label: 'Taxes', amount: 950 },
  ])
  assert.equal(review.total, 7140)
  // Before the address is in, shipping is pending and left out of the total, as in the summary.
  const pending = M.reviewLines(t, checkout, { ready: false, locale: 'en' })
  assert.deepEqual(pending.rows.find((r) => r.label === 'Shipping'), { label: 'Shipping', amount: null, kind: 'shipping' })
  assert.equal(pending.total, 7140 - 490 - 93)
  assert.deepEqual(M.shownTotals(checkout.cart, [{ taxes: 93 }], false), { tax: 857, total: 6557, ready: false })
  // Amounts shown with tax name the tax the total already holds: the row is never one more amount to add.
  const included = M.reviewLines(t, { ...checkout, cart: { ...checkout.cart, tax_included: true } }, { ready: true, locale: 'en' })
  assert.deepEqual(included.rows.at(-1), { label: 'VAT included', amount: 950, kind: 'tax_included' })
  assert.equal(M.taxLabel(translator(undefined, 'de-DE'), true), 'Inkl. MwSt.')
  assert.equal(M.taxLabel(translator(undefined, 'de-DE'), false), 'Steuern')
  // German units come from the browser's own plural rules.
  assert.equal(M.subscriptionTerm(translator(undefined, 'de-DE'), { billing_period: 'month', billing_interval: 3, subscription_length: 0 }, 'de'), 'Abrechnungszeitraum: 3 Monate · Laufzeit: bis zur Kündigung')
})

test('a market without legal places keeps the checkout as it was', () => {
  const plain = { cart: { total: 100 }, needs_shipping: false, billing_address: {}, shipping_packages: [], payment_methods: [] }
  assert.equal(M.hasLegalPlaces(plain), false)
  assert.equal(M.hasLegalPlaces({ ...plain, acknowledgements: [], policy_links: [], policy_introduction: '' }), false)
  for (const field of [{ order_button_label: 'x' }, { show_final_summary: true }, { acknowledgements: legal.acknowledgements }, { policy_links: legal.policy_links }, { policy_introduction: 'x' }]) {
    assert.equal(M.hasLegalPlaces({ ...plain, ...field }), true, JSON.stringify(field))
  }
})

test('every new checkout and receipt string ships in each theme language', async () => {
  const { readFileSync } = await import('node:fs')
  const { checkoutKeys, receiptKeys, pickupDefaults, pickupGerman } = await import('./strings')
  // The picker's words travel apart from the catalog (only the page carries them); the theme ships them all the same.
  const defaults_ = { ...defaults, ...pickupDefaults }, germanDefaults_ = { ...germanDefaults, ...pickupGerman }
  const { defaults: receiptDefaults } = await import('./receipt/model')
  const dir = new URL('../../../go/starter/theme/locales/', import.meta.url)
  for (const key of checkoutKeys) {
    assert.ok(defaults_[key], 'English ' + key)
    assert.ok(germanDefaults_[key], 'German ' + key)
  }
  for (const key of receiptKeys) assert.ok(receiptDefaults[key], 'receipt ' + key)
  for (const name of ['en.default', 'de', 'es', 'fr', 'zh-CN', 'ja', 'ar', 'nl', 'pl', 'it', 'pt', 'sv', 'da', 'nb', 'fi', 'cs']) {
    const locale = JSON.parse(readFileSync(new URL(name + '.json', dir), 'utf8'))
    for (const key of checkoutKeys) assert.ok(locale.checkout?.[key], `${name} checkout.${key}`)
    for (const key of receiptKeys) assert.ok(locale.order_received?.[key], `${name} order_received.${key}`)
  }
  const en = JSON.parse(readFileSync(new URL('en.default.json', dir), 'utf8'))
  for (const key of checkoutKeys) assert.equal(en.checkout[key], defaults_[key], 'theme English matches the catalog: ' + key)
  for (const key of receiptKeys) assert.equal(en.order_received[key], receiptDefaults[key], 'theme English matches the receipt: ' + key)
  const de = JSON.parse(readFileSync(new URL('de.json', dir), 'utf8'))
  for (const key of checkoutKeys) assert.equal(de.checkout[key], germanDefaults_[key], 'theme German matches the catalog: ' + key)
})

// D5 (S6 acceptance): the German checkout mixed "Sie" and "du"; the storefront speaks to shoppers as "Sie".
test('the German checkout speaks to shoppers as Sie', async () => {
  const { pickupGerman } = await import('./strings')
  const du = /\b(du|dich|dir|dein|deine|deinen|deinem|deiner|deines|Du|Dein|Deine|Deinen|Deinem|Deiner)\b|\b(Gib|gib|Wähle|wähle|Prüfe|prüfe|Versuche (es|eine|einen|den|die|das)|versuche|Lade|Melde|Kehre|Füge|Warte|warte|Bestätige|Erstelle|Überweise|Entferne|Wende|wende|Lies|lies|Klicke|ändere|Ändere|Setze|setze|Verwende|verwende|Nutze|nutze|Öffne|öffne|Gehe|gehe)\b/
  for (const [key, text] of Object.entries({ ...germanDefaults, ...pickupGerman })) assert.doesNotMatch(text, du, key)
})

// D5 (S6 acceptance): a German store's checkout read the storefront API's English labels ("Email address",
// "First name"…) and marked the German postcode optional.
test('the native checkout form reads in the shopper’s language, and Germany needs a postcode', () => {
  const native = (key: string, label: string, required = false, index = 0) => ({ key, label, type: key === 'country' ? 'country' : 'text', required, index })
  const nativeForm = {
    ...form,
    fields: {
      contact: [native('email', 'field_email', true)],
      address: [native('country', 'field_country', true, 1), native('first_name', 'field_first_name', true, 10), native('last_name', 'field_last_name', true, 20),
        native('company', 'field_company', false, 30), native('address_1', 'field_address_1', true, 40), native('address_2', 'field_address_2', false, 50),
        native('city', 'Your town', true, 70), native('state', 'field_state', false, 80), native('postcode', 'field_postcode', false, 90), native('phone', 'field_phone', false, 100)],
      order: [],
    },
    address_locale: { DE: { postcode: { required: true } }, CH: { postcode: { required: true } }, AT: { postcode: { required: false } } },
  } as unknown as CheckoutForm
  const local = M.localizeForm(nativeForm, translator({}, 'de'))
  assert.deepEqual(local.fields.contact.map((f) => f.label), ['E-Mail-Adresse'])
  const de = M.addressFields(local, 'DE')
  assert.deepEqual(de.map((f) => f.label), ['Land / Region', 'Vorname', 'Nachname', 'Firma', 'Straße und Hausnummer', 'Wohnung, Etage usw.', 'Your town', 'Bundesland', 'Postleitzahl', 'Telefon'])
  assert.equal(de.find((f) => f.key === 'postcode')!.required, true)
  assert.equal(M.addressFields(local, 'CH').find((f) => f.key === 'postcode')!.required, true)
  // A rule the store sent wins; elsewhere the postcode stays as the store set it.
  assert.equal(M.addressFields(local, 'AT').find((f) => f.key === 'postcode')!.required, false)
  assert.equal(M.addressFields(local, 'US').find((f) => f.key === 'postcode')!.required, false)
  // English keeps the API's words; labels a store wrote itself stay as they came.
  assert.equal(M.addressFields(M.localizeForm(nativeForm, translator({}, 'en')), 'US')[1]!.label, 'First name')
  const woo = M.localizeForm(form, translator({}, 'de')).fields.address
  assert.deepEqual(woo.filter((f) => ['state', 'postcode', 'x/vat'].includes(f.key)).map((f) => [f.label, f.optional_label]), [['State', 'State (optional)'], ['ZIP', undefined], ['VAT', undefined]])
})

// D5 (S6 acceptance): "Spring offer: 1 gift units are unavailable." read in English in a German checkout.
test('cart problems the checkout knows read in the shopper’s language', () => {
  const problems = { problems: [{ code: 'gift_shortfall', message: 'Spring offer: 1 gift units are unavailable.' }, { code: 'other', message: 'As sent.' }] }
  assert.equal(M.problemsMessage(problems, translator({}, 'de')), 'Einige Geschenke dieses Angebots sind nicht mehr verfügbar. As sent.')
  assert.match(M.problemsMessage({problems:[{...problems.problems[0]!, params:{amount_minor:1299,currency:'EUR',currency_decimals:2}}]}, translator({}, 'de'), 'de'), /12,99\s€/)
  assert.equal(M.problemsMessage(problems), 'Spring offer: 1 gift units are unavailable. As sent.')
})

test('an approve action decodes with its seconds', () => {
  const answer = (seconds: unknown) => M.outcome(200, { data: { order: { id: '7' }, payment: { status: 'pending', next_action: { type: 'approve', provider: 'stripe', data: { seconds } } } } })
  assert.deepEqual(answer('42'), { kind: 'approve', seconds: 42 })
  assert.deepEqual(answer('9999'), { kind: 'approve', seconds: 600 })
  assert.deepEqual(answer('soon'), { kind: 'approve', seconds: 0 })
  // A refused payment says so, so the page can use its own words for the method the shopper chose.
  assert.deepEqual(M.outcome(402, { error: { code: 'payment_failed', message: 'Your payment was declined.' } }), { kind: 'retry', message: 'Your payment was declined.', declined: true })
})

test('only a refused one-time code is marked as one', async () => {
  const refused = { error: { code: 'payment_code_declined', message: 'The BLIK payment was not approved.' } }
  assert.deepEqual(M.outcome(402, refused), { kind: 'retry', message: 'The BLIK payment was not approved.', declined: true, code: true })
  const open = async () => ({ status: 200, body: { data: { state: 'order', order: { status: 'pending' } } } })
  const failedOrder = async () => ({ status: 200, body: { data: { state: 'order', order: { status: 'failed' } } } })
  assert.deepEqual(await M.checkPayment(open, async () => ({ status: 402, body: refused }), M.pollOutcome), { kind: 'unpaid', message: 'The BLIK payment was not approved.', code: true })
  assert.deepEqual(await M.checkPayment(open, async () => ({ status: 402, body: { error: { code: 'payment_failed', message: 'Declined' } } }), M.pollOutcome), { kind: 'unpaid', message: 'Declined' })
  // A failed order is not asked why, unless the page knows a code was in flight.
  let asked = 0
  const why = async () => (asked++, { status: 402, body: refused })
  assert.deepEqual(await M.checkPayment(failedOrder, why, M.pollOutcome), { kind: 'unpaid' })
  assert.equal(asked, 0)
  assert.deepEqual(await M.checkPayment(failedOrder, why, M.pollOutcome, true), { kind: 'unpaid', message: 'The BLIK payment was not approved.', code: true })
})

test('pay page shows the store words when the order can no longer be paid with its pickup point', () => {
  // No picker on the pay page, nothing to retry: worded by its code in the shopper's language (pickup-points.md "Tax").
  assert.deepEqual(M.outcome(409, { error: { code: 'pickup_order_unpayable', message: 'English from the server' } }), { kind: 'unpayable' })
  assert.equal(translator(undefined, 'de')('pickup_unpayable'), germanDefaults.pickup_unpayable)
})

test('variant text keeps values the title only contains as letters', () => {
  const opts = (...values) => values.map((value) => ({ value }))
  assert.equal(M.variantText({}, { key: 'a', title: 'Merino Crew Sweater', options: opts('S', 'Oat') }), 'S / Oat')
  assert.equal(M.variantText({}, { key: 'a', title: 'Tee - Blue, M', options: opts('Blue', 'M') }), '')
  assert.equal(M.variantText({}, { key: 'a', title: 'Tee - blue, m', options: opts('Blue', 'M') }), '')
  assert.equal(M.variantText({}, { key: 'a', title: 'Tee - Blue', options: opts('Blue', 'M') }), 'M')
  assert.equal(M.variantText({}, { key: 'a', title: 'Blue Tee', options: opts('Blue') }), 'Blue')
})

test('offline methods complete the order instead of paying', () => {
  const t = translator(undefined, 'en-US')
  for (const id of ['bacs', 'cheque', 'cod', 'manual']) {
    assert.equal(M.isOfflineMethod(id), true)
    assert.equal(M.submitLabel(t, { methodId: id, amount: '$42.00' }), 'Complete order · $42.00')
  }
  for (const id of ['merqa_stripe', 'merqa_mollie', 'card']) {
    assert.equal(M.isOfflineMethod(id), false)
    assert.equal(M.submitLabel(t, { methodId: id, amount: '$42.00' }), 'Pay $42.00')
  }
  assert.equal(M.submitLabel(t, { method: { id: 'merqa_paypal', title: 'PayPal', description: '', has_fields: false, component: 'paypal' }, methodId: 'merqa_paypal', amount: '$42.00' }), 'Continue to PayPal')
  assert.equal(M.submitLabel(t, { methodId: 'merqa_stripe', needsPayment: false, amount: '$0.00' }), 'Complete order · $0.00')
})

test('a refused discount code is worded by the checkout with the code as typed', () => {
  const t = translator(undefined, 'en-US')
  assert.equal(M.couponError(t, 400, 'SUMMER99'), '“SUMMER99” can’t be applied.')
  assert.equal(M.couponError(t, 422, 'Save10'), '“Save10” can’t be applied.')
  assert.equal(M.couponError(t, 0, 'Save10'), t('network'))
  assert.equal(M.couponError(t, 500, 'Save10'), t('coupon_failed'))
  assert.equal(M.discountLabel({ code: 'merqa-auto-1', title: '' }, 'Discount'), 'Discount')
  assert.equal(M.shownMessage(502, { error: { code: 'upstream_boom', message: 'SQL error' } }), '')
})

test('a missing field names itself', () => {
  const t = translator(undefined, 'en-US')
  const de = translator(undefined, 'de-DE')
  assert.equal(M.requiredFieldError(t, { key: 'city', type: 'text', label: 'City' }, 'en'), 'Enter your city.')
  assert.equal(M.requiredFieldError(t, { key: 'postcode', type: 'text', label: 'ZIP code' }, 'en'), 'Enter your ZIP code.')
  assert.equal(M.requiredFieldError(t, { key: 'state', type: 'select', label: 'State' }, 'en'), 'Select your state.')
  assert.equal(M.requiredFieldError(de, { key: 'city', type: 'text', label: 'Stadt' }, 'de'), 'Geben Sie Stadt ein.')
  assert.equal(M.requiredFieldError(de, { key: 'city', type: 'text', label: 'Stadt' }, 'de_DE'), 'Geben Sie Stadt ein.')
})

test('a market without shipping stops the checkout early', () => {
  const t = translator(undefined, 'en-US')
  const countries = [{ code: 'DE', name: 'Germany', states: [] }]
  assert.equal(M.marketShippingProblem(t, { countries, shipping_countries: [] }, { needs_shipping: true }), t('market_no_shipping'))
  assert.equal(M.marketShippingProblem(t, { countries, shipping_countries: [] }, { needs_shipping: false }), '')
  assert.equal(M.marketShippingProblem(t, { countries, shipping_countries: ['DE'] }, { needs_shipping: true }), '')
})

test('a saved address outside the shipping countries keeps its country', () => {
  const t = translator(undefined, 'en-US')
  const shippingForm = {
    countries: [
      { code: 'DE', name: 'Germany', states: [] },
      { code: 'FR', name: 'France', states: [] },
    ],
    shipping_countries: ['DE'],
  }
  const kept = M.shippingCountryState(t, shippingForm, 'FR')
  assert.equal(kept.country, 'FR')
  assert.equal(kept.unsupported, true)
  assert.equal(kept.error, 'We don’t ship to France.')
  assert.deepEqual(kept.options.map((c) => c.code), ['DE', 'FR'])

  assert.deepEqual(M.shippingCountryState(t, shippingForm, 'DE'), {
    country: 'DE',
    unsupported: false,
    error: '',
    options: [{ code: 'DE', name: 'Germany', states: [] }],
  })
  assert.equal(M.shippingCountryState(t, shippingForm, '').country, 'DE')
  assert.equal(M.shippingCountryState(t, shippingForm, '').unsupported, false)
})
