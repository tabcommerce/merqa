import type { T } from '../strings'

/**
 * A payment provider's fixed refusals arrive as English text: they read in the shopper's language. Any other message
 * (a card issuer's reason, the store's own text, the native checkout's own refusals) is shown as sent. The Storefront's
 * native checkout sends two of these sentences for a provider payment: the payment that did not complete and the
 * changed payment settings (sentences.test.ts).
 */
export const SENTENCES: Record<string, string> = {
  'This payment method is unavailable for this order. Choose another method.': 'mollie_unavailable_order',
  'Your payment was declined.': 'payment_declined',
  'The payment did not complete.': 'payment_not_completed',
  'Payment settings changed — reload checkout.': 'settings_changed',
  'The BLIK payment was not approved.': 'blik_failed',
  // The built-in test gateway (its note above the fields says what 1, 2 and 3 do).
  'The test card was declined. Try 1 to approve.': 'payment_declined',
  'Simulated gateway error. Try 1 to approve.': 'payment_retry',
}

export function shopperSentence(message: string, t: T): string {
  const key = SENTENCES[message.trim()]
  return key ? t(key) : message
}
