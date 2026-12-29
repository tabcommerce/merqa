// Data shapes of the Storefront checkout API (packages/contracts/openapi/storefront-api.openapi.yaml:
// CheckoutForm, Checkout, CheckoutResult, CheckoutStatus, CheckoutError) as the page reads them.

import type { Deposit } from '../../deposits'

export type Option = { value: string; label: string }

export type Field = {
  key: string
  label: string
  type: string
  required: boolean
  hidden: boolean
  index: number
  optional_label?: string
  autocomplete?: string
  options?: Option[]
  conditional?: boolean
}

export type Country = { code: string; name: string; states: { code: string; name: string }[]; state_label?: string; postcode_label?: string }

export type PaymentMethod = {
  id: string
  title: string
  description: string
  has_fields: boolean
  component?: string
  config?: Record<string, unknown> & { mode?: string; publishable_key?: string }
}

export type CheckoutForm = {
  fields: { contact: Field[]; address: Field[]; order: Field[] }
  countries: Country[]
  shipping_countries: string[]
  address_locale: Record<string, Record<string, Partial<Field>>>
  payment_methods: PaymentMethod[]
}

/**
 * A content block (checkout-layout.md "Blocks"): the server sends each
 * target's effective list, every block as static content with `content`
 * already sanitized to the contract's allow-list, so it is drawn as HTML.
 */
export type ContentBlock = { type: 'static_content'; heading?: string; content?: string; style?: BlockStyle; collapsible?: boolean }
/** Static content's content types (Shopify's Static content block). */
export type BlockStyle = 'plain_text' | 'warning_banner' | 'border_box' | 'subdued_box'
/** The sections that take blocks: the checkout's Information, Shipping, Payment and Order summary, the thank-you page's Order status and Order summary. */
export type BlockTarget = 'checkout_information' | 'checkout_shipping' | 'checkout_payment' | 'checkout_order_summary' | 'thank_you_order_status' | 'thank_you_order_summary'

export type Address = Record<string, string>

export type Customization = { key: string; label: string; value: string }

export type CartItem = {
  customization?: Customization[]
  characteristics?: string
  subscription?: {billing_period: string; billing_interval: number; subscription_length: number; trial_period?: string; trial_length?: number}
  key: string
  title: string
  quantity: number
  total: number
  subtotal?: number
  image?: string
  options?: { value: string }[]
  is_gift?: boolean
  prior_required?: boolean
  compare_at_subtotal?: number
  tax_shipping_notice?: { tax: 'included' | 'excluded' | 'final'; shipping: 'calculated' | 'none'; shipping_url?: string; shipping_text?: string }
  delivery_time?: { text?: string; varies: boolean }
  unit_price?: { amount: number; reference: string; varies: boolean }
  lowest_prior_price?: number
  gift_title?: string
}

/** amount comes off the merchandise; shipping_amount is what the offer took off delivery, already out of shipping_total. */
export type Discount = { code?: string; title?: string; amount: number; shipping_amount?: number; method?: string }

export type DiscountDisplay = {
  subtotal: number
  lines: Record<string, Discount[]>
  discounts: Discount[]
}

export type TransitTime = { minimum: number; maximum: number }
/** A split order's shipment of a Merqa rate (shipping.md "Presentation"): its price, or included in another shipment's. */
export type Shipment = { items: { key: string; quantity: number }[]; price: number; included: boolean; transit_time: TransitTime | null }
/** A carrier parcel shop or locker (pickup-points.md "Point"); a chosen one on a rate has no hours or distance. */
export type PickupPoint = {
  id: string; carrier: string; carrier_name: string; name: string; type: string; street: string; house_number: string; postcode: string; city: string; country: string
  post_number: 'required' | 'optional' | 'none'; post_number_value?: string
  distance_m?: number | null; opening_hours?: { day: number; open: string; close: string }[]
}
/**
 * A pickup option's rate, for a client that sent the pickup_points capability: its carriers, the chosen point, and the
 * parcels the order reaches the point in (several: no lockers are offered; absent from an older store: 1).
 */
export type RatePickup = { carriers: { code: string; name: string }[]; point: PickupPoint | null; parcels?: number }
export type Rate = { rate_id: string; name: string; price: number; selected: boolean; delivery_time?: string; description?: string; taxes?: number; transit_time?: TransitTime | null; shipments?: Shipment[]; pickup?: RatePickup }

export type Package = { package_id: string | number; name: string; rates: Rate[]; items?: { key: string; name: string }[] }

export type PolicyLink = {type: 'terms' | 'returns' | 'privacy' | 'shipping'; title: string; url: string}

/** A merchant acknowledgement box (checkout-layout.md): its proof binds the text, links and policy content shown. */
export type Acknowledgement = { id: string; required: boolean; text: string; links: PolicyLink[]; proof: string }

/** A company order's instalment (company-deposits.md "Paying by card"). */
export type PaymentPart = 'deposit' | 'balance'

/** Where a signed-in buyer may order for a company. An absent billing_address is the delivery address. */
export type CompanyLocation = {
  id: string; company: string; name: string; terms: number; review: boolean; flexible: boolean; revision: string
  address: Address; billing_address?: Address; deposit_percent?: number
}

export type Checkout = {
  company_location_id?: string
  company_locations?: CompanyLocation[]
  /** For the chosen location, in the cart currency's minor units; paid to the store, or by card where payment_methods offers it. */
  company_deposit?: Deposit
  company_tax_exempt?: boolean
  company_reverse_charge?: boolean
  policy_links?: PolicyLink[]
  policy_introduction?: string
  acknowledgements?: Acknowledgement[]
  show_final_summary?: boolean
  fees?: {name: string; total: number; tax: number}[]
  order_button_label?: string
  cart: {
    currency: string
    currency_decimals: number
    items: CartItem[]
    subtotal: number
    discount_display?: DiscountDisplay
    discounts: Discount[]
    shipping_total: number
    /** The amounts above carry their tax: tax_total is held in the total, never added to it. */
    tax_included?: boolean
    tax_total: number
    total: number
    note?: string
  }
  digital_only?: boolean
  needs_shipping: boolean
  needs_payment?: boolean
  billing_address: Address
  shipping_address: Address
  shipping_packages: Package[]
  payment_methods: string[]
  /** The Mollie methods this cart can pay with (Mollie's answer for its amount, currency and billing country). */
  mollie_methods?: unknown[]
  problems?: { code?: string; message: string; params?: { amount_minor: number; currency: string; currency_decimals: number } }[]
}

// The order as the browser sees it: its number and the thank-you address, never Woo's internal id (order-numbers.md).
export type Order = { number?: string; status?: string; received_url?: string }

export type Action = { type: string; provider: string; data: Record<string, string> }

/** message is shown under the input; '' with key: the page words it from its strings (the schema check's text is not for shoppers). */
export type FieldError = { id: string; path: string; message: string; key?: 'required' | 'bad_email' | 'fix_fields' }

export type Outcome =
  | { kind: 'done'; order: Order }
  | { kind: 'action'; action: Action; order?: Order }
  | { kind: 'resume'; action: Action }
  | { kind: 'redirect'; url: string }
  | { kind: 'poll' }
  | { kind: 'wait' }
  | { kind: 'fields'; message: string; fields: FieldError[] }
  | { kind: 'refresh'; message: string }
  | { kind: 'retry'; message?: string; declined?: boolean; code?: boolean }
  /** Pay page: the order can't be paid with its pickup point; only the store can change that, so nothing to retry. */
  | { kind: 'unpayable' }
  /** The shopper approves in another app (BLIK's banking app) while the page asks the status; seconds is the provider's time. */
  | { kind: 'approve'; seconds: number }
  // The provider answered that nothing was paid; the order waits for another payment (message: the provider's reason).
  /** code: the store says Stripe refused the shopper's one-time code (BLIK), so the page asks for a new one. */
  | { kind: 'unpaid'; message?: string; code?: boolean }
  // Payment protection refused a new payment (nothing was charged); the shopper may pay again after `seconds`.
  | { kind: 'cooldown'; message: string; seconds: number }
  | { kind: 'cart'; message: string }
  | { kind: 'reload'; message: string }
  | { kind: 'empty'; message?: string }
  // Woo refused the order because the acknowledgements changed (acknowledgement_required); nothing was placed.
  | { kind: 'terms'; message?: string }
  // The store refused the pickup point (missing, expired or foreign; pickup_point_required); nothing was placed.
  | { kind: 'pickup'; message?: string; reason?: 'again' | 'tax_area' }

/** Every API answer as {status, body}; a network failure is status 0. */
export type Answer = { status: number; body: any }
export type Api = (method: string, path: string, body?: unknown) => Promise<Answer>
