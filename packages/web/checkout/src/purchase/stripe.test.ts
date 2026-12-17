import { afterEach, expect, test, vi } from 'vitest'
import { purchaseApi } from '../api'
import { authenticate, mountCard } from './stripe'

afterEach(() => { vi.unstubAllGlobals() })

test('card data stays in the Stripe frame on the selected test account', async () => {
  const host = {} as HTMLElement
  const card = { mount: vi.fn(), destroy: vi.fn() }
  const client = { elements: () => ({ create: () => card }), createPaymentMethod: vi.fn(async () => ({ paymentMethod: { id: 'pm_123' } })) }
  const Stripe = vi.fn(() => client)
  vi.stubGlobal('window', { Stripe })
  await expect(mountCard(host, { publishable_key: 'pk_live_123' }, 'de_DE', 'closed')).rejects.toThrow('closed')
  expect(Stripe).not.toHaveBeenCalled()
  const mounted = await mountCard(host, { publishable_key: 'pk_test_123', stripe_account: 'acct_store' }, 'de_DE', 'closed')
  expect(Stripe).toHaveBeenCalledWith('pk_test_123', { locale: 'de', stripeAccount: 'acct_store' })
  expect(card.mount).toHaveBeenCalledWith(host)
  expect(await mounted.paymentMethod()).toBe('pm_123')
  expect(client.createPaymentMethod).toHaveBeenCalledWith({ type: 'card', card })
  mounted.destroy()
  expect(card.destroy).toHaveBeenCalledOnce()
})

test('authentication follows only the original test intent', async () => {
  const handleNextAction = vi.fn(async () => ({}))
  vi.stubGlobal('window', { Stripe: () => ({ handleNextAction }) })
  const data = { publishable_key: 'pk_test_x', client_secret: 'pi_1_secret_x' }
  await expect(authenticate({ provider: 'other', data }, 'en', 'closed')).rejects.toThrow('closed')
  await authenticate({ provider: 'stripe', data }, 'en', 'closed')
  expect(handleNextAction).toHaveBeenCalledExactlyOnceWith({ clientSecret: data.client_secret })
})

test.each(['checkout', 'contract/card', 'contract/payment', 'contract/retry', 'quote'])('challenge retry for purchase %s preserves body and key', async path => {
  const take = vi.fn(async () => 'proof')
  vi.stubGlobal('window', { MerqaChallenge: { take } })
  const fetch = vi.fn(async (_url: string, _options: RequestInit) => Response.json({ error: { code: 'payment_challenge_required' } }, { status: 403 }))
  vi.stubGlobal('fetch', fetch)
  const body = { idempotency_key: 'same' }
  await purchaseApi({ market: 'us' })('POST', 'account/purchase-contracts/' + path, body)
  expect(fetch).toHaveBeenCalledTimes(path === 'quote' ? 1 : 2)
  if (path !== 'quote') {
    expect(take).toHaveBeenCalledWith('payment')
    expect(fetch.mock.calls[1]?.[1]).toMatchObject({ body: JSON.stringify(body), headers: { 'X-Merqa-PoW-Proof': 'proof' } })
  }
})

test('an action carrying only the original secret uses the checkout connection', async () => {
  const handleNextAction = vi.fn(async () => ({}))
  const Stripe = vi.fn(() => ({ handleNextAction }))
  vi.stubGlobal('window', { Stripe })
  await authenticate({ provider: 'stripe', data: { client_secret: 'pi_1_secret_x' } }, 'en_US', 'closed',
    { publishable_key: 'pk_test_x', stripe_account: 'acct_shop' })
  expect(Stripe).toHaveBeenCalledExactlyOnceWith('pk_test_x', { stripeAccount: 'acct_shop', locale: 'en' })
  expect(handleNextAction).toHaveBeenCalledExactlyOnceWith({ clientSecret: 'pi_1_secret_x' })
})
