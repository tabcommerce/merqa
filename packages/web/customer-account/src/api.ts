// The account API client (storefront-api.openapi.yaml "account"). Same
// origin, cookies only; the customer session never reaches script.

import type { CompanyPurchase, Deposit } from '../../deposits'
import { classify, isNetworkError, normalizeError, type ErrorClass } from '@project-w/errors/core'

import type { Change, NewCard, Payment, Purchases, Quote, Retry, Schedule } from './subscriptions'

export type Customer = { id: number; email: string; first_name: string; last_name: string; display_name: string }
/** creates_accounts: a first sign-in with a new address creates the account (Woo's store-wide setting). */
export type Account = {
  /** Where the customer may order for a company (customer-workspace.md); absent for everyone else. */
  company_locations?: CompanyLocation[]
  has_downloads?: boolean; signed_in: boolean; customer: Customer | null; creates_accounts?: boolean
}
/** An admin also sees every order of the location. An absent billing_address is the delivery address. */
export type CompanyLocation = {
  id: string; company: string; name: string; role: 'ordering' | 'admin'; terms: number; review: boolean; flexible: boolean; deposit_percent?: number
  address: Address; billing_address?: Address
}
/** CodeSent says how many seconds until another code may be asked for. */
export type CodeSent = { resend_after: number }

export type OrderPreview = { name: string; quantity: number; image: string }
export type OrderRow = {
  id: string; number: string; created_at: string; status: string; status_name: string
  total: number; currency: string; currency_decimals: number; total_formatted: string
  item_count: number; needs_payment: boolean; pay_url: string; items: OrderPreview[]
  shipment_state: ShipmentState
  /** Whose order it is and its split; absent on a personal order. */
  company_purchase?: CompanyPurchase | null; company_deposit?: Deposit | null
}
export type ShipmentState = 'none' | 'partial' | 'shipped'
export type CustomerField = { namespace: string; key: string; name: string; type: string; value: string | boolean }
export type WishlistItem = {
  product_id: number; title: string; url: string; image: string; price: number; price_varies: boolean
  tax_shipping_notice?: { tax: 'included' | 'excluded' | 'final'; shipping: 'calculated' | 'none'; shipping_url?: string; shipping_text?: string }
  delivery_time?: { text?: string; varies: boolean }
  unit_price?: { amount: number; reference: string; varies: boolean }
  lowest_prior_price?: number; compare_at: number | null; in_stock: boolean; variant_id: number
}
export type Wishlist = { items: WishlistItem[]; full: boolean; currency: string; currency_decimals: number }
export type Orders = { orders: OrderRow[]; page: number; pages: number; total: number }

export type OrderAddress = Partial<Record<'first_name' | 'last_name' | 'company' | 'address_1' | 'address_2' | 'city' | 'state' | 'state_code' | 'postcode' | 'country' | 'country_code' | 'phone', string>>
export type OrderLine = {
  digital?: boolean; virtual?: boolean
  id: number; product_id: number; variation_id: number; name: string; sku: string; quantity: number; subtotal: number; total: number; image: string
  attributes: { name: string; value: string }[]; refunded_quantity: number; returned_quantity: number
  /** The review this line can take (customer-account-pages.md "Product review entry"). */
  review: 'write' | 'edit' | 'none'
}
export type LineQuantity = { line_id: number; quantity: number }
export type Shipment = { id: string; status: 'shipped' | 'preparing'; carrier: string; tracking_number: string; tracking_url: string; shipped_at: string; items: LineQuantity[] }
export type ReturnStatus = 'open' | 'partially_received' | 'received' | 'closed' | 'cancelled'
export type OrderLink = { id: string; number: string; status?: string; status_name?: string }
export type OrderReturn = { id: string; status: ReturnStatus; created_at: string; items: (LineQuantity & { received: number })[]; replacement: OrderLink | null }
export type OrderRefund = { id: string; amount: number; reason: string; created_at: string; items: LineQuantity[] }
export type ServiceRequest = { id: string; kind: string; reason: string; response: string; created_at: string; status: string }
export type OrderDiscount = { title: string; code: string; amount: number }
export type Order = {
  /** A company order's split, in minor units; absent for every other order. */
  company_deposit?: Deposit | null
  company_purchase?: CompanyPurchase | null
  discount_display?: { subtotal: number; lines: Record<string, OrderDiscount[]>; discounts: OrderDiscount[] }
  id: string; number: string; status: string; status_name: string; created_at: string
  currency: string; currency_decimals: number; currency_symbol?: string
  email?: string; customer_note?: string; payment_method_title?: string; shipping_methods?: string[]
  needs_payment?: boolean; payment_instructions?: string
  /** An awaiting provider bank transfer (Mollie): what the shopper types into a banking app (order-received-page.md "Bank transfer"). */
  bank_transfer?: { reference: string; amount: number; currency: string; account_holder: string; iban: string; bic: string }
  /** Where the money stands (Bridge received order): paid, processing, awaiting_action, failed, disputed, refunded or none; absent from older Bridge plugins. */
  payment_state?: string
  totals: { subtotal: number; discount: number; shipping: number; tax: number; total: number; refunded: number }
  /** The order's amounts carry their tax: totals.tax is held in the total, never added to it. */
  tax_included?: boolean
  line_items: OrderLine[]
  shipments: Shipment[]; returns: OrderReturn[]; refunds: OrderRefund[]; replacement_for: OrderLink | null
  billing_address: OrderAddress; shipping_address: OrderAddress
  updates: { date: string; text: string; kind?: string; params?: Record<string, string> }[]
  service_requests: { can_return: boolean; can_cancel: boolean; requests: ServiceRequest[] }
  pay_url: string
  /** The withdrawal page with this order's number, in markets that offer it (withdrawal.md). */
  withdrawal_url?: string
  /** Where a pickup order is collected; its shipping address is that point (pickup-points.md). Absent otherwise. */
  pickup_point?: OrderPickup | null
}
export type OrderPickup = { carrier_name: string; name: string; type: string; street: string; house_number: string; postcode: string; city: string; country: string }

export type Address = Partial<Record<'first_name' | 'last_name' | 'company' | 'address_1' | 'address_2' | 'city' | 'state' | 'postcode' | 'country' | 'phone' | 'email', string>>
export type Country = { code: string; name: string; states: { code: string; name: string }[]; state_label?: string; postcode_label?: string }
export type Addresses = { billing: Address; shipping: Address; countries: { billing: Country[]; shipping: Country[] } }

export type Profile = { first_name: string; last_name: string; display_name: string }

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly details: { field?: string; message: string }[] = [],
  ) {
    super(message)
  }
  /** Worth trying again unchanged: the store, the network or the security check, not the input. */
  get retryable(): boolean {
    return this.status === 0 || this.status === 429 || this.status >= 500 || this.code.startsWith('challenge_')
  }
}

export interface AccountApi {
  state(): Promise<Account>
  /** sendCode emails a sign-in code (the same answer for every address). */
  downloads(input: { email?: string; code?: string }): Promise<import('../../downloads').PurchaseFile[]>
  downloadCode(email: string): Promise<CodeSent>
  sendCode(email: string): Promise<CodeSent>
  /** signIn signs in with the emailed code; a first sign-in creates the account. */
  signIn(email: string, code: string): Promise<Account>
  logout(): Promise<Account>
  /** sendEmailCode emails a code to a new address to confirm it. */
  sendEmailCode(email: string): Promise<CodeSent>
  /** changeEmail makes the confirmed address the account's email. */
  changeEmail(email: string, code: string): Promise<Account>
  purchases(): Promise<Purchases>
  changePurchase(id: string, body: Change): Promise<Purchases>
  quotePurchase(id: string, body: Schedule): Promise<Quote>
  replaceCard(id: string, body: NewCard): Promise<Purchases>
  purchasePayment(id: string, body: Retry | { order_number: string }): Promise<Payment>
  orders(page: number): Promise<Orders>
  order(id: string): Promise<Order>
  requestService(id: string, body: { kind: 'return' | 'cancel'; reason: string; idempotency_key: string }): Promise<Order>
  addresses(): Promise<Addresses>
  saveAddress(type: 'billing' | 'shipping', address: Address): Promise<Addresses>
  saveProfile(profile: Profile): Promise<Account>
  fields(): Promise<CustomerField[]>
  /** wishlist is the customer's saved products, newest first. */
  wishlist(): Promise<Wishlist>
  /** removeFromWishlist takes one product out of the saved list. */
  removeFromWishlist(productId: number): Promise<void>
  /** buyAgain puts an order's items back in the cart; the count that could be added. */
  buyAgain(lines: { product_id: number; variation_id: number; quantity: number }[]): Promise<number>
}

type ProofAction = 'account_code' | 'sign_in' | 'email_code' | 'email_change' | 'payment'

type Options = {
  fetch?: typeof fetch
  /** A fresh challenge token, or null when the page has no challenge client (local, open source). */
  challenge?: () => Promise<string | null>
  /** The session has ended: the app goes back to sign in. */
  onSignedOut: () => void
}

declare global {
  interface Window {
    MerqaTurnstile?: () => Promise<string>
    MerqaChallenge?: { take: (action: ProofAction) => Promise<string> }
  }
}

function pageChallenge(): Promise<string | null> {
  return typeof window !== 'undefined' && window.MerqaTurnstile ? window.MerqaTurnstile() : Promise.resolve(null)
}

export function createApi(config: { market: string; locale_code: string }, options: Options): AccountApi {
  const doFetch = options.fetch ?? fetch.bind(globalThis)
  const challenge = options.challenge ?? pageChallenge
  const query = new URLSearchParams()
  if (config.market) query.set('market', config.market)
  if (config.locale_code) query.set('locale', config.locale_code)

  async function call<T>(method: string, path: string, body?: unknown, opts: { challenge?: ProofAction; extra?: Record<string, string> } = {}): Promise<T> {
    const q = new URLSearchParams(query)
    for (const [k, v] of Object.entries(opts.extra ?? {})) q.set(k, v)
    const headers: Record<string, string> = { Accept: 'application/json' }
    if (body !== undefined) headers['Content-Type'] = 'application/json'
    let response: Response
    try {
      if (opts.challenge) {
        const proof = !options.challenge && typeof window !== 'undefined' ? window.MerqaChallenge : undefined
        const token = proof ? await proof.take(opts.challenge) : await challenge()
        if (token) headers[proof ? 'X-Merqa-PoW-Proof' : 'X-Merqa-Turnstile-Token'] = token
        else if (opts.challenge === 'payment') throw new ApiError(403, 'payment_challenge_required', '')
      }
      response = await doFetch(`/api/storefront/v1/account${path}${q.size ? '?' + q : ''}`, {
        method, headers, credentials: 'same-origin', body: body === undefined ? undefined : JSON.stringify(body),
      })
    } catch (err) {
      if (err instanceof ApiError) throw err
      throw new ApiError(0, 'network', 'network error')
    }
    const payload = (await response.json().catch(() => ({}))) as { data?: T; error?: { code?: string; message?: string; details?: { field?: string; message: string }[] } }
    if (!response.ok) {
      const e = payload.error ?? {}
      const error = new ApiError(response.status, e.code ?? 'error', e.message ?? response.statusText, e.details ?? [])
      // Only a definite challenge refusal can repeat a payment submission.
      if (response.status === 403 && error.code === 'payment_challenge_required' && !opts.challenge &&
        method === 'POST' && /^\/purchase-contracts\/[^/]+\/(payment|retry|card)$/.test(path)) {
        return call<T>(method, path, body, { challenge: 'payment' })
      }
      if (error.code === 'sign_in_required') options.onSignedOut()
      throw error
    }
    return payload.data as T
  }

  const contract = (id: string) => '/purchase-contracts/' + encodeURIComponent(id)
  return {
    purchases: () => call('GET', '/purchase-contracts'),
    changePurchase: (id, body) => call('POST', contract(id) + '/actions', body),
    quotePurchase: (id, body) => call('POST', contract(id) + '/quote', body),
    replaceCard: (id, body) => call('POST', contract(id) + '/card', body),
    purchasePayment: (id, body) => call('POST', contract(id) + ('payment_method' in body ? '/retry' : '/payment'), body),
    state: () => call('GET', ''),
    downloads: (input) => call('POST', '/downloads', input),
    downloadCode: (email) => call('POST', '/downloads/code', { email }, { challenge: 'account_code' }),
    sendCode: (email) => call('POST', '/code', { email }, { challenge: 'account_code' }),
    signIn: (email, code) => call('POST', '/sign-in', { email, code }, { challenge: 'sign_in' }),
    logout: () => call('POST', '/logout', {}),
    sendEmailCode: (email) => call('POST', '/email/code', { email }, { challenge: 'email_code' }),
    changeEmail: (email, code) => call('POST', '/email', { email, code }, { challenge: 'email_change' }),
    orders: (page) => call('GET', '/orders', undefined, { extra: page > 1 ? { page: String(page) } : {} }),
    order: (id) => call('GET', `/orders/${encodeURIComponent(id)}`),
    requestService: (id, body) => call('POST', `/orders/${encodeURIComponent(id)}/requests`, body),
    addresses: () => call('GET', '/addresses'),
    saveAddress: (type, address) => call('PUT', `/addresses/${type}`, address),
    saveProfile: (profile) => call('PUT', '/profile', profile),
    fields: () => call<{ fields: CustomerField[] }>('GET', '/fields').then((d) => d.fields),
    wishlist: () => call<Wishlist>('GET', '/wishlist'),
    removeFromWishlist: async (productId) => {
      const response = await doFetch(`/api/storefront/v1/wishlist/items/${productId}`, {
        method: 'DELETE', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      })
      if (response.status === 401) options.onSignedOut()
      if (!response.ok) throw new ApiError(response.status, 'wishlist_unavailable', '')
    },
    buyAgain: async (lines) => {
      // One add per line through the store's cart API; a product no longer sold is skipped.
      let added = 0
      for (const line of lines) {
        const response = await doFetch(`/api/storefront/v1/cart/items${query.size ? '?' + query : ''}`, {
          method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
          body: JSON.stringify({ id: line.variation_id || line.product_id, quantity: Math.max(1, line.quantity) }),
        }).catch(() => null)
        if (response?.ok) added++
      }
      return added
    },
  }
}

// Woo's field names in refusals, as the forms name their fields.
const fieldNames: Record<string, string> = {
  account_email: 'email', account_first_name: 'first_name', account_last_name: 'last_name', account_display_name: 'display_name',
}

const LOCALIZED_ERROR_CODES = new Set([
  'invalid_email',
  'invalid_code',
  'code_limit',
  'rate_limited',
  'challenge_required',
  'challenge_unavailable',
  'account_unavailable',
  'network',
])

// The API's schema check, written for developers ("expected length >= 3"): never shown to a shopper.
const VALIDATOR_TEXT = /^(expected |unexpected property|validation failed|must |value must )/i

/** One shopper sentence per error class, from the theme's customer.* strings (the server's text is never shown). */
const CLASS_KEYS: Record<ErrorClass, string> = {
  field: 'errors.fields',
  refused: 'errors.refused',
  permission: 'errors.refused',
  conflict: 'errors.refused',
  blocked: 'errors.account_unavailable',
  plan: 'errors.account_unavailable',
  failed: 'account.error',
  unconfirmed: 'account.error',
  rate_limited: 'errors.rate_limited',
  missing: 'account.not_found',
  session: 'account.signed_out',
  aborted: 'account.error',
}

export type FormErrors = { text: string; fields: Record<string, string>; banner: string | null }

/** The key of the sentence for a failure: a code the theme words itself, else its class's sentence. */
export function errorKey(error: unknown): string {
  if (error instanceof ApiError && LOCALIZED_ERROR_CODES.has(error.code)) return 'errors.' + error.code
  if (isNetworkError(error) || (error instanceof ApiError && error.code === 'network')) return 'errors.network'
  if (!(error instanceof ApiError)) return 'account.error'
  const n = normalizeError(error)
  // Fields this form can mark make it a field error even when the code is a refusal.
  const cls = n.fields.some((f) => f.path && f.path !== 'form') ? 'field' : classify(n).cls
  return CLASS_KEYS[cls]
}

/** The shopper sentence for a failure, in the theme's language. */
export function errorText(error: unknown, t: (key: string) => string): string {
  return t(errorKey(error))
}

/** formErrors is a refusal as a form shows it: one sentence, and messages by field. */
/** Maps server field errors onto visible controls and flags unrendered failures in `banner`. */
export function formErrors(error: unknown, t: (key: string) => string, knownFields?: ReadonlySet<string>): FormErrors {
  const fields: Record<string, string> = {}
  if (error instanceof ApiError) {
    for (const d of error.details) {
      if (!d.field || d.field === 'form') continue
      let name = d.field.replace(/^body\./, '').replace(/^(billing|shipping)_/, '')
      name = fieldNames[d.field] ?? name
      // Woo's own field reasons are written for shoppers; the schema check's are not.
      if (!(name in fields)) fields[name] = d.message && !VALIDATOR_TEXT.test(d.message) ? d.message : t('errors.field')
    }
  }
  const text = errorText(error, t)
  const keys = Object.keys(fields)
  const unrendered = keys.length === 0 || (knownFields !== undefined && keys.some((k) => !knownFields.has(k)))
  return { text, fields, banner: unrendered ? text : null }
}

/** Signs the customer out; keeps the active session intact and reports the error on failure. */
export async function performSignOut(
  api: { logout: () => Promise<Account> },
  setAccount: (state: Account) => void,
  navigate: (to: string, opts?: { replace?: boolean }) => void,
  onError: (message: string) => void,
  t: (key: string) => string,
  homeUrl: string,
): Promise<boolean> {
  try {
    setAccount(await api.logout())
    navigate(homeUrl, { replace: true })
    return true
  } catch (err) {
    onError(errorText(err, t))
    return false
  }
}
