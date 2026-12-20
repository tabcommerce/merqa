import { money } from '../model'
import type { Action, Address, Answer, Api, Checkout, CheckoutForm } from '../types'

export const contracts = 'account/purchase-contracts'
export type Plan = {
  id: string; product_id: number; product_title: string; variant_id: number; variant_title?: string
  unit: number; subtotal: number
  weeks: number; discount_bps: number; currency: string
  /** What one item costs bought once, at this quantity, market and promotion. Absent on a store that does not send it. */
  one_time_unit?: number
  /** The product's picture, as on a cart line. */
  image?: string
}
export type Quote = {
  plan_id: string; quantity: number; weeks: number; discount_bps: number; quote_digest: string
  unit: number; shipping: number; tax: number; total: number; currency: string; terms: string; next_due_at: string
  /** The delivery option as the store names it. Absent on a store that does not send it. */
  shipping_method_name?: string
}

/** The built-in test method of a sample store: its subscriptions are simulated and need no account first. */
export const sampleMethod = (form?: Pick<CheckoutForm, 'payment_methods'>) =>
  form?.payment_methods?.find(m => m.id === 'merqa_test' && m.component === 'test')

/**
 * The store's own form for a subscription order: the email is always asked for, and plugin fields, which its order has
 * no place for, are not.
 */
export function purchaseForm(form: CheckoutForm): CheckoutForm {
  const email = form.fields.contact.find(f => f.key === 'email') || { key: 'email', label: 'field_email', type: 'email', index: 0, autocomplete: 'email' }
  return { ...form, fields: { contact: [{ ...email, required: true, hidden: false }], order: [], address: form.fields.address.filter(f => f.key !== 'email' && !f.key.includes('/')) } }
}

/** The one box a subscriber ticks. Its proof is the quote it was shown with. */
export const consentBox = 'purchase'

/**
 * The plan and its quote as the checkout the page draws. Every amount is the store's: before a quote the total is the
 * plan's own, with delivery still to come.
 */
export function purchaseCheckout(plan: Plan, quantity: number, method: string, variant: string, quote: Quote | undefined,
  words: { shipping: string; button: string; consent: string }): Checkout {
  return {
    cart: {
      currency: (quote || plan).currency, currency_decimals: 2, discounts: [],
      items: [{ key: plan.id, title: plan.product_title, quantity, total: plan.subtotal, image: plan.image, options: variant ? [{ value: variant }] : [] }],
      subtotal: plan.subtotal, shipping_total: quote?.shipping || 0, tax_total: quote?.tax || 0, total: quote ? quote.total : plan.subtotal,
    },
    needs_shipping: true, billing_address: {}, shipping_address: {}, payment_methods: [method],
    shipping_packages: quote ? [{ package_id: plan.id, name: '', rates: [{ rate_id: plan.id, name: quote.shipping_method_name || words.shipping, price: quote.shipping, selected: true }] }] : [],
    ...(quote ? { order_button_label: words.button, acknowledgements: [{ id: consentBox, required: true, text: words.consent, links: [], proof: quote.quote_digest }] } : {}),
  }
}

/** The words for a simulated refusal. The store made nothing, so the form stays open. Empty for any other answer. */
export function sampleRefusal({ status, body }: Answer) {
  const code = body?.error?.code
  return status === 402 && code === 'payment_failed' ? 'payment_declined' : status === 422 && code === 'checkout_unavailable' ? 'payment_retry' : ''
}

export function purchaseSelection(query: URLSearchParams) {
  if (['purchase_plan', 'quantity', 'product_id'].some(key => query.getAll(key).length !== 1)) return null
  const plan_id = query.get('purchase_plan')!
  const quantity = query.get('quantity')!
  const product = query.get('product_id')!
  if (!/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i.test(plan_id) ||
    !/^[1-9]\d{0,2}$/.test(quantity) || !/^[1-9]\d*$/.test(product) || !Number.isSafeInteger(Number(product))) return null
  return { plan_id, quantity: Number(quantity), product_id: Number(product) }
}

export function planQuery(selection: NonNullable<ReturnType<typeof purchaseSelection>>) {
  return 'purchase-plans?product_id=' + selection.product_id + '&quantity=' + selection.quantity
}

// Quoting can change the price. Never combine a stale line subtotal with
// a new quote, or calculate an amount in the browser.
export function purchaseSubtotal(plan: Pick<Plan, 'unit' | 'subtotal' | 'currency'>, quote?: Pick<Quote, 'unit' | 'currency'>) {
  return quote && (plan.unit !== quote.unit || plan.currency !== quote.currency) ? null : plan.subtotal
}

// What a customer pays less per item than buying once, in whole percent rounded down. discount_bps is the plan's
// rate off the list price, which a sale can already beat: it is never shown as a saving. 0 claims nothing, also
// when a quote has overtaken the price the comparison was made for.
export function realSaving(plan: Pick<Plan, 'unit' | 'subtotal' | 'currency' | 'one_time_unit'>, quote?: Pick<Quote, 'unit' | 'currency'>) {
  const once = plan.one_time_unit
  if (!Number.isSafeInteger(once) || !once || once <= 0 || purchaseSubtotal(plan, quote) === null) return 0
  return Math.max(0, Math.floor((once - plan.unit) * 100 / once))
}

export type QuoteChange =
  | { key: 'unit' | 'shipping' | 'tax' | 'total' | 'weeks'; before: number; after: number }
  | { key: 'terms'; before: string; after: string }

// What the customer agreed to and what the store now quotes, value by value. A new digest or date alone is no change to list.
export function quoteChanges(before: Quote, after: Quote): QuoteChange[] {
  const amounts = before.currency === after.currency ? ['unit', 'shipping', 'tax', 'total'] as const : ['total'] as const
  const changes: QuoteChange[] = []
  for (const key of ['weeks', ...amounts] as const) {
    if (before[key] !== after[key] || key === 'total' && before.currency !== after.currency) changes.push({ key, before: before[key], after: after[key] })
  }
  if (before.terms !== after.terms) changes.push({ key: 'terms', before: before.terms, after: after.terms })
  return changes
}

const rightToLeft = /^(?:ar|he|fa|ur|ps|sd|ckb|yi|dv)\b/i

// text is the amount for this locale. code is the ISO code to print beside it, empty when the amount already names
// its currency in letters (56,20 USD, US$56.20). In right-to-left text the currency keeps its own order and the
// whole amount is isolated, so "US$" never reads "$US" and a sentence around it keeps its direction.
export function purchaseMoney(amount: number, currency: string, locale: string) {
  try {
    // A currency is written the same for every amount. It is read from zero, so the amount itself only ever goes
    // through the checkout's own formatter.
    const symbol = new Intl.NumberFormat(locale, { style: 'currency', currency }).formatToParts(0).find(part => part.type === 'currency')?.value || ''
    const amountText = money(amount, currency, 2, locale)
    const text = rightToLeft.test(locale)
      ? '\u2068' + (symbol ? amountText.replace(symbol, () => '\u2066' + symbol + '\u2069') : amountText) + '\u2069'
      : amountText
    return { text, code: /\p{L}/u.test(symbol) ? '' : currency }
  } catch {
    return { text: currency + ' ' + new Intl.NumberFormat('en', { minimumFractionDigits: 2, maximumFractionDigits: 2, useGrouping: false }).format(amount / 100), code: '' }
  }
}

// The zone as people say it in the locale (China Standard Time). The account names it the same way. Empty rather than a database key.
export function zoneName(timeZone: string, locale: string, at = new Date()) {
  try {
    const parts = new Intl.DateTimeFormat(locale, { timeZone, timeZoneName: 'longGeneric' }).formatToParts(at)
    const name = parts.find(part => part.type === 'timeZoneName')?.value || ''
    return name.includes('/') ? '' : name
  } catch { return '' }
}

type Contract = {
  id: string; orders: string[]; status: string; first_paid: boolean; block_reason: string
  product_id?: number; variant_id?: number; retry_order?: string
}
const uuid = /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i

// A second subscription for the same item is allowed, never a surprise.
export function subscribed(rows: Pick<Contract, 'product_id' | 'variant_id' | 'status'>[] | undefined, plan: Pick<Plan, 'product_id' | 'variant_id'>) {
  return Array.isArray(rows) && rows.some(row => row.status !== 'cancelled' && row.product_id === plan.product_id && (row.variant_id || 0) === (plan.variant_id || 0))
}

// The account's shipping address, for the fields this form has, when the plan ships to its country.
export function savedAddress(saved: unknown, countries: string[], keys: string[]): Address | null {
  if (!saved || typeof saved !== 'object') return null
  const source = saved as Record<string, unknown>
  if (typeof source.country !== 'string' || !countries.includes(source.country)) return null
  const address: Address = {}
  for (const key of keys) if (typeof source[key] === 'string' && source[key]) address[key] = source[key] as string
  return Object.keys(address).length > 1 ? address : null
}

/** The subscription's own page in the account, or the list when the store named no exact one. */
export function subscriptionHref(list: string, id?: string) {
  return id && uuid.test(id) ? list + '&subscription=' + id : list
}

/** contract: the one subscription this payment belongs to. retry: the store offers a replacement payment for it. */
export type PaymentOutcome = { state: 'unknown' | 'pending' | 'declined' | 'active' | 'paid' | 'verify'; number?: string; contract?: string; retry?: true }

const outcomes = ['unknown', 'pending', 'declined', 'active', 'paid', 'verify']

// A reload or a return to this page repeats the outcome it last showed and never offers the form again after a
// payment was sent. Only the state, the order number and the exact subscription are kept, each checked on the way back.
export function restoredOutcome(history: unknown): PaymentOutcome | null {
  const kept = history as { purchaseSent?: unknown; purchaseOutcome?: Record<string, unknown> } | null
  if (!kept?.purchaseSent) return null
  const saved = kept.purchaseOutcome
  if (!saved || typeof saved.state !== 'string' || !outcomes.includes(saved.state)) return { state: 'unknown' }
  const result: PaymentOutcome = { state: saved.state as PaymentOutcome['state'] }
  if (typeof saved.number === 'string' && /^[\w-]{1,40}$/.test(saved.number)) result.number = saved.number
  if (typeof saved.contract === 'string' && uuid.test(saved.contract)) {
    result.contract = saved.contract
    if (saved.retry === true && result.state === 'declined') result.retry = true
  }
  return result
}

// Only a contract containing the exact order number can be continued. Never use
// the newest agreement or an ordinary checkout or cart session as a fallback.
// A decline is only read back: the customer starts a replacement payment in the account, never this page.
export async function finishPayment(api: Api, answer: Answer, authenticate: (action: Action) => Promise<void>): Promise<PaymentOutcome> {
  const number: string | undefined = answer.body?.data?.order?.number
  const rows = async (): Promise<Contract[]> => {
    const list = (await api('GET', contracts)).body?.data?.contracts
    return Array.isArray(list) ? list : []
  }
  const exact = (row?: Contract) => row && uuid.test(row.id) ? { contract: row.id } : {}
  if (answer.status === 402) {
    const details: unknown = answer.body?.error?.details
    const named = Array.isArray(details) ? details.find(detail => detail?.field === 'payment')?.details?.contract_id : undefined
    if (typeof named !== 'string' || !uuid.test(named)) return { state: 'declined' }
    const row = (await rows().catch(() => [])).find(row => row.id === named)
    return row?.retry_order ? { state: 'declined', contract: row.id, retry: true } : { state: 'declined' }
  }
  if (!number || answer.status !== 200) return { state: 'unknown' }
  const find = async () => (await rows()).find(row => row.orders?.includes(number))
  let contract = await find()
  let payment = answer.body.data.payment
  if (contract && payment?.status === 'pending') {
    if (payment.next_action) {
      try { await authenticate(payment.next_action) } catch { return { state: 'verify', number, ...exact(contract) } }
    }
    const next = await api('POST', contracts + '/' + contract.id + '/payment', { order_number: number })
    if (next.status === 402) {
      const row = await find().catch(() => undefined)
      return row?.retry_order === number && uuid.test(row.id) ? { state: 'declined', number, contract: row.id, retry: true } : { state: 'declined', number }
    }
    if (next.body?.data?.order?.number !== number) return { state: 'pending', number, ...exact(contract) }
    payment = next.body.data.payment
    contract = await find()
  }
  if (payment?.status !== 'success') return { state: payment?.next_action && contract ? 'verify' : 'pending', number, ...exact(contract) }
  const active = contract?.status === 'active' && contract.first_paid && !contract.block_reason
  return { state: active ? 'active' : 'paid', number, ...exact(contract) }
}
