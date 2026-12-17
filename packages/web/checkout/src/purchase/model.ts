import type { Action, Answer, Api } from '../types'

export const contracts = 'account/purchase-contracts'
export type Plan = {
  id: string; product_id: number; product_title: string; variant_id: number; variant_title?: string
  unit: number; subtotal: number
  weeks: number; discount_bps: number; currency: string
}
export type Quote = {
  plan_id: string; quantity: number; weeks: number; discount_bps: number; quote_digest: string
  unit: number; shipping: number; tax: number; total: number; currency: string; terms: string; next_due_at: string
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

type Contract = { id: string; orders: string[]; status: string; first_paid: boolean; block_reason: string }
export type PaymentOutcome = { state: 'unknown' | 'pending' | 'declined' | 'active' | 'paid' | 'verify'; number?: string }

// Only a contract containing the exact order number can be continued. Never use
// the newest agreement or an ordinary checkout or cart session as a fallback.
export async function finishPayment(api: Api, answer: Answer, authenticate: (action: Action) => Promise<void>): Promise<PaymentOutcome> {
  const number: string | undefined = answer.body?.data?.order?.number
  if (answer.status === 402) return { state: 'declined' }
  if (!number || answer.status !== 200) return { state: 'unknown' }
  const find = async () => {
    const rows: Contract[] = (await api('GET', contracts)).body?.data?.contracts || []
    return rows.find(row => row.orders?.includes(number))
  }
  let contract = await find()
  let payment = answer.body.data.payment
  if (contract && payment?.status === 'pending') {
    if (payment.next_action) {
      try { await authenticate(payment.next_action) } catch { return { state: 'verify', number } }
    }
    const next = await api('POST', contracts + '/' + contract.id + '/payment', { order_number: number })
    if (next.status === 402) return { state: 'declined', number }
    if (next.body?.data?.order?.number !== number) return { state: 'pending', number }
    payment = next.body.data.payment
    contract = await find()
  }
  if (payment?.status !== 'success') return { state: payment?.next_action && contract ? 'verify' : 'pending', number }
  const active = contract?.status === 'active' && contract.first_paid && !contract.block_reason
  return { state: active ? 'active' : 'paid', number }
}
