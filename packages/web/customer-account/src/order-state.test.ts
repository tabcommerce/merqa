import { describe, expect, it } from 'vitest'
import { readdirSync, readFileSync } from 'node:fs'

import type { OrderLine, Shipment } from './api'
import { requestStatus, shipping, shownInstructions, stage, statusLabel, transferRows, unshipped, updateText } from './order-state'
import { translator } from './strings'

const line = (id: number, quantity: number, refunded = 0, returned = 0): OrderLine => ({
  id, product_id: id, variation_id: 0, name: 'Line ' + id, sku: '', quantity, subtotal: 100, total: 100, image: '', attributes: [], refunded_quantity: refunded, returned_quantity: returned, review: 'none',
})
const shipment = (status: Shipment['status'], items: [number, number][]): Shipment => ({
  id: String(Math.random()), status, carrier: 'UPS', tracking_number: '', tracking_url: '', shipped_at: '', items: items.map(([line_id, quantity]) => ({ line_id, quantity })),
})
const order = (status: string, shipments: Shipment[] = [], lines = [line(1, 2), line(2, 1)]) => ({ status, needs_payment: status === 'pending', shipments, line_items: lines })

describe('order stage', () => {
  it('counts only physical items after a split shipment and partial refund', () => {
    const digital = { ...line(2, 1), digital: true, virtual: true }
    const parcel = shipment('shipped', [[1, 1]])
    const mixed = order('processing', [parcel], [line(1, 2), digital])
    expect(shipping(mixed)).toBe('partial')
    expect(unshipped(mixed)).toEqual([{ line: mixed.line_items[0], quantity: 1 }])
    const refunded = order('processing', [parcel], [line(1, 2, 1), digital])
    expect(shipping(refunded)).toBe('shipped')
    expect(unshipped(refunded)).toEqual([])
  })

  it('reads every Woo status', () => {
    expect(stage(order('pending'))).toEqual({ kind: 'unpaid' })
    expect(stage(order('failed'))).toEqual({ kind: 'failed' })
    expect(stage(order('on-hold'))).toEqual({ kind: 'on_hold' })
    expect(stage(order('cancelled'))).toEqual({ kind: 'cancelled' })
    expect(stage(order('refunded'))).toEqual({ kind: 'refunded' })
    expect(stage(order('processing'))).toEqual({ kind: 'progress', step: 1, shipping: 'none' })
    expect(stage(order('completed'))).toEqual({ kind: 'progress', step: 3, shipping: 'none' })
    expect(stage(order('wc-awaiting-pickup'))).toEqual({ kind: 'other' })
  })

  it('moves to shipped with the first parcel, all or part', () => {
    expect(stage(order('processing', [shipment('shipped', [[1, 1]])]))).toEqual({ kind: 'progress', step: 2, shipping: 'partial' })
    expect(stage(order('processing', [shipment('shipped', [[1, 2], [2, 1]])]))).toEqual({ kind: 'progress', step: 2, shipping: 'shipped' })
    // A parcel still being prepared is not shipped.
    expect(stage(order('processing', [shipment('preparing', [[1, 2]])]))).toEqual({ kind: 'progress', step: 1, shipping: 'none' })
  })

  it('does not owe refunded or returned units', () => {
    const lines = [line(1, 2, 1), line(2, 1, 0, 1)]
    expect(shipping({ shipments: [shipment('shipped', [[1, 1]])], line_items: lines })).toBe('shipped')
    expect(unshipped({ shipments: [], line_items: lines }).map((x) => [x.line.id, x.quantity])).toEqual([[1, 1]])
  })

  it('lists what is in no parcel yet', () => {
    const o = order('processing', [shipment('shipped', [[1, 1]]), shipment('preparing', [[2, 1]])])
    expect(unshipped(o).map((x) => [x.line.id, x.quantity])).toEqual([[1, 1]])
  })

  it('names a processing order by its parcels', () => {
    const t = (k: string) => k
    expect(statusLabel('processing', 'Processing', 'partial', t)).toBe('order.partially_shipped')
    expect(statusLabel('processing', 'Processing', 'shipped', t)).toBe('order.step_shipped')
    expect(statusLabel('processing', 'Processing', 'none', t)).toBe('order.status_processing')
    expect(statusLabel('completed', 'Completed', 'shipped', t)).toBe('order.status_completed')
    expect(statusLabel('refunded', 'Refunded', 'none', t)).toBe('order.status_refunded')
  })

  // N-6 (s6 regression): a German account page showed the order card as "Processing"; a refunded order says so.
  it('says every order status in the theme language by its key, the server name only for an unknown key', () => {
    const theme = (file: string) => {
      const order = JSON.parse(readFileSync(new URL('../../../go/starter/theme/locales/' + file, import.meta.url), 'utf8')).customer.order
      return Object.fromEntries(Object.entries(order).map(([k, v]) => ['order.' + k, String(v)]))
    }
    const statuses = ['pending', 'processing', 'on-hold', 'completed', 'cancelled', 'failed', 'refunded']
    for (const file of ['en.default.json', 'de.json', 'zh-CN.json', 'fr.json', 'es.json']) {
      const t = translator(theme(file), file)
      for (const status of statuses) expect(statusLabel(status, 'English', 'none', t), file + ' ' + status).not.toMatch(/^(English|order\.)/)
    }
    expect(statusLabel('processing', 'Processing', 'none', translator(theme('de.json'), 'de'))).toBe('In Bearbeitung')
    expect(statusLabel('refunded', 'Refunded', 'none', translator(theme('de.json'), 'de'))).toBe('Erstattet')
    expect(statusLabel('refunded', 'Refunded', 'none', translator(theme('zh-CN.json'), 'zh-CN'))).toBe('已退款')
    expect(statusLabel('refunded', 'Refunded', 'none', translator({}, 'en'))).toBe('Refunded')
    expect(statusLabel('checkout-draft', 'Draft', 'none', translator({}, 'en'))).toBe('Draft')
  })

  // s6 regression follow-up: the order's timeline wrote Merqa's own events in English ("Order placed.") on a German page.
  it('writes Merqa’s own timeline events in the theme language and a merchant’s note as written', () => {
    const theme = (file: string) => {
      const customer = JSON.parse(readFileSync(new URL('../../../go/starter/theme/locales/' + file, import.meta.url), 'utf8')).customer
      return Object.fromEntries(['order', 'account'].flatMap((group) => Object.entries(customer[group]).map(([k, v]) => [group + '.' + k, String(v)])))
    }
    const de = translator(theme('de.json'), 'de')
    const zh = translator(theme('zh-CN.json'), 'zh-CN')
    const placed = { text: 'Order placed.', kind: 'order_placed' }
    const shipped = { text: 'Shipment created: 2 item(s) with DHL, tracking 00340.', kind: 'shipment_created', params: { count: '2', carrier: 'DHL', tracking: '00340' } }
    expect(updateText(placed, de)).toBe('Bestellung aufgegeben.')
    expect(updateText(placed, zh)).toBe('订单已提交。')
    expect(updateText(shipped, de)).toBe('Versandt · 2 Artikel · DHL · Sendungsnummer 00340')
    expect(updateText({ ...shipped, params: { count: '1' } }, zh)).toBe('已发货 · 1 件商品')
    expect(updateText({ text: 'Order cancelled: out of stock', kind: 'cancelled', params: { reason: 'Nicht lieferbar' } }, de)).toBe('Bestellung storniert: Nicht lieferbar')
    expect(updateText({ text: 'Order cancelled.', kind: 'cancelled' }, zh)).toBe('订单已取消。')
    expect(updateText({ text: 'Danke für Ihre Geduld!' }, de)).toBe('Danke für Ihre Geduld!')
    expect(updateText({ text: 'Something new.', kind: 'later_kind' }, de)).toBe('Something new.')
    // The timeline's "shipped" reads as the progress step's word in every language.
    for (const file of readdirSync(new URL('../../../go/starter/theme/locales/', import.meta.url)).filter((f) => f.endsWith('.json') && !f.includes('schema'))) {
      const order = JSON.parse(readFileSync(new URL('../../../go/starter/theme/locales/' + file, import.meta.url), 'utf8')).customer.order
      expect(order.event_shipped, file).toBe(order.step_shipped)
    }
    expect(updateText(placed, translator({}, 'en'))).toBe('Order placed.')
    for (const file of ['en.default.json', 'de.json', 'zh-CN.json', 'fr.json', 'es.json', 'ja.json', 'ar.json']) {
      const t = translator(theme(file), file)
      for (const u of [placed, shipped, { text: '', kind: 'cancelled' }]) expect(updateText(u, t), file).not.toMatch(/order\.|\{\{/)
    }
  })

  it('every request status has a label', () => {
    const t = (k: string) => k
    expect(requestStatus('requested', t)).toEqual({ label: 'order.request_pending', tone: 'attention' })
    expect(requestStatus('pending', t)).toEqual({ label: 'order.request_pending', tone: 'attention' })
    expect(requestStatus('approved', t)).toEqual({ label: 'order.request_approved', tone: 'info' })
    expect(requestStatus('declined', t)).toEqual({ label: 'order.request_declined', tone: 'critical' })
    expect(requestStatus('completed', t)).toEqual({ label: 'order.request_completed', tone: 'success' })
    expect(requestStatus('unexpected_state', t).label).not.toBe('unexpected_state')
    expect(requestStatus('unexpected_state', t).label).toBe('order.request_pending')
  })

  it('reads a delayed payment from payment_state', () => {
    // Bridge's English sentences are only what an older page read; payment_state decides, in every language.
    const said = 'Your order has been received. Your bank is processing the SEPA Direct Debit. No further payment is needed.'
    const debit = { ...order('on-hold'), payment_state: 'processing', payment_instructions: said }
    expect(stage(debit)).toEqual({ kind: 'bank_processing' })
    expect(shownInstructions(debit, stage(debit))).toBe('')
    // Any wording, any status: the state is what counts.
    const german = { ...order('processing'), payment_state: 'processing', payment_instructions: 'Ihre Bank bearbeitet die Lastschrift.' }
    expect(stage(german)).toEqual({ kind: 'bank_processing' })
    const disputed = { ...order('completed'), payment_state: 'disputed', payment_instructions: 'anything' }
    expect(stage(disputed)).toEqual({ kind: 'disputed' })
    expect(shownInstructions(disputed, stage(disputed))).toBe('')
    // A bank transfer not yet arrived waits for payment and keeps the store's instructions.
    const transfer = { ...order('on-hold'), payment_state: 'awaiting_action', payment_instructions: 'Pay into IBAN DE89…' }
    expect(stage(transfer)).toEqual({ kind: 'unpaid' })
    expect(shownInstructions(transfer, stage(transfer))).toBe('Pay into IBAN DE89…')
    // Paid, none and refunded leave it to the order's status; a store hold is the store's.
    expect(stage({ ...order('processing'), payment_state: 'paid' })).toEqual({ kind: 'progress', step: 1, shipping: 'none' })
    expect(stage({ ...order('on-hold'), payment_state: 'none' })).toEqual({ kind: 'on_hold' })
    expect(stage({ ...order('refunded'), payment_state: 'refunded' })).toEqual({ kind: 'refunded' })
    // An older Bridge without the field reads as before: status and the instructions as sent.
    const older = { ...order('on-hold'), payment_instructions: said }
    expect(stage(older)).toEqual({ kind: 'on_hold' })
    expect(shownInstructions(older, stage(older))).toBe(said)
    // An unknown value is not guessed at.
    expect(stage({ ...order('on-hold'), payment_state: 'later' })).toEqual({ kind: 'on_hold' })
  })
})

describe('bank transfer', () => {
  it('a waiting bank transfer shows its values instead of the sentence', () => {
    const transfer = { reference: 'RF12-3456-7890-1234', amount: 4250, currency: 'EUR', account_holder: 'Stichting Mollie Payments', iban: 'NL53ABNA0627535577', bic: 'ABNANL2A' }
    const money = (minor: number) => '€' + (minor / 100).toFixed(2)
    expect(transferRows({ bank_transfer: transfer, currency_decimals: 2 }, money, 'de')).toEqual([
      { key: 'order.transfer_amount', shown: '€42.50', copy: '42,50' },
      { key: 'order.transfer_reference', shown: 'RF12-3456-7890-1234', copy: 'RF12-3456-7890-1234' },
      { key: 'order.transfer_holder', shown: 'Stichting Mollie Payments', copy: 'Stichting Mollie Payments' },
      { key: 'order.iban', shown: 'NL53 ABNA 0627 5355 77', copy: 'NL53ABNA0627535577' },
      { key: 'order.bic', shown: 'ABNANL2A', copy: 'ABNANL2A' },
    ])
    expect(transferRows({ currency_decimals: 2 }, money, 'en')).toEqual([])
    expect(transferRows({ bank_transfer: { ...transfer, iban: '' }, currency_decimals: 2 }, money, 'en')).toEqual([])
  })
})
