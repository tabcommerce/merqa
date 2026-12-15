// The thank-you page's decisions, free of the DOM so model.test.ts can prove them: what the order's
// status means for the shopper, how addresses and amounts read, and the page's words.
// Data shape: storefront-api "OrderReceipt" (Bridge OrderReceived::summary, the account's order too).
import { discountLabel } from '../model'
import { pointLine } from '../pickup'
import { pluralKey } from '../strings'
import type { DiscountDisplay } from '../types'

export type Address = Record<string, string>
export type ReceiptLine = {
  name: string
  quantity: number
  subtotal?: number
  total: number
  image: string
  attributes: { name: string; value: string }[]
}
export type ReceiptOrder = {
  confirmation_sent?: boolean
  number: string
  status: string
  status_name: string
  created_at?: string
  email: string
  currency: string
  currency_decimals: number
  payment_method?: string
  payment_method_title: string
  payment_instructions: string
  /**
   * Where the money stands, decided by Bridge from the Woo order (order-received-page.md "Payment state"): paid,
   * processing, awaiting_action, failed, disputed, refunded or none. Absent from Bridge plugins older than the field.
   */
  payment_state?: string
  bank_accounts: Record<string, string>[]
  /** An awaiting provider bank transfer (Mollie): what the shopper types into a banking app (order-received-page.md "Bank transfer"). */
  bank_transfer?: BankTransfer
  needs_payment?: boolean
  shipping_methods: string[]
  billing_address: Address
  shipping_address: Address
  customer_note: string
  line_items: ReceiptLine[]
  discount_display?: DiscountDisplay
  totals: { subtotal: number; discount: number; shipping: number; tax: number; total: number; refunded: number }
  /** The order's lines, subtotal, discount and shipping carry their tax: totals.tax is held in the total. */
  tax_included?: boolean
  /** The withdrawal page with this order's number, in markets that offer it (withdrawal.md). */
  withdrawal_url?: string
  /** Where a pickup order is collected; its shipping address is that point (pickup-points.md). Absent otherwise. */
  pickup_point?: ReceiptPickup | null
}
export function confirmationRecipient(order: ReceiptOrder): string {
  return order.confirmation_sent ? order.email : ''
}

export type ReceiptPickup = { carrier_name: string; name: string; type: string; street: string; house_number: string; postcode: string; city: string; country: string }

/**
 * Where the order goes, as the details show it: a pickup order's point and who collects it (never the point's street as
 * the shopper's address, and billing never "same as shipping" for it), else the shipping address.
 */
export function delivery(o: Pick<ReceiptOrder, 'shipping_address' | 'billing_address' | 'pickup_point'>) {
  const p = o.pickup_point
  const a = o.shipping_address || {}
  if (!p) {
    const lines = addressLines(a)
    return { label: 'shipping_address', lines, collector: '', same: lines.length > 0 && sameAddress(a, o.billing_address) }
  }
  return { label: 'pickup_point', lines: [p.name, p.carrier_name, pointLine(p)].filter(Boolean), collector: [a.first_name, a.last_name].filter(Boolean).join(' '), same: false }
}

export type BankTransfer = { reference: string; amount: number; currency: string; account_holder: string; iban: string; bic: string }

export type View =
  | { state: 'loading' | 'missing' | 'error' | 'login_required' }
  | { state: 'verify_email'; failed?: boolean }
  | { state: 'order'; order: ReceiptOrder }

/** What the receipt API's answer means for the page. Missing order and wrong key are both 404. */
export function answerView(status: number, body: any): View {
  if (status === 404) return { state: 'missing' }
  const data = status === 200 && body ? body.data : null
  if (data?.state === 'order' && data.order) return { state: 'order', order: data.order }
  if (data?.state === 'verify_email') return { state: 'verify_email', failed: Boolean(data.failed) }
  if (data?.state === 'login_required') return { state: 'login_required' }
  return { state: 'error' }
}

/**
 * Whether the page is in the theme's two columns: the order is, and so is its loading shape (most
 * visits end on the order, and the shell draws that layout); every other state is one column.
 */
export function twoColumns(state: View['state']): boolean {
  return state === 'order' || state === 'loading'
}

export type Stage = 'confirmed' | 'awaiting_payment' | 'bank_processing' | 'disputed' | 'failed' | 'on_hold' | 'cancelled' | 'refunded' | 'other'

/**
 * Bridge's fixed sentences for a Stripe Connect SEPA debit it holds (OrderReceived::summary). Only a receipt from a Bridge
 * plugin older than payment_state is read through them; Bridge keeps sending them for such pages.
 */
const BANK_PROCESSING = 'Your order has been received. Your bank is processing the SEPA Direct Debit. No further payment is needed.'
const BANK_DISPUTED = 'Your bank has disputed this debit. Contact the store about your order.'

/** The stage each payment_state reads as; none (and an unknown value) leave it to the order. */
const BY_PAYMENT_STATE: Record<string, Stage> = {
  paid: 'confirmed', processing: 'bank_processing', awaiting_action: 'awaiting_payment', failed: 'failed', disputed: 'disputed', refunded: 'refunded',
}
const known = (state: string | undefined): state is string => state === 'none' || (!!state && Object.prototype.hasOwnProperty.call(BY_PAYMENT_STATE, state))

/** A bank debit's own state from an older Bridge's sentences, or '' for every other order. */
function bankStage(o: Pick<ReceiptOrder, 'payment_instructions'>): '' | 'bank_processing' | 'disputed' {
  const said = (o.payment_instructions || '').trim()
  return said === BANK_DISPUTED ? 'disputed' : said === BANK_PROCESSING ? 'bank_processing' : ''
}

type StageFacts = Pick<ReceiptOrder, 'status' | 'payment_instructions' | 'bank_accounts' | 'payment_state'>

/**
 * The gateway's instructions as the page shows them: a bank debit's state is told as the stage instead, and a provider
 * bank transfer by its values (transferRows), never by Bridge's English sentence.
 */
export function shownInstructions(o: Pick<ReceiptOrder, 'payment_instructions' | 'payment_state' | 'bank_transfer'>): string {
  if (transfer(o)) return ''
  if (known(o.payment_state)) return o.payment_state === 'processing' || o.payment_state === 'disputed' ? '' : o.payment_instructions || ''
  return bankStage(o) ? '' : o.payment_instructions || ''
}

/**
 * Where the order stands, in the shopper's terms. Bridge's payment_state decides when it is there; otherwise (an older
 * Bridge plugin) the order's status and Bridge's debit sentences, as before.
 */
export function stage(o: StageFacts): Stage {
  if (known(o.payment_state)) {
    if (o.payment_state !== 'none') return BY_PAYMENT_STATE[o.payment_state] ?? statusStage(o)
    // Nothing to say about money: the order's own status. A hold here is the store's, never a payment wait.
    return o.status === 'cancelled' ? 'cancelled' : o.status === 'on-hold' ? 'on_hold' : o.status === 'refunded' ? 'refunded' : 'other'
  }
  return statusStage(o)
}

/**
 * The stage from the order's status alone. Woo puts bank transfer and cheque orders on hold until the money arrives
 * (their instructions say how to pay); any other hold is the store's.
 */
function statusStage(o: StageFacts): Stage {
  // A disputed debit is the store's to resolve whatever the order's status; an accepted debit waits on the bank.
  const bank = bankStage(o)
  if (bank === 'disputed' || (bank === 'bank_processing' && o.status === 'on-hold')) return bank
  switch (o.status) {
    case 'processing':
    case 'completed':
      return 'confirmed'
    case 'pending':
      return 'awaiting_payment'
    case 'on-hold':
      return o.payment_instructions || o.bank_accounts?.length ? 'awaiting_payment' : 'on_hold'
    case 'failed':
      return 'failed'
    case 'cancelled':
      return 'cancelled'
    case 'refunded':
      return 'refunded'
  }
  return 'other'
}

const transfer = (o: Pick<ReceiptOrder, 'bank_transfer'>): BankTransfer | null => {
  const b = o.bank_transfer
  return b && typeof b === 'object' && typeof b.iban === 'string' && b.iban !== '' ? b : null
}

/** The bank accounts to show: none beside a provider transfer, whose own rows already name its account. */
export function shownAccounts(o: Pick<ReceiptOrder, 'bank_accounts' | 'bank_transfer'>): Record<string, string>[] {
  return transfer(o) ? [] : (o.bank_accounts || []).filter((a) => Object.values(a).some(Boolean))
}

export type TransferRow = { key: 'transfer_amount' | 'transfer_reference' | 'transfer_holder' | 'iban' | 'bic'; shown: string; copy: string }
export type BankAccountRow = { key: string; shown: string; copy: string }

function plainAmount(amount: number, decimals: number | undefined, locale: string): string {
  const digits = Number.isInteger(decimals) ? (decimals as number) : 2
  let plain = (amount / 10 ** digits).toFixed(digits)
  try { plain = new Intl.NumberFormat(locale || 'en', { minimumFractionDigits: digits, maximumFractionDigits: digits, useGrouping: false }).format(amount / 10 ** digits) } catch { /* keep the plain number */ }
  return plain
}

function formatIban(raw: string): { shown: string; copy: string } {
  const copy = raw.replace(/\s+/g, '')
  return { shown: copy.replace(/(.{4})(?=.)/g, '$1 '), copy }
}

/**
 * A provider transfer as the values a banking app asks for, in the order it asks: the amount (shown in the order currency,
 * copied as a plain number in the page's language), the reference, the holder, the IBAN (grouped in fours for reading,
 * copied without spaces) and the BIC. Empty values are left out.
 */
export function transferRows(o: Pick<ReceiptOrder, 'bank_transfer' | 'currency_decimals'>, money: (minor: number) => string, locale: string): TransferRow[] {
  const b = transfer(o)
  if (!b) return []
  const iban = formatIban(b.iban)
  const rows: TransferRow[] = [
    { key: 'transfer_amount', shown: Number.isFinite(b.amount) && b.amount > 0 ? money(b.amount) : '', copy: plainAmount(b.amount, o.currency_decimals, locale) },
    { key: 'transfer_reference', shown: b.reference, copy: b.reference },
    { key: 'transfer_holder', shown: b.account_holder, copy: b.account_holder },
    { key: 'iban', shown: iban.shown, copy: iban.copy },
    { key: 'bic', shown: b.bic, copy: b.bic },
  ]
  return rows.filter((r) => r.shown)
}

/** Shop-configured bank transfer account details paired with the order total and order number reference. */
export function bankAccountRows(
  o: Pick<ReceiptOrder, 'number' | 'totals' | 'currency_decimals' | 'bank_accounts' | 'bank_transfer'>,
  money: (minor: number) => string,
  locale: string,
): BankAccountRow[] {
  const accounts = shownAccounts(o)
  if (!accounts.length) return []
  const rows: BankAccountRow[] = []
  const total = o.totals?.total
  if (Number.isFinite(total) && total > 0) {
    rows.push({ key: 'transfer_amount', shown: money(total), copy: plainAmount(total, o.currency_decimals, locale) })
  }
  if (o.number) rows.push({ key: 'transfer_reference', shown: '#' + o.number, copy: o.number })
  for (const [k, v] of Object.entries(accounts[0]!)) {
    if (!v) continue
    if (k === 'iban') {
      const iban = formatIban(v)
      rows.push({ key: 'iban', shown: iban.shown, copy: iban.copy })
    } else {
      rows.push({ key: k, shown: v, copy: v })
    }
  }
  return rows
}

/** The order's pay page, named by its key alone (order-numbers.md), when Woo would take a payment now. */
export function payURL(o: Pick<ReceiptOrder, 'needs_payment'>, prefix: string, key: string): string {
  if (!o.needs_payment || !key) return ''
  return prefix + '/checkouts/pay?key=' + encodeURIComponent(key)
}

/** Account order status link for the shopper in the current market prefix. */
export function orderAccountHref(prefix: string, orderNumber: string): string {
  const base = (prefix || '') + '/account'
  if (!orderNumber) return base
  return base + '/orders/' + encodeURIComponent(orderNumber)
}

/** The order's withdrawal shortcut: a path on this store, or none (the market has the function off). */
export function withdrawalHref(o: Pick<ReceiptOrder, 'withdrawal_url'>): string {
  const url = o.withdrawal_url || ''
  return url.startsWith('/') && !url.startsWith('//') && !url.startsWith('/\\') ? url : ''
}

/** An address as it is written on a parcel (the account center's order page reads the same). */
export function addressLines(a: Address | undefined): string[] {
  if (!a) return []
  return [
    [a.first_name, a.last_name].filter(Boolean).join(' '),
    a.company,
    a.address_1,
    a.address_2,
    [a.city, [a.state, a.postcode].filter(Boolean).join(' ')].filter(Boolean).join(', '),
    a.country,
    a.phone,
  ].filter((line): line is string => Boolean(line && line.trim()))
}

/** Two addresses that read the same (billing that repeats shipping says so instead). */
export function sameAddress(a: Address | undefined, b: Address | undefined): boolean {
  const x = addressLines(a).filter((l) => l !== a?.phone)
  const y = addressLines(b).filter((l) => l !== b?.phone)
  return x.length > 0 && x.join('\n') === y.join('\n')
}

export type Row =
  | { kind: 'subtotal' | 'shipping' | 'tax' | 'tax_included' | 'refunded'; amount: number }
  | { kind: 'discount'; label?: string; amount: number }

/** The amounts under the items: each discount once (as at checkout), shipping when something ships. */
export function rows(o: Pick<ReceiptOrder, 'totals' | 'discount_display' | 'shipping_methods' | 'tax_included'>): Row[] {
  const t = o.totals
  const out: Row[] = [{ kind: 'subtotal', amount: o.discount_display?.subtotal ?? t.subtotal }]
  if (o.discount_display) {
    for (const d of o.discount_display.discounts) if (d.amount > 0) out.push({ kind: 'discount', label: discountLabel(d, ''), amount: -d.amount })
  } else if (t.discount) out.push({ kind: 'discount', amount: -t.discount })
  if (o.shipping_methods?.length || t.shipping) out.push({ kind: 'shipping', amount: t.shipping })
  // Amounts shown with tax name the tax the total holds (tax_included); it is not one more amount to add.
  if (t.tax) out.push({ kind: o.tax_included ? 'tax_included' : 'tax', amount: t.tax })
  if (t.refunded) out.push({ kind: 'refunded', amount: -t.refunded })
  return out
}

/** A line's options, leaving out values its name already says (Woo names variations by them). */
export function variant(line: Pick<ReceiptLine, 'name' | 'attributes'>): string {
  // Whole words only: a size "S" is not said by "Shirt".
  const words = ' ' + line.name.toLowerCase().split(/[\s,/()–-]+/).join(' ') + ' '
  const said = (v: string) => words.includes(' ' + v.toLowerCase().split(/[\s,/()–-]+/).join(' ') + ' ')
  return (line.attributes || []).map((a) => a.value).filter((v) => v && !said(v)).join(' / ')
}

export function date(value: string | undefined, locale: string): string {
  const d = new Date(value || '')
  if (!value || Number.isNaN(d.getTime())) return ''
  try {
    return new Intl.DateTimeFormat(locale || 'en', { dateStyle: 'long' }).format(d)
  } catch {
    return d.toISOString().slice(0, 10)
  }
}

// ----- Words -----

/**
 * Every receipt string in English. A theme's order_received.* translations arrive as receipt_*, and its
 * customer.order.status_* as receipt_status_*;
 * words the checkout also uses (summary, totals) fall back to its checkout.* translations
 * (the page data carries those unprefixed).
 */
export const defaults: Record<string, string> = {
  title: 'Order confirmation', loading: 'Loading your order…',
  number: 'Order {{ number }}', placed: 'Placed {{ date }}',
  thank_you: 'Thank you for your order!', thank_you_name: 'Thank you, {{ name }}!',
  confirmed_title: 'Your order is confirmed', confirmation: 'We’ve sent a confirmation to {{ email }}.',
  pending_title: 'Waiting for your payment', pending_text: 'Your order is reserved. It will be confirmed once your payment arrives.',
  failed_title: 'Your payment didn’t go through', failed_text: 'Your order is saved. Try paying again to complete it.',
  bank_processing_title: 'Your bank is processing the payment', bank_processing_text: 'Your order is placed. Your bank usually completes the SEPA Direct Debit within a few business days. You don’t need to pay again.', disputed_title: 'This payment is disputed', disputed_text: 'Contact the store about your order.',
  on_hold_title: 'Your order is on hold', on_hold_text: 'The store will review your order and email you when it is confirmed.',
  cancelled_title: 'This order was cancelled', refunded_title: 'This order was refunded',
  status: 'Order status: {{ status }}', pay: 'Pay now', instructions: 'How to pay',
  transfer_text: 'Transfer the amount below with this reference. Your order ships once the money arrives.', transfer_amount: 'Amount', transfer_reference: 'Reference', transfer_holder: 'Account holder', copy: 'Copy', copied: 'Copied', copy_label: 'Copy {{ label }}',
  account_name: 'Account name', bank_name: 'Bank', account_number: 'Account number', sort_code: 'Sort code / routing number', iban: 'IBAN', bic: 'BIC / SWIFT',
  details: 'Order details', contact: 'Contact information', shipping_address: 'Shipping address', pickup_point: 'Pickup point', collected_by: 'Collected by', billing_address: 'Billing address', same_address: 'Same as shipping address',
  shipping_method: 'Shipping method', payment_method: 'Payment method', note: 'Order note',
  summary: 'Order summary', subtotal: 'Subtotal', discount: 'Discount', shipping: 'Shipping', tax: 'Tax', tax_included: 'VAT included', total: 'Total', refunded: 'Refunded', free: 'Free',
  items_one: '{count} item', items_other: '{count} items', quantity: 'Quantity {count}', show_summary: 'Show order summary', hide_summary: 'Hide order summary',
  continue: 'Continue shopping', view_order: 'View order in account', withdraw: 'Withdraw from contract here', payment: 'Payment', preview_item: 'Sample product', preview_item_2: 'Another product', preview_rate: 'Standard shipping',
  verify_title: 'Confirm your email address', verify_text: 'To see this order, enter the email address it was placed with.', verify_failed: 'That email address doesn’t match this order.', email: 'Email address', verify: 'Show my order',
  login_title: 'Sign in to see this order', login_text: 'This order belongs to a customer account. Sign in to that account to see it.', login: 'Sign in',
  missing: 'Order not found', missing_text: 'Check the link in your order confirmation email.',
  unavailable: 'Your order could not be loaded', unavailable_text: 'Check your connection and try again.', retry: 'Try again',
}

export type T = ((key: string, vars?: Record<string, string | number>) => string) & {
  /** The page heading: by the shopper's first name, unless only the plain thank-you is translated. */
  heading: (name: string) => string
}

export function translator(strings: Record<string, string> | undefined, locale?: string): T {
  const s = strings || {}
  const own = (key: string) => s['receipt_' + key] || ''
  const fill = (text: string, vars?: Record<string, string | number>) =>
    text.replace(/\{\{\s*(\w+)\s*\}\}|\{(\w+)\}/g, (_, a: string, b: string) => {
      const v = vars?.[a || b]
      return v === undefined ? '' : String(v)
    })
  const word = (key: string) => own(key) || s[key]
  const t = ((key, vars) => {
    const form = pluralKey(locale, key, vars?.count)
    return fill((form && word(form)) || word(key) || defaults[key] || key, vars)
  }) as T
  t.heading = (name) => (name && (own('thank_you_name') || !own('thank_you')) ? t('thank_you_name', { name }) : t('thank_you'))
  return t
}

/** The order's status in the shopper's words (the theme's customer.order.status_*), else the server's English name. */
export function statusName(o: Pick<ReceiptOrder, 'status' | 'status_name'>, t: T): string {
  const key = 'status_' + o.status.replace('-', '_'), name = t(key)
  return name === key ? o.status_name : name
}

// ----- Editor preview -----

/** The order the theme editor shows: the store's currency, two lines, a discount and shipping. */
export function sampleOrder(currency: string, decimals: number, names: { first: string; second: string; rate: string; payment: string }): ReceiptOrder {
  const unit = 10 ** decimals
  const address = { first_name: 'Alex', last_name: 'Morgan', address_1: '100 Market Street', city: 'San Francisco', state: 'California', postcode: '94105', country: 'United States' }
  return {
    number: '10001', status: 'processing', status_name: 'Processing', created_at: new Date().toISOString(),
    email: 'alex@example.com', currency, currency_decimals: decimals,
    payment_method: 'sample', payment_method_title: names.payment, payment_instructions: '', bank_accounts: [], needs_payment: false,
    shipping_methods: [names.rate], billing_address: { ...address }, shipping_address: { ...address }, customer_note: '',
    line_items: [
      { name: names.first, quantity: 1, total: 48 * unit, image: '', attributes: [{ name: 'Size', value: 'M' }] },
      { name: names.second, quantity: 2, total: 36 * unit, image: '', attributes: [] },
    ],
    totals: { subtotal: 84 * unit, discount: 0, shipping: 5 * unit, tax: 0, total: 89 * unit, refunded: 0 },
  }
}
