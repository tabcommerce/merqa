// A company order's deposit on the account's order page (packages/web/deposits.ts).
import { ToastProvider } from '@project-w/storefront-ui'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it, vi } from 'vitest'

import type { AccountApi, Order } from './api'
import { configFrom } from './config'
import { Ctx, type AppContext } from './context'
import { translator } from './strings'
import { OrderView } from './views/Order'

vi.mock('./ui', async (original) => ({
  ...(await original<typeof import('./ui')>()),
  useLoad: (fetch: () => unknown) => ({ data: fetch(), error: null, loading: false, reload: () => {} }),
  useTitle: () => {}, useNarrow: () => false,
}))
vi.mock('./views/Attachments', () => ({ Attachments: () => null }))
vi.mock('./views/BuyAgain', () => ({ BuyAgain: () => null }))

const split = { percent: 30, amount: 3000, balance: 7000, terms: 30 }
function page(over: Partial<Order>, locale = 'en') {
  const order = {
    id: '1', number: '1001', status: 'pending', status_name: 'Pending payment', created_at: '2026-12-01T10:00:00Z', currency: 'USD', currency_decimals: 2, needs_payment: true, payment_state: 'none',
    totals: { subtotal: 10000, discount: 0, shipping: 0, tax: 0, total: 10000, refunded: 0 }, line_items: [], shipments: [], returns: [], refunds: [], replacement_for: null,
    billing_address: {}, shipping_address: {}, updates: [], service_requests: { can_return: false, can_cancel: false, requests: [] }, pay_url: '/checkouts/pay?key=k', ...over,
  } as unknown as Order
  const value = { config: configFrom({ locale }), t: translator({}, locale), api: { order: () => order } as unknown as AccountApi } as unknown as AppContext
  return renderToStaticMarkup(createElement(Ctx.Provider, { value }, createElement(ToastProvider, null, createElement(OrderView, { id: '1' }))))
}

it('shows the open deposit and balance, with the whole total and no online payment', () => {
  const html = page({ company_deposit: split })
  for (const text of ['Deposit due', 'Deposit (30%)', '$30.00', 'Remaining balance', '$70.00', '$100.00', 'Net 30 days']) expect(html).toContain(text)
  expect(html).not.toMatch(/checkouts\/pay|waiting for payment/i)
})

it('follows the deposit: received, settled, a draft, cancelled', () => {
  const received = page({ company_deposit: { ...split, received: true } })
  expect(received).toContain('Partially paid')
  expect(received).not.toContain('Pay the deposit')
  const settled = page({ status: 'processing', payment_state: 'paid', pay_url: '', company_deposit: { ...split, received: true, settled: true } })
  expect(settled).toContain('Paid in full')
  expect(settled).not.toMatch(/Remaining balance|Deposit/)
  const draft = page({ status: 'checkout-draft', status_name: 'Draft', pay_url: '', company_deposit: split })
  expect(draft).toContain('collected only after the order is approved')
  expect(draft).toContain('Waiting for approval')
  expect(draft).not.toMatch(/Deposit due|Pay the deposit|Draft/)
  expect(page({ status: 'cancelled', company_deposit: split })).not.toMatch(/Deposit|Remaining balance/)
})

it('leaves every other order as it was, and speaks the page’s language before a theme has the words', () => {
  const html = page({})
  expect(html).toContain('checkouts/pay')
  expect(html).not.toMatch(/Deposit|Remaining balance/)
  expect(page({ company_deposit: split }, 'zh-CN')).toContain('待付订金')
  expect(translator({ company_settled: 'All paid' }, 'de')('company_settled')).toBe('All paid')
  expect(translator({}, 'no')('company_settled')).toBe('Betalt i sin helhet')
})

it('names the instalment, its day and its own way to pay; without one the store’s instructions stay', () => {
  const due = { part: 'deposit' as const, amount: 3000, due_at: '2099-01-05T00:00:00Z' }
  const online = page({ company_deposit: { ...split, balance_due_at: '2099-02-04T00:00:00Z' }, company_payment: { ...due, pay_url: '/checkouts/pay?key=part' } })
  for (const text of ['Pay deposit', 'key=part', 'Due Jan 5, 2099', 'Due Feb 4, 2099', 'Terms for the remaining balance']) expect(online).toContain(text)
  expect(online).not.toMatch(/key=k|Nothing is charged online/)
  const offline = page({ company_deposit: split, company_payment: due })
  for (const text of ['Due Jan 5, 2099', 'Nothing is charged online']) expect(offline).toContain(text)
  expect(offline).not.toContain('checkouts/pay')
  // Terms without a deposit: the whole order, by its day.
  const whole = page({ company_payment: { part: 'full', amount: 10000, due_at: '2020-01-05T00:00:00Z', pay_url: '/checkouts/pay?key=all' } })
  for (const text of ['Payment due', 'Overdue since Jan 5, 2020', 'Pay now', 'key=all']) expect(whole).toContain(text)
  // Nothing is due on a draft.
  expect(page({ status: 'checkout-draft', pay_url: '', company_payment: due })).not.toContain('Due Jan 5')
})
