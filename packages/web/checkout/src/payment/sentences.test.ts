import { readdirSync, readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import { isOfflineMethod, outcome, shownMessage, submitLabel } from '../model'
import { translator } from '../strings'
import { SENTENCES, shopperSentence } from './sentences'

const t = (key: string) => 'T:' + key

test("a payment provider's fixed sentences read in the shopper's language", () => {
  expect(shopperSentence('This payment method is unavailable for this order. Choose another method.', t)).toBe('T:mollie_unavailable_order')
  expect(shopperSentence(' Your payment was declined. ', t)).toBe('T:payment_declined')
  expect(shopperSentence('The payment did not complete.', t)).toBe('T:payment_not_completed')
  expect(shopperSentence('The BLIK payment was not approved.', t)).toBe('T:blik_failed')
  expect(shopperSentence('Payment settings changed — reload checkout.', t)).toBe('T:settings_changed')
  // Anything else is shown as sent (a card issuer's reason, the store's own text).
  expect(shopperSentence('Your card has insufficient funds.', t)).toBe('Your card has insufficient funds.')
})

// The Storefront's native checkout is the cart module: it places the order in the store's own tables and either settles
// it with a payment method the store handles itself or has the Payments process charge a provider for it. These tests
// read its Go source, so they fail when it changes.
const root = new URL('../../../../../', import.meta.url)
const cart = 'services/storefront/internal/modules/cart/'
const producers = readdirSync(new URL(cart, root)).filter((name) => name.endsWith('.go') && !name.endsWith('_test.go'))
const read = (name: string) => readFileSync(new URL(cart + name, root), 'utf8')

type Refusal = { file: string; status: number; code: string; message: string }

// Every refusal the native checkout answers with: its CheckoutError{Status, Code, Message} literals.
function refusals(): Refusal[] {
  const found: Refusal[] = []
  for (const file of producers) {
    for (const [, status, code, message] of read(file).matchAll(/CheckoutError\{Status: (\d+), Code: "([a-z_]+)", Message: "((?:[^"\\]|\\.)*)"/g)) {
      found.push({ file, status: Number(status), code: code!, message: message! })
    }
  }
  return found
}

// The payment methods the native checkout can settle: the `offline` map of method ID to the title a shopper reads.
// Each title is the built-in English one (storefront.DefaultPaymentTitle), kept in the storefront domain package.
const titles = readFileSync(new URL('packages/go/domain/storefront/payment_titles.go', root), 'utf8')
function offlineMethods(): Record<string, string> {
  const body = /^var offline = map\[string\]string\{([^}]*)\}$/m.exec(read('checkout.go'))?.[1] ?? ''
  return Object.fromEntries([...body.matchAll(/"([a-z_]+)": storefront\.DefaultPaymentTitle\("([a-z_]+)"\)/g)].map(([, id, method]) => {
    const english = new RegExp(`^\\t"${method}": \\{\\n\\t\\t"en": "([^"]*)"`, 'm').exec(titles)?.[1] ?? ''
    return [id!, english]
  }))
}

test('the native checkout offers the methods the store settles itself, under the titles a shopper reads', () => {
  expect(offlineMethods()).toEqual({ cod: 'Cash on delivery', bacs: 'Direct bank transfer', cheque: 'Check payments', merqa_test: 'Test payment — no charge' })
  // Cash on delivery, bank transfer and cheque take no payment on the page: the button completes the order.
  const en = translator(undefined, 'en-US')
  for (const id of ['cod', 'bacs', 'cheque']) {
    expect(isOfflineMethod(id), id).toBe(true)
    expect(submitLabel(en, { methodId: id, amount: '$42.00' }), id).toBe('Complete order · $42.00')
  }
  // The test tender marks the order paid, so the button pays.
  expect(submitLabel(en, { methodId: 'merqa_test', amount: '$42.00' })).toBe('Pay $42.00')
})

test('the native checkout refuses a payment before anything is charged, each time in words the checkout shows as sent', () => {
  const payment = refusals().filter((r) => r.code.includes('payment') && !PROVIDER_CODES.includes(r.code))
  expect([...new Set(payment.map((r) => `${r.status} ${r.code}: ${r.message}`))].sort()).toEqual([
    '403 payment_challenge_required: Complete the security check to pay.',
    '404 no_payment: There is no payment waiting for this cart.',
    '409 payment_method_unavailable: This payment method is not available. Choose another one.',
    '429 payment_rate_limited: Too many payment attempts. Try again later.',
  ])
  // A method the store does not offer is refused both when the order is placed and when an unpaid order is paid.
  expect(payment.filter((r) => r.code === 'payment_method_unavailable').map((r) => r.file).sort()).toEqual(['checkout.go', 'order.go'])
  for (const { status, code, message } of payment) {
    expect(SENTENCES[message], message).toBeUndefined()
    expect(shopperSentence(message, t)).toBe(message)
    expect(shownMessage(status, { error: { code, message } })).toBe(message)
  }
  expect(outcome(404, { error: { code: 'no_payment', message: 'There is no payment waiting for this cart.' } })).toEqual({ kind: 'retry', message: 'There is no payment waiting for this cart.' })
  // The method went away between the page's read and the submit: nothing was placed, the shopper chooses another.
  expect(outcome(409, { error: { code: 'payment_method_unavailable', message: 'This payment method is not available. Choose another one.' } }))
    .toEqual({ kind: 'retry', message: 'This payment method is not available. Choose another one.' })
})

test("the test gateway's refusals keep the form usable and read in the shopper's language", () => {
  const refused = (code: string) => refusals().find((r) => r.file === 'checkout.go' && r.code === code && /test card was|Simulated/.test(r.message))!
  const declined = refused('payment_failed')
  const failed = refused('checkout_unavailable')
  expect(outcome(declined.status, { error: declined })).toEqual({ kind: 'retry', message: declined.message, declined: true })
  expect(outcome(failed.status, { error: failed })).toEqual({ kind: 'retry', message: failed.message })
  expect(shopperSentence(declined.message, t)).toBe('T:payment_declined')
  expect(shopperSentence(failed.message, t)).toBe('T:payment_retry')
})

// The refusal codes whose message the checkout shows as a payment provider's failure (model.ts outcome).
const PROVIDER_CODES = ['payment_failed', 'payment_code_declined', 'payment_settings_changed']

test("the native checkout's provider refusals read in the shopper's language", () => {
  // The built-in test gateway's refusals (checkout.go) and a provider payment's, which goes through the Payments process (checkout_payment.go). What it refuses is said in
  // fixed sentences, each worded in SENTENCES; no other refusal of the native checkout uses one of them.
  const provider = refusals().filter((r) => PROVIDER_CODES.includes(r.code))
  expect(provider.map((r) => `${r.file} ${r.status} ${r.code}: ${r.message}`).sort()).toEqual([
    'checkout.go 402 payment_failed: The test card was declined. Try 1 to approve.',
    'checkout.go 422 payment_failed: Choose test card 1, 2 or 3.',
    'checkout_payment.go 402 payment_failed: The payment did not complete.',
    'checkout_payment.go 409 payment_settings_changed: Payment settings changed — reload checkout.',
  ])
  // The checkout only sends 1, 2 or 3 (test-gateway.test.ts), so no shopper reads the refusal of anything else.
  for (const { message } of provider.filter((r) => r.message !== 'Choose test card 1, 2 or 3.')) expect(SENTENCES[message], message).toBeDefined()
  expect(shopperSentence('The payment did not complete.', t)).toBe('T:payment_not_completed')
  expect(outcome(402, { error: { code: 'payment_failed', message: 'The payment did not complete.' } })).toEqual({ kind: 'retry', message: 'The payment did not complete.', declined: true })
  expect(outcome(409, { error: { code: 'payment_settings_changed', message: 'Payment settings changed — reload checkout.' } }).kind).toBe('reload')
  expect(refusals().filter((r) => !PROVIDER_CODES.includes(r.code)).map((r) => r.message).filter((message) => SENTENCES[message])).toEqual(['Simulated gateway error. Try 1 to approve.'])
})
