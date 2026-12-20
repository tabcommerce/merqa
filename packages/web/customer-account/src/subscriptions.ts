import { addDays } from '@project-w/storefront-ui'

import type { Address } from './api'

export type Contract = {
  id: string; version: number; product_title: string; product_id: number; quantity: number; orders: string[]
  /** The variant the contract buys (0 without one), and its title when the store sends it. */
  variant_id?: number; variant_title?: string
  status: 'active' | 'pending' | 'paused' | 'cancelled'; block_reason: string; first_paid: boolean; sample_order?: boolean; processing: boolean
  timezone: string; next_due_at: string | null; weeks: number; address: Address
  currency: string; unit_cap: number; shipping_cap: number; total_cap: number; notice_total?: number
  terms: string; accepted_at: string
  payment_order: string; retry_order: string; retry_total: number
}
export type Purchases = { contracts: Contract[]; stripe_publishable_key?: string; stripe_account?: string }
export type Schedule = { date: string; weeks?: number; address?: Address; version: number }
export type Quote = {
  currency: string; unit: number; shipping: number; tax: number; total: number
  quantity: number; weeks: number; next_due_at: string; terms: string; quote_digest: string
}
export type Change =
  | { version: number; action: 'pause' | 'cancel' | 'skip' }
  | (Schedule & { action: 'frequency' | 'resume' | 'address' })
  | (Schedule & { action: 'authorize'; accept_recurring: true; quote_digest: string })
export type NewCard = { version: number; payment_method: string; accept_recurring: true }
export type Retry = NewCard & { order_number: string; confirm_payment: true; expected_total: number; currency: string }
export type PaymentAction = { provider: string; data: Record<string, string> }
export type Payment = { order: { number: string }; payment: { status: string; next_action?: PaymentAction } }

export type Operation = Change['action'] | 'card' | 'payment' | 'retry'
type State = Pick<Contract, 'sample_order' | 'status' | 'first_paid' | 'processing' | 'block_reason' | 'next_due_at' | 'payment_order' | 'retry_order' | 'retry_total'>
const reschedulable = new Set(['', 'notice_failed', 'notice_late', 'notice_suppressed', 'unavailable', 'missed_window',
  'charging_stopped', 'stock_available', 'shortage', 'payment_failed', 'choose_new_date'])

/**
 * keepsCard is whether the store holds a card it can charge for the next orders. The built-in gateway of a sample
 * store keeps none: the store never charges such a contract again, nor sends a notice. It goes by the contract's first
 * order, even if the store later switches payment providers.
 */
export const keepsCard = (c: Pick<Contract, 'sample_order'>) => !c.sample_order

/** The shared translations for a contract's next date: its label, what it comes to, and the picker's help (none: the zone alone). */
export const dateWords = (c: Pick<Contract, 'sample_order'>) => keepsCard(c)
  ? { label: 'subscriptions.next', amount: 'subscriptions.amount_pending', help: 'subscriptions.date_help' }
  : { label: 'subscriptions.schedule', amount: 'subscriptions.none', help: '' }

/** Eligibility is determined by the store, never inferred from an order's payment label. */
export function availableChanges(c: State): Operation[] {
  if (c.status === 'cancelled') return []
  const result: Operation[] = []
  if (c.payment_order) result.push('payment')
  else if (keepsCard(c) && !c.processing && c.status === 'paused' && c.block_reason === 'payment_declined' && c.retry_order && c.retry_total > 0) result.push('retry')
  if (!c.processing && c.first_paid && !c.payment_order && c.status !== 'pending') {
    if (c.block_reason === 'cap_exceeded' || c.block_reason === 'quote_changed') result.push('authorize')
    if (reschedulable.has(c.block_reason)) {
      if (c.status === 'paused' || c.block_reason) result.push('resume')
      else if (c.next_due_at) result.push('skip')
      result.push('frequency', 'address')
    }
    if (keepsCard(c)) result.push('card')
  }
  if (c.status === 'active') result.push('pause')
  result.push('cancel')
  return result
}

/** A bank challenge may lead to one status check, never another tender or another order. */
export async function followPayment(number: string, answer: Payment, authenticate: (action: PaymentAction) => Promise<void>,
  resume: (body: { order_number: string }) => Promise<Payment>) {
  if (answer.order.number !== number) throw new Error()
  if (!answer.payment.next_action) return answer.payment.status
  await authenticate(answer.payment.next_action)
  const result = await resume({ order_number: number })
  if (result.order.number !== number) throw new Error()
  return result.payment.status
}

/**
 * variantOf is what tells this subscription from another to the same product: the variant's title, else its number
 * when another subscription shares the product. Nothing is made up for a product bought in its only form.
 */
export function variantOf(c: Pick<Contract, 'id' | 'product_id' | 'variant_id' | 'variant_title'>,
  all: Pick<Contract, 'id' | 'product_id' | 'variant_id'>[]): { title: string } | { number: number } | null {
  const title = c.variant_title?.trim()
  if (title) return { title }
  const number = c.variant_id
  if (!number || !all.some((o) => o.id !== c.id && o.product_id === c.product_id && o.variant_id !== number)) return null
  return { number }
}

export type Need = 'date' | 'consent' | 'payment'

/**
 * stepNeeds is what a step still lacks before it may be sent, in the order the dialog shows it. The button stays
 * usable and says what is missing; nothing is sent while anything is, and the store checks every request again.
 */
export function stepNeeds(s: { choosing: boolean; day: string; consentAsked: boolean; consent: boolean; paying: boolean; payNow: boolean }): Need[] {
  const needs: Need[] = []
  if (s.choosing && !s.day) needs.push('date')
  if (s.consentAsked && !s.consent) needs.push('consent')
  if (s.paying && !s.payNow) needs.push('payment')
  return needs
}

// The store also checks the notice's individual price and tax components.
export function needsConsent(c: Pick<Contract, 'unit_cap' | 'shipping_cap' | 'total_cap' | 'notice_total'>, q: Pick<Quote, 'unit' | 'shipping' | 'total'>) {
  return q.unit > c.unit_cap || q.shipping > c.shipping_cap || q.total > c.total_cap ||
    (c.notice_total != null && q.total > c.notice_total)
}

// The browser's zone database may be older than the store's. If the local
// day is unknown, display the exact instant and leave the date picker blank.
// The caller shows the zone name beside the result.
export function chargeDate(value: string, timeZone: string, locale: string) {
  try {
    return new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short', timeZone }).format(new Date(value))
  } catch { return value }
}

/** The local date, time and zone shown together. Fall back to the exact instant if the zone is unknown. */
export function chargeParts(value: string, timeZone: string, locale: string) {
  try {
    const at = new Date(value)
    if (Number.isNaN(at.getTime())) return null
    const part = (options: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat(locale, { ...options, timeZone }).format(at)
    return {
      date: part({ weekday: 'long', year: 'numeric', month: 'long', day: 'numeric' }),
      time: part({ hour: 'numeric', minute: '2-digit' }),
      zone: zoneName(timeZone, locale, at),
    }
  } catch { return null }
}

/** zoneName is the zone as people say it in the locale (Pacific Time), else its database name. */
export function zoneName(timeZone: string, locale: string, at = new Date()) {
  try {
    const parts = new Intl.DateTimeFormat(locale, { timeZone, timeZoneName: 'longGeneric' }).formatToParts(at)
    return parts.find((p) => p.type === 'timeZoneName')?.value || timeZone
  } catch { return timeZone }
}

/** The store needs more than 72 hours before a new charge date to send its notice. */
const NOTICE_MS = 72 * 3600 * 1000

/**
 * scheduleDays is today and the earliest day the date picker offers, both in the contract's zone. The earliest day is
 * the one after the notice period ends, so no day the picker offers falls inside it; the store still checks the date.
 */
export function scheduleDays(timeZone: string, now = Date.now()) {
  const today = localDay(new Date(now).toISOString(), timeZone)
  const notice = localDay(new Date(now + NOTICE_MS).toISOString(), timeZone)
  return { today, min: notice ? addDays(notice, 1) : '' }
}

export function localDay(value: string, timeZone: string) {
  try {
    const parts = new Intl.DateTimeFormat('en', { year: 'numeric', month: '2-digit', day: '2-digit', timeZone }).formatToParts(new Date(value))
    return ['year', 'month', 'day'].map((key) => parts.find((p) => p.type === key)!.value).join('-')
  } catch { return '' }
}

export function cardSubmission(c: Pick<Contract, 'version' | 'retry_order' | 'retry_total' | 'currency'>, op: 'card' | 'retry',
  method: string, consent: boolean, payNow: boolean): NewCard | Retry | null {
  if (!consent) return null
  const card: NewCard = { version: c.version, payment_method: method, accept_recurring: true }
  if (op === 'card') return card
  if (!payNow || !c.retry_order || c.retry_total <= 0) return null
  return { ...card, order_number: c.retry_order, expected_total: c.retry_total, currency: c.currency, confirm_payment: true }
}
