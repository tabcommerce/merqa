import { readdirSync, readFileSync } from 'node:fs'
import { expect, it, vi } from 'vitest'

import { defaults, translator } from './strings'
import { availableChanges, followPayment, needsConsent, chargeDate, chargeParts, localDay, cardSubmission, scheduleDays, zoneName, type Contract } from './subscriptions'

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
  // The view prints the zone on its own line, so the date never repeats it.
  expect(chargeDate(instant, 'Pacific/Auckland', 'en')).not.toContain('Pacific/Auckland')
})

it('shows the next charge on the contract\'s own day, whatever the browser\'s zone', () => {
  // 23:00 UTC on 12 March is already 13 March in Auckland and still 12 March in Los Angeles.
  const instant = '2027-03-12T23:00:00Z'
  expect(chargeParts(instant, 'Pacific/Auckland', 'en')).toMatchObject({ month: 'Mar', day: '13', date: 'Saturday, March 13, 2027' })
  expect(chargeParts(instant, 'America/Los_Angeles', 'en')).toMatchObject({ day: '12', time: expect.stringMatching(/^3:00\sPM$/), zone: 'Pacific Time' })
  expect(chargeParts(instant, 'Unknown/Zone', 'en')).toBeNull()
  expect(zoneName('Unknown/Zone', 'en')).toBe('Unknown/Zone')
})

it('offers dates only after the notice period, counted in the contract\'s zone', () => {
  // 20:00 UTC on 4 January is noon in Los Angeles; 72 hours later is noon on the 7th, so the 8th is the first full day.
  const now = Date.parse('2027-01-04T20:00:00Z')
  expect(scheduleDays('America/Los_Angeles', now)).toEqual({ today: '2027-01-04', min: '2027-01-08' })
  expect(scheduleDays('Pacific/Auckland', now)).toEqual({ today: '2027-01-05', min: '2027-01-09' })
  expect(scheduleDays('Unknown/Zone', now)).toEqual({ today: '', min: '' })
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

it('ships the subscription words in every starter language, with the English placeholders', () => {
  const dir = new URL('../../../go/starter/theme/locales/', import.meta.url)
  const keys = Object.keys(defaults).filter((key) => key.startsWith('subscriptions.'))
  const marks = (text: string) => [...new Set(text.match(/\{\{\s*\w+\s*\}\}/g) ?? [])].sort()
  const files = readdirSync(dir).filter((f) => f.endsWith('.json') && !f.includes('schema'))
  expect(files.length).toBe(16)
  for (const file of files) {
    // The account shell passes customer.* without the prefix (account.Strings): flatten the same way.
    const customer = JSON.parse(readFileSync(new URL(file, dir), 'utf8')).customer
    const theme: Record<string, string> = Object.fromEntries(Object.entries(customer.subscriptions as Record<string, string>).map(([k, v]) => ['subscriptions.' + k, v]))
    for (const key of keys) {
      expect(theme[key], `${file} customer.${key}`).toBeTruthy()
      expect(marks(theme[key]!), `${file} customer.${key}`).toEqual(marks(defaults[key]!))
      if (file === 'en.default.json') expect(theme[key]).toBe(defaults[key])
    }
    // The calendar's own buttons (kit words) speak the page language too.
    expect(customer.kit.datePicker_previousMonth, file).toBeTruthy()
    expect(customer.kit.datePicker_nextMonth, file).toBeTruthy()
    const t = translator(theme, file.replace('.json', '').replace('en.default', 'en'))
    const consent = t('subscriptions.confirm_payment', { amount: '€24.00', number: 'MQ-101' })
    expect(consent, file).toContain('€24.00')
    expect(consent, file).toContain('MQ-101')
    expect(t('subscriptions.weeks', { count: 3 }), file).not.toMatch(/\{\{/)
  }
  const pl = JSON.parse(readFileSync(new URL('pl.json', dir), 'utf8')).customer.subscriptions
  const polish = translator({ 'subscriptions.weeks': pl.weeks, 'subscriptions.weeks_few': pl.weeks_few, 'subscriptions.weeks_many': pl.weeks_many }, 'pl')
  expect(polish('subscriptions.weeks', { count: 3 })).toBe('Co 3 tygodnie')
  expect(polish('subscriptions.weeks', { count: 6 })).toBe('Co 6 tygodni')
})
