// What the account says to a company's buyer: the locations they may order for, and whose each order is.
import { ToastProvider } from '@project-w/storefront-ui'
import { createElement, type ReactElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it, vi } from 'vitest'

import depositWords from '../../deposit-words.json'
import type { Account, AccountApi, CompanyLocation, Order, OrderRow } from './api'
import companyWords from './company-words.json'
import { configFrom } from './config'
import { Ctx, type AppContext } from './context'
import { translator } from './strings'
import { OrdersView } from './views/Orders'
import { OrderView } from './views/Order'
import { ProfileView } from './views/Profile'

vi.mock('./ui', async (original) => ({
  ...(await original<typeof import('./ui')>()),
  useLoad: (fetch: () => unknown) => ({ data: fetch(), error: null, loading: false, reload: () => {} }),
  useTitle: () => {}, useNarrow: () => false,
}))
vi.mock('./views/Attachments', () => ({ Attachments: () => null }))

const depot: CompanyLocation = {
  id: '7', company: 'ABC', name: 'Depot', role: 'ordering', terms: 30, review: true, flexible: false, deposit_percent: 25,
  address: { country: 'US', address_1: 'Warehouse', city: 'Reno' }, billing_address: { country: 'US', address_1: 'Accounts', city: 'Austin' },
}
const site: CompanyLocation = { id: '8', company: 'ABC', name: 'Site', role: 'admin', terms: 0, review: false, flexible: true, address: {} }
const purchase = { location_id: '7', company: 'ABC', location: 'Depot', po: 'PO-9', terms: 30, review: true }
const split = { percent: 25, amount: 2500, balance: 7500, terms: 30 }
const row = (over: Partial<OrderRow> = {}): OrderRow => ({
  id: '1', number: '1001', created_at: '2026-12-01T10:00:00Z', status: 'pending', status_name: 'Pending payment', total: 10000, currency: 'USD', currency_decimals: 2, total_formatted: '$100.00',
  item_count: 1, needs_payment: true, pay_url: '/checkouts/pay?key=k', items: [], shipment_state: 'none', ...over,
})
const countries = [{ code: 'US', name: 'United States', states: [] }]

function draw(view: ReactElement, { rows = [], order, locations, locale = 'en' }: { rows?: OrderRow[]; order?: Partial<Order>; locations?: CompanyLocation[]; locale?: string } = {}) {
  const account: Account = { signed_in: true, customer: { id: 1, email: 'ann@example.com', first_name: 'Ann', last_name: 'Lee', display_name: 'Ann' }, company_locations: locations }
  const api = {
    orders: () => ({ orders: rows, page: 1, pages: 1, total: rows.length }), order: () => order, fields: () => [],
    addresses: () => ({ billing: {}, shipping: {}, countries: { billing: countries, shipping: countries } }),
  } as unknown as AccountApi
  const value = { config: configFrom({ locale }), t: translator({}, locale), api, account } as unknown as AppContext
  return renderToStaticMarkup(createElement(Ctx.Provider, { value }, createElement(ToastProvider, null, view))).replace(/<!-- -->/g, '')
}
const profile = createElement(ProfileView, { editing: null })
const list = createElement(OrdersView, { page: 1 })

it('lists the locations a buyer may order for, and says choosing one happens in the cart', () => {
  const html = draw(profile, { locations: [depot, site] })
  for (const text of ['Company locations', 'ABC · Depot', 'Net 30 days', 'Deposit (25%)', 'Orders need approval', 'Warehouse', 'United States', 'Accounts', 'ABC · Site', 'see all orders for this location']) expect(html).toContain(text)
  expect(html).toContain('Choose a location in your cart or at checkout, not here.')
  const [, only] = html.split('ABC · Site')
  expect(only!).toContain('Enter the delivery address at checkout')
  expect(only!).not.toMatch(/Net 0|Deposit|need approval|Billing address/)
})

it('shows nothing of companies to a customer without a location', () => {
  for (const locations of [undefined, []]) expect(draw(profile, { locations })).not.toMatch(/Company locations|company/)
  const html = draw(list, { rows: [row()] })
  expect(html).not.toMatch(/Personal order|Company/)
  expect(html).toContain('checkouts/pay')
})

it('tells personal and company orders apart in the history, with location, PO number and what is paid', () => {
  const html = draw(list, { rows: [row({ id: '2', company_purchase: purchase, company_deposit: { ...split, received: true } })] })
  for (const text of ['ABC · Depot', 'Purchase order number: PO-9', 'Partially paid']) expect(html).toContain(text)
  expect(html).not.toMatch(/checkouts\/pay|Pending payment|Personal order/)
  expect(draw(list, { rows: [row({ company_purchase: purchase, company_deposit: split })] })).toContain('Deposit due')
  expect(draw(list, { locations: [depot], rows: [row()] })).toContain('Personal order')
  const draft = draw(list, { rows: [row({ status: 'checkout-draft', status_name: 'checkout-draft', company_purchase: purchase })] })
  expect(draft).toContain('Waiting for approval')
  expect(draft).not.toMatch(/checkout-draft|checkouts\/pay/)
  const shipped = draw(list, { rows: [row({ status: 'processing', shipment_state: 'shipped', pay_url: '', company_purchase: purchase, company_deposit: { ...split, received: true } })] })
  for (const text of ['Shipped', 'Partially paid']) expect(shipped).toContain(text)
  const settled = draw(list, { rows: [row({ status: 'processing', pay_url: '', company_purchase: purchase, company_deposit: { ...split, received: true, settled: true } })] })
  expect(settled).toContain('Processing')
  expect(settled).not.toMatch(/Partially paid|Deposit/)
})

it('names the company, its PO number, terms and tax on the order, and asks nothing before approval', () => {
  const order = (over: Partial<Order> = {}) => ({
    ...row(), totals: { subtotal: 10000, discount: 0, shipping: 0, tax: 0, total: 10000, refunded: 0 }, payment_state: 'none', line_items: [], shipments: [], returns: [], refunds: [], replacement_for: null,
    billing_address: {}, shipping_address: {}, updates: [], service_requests: { can_return: false, can_cancel: false, requests: [] }, company_purchase: purchase, ...over,
  }) as unknown as Order
  const page = createElement(OrderView, { id: '1' })
  const html = draw(page, { order: order({ company_purchase: { ...purchase, reverse_charge: true } }) })
  for (const text of ['Company location', 'ABC · Depot', 'Purchase order number: PO-9', 'Net 30 days', 'Reverse charge']) expect(html).toContain(text)
  const draft = draw(page, { order: order({ status: 'checkout-draft', status_name: 'checkout-draft' }) })
  for (const text of ['Waiting for approval', 'Payment is due after the order is approved']) expect(draft).toContain(text)
  expect(draft).not.toMatch(/checkout-draft|checkouts\/pay/)
  expect(draw(page, { order: order({ company_purchase: undefined }) })).not.toMatch(/Company location|Personal order/)
})

it('has every company word in each language', () => {
  expect(Object.keys(companyWords).sort()).toEqual(Object.keys(depositWords).sort())
  const keys = Object.keys(companyWords.en).sort()
  for (const [lang, words] of Object.entries(companyWords)) {
    expect(Object.keys(words).sort(), lang).toEqual(keys)
    expect(draw(profile, { locations: [depot, site], locale: lang }), lang).not.toMatch(/company_[a-z]+<|\{\{/)
  }
  expect(draw(profile, { locations: [depot], locale: 'zh-CN' })).toContain('公司地点')
})
