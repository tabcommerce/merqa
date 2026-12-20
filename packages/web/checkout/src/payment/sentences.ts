import { defaults, type T } from '../strings'

/**
 * A payment provider's fixed refusals arrive as English text: they read in the shopper's language. Any other message
 * (a card issuer's reason, the store's own text, the native checkout's own refusals) is shown as sent. The Storefront's
 * native checkout sends two of these sentences for a provider payment: the payment that did not complete and the
 * changed payment settings (sentences.test.ts). A sentence worded exactly as its key's English default is found by that default (no second
 * copy in the bundle); the rest are listed with their key.
 */
const SAME_AS_DEFAULT = ['mollie_unavailable_order', 'payment_declined', 'payment_not_completed', 'settings_changed']
const WORDED_APART: Record<string, string> = {
  'The BLIK payment was not approved.': 'blik_failed',
  // The built-in test gateway (its note above the fields says what 1, 2 and 3 do).
  'The test card was declined. Try 1 to approve.': 'payment_declined',
  'Simulated gateway error. Try 1 to approve.': 'payment_retry',
}

/** Every Storefront payment sentence the checkout words, with its key. */
export const SENTENCES: Record<string, string> = { ...Object.fromEntries(SAME_AS_DEFAULT.map((key) => [defaults[key]!, key])), ...WORDED_APART }

export function shopperSentence(message: string, t: T): string {
  const key = SENTENCES[message.trim()]
  return key ? t(key) : message
}
