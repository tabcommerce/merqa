// What the account says to a company's buyer: the locations they may order for, and whose each order is.
import { readFileSync } from 'node:fs'
import { ToastProvider } from '@project-w/storefront-ui'
import { createElement, type ReactElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it, vi } from 'vitest'

import depositWords from '../../deposit-words.json'
import type { Account, AccountApi, CompanyLocation, Order, OrderRow } from './api'
import companyWords from './company-words.json'
import { configFrom } from './config'
import { Ctx, type AppContext } from './context'
import { OrdersSkeleton } from './skeletons'
import { translator } from './strings'
import { BuyAgain } from './views/BuyAgain'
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

/** A card's words as a customer sees them: without its markup and what only a screen reader gets. */
const seen = (html: string) => html.replace(/<(span|dt) class="merqa-ac-sr">.*?<\/\1>/g, '').replace(/<[^>]+>/g, '|').replace(/\|+/g, '|')
const cardsOf = (...rows: OrderRow[]) => draw(list, { rows }).split('<li ').slice(1)

it('tells personal and company orders apart in the history, with location, PO number and what is paid', () => {
  const html = draw(list, { rows: [row({ id: '2', company_purchase: purchase, company_deposit: { ...split, received: true } })] })
  // The company and the names of the facts open from the location and PO number, in the browser's own disclosure.
  expect(html).toMatch(/<details [^>]*><summary>/)
  expect(html).not.toContain('<details open')
  const [, folded] = html.split('</summary>')
  for (const [label, value] of [['Company', 'ABC'], ['Location', 'Depot'], ['PO number', 'PO-9']]) expect(folded).toContain(`<dt>${label}</dt><dd>${value}</dd>`)
  expect(html).toMatch(/>Payment <\/span>Partially paid</)
  expect(html).not.toMatch(/checkouts\/pay|Pending payment|Personal order/)
  expect(draw(list, { rows: [row({ company_purchase: purchase, company_deposit: split })] })).toContain('Deposit due')
  expect(draw(list, { locations: [depot], rows: [row()] })).toContain('Personal order')
  const draft = draw(list, { rows: [row({ status: 'checkout-draft', status_name: 'checkout-draft', company_purchase: purchase })] })
  expect(draft).toMatch(/>Approval <\/span>Waiting for approval</)
  expect(draft).not.toMatch(/checkout-draft|checkouts\/pay|>Payment ?</)
})

it('tells orders of the same goods apart without opening anything: location, PO number, approval and payment', () => {
  const same = { item_count: 24, total: 96500, items: [{ name: 'Canvas tote', quantity: 24, image: '' }], pay_url: '' }
  const at = (location: string, po: string) => ({ ...purchase, location, po })
  const words = cardsOf(
    row({ ...same, id: '3', status: 'checkout-draft', company_purchase: at('Seattle showroom', 'PO-3') }),
    row({ ...same, id: '2', status: 'processing', shipment_state: 'shipped', company_purchase: at('Depot', 'PO-2'), company_deposit: { ...split, received: true } }),
    row({ ...same, id: '1', status: 'processing', payment_state: 'paid', company_purchase: at('Depot', 'PO-1') }),
  ).map((card) => seen(card.replace(/<\/summary>.*?<\/details>/, '')))
  for (const text of ['Waiting for approval', 'Seattle showroom|PO-3|']) expect(words[0]).toContain(text)
  for (const text of ['Partially paid', 'Shipped', 'Depot|PO-2|']) expect(words[1]).toContain(text)
  for (const text of ['Processing', 'Paid', 'Depot|PO-1|']) expect(words[2]).toContain(text)
  // A company order says what it knows; it is never called a personal one.
  expect(seen(cardsOf(row({ company_purchase: { ...purchase, po: '' } }))[0]!)).not.toMatch(/PO number|PO-9/)
  const bare = seen(cardsOf(row({ company_purchase: { ...purchase, location: '', po: '' } }))[0]!)
  expect(bare).toContain('|ABC|')
  expect(bare).not.toContain('Personal order')
})

it('says what a company owes, by when, and pays exactly that, apart from the total', () => {
  const owes = { company_purchase: purchase, pay_url: '/checkouts/pay?key=whole' }
  const html = draw(list, { rows: [row({ ...owes, company_deposit: split, company_payment: { part: 'deposit', amount: 2500, due_at: '2099-01-05T00:00:00Z', pay_url: '/checkouts/pay?key=part' } })] })
  expect(seen(html)).toContain('|Payment|$25.00|Due Jan 5, 2099|')
  for (const text of ['Pay deposit', 'key=part']) expect(html).toContain(text)
  // The total stays with the number and day; a screen reader hears it named.
  expect(seen(html)).toMatch(/\|#1001\|[^|]*\|Dec 1, 2026\|[^|]*\|\$100\.00\|/)
  expect(html).toContain('>Total </span>$100.00<')
  expect(html).not.toMatch(/key=whole|is-late/)
  const late = draw(list, { rows: [row({ ...owes, company_deposit: { ...split, received: true }, company_payment: { part: 'balance', amount: 7500, due_at: '2020-01-05T00:00:00Z' } })] })
  expect(seen(late)).toContain('|Remaining balance|$75.00|Overdue since Jan 5, 2020|')
  expect(late).toContain('is-late')
  expect(late).not.toMatch(/checkouts\/pay|Pay balance/)
  const whole = draw(list, { rows: [row({ ...owes, company_payment: { part: 'full', amount: 10000 } })] })
  expect(seen(whole)).toContain('|Payment|$100.00|')
})

it('gives every order a card of its own, never a row of a table, with its number, item, count, amount and way on', () => {
  const html = draw(list, { rows: [row({ id: '1', item_count: 3, items: [{ name: 'Linen shirt', quantity: 3, image: '/shirt.jpg' }] }), row({ id: '2', number: '1002', status: 'completed', pay_url: '' })] })
  const cards = html.split('<li ').slice(1)
  expect(cards).toHaveLength(2)
  for (const card of cards) expect(card).toMatch(/^class="merqa-ac-order-card"/)
  for (const text of ['Order #1001', 'Dec 1, 2026', '/shirt.jpg', 'Linen shirt', '3 items', '$100.00', 'Pay now: #1001']) expect(cards[0]).toContain(text)
  for (const text of ['Order #1002', '1 item<', 'Buy again']) expect(cards[1]).toContain(text)
  // One way on per card, and nothing to press inside the link that covers it.
  for (const card of cards) expect(card.match(/loom-Button /g)).toHaveLength(1)
  expect(html).not.toMatch(/<table|role="(table|row|grid)"|loom-Card|<a [^>]*>[^<]*<(a|button|details)/)
})

it('says where an order stands in words alone: no mark, no dot between them', () => {
  const [waits, done] = cardsOf(row({ status: 'processing', shipment_state: 'shipped', company_deposit: { ...split, received: true } }), row({ id: '2', status: 'completed', payment_state: 'partially_refunded', pay_url: '' }))
  const status = (card: string) => card.match(/<p class="merqa-ac-order-card__status">(.*?)<\/p>/)![1]!
  expect(seen(status(waits!))).toBe('|Partially paid|Shipped|')
  expect(seen(status(done!))).toBe('|Completed|Partially refunded|')
  for (const card of [waits!, done!]) expect(status(card)).not.toMatch(/·|<svg|is-|Badge/)
  const rules = readFileSync(new URL('./styles.css', import.meta.url), 'utf8').split('\n').filter((line) => line.includes('order-card__status') || line.startsWith('.merqa-ac-said'))
  expect(rules.join('\n')).not.toMatch(/content:|border-radius|::before|::after/)
})

it('offers buying again as an outlined button of plain words in the list, and leaves the order page its quiet one', () => {
  const button = (html: string) => html.match(/<div class="merqa-ac-buy-again"><button.*?<\/button>/)![0]
  const inList = button(cardsOf(row({ status: 'completed', pay_url: '' }))[0]!)
  expect(inList).toContain('loom-Button--variantSecondary')
  expect(inList).toContain('aria-label="Buy again: #1001"')
  expect(inList).not.toContain('<svg')
  const onPage = button(draw(createElement(BuyAgain, { id: '1' })))
  expect(onPage).toContain('loom-Button--variantTertiary')
  expect(onPage).toContain('<svg')
})

/** What the goods of a card show: its photos by name, its empty frames, how many more there are, and the names in print. */
const goods = (card: string) => {
  const media = card.split('<p ')[0]!
  const names = card.match(/<p class="merqa-ac-order-card__name">(.*?)<\/p>/)?.[1]
  return {
    photos: [...media.matchAll(/<img src="([^"]+)" alt="([^"]*)"/g)].map((m) => m[2]! + m[1]!),
    frames: media.match(/<svg/g)?.length ?? 0, more: media.match(/>\+(-?\d+)</)?.[1], names,
  }
}
const items = (...images: string[]) => images.map((image, i) => ({ name: 'Item ' + i, quantity: 2, image }))

it('shows the goods of an order side by side, each photo named for a screen reader and not again in print', () => {
  const [two, four] = cardsOf(row({ item_count: 6, line_count: 2, items: items('/a.jpg', '/b.jpg') }), row({ id: '2', item_count: 8, line_count: 4, items: items('/a.jpg', '/b.jpg', '/c.jpg', '/d.jpg') }))
  expect(goods(two!)).toMatchObject({ photos: ['Item 0/a.jpg', 'Item 1/b.jpg'], frames: 0, more: undefined, names: undefined })
  expect(two).toContain('>6 items<')
  // Exactly four fit, so nothing is counted instead of shown.
  expect(goods(four!)).toMatchObject({ photos: ['Item 0/a.jpg', 'Item 1/b.jpg', 'Item 2/c.jpg', 'Item 3/d.jpg'], more: undefined, names: undefined })
})

it('counts the goods it does not show by the lines of the order, never by its items', () => {
  const six = row({ item_count: 8, line_count: 6, items: items('/a.jpg', '/b.jpg', '/c.jpg', '/d.jpg') })
  const [card] = cardsOf(six)
  expect(goods(card!)).toMatchObject({ photos: ['Item 0/a.jpg', 'Item 1/b.jpg', 'Item 2/c.jpg'], more: '3' })
  expect(card).toContain('>8 items<')
  // The sign stays before its number where the page reads from the right.
  expect(card).toMatch(/<span class="merqa-ac-thumb" dir="ltr">\+3<\/span>/)
  expect(goods(cardsOf({ ...six, line_count: 5 })[0]!)).toMatchObject({ more: '2' })
  // A store that does not say how many lines there are: what it sent, and no guess at the rest.
  for (const n of [2, 4]) {
    const [old] = cardsOf({ ...six, line_count: undefined, items: six.items.slice(0, n) })
    expect(goods(old!).photos).toHaveLength(n)
    expect(goods(old!).more).toBeUndefined()
    expect(old).toContain('>8 items<')
  }
})

it('keeps one line as its photo, name and count, however many were bought', () => {
  const [card] = cardsOf(row({ item_count: 5, line_count: 1, items: [{ name: 'Linen shirt', quantity: 5, image: '/a.jpg' }] }))
  // Its name is in print beside the photo, so the photo does not say it again.
  expect(goods(card!)).toMatchObject({ photos: ['/a.jpg'], frames: 0, more: undefined, names: 'Linen shirt' })
  expect(card).toContain('>5 items<')
})

it('names in print what has no photo, and puts photos first', () => {
  const [mixed, late, none, empty] = cardsOf(
    row({ item_count: 4, line_count: 3, items: items('', '/b.jpg', '') }),
    row({ id: '2', item_count: 12, line_count: 6, items: items('', '/b.jpg', '/c.jpg', '/d.jpg') }),
    row({ id: '3', item_count: 8, line_count: 4, items: items('', '', '', '') }),
    row({ id: '4' }),
  )
  expect(goods(mixed!)).toMatchObject({ photos: ['Item 1/b.jpg'], frames: 2, more: undefined, names: 'Item 0 · Item 2' })
  expect(goods(late!)).toMatchObject({ photos: ['Item 1/b.jpg', 'Item 2/c.jpg', 'Item 3/d.jpg'], frames: 0, more: '3', names: undefined })
  // Without any photo the names say it all; one frame keeps the card in line with the others.
  expect(goods(none!)).toMatchObject({ photos: [], frames: 1, more: undefined, names: 'Item 0 · Item 1 · Item 2 · Item 3' })
  expect(goods(empty!)).toMatchObject({ photos: [], frames: 1, more: undefined, names: undefined })
  // A page without a single photo has no frames at all.
  for (const card of cardsOf(row({ line_count: 2, items: items('', '') }), row({ id: '2' }))) expect(goods(card)).toMatchObject({ photos: [], frames: 0 })
})

it('fits four goods in a row on a 320px phone', () => {
  const css = readFileSync(new URL('./styles.css', import.meta.url), 'utf8')
  const phone = css.slice(css.lastIndexOf('@media (max-width: 40rem)', css.indexOf('  .merqa-ac-order-card { padding: 16px; }')))
  const size = Number(phone.match(/\.merqa-ac-order-card__goods > :not\(:only-child\) \{ width: (\d+)px; height: \1px; \}/)![1])
  const gap = Number(css.match(/\.merqa-ac-order-card__goods \{[^}]*gap: (\d+)px/)![1])
  // The page and the card each keep 16px at both sides.
  expect(4 * size + 3 * gap).toBeLessThanOrEqual(320 - 2 * 16 - 2 * 16)
})

it('loads as the same cards', () => {
  const html = renderToStaticMarkup(createElement(OrdersSkeleton))
  expect(html).toMatch(/^<ul class="merqa-ac-orders" aria-hidden="true">/)
  expect(html.match(/<li class="merqa-ac-order-card /g)).toHaveLength(3)
  expect(html).not.toContain('loom-Card')
  // The parts of a card, in its order.
  const parts = (card: string) => [...card.matchAll(/merqa-ac-order-card__(item|head|action)"/g)].map((m) => m[1])
  expect(parts(html.split('<li ')[1]!)).toEqual(['item', 'head', 'action'])
  expect(parts(cardsOf(row({ items: [{ name: 'Linen shirt', quantity: 1, image: '/a.jpg' }] }))[0]!)).toEqual(['item', 'head', 'action'])
})

it('names the company, its PO number, terms and tax on the order, and asks nothing before approval', () => {
  const order = (over: Partial<Order> = {}) => ({
    ...row(), totals: { subtotal: 10000, discount: 0, shipping: 0, tax: 0, total: 10000, refunded: 0 }, payment_state: 'none', line_items: [], shipments: [], returns: [], refunds: [], replacement_for: null,
    billing_address: {}, shipping_address: {}, updates: [], service_requests: { can_return: false, can_cancel: false, requests: [] }, company_purchase: purchase, ...over,
  }) as unknown as Order
  const page = createElement(OrderView, { id: '1' })
  const html = draw(page, { order: order({ company_purchase: { ...purchase, reverse_charge: true } }) })
  for (const [label, value] of [['Company', 'ABC'], ['Location', 'Depot'], ['PO number', 'PO-9'], ['Payment terms', 'Net 30 days'], ['Tax', 'Reverse charge']]) expect(html).toContain(`<dt>${label}</dt><dd><span>${value}`)
  const draft = draw(page, { order: order({ status: 'checkout-draft', status_name: 'checkout-draft' }) })
  for (const text of ['Waiting for approval', 'Payment is due after the order is approved']) expect(draft).toContain(text)
  expect(draft).not.toMatch(/checkout-draft|checkouts\/pay/)
  expect(draw(page, { order: order({ company_purchase: undefined }) })).not.toMatch(/<dt>Company<|<dt>Location<|Personal order/)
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
