// What an order row says apart: approval, payment and fulfillment; and what an order's files wait for.
import { expect, it } from 'vitest'

import type { Order, OrderRow } from './api'
import { approvalFact, fileNote, fileState, fulfillmentFact, orderFacts, orderFiles, payHref, paymentFact, stage } from './order-state'

type Row = Parameters<typeof paymentFact>[0] & Parameters<typeof fulfillmentFact>[0]
const row = (over: Partial<OrderRow>) => ({ status: 'processing', status_name: 'x', total: 1000, shipment_state: 'none', payment_state: 'none', ...over }) as Row
const split = { percent: 25, amount: 250, balance: 750, terms: 30 }

it('keeps payment, approval and fulfillment apart', () => {
  const say = (over: Partial<OrderRow>) => [approvalFact(row(over))?.key, paymentFact(row(over))?.key, fulfillmentFact(row(over))?.key]
  expect(say({ status: 'checkout-draft', company_deposit: split })).toEqual(['company_waiting', undefined, undefined])
  expect(say({ status: 'pending' })).toEqual([undefined, 'order.payment_due', undefined])
  expect(say({ status: 'pending', payment_state: 'processing' })).toEqual([undefined, 'order.confirming', undefined])
  expect(say({ status: 'on-hold' })).toEqual([undefined, 'order.confirming', undefined])
  expect(say({ status: 'on-hold', payment_state: 'awaiting_action' })).toEqual([undefined, 'order.payment_due', undefined])
  expect(say({ status: 'failed', payment_state: 'failed' })).toEqual([undefined, 'order.status_failed', undefined])
  expect(say({ payment_state: 'paid', shipment_state: 'shipped' })).toEqual([undefined, 'order.paid', 'order.step_shipped'])
  expect(say({ payment_state: 'paid', shipment_state: 'partial' })).toEqual([undefined, 'order.paid', 'order.partially_shipped'])
  expect(say({ payment_state: 'partially_refunded', status: 'completed' })).toEqual([undefined, 'order.partially_refunded', 'order.status_completed'])
  expect(say({ payment_state: 'disputed' })).toEqual([undefined, 'order.disputed', 'order.status_processing'])
  expect(say({ status: 'refunded', payment_state: 'refunded', shipment_state: 'shipped' })).toEqual([undefined, 'order.refunded', 'order.step_shipped'])
  expect(say({ status: 'cancelled' })).toEqual([undefined, undefined, 'order.status_cancelled'])
  // Cash on delivery and company terms are on their way before they are paid; a free order owes nothing.
  expect(say({})).toEqual([undefined, 'order.payment_due', 'order.status_processing'])
  expect(say({ total: 0 })).toEqual([undefined, undefined, 'order.status_processing'])
  // A store that does not say where the money stands is not read as unpaid.
  expect(say({ payment_state: undefined })).toEqual([undefined, undefined, 'order.status_processing'])
})

it('leads with what waits or went wrong, then with the goods, and keeps the rest beside it', () => {
  const say = (over: Partial<OrderRow>) => orderFacts(row(over)).map(([label, fact]) => [label, fact.key])
  expect(say({ status: 'checkout-draft', company_deposit: split })).toEqual([['order.approval', 'company_waiting']])
  expect(say({ shipment_state: 'shipped', company_deposit: { ...split, received: true } })).toEqual([['order.payment', 'company_partially_paid'], ['order.fulfillment', 'order.step_shipped']])
  expect(say({ payment_state: 'disputed', status: 'completed' })).toEqual([['order.payment', 'order.disputed'], ['order.fulfillment', 'order.status_completed']])
  // A payment that is done stays said, after the goods.
  expect(say({ payment_state: 'paid' })).toEqual([['order.fulfillment', 'order.status_processing'], ['order.payment', 'order.paid']])
  expect(say({ payment_state: 'partially_refunded', status: 'completed' })).toEqual([['order.fulfillment', 'order.status_completed'], ['order.payment', 'order.partially_refunded']])
  expect(say({ status: 'plugin-status', payment_state: undefined })).toEqual([])
})

it('follows a company deposit, whatever the order does meanwhile', () => {
  expect(paymentFact(row({ status: 'pending', company_deposit: split }))?.key).toBe('company_deposit_due')
  expect(paymentFact(row({ company_deposit: { ...split, received: true } }))?.key).toBe('company_partially_paid')
  expect(paymentFact(row({ company_deposit: { ...split, received: true, settled: true } }))?.key).toBe('order.paid')
  expect(paymentFact(row({ status: 'refunded', payment_state: 'refunded', company_deposit: { ...split, received: true, settled: true } }))?.key).toBe('order.refunded')
})

it('pays a deposit only through its own link', () => {
  const o = { status: 'pending', pay_url: '/checkouts/pay?key=k', company_deposit: split }
  expect(payHref(o)).toBe('')
  expect(payHref({ ...o, company_payment: { part: 'deposit', amount: 250, pay_url: '/checkouts/pay?key=d' } })).toBe('/checkouts/pay?key=d')
  expect(payHref({ ...o, company_payment: { part: 'deposit', amount: 250 } })).toBe('')
  expect(payHref({ ...o, status: 'checkout-draft', company_payment: { part: 'deposit', amount: 250, pay_url: '/x' } })).toBe('')
  expect(payHref({ status: 'pending', pay_url: '/checkouts/pay?key=k' })).toBe('/checkouts/pay?key=k')
})

it('says what an order’s files wait for', () => {
  const of = (over: Partial<Order>) => {
    const o = { status: 'processing', payment_state: 'paid', shipments: [], line_items: [], totals: { total: 1000 }, ...over } as unknown as Order
    return fileState(o, stage(o))
  }
  expect(of({})).toBe('ready')
  expect(of({ payment_state: 'partially_refunded' })).toBe('ready')
  expect(of({ status: 'pending', payment_state: 'none' })).toBe('unpaid')
  expect(of({ status: 'checkout-draft', payment_state: 'none' })).toBe('unpaid')
  expect(of({ payment_state: 'none' })).toBe('unpaid')
  expect(of({ payment_state: 'none', totals: { total: 0 } as Order['totals'] })).toBe('ready')
  expect(of({ status: 'on-hold', payment_state: 'awaiting_action' })).toBe('unpaid')
  expect(of({ status: 'on-hold', payment_state: 'none' })).toBe('confirming')
  expect(of({ status: 'on-hold', payment_state: 'none', bank_transfer: { iban: 'DE1' } as Order['bank_transfer'] })).toBe('unpaid')
  expect(of({ status: 'pending', payment_state: 'processing' })).toBe('confirming')
  expect(of({ status: 'failed', payment_state: 'failed' })).toBe('failed')
  expect(of({ status: 'refunded', payment_state: 'refunded' })).toBe('refunded')
  expect(of({ status: 'cancelled', payment_state: 'none' })).toBe('cancelled')
  expect(of({ payment_state: 'disputed' })).toBe('disputed')
})

it('lists only the files of the order it knows by number', () => {
  const files = [{ id: 'a', number: '1001' }, { id: 'b', number: '1002' }, { id: 'c', number: '' }]
  expect(orderFiles(files, '1001').map((f) => f.id)).toEqual(['a'])
  for (const missing of ['', undefined]) expect(orderFiles(files, missing)).toEqual([])
})

it('words every status of a file, and reads one it does not know as unavailable', () => {
  expect(['unpaid', 'failed', 'refunded', 'cancelled'].map(fileNote)).toEqual(['files.unpaid', 'files.failed', 'files.refunded', 'files.cancelled'])
  expect(['pending', 'expired', 'exhausted', 'revoked', 'unavailable', 'later'].map(fileNote)).toEqual(['download_pending', 'download_expired', 'download_exhausted', 'download_revoked', 'download_unavailable', 'download_unavailable'])
})
