import { expect, it, vi } from 'vitest'

import { availableChanges, followPayment, needsConsent, chargeDate, localDay, cardSubmission, type Contract } from './subscriptions'

const active = {
  status: 'active', block_reason: '', first_paid: true, processing: false,
  next_due_at: '2028-01-01T09:00:00Z', payment_order: '', retry_order: '', retry_total: 0,
} satisfies Partial<Contract>

it('allows stopping future charges while an order is in flight, never retrying it', () => {
  const processing = { ...active, processing: true, payment_order: '42' }
  expect(availableChanges(processing)).toEqual(['payment', 'pause', 'cancel'])
  expect(availableChanges({ ...processing, status: 'cancelled' })).toEqual([])
  expect(availableChanges({ ...active, first_paid: false, status: 'pending' })).toEqual(['cancel'])
})

it('limits a price block to renewed consent and requires explicit retry eligibility after a decline', () => {
  const paused = { ...active, status: 'paused' as const, block_reason: 'cap_exceeded' }
  expect(availableChanges(paused)).toContain('authorize')
  expect(availableChanges(paused)).not.toContain('resume')
  const declined = { ...paused, block_reason: 'payment_declined', first_paid: false }
  expect(availableChanges(declined)).toEqual(['cancel'])
  expect(availableChanges({ ...declined, retry_order: '43', retry_total: 4200 })).toEqual(['retry', 'cancel'])
})

it('finishes authentication only on the original order and never repeats a replacement attempt', async () => {
  const action = { provider: 'stripe', data: { client_secret: 'fixture' } }
  const answer = { order: { number: '42' }, payment: { status: 'action', next_action: action } }
  const auth = vi.fn(async () => {})
  const resume = vi.fn(async () => answer)
  await expect(followPayment('43', answer, auth, resume)).rejects.toThrow()
  expect(auth).not.toHaveBeenCalled()
  await followPayment('42', answer, auth, resume)
  expect(auth).toHaveBeenCalledExactlyOnceWith(action)
  expect(resume).toHaveBeenCalledExactlyOnceWith({ order_number: '42' })
})

it('reviews an increase above any cap or the last notice even when the original total cap still covers it', () => {
  const caps = { unit_cap: 1700, shipping_cap: 300, total_cap: 2150, notice_total: 2000 }
  const quote = { unit: 1500, shipping: 300, total: 2000 }
  expect(needsConsent(caps, quote)).toBe(false)
  expect(needsConsent(caps, { ...quote, total: 2001 })).toBe(true)
  expect(needsConsent(caps, { ...quote, shipping: 301 })).toBe(true)
  expect(needsConsent(caps, { ...quote, unit: 1701 })).toBe(true)
})

it('prefills the contract date in its own zone and keeps the controls usable with an unknown browser zone', () => {
  const instant = '2027-03-12T23:00:00Z'
  expect(localDay(instant, 'Pacific/Auckland')).toBe('2027-03-13')
  expect(localDay(instant, 'Unknown/Zone')).toBe('')
  expect(chargeDate(instant, 'Unknown/Zone', 'en')).toBe(instant)
})

it('keeps an immediate replacement charge separate from recurring consent and binds it to the reviewed order', () => {
  const c = { version: 3, retry_order: 'MQ-101', retry_total: 2400, currency: 'USD' }
  expect(cardSubmission(c, 'retry', 'pm_new', true, false)).toBeNull()
  expect(cardSubmission(c, 'retry', 'pm_new', false, true)).toBeNull()
  expect(cardSubmission(c, 'card', 'pm_new', false, false)).toBeNull()
  expect(cardSubmission(c, 'card', 'pm_new', true, false)).toEqual({ version: 3, accept_recurring: true, payment_method: 'pm_new' })
  expect(cardSubmission(c, 'retry', 'pm_new', true, true)).toEqual({
    version: 3, accept_recurring: true, confirm_payment: true, payment_method: 'pm_new',
    order_number: 'MQ-101', expected_total: 2400, currency: 'USD',
  })
})
