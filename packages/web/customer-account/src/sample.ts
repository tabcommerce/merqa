import type { Contract } from './subscriptions'
import type { Account, AccountApi, Addresses, CompanyLocation, CustomerField, Order, Orders, Wishlist } from './api'

// Editor previews and merqa theme dev run the account center on this fixed
// sample: no API call, nothing saved. ?__merqa_scenario=signed-out shows the
// sign-in page.

const customer = { id: 1, email: 'sample@example.test', first_name: 'Sample', last_name: 'Customer', display_name: 'Sample' }

// Drawn here, so a preview loads nothing: one kind of product has a photo, the others show the empty frame.
const shirt = 'data:image/svg+xml,' + encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 80 80"><path d="M29 16 12 27l7 13 7-4v28h28V36l7 4 7-13-17-11c-3 6-19 6-22 0Z" fill="#8fa3b5"/></svg>')

// The customer buys for themselves and for two locations of a company.
const place = { first_name: 'Sample', last_name: 'Customer', company: 'Northwind Studio', city: 'Portland', state: 'OR', postcode: '97209', country: 'US' }
const locations: CompanyLocation[] = [
  { id: '71', company: 'Northwind Studio', name: 'Portland warehouse', role: 'admin', terms: 30, review: false, flexible: false, deposit_percent: 25, address: { ...place, address_1: '48 Dock Street' }, billing_address: { ...place, address_1: '12 Market Street' } },
  { id: '72', company: 'Northwind Studio', name: 'Seattle showroom', role: 'ordering', terms: 15, review: true, flexible: true, address: { ...place, address_1: '9 Pike Street', city: 'Seattle', state: 'WA', postcode: '98101' } },
]
// The company's orders follow the calendar: their due date is ahead whenever the preview opens.
const day = (n: number) => new Date(Date.now() + n * 86400000).toISOString()
const purchases = {
  '10005': { location_id: '72', company: 'Northwind Studio', location: 'Seattle showroom', po: 'PO-2048', terms: 15, review: true },
  '10004': { location_id: '71', company: 'Northwind Studio', location: 'Portland warehouse', po: 'PO-2031', terms: 30, review: false },
}

// The orders show the states a merchant should see in a preview: a company's
// order waiting for approval and one whose balance is due; then partly
// shipped with tracking, completed with a return, an exchange and a refund,
// and the exchange's replacement waiting for payment.
const orders: Orders = {
  page: 1, pages: 1, total: 5,
  orders: [
    { id: '10005', number: '10005', created_at: day(-1), status: 'checkout-draft', status_name: 'Draft', total: 96500, currency: 'USD', currency_decimals: 2, total_formatted: 'USD 965.00', item_count: 24, needs_payment: false, pay_url: '', items: [{ name: 'Canvas tote', quantity: 24, image: '' }], shipment_state: 'none', payment_state: 'none', company_purchase: purchases['10005'] },
    { id: '10004', number: '10004', created_at: day(-9), status: 'processing', status_name: 'Processing', total: 240500, currency: 'USD', currency_decimals: 2, total_formatted: 'USD 2,405.00', item_count: 60, needs_payment: false, pay_url: '', items: [{ name: 'Linen shirt', quantity: 60, image: shirt }], shipment_state: 'shipped', payment_state: 'none', company_purchase: purchases['10004'],
      company_deposit: { percent: 25, amount: 60125, balance: 180375, terms: 30, received: true, balance_due_at: day(21) }, company_payment: { part: 'balance', amount: 180375, due_at: day(21), pay_url: '#' } },
    { id: '10003', number: '10003', created_at: '2026-11-06T10:00:00Z', status: 'pending', status_name: 'Pending payment', total: 4200, currency: 'USD', currency_decimals: 2, total_formatted: 'USD 42.00', item_count: 1, needs_payment: true, pay_url: '#', items: [{ name: 'Linen shirt', quantity: 1, image: shirt }], shipment_state: 'none', payment_state: 'none' },
    { id: '10002', number: '10002', created_at: '2026-11-04T10:00:00Z', status: 'processing', status_name: 'Processing', total: 8400, currency: 'USD', currency_decimals: 2, total_formatted: 'USD 84.00', item_count: 2, needs_payment: false, pay_url: '', items: [{ name: 'Linen shirt', quantity: 1, image: shirt }, { name: 'Canvas tote', quantity: 1, image: '' }], shipment_state: 'partial', payment_state: 'paid' },
    { id: '10001', number: '10001', created_at: '2026-10-12T10:00:00Z', status: 'completed', status_name: 'Completed', total: 7400, currency: 'USD', currency_decimals: 2, total_formatted: 'USD 74.00', item_count: 2, needs_payment: false, pay_url: '', items: [{ name: 'Wool beanie', quantity: 1, image: '' }, { name: 'Linen shirt', quantity: 1, image: shirt }], shipment_state: 'shipped', payment_state: 'partially_refunded' },
  ],
}

const address = { first_name: 'Sample', last_name: 'Customer', company: '', address_1: '1 Sample Street', address_2: '', city: 'Portland', state: 'OR', postcode: '97201', country: 'US', phone: '' }
const addresses: Addresses = {
  billing: { ...address, email: customer.email },
  shipping: address,
  countries: {
    billing: [{ code: 'US', name: 'United States', states: [{ code: 'OR', name: 'Oregon' }, { code: 'WA', name: 'Washington' }] }],
    shipping: [{ code: 'US', name: 'United States', states: [{ code: 'OR', name: 'Oregon' }, { code: 'WA', name: 'Washington' }] }],
  },
}

function order(id: string): Order {
  const row = orders.orders.find((o) => o.id === id) ?? orders.orders[1]!
  const each = Math.round((row.total - 500) / row.items.length)
  const lines = row.items.map((item, i) => ({ id: i + 1, product_id: i + 1, variation_id: 0, name: item.name, sku: '', quantity: item.quantity, subtotal: each, total: each, image: item.image, attributes: i === 0 ? [{ name: 'Size', value: 'M' }] : [], refunded_quantity: 0, returned_quantity: 0, review: 'none' as const }))
  const at = locations.find((l) => l.id === row.company_purchase?.location_id)
  const oregon = { ...address, country: 'United States', country_code: 'US', state: 'Oregon', state_code: 'OR' }
  const base: Order = {
    id: row.id, number: row.number, status: row.status, status_name: row.status_name, created_at: row.created_at,
    currency: 'USD', currency_decimals: 2, payment_method_title: at ? 'Company terms' : 'Card', shipping_methods: ['Standard shipping'], needs_payment: row.needs_payment,
    totals: { subtotal: row.total - 500, discount: 0, shipping: 500, tax: 0, total: row.total, refunded: 0 },
    line_items: lines, shipments: [], returns: [], refunds: [], replacement_for: null,
    billing_address: { ...oregon, ...(at?.billing_address ?? at?.address) }, shipping_address: { ...oregon, ...at?.address },
    company_purchase: row.company_purchase, company_deposit: row.company_deposit, company_payment: row.company_payment,
    updates: [{ date: row.created_at, text: 'Thanks for your order. We’re getting it ready.' }],
    service_requests: { can_return: row.status === 'completed', can_cancel: row.status === 'processing', requests: [] },
    pay_url: row.pay_url, payment_state: row.payment_state,
  }
  const tracked = (n: string) => ({ carrier: 'UPS', tracking_number: n, tracking_url: 'https://www.ups.com/track?tracknum=' + n })
  if (row.id === '10004') {
    base.shipments = [{ id: 's3', status: 'shipped', shipped_at: day(-7), items: [{ line_id: 1, quantity: 60 }], ...tracked('1Z999AA10123456786') }]
  }
  if (row.id === '10002') {
    base.shipments = [{ id: 's1', status: 'shipped', shipped_at: '2026-11-05T15:00:00Z', items: [{ line_id: 1, quantity: 1 }], ...tracked('1Z999AA10123456784') }]
  }
  if (row.id === '10001') {
    base.shipments = [{ id: 's2', status: 'shipped', shipped_at: '2026-10-13T15:00:00Z', items: [{ line_id: 1, quantity: 1 }, { line_id: 2, quantity: 1 }], ...tracked('1Z999AA10123456785') }]
    base.line_items[0]!.returned_quantity = 1
    base.line_items[1]!.refunded_quantity = 1
    base.returns = [{ id: 'r1', status: 'received', created_at: '2026-10-20T10:00:00Z', items: [{ line_id: 1, quantity: 1, received: 1 }], replacement: { id: '10003', number: '10003', status: 'pending', status_name: 'Pending payment' } }]
    base.refunds = [{ id: 'f1', amount: each, reason: 'Arrived damaged', created_at: '2026-10-22T10:00:00Z', items: [{ line_id: 2, quantity: 1 }] }]
    base.totals.refunded = each
  }
  if (row.id === '10003') base.replacement_for = { id: '10001', number: '10001' }
  return base
}

const wishlist: Wishlist = {
  full: false, currency: 'USD', currency_decimals: 2,
  items: [
    { product_id: 31, title: 'Linen shirt', url: '#', image: '', price: 7900, price_varies: true, compare_at: null, in_stock: true, variant_id: 0 },
    { product_id: 32, title: 'Canvas tote', url: '#', image: '', price: 3400, price_varies: false, compare_at: 4200, in_stock: true, variant_id: 32 },
    { product_id: 33, title: 'Wool beanie', url: '#', image: '', price: 2800, price_varies: false, compare_at: null, in_stock: false, variant_id: 33 },
  ],
}

export function sampleApi(signedIn: boolean): AccountApi {
  let sample: Contract = {
    id: 'sample', version: 1, product_id: 1, variant_id: 11, product_title: 'Linen shirt', variant_title: 'Sand / M', quantity: 1, orders: ['10002', '10001'],
    status: 'active', block_reason: '', first_paid: true, processing: false, timezone: 'America/Los_Angeles', weeks: 4,
    next_due_at: '2027-01-08T17:00:00Z', address, currency: 'USD', unit_cap: 3700, shipping_cap: 500, total_cap: 4200, notice_total: 4200,
    terms: 'We’ll email you before each charge. You can skip, pause or cancel future orders in your account.',
    accepted_at: '2026-10-12T10:00:00Z', payment_order: '', retry_order: '', retry_total: 0,
  }
  let state: Account = { signed_in: signedIn, customer: signedIn ? customer : null, ...(signedIn ? { company_locations: locations } : {}) }
  const signed = () => (state = { signed_in: true, customer, company_locations: locations })
  const wait = <T>(value: T) => new Promise<T>((resolve) => setTimeout(() => resolve(value), 120))
  return {
    purchases: () => wait({ contracts: [sample] }),
    quotePurchase: (_, schedule) => wait({
      ...sample, ...schedule, unit: 3700, shipping: 500, tax: 0, total: 4200, quote_digest: 'preview', next_due_at: schedule.date + 'T09:00:00-08:00',
    }),
    changePurchase: (_, change) => {
      const { action } = change
      const status = action === 'cancel' ? 'cancelled' : action === 'pause' ? 'paused' : action === 'resume' || action === 'authorize' ? 'active' : sample.status
      const next = 'date' in change ? change.date + 'T09:00:00-08:00' : sample.next_due_at
      const skipped = new Date(next!)
      if (action === 'skip') skipped.setUTCDate(skipped.getUTCDate() + sample.weeks * 7)
      sample = { ...sample, status, next_due_at: action === 'skip' ? skipped.toISOString() : next, notice_total: undefined,
        address: 'address' in change && change.address || sample.address, weeks: 'weeks' in change && change.weeks || sample.weeks }
      return wait({ contracts: [sample] })
    },
    replaceCard: () => Promise.reject(),
    purchasePayment: () => Promise.reject(),
    state: () => wait(state),
    // Any six digits sign in on the sample.
    downloads: () => wait([]),
    downloadCode: () => wait({ resend_after: 60 }),
    sendCode: () => wait({ resend_after: 60 }),
    signIn: () => wait(signed()),
    logout: () => wait((state = { signed_in: false, customer: null })),
    sendEmailCode: () => wait({ resend_after: 60 }),
    changeEmail: (email) => wait((state = { ...state, customer: { ...customer, email } })),
    orders: () => wait(orders),
    order: (id) => wait(order(id)),
    requestService: (id) => wait(order(id)),
    addresses: () => wait(addresses),
    saveAddress: () => wait(addresses),
    saveProfile: () => wait(state),
    fields: () => wait<CustomerField[]>([{ namespace: 'loyalty', key: 'tier', name: 'Member tier', type: 'single_line_text_field', value: 'Gold' }]),
    wishlist: () => wait(wishlist),
    removeFromWishlist: (id) => wait(void (wishlist.items = wishlist.items.filter((i) => i.product_id !== id))),
    attachments: () => wait([]),
    cart: () => wait({ currency: 'USD', currency_decimals: 2, items: [] }),
    addToCart: (lines) => wait({ added: lines, cart: null }),
  }
}
