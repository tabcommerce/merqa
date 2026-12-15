import { describe, expect, it } from 'vitest'
import { minorUnits, mollieChoices, mollieData, mollieOffers } from './mollie'

const methods = [
  { id: 'ideal', title: 'iDEAL', delayed: false, minimum: '0.01', maximum: '50000.00', currency: 'EUR' },
  { id: 'creditcard', title: 'Card', delayed: false, minimum: '1.00', maximum: '20.00', currency: 'EUR' },
  { id: 'banktransfer', title: 'Bank transfer', delayed: true, minimum: '0.01', maximum: null, currency: 'EUR' },
  { id: 'paypal', title: 'PayPal', delayed: false, minimum: '0.01', maximum: null, currency: 'USD' },
  { id: 'bad', title: 'Bad', delayed: false, minimum: 'ten', maximum: null, currency: 'EUR' },
]

describe('mollie checkout data', () => {
  it('mollie offers configured methods within their bounds', () => {
    // EUR bounds decide for an EUR cart; the USD row's bounds say nothing about it and do not remove it.
    expect(mollieOffers(methods, 2500, 'eur').map((m) => m.id)).toEqual(['ideal', 'banktransfer', 'paypal'])
    expect(mollieOffers(methods, 1500, 'EUR').map((m) => m.id)).toEqual(['ideal', 'creditcard', 'banktransfer', 'paypal'])
    // Bounds in another currency than the cart's do not decide (Mollie already filtered for the amount it was asked).
    expect(mollieOffers(methods, 1500, 'USD').map((m) => m.id)).toEqual(['ideal', 'creditcard', 'banktransfer', 'paypal', 'bad'])
    expect(mollieOffers(undefined, 1500, 'EUR')).toEqual([])
    expect(minorUnits('10.50', 'EUR')).toBe(1050)
    expect(minorUnits('500', 'JPY')).toBe(500)
    expect(minorUnits('1.5', 'EUR')).toBeNull()
  })

  it('sends the chosen method and generation only when it is offered', () => {
    const offers = mollieOffers(methods, 2500, 'EUR')
    expect(mollieData('ideal', offers, '3')).toEqual({ merqa_mollie_method: 'ideal', merqa_mollie_generation: '3' })
    expect(() => mollieData('creditcard', offers, '3')).toThrow()
    expect(() => mollieData('ideal', offers, '')).toThrow()
  })

  it('mollie offers the cart methods in the cart currency', () => {
    const chf = [
      { id: 'creditcard', title: 'Card', delayed: false, minimum: '1.00', maximum: '10000.00', currency: 'CHF' },
      { id: 'banktransfer', title: 'Bank transfer', delayed: true, minimum: '0.01', maximum: null, currency: 'CHF' },
    ]
    const form = [{ id: 'ideal', title: 'iDEAL', delayed: false }, { id: 'creditcard', title: 'Card', delayed: false }]
    expect(mollieChoices(chf, form, 5000, 'CHF').map((m) => m.id)).toEqual(['creditcard', 'banktransfer'])
    expect(mollieChoices(undefined, form, 5000, 'CHF')).toEqual([])
    expect(mollieChoices([], form, 5000, 'EUR')).toEqual([])
    const eurBounds = [{ id: 'creditcard', title: 'Card', delayed: false, minimum: '0.01', maximum: '20.00', currency: 'EUR' }]
    expect(mollieChoices(eurBounds, form, 5000, 'CHF').map((m) => m.id)).toEqual(['creditcard'])
  })
})

describe('mollie words', () => {
  const t = (key: string) => 'T:' + key
  it("mollie refusals read in the shopper's language", async () => {
    const { shopperSentence: providerSentence } = await import('./sentences')
    expect(providerSentence('This payment method is unavailable for this order. Choose another method.', t)).toBe('T:mollie_unavailable_order')
    expect(providerSentence('Your card was declined.', t)).toBe('Your card was declined.')
  })

  it('names each method and says where it finishes', async () => {
    const { mollieLine, mollieTitle, applePayReady } = await import('./mollie')
    const named = methods.slice(0, 3).map((m) => [mollieTitle(m, t), mollieLine(m, t)])
    expect(named).toEqual([['iDEAL | Wero', 'T:bank_redirect'], ['T:mollie_card', 'T:mollie_redirect'], ['T:bank_transfer_title', 'T:bank_transfer_line']])
    expect(mollieTitle({ id: 'bancontact', title: 'x' }, t)).toBe('Bancontact')
    expect(mollieTitle({ id: 'applepay', title: 'x' }, t)).toBe('Apple Pay')
    expect(mollieTitle({ id: 'klarna', title: 'Klarna' }, t)).toBe('Klarna')
    expect(applePayReady({ ApplePaySession: { canMakePayments: () => true } })).toBe(true)
    expect(applePayReady({ ApplePaySession: { canMakePayments: () => false } })).toBe(false)
    expect(applePayReady({})).toBe(false)
    expect(applePayReady({ ApplePaySession: { canMakePayments: () => { throw new Error('insecure') } } })).toBe(false)
  })
})
