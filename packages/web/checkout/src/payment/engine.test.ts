// @ts-nocheck — fixtures are partial API shapes, as the API's own answers are.
import assert from 'node:assert/strict'
import { test } from 'vitest'

import * as M from '../model'
import * as P from './engine'

// A surface that records what the shared flow asks of it.
function recordingSurface() {
  const log = []
  const surface = {
    busy: (on) => log.push(['busy', on]), say: (message, kind, action) => log.push(['say', message, kind || '', action ? action.text : '']),
    fields: (list, message) => log.push(['fields', list.map((f) => f.id), message]), done: (order) => log.push(['done', order.id]),
    refresh: async () => log.push(['refresh']), empty: () => log.push(['empty']), choose: (c) => log.push(['choose', c]), retry: () => log.push(['retry']),
  }
  return { log, surface, actions: () => log.filter((e) => e[0] === 'say' && e[3]) }
}

test('shared payment flow routes every outcome to its surface', async () => {
  const t = (key) => key
  const make = (opts = {}) => {
    const rec = recordingSurface(), went = [], marker = { on: false, get() { return this.on }, set(on) { this.on = on; rec.log.push(['pending', on]) } }
    const calls = { complete: 0, status: 0, submit: 0, next: 0 }
    const ops = {
      complete: opts.complete || (async () => { calls.complete++; return { status: 200, body: { data: { order: { id: '7', received_url: '/checkouts/thank-you?key=wc_order_a' }, payment: { status: 'success' } } } } }),
      status: opts.status || (async () => { calls.status++; return { status: 200, body: { data: { state: 'order', order: { id: '7', status: 'processing', received_url: '/checkouts/thank-you?key=wc_order_a' } } } } }),
      pollOutcome: M.pollOutcome,
    }
    const components = { stripe: { handleNextAction: async () => { calls.next++; if (opts.nextFails) throw new Error('cancelled') } } }
    if (opts.say) rec.surface.say = opts.say
    const flow = P.flow({ t, components, ops, pending: marker, surface: rec.surface, cartURL: '/cart/', navigate: (url) => went.push(url), reload: () => went.push('reload'), wait: async () => {} })
    return { flow, rec, went, calls, marker }
  }

  // 3DS: the component finishes the step, then completion settles; the shopper lands on order received.
  let r = make()
  await r.flow.handle({ kind: 'action', action: { type: 'confirm', provider: 'stripe', data: { client_secret: 's' } } }, true)
  assert.deepEqual([r.calls.next, r.calls.complete], [1, 1])
  assert.deepEqual(r.went, ['/checkouts/thank-you?key=wc_order_a'])
  assert.equal(r.marker.on, false)

  // A failed 3DS step still asks completion; an unfinished one offers an explicit resume, never reopens.
  r = make({ nextFails: true, complete: async () => ({ status: 200, body: { data: { order: { id: '7' }, payment: { status: 'pending', next_action: { type: 'confirm', provider: 'stripe', data: {} } } } } }) })
  await r.flow.handle({ kind: 'action', action: { type: 'confirm', provider: 'stripe', data: {} } }, true)
  assert.deepEqual(r.went, [])
  assert.deepEqual(r.rec.actions().map((a) => a[3]), ['resume_payment'])

  // Local capacity refusal is definitive: keep the form and wait for a shopper retry.
  r = make()
  const unsent = 'This request was not sent. Please try again in a moment.'
  await r.flow.handle(M.outcome(503, { error: { code: 'checkout_capacity_busy', message: unsent } }), true)
  assert.equal(r.calls.status, 0)
  assert.equal(r.marker.on, false)
  assert.ok(!r.rec.log.some(([event]) => event === 'retry'))
  assert.deepEqual(r.rec.actions(), [['say', unsent, 'error', 'retry']])

  // A lost answer polls status — never a second submit — and finishes on the received page.
  r = make()
  await r.flow.handle({ kind: 'poll' }, true)
  assert.equal(r.calls.status, 1)
  assert.deepEqual(r.went, ['/checkouts/thank-you?key=wc_order_a'])

  // PayPal: only a submit follows the approval link; otherwise the PayPal method is chosen again.
  const paypal = { type: 'confirm', provider: 'paypal', data: { approval_url: 'https://www.sandbox.paypal.com/checkoutnow?token=A' } }
  r = make()
  await r.flow.handle({ kind: 'action', action: paypal }, true)
  assert.deepEqual(r.went, [paypal.data.approval_url])
  r = make()
  await r.flow.handle({ kind: 'action', action: paypal }, false)
  assert.deepEqual(r.went, [])
  assert.ok(r.rec.log.some((e) => e[0] === 'choose' && e[1] === 'paypal'))

  // Field refusals, retry, reload and cart answers unlock the form with the right way forward.
  r = make()
  await r.flow.handle({ kind: 'fields', message: 'Fix', fields: [{ id: 'merqa-billing_address-postcode', message: 'Bad' }] })
  assert.deepEqual(r.rec.log.slice(-2), [['busy', false], ['fields', ['merqa-billing_address-postcode'], 'Fix']])
  // A field the schema check refused is worded from the page's strings, never with the check's text.
  r = make()
  let worded
  r.rec.surface.fields = (list, message) => { worded = [list.map((f) => f.message), message] }
  await r.flow.handle({ kind: 'fields', message: '', fields: [{ id: 'merqa-billing_address-city', path: 'billing_address.city', message: '', key: 'required' }] })
  assert.deepEqual(worded, [['required'], 'fix_fields'])
  r = make()
  await r.flow.handle({ kind: 'retry', message: 'Declined' })
  assert.deepEqual(r.rec.actions(), [['say', 'Declined', 'error', 'retry']])
  r = make()
  await r.flow.handle({ kind: 'unpayable' })
  // The order can't be paid with its pickup point: the sentence, and no retry action.
  assert.deepEqual(r.rec.log.slice(-1), [['say', 'pickup_unpayable', 'error', '']])
  assert.deepEqual(r.rec.actions(), [])
  r = make()
  await r.flow.handle({ kind: 'reload', message: '' })
  assert.deepEqual(r.rec.actions(), [['say', 'settings_changed', 'error', 'reload_checkout']])
  r = make()
  await r.flow.handle({ kind: 'refresh', message: 'Total changed' })
  assert.deepEqual(r.rec.log.filter((e) => e[0] === 'refresh').length, 1)
  assert.deepEqual(r.rec.actions(), [['say', 'Total changed', 'error', 'back_to_cart']])

  // An order without a received address falls back to the surface's own confirmation.
  r = make()
  await r.flow.handle({ kind: 'done', order: { id: '9' } })
  assert.deepEqual(r.rec.log.slice(-1), [['done', '9']])
})

test('a pending hosted return uses protected resume once and observes on later polls', async () => {
  const calls = []
  const open = {status:200,body:{data:{state:'order',order:{status:'pending'}}}}
  const pending = {status:200,body:{data:{payment:{status:'pending'},order:{}}}}
  const paid = {status:200,body:{data:{payment:{status:'success'},order:{number:'7'}}}}
  const ops = {status:async()=>{calls.push('status');return open}, resume:async()=>{calls.push('resume');return pending}, complete:async()=>{calls.push('observe');return paid}, pollOutcome:M.pollOutcome}
  const rec=recordingSurface()
  const flow=P.flow({t:k=>k,components:{},ops,pending:{get:()=>true,set(){}},surface:rec.surface,cartURL:'/cart/',wait:async()=>{}})
  await flow.poll()
  assert.deepEqual(calls,['status','resume','status','observe'])
})

// A fake checkout API for the payment element: records calls, answers from the given checkout states.
function fakeAPI(states) {
  const calls = []
  let i = 0
  const api = async (method, path, body) => {
    calls.push({ method, path, body: body === undefined ? undefined : JSON.parse(JSON.stringify(body)) })
    if (method === 'POST' && path === 'checkout') return { status: 200, body: { data: { order: { id: '41' }, payment: { status: 'success' } } } }
    const data = states[Math.min(i++, states.length - 1)]
    return { status: 200, body: { data } }
  }
  return { api, calls }
}
const session = (total) => ({ cart: { total, currency: 'USD', currency_decimals: 2 }, needs_shipping: true, payment_methods: ['merqa_test'],
  billing_address: { first_name: 'Saved', email: 'saved@example.test', country: 'US' }, shipping_address: { first_name: 'Saved', country: 'US' } })

test('payment element submits the theme details with the shown total', async () => {
  const details = {
    billing_address: { first_name: 'Ada', email: 'ada@example.test', country: 'GB', postcode: 'N1 9GU' },
    shipping_address: { first_name: 'Ada', country: 'GB', postcode: 'N1 9GU' },
    additional_fields: { 'x/gift': 'wrap' }, customer_note: '  Leave at the door  ',
  }
  let collected = null
  const { api, calls } = fakeAPI([session(3132)])
  const sent = await P.submitOrder({ api, shown: 3132, details, method: 'merqa_test', collect: async (billing) => { collected = billing; return [{ key: 'merqa_test_card_number', value: '1' }] } })
  assert.equal(sent.kind, 'sent')
  // The theme's addresses are saved first, so Woo prices the order the shopper sees.
  assert.deepEqual(calls.map((c) => c.method + ' ' + c.path), ['PUT checkout/customer', 'POST checkout'])
  assert.deepEqual(calls[0].body, { billing_address: details.billing_address, shipping_address: details.shipping_address })
  assert.deepEqual(collected, details.billing_address)
  assert.deepEqual(calls[1].body, { billing_address: details.billing_address, shipping_address: details.shipping_address, payment_method: 'merqa_test', expected_total: 3132,
    payment_data: [{ key: 'merqa_test_card_number', value: '1' }], additional_fields: { 'x/gift': 'wrap' }, customer_note: 'Leave at the door' })

  // Without details the session's saved addresses are the order's.
  const plain = fakeAPI([session(3132)])
  await P.submitOrder({ api: plain.api, shown: 3132, details: null, method: 'cod' })
  assert.deepEqual(plain.calls.map((c) => c.method + ' ' + c.path), ['GET checkout', 'POST checkout'])
  assert.deepEqual(plain.calls[1].body, { billing_address: session(0).billing_address, shipping_address: session(0).shipping_address, payment_method: 'cod', expected_total: 3132 })
  // A store that ships nothing gets no shipping address.
  const digital = fakeAPI([{ ...session(500), needs_shipping: false }])
  await P.submitOrder({ api: digital.api, shown: 500, details: null, method: 'cod' })
  assert.equal(digital.calls[1].body.shipping_address, undefined)
})

test('payment element stops when the total moved before paying', async () => {
  let collected = false
  const { api, calls } = fakeAPI([session(3532)])
  const sent = await P.submitOrder({ api, shown: 3132, details: { shipping_address: { country: 'CA' } }, method: 'merqa_test', collect: async () => { collected = true; return [] } })
  assert.equal(sent.kind, 'moved')
  assert.equal(sent.checkout.cart.total, 3532)
  assert.equal(collected, false)
  assert.deepEqual(calls.map((c) => c.method + ' ' + c.path), ['PUT checkout/customer'])
  // A failed save submits nothing either.
  const down = async (method, path) => { calls.push({ method, path }); return { status: 503, body: { error: { code: 'checkout_unavailable', message: 'Down' } } } }
  assert.equal((await P.submitOrder({ api: down, shown: 3132, details: null, method: 'cod' })).kind, 'unsaved')
  assert.ok(!calls.some((c) => c.method === 'POST'))
})

test('cooldown and challenge never resubmit a payment on their own', async () => {
  // A refused payment (payment protection) waits: the outcome carries the bounded wait from the answer.
  const limited = (retry) => ({ error: { code: 'payment_rate_limited', message: 'Too many payment attempts. Wait a moment and try again.', details: [{ field: 'payment', message: 'x', details: { retry_after: retry } }] } })
  assert.deepEqual(M.outcome(429, limited(540)), { kind: 'cooldown', message: 'Too many payment attempts. Wait a moment and try again.', seconds: 540 })
  assert.equal(M.outcome(429, limited(99999)).seconds, 3600)
  assert.equal(M.outcome(429, limited('soon')).seconds, 60)
  assert.equal(M.outcome(429, { error: { code: 'payment_rate_limited', message: 'm' } }).seconds, 60)
  assert.equal(M.outcome(403, { error: { code: 'payment_challenge_required', message: 'm' } }).kind, 'retry')
  assert.equal(M.outcome(503, { error: { code: 'payment_admission_unavailable', message: 'm' } }).kind, 'retry')

  // The flow keeps the form, says when the shopper can pay again (at most once a minute), and only says so at
  // the end: it never submits, completes or polls by itself.
  const t = (key, vars) => key + (vars ? ':' + JSON.stringify(vars) : '')
  const rec = recordingSurface(), marker = { on: true, get() { return this.on }, set(on) { this.on = on } }
  const calls = []
  const ops = { complete: async () => { calls.push('complete') }, status: async () => { calls.push('status') }, pollOutcome: M.pollOutcome }
  let clock = 0
  const timers = []
  const flow = P.flow({ t, components: {}, ops, pending: marker, surface: rec.surface, cartURL: '/cart/', navigate: () => calls.push('navigate'), wait: async () => {},
    now: () => clock, later: (fn, ms) => timers.push([clock + ms, fn]) })
  await flow.handle({ kind: 'cooldown', message: 'm', seconds: 130 })
  const run = () => { timers.sort((a, b) => a[0] - b[0]); const [at, fn] = timers.shift(); clock = at; fn() }
  while (timers.length) run()
  const said = rec.log.filter((e) => e[0] === 'say').map((e) => e[1] + '|' + e[2])
  assert.deepEqual(said, ['cooldown:{"time":"3 min"}|error', 'cooldown:{"time":"2 min"}|error', 'cooldown:{"time":"1 min"}|error', 'cooldown_over|info'])
  assert.deepEqual(rec.log.filter((e) => e[0] === 'busy'), [['busy', false]])
  assert.equal(marker.on, false)
  assert.deepEqual(calls, [])
  assert.equal(rec.log.some((e) => e[0] === 'retry'), false)

  // A new cooldown replaces the old countdown instead of running two.
  timers.length = 0
  await flow.handle({ kind: 'cooldown', message: 'm', seconds: 30 })
  await flow.handle({ kind: 'cooldown', message: 'm', seconds: 30 })
  while (timers.length) run()
  assert.equal(rec.log.filter((e) => e[0] === 'say' && e[1] === 'cooldown_over').length, 2)

  // During an attack the Bridge asks for the invisible check: the API resends the same submit once with a
  // fresh token; a second refusal, or no check on the page, goes back to the page unchanged.
  const { makeApi } = await import('../api')
  const sent = []
  const answers = [{ status: 403, body: { error: { code: 'payment_challenge_required', message: 'Complete the security check to pay.' } } }, { status: 200, body: { data: { ok: true } } }]
  globalThis.fetch = async (url, init) => { sent.push([init.method, url, init.headers['X-Merqa-Turnstile-Token'] || '', init.body]); const a = answers.shift(); return new Response(JSON.stringify(a.body), { status: a.status, headers: { 'Content-Type': 'application/json' } }) }
  globalThis.window = { MerqaTurnstile: async () => 'token-1' }
  const api = makeApi({ market: 'us' })
  const res = await api('POST', 'checkout', { payment_method: 'merqa_stripe' })
  assert.equal(res.status, 200)
  assert.deepEqual(sent.map((s) => s[2]), ['', 'token-1'])
  assert.equal(sent[0][3], sent[1][3])
  sent.length = 0
  answers.push({ status: 403, body: { error: { code: 'payment_challenge_required', message: 'm' } } }, { status: 403, body: { error: { code: 'payment_challenge_required', message: 'm' } } })
  assert.equal((await api('POST', 'orders/pay', {})).status, 403)
  assert.equal(sent.length, 2)
  sent.length = 0
  globalThis.window = {}
  answers.push({ status: 403, body: { error: { code: 'payment_challenge_required', message: 'm' } } })
  assert.equal((await api('POST', 'checkout', {})).status, 403)
  assert.equal(sent.length, 1)
  sent.length = 0
  globalThis.window = { MerqaTurnstile: async () => 'resume-proof' }
  answers.push({ status: 403, body: { error: { code: 'payment_challenge_required', message: 'm' } } }, { status: 200, body: { data: { ok: true } } })
  assert.equal((await api('POST', 'checkout/payment/resume', {key:'original'})).status, 200)
  assert.deepEqual(sent.map(s => s[2]), ['', 'resume-proof'])
  assert.equal(sent[0][3], sent[1][3])
  // Reads and completion are never retried with a challenge.
  sent.length = 0
  globalThis.window = { MerqaTurnstile: async () => 'token-2' }
  answers.push({ status: 403, body: { error: { code: 'payment_challenge_required', message: 'm' } } })
  await api('POST', 'checkout/payment', {})
  assert.equal(sent.length, 1)
  delete globalThis.window
})

// sessionStorage as the pending marker uses it: it outlives the trip to a provider's page.
function memoryStorage() {
  const m = new Map()
  return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => { m.set(k, String(v)) }, removeItem: (k) => { m.delete(k) } }
}

test('back from the provider page unpaid, the shopper is told the payment was not completed, not that the store is unreachable', async () => {
  const t = (key) => key
  const storage = memoryStorage()
  // One page load: a fresh flow over the same session storage.
  const page = (ops) => {
    const rec = recordingSurface(), went = []
    const pending = P.pendingMarker('merqa-co-pending', false, storage)
    const flow = P.flow({ t, components: {}, ops: { pollOutcome: M.pollOutcome, ...ops }, pending, surface: rec.surface, cartURL: '/cart/', navigate: (url) => went.push(url), wait: async () => {} })
    return { flow, rec, went, pending }
  }
  const said = (rec) => rec.log.filter((e) => e[0] === 'say' && e[1] !== 'processing')
  const unlocked = (rec) => rec.log.filter((e) => e[0] === 'busy').at(-1)?.[1] === false
  const klarna = 'https://pm-redirects.stripe.com/authorize/acct_1Test/pa_nonce_Test'
  const open = { status: 200, body: { data: { state: 'order', order: { id: '7', status: 'pending' } } } }
  const failed = { status: 200, body: { data: { state: 'order', order: { id: '7', status: 'failed' } } } }
  // Bridge retired the canceled intent, which carries no reason; the Storefront answers its generic one.
  const declined = { status: 402, body: { error: { code: 'payment_failed', message: 'Your payment was declined.' } } }
  const unasked = async () => { throw new Error('completion must not be asked') }
  // The submit answered with Stripe's redirect (Klarna): the page leaves for the provider.
  const leave = async () => {
    const p = page({ status: unasked, complete: unasked })
    p.pending.set(true)
    await p.flow.handle({ kind: 'redirect', url: klarna }, true)
    assert.deepEqual(p.went, [klarna])
  }

  // Cancelled at Klarna; the webhook failed the order before the page asked (demo, 2026-11-28 11:37 UTC).
  await leave()
  let back = page({ status: async () => failed, complete: unasked })
  assert.equal(back.pending.get(), true)
  await back.flow.poll()
  assert.deepEqual(said(back.rec), [['say', 'payment_retry', 'info', '']])
  assert.ok(unlocked(back.rec))
  assert.equal(back.pending.get(), false)

  // The page asked first: completion retires the intent and answers payment_failed.
  await leave()
  back = page({ status: async () => open, complete: async () => declined })
  await back.flow.poll()
  assert.deepEqual(said(back.rec), [['say', 'payment_retry', 'info', '']])
  assert.ok(unlocked(back.rec))

  // The same on the pay page, whose status says the order can still be paid.
  await leave()
  back = page({ status: async () => ({ status: 200, body: { data: { state: 'pay' } } }), complete: async () => declined, pollOutcome: M.payPollOutcome })
  await back.flow.poll()
  assert.deepEqual(said(back.rec), [['say', 'payment_retry', 'info', '']])

  // No answer is not an answer: the page keeps asking and never invents a failure.
  await leave()
  const answers = [{ status: 0, body: null }, { status: 503, body: { error: { code: 'checkout_unavailable', message: '' } } }, failed]
  back = page({ status: async () => answers.shift(), complete: unasked })
  await back.flow.poll()
  assert.deepEqual(said(back.rec), [['say', 'payment_retry', 'info', '']])

  // Without a trip away (a reload or lost answer), a failed order is still not a connection problem...
  storage.setItem('merqa-co-pending', '1')
  back = page({ status: async () => failed, complete: unasked })
  await back.flow.poll()
  assert.deepEqual(said(back.rec), [['say', 'payment_retry', 'info', '']])
  // ...a card the provider declined keeps its reason, as an error with a retry...
  storage.setItem('merqa-co-pending', '1')
  back = page({ status: async () => open, complete: async () => ({ status: 402, body: { error: { code: 'payment_failed', message: 'Your card was declined.' } } }) })
  await back.flow.poll()
  assert.deepEqual(said(back.rec), [['say', 'Your card was declined.', 'error', 'retry']])
  // ...and a failure with nothing to say still reports the connection problem.
  back = page({ status: unasked, complete: unasked })
  await back.flow.handle({ kind: 'retry' })
  assert.deepEqual(said(back.rec), [['say', 'network', 'error', 'retry']])
})

test('the pending marker remembers a trip to the provider page and reads older markers', () => {
  const storage = memoryStorage()
  const marker = P.pendingMarker('k', false, storage)
  marker.set(true)
  assert.deepEqual([marker.get(), marker.away()], [true, false])
  marker.set('away')
  assert.deepEqual([marker.get(), marker.away()], [true, true])
  // A new page load reads it back; a marker written by an older bundle ('1') is a plain pending one.
  assert.deepEqual([P.pendingMarker('k', false, storage).get(), P.pendingMarker('k', false, storage).away()], [true, true])
  storage.setItem('k', '1')
  assert.deepEqual([marker.get(), marker.away()], [true, false])
  marker.set(false)
  assert.deepEqual([marker.get(), marker.away(), storage.getItem('k')], [false, false, null])
  // The editor's preview keeps it in memory only.
  const preview = P.pendingMarker('k', true, storage)
  preview.set('away')
  assert.deepEqual([preview.get(), preview.away(), storage.getItem('k')], [true, true, null])
})

test('a changed market button requires another press before collecting payment', async () => {
  const { api, calls } = fakeAPI([{ ...session(3132), order_button_label: 'zahlungspflichtig bestellen' }])
  const sent = await P.submitOrder({ api, shown: 3132, shownLabel: 'Kaufen', details: null, method: 'cod',
    collect: async () => { throw new Error('unexpected collection') } })
  assert.equal(sent.kind, 'moved')
  assert.deepEqual(calls.map(c => c.method), ['GET'])
})

test('the theme payment element submits only explicitly checked proofs', async () => {
  const { api, calls } = fakeAPI([session(3132)])
  await P.submitOrder({api, shown: 3132, details: {accepted_acknowledgements: ['checked-proof']}, method: 'cod'})
  assert.deepEqual(calls[1].body.accepted_acknowledgements, ['checked-proof'])
})

test('an unfinished bank page leaves the form usable with a way back to the bank', async () => {
  const t = (key) => key
  const bankURL = 'https://pm-redirects.stripe.com/fixture'
  const rec = recordingSurface(), went = []
  const marker = { on: 'away', get() { return Boolean(this.on) }, away() { return this.on === 'away' }, set(on) { this.on = on } }
  const flow = P.flow({ t, components: {}, pending: marker, surface: rec.surface, cartURL: '/cart/', navigate: (url) => went.push(url), wait: async () => {},
    ops: {
      status: async () => ({ status: 200, body: { data: { state: 'order', order: { status: 'pending' } } } }),
      complete: async () => ({ status: 200, body: { data: { order: { id: '7' }, payment: { status: 'pending', next_action: { type: 'redirect', provider: 'stripe', data: { url: bankURL } } } } } }),
      pollOutcome: M.pollOutcome,
    } })
  let back
  rec.surface.say = (message, kind, action) => { rec.log.push(['say', message, kind, action ? action.text : '']); if (action) back = action }
  await flow.poll()
  // The server says the bank page is still open: no guess, no lock. The shopper can return to the bank or pay another way.
  assert.deepEqual(rec.log.filter((e) => e[0] !== 'pending').slice(-2), [['busy', false], ['say', 'bank_unfinished', 'info', 'bank_return']])
  assert.equal(marker.on, false)
  assert.deepEqual(went, [])
  // Going back marks the trip again, so the next return is checked as well.
  back.run()
  assert.deepEqual([went, marker.on], [[bankURL], 'away'])
})

test('a bank trip marker reaches a new tab for a limited time', () => {
  let clock = 1_000_000
  const shared = memoryStorage()
  const first = P.pendingMarker('k', false, memoryStorage(), shared, () => clock)
  first.set('away')
  // A bank app opens the return in a new tab: its own session storage is empty, the shared one still knows.
  const tab = () => P.pendingMarker('k', false, memoryStorage(), shared, () => clock)
  assert.deepEqual([tab().get(), tab().away()], [true, true])
  clock += 2 * 60 * 60 * 1000 + 1
  assert.deepEqual([tab().get(), tab().away()], [false, false])
  // A plain submit is never shared, and a settled one clears both.
  clock = 1_000_000
  first.set(true)
  assert.deepEqual([tab().get(), shared.getItem('k')], [false, null])
  first.set('away')
  first.set(false)
  assert.deepEqual([tab().get(), shared.getItem('k')], [false, null])
  // Previews share nothing.
  P.pendingMarker('k', true, memoryStorage(), shared, () => clock).set('away')
  assert.equal(shared.getItem('k'), null)
})

test('a stale acknowledgement re-reads checkout and asks for the boxes again', async () => {
  const t = (key) => key
  const rec = recordingSurface()
  const cleared = []
  rec.surface.terms = (message) => cleared.push(message)
  const marker = { on: true, get() { return this.on }, set(on) { this.on = on } }
  const flow = P.flow({ t, components: {}, pending: marker, surface: rec.surface, cartURL: '/cart/', navigate: () => {}, wait: async () => {},
    ops: { status: async () => { throw new Error('no poll') }, complete: async () => { throw new Error('no completion') }, pollOutcome: M.pollOutcome } })
  await flow.handle(M.outcome(422, { error: { code: 'acknowledgement_required', message: 'Current acknowledgements are required.' } }), true)
  assert.deepEqual(rec.log.map((e) => e[0]), ['refresh', 'busy'])
  assert.deepEqual(cleared, ['terms_updated'])
  assert.equal(marker.on, false)
  // A surface without its own place for it says it in its message area.
  const plain = recordingSurface()
  const again = P.flow({ t, components: {}, pending: { get: () => false, set() {} }, surface: plain.surface, cartURL: '/cart/', ops: {} })
  await again.handle({ kind: 'terms', message: '' })
  assert.deepEqual(plain.log.slice(-1), [['say', 'terms_updated', 'info', '']])
})

test('an unchecked required box stops the submit before payment data is collected', async () => {
  const boxes = [{ id: 'terms', required: true, text: 'AGB', links: [], proof: 'p1' }, { id: 'news', required: false, text: 'News', links: [], proof: 'p2' }]
  const { api, calls } = fakeAPI([{ ...session(3132), acknowledgements: boxes }])
  const sent = await P.submitOrder({ api, shown: 3132, details: null, method: 'cod', acknowledged: ['p2'], collect: async () => { throw new Error('unexpected collection') } })
  assert.equal(sent.kind, 'unaccepted')
  assert.deepEqual(sent.missing, ['terms'])
  assert.deepEqual(calls.map((c) => c.method), ['GET'])
  // Checked, the element sends its own boxes' proofs (a theme's list is ignored while the element draws the boxes).
  const ok = fakeAPI([{ ...session(3132), acknowledgements: boxes }])
  await P.submitOrder({ api: ok.api, shown: 3132, details: { accepted_acknowledgements: ['p2'] }, method: 'cod', acknowledged: ['p1', 'stale'] })
  assert.deepEqual(ok.calls[1].body.accepted_acknowledgements, ['p1'])
})

test('blik waits for approval in the banking app', async () => {
  const t = (key) => key
  const approve = { type: 'approve', provider: 'stripe', data: { seconds: '60' } }
  const submitted = { data: { order: { id: '7' }, payment: { status: 'pending', next_action: approve } } }
  const waiting = { status: 200, body: submitted }
  const paid = { status: 200, body: { data: { order: { id: '7', received_url: '/checkouts/thank-you?key=wc_order_a' }, payment: { status: 'success' } } } }
  const codeDeclined = { status: 402, body: { error: { code: 'payment_code_declined', message: 'The BLIK payment was not approved.' } } }
  const declined = { status: 402, body: { error: { code: 'payment_failed', message: 'Your payment was declined.' } } }
  const open = { status: 200, body: { data: { state: 'order', order: { id: '7', status: 'pending' } } } }
  const failed = { status: 200, body: { data: { state: 'order', order: { id: '7', status: 'failed' } } } }
  const run = async (answers, { outcome = M.outcome(200, submitted), status = async () => open, reload = false } = {}) => {
    let clock = 0
    const rec = recordingSurface(), went = [], failures = []
    const marker = { on: reload ? true : false, get() { return Boolean(this.on) }, away() { return this.on === 'away' }, set(on) { this.on = on } }
    // The Stripe component words a refused code itself (and clears its field); it knows a code was in flight after a reload.
    const components = { stripe: { failure: () => (failures.push(1), 'blik_failed'), awaitingCode: () => reload } }
    const flow = P.flow({ t, components, pending: marker, surface: rec.surface, cartURL: '/cart/', navigate: (url) => went.push(url),
      wait: async (ms) => { clock += ms }, now: () => clock,
      ops: { status, complete: async () => answers.shift() ?? waiting, pollOutcome: M.pollOutcome } })
    if (reload) await flow.poll()
    else await flow.handle(outcome, true)
    return { rec, went, marker, clock, failures, said: rec.log.filter((e) => e[0] === 'say') }
  }
  // Approved in the app after a few checks: the receipt, with the waiting line shown until then.
  let r = await run([waiting, waiting, paid])
  assert.deepEqual(r.said[0], ['say', 'blik_approve', 'info', ''])
  assert.deepEqual(r.went, ['/checkouts/thank-you?key=wc_order_a'])
  assert.equal(r.marker.on, false)
  // Stripe refused the code (declined in the app, timed out): the form is usable and asks for a new code in its own words.
  r = await run([waiting, codeDeclined])
  assert.deepEqual(r.said.at(-1), ['say', 'blik_failed', 'error', 'retry'])
  assert.deepEqual(r.rec.log.filter((e) => e[0] === 'busy').at(-1), ['busy', false])
  assert.equal(r.failures.length, 1)
  // A failure that is not the code's keeps the store's words, and the code field is left alone.
  r = await run([waiting, declined])
  assert.deepEqual(r.said.at(-1), ['say', 'payment_declined', 'error', 'retry'])
  assert.equal(r.failures.length, 0)
  // No verdict within Stripe's time and a margin: the status check stays one press away; nothing is paid again.
  r = await run([])
  assert.deepEqual(r.said.at(-1), ['say', 'still_processing', 'info', 'check_status'])
  assert.ok(r.clock >= 90000 && r.clock < 100000)
  // The submit's own answer: a refused code gets the code's words, anything else ("unavailable for this order") its own.
  r = await run([], { outcome: M.outcome(402, codeDeclined.body) })
  assert.deepEqual(r.said.at(-1), ['say', 'blik_failed', 'error', 'retry'])
  r = await run([], { outcome: M.outcome(402, { error: { code: 'payment_failed', message: 'This payment method is unavailable for this order. Choose another method.' } }) })
  assert.deepEqual(r.said.at(-1), ['say', 'mollie_unavailable_order', 'error', 'retry'])
  assert.equal(r.failures.length, 0)
  // A reload while the banking app decides: the server's approve step resumes the wait, and a refused code reads the same.
  r = await run([waiting, codeDeclined], { reload: true })
  assert.deepEqual(r.said.map((e) => e[1]).filter((m) => m !== 'processing')[0], 'blik_approve')
  assert.deepEqual(r.said.at(-1), ['say', 'blik_failed', 'error', 'retry'])
  // ...and when the order already failed before the page asked, the store says why.
  r = await run([codeDeclined], { reload: true, status: async () => failed })
  assert.deepEqual(r.said.at(-1), ['say', 'blik_failed', 'error', 'retry'])
})

test("the Storefront's English refusals read in the shopper's language, and a result clears the tab's BLIK state", async () => {
  const t = (key) => 'T:' + key
  let settled = 0
  const rec = recordingSurface(), went = []
  const marker = { on: false, get() { return Boolean(this.on) }, away() { return this.on === 'away' }, set(on) { this.on = on } }
  const components = { stripe: { settled: () => settled++ } }
  const flow = P.flow({ t, components, pending: marker, surface: rec.surface, cartURL: '/cart/', navigate: (url) => went.push(url), wait: async () => {},
    ops: { status: async () => ({ status: 200, body: { data: { state: 'order', order: { status: 'pending' } } } }), complete: async () => ({ status: 402, body: { error: { code: 'payment_failed', message: 'The payment did not complete.' } } }), pollOutcome: M.pollOutcome } })
  await flow.handle(M.outcome(402, { error: { code: 'payment_failed', message: 'Your payment was declined.' } }), true)
  assert.deepEqual(rec.log.filter((e) => e[0] === 'say').at(-1), ['say', 'T:payment_declined', 'error', 'T:retry'])
  await flow.poll()
  assert.deepEqual(rec.log.filter((e) => e[0] === 'say').at(-1), ['say', 'T:payment_not_completed', 'error', 'T:retry'])
  await flow.handle({ kind: 'done', order: { id: '9' } })
  assert.ok(settled >= 3)
})

test("a shopper back from Mollie lands on the server's answer", async () => {
  const t = (key) => 'T:' + key
  const mollieURL = 'https://www.mollie.com/checkout/select-method/7UhSN1zuXS'
  const back = (complete, status = { status: 200, body: { data: { state: 'order', order: { id: '7', status: 'pending' } } } }) => {
    const rec = recordingSurface(), went = []
    const marker = { on: 'away', get() { return Boolean(this.on) }, away() { return this.on === 'away' }, set(on) { this.on = on } }
    const flow = P.flow({ t, components: {}, pending: marker, surface: rec.surface, cartURL: '/cart/', navigate: (url) => went.push(url), wait: async () => {},
      ops: { status: async () => status, complete: async () => complete, pollOutcome: M.pollOutcome } })
    return { flow, rec, went, marker, said: () => rec.log.filter((e) => e[0] === 'say' && e[1] !== 'T:processing') }
  }
  const order = { id: '7', received_url: '/checkouts/thank-you?key=wc_order_a' }
  // Paid at the bank: the receipt.
  let r = back({ status: 200, body: { data: { order, payment: { status: 'success' } } } })
  await r.flow.poll()
  assert.deepEqual(r.went, [order.received_url])
  // A bank transfer waits for the money: the receipt shows how to pay.
  r = back({ status: 200, body: { data: { order, payment: { status: 'awaiting_payment' } } } })
  await r.flow.poll()
  assert.deepEqual(r.went, [order.received_url])
  // Canceled or failed at Mollie: nothing is blamed, the form is usable again.
  r = back({ status: 402, body: { error: { code: 'payment_failed', message: 'Your payment was declined.' } } })
  await r.flow.poll()
  assert.deepEqual(r.said(), [['say', 'T:payment_retry', 'info', '']])
  // Back without finishing: Mollie's page stays one press away, the form is usable.
  r = back({ status: 200, body: { data: { order, payment: { status: 'pending', next_action: { type: 'redirect', provider: 'mollie', data: { url: mollieURL } } } } } })
  await r.flow.poll()
  assert.deepEqual(r.said(), [['say', 'T:bank_unfinished', 'info', 'T:bank_return']])
  assert.equal(r.marker.on, false)
  // A refusal on submit reads in the shopper's language; another provider's message is shown as sent.
  r = back(null)
  await r.flow.handle(M.outcome(402, { error: { code: 'payment_failed', message: 'This payment method is unavailable for this order. Choose another method.' } }))
  assert.deepEqual(r.said(), [['say', 'T:mollie_unavailable_order', 'error', 'T:retry']])
  r = back(null)
  await r.flow.handle(M.outcome(402, { error: { code: 'payment_failed', message: 'Your card was declined.' } }))
  assert.deepEqual(r.said(), [['say', 'Your card was declined.', 'error', 'T:retry']])
})

test('a submit refused for its pickup point reopens the picker', async () => {
  // Bridge refused before any order or stock hold: no poll, no retry button; the page reopens the picker.
  assert.deepEqual(M.outcome(409, { error: { code: 'pickup_point_required', message: 'Choose the pickup point again.' } }), { kind: 'pickup', message: 'Choose the pickup point again.', reason: 'again' })
  const t = (key) => key
  const rec = recordingSurface()
  const marker = { on: true, get() { return this.on }, set(on) { this.on = on } }
  rec.surface.pickup = () => rec.log.push(['pickup'])
  const flow = P.flow({ t, components: {}, ops: { complete: async () => { throw new Error('no completion') }, status: async () => { throw new Error('no status') }, pollOutcome: M.pollOutcome }, pending: marker, surface: rec.surface, cartURL: '/cart/', wait: async () => {} })
  await flow.handle(M.outcome(409, { error: { code: 'pickup_point_required', message: 'm' } }), true)
  assert.equal(marker.on, false)
  assert.deepEqual(rec.log, [['refresh'], ['busy', false], ['pickup']])
  // A surface without a picker (the theme's element) says it in words.
  const plain = recordingSurface()
  const flow2 = P.flow({ t, components: {}, ops: { pollOutcome: M.pollOutcome }, pending: { get: () => true, set() {} }, surface: plain.surface, cartURL: '/cart/', wait: async () => {} })
  await flow2.handle({ kind: 'pickup', message: '' }, true)
  assert.deepEqual(plain.log.at(-1), ['say', 'pickup_again', 'error', ''])
})

test('a reload that already said what changed about the pickup point adds no banner', async () => {
  const t = (key) => key
  const rec = recordingSurface()
  rec.surface.refresh = async () => { rec.log.push(['refresh']); return true }
  const flow = P.flow({ t, components: {}, ops: { pollOutcome: M.pollOutcome }, pending: { get: () => true, set() {} }, surface: rec.surface, cartURL: '/cart/', wait: async () => {} })
  await flow.handle(M.outcome(409, { error: { code: 'cart_changed', message: 'Your cart changed.' } }), true)
  assert.deepEqual(rec.log, [['refresh'], ['busy', false]])
  // Otherwise the store's words and the way back to the cart, as before.
  const plain = recordingSurface()
  const flow2 = P.flow({ t, components: {}, ops: { pollOutcome: M.pollOutcome }, pending: { get: () => true, set() {} }, surface: plain.surface, cartURL: '/cart/', wait: async () => {} })
  await flow2.handle(M.outcome(409, { error: { code: 'cart_changed', message: 'Your cart changed.' } }), true)
  assert.deepEqual(plain.log.at(-1), ['say', 'Your cart changed.', 'error', 'back_to_cart'])
})
