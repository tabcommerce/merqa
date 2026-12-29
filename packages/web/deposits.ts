// A company order's deposit and balance, said alike at checkout, on the thank-you page and in the account's order
// (packages/contracts/company-deposits.md). Every amount is the server's; the store collects both outside the site.
export type Deposit = { percent: number; amount: number; balance: number; terms: number; received?: boolean; settled?: boolean }
/** quote: at checkout; draft: waits for the store's approval, nothing is collected; placed: an order. */
export type DepositStage = 'quote' | 'draft' | 'placed'
export type DepositView = { status: string; rows: { label: string; amount: number }[]; note: string }
type T = (key: string, vars?: Record<string, string | number>) => string

export function depositView(t: T, d: Deposit, stage: DepositStage, locale?: string): DepositView {
  if (d.settled) return { status: t('company_settled'), rows: [], note: '' }
  const percent = new Intl.NumberFormat(locale?.replace(/_/g, '-') || 'en', { style: 'percent', maximumFractionDigits: 2 }).format(d.percent / 100)
  const terms = t('company_balance_terms', { terms: t('company_terms', { days: d.terms }) })
  return {
    status: stage !== 'placed' ? '' : t(d.received ? 'company_partially_paid' : 'company_deposit_due'),
    rows: [{ label: t('company_deposit', { percent }), amount: d.amount }, { label: t('company_balance'), amount: d.balance }],
    note: stage === 'draft' ? t('company_deposit_review') : d.received ? terms : t('company_deposit_offline') + ' ' + terms,
  }
}

type DepositOrder = { status: string; company_deposit?: Deposit | null }
/** A company order the store has yet to approve: nothing is collected for it. */
export const isDraft = (order: DepositOrder) => order.status === 'checkout-draft'

/** An order's deposit: null without one, or once the order ended and nothing may be asked for. */
export function orderDeposit(t: T, order: DepositOrder, locale?: string): DepositView | null {
  if (!order.company_deposit || ['cancelled', 'refunded', 'failed'].includes(order.status)) return null
  return depositView(t, order.company_deposit, isDraft(order) ? 'draft' : 'placed', locale)
}

/** Whose order it is, as agreed when it was placed; absent on a personal order. */
export type CompanyPurchase = { location_id: string; company: string; location: string; po?: string; terms: number; review: boolean; tax_exempt?: boolean; reverse_charge?: boolean }

export const companyName = (p: CompanyPurchase) => [p.company, p.location].filter(Boolean).join(' · ')

/** The company, the buyer's own reference, the terms and why there is no tax, a line each. */
export const companyLines = (t: T, p: CompanyPurchase): string[] => [
  companyName(p),
  p.po && t('company_po_number', { number: p.po }),
  p.terms > 0 && t('company_terms', { days: p.terms }),
  p.reverse_charge ? t('company_reverse_charge') : p.tax_exempt && t('company_tax_exempt'),
].filter((line): line is string => Boolean(line))

/** What a company order waits for, in place of its status; '' for one on its way and for every other order. */
export const waitsFor = (t: T, order: DepositOrder, split: DepositView | null): string =>
  isDraft(order) ? t('company_waiting') : order.status === 'pending' && split?.rows.length ? split.status : ''
