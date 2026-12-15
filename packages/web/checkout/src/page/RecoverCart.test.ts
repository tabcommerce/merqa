// @ts-nocheck — fixtures are partial API shapes, as the API's own answers are.
import assert from 'node:assert/strict'
import { test } from 'vitest'

import { restoreCart } from './RecoverCart'

// The restored cart opens in the platform checkout, which draws the pickup picker: both calls carry the capability
// like every other call of the checkout (pickup-points.md "Clients"), with the page's market and language.
test('restoring a cart says the checkout draws the pickup picker', async () => {
  const sent = []
  let answers = []
  globalThis.fetch = async (url, init) => {
    sent.push({ url, method: init.method, headers: { ...init.headers }, body: init.body })
    const next = answers.shift() || { status: 200, body: { data: {} } }
    return { status: next.status, json: async () => next.body }
  }
  try {
    const config = { market: 'de', locale_code: 'de', recovery_id: '42' }
    assert.deepEqual(await restoreCart(config, 'f'.repeat(64)), { kind: 'restored' })
    assert.deepEqual(sent.map((s) => s.method + ' ' + s.url), ['GET /api/storefront/v1/cart?market=de&locale=de', 'POST /api/storefront/v1/cart/recover?market=de&locale=de'])
    for (const s of sent) assert.equal(s.headers['X-Merqa-Checkout-Capabilities'], 'pickup_points', s.method + ' ' + s.url)
    assert.deepEqual(JSON.parse(sent[1].body), { id: 42, token: 'f'.repeat(64) })

    // The outcomes the page draws: expired, refused with the store's words, and failures before and after the mutation.
    answers = [{ status: 200, body: {} }, { status: 410, body: null }]
    assert.deepEqual(await restoreCart(config, 't'), { kind: 'expired' })
    answers = [{ status: 200, body: {} }, { status: 409, body: { error: { message: 'Out of stock' } } }]
    assert.deepEqual(await restoreCart(config, 't'), { kind: 'refused', message: 'Out of stock' })
    answers = [{ status: 503, body: null }]
    assert.deepEqual(await restoreCart(config, 't'), { kind: 'failed', submitted: false })
    answers = [{ status: 200, body: {} }, { status: 502, body: null }]
    assert.deepEqual(await restoreCart(config, 't'), { kind: 'failed', submitted: true })
  } finally {
    delete globalThis.fetch
  }
})
