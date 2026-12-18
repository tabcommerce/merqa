import { expect, test, vi } from 'vitest'
import { purchaseSelection, finishPayment, planQuery, purchaseSubtotal, realSaving, quoteChanges, purchaseMoney, zoneName, subscribed, savedAddress, subscriptionHref, restoredOutcome, type Quote } from './model'
import { translator } from '../strings'
import { purchaseStrings } from './strings'
import type { Answer, Api } from '../types'

const plan = '33e15bae-7acc-401d-b803-acd73d2c9cf0'
const query = 'purchase_plan=' + plan + '&quantity=2&product_id=24'
test('a purchase URL is a single SKU selection, never a cart mutation', () => {
  expect(purchaseSelection(new URLSearchParams(query))).toEqual({ plan_id: plan, quantity: 2, product_id: 24 })
  for (const bad of [query + '&quantity=1', query.replace('=2&', '=0&'), query.replace('=2&', '=1000&'), query.replace(plan, 'broken'), '']) {
    expect(purchaseSelection(new URLSearchParams(bad))).toBeNull()
  }
})

const order = { number: '1005' }
const action = { provider: 'stripe', type: 'confirm', data: { client_secret: 'sample' } }
const pending = { status: 200, body: { data: { order, payment: { status: 'pending', next_action: action } } } }
const paid = { status: 200, body: { data: { order, payment: { status: 'success' } } } }
const list = (status: string, number = order.number) => ({ status: 200, body: { data: { contracts: [{ id: 'abc', orders: [number], status, first_paid: status === 'active', block_reason: '' }] } } })

test('authenticate and continue only the original order, then confirm renewal permission separately', async () => {
  const api = vi.fn<() => Promise<Answer>>().mockResolvedValueOnce(list('pending')).mockResolvedValueOnce(paid).mockResolvedValueOnce(list('active'))
  const authenticate = vi.fn(async () => {})
  expect(await finishPayment(api, pending, authenticate)).toEqual({ state: 'active', number: '1005' })
  expect(authenticate).toHaveBeenCalledExactlyOnceWith(action)
  expect(api.mock.calls).toEqual([['GET', 'account/purchase-contracts'], ['POST', 'account/purchase-contracts/abc/payment', { order_number: '1005' }], ['GET', 'account/purchase-contracts']])
})

test('a paid order alone does not imply an active contract', async () => {
  expect(await finishPayment(async () => list('paused'), paid, vi.fn())).toEqual({ state: 'paid', number: '1005' })
})

test('an unrelated order cannot authorize a challenge or a payment', async () => {
  const api = vi.fn(async () => list('active', '1006'))
  const authenticate = vi.fn()
  expect((await finishPayment(api, pending, authenticate)).state).toBe('pending')
  expect(authenticate).not.toHaveBeenCalled()
  expect(api).toHaveBeenCalledOnce()
})

test('a failed or unknown submission never triggers another charge', async () => {
  const api = vi.fn()
  for (const [status, state] of [[0, 'unknown'], [500, 'unknown'], [402, 'declined'], [409, 'unknown']] as const) {
    expect((await finishPayment(api, { status, body: null }, vi.fn())).state).toBe(state)
  }
  expect(api).not.toHaveBeenCalled()
})


test('an active contract that is blocked or still awaiting payment cannot confirm deliveries', async () => {
  for (const patch of [{ block_reason: 'payment_declined' }, { first_paid: false }]) {
    const response = list('active')
    Object.assign(response.body.data.contracts[0]!, patch)
    expect((await finishPayment(async () => response, paid, vi.fn())).state).toBe('paid')
  }
})

test('cancelled bank authentication is left with the original order', async () => {
  const api = vi.fn(async () => list('pending'))
  const result = await finishPayment(api, pending, async () => { throw new Error('cancelled') })
  expect(result).toEqual({ state: 'verify', number: '1005' })
  expect(api).toHaveBeenCalledOnce()
})

test('request quantity breaks for the selected product and display only the server subtotal', () => {
  const selection = purchaseSelection(new URLSearchParams(query))!
  expect(planQuery(selection)).toBe('purchase-plans?product_id=24&quantity=2')
  const preview = { unit: 700, subtotal: 1375, currency: 'USD' }
  expect(purchaseSubtotal(preview)).toBe(1375)
  expect(purchaseSubtotal(preview, { unit: 700, currency: 'USD' })).toBe(1375)
  expect(purchaseSubtotal(preview, { unit: 800, currency: 'USD' })).toBeNull()
  expect(purchaseSubtotal(preview, { unit: 700, currency: 'EUR' })).toBeNull()
})

const contract = '7d0c6f0e-52a1-4b0e-9d4e-0f3f3a1b2c3d'
const declined = (id: unknown = contract) => ({ status: 402, body: { error: { code: 'payment_failed', details: [{ field: 'payment', message: 'Declined', details: { contract_id: id } }] } } })
const held = (patch: Record<string, unknown> = {}) => ({ status: 200, body: { data: { contracts: [
  { id: 'aaaaaaaa-0000-4000-8000-000000000001', orders: ['1001'], status: 'paused', first_paid: true, block_reason: 'payment_declined', retry_order: '1001' },
  { id: contract, orders: ['1005'], status: 'paused', first_paid: false, block_reason: 'payment_declined', retry_order: '1005', ...patch },
] } } })

test('a declined first payment leads to its own subscription only when the store names it and allows a retry', async () => {
  const api = vi.fn(async () => held())
  expect(await finishPayment(api, declined(), vi.fn())).toEqual({ state: 'declined', contract, retry: true })
  // One read of the signed-in customer's subscriptions. Nothing is charged or continued from this page.
  expect(api.mock.calls).toEqual([['GET', 'account/purchase-contracts']])
})

test('a declined payment without an exact, retryable subscription keeps the safe way out', async () => {
  const authenticate = vi.fn()
  const cases: [Answer, Answer | Error][] = [
    [declined(), held({ retry_order: '' })],
    [declined(), held({ id: 'aaaaaaaa-0000-4000-8000-000000000002' })],
    [declined(), { status: 401, body: null }],
    [declined(), { status: 0, body: null }],
    [declined(), new Error('offline')],
    [declined('newest'), held()],
    [declined(null), held()],
    [{ status: 402, body: { error: { details: [{ field: 'card', details: { contract_id: contract } }] } } }, held()],
    [{ status: 402, body: { error: { details: 'payment' } } }, held()],
  ]
  for (const [answer, list] of cases) {
    const api = vi.fn<Api>(async () => { if (list instanceof Error) throw list; return list })
    expect(await finishPayment(api, answer, authenticate)).toEqual({ state: 'declined' })
    expect(api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
  }
  expect(authenticate).not.toHaveBeenCalled()
})

test('a decline after bank verification is matched by its exact order number', async () => {
  const waiting = { status: 200, body: { data: { contracts: [{ id: contract, orders: ['1005'], status: 'pending', first_paid: false, block_reason: '', retry_order: '' }] } } }
  const refused = { status: 402, body: null }
  const api = vi.fn<Api>().mockResolvedValueOnce(waiting).mockResolvedValueOnce(refused).mockResolvedValueOnce(held())
  expect(await finishPayment(api, pending, vi.fn(async () => {}))).toEqual({ state: 'declined', number: '1005', contract, retry: true })
  expect(api.mock.calls.map(call => call[0])).toEqual(['GET', 'POST', 'GET'])
  // The store offers the retry for another order: no direct link.
  const other = vi.fn<() => Promise<Answer>>().mockResolvedValueOnce(waiting).mockResolvedValueOnce(refused).mockResolvedValueOnce(held({ retry_order: '1009' }))
  expect(await finishPayment(other, pending, vi.fn(async () => {}))).toEqual({ state: 'declined', number: '1005' })
})

test('a settled payment names its exact subscription for the account link', async () => {
  const row = { status: 200, body: { data: { contracts: [{ id: contract, orders: ['1005'], status: 'active', first_paid: true, block_reason: '' }] } } }
  expect(await finishPayment(async () => row, paid, vi.fn())).toEqual({ state: 'active', number: '1005', contract })
  expect(subscriptionHref('/ca/account/orders?view=subscriptions', contract)).toBe('/ca/account/orders?view=subscriptions&subscription=' + contract)
  expect(subscriptionHref('/account/orders?view=subscriptions', 'x&view=orders')).toBe('/account/orders?view=subscriptions')
  expect(subscriptionHref('/account/orders?view=subscriptions')).toBe('/account/orders?view=subscriptions')
})

test('a saving is the real difference from the one-time price at this quantity', () => {
  const plan = { unit: 2560, subtotal: 5120, currency: 'USD', one_time_unit: 2700 }
  // $32 list, $27 sale, 20% plan: $25.60 is 5% under what a one-time buyer pays, never the plan's 20%.
  expect(realSaving(plan)).toBe(5)
  expect(realSaving(plan, { unit: 2560, currency: 'USD' })).toBe(5)
  // A 10% plan on the same item costs what the sale already does: no saving to claim.
  expect(realSaving({ ...plan, unit: 2700 })).toBe(0)
  expect(realSaving({ ...plan, unit: 2800 })).toBe(0)
  expect(realSaving({ ...plan, unit: 2690 })).toBe(0)
  expect(realSaving({ unit: 710, subtotal: 710, currency: 'USD', one_time_unit: 1000 })).toBe(29)
  // No comparison price from the store, or one that a new quote has overtaken: no claim.
  expect(realSaving({ unit: 2560, subtotal: 5120, currency: 'USD' })).toBe(0)
  expect(realSaving({ ...plan, one_time_unit: 0 })).toBe(0)
  expect(realSaving({ ...plan, one_time_unit: 27.5 })).toBe(0)
  expect(realSaving(plan, { unit: 2500, currency: 'USD' })).toBe(0)
  expect(realSaving(plan, { unit: 2560, currency: 'EUR' })).toBe(0)
})

const quoted = (patch: Partial<Quote> = {}): Quote => ({
  plan_id: plan, quantity: 2, weeks: 4, discount_bps: 2000, quote_digest: 'a'.repeat(64), unit: 2560, shipping: 500, tax: 0, total: 5620,
  currency: 'USD', terms: 'Cancel anytime.', next_due_at: '2027-01-15T01:00:00Z', ...patch,
})

test('a new quote lists every agreed value that changed, old and new', () => {
  expect(quoteChanges(quoted(), quoted({ quote_digest: 'b'.repeat(64), next_due_at: '2027-01-16T01:00:00Z' }))).toEqual([])
  expect(quoteChanges(quoted(), quoted({ unit: 2670, total: 5840, weeks: 6, terms: 'New terms.' }))).toEqual([
    { key: 'weeks', before: 4, after: 6 }, { key: 'unit', before: 2560, after: 2670 }, { key: 'total', before: 5620, after: 5840 }, { key: 'terms', before: 'Cancel anytime.', after: 'New terms.' },
  ])
  expect(quoteChanges(quoted(), quoted({ shipping: 720, tax: 45, total: 5885 })).map(change => change.key)).toEqual(['shipping', 'tax', 'total'])
  // Amounts in another currency cannot be compared line by line.
  expect(quoteChanges(quoted(), quoted({ currency: 'EUR' })).map(change => change.key)).toEqual(['total'])
})

test('an amount names its currency once and keeps its symbol together in right-to-left text', () => {
  expect(purchaseMoney(5620, 'USD', 'en')).toEqual({ text: '$56.20', code: 'USD' })
  // Polish already prints the code: no second one beside it.
  const polish = purchaseMoney(5620, 'USD', 'pl')
  expect(polish.text.replace(/\s/g, ' ')).toBe('56,20 USD')
  expect(polish.code).toBe('')
  expect(purchaseMoney(5620, 'USD', 'zh-CN')).toEqual({ text: 'US$56.20', code: '' })
  const arabic = purchaseMoney(5620, 'USD', 'ar')
  expect(arabic.text.startsWith('\u2068') && arabic.text.endsWith('\u2069')).toBe(true)
  expect(arabic.text).toContain('\u2066US$\u2069')
  expect(arabic.code).toBe('')
  expect(purchaseMoney(5620, 'XXXX', 'en').text).toBe('XXXX 56.20')
})

// The amount is converted only by the checkout's own formatter. What is shown must still be what the parts of
// the same number say, part by part, in every direction and with every kind of currency sign.
test('an amount reads the same as its formatted parts in every locale and currency', () => {
  const rtl = ['ar', 'ar-EG', 'ar-SA', 'he', 'fa', 'ur', 'ps', 'sd', 'ckb', 'yi', 'dv']
  for (const locale of ['en', 'en-GB', 'de', 'fr', 'pl', 'ja', 'zh-CN', 'nb', 'pt-BR', ...rtl]) {
    for (const currency of ['USD', 'EUR', 'GBP', 'JPY', 'AED', 'SAR', 'ILS', 'PLN', 'CHF']) {
      for (const amount of [0, 5, 5620, 123456789, -5620]) {
        const parts = new Intl.NumberFormat(locale, { style: 'currency', currency, minimumFractionDigits: 2, maximumFractionDigits: 2 }).formatToParts(amount / 100)
        const text = rtl.includes(locale)
          ? '\u2068' + parts.map(part => part.type === 'currency' ? '\u2066' + part.value + '\u2069' : part.value).join('') + '\u2069'
          : parts.map(part => part.value).join('')
        const code = parts.some(part => part.type === 'currency' && /\p{L}/u.test(part.value)) ? '' : currency
        expect(purchaseMoney(amount, currency, locale), [locale, currency, amount].join(' ')).toEqual({ text, code })
      }
    }
  }
})

test('an amount that cannot be formatted for the store falls back to a plain number and names its currency once', () => {
  expect(purchaseMoney(123456789, 'XXXX', 'pl')).toEqual({ text: 'XXXX 1234567.89', code: '' })
  expect(purchaseMoney(-5, '', 'en')).toEqual({ text: ' -0.05', code: '' })
  expect(purchaseMoney(5620, 'USD', 'not a locale')).toEqual({ text: 'USD 56.20', code: '' })
})

test('the charge time names its zone as people say it, never as a database key', () => {
  const at = new Date('2027-01-15T01:00:00Z')
  expect(zoneName('Asia/Shanghai', 'en', at)).toBe('China Standard Time')
  expect(zoneName('Asia/Shanghai', 'zh-CN', at)).toBe('中国标准时间')
  expect(zoneName('America/Los_Angeles', 'de', at)).not.toContain('/')
  expect(zoneName('Not/AZone', 'en', at)).toBe('')
})

test('an existing subscription for the same item is noticed before a second one starts', () => {
  const item = { product_id: 24, variant_id: 31 }
  expect(subscribed([{ product_id: 24, variant_id: 31, status: 'paused' }], item)).toBe(true)
  expect(subscribed([{ product_id: 24, variant_id: 31, status: 'cancelled' }, { product_id: 24, variant_id: 32, status: 'active' }], item)).toBe(false)
  expect(subscribed(undefined, item)).toBe(false)
})

test('the account address fills only the fields this form asks for, in a country the plan ships to', () => {
  const saved = { first_name: 'Ava', last_name: 'Stone', address_1: '1 Example Street', city: 'Portland', state: 'OR', postcode: '97201', country: 'US', email: 'ava@example.com', phone: 5 }
  expect(savedAddress(saved, ['US', 'CA'], ['first_name', 'last_name', 'address_1', 'city', 'state', 'postcode', 'country'])).toEqual(
    { first_name: 'Ava', last_name: 'Stone', address_1: '1 Example Street', city: 'Portland', state: 'OR', postcode: '97201', country: 'US' })
  expect(savedAddress(saved, ['DE'], ['country', 'city'])).toBeNull()
  expect(savedAddress({ country: 'US' }, ['US'], ['country', 'city'])).toBeNull()
  expect(savedAddress(null, ['US'], ['country'])).toBeNull()
})

test('every string exists in English and German, with the same placeholders', () => {
  const marks = (text: string) => (text.match(/\{\w+\}/g) || []).sort().join()
  const { en, de } = purchaseStrings
  expect(Object.keys(de)).toEqual(Object.keys(en))
  for (const key of Object.keys(en) as (keyof typeof en)[]) {
    expect(marks(de[key]), key).toBe(marks(en[key]))
    expect(de[key], key).not.toBe(en[key])
  }
  const german = translator({}, 'de-DE', purchaseStrings)
  expect(german('purchase_frequency', { count: 4 })).toBe('Alle 4 Wochen')
  // A theme's plural forms win where the language has them (Polish: 4 tygodnie, 6 tygodni).
  const polish = translator({ purchase_frequency: 'Co {count} tygodni', purchase_frequency_few: 'Co {count} tygodnie' }, 'pl', purchaseStrings)
  expect([4, 6].map(count => polish('purchase_frequency', { count }))).toEqual(['Co 4 tygodnie', 'Co 6 tygodni'])
})

test('a reload shows the outcome the customer already saw, and nothing the page did not write itself', () => {
  expect(restoredOutcome(null)).toBeNull()
  expect(restoredOutcome({ purchaseSent: false, purchaseOutcome: { state: 'active' } })).toBeNull()
  // Sent, with no answer recorded: the payment may have gone through.
  expect(restoredOutcome({ purchaseSent: true })).toEqual({ state: 'unknown' })
  expect(restoredOutcome({ purchaseSent: true, purchaseOutcome: { state: 'active', number: '1005', contract } })).toEqual({ state: 'active', number: '1005', contract })
  expect(restoredOutcome({ purchaseSent: true, purchaseOutcome: { state: 'declined', contract, retry: true } })).toEqual({ state: 'declined', contract, retry: true })
  // Anything else in history is not a result: no state, link or text is taken from it.
  expect(restoredOutcome({ purchaseSent: true, purchaseOutcome: { state: 'refunded', number: '1005' } })).toEqual({ state: 'unknown' })
  expect(restoredOutcome({ purchaseSent: true, purchaseOutcome: { state: 'declined', number: '<b>', contract: 'x&view=orders', retry: 'yes' } })).toEqual({ state: 'declined' })
  expect(restoredOutcome({ purchaseSent: true, purchaseOutcome: { state: 'declined', retry: true } })).toEqual({ state: 'declined' })
})
