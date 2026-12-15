// Mollie's checkout data (packages/contracts/payments-mollie.md "Checkout data"): which of the methods the
// Bridge listed this cart can use, and the payment_data a submit carries. Every method then pays on
// Mollie's hosted page through the generic redirect next action.

export type MollieMethod = { id: string; title: string; delayed: boolean; minimum: string; maximum: string | null; currency: string }

const ZERO_DECIMAL = ['JPY', 'ISK']

/** A Mollie decimal amount ("10.00") in minor units of its currency, or null when it is not one. */
export function minorUnits(value: unknown, currency: string): number | null {
  if (typeof value !== 'string' || !/^(0|[1-9][0-9]{0,9})(\.[0-9]{2})?$/.test(value)) return null
  const [whole, fraction = '00'] = value.split('.')
  if (ZERO_DECIMAL.includes(currency.toUpperCase())) return fraction === '00' ? Number(whole) : null
  return Number(whole) * 100 + Number(fraction)
}

/**
 * The methods this cart can pay with. Mollie already chose them for the amount and currency the cart was
 * asked with; bounds are checked again only when they are in the cart's currency (for a non-EUR cart Mollie
 * may answer EUR bounds, which say nothing about this total).
 */
export function mollieOffers(methods: unknown, amount: number, currency: string): MollieMethod[] {
  if (!Array.isArray(methods)) return []
  const code = currency.toUpperCase()
  return methods.filter((m): m is MollieMethod => {
    if (!m || typeof m.id !== 'string' || typeof m.title !== 'string' || typeof m.currency !== 'string') return false
    if (m.currency.toUpperCase() !== code) return true
    const min = minorUnits(m.minimum, code)
    const max = m.maximum == null ? null : minorUnits(m.maximum, code)
    return min !== null && amount >= min && (m.maximum == null || (max !== null && amount <= max))
  }).map((m) => ({ id: m.id, title: m.title, delayed: m.delayed === true, minimum: m.minimum, maximum: m.maximum ?? null, currency: m.currency }))
}

/**
 * The list the shopper chooses from: the cart's own Mollie methods (checkout.mollie_methods, which Mollie
 * answered for the cart's amount, currency and billing country), filtered again for the current total. The
 * form-level list only names the merchant's choice and carries no currency, so it offers nothing by itself.
 */
export function mollieChoices(cartMethods: unknown, formMethods: unknown, amount: number, currency: string): MollieMethod[] {
  return mollieOffers(Array.isArray(cartMethods) ? cartMethods : formMethods, amount, currency)
}

/** What a submit sends for the chosen method; throws when the choice is not on offer. */
export function mollieData(chosen: string, offers: MollieMethod[], generation: unknown): Record<string, string> {
  if (!offers.some((m) => m.id === chosen) || typeof generation !== 'string' || !/^[1-9][0-9]*$/.test(generation)) throw new Error('unavailable')
  return { merqa_mollie_method: chosen, merqa_mollie_generation: generation }
}

type Translate = (key: string, vars?: Record<string, string | number>) => string

/**
 * The shopper's name for a Mollie method: brands as the Stripe list writes them (iDEAL with its Wero co-brand), card and
 * bank transfer in the page's language; a method the page does not know yet keeps the Bridge's title.
 */
export function mollieTitle(method: Pick<MollieMethod, 'id' | 'title'>, t: Translate): string {
  switch (method.id) {
    case 'ideal': return 'iDEAL | Wero'
    case 'bancontact': return 'Bancontact'
    case 'applepay': return 'Apple Pay'
    case 'creditcard': return t('mollie_card')
    case 'banktransfer': return t('bank_transfer_title')
  }
  return method.title
}

/** One plain line under the name: where the payment finishes, or that a transfer order waits for the money. */
export function mollieLine(method: Pick<MollieMethod, 'id' | 'delayed'>, t: Translate): string {
  if (method.id === 'banktransfer' || method.delayed) return t('bank_transfer_line')
  if (method.id === 'ideal' || method.id === 'bancontact') return t('bank_redirect')
  return t('mollie_redirect')
}

/**
 * Apple Pay only where this browser can pay with it (Safari with a card in Wallet); Mollie's page would otherwise refuse
 * it after the order is placed. Reads the browser's own ApplePaySession, no script is loaded.
 */
export function applePayReady(scope: unknown): boolean {
  try {
    const session = (scope as { ApplePaySession?: { canMakePayments?: () => boolean } } | undefined)?.ApplePaySession
    return typeof session?.canMakePayments === 'function' && session.canMakePayments() === true
  } catch {
    return false
  }
}
