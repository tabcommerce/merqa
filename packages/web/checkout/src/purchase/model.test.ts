import { expect, test, vi } from 'vitest'
import { purchaseSelection, finishPayment, planQuery, purchaseSubtotal } from './model'
import type { Answer } from '../types'

const plan = '33e15bae-7acc-401d-b803-acd73d2c9cf0'
const query = 'purchase_plan=' + plan + '&quantity=2&product_id=24'
test('a purchase URL is a single SKU selection, never a cart mutation', () => {
  expect(purchaseSelection(new URLSearchParams(query))).toEqual({ plan_id: plan, quantity: 2, product_id: 24 })
  for (const bad of [query + '&quantity=1', query.replace('=2&', '=0&'), query.replace('=2&', '=1000&'), query.replace(plan, 'broken'), '']) {
    expect(purchaseSelection(new URLSearchParams(bad))).toBeNull()
  }
})

const order = { number: '1005' }
const action = { provider: 'stripe', type: 'confirm', data: { client_secret: 'sample' } }
const pending = { status: 200, body: { data: { order, payment: { status: 'pending', next_action: action } } } }
const paid = { status: 200, body: { data: { order, payment: { status: 'success' } } } }
const list = (status: string, number = order.number) => ({ status: 200, body: { data: { contracts: [{ id: 'abc', orders: [number], status, first_paid: status === 'active', block_reason: '' }] } } })

test('authenticate and continue only the original order, then confirm renewal permission separately', async () => {
  const api = vi.fn<() => Promise<Answer>>().mockResolvedValueOnce(list('pending')).mockResolvedValueOnce(paid).mockResolvedValueOnce(list('active'))
  const authenticate = vi.fn(async () => {})
  expect(await finishPayment(api, pending, authenticate)).toEqual({ state: 'active', number: '1005' })
  expect(authenticate).toHaveBeenCalledExactlyOnceWith(action)
  expect(api.mock.calls).toEqual([['GET', 'account/purchase-contracts'], ['POST', 'account/purchase-contracts/abc/payment', { order_number: '1005' }], ['GET', 'account/purchase-contracts']])
})

test('a paid order alone does not imply an active contract', async () => {
  expect(await finishPayment(async () => list('paused'), paid, vi.fn())).toEqual({ state: 'paid', number: '1005' })
})

test('an unrelated order cannot authorize a challenge or a payment', async () => {
  const api = vi.fn(async () => list('active', '1006'))
  const authenticate = vi.fn()
  expect((await finishPayment(api, pending, authenticate)).state).toBe('pending')
  expect(authenticate).not.toHaveBeenCalled()
  expect(api).toHaveBeenCalledOnce()
})

test('a failed or unknown submission never triggers another charge', async () => {
  const api = vi.fn()
  for (const [status, state] of [[0, 'unknown'], [500, 'unknown'], [402, 'declined']] as const) {
    expect((await finishPayment(api, { status, body: null }, vi.fn())).state).toBe(state)
  }
  expect(api).not.toHaveBeenCalled()
})


test('an active contract that is blocked or still awaiting payment cannot confirm deliveries', async () => {
  for (const patch of [{ block_reason: 'payment_declined' }, { first_paid: false }]) {
    const response = list('active')
    Object.assign(response.body.data.contracts[0]!, patch)
    expect((await finishPayment(async () => response, paid, vi.fn())).state).toBe('paid')
  }
})

test('cancelled bank authentication is left with the original order', async () => {
  const api = vi.fn(async () => list('pending'))
  const result = await finishPayment(api, pending, async () => { throw new Error('cancelled') })
  expect(result).toEqual({ state: 'verify', number: '1005' })
  expect(api).toHaveBeenCalledOnce()
})

test('request quantity breaks for the selected product and display only the server subtotal', () => {
  const selection = purchaseSelection(new URLSearchParams(query))!
  expect(planQuery(selection)).toBe('purchase-plans?product_id=24&quantity=2')
  const preview = { unit: 700, subtotal: 1375, currency: 'USD' }
  expect(purchaseSubtotal(preview)).toBe(1375)
  expect(purchaseSubtotal(preview, { unit: 700, currency: 'USD' })).toBe(1375)
  expect(purchaseSubtotal(preview, { unit: 800, currency: 'USD' })).toBeNull()
  expect(purchaseSubtotal(preview, { unit: 700, currency: 'EUR' })).toBeNull()
})
