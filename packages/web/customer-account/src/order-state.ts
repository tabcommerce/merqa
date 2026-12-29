import type { CompanyPayment, Order, OrderLine, OrderRow, ShipmentState } from './api'
import type { T } from './strings'
import { isDraft } from '../../deposits'

// What the order status page says about an order: its stage (Woo's status
// read with its shipments) and what is left to ship. Pure, so every Woo
// state has a test (order-state.test.ts).

export type Stage =
  | { kind: 'unpaid' }
  | { kind: 'failed' }
  | { kind: 'on_hold' }
  /** A bank payment is on its way (payment_state processing): nothing to pay. */
  | { kind: 'bank_processing' }
  /** The bank disputed the payment (payment_state disputed): the store's to resolve. */
  | { kind: 'disputed' }
  | { kind: 'cancelled' }
  | { kind: 'refunded' }
  /** step: 0 placed, 1 being prepared, 2 shipped (all or part), 3 completed. */
  | { kind: 'progress'; step: 0 | 1 | 2 | 3; shipping: ShipmentState }
  /** A status a plugin added: Woo's label, no progress. */
  | { kind: 'other' }

/**
 * Where the money stands decides first when Bridge says (payment_state, order-received-page.md "Payment state"):
 * a bank still processing, a dispute, or a payment the shopper still has to make. Paid, none and refunded (and an
 * older Bridge without the field, or a value this page does not know) leave it to the order's status.
 */
export function stage(o: Pick<Order, 'status' | 'needs_payment' | 'shipments' | 'line_items' | 'payment_state'>): Stage {
  if (o.payment_state === 'processing') return { kind: 'bank_processing' }
  if (o.payment_state === 'disputed') return { kind: 'disputed' }
  if (o.payment_state === 'awaiting_action' && (o.status === 'pending' || o.status === 'on-hold')) return { kind: 'unpaid' }
  switch (o.status) {
    case 'pending':
      return { kind: 'unpaid' }
    case 'failed':
      return { kind: 'failed' }
    case 'on-hold':
      return { kind: 'on_hold' }
    case 'cancelled':
      return { kind: 'cancelled' }
    case 'refunded':
      return { kind: 'refunded' }
    case 'completed':
      return { kind: 'progress', step: 3, shipping: shipping(o) }
    case 'processing': {
      const s = shipping(o)
      return { kind: 'progress', step: s === 'none' ? 1 : 2, shipping: s }
    }
  }
  return { kind: 'other' }
}

/** Units of a line still owed to the customer: refunded and returned units are not. */
export function owed(line: OrderLine): number {
  if (line.virtual) return 0
  return Math.max(0, line.quantity - (line.refunded_quantity ?? 0) - (line.returned_quantity ?? 0))
}

/** Units per line in shipments of one status. */
export function units(o: Pick<Order, 'shipments'>, status: 'shipped' | 'preparing'): Map<number, number> {
  const out = new Map<number, number>()
  for (const s of o.shipments ?? []) {
    if (s.status !== status) continue
    for (const i of s.items) out.set(i.line_id, (out.get(i.line_id) ?? 0) + i.quantity)
  }
  return out
}

/** none, partial or shipped: shipped units against what is owed (as the Bridge's order rows). */
export function shipping(o: Pick<Order, 'shipments' | 'line_items'>): ShipmentState {
  const shipped = units(o, 'shipped')
  if (!shipped.size) return 'none'
  return o.line_items.every((l) => (shipped.get(l.id) ?? 0) >= owed(l)) ? 'shipped' : 'partial'
}

/** Lines with units in no shipment yet, while the order is still being fulfilled. */
export function unshipped(o: Pick<Order, 'shipments' | 'line_items'>): { line: OrderLine; quantity: number }[] {
  const shipped = units(o, 'shipped')
  const preparing = units(o, 'preparing')
  return o.line_items
    .map((line) => ({ line, quantity: owed(line) - (shipped.get(line.id) ?? 0) - (preparing.get(line.id) ?? 0) }))
    .filter((x) => x.quantity > 0)
}

const STATUS_KEYS: Record<string, string> = {
  pending: 'order.status_pending', processing: 'order.status_processing', 'on-hold': 'order.status_on_hold', completed: 'order.status_completed',
  cancelled: 'order.status_cancelled', failed: 'order.status_failed', refunded: 'order.status_refunded',
}

/**
 * The order's status words in the shopper's language, by its status key (the server's English status_name is
 * only for a key this page does not know), read with its parcels while it is being fulfilled.
 */
export function statusLabel(status: string | undefined, name: string | undefined, shipping: ShipmentState, t: T): string {
  if (status === 'processing' && shipping === 'shipped') return t('order.step_shipped')
  if (status === 'processing' && shipping === 'partial') return t('order.partially_shipped')
  const key = status ? STATUS_KEYS[status] : undefined
  return key ? t(key) : name || status || ''
}

export type RequestStatusBadge = { label: string; tone?: 'attention' | 'info' | 'critical' | 'success' }

/** Localized status label and badge tone for a customer service request. */
export function requestStatus(status: string, t: T): RequestStatusBadge {
  switch (status) {
    case 'approved':
      return { label: t('order.request_approved'), tone: 'info' }
    case 'declined':
      return { label: t('order.request_declined'), tone: 'critical' }
    case 'completed':
      return { label: t('order.request_completed'), tone: 'success' }
    case 'requested':
    case 'pending':
      return { label: t('order.request_pending'), tone: 'attention' }
    default:
      return { label: t('order.request_pending') }
  }
}

/**
 * The payment instructions the page shows: the store's own (bank transfer details) while the order waits for
 * payment. A bank payment's own state is told by its stage, never by Bridge's English sentences.
 */
export function shownInstructions(o: Pick<Order, 'payment_instructions' | 'bank_transfer'>, st: Stage): string {
  // A provider bank transfer is told by its values (transferRows), never by Bridge's English sentence.
  if (o.bank_transfer?.iban) return ''
  return (st.kind === 'unpaid' || st.kind === 'on_hold') && o.payment_instructions ? o.payment_instructions : ''
}

/**
 * Where the buyer pays: a company's instalment has a link of its own (company_payment), and the link of the whole order
 * never stands in for it. A draft is not paid before the store approves it.
 */
export const payHref = (o: Pick<Order, 'status' | 'pay_url' | 'company_deposit' | 'company_payment'>): string =>
  isDraft(o) ? '' : o.company_payment?.pay_url || (o.company_deposit ? '' : o.pay_url)

const PAY_LABELS: Record<CompanyPayment['part'], string> = { deposit: 'order.pay_deposit', balance: 'order.pay_balance', full: 'order.pay_now' }
export const payLabel = (p: CompanyPayment | null | undefined): string => (p && PAY_LABELS[p.part]) || 'order.pay_now'

/** When an instalment falls due, or since when it is late. */
export function dueText(due: string | undefined, t: T, date: (value: string) => string, now = Date.now()): string {
  if (!due || Number.isNaN(Date.parse(due))) return ''
  return t(Date.parse(due) < now ? 'order.overdue' : 'order.due', { date: date(due) })
}

/** One thing an order row says, as the key of its words; waits: it waits for somebody or went wrong. */
export type Fact = { key: string; waits?: boolean }
type FactOrder = Pick<OrderRow, 'status' | 'total' | 'payment_state' | 'company_deposit' | 'shipment_state'>

export const approvalFact = (o: Pick<FactOrder, 'status'>): Fact | null => (isDraft(o) ? { key: 'company_waiting', waits: true } : null)

/** Where the money stands, never mixed with the parcels; null where there is nothing to say about it. */
export function paymentFact(o: Omit<FactOrder, 'shipment_state'>): Fact | null {
  if (isDraft(o)) return null
  if (o.payment_state === 'refunded' || o.status === 'refunded') return { key: 'order.refunded' }
  if (o.payment_state === 'partially_refunded') return { key: 'order.partially_refunded' }
  if (o.payment_state === 'disputed') return { key: 'order.disputed', waits: true }
  if (o.payment_state === 'processing') return { key: 'order.confirming', waits: true }
  if (o.status === 'cancelled') return null
  if (o.payment_state === 'paid' || o.company_deposit?.settled) return { key: 'order.paid' }
  if (o.status === 'failed' || o.payment_state === 'failed') return { key: 'order.status_failed', waits: true }
  if (o.company_deposit) return { key: o.company_deposit.received ? 'company_partially_paid' : 'company_deposit_due', waits: true }
  if (o.status === 'on-hold' && o.payment_state !== 'awaiting_action') return { key: 'order.confirming', waits: true }
  if (!o.total || (o.payment_state === undefined && o.status !== 'pending' && o.status !== 'on-hold')) return null
  return { key: 'order.payment_due', waits: true }
}

/** Where the goods stand; null until the store has something to fulfil. */
export function fulfillmentFact(o: Pick<FactOrder, 'status' | 'shipment_state'>): Fact | null {
  if (o.status === 'cancelled') return { key: 'order.status_cancelled' }
  if (o.status === 'completed') return { key: 'order.status_completed' }
  if (o.shipment_state === 'shipped') return { key: 'order.step_shipped' }
  if (o.shipment_state === 'partial') return { key: 'order.partially_shipped' }
  return o.status === 'processing' ? { key: 'order.status_processing' } : null
}

/**
 * What an order row says, by the name of each fact: first what waits for somebody or went wrong, else where the goods
 * are; the rest follows, so a paid order still says so. Empty for a status only the store knows.
 */
export function orderFacts(o: FactOrder): [label: string, fact: Fact][] {
  const said = ([['order.approval', approvalFact(o)], ['order.payment', paymentFact(o)], ['order.fulfillment', fulfillmentFact(o)]] as const)
    .flatMap(([label, fact]): [string, Fact][] => (fact ? [[label, fact]] : []))
  const lead = said.find(([, fact]) => fact.waits) ?? said.at(-1)
  return lead ? [lead, ...said.filter((f) => f !== lead)] : []
}

export type FileState = 'ready' | 'unpaid' | 'confirming' | 'failed' | 'refunded' | 'cancelled' | 'disputed'

/** What stands between the customer and an order's files: only a payment nobody made yet asks them to pay. */
export function fileState(o: Pick<Order, 'status' | 'payment_state' | 'totals' | 'bank_transfer'>, st: Stage): FileState {
  if (isDraft(o)) return 'unpaid'
  switch (st.kind) {
    case 'on_hold': return o.bank_transfer?.iban ? 'unpaid' : 'confirming'
    case 'bank_processing': return 'confirming'
    case 'progress':
    case 'other': return o.payment_state === 'none' && o.totals.total > 0 ? 'unpaid' : 'ready'
  }
  return st.kind
}

/** The files of one order, by the number the customer sees. An order without a number has none: a list is never shown whole in its place. */
export const orderFiles = <F extends { number: string }>(files: F[], number: string | undefined): F[] => (number ? files.filter((f) => f.number === number) : [])

/** Why one file cannot be downloaded; a status this page does not know reads as unavailable. */
export function fileNote(status: string): string {
  if (['unpaid', 'failed', 'refunded', 'cancelled'].includes(status)) return 'files.' + status
  return 'download_' + (['pending', 'expired', 'exhausted', 'revoked'].includes(status) ? status : 'unavailable')
}

export type TransferRow = { key: 'order.transfer_amount' | 'order.transfer_reference' | 'order.transfer_holder' | 'order.iban' | 'order.bic'; shown: string; copy: string }

/**
 * An awaiting provider bank transfer as the values a banking app asks for (as the order confirmation shows them): the
 * amount in the order currency (copied as a plain number in the page's language), the reference, the holder, the IBAN
 * grouped in fours (copied without spaces) and the BIC. Empty values are left out; none without a transfer.
 */
export function transferRows(o: Pick<Order, 'bank_transfer' | 'currency_decimals'>, money: (minor: number) => string, locale: string): TransferRow[] {
  const b = o.bank_transfer
  if (!b || typeof b.iban !== 'string' || !b.iban) return []
  const decimals = Number.isInteger(o.currency_decimals) ? o.currency_decimals : 2
  let plain = (b.amount / 10 ** decimals).toFixed(decimals)
  try { plain = new Intl.NumberFormat(locale || 'en', { minimumFractionDigits: decimals, maximumFractionDigits: decimals, useGrouping: false }).format(b.amount / 10 ** decimals) } catch { /* keep the plain number */ }
  const iban = b.iban.replace(/\s+/g, '')
  const rows: TransferRow[] = [
    { key: 'order.transfer_amount', shown: Number.isFinite(b.amount) && b.amount > 0 ? money(b.amount) : '', copy: plain },
    { key: 'order.transfer_reference', shown: b.reference, copy: b.reference },
    { key: 'order.transfer_holder', shown: b.account_holder, copy: b.account_holder },
    { key: 'order.iban', shown: iban.replace(/(.{4})(?=.)/g, '$1 '), copy: iban },
    { key: 'order.bic', shown: b.bic, copy: b.bic },
  ]
  return rows.filter((r) => r.shown)
}

/**
 * updateText is a timeline line in the shopper's language: Merqa's own events by their kind, with the
 * merchant's cancel reason, carrier and tracking number as written; a merchant's note (no kind) as written.
 */
export function updateText(u: { text: string; kind?: string; params?: Record<string, string> }, t: T): string {
  const p = u.params || {}
  switch (u.kind) {
    case 'order_placed':
      return t('order.event_placed')
    case 'cancelled':
      return p.reason ? t('order.event_cancelled_reason', { reason: p.reason }) : t('order.event_cancelled')
    case 'shipment_created':
    case 'shipment_updated': {
      const count = Number(p.count)
      const items = count === 1 ? t('account.item') : count > 1 ? t('account.items', { count }) : ''
      const head = t(u.kind === 'shipment_created' ? 'order.event_shipped' : 'order.event_shipment_updated')
      return [head, items, p.carrier, p.tracking ? t('order.event_tracking', { number: p.tracking }) : ''].filter(Boolean).join(' · ')
    }
  }
  return u.text
}
