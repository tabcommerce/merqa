// The checkout's decisions, free of the DOM so model.test.ts can prove them.
// Data shapes: types.ts (the Storefront checkout API).
import { depositView } from '../../deposits'
import type { Acknowledgement, Action, Address, Answer, CartItem, Checkout, CompanyLocation, CheckoutForm, Country, DiscountDisplay, Field, FieldError, Option, Order, Outcome, PaymentMethod, PaymentPart, Rate, TransitTime } from './types'
import type { T } from './strings'

const isAdditional = (key: string) => key.includes('/')

/** One HTTP boundary for the trusted page. The editor preview blocks every read and write. */
export const transport = ({ preview, fetch }: { preview: unknown; fetch: typeof globalThis.fetch }) =>
  async (method: string, path: string, body?: unknown, headers?: Record<string, string>): Promise<Answer> => {
    if (preview) return { status: 405, body: { error: { code: 'preview_read_only', message: 'Synthetic preview cannot contact a cart or checkout.' } } }
    const response = await fetch('/api/storefront/v1/' + path, { method, credentials: 'same-origin', headers, body: body === undefined ? undefined : JSON.stringify(body) })
    let json: unknown = null
    try { json = await response.json() } catch { /* no readable body */ }
    return { status: response.status, body: json }
  }

/**
 * Address inputs for a country: Woo's field defaults with that country's overrides; hidden fields
 * dropped; the country first (it decides the others), core fields in Woo's order, then the fields
 * plugins registered.
 */
export function addressFields(form: CheckoutForm, country: string): Field[] {
  const rules = (form.address_locale || {})[country] || {}
  const fields = form.fields.address.map((f) => {
    const rule = rules[f.key] || {}
    // A renamed field's "(optional)" label must follow the new name.
    return (rule.label ? { ...f, ...rule, optional_label: '' } : { ...f, ...rule }) as Field
  })
  const core = fields.filter((f) => !isAdditional(f.key)).sort((a, b) => (a.key === 'country' ? -1 : b.key === 'country' ? 1 : a.index - b.index))
  return core.concat(fields.filter((f) => isAdditional(f.key))).filter((f) => !f.hidden)
}

/** Resolve native label keys before rendering. Merchant-written labels stay literal. */
export function localizeForm(form: CheckoutForm, t: T): CheckoutForm {
  const label = (f: Field): Field => f.label === 'field_' + f.key ? { ...f, label: t(f.label), optional_label: '' } : f
  // A store without a payment method may send payment_methods as null (N-5): the page reads it as none.
  return { ...form, payment_methods: list(form.payment_methods), fields: { ...form.fields, contact: form.fields.contact.map(label), address: form.fields.address.map(label) } }
}

export const states = (form: CheckoutForm, country: string) => (form.countries.find((c) => c.code === country) || { states: [] }).states

/** A country change keeps the state only when the new country lists it. */
export const carryState = (form: CheckoutForm, country: string, state: string) => (states(form, country).some((s) => s.code === state) ? state : '')

/** Countries for an address: shipping goes only where the store ships. */
export const countries = (form: Pick<CheckoutForm, 'countries' | 'shipping_countries'>, kind: 'shipping' | 'billing') =>
  kind === 'shipping' ? form.countries.filter((c) => form.shipping_countries.includes(c.code)) : form.countries

/** Case, Latin accents and the curly apostrophe set aside, so "cote d'iv" finds Côte d’Ivoire. */
const fold = (v: unknown) => String(v ?? '').toLowerCase().normalize('NFD').replace(/[\u0300-\u036f]/g, '').replace(/’/g, "'").trim()
const words = (folded: string) => ' ' + folded.replace(/[^\p{L}\p{M}\p{N}]+/gu, ' ').trim()

/**
 * Searchable choices filter by name in any case; a typed code finds its option. The likeliest comes first, so Enter takes
 * what was meant: the option whose code or name it is (US is the United States, not Australia), then names starting with
 * it, then names with a word starting with it, then the rest, each in list order.
 */
export function filterOptions(options: Option[], query: string): Option[] {
  const needle = fold(query)
  if (!needle) return options
  const exact = optionMatch(options, query)
  const ranks: Option[][] = [[], [], [], []]
  for (const o of options) {
    const name = fold(o.label)
    if (o.value === exact) ranks[0]!.push(o)
    else if (name.startsWith(needle) || fold(o.value) === needle) ranks[1]!.push(o)
    else if (name.includes(needle)) ranks[words(name).includes(words(needle)) ? 2 : 3]!.push(o)
  }
  return ranks.flat()
}

/**
 * What a typed or autofilled entry stands for: the option whose code, name, or name without Woo's
 * "(US)" suffix it is; '' for anything else, so only options are ever sent.
 */
export function optionMatch(options: Option[], typed: string): string {
  const needle = fold(typed)
  if (!needle) return ''
  const hit = options.find((o) => fold(o.value) === needle || fold(o.label) === needle || fold(o.label).replace(/\s*\([^)]*\)$/, '') === needle)
  return hit ? hit.value : ''
}

/**
 * Methods this cart can use that need no inputs, or whose component the page hosts. A store with no
 * method sends none (null or []) in the form or for the cart: the page then says no payment method is
 * available instead of failing (N-5). The test gateway asks for no card when there is nothing to pay.
 */
export const paymentMethods = (form: Pick<CheckoutForm, 'payment_methods'>, checkout: Pick<Checkout, 'payment_methods' | 'needs_payment'>, hosts: (c: string) => boolean) => {
  const offered = list(checkout.payment_methods)
  // An order on company terms is placed with its location, which only the checkout page sends (companyMethods).
  if (offered.includes('company_terms')) return []
  return list(form.payment_methods).filter((m) => m && offered.includes(m.id) && (!m.has_fields || (m.component && hosts(m.component))))
    .map((m) => (m.component === 'test' && checkout.needs_payment === false ? { ...m, has_fields: false, component: undefined } : m))
}

/** An array the server sent, or [] for null, a missing field or anything else. */
export const list = <T,>(value: T[] | null | undefined): T[] => (Array.isArray(value) ? value : [])

/**
 * What a payment component collected, as Woo's payment_data. A provider with modes also gets back
 * the mode its component loaded with: the Bridge refuses a page from before a mode switch.
 */
export const paymentData = (values: Record<string, unknown> | null | undefined, mode?: string) =>
  [...Object.entries(values || {}).map(([key, value]) => ({ key, value: String(value) })), ...(mode ? [{ key: 'merqa_payment_mode', value: String(mode) }] : [])]

export type PaymentData = { key: string; value: string }[]

/** The connection the page loaded a provider's method with: the store refuses a payment made after it changed. */
export const generationData = (method: Pick<PaymentMethod, 'config'> | undefined): PaymentData => {
  const value = method?.config?.checkout_generation
  return typeof value === 'string' ? [{ key: 'merqa_checkout_generation', value }] : []
}

/** What a payment settles when it is not simply the order: the amount the shopper saw and which instalment it is. The store refuses either once stale. */
export const instalmentData = (due: number | undefined, part: PaymentPart | undefined): PaymentData =>
  [...(due == null ? [] : [{ key: 'amount_due', value: String(due) }]), ...(part ? [{ key: 'payment_part', value: part }] : [])]

/** One id per input, derived the same way from the field the page renders and from the path an error names. */
export const inputId = (group: string, key: string) =>
  ('merqa-' + group + (key ? '-' + key : '')).replace(/[^a-z0-9_-]/gi, (c) => '_' + c.charCodeAt(0).toString(16)).toLowerCase()

export function fieldTarget(path: string): string {
  const clean = path.replace(/^body\./, '')
  const dot = clean.indexOf('.')
  return dot < 0 ? inputId(clean, '') : inputId(clean.slice(0, dot), clean.slice(dot + 1))
}

/**
 * Where field errors show: each under its input, so the page does not jump while the shopper fixes it.
 * Only a complaint with no input on screen goes in the banner, as Woo worded it.
 */
export function placeErrors(list: { id: string; message: string }[], billingSame: boolean, onScreen: (id: string) => boolean) {
  const errors: Record<string, string> = {}
  const loose = new Set<string>()
  for (const f of list) {
    const id = errorTarget(f.id, billingSame)
    if (onScreen(id)) errors[id] = f.message
    else if (f.message) loose.add(f.message)
  }
  return { errors, banner: [...loose].join(' ') }
}

/**
 * A card expiry as MM/YY while it is typed: "1229" reads "12/29", "4" reads "04", a pasted "12/2029" "12/29".
 * Deleting back over the year drops the slash too, so a backspace never sticks on it.
 */
export function formatExpiry(raw: string): string {
  const slash = raw.indexOf('/')
  let month: string, year: string
  if (slash >= 0) {
    month = raw.slice(0, slash).replace(/\D/g, '').slice(0, 2)
    if (/^[1-9]$/.test(month)) month = '0' + month
    const digits = raw.slice(slash + 1).replace(/\D/g, '')
    year = digits.length === 4 ? digits.slice(2) : digits.slice(0, 2)
  } else {
    let digits = raw.replace(/\D/g, '')
    // A first digit that cannot start a month (2–9, or 13–19) is the month itself.
    if (/^(?:[2-9]|1[3-9])/.test(digits)) digits = '0' + digits
    month = digits.slice(0, 2)
    year = digits.slice(2, 4)
  }
  return year ? month + '/' + year : month
}

/** Shipping is settled when nothing ships or every package has a selected rate. */
/** "3 to 5 business days" in the page language; '' without a transit time. */
export function transitText(t: T, transit: TransitTime | null | undefined): string {
  if (!transit) return ''
  if (transit.minimum !== transit.maximum) return t('transit_range', { min: transit.minimum, max: transit.maximum, count: transit.maximum })
  return t(transit.maximum === 1 ? 'transit_day' : 'transit_days', { count: transit.maximum })
}

/** A rate's detail line: a Merqa rate's localized transit time (else Woo's own delivery time) and its delivery details. */
export const rateDetail = (t: T, rate: Rate) =>
  [rate.transit_time ? transitText(t, rate.transit_time) : rate.delivery_time, rate.description].filter(Boolean).join(' · ')

/**
 * The shipments of a split order (shipping.md "Presentation"), one line each: item count, transit time and its price,
 * "Included" when another shipment's price covers it, or Free. A single shipment needs no breakdown.
 */
export function shipmentLines(t: T, rate: Rate, money: (amount: number) => string): { label: string; detail: string; price: string }[] {
  const shipments = rate.shipments || []
  if (shipments.length < 2) return []
  return shipments.map((s, i) => {
    const count = s.items.reduce((n, item) => n + item.quantity, 0)
    return {
      label: t('shipment', { number: i + 1 }),
      detail: [t('items', { count }), transitText(t, s.transit_time)].filter(Boolean).join(' · '),
      price: s.included ? t('included') : s.price === 0 ? t('free') : money(s.price),
    }
  })
}

export const shippingChosen = (checkout: Checkout) =>
  !checkout.needs_shipping || (checkout.shipping_packages.length > 0 && checkout.shipping_packages.every((p) => p.rates.some((r) => r.selected)))

/** While billing is the same as delivery only the delivery inputs exist (and the email, in contact). */
export function errorTarget(id: string, billingSame: boolean): string {
  const billing = inputId('billing_address', '') + '-'
  return billingSame && id.startsWith(billing) && id !== inputId('billing_address', 'email') ? inputId('shipping_address', '') + '-' + id.slice(billing.length) : id
}

export type Details = { accepted_acknowledgements?: string[]; billing_address?: Record<string, string>; shipping_address?: Record<string, string>; additional_fields?: Record<string, unknown>; customer_note?: string }

/** The order a payment element submits: the theme's details, else the addresses the session holds. */
export function submitBody(checkout: Checkout, details: Details | null, method: string, data: { key: string; value: string }[]) {
  const d = details || {}
  const body: Record<string, unknown> = { billing_address: d.billing_address || checkout.billing_address || {} }
  const shipping = d.shipping_address || (checkout.needs_shipping ? checkout.shipping_address : null)
  if (shipping) body.shipping_address = shipping
  body.payment_method = method
  body.expected_total = expectedTotal(checkout)
  if (data && data.length) body.payment_data = data
  if (d.accepted_acknowledgements?.length) body.accepted_acknowledgements = d.accepted_acknowledgements
  if (d.additional_fields && Object.keys(d.additional_fields).length) body.additional_fields = d.additional_fields
  if (typeof d.customer_note === 'string' && d.customer_note.trim()) body.customer_note = d.customer_note.trim()
  return body
}

/** The submit sends exactly the total the page shows. */
export const expectedTotal = (checkout: Pick<Checkout, 'cart'>) => checkout.cart.total

export const money = (amount: number, currency: string, decimals: number, locale?: string) =>
  new Intl.NumberFormat(locale || 'en', { style: 'currency', currency, minimumFractionDigits: decimals, maximumFractionDigits: decimals }).format(amount / 10 ** decimals)

/**
 * The theme editor's preview (PRD FR-08): a sample cart in the store's currency with the store's own
 * fields and payment methods. names: two items, one rate. The address starts in the page language's
 * region when the store ships there.
 */
export function previewCheckout(form: CheckoutForm, currency: string, decimals: number, names: string[], locale?: string): Checkout {
  const unit = 10 ** decimals
  const region = String(locale || '').split('-')[1] || ''
  const address: Record<string, string> = countries(form, 'shipping').some((c) => c.code === region) ? { country: region } : {}
  const items = [
    { key: 'preview-1', title: names[0]!, quantity: 1, total: 48 * unit, image: '' },
    { key: 'preview-2', title: names[1]!, quantity: 2, total: 36 * unit, image: '' },
  ]
  const subtotal = items.reduce((sum, item) => sum + item.total, 0)
  const shipping = 5 * unit
  return {
    cart: { currency, currency_decimals: decimals, items, subtotal, discounts: [], shipping_total: shipping, tax_total: 0, total: subtotal + shipping },
    needs_shipping: true, billing_address: { ...address }, shipping_address: { ...address }, problems: [],
    shipping_packages: [{ package_id: 0, name: '', rates: [{ rate_id: 'preview', name: names[2]!, price: shipping, selected: true, delivery_time: '', description: '' }] }],
    payment_methods: list(form.payment_methods).map((m) => m.id),
  }
}

export type Preview = { adminOrigin: string; session: string; sequence?: number; currency?: string; currency_decimals?: number; empty_sample?: boolean; scenario?: string }

export const safeRedirect = (url: unknown): url is string => typeof url === 'string' && /^https?:\/\/[^\s]+$/i.test(url)

export const problemsMessage = (checkout: Pick<Checkout, 'problems'> | null, t?: T, locale?: string) =>
  (checkout?.problems || []).map(p => {
    if (!t || p.code !== 'gift_shortfall') return p.message
    const text = t('gift_shortfall')
    const value = p.params
    return value ? `${text} (${money(value.amount_minor, value.currency, value.currency_decimals, locale)})` : text
  }).join(' ')

/** Woo's net total also includes the order coupon. Only product allocations change the displayed line. */
export function displayLine(item: { subtotal?: number; total: number; prior_required?: boolean; compare_at_subtotal?: number }, key: string | number, display?: DiscountDisplay) {
  const before = item.subtotal ?? item.total
  const discounts = display?.lines[key] ?? []
  const price = before - discounts.reduce((sum, d) => sum + d.amount, 0)
  const comparison = item.prior_required ? item.compare_at_subtotal ?? price : before
  return { before: comparison, discounts, price }
}

/** A discount's label: an automatic discount's title, else the typed code (Woo stores codes in lower case). */
export const discountLabel = (d: { title?: string; code?: string }, fallback: string) =>
  d.title || (d.code && !/^merqa-auto-/i.test(d.code) ? d.code.toUpperCase() : fallback)

/** Where a placed order is shown: the order-received page, a same-origin path. */
export function receivedURL(order: Order | null | undefined): string {
  const url = order && order.received_url
  return typeof url === 'string' && /^(?:\/[A-Za-z0-9_-]+)*\/checkouts\/thank-you\?key=[A-Za-z0-9_%+-]+$/.test(url) ? url : ''
}

// The API's schema check (unprocessable_entity) words its details for developers ("expected length >= 1").
const VALIDATOR = /^(expected |unexpected property|validation failed|must |value must )/i
// Codes the API derives from the status alone, and the status reason phrases a proxy answers with.
const GENERIC = /^(error|http_error|unprocessable_entity|bad_request|internal_server_error|bad_gateway|service_unavailable|gateway_timeout|not_found)$/
const HTTP_TEXT = /^(internal server error|bad gateway|service unavailable|gateway time-?out|bad request|not found|too many requests|unprocessable entity)\.?$/i
const STOREFRONT_5XX = /^(store_paused|checkout_unavailable|checkout_capacity_busy|challenge_unavailable|payment_admission_unavailable|payment_rate_limited)$/

/**
 * The server's sentence when the checkout may show it: a refusal (4xx) the store wrote for shoppers. Never a server
 * failure's text (5xx, a gateway's "Bad Gateway"), a lost answer, or the schema check's wording: the page then says its
 * own sentence from its strings.
 */
export function shownMessage(status: number, body: any): string {
  const error = body && body.error
  const message = error && typeof error.message === 'string' ? error.message.trim() : ''
  if (!message || status < 400 || VALIDATOR.test(message) || HTTP_TEXT.test(message)) return ''
  const code = error.code || ''
  if (GENERIC.test(code)) return ''
  // Any uncatalogued 5xx must fall back to the page's own copy, never upstream server text.
  if (status >= 500 && !STOREFRONT_5XX.test(code)) return ''
  return message
}

/** The page's own words for a field the schema check refused. */
export function validatorKey(text: string): 'required' | 'bad_email' | 'fix_fields' {
  if (/^expected length >= 1\b|^expected required property|is required$/i.test(text)) return 'required'
  if (/email/i.test(text)) return 'bad_email'
  return 'fix_fields'
}

/** What to do with a submit answer. */
export function outcome(status: number, body: any): Outcome {
  if (status === 200 && body && body.data) {
    const { order, payment } = body.data
    if (payment.status !== 'pending') return { kind: 'done', order }
    const next = payment.next_action
    if (next && next.type === 'confirm') return { kind: 'action', action: next, order }
    if (next && next.type === 'redirect') return safeRedirect(next.data && next.data.url) && next.data.url.startsWith('https://') ? { kind: 'redirect', url: next.data.url } : { kind: 'poll' }
    if (next && next.type === 'approve') return { kind: 'approve', seconds: Math.min(600, Math.max(0, Math.floor(Number(next.data && next.data.seconds)) || 0)) }
    // A remaining payment step happens where the gateway says; otherwise wait for the order to settle.
    return safeRedirect(payment.redirect_url) ? { kind: 'redirect', url: payment.redirect_url } : { kind: 'poll' }
  }
  const error = (body && body.error) || {}
  const message = shownMessage(status, body)
  switch (error.code) {
    case 'checkout_in_progress':
    // The answer was lost and the store could not say what happened: the order may be paid.
    case 'checkout_unconfirmed':
    case 'order_not_payable':
      // Pay page: another payment ran, or the order was paid meanwhile; ask where it stands.
      return { kind: 'poll' }
    case 'invalid_fields':
    case 'unprocessable_entity': {
      // id: the platform page's input; path: the API's field, for a theme's own form.
      const schema = error.code === 'unprocessable_entity'
      const fields = ((error.details || []) as { field?: string; message: string }[]).map((d): FieldError => {
        const target = { id: fieldTarget(d.field || ''), path: String(d.field || '').replace(/^body\./, '') }
        // Woo's own reasons (invalid_fields) are written for shoppers; the schema check's are worded by the page.
        return schema || VALIDATOR.test(d.message || '') ? { ...target, message: '', key: validatorKey(d.message || '') } : { ...target, message: d.message }
      })
      // Woo's reasons are written for shoppers: say what is wrong, not just "check the fields".
      // (unprocessable_entity is the API's schema check, whose wording is not.)
      const reasons = error.code === 'invalid_fields' ? [...new Set(fields.map((f) => f.message).filter(Boolean))].join(' ') : ''
      return { kind: 'fields', message: reasons || message, fields }
    }
    case 'total_changed':
    case 'out_of_stock':
    case 'cart_changed':
      return { kind: 'refresh', message }
    // Payment protection (edge.md): refused before any order or payment change.
    case 'payment_rate_limited': {
      const retry = Number((error.details || [])[0]?.details?.retry_after)
      return { kind: 'cooldown', message, seconds: Number.isFinite(retry) && retry > 0 ? Math.min(Math.ceil(retry), 3600) : 60 }
    }
    // The API already ran the invisible check once (api.ts); it failed or the page has none.
    case 'payment_challenge_required':
    case 'payment_admission_unavailable':
    // These explicit rejections happen before Woo/payment effects.
    case 'challenge_required':
    case 'challenge_unavailable':
    case 'rate_limited':
    case 'store_paused':
    case 'checkout_unavailable':
    case 'checkout_capacity_busy':
    case 'invalid_shipping_rate':
    // The store stopped offering the method after this page read its list: nothing was placed or charged.
    case 'payment_method_unavailable':
    case 'no_payment':
    case 'order_access':
    case 'no_order':
      return { kind: 'retry', message }
    case 'payment_failed':
      return { kind: 'retry', message, declined: true }
    case 'payment_code_declined':
      return { kind: 'retry', message, declined: true, code: true }
    case 'cart_expired':
      return { kind: 'cart', message }
    // The store switched the provider's mode after this page loaded; nothing was charged.
    case 'payment_settings_changed':
      return { kind: 'reload', message }
    case 'cart_empty':
      return { kind: 'empty', message }
    // The merchant's texts or a linked policy changed since the page read them (checkout-layout.md
    // "Merchant acknowledgements"): nothing was placed; read again and ask for the boxes again.
    case 'acknowledgement_required':
      return { kind: 'terms', message }
    // Bridge refused the order's pickup point before any stock hold (pickup-points.md "Placing the order"): choose it again.
    case 'pickup_point_required':
      return { kind: 'pickup', message, reason: 'again' }
    // The point is taxed differently from the typed address (pickup-points.md "Tax"): a point near it, or another address.
    case 'pickup_point_tax_area':
      return { kind: 'pickup', message, reason: 'tax_area' }
    // Pay page: the order's pickup point is taxed differently now; the store changes the delivery (pickup-points.md "Tax").
    case 'pickup_order_unpayable':
      return { kind: 'unpayable' }
  }
  // No readable answer: the order may exist. Ask where the checkout stands.
  return { kind: 'poll' }
}

/** Runs fn once at a time: a call while one is pending is ignored, so a double click never submits twice. */
export function singleFlight<A extends unknown[]>(fn: (...args: A) => Promise<unknown>): (...args: A) => Promise<void> {
  let running = false
  return async (...args: A) => {
    if (running) return
    running = true
    try { await fn(...args) } finally { running = false }
  }
}

/** Whether a refresh reads the cart: the pay page pays a placed order and has no cart to read. */
export const refreshReadsCart = (config: { pay?: unknown }) => !config.pay

/** What a checkout/status answer means while polling. */
export function pollOutcome(data: any): Outcome {
  if (!data || data.state === 'in_progress') return { kind: 'wait' }
  if (data.state === 'order' && data.order) {
    const status = data.order.status
    if (status === 'processing' || status === 'completed' || status === 'on-hold') return { kind: 'done', order: data.order }
    if (status === 'pending' || status === 'checkout-draft') return { kind: 'wait' }
    // The store settled it unpaid (declined, or cancelled at the provider): a known answer, not a lost one.
    if (status === 'failed' || status === 'cancelled') return { kind: 'unpaid' }
  }
  return { kind: 'retry' }
}

// ----- Pay page (paying an existing order; storefront-api "Order payment") -----

/** The order's payment methods this page can complete. */
export const payMethods = (methods: PaymentMethod[] | null | undefined, hosts: (c: string) => boolean) => list(methods).filter((m) => !m.has_fields || (m.component && hosts(m.component)))

/** The order's billing address as a payment component expects it (codes, not display names). */
export function payBilling(order: any): Record<string, string> {
  const a = (order && order.billing_address) || {}
  return { first_name: a.first_name || '', last_name: a.last_name || '', company: a.company || '', address_1: a.address_1 || '', address_2: a.address_2 || '',
    city: a.city || '', state: a.state_code || '', postcode: a.postcode || '', country: a.country_code || '', phone: a.phone || '', email: (order && order.email) || '' }
}

/** What a pay-status answer means while polling; part: the instalment being paid. */
export function payPollOutcome(data: any, part?: PaymentPart): Outcome {
  if (data && (data.state === 'paid' || data.state === 'awaiting_payment')) return { kind: 'done', order: data.order || {} }
  // Payable again, but for the balance: the deposit has arrived.
  if (data && data.state === 'pay') return part === 'deposit' && data.payment_part === 'balance' ? { kind: 'done', order: data.order || {} } : { kind: 'wait' }
  return { kind: 'retry' }
}

/** The pay page's follow-up calls: the order key and verification email travel in the body, never in
 * the URL that edge and origin access logs keep. */
export function payFollowUps(who: Record<string, string>) {
  return {
    status: ['POST', 'orders/pay/status', who] as const,
    complete: ['POST', 'orders/pay/complete', who] as const,
    resume: ['POST', 'checkout/payment/resume', who] as const,
  }
}

/** Every cart mutation uses this queue; rejection does not poison later corrections. */
export function serialQueue() {
  let tail: Promise<unknown> = Promise.resolve()
  return { run<T>(action: () => Promise<T>): Promise<T> { const next = tail.then(action); tail = next.catch(() => {}); return next } }
}

/** Only PayPal's checkout page is a valid approval destination. */
export function paypalApprovalURL(action: Action | null | undefined): string {
  const url = action && action.data && action.data.approval_url
  return typeof url === 'string' && /^https:\/\/(?:www\.)?(?:sandbox\.)?paypal\.com\/checkoutnow\?token=[A-Za-z0-9]+$/.test(url) ? url : ''
}

/** Hosted-field setup and tokenization do not move money: a stall before submit may release the form. */
export function withDeadline<T>(work: Promise<T>, milliseconds: number, message: string): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<never>((_, reject) => { timer = setTimeout(() => reject(new Error(message)), milliseconds) })
  return Promise.race([work, timeout]).finally(() => clearTimeout(timer))
}

/** Where the buyer is while a provider step runs (the page's document). */
export type Presence = { hasFocus?: () => boolean; activeElement?: { tagName?: string } | null; visibilityState?: string }

/** The part of the page holding the provider's input frames (the card fields): focus there is the buyer on this page. */
export type FieldsArea = { contains(node: unknown): boolean }

/**
 * A provider step that may open its own window (Link's modal, a wallet sheet, Klarna's popup) waits for the buyer:
 * the clock runs only while the buyer is on this page itself, and starts over whenever they are in a provider's frame
 * or window or on another tab. A frame inside `fields` (the card input the buyer just typed in) is this page: the clock
 * runs there too. A stall with the buyer on the page still releases the form after `milliseconds`.
 */
export function withAttendedDeadline<T>(work: Promise<T>, milliseconds: number, message: string, page: Presence, fields?: FieldsArea | null): Promise<T> {
  const step = 500
  const frame = () => {
    const active = page.activeElement
    return active?.tagName === 'IFRAME' && !(fields && fields.contains(active))
  }
  const away = () => page.visibilityState === 'hidden' || (typeof page.hasFocus === 'function' && !page.hasFocus()) || frame()
  let timer: ReturnType<typeof setInterval> | undefined
  const timeout = new Promise<never>((_, reject) => {
    let idle = 0
    timer = setInterval(() => {
      idle = away() ? 0 : idle + step
      if (idle >= milliseconds) reject(new Error(message))
    }, step)
  })
  return Promise.race([work, timeout]).finally(() => clearInterval(timer))
}

/** A browser/SDK error is not evidence that money did not move. */
export function afterAction(next: Outcome): Outcome {
  if (next.kind === 'action') return { kind: 'resume', action: next.action }
  if (next.kind === 'done' || next.kind === 'retry' || next.kind === 'fields' || next.kind === 'cooldown') return next
  return { kind: 'poll' }
}

/** A completion answer that the payment failed: the store's words, and whether Stripe refused a one-time code. */
function failureOf(settled: Answer): Outcome | null {
  const code = settled.body && settled.body.error && settled.body.error.code
  if (code === 'payment_code_declined') return { kind: 'unpaid', message: shownMessage(settled.status, settled.body), code: true }
  if (code === 'payment_failed') return { kind: 'unpaid', message: shownMessage(settled.status, settled.body) }
  return null
}

/** why: a one-time code was in flight (BLIK), so a failed order is asked why it failed before the page words it. */
export async function checkPayment(status: () => Promise<Answer>, complete: () => Promise<Answer>, decode: (data: any) => Outcome, why = false, resume?: () => Promise<Answer>): Promise<Outcome> {
  const res = await status()
  if (res.status !== 200 || !res.body) return { kind: 'wait' }
  const known = decode(res.body.data)
  if (known.kind === 'unpaid' && why) return failureOf(await complete()) || known
  if (known.kind !== 'wait') return known
  // The first pending read on return can resume the original financial command.
  // Subsequent polls use only the observation endpoint.
  const settled = await (resume || complete)()
  if (resume && (settled.status === 429 || settled.status === 403)) return outcome(settled.status, settled.body)
  if (settled.status === 200 && settled.body) {
    const next = outcome(settled.status, settled.body)
    return next.kind === 'action' && next.action.provider === 'stripe' ? afterAction(next) : next
  }
  return failureOf(settled) || { kind: 'wait' }
}

/** Sign-in link from checkout that brings the shopper back to the current checkout URL. */
export function signInHref(prefix: string, currentPathAndSearch: string): string {
  const base = (prefix || '') + '/account/login'
  if (!currentPathAndSearch || !currentPathAndSearch.startsWith('/') || currentPathAndSearch.startsWith('//')) {
    return base
  }
  return base + '?return_to=' + encodeURIComponent(currentPathAndSearch)
}

/**
 * How address fields share a row, from the keys the form shows: first and
 * last name halves; city, state and ZIP thirds, or halves when one of them is
 * missing (a country without states). A lone field takes the whole row, so
 * no row keeps an empty column.
 */
export function fieldWidths(keys: string[]): Record<string, 'half' | 'third'> {
  const out: Record<string, 'half' | 'third'> = {}
  for (const group of [['first_name', 'last_name'], ['city', 'state', 'postcode']]) {
    const shown = group.filter((k) => keys.includes(k))
    if (shown.length < 2) continue
    for (const k of shown) out[k] = shown.length === 3 ? 'third' : 'half'
  }
  return out
}


// ----- EU legal places (checkout-layout.md "Merchant acknowledgements", "Final summary") -----

/** Whether the market puts any legal place on this checkout; without one the page draws exactly what it drew before. */
export const hasLegalPlaces = (c: Pick<Checkout, 'order_button_label' | 'show_final_summary' | 'acknowledgements' | 'policy_links' | 'policy_introduction'>) =>
  Boolean(c.order_button_label || c.show_final_summary || c.acknowledgements?.length || c.policy_links?.length || c.policy_introduction)

/** The input id of an acknowledgement box, the target of its error. */
export const acknowledgementId = (id: string) => inputId('acknowledgement', id)

/**
 * The boxes still checked after a newer checkout. A changed text or link comes with a new proof,
 * so that box starts unchecked again; a box no longer offered drops out.
 */
export const keepChecked = (checked: string[], boxes: Acknowledgement[] | undefined) => checked.filter((proof) => (boxes || []).some((b) => b.proof === proof))

/** Required boxes the shopper has not checked, as errors on the boxes themselves. */
export const missingAcknowledgements = (boxes: Acknowledgement[] | undefined, checked: string[], message: string) =>
  (boxes || []).filter((b) => b.required && !checked.includes(b.proof)).map((b) => ({ id: acknowledgementId(b.id), message }))

/** What a submit sends: the proofs of boxes checked in this checkout, in its order; never every proof on offer. */
export const acceptedProofs = (boxes: Acknowledgement[] | undefined, checked: string[]) => (boxes || []).filter((b) => checked.includes(b.proof)).map((b) => b.proof)

/** A policy link is a path on this store or a web address; anything else is not drawn as a link. */
export const policyHref = (url: unknown) => (typeof url === 'string' && ((url.startsWith('/') && !url.startsWith('//') && !url.startsWith('/\\')) || safeRedirect(url)) ? url : '')

/** What the shopper saw on the button: the total it pays and the market's button text. */
export type Shown = { total: number; label?: string }

/** Whether the final refresh changed what the shopper agreed to press: then they press again, knowingly. */
export const moved = (shown: Shown, now: Pick<Checkout, 'cart' | 'order_button_label'>) =>
  expectedTotal(now) !== shown.total || (now.order_button_label || '') !== (shown.label || '')

/** The line beside the button after such a change: the new total, else the button's new text. */
export function pressAgain(t: T, shown: Shown, now: Pick<Checkout, 'cart' | 'order_button_label'>, money: (amount: number) => string): string {
  if (expectedTotal(now) !== shown.total) return t('total_changed', { amount: money(expectedTotal(now)) })
  return now.order_button_label ? t('button_changed', { label: now.order_button_label }) : t('review_again')
}

/** What the summary shows: the cart's numbers, without shipping (and its tax) until an address is in. */
export function shownTotals(cart: Pick<Checkout['cart'], 'tax_total' | 'total' | 'shipping_total'>, selectedRates: Pick<Rate, 'taxes'>[], ready: boolean) {
  if (ready) return { tax: cart.tax_total, total: cart.total, ready: true }
  const shippingTax = selectedRates.reduce((sum, r) => sum + (r.taxes || 0), 0)
  return { tax: Math.max(0, cart.tax_total - shippingTax), total: cart.total - cart.shipping_total - shippingTax, ready: false }
}

function titleVariantWords(title: unknown): Set<string> {
  const text = String(title || '')
  const cut = text.lastIndexOf(' - ')
  if (cut < 0) return new Set()
  return new Set(text.slice(cut + 3).split(',').map((v) => v.trim().toLowerCase()).filter(Boolean))
}

/** A line's options: the cart's variation attributes, else Woo's "Product - Options" package name. */
export function variantText(checkout: Pick<Checkout, 'shipping_packages'>, item: Pick<CartItem, 'key' | 'title' | 'options'>): string {
  // Whole option values after the last " - " count case-insensitively, so product words like "Sweater" never hide "S".
  const said = titleVariantWords(item.title)
  if (Array.isArray(item.options) && item.options.length) {
    return item.options.map((o) => o && o.value).filter((v) => v && !said.has(String(v).trim().toLowerCase())).join(' / ')
  }
  for (const p of checkout.shipping_packages || []) for (const line of p.items || []) {
    if (line.key === item.key && typeof line.name === 'string' && line.name.startsWith(item.title + ' - ')) {
      const rest = line.name.slice(item.title.length + 3)
      if (!said.size) return rest
      return rest.split(',').map((v) => v.trim()).filter((v) => v && !said.has(v.toLowerCase())).join(' / ')
    }
  }
  return ''
}

/**
 * Whether the store places this order without the buyer's name and street: files only, and free or settled by the store
 * itself. An order on company terms or awaiting approval is neither, though the page collects no payment for it.
 */
export const waivesAddress = (c: Pick<Checkout, 'digital_only' | 'cart'> | null | undefined, methodId: string) =>
  Boolean(c?.digital_only && (c.cart.total === 0 || ['cod', 'bacs', 'cheque', 'merqa_test'].includes(methodId)))

const OFFLINE_METHODS = new Set(['bacs', 'cheque', 'cod', 'manual', 'company_terms'])
export const isOfflineMethod = (methodId: string | undefined) => OFFLINE_METHODS.has(String(methodId || '').toLowerCase())

/** Primary submit copy: PayPal redirect, offline order completion, free order completion, or payment (the checkout page's own word, or the payment element's sentence). */
export function submitLabel(
  t: T,
  opts: { method?: Pick<PaymentMethod, 'component'>; methodId?: string; needsPayment?: boolean; amount: string; page?: boolean; part?: PaymentPart },
): string {
  if (opts.method?.component === 'paypal') return t('paypal_submit')
  if (opts.part) return [t('pay_' + opts.part), opts.amount].filter(Boolean).join(' · ')
  if (opts.needsPayment === false || isOfflineMethod(opts.methodId)) return t('complete_order_amount', { amount: opts.amount })
  if (opts.page) return t('submit') + ' · ' + opts.amount
  return t('pay_amount', { amount: opts.amount })
}

/** Shopper-facing coupon refusal wording using the code as typed, never Woo's raw error message. */
export function couponError(t: T, status: number, code: string): string {
  if (status === 0) return t('network')
  const clean = code.trim()
  if (status >= 400 && status < 500 && clean) return t('coupon_refused', { code: clean })
  return t('coupon_failed')
}

function fieldLabelForSentence(label: string, locale?: string): string {
  const clean = label.replace(/\s*\*$/, '').trim()
  if (!clean || /^de(?![a-z])/i.test(locale || '')) return clean
  return /^[A-ZÀ-Ý][a-zà-ÿ]/.test(clean) ? clean[0]!.toLowerCase() + clean.slice(1) : clean
}

/** Required field message naming the specific field in the page's language. */
export function requiredFieldError(t: T, field: Pick<Field, 'key' | 'type' | 'label' | 'options'>, locale?: string): string {
  if (field.type === 'checkbox') return t('required')
  const name = fieldLabelForSentence(field.label, locale)
  if (!name) return t('required')
  const choose = field.key === 'country' || field.type === 'select' || field.type === 'country' || (field.key === 'state' && (field.options?.length ?? 0) > 0)
  return t(choose ? 'choose_field' : 'enter_field', { field: name })
}

/** Blocking banner copy when the cart needs shipping and the market has no shipping countries enabled. */
export function marketShippingProblem(t: T, form: Pick<CheckoutForm, 'countries' | 'shipping_countries'>, checkout: Pick<Checkout, 'needs_shipping'> | null | undefined): string {
  if (!checkout?.needs_shipping) return ''
  return form.countries.some((c) => form.shipping_countries.includes(c.code)) ? '' : t('market_no_shipping')
}

/** Preserves a saved unsupported shipping country in options with an explicit refusal error. */
export function shippingCountryState(t: T, form: Pick<CheckoutForm, 'countries' | 'shipping_countries'>, savedCode: string | undefined) {
  const shippable = countries(form, 'shipping')
  const code = String(savedCode || '').trim()
  if (!code) return { country: shippable[0]?.code || '', unsupported: false, error: '', options: shippable }
  if (shippable.some((c) => c.code === code)) return { country: code, unsupported: false, error: '', options: shippable }
  const existing = form.countries.find((c) => c.code === code)
  const option: Country = existing ?? { code, name: code, states: [] }
  return { country: code, unsupported: true, error: t('no_shipping_to_country', { country: option.name }), options: [...shippable, option] }
}

/** "3 months" in the page language, by the browser's own plural rules; Woo's period words are day, week, month and year. */
function period(locale: string, count: number, unit: string): string {
  try { return new Intl.NumberFormat(locale || 'en', { style: 'unit', unit, unitDisplay: 'long' }).format(count) } catch { return count + ' ' + unit }
}

/**
 * A subscription's term as Woo Subscriptions supplies it, as labelled values (no sentence to inflect per language):
 * the billing period, the length in billing periods (0 runs until cancelled) and a free trial.
 */
export function subscriptionTerm(t: T, s: NonNullable<CartItem['subscription']>, locale: string): string {
  return [
    t('subscription_period', { interval: period(locale, s.billing_interval || 1, s.billing_period) }),
    s.subscription_length > 0 ? t('subscription_length', { length: period(locale, s.subscription_length, s.billing_period) }) : t('subscription_ongoing'),
    s.trial_length && s.trial_period ? t('subscription_trial', { length: period(locale, s.trial_length, s.trial_period) }) : '',
  ].filter(Boolean).join(' · ')
}

export type ReviewItem = { customization?: CartItem['customization']; key: string; title: string; quantity: number; variant: string; characteristics: string; delivery: string; term: string; price: number }
/** A total row; a null amount is shipping still waiting for the address. */
export type ReviewRow = { label: string; amount: number | null; kind?: 'shipping' | 'tax_included'; note?: string }

// ----- Purchasing for a company (customer-workspace.md "Location tax and payment settings") -----
const filled = (a: Address | undefined) => Object.values(a || {}).some((v) => String(v ?? '').trim())
/** The location's own delivery address, which the buyer cannot change. */
export const fixedDelivery = (l: CompanyLocation | undefined) => Boolean(l && !l.flexible && filled(l.address))
export const fixedBilling = (l: CompanyLocation | undefined) => Boolean(l && filled(l.billing_address))
/** Neither a saved address nor one-time delivery: the address typed is for this order alone, as a draft. */
export const onceAddress = (l: CompanyLocation | undefined) => Boolean(l && !l.flexible && !filled(l.address))
export const needsReview = (l: CompanyLocation | undefined) => Boolean(l?.review || onceAddress(l))

/** Why a company order carries no tax, as the server decided; '' for the standard rules. */
export const taxStatus = (t: T, c: Pick<Checkout, 'company_tax_exempt' | 'company_reverse_charge'>) =>
  c.company_reverse_charge ? t('company_reverse_charge') : c.company_tax_exempt ? t('company_tax_exempt') : ''

/**
 * How an order on company terms can be placed: on the terms and, only where the server offers it, with a card for the
 * deposit. Nothing is collected for an order the store has yet to approve.
 */
export function companyMethods(t: T, form: Pick<CheckoutForm, 'payment_methods'>, c: Checkout, buyer: CompanyLocation, hosts: (c: string) => boolean): PaymentMethod[] {
  const review = needsReview(buyer)
  const terms = { id: 'company_terms', title: review ? t('company_review') : t('company_terms', { days: buyer.terms }), description: '', has_fields: false }
  const offered = c.payment_methods.filter((id) => id !== 'company_terms')
  return [terms, ...(review || !c.company_deposit ? [] : paymentMethods(form, { ...c, payment_methods: offered }, hosts).filter((m) => m.component === 'stripe'))]
}

/** The deposit as the checkout says it, paid by card or to the store; its amounts wait (null) with the total for the address and delivery. */
export function depositQuote(t: T, c: Checkout, known: boolean, locale: string, card = false) {
  if (!c.company_deposit) return null
  const buyer = c.company_locations?.find((l) => l.id === c.company_location_id)
  const { note, rows } = depositView(t, { ...c.company_deposit, received: card }, needsReview(buyer) ? 'draft' : 'quote', locale)
  return { note, rows: rows.map((r): ReviewRow => (known ? r : { ...r, amount: null })) }
}

/** The tax row's label: amounts shown with tax name the tax they hold instead of adding one more amount. */
export function taxLabel(t: T, included: boolean | undefined): string {
  return included ? t('tax_included') : t('tax')
}

/**
 * The final review placed directly before the placing control: each item with what the merchant says
 * about it, then the same rows and total as the summary, from the checkout's own amounts.
 */
export function reviewLines(t: T, c: Checkout, { ready, locale, card }: { ready: boolean; locale: string; card?: boolean }): { items: ReviewItem[]; rows: ReviewRow[]; total: number; deposit: ReturnType<typeof depositQuote> } {
  const cart = c.cart
  const items = cart.items.map((item): ReviewItem => ({
    ...(item.customization?.length ? { customization: item.customization } : {}),
    key: item.key, title: item.title, quantity: item.quantity, variant: variantText(c, item),
    characteristics: (item.characteristics || '').trim(),
    delivery: item.delivery_time ? (item.delivery_time.varies ? t('delivery_varies') : item.delivery_time.text ? t('delivery_time') + ' ' + item.delivery_time.text : '') : '',
    term: item.subscription ? subscriptionTerm(t, item.subscription, locale) : '',
    price: displayLine(item, item.key, cart.discount_display).price,
  }))
  const shown = shownTotals(cart, (c.shipping_packages || []).flatMap((p) => p.rates.filter((r) => r.selected)), ready)
  const known = shown.ready && shippingChosen(c)
  const rows: ReviewRow[] = [{ label: t('subtotal'), amount: cart.discount_display?.subtotal ?? cart.subtotal }]
  for (const d of cart.discount_display?.discounts ?? cart.discounts) if (d.amount) rows.push({ label: discountLabel(d, t('discount')), amount: -d.amount })
  if (c.needs_shipping) rows.push({ label: t('shipping'), amount: known ? cart.shipping_total : null, kind: 'shipping' })
  for (const fee of c.fees || []) rows.push({ label: fee.name, amount: fee.total })
  if (shown.tax) rows.push(cart.tax_included ? { label: taxLabel(t, true), amount: shown.tax, kind: 'tax_included' } : { label: t('tax'), amount: shown.tax })
  const status = taxStatus(t, c)
  if (status) {
    if (!shown.tax) rows.push({ label: t('tax'), amount: 0 })
    rows[rows.length - 1]!.note = status
  }
  return { items, rows, total: shown.total, deposit: depositQuote(t, c, known, locale, card) }
}
