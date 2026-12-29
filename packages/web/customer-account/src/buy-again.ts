import { companyName, type CompanyPurchase } from '../../deposits'
import type { Cart, CompanyLocation, Order } from './api'

// Buying an order again (customer-workspace.md "Theme carts and shared checkout"): whom the new order may be for, and
// what the store's current prices changed. The store decides both; nothing here prices or authorizes anything.

/** options: location ids, '' for a personal order. initial: null when the customer has to choose. lost: the company they no longer buy for. */
export type Buyers = { options: string[]; initial: string | null; lost: string }

/**
 * buyers starts from whoever the order was for. A company order whose location the customer lost starts from nothing:
 * it never turns into a personal order by itself. Null without a company anywhere: there is nothing to choose.
 */
export function buyers(purchase: CompanyPurchase | null | undefined, locations: CompanyLocation[] | undefined): Buyers | null {
  const ids = (locations ?? []).map((l) => l.id)
  if (!purchase) return ids.length ? { options: ['', ...ids], initial: '', lost: '' } : null
  const kept = ids.includes(purchase.location_id)
  return {
    options: [...(kept ? [purchase.location_id] : []), ...ids.filter((id) => id !== purchase.location_id), ''],
    initial: kept ? purchase.location_id : null,
    lost: kept ? '' : companyName(purchase),
  }
}

export type PriceChange = { name: string; before: number; after: number }

/** The lines whose unit price moved since the order, in minor units. Amounts in another currency or tax display do not compare. */
export function priceChanges(order: Pick<Order, 'currency' | 'currency_decimals' | 'tax_included' | 'line_items'>, cart: Cart): PriceChange[] {
  if (order.currency !== cart.currency || order.currency_decimals !== cart.currency_decimals || Boolean(order.tax_included) !== Boolean(cart.tax_included)) return []
  return order.line_items.flatMap((l) => {
    const now = cart.items.find((i) => i.id === (l.variation_id || l.product_id))
    if (!now || l.quantity < 1 || now.quantity < 1) return []
    const [before, after] = [Math.round(l.subtotal / l.quantity), Math.round(now.subtotal / now.quantity)]
    return before === after ? [] : [{ name: l.name, before, after }]
  })
}
