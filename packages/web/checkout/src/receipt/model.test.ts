import { describe, expect, it } from 'vitest'

import { addressLines, confirmationRecipient, answerView, orderAccountHref, payURL, rows, sameAddress, sampleOrder, shownInstructions, stage, statusName, translator, twoColumns, variant, withdrawalHref } from './model'
import type { ReceiptOrder } from './model'

const order = (patch: Partial<ReceiptOrder> = {}): ReceiptOrder => ({
  ...sampleOrder('USD', 2, { first: 'Shirt', second: 'Mug', rate: 'Standard', payment: 'Card' }),
  ...patch,
})

describe('stage', () => {
  it.each([
    ['processing', false, '', [], 'confirmed'],
    ['completed', false, '', [], 'confirmed'],
    ['pending', true, '', [], 'awaiting_payment'],
    // Bank transfer and cheque leave the order on hold until the money arrives.
    ['on-hold', false, 'Pay into our account.', [], 'awaiting_payment'],
    ['on-hold', false, '', [{ account_number: '1' }], 'awaiting_payment'],
    ['on-hold', false, '', [], 'on_hold'],
    ['failed', true, '', [], 'failed'],
    ['cancelled', false, '', [], 'cancelled'],
    ['refunded', false, '', [], 'refunded'],
    ['wc-shipped-custom', false, '', [], 'other'],
  ] as const)('%s (needs payment %s) reads as %s', (status, needs, instructions, accounts, want) => {
    expect(stage(order({ status, needs_payment: needs, payment_instructions: instructions, bank_accounts: [...accounts] }))).toBe(want)
  })
})

describe('statusName', () => {
  it('says the status in the page language', () => {
    const t = translator({ receipt_status_processing: 'In Bearbeitung', receipt_status_on_hold: 'Zurückgestellt' })
    expect(statusName({ status: 'processing', status_name: 'Processing' }, t)).toBe('In Bearbeitung')
    expect(statusName({ status: 'on-hold', status_name: 'On hold' }, t)).toBe('Zurückgestellt')
    expect(statusName({ status: 'completed', status_name: 'Completed' }, t)).toBe('Completed')
    expect(statusName({ status: 'wc-custom', status_name: 'Custom' }, t)).toBe('Custom')
  })
})

describe('bank debits', () => {
  // Bridge's fixed sentences for a SEPA debit it holds (OrderReceived::summary); the receipt API has no other sign.
  const processing = 'Your order has been received. Your bank is processing the SEPA Direct Debit. No further payment is needed.'
  const disputed = 'Your bank has disputed this debit. Contact the store about your order.'
  it('a bank debit in progress, a failed debit and a disputed debit read as their own stages', () => {
    const debit = (patch: Partial<ReceiptOrder>) => order({ payment_method: 'merqa_stripe', payment_method_title: 'SEPA Direct Debit', bank_accounts: [], ...patch })
    expect(stage(debit({ status: 'on-hold', payment_instructions: processing }))).toBe('bank_processing')
    expect(stage(debit({ status: 'on-hold', payment_instructions: disputed }))).toBe('disputed')
    expect(stage(debit({ status: 'processing', payment_instructions: disputed }))).toBe('disputed')
    // Days later the bank refused it: the order asks to pay again where Woo takes a payment.
    const failed = debit({ status: 'failed', payment_instructions: '', needs_payment: true })
    expect(stage(failed)).toBe('failed')
    expect(payURL(failed, '/de', 'wc_order_k')).toBe('/de/checkouts/pay?key=wc_order_k')
    // Bridge's English is not repeated as "How to pay"; a bank transfer's instructions still are.
    expect(shownInstructions(debit({ status: 'on-hold', payment_instructions: processing }))).toBe('')
    expect(shownInstructions(debit({ status: 'on-hold', payment_instructions: disputed }))).toBe('')
    expect(shownInstructions(order({ status: 'on-hold', payment_instructions: 'Pay into our account.' }))).toBe('Pay into our account.')
    // The shopper's words come from the theme, then English.
    const t = translator({ receipt_bank_processing_title: 'Deine Bank bearbeitet die Zahlung' })
    expect([t('bank_processing_title'), translator(undefined)('disputed_text')]).toEqual(['Deine Bank bearbeitet die Zahlung', 'Contact the store about your order.'])
  })
})

describe('payment_state', () => {
  const processing = 'Your order has been received. Your bank is processing the SEPA Direct Debit. No further payment is needed.'
  const disputed = 'Your bank has disputed this debit. Contact the store about your order.'
  it('the receipt renders each payment state from the field', () => {
    // Bridge (OrderReceived::payment_state) decides; the status and the sentences no longer do.
    expect(stage(order({ status: 'processing', payment_state: 'paid' }))).toBe('confirmed')
    expect(stage(order({ status: 'on-hold', payment_state: 'processing', payment_instructions: processing }))).toBe('bank_processing')
    // The field also wins when Bridge's words change (or are translated by a plugin).
    expect(stage(order({ status: 'on-hold', payment_state: 'processing', payment_instructions: 'Ihre Bank bearbeitet die Lastschrift.' }))).toBe('bank_processing')
    expect(stage(order({ status: 'failed', payment_state: 'failed', needs_payment: true }))).toBe('failed')
    expect(stage(order({ status: 'processing', payment_state: 'disputed', payment_instructions: disputed }))).toBe('disputed')
    expect(stage(order({ status: 'on-hold', payment_state: 'disputed', payment_instructions: '' }))).toBe('disputed')
    expect(stage(order({ status: 'pending', payment_state: 'awaiting_action', needs_payment: true }))).toBe('awaiting_payment')
    expect(stage(order({ status: 'on-hold', payment_state: 'awaiting_action', payment_instructions: 'Pay into our account.' }))).toBe('awaiting_payment')
    expect(stage(order({ status: 'refunded', payment_state: 'refunded' }))).toBe('refunded')
    // none: nothing to say about money, so the order's own status (a store hold is not a payment wait, whatever the gateway printed).
    expect(stage(order({ status: 'cancelled', payment_state: 'none' }))).toBe('cancelled')
    expect(stage(order({ status: 'on-hold', payment_state: 'none', payment_instructions: 'Some gateway text' }))).toBe('on_hold')
    expect(stage(order({ status: 'wc-shipped-custom', payment_state: 'none' }))).toBe('other')
    // A debit's state is told as the stage, never as "How to pay"; other instructions show as before.
    expect(shownInstructions(order({ status: 'on-hold', payment_state: 'processing', payment_instructions: processing }))).toBe('')
    expect(shownInstructions(order({ status: 'on-hold', payment_state: 'disputed', payment_instructions: disputed }))).toBe('')
    expect(shownInstructions(order({ status: 'on-hold', payment_state: 'awaiting_action', payment_instructions: 'Pay into our account.' }))).toBe('Pay into our account.')
    expect(shownInstructions(order({ status: 'on-hold', payment_state: 'none', payment_instructions: processing }))).toBe(processing)
  })

  it("a receipt without payment_state keeps today's stages", () => {
    // An older Bridge plugin on the merchant's site sends no field; a newer one may send a value this page does not know yet.
    for (const payment_state of [undefined, 'something_new']) {
      const debit = (patch: Partial<ReceiptOrder>) => order({ payment_method: 'merqa_stripe', bank_accounts: [], payment_state, ...patch })
      expect(stage(debit({ status: 'on-hold', payment_instructions: processing }))).toBe('bank_processing')
      expect(stage(debit({ status: 'processing', payment_instructions: disputed }))).toBe('disputed')
      expect(stage(debit({ status: 'on-hold', payment_instructions: 'Pay into our account.' }))).toBe('awaiting_payment')
      expect(stage(debit({ status: 'on-hold', payment_instructions: '' }))).toBe('on_hold')
      expect(stage(debit({ status: 'processing', payment_instructions: '' }))).toBe('confirmed')
      expect(stage(debit({ status: 'pending', payment_instructions: '' }))).toBe('awaiting_payment')
      expect(shownInstructions(debit({ status: 'on-hold', payment_instructions: processing }))).toBe('')
      expect(shownInstructions(debit({ status: 'on-hold', payment_instructions: 'Pay into our account.' }))).toBe('Pay into our account.')
    }
  })
})

describe('payURL', () => {
  it('links an unpaid order to its pay page by key alone', () => {
    expect(payURL(order({ status: 'pending', needs_payment: true }), '/fr', 'wc_order_a b')).toBe('/fr/checkouts/pay?key=wc_order_a%20b')
    expect(payURL(order({ status: 'failed', needs_payment: true }), '', 'k')).toBe('/checkouts/pay?key=k')
  })
  it('offers no payment when Woo would refuse it or there is no key', () => {
    expect(payURL(order({ status: 'processing', needs_payment: false }), '', 'k')).toBe('')
    expect(payURL(order({ status: 'on-hold', needs_payment: false, payment_instructions: 'x' }), '', 'k')).toBe('')
    expect(payURL(order({ status: 'pending', needs_payment: true }), '', '')).toBe('')
  })
})

describe('withdrawalHref', () => {
  it('withdrawal shortcut only links to a same-site path', () => {
    expect(withdrawalHref(order({ withdrawal_url: '/de/withdrawal/?order=DE-42' }))).toBe('/de/withdrawal/?order=DE-42')
    // A market with the function off sends no link; anything that could leave the store is no link either.
    expect(withdrawalHref(order())).toBe('')
    for (const bad of ['https://evil.test/withdrawal/', '//evil.test/withdrawal/', '/\\evil.test', 'javascript:alert(1)']) expect(withdrawalHref(order({ withdrawal_url: bad }))).toBe('')
    expect(translator(undefined)('withdraw')).toBe('Withdraw from contract here')
    expect(translator({ receipt_withdraw: 'Vertrag widerrufen' })('withdraw')).toBe('Vertrag widerrufen')
  })
})

describe('answerView', () => {
  it('maps the receipt API answer to what the page draws', () => {
    expect(answerView(200, { data: { state: 'order', order: order() } })).toMatchObject({ state: 'order' })
    expect(answerView(200, { data: { state: 'verify_email', failed: true } })).toEqual({ state: 'verify_email', failed: true })
    expect(answerView(200, { data: { state: 'login_required' } })).toEqual({ state: 'login_required' })
    expect(answerView(404, null)).toEqual({ state: 'missing' })
    expect(answerView(500, null)).toEqual({ state: 'error' })
    expect(answerView(0, null)).toEqual({ state: 'error' })
    expect(answerView(200, { data: { state: 'surprise' } })).toEqual({ state: 'error' })
  })
})

describe('addressLines', () => {
  it('reads like a postal address, empty parts left out', () => {
    expect(addressLines({ first_name: 'Alex', last_name: 'Morgan', company: '', address_1: '1 Main St', address_2: '', city: 'San Francisco', state: 'California', postcode: '94105', country: 'United States', phone: '555' }))
      .toEqual(['Alex Morgan', '1 Main St', 'San Francisco, California 94105', 'United States', '555'])
    expect(addressLines({})).toEqual([])
    expect(addressLines(undefined)).toEqual([])
  })
  it('compares two addresses by what they show', () => {
    expect(sameAddress({ first_name: 'A', city: 'X', phone: '' }, { first_name: 'A', city: 'X' })).toBe(true)
    expect(sameAddress({ first_name: 'A', city: 'X' }, { first_name: 'A', city: 'Y' })).toBe(false)
    expect(sameAddress({}, {})).toBe(false)
  })
})

describe('rows', () => {
  it('lists subtotal, each discount once, shipping, tax and refunds', () => {
    const o = order({
      totals: { subtotal: 9000, discount: 1000, shipping: 0, tax: 720, total: 8720, refunded: 500 },
      discount_display: { subtotal: 9000, lines: {}, discounts: [{ code: 'save10', amount: 1000 }, { title: 'Nothing', amount: 0 }] },
      shipping_methods: ['Free shipping'],
    })
    expect(rows(o)).toEqual([
      { kind: 'subtotal', amount: 9000 },
      { kind: 'discount', label: 'SAVE10', amount: -1000 },
      { kind: 'shipping', amount: 0 },
      { kind: 'tax', amount: 720 },
      { kind: 'refunded', amount: -500 },
    ])
  })
  it('names the tax as included when the order shows amounts with tax', () => {
    const o = order({ tax_included: true, totals: { subtotal: 9282, discount: 2963, shipping: 583, tax: 1102, total: 6902, refunded: 0 }, discount_display: undefined, shipping_methods: ['Standard'] })
    expect(rows(o)).toEqual([{ kind: 'subtotal', amount: 9282 }, { kind: 'discount', amount: -2963 }, { kind: 'shipping', amount: 583 }, { kind: 'tax_included', amount: 1102 }])
    expect(translator(undefined, 'en')('tax_included')).toBe('VAT included')
    expect(translator({ tax_included: 'Inkl. MwSt.' }, 'de')('tax_included')).toBe('Inkl. MwSt.')
  })
  it('falls back to the order discount and leaves shipping out when nothing ships', () => {
    const o = order({ totals: { subtotal: 5000, discount: 500, shipping: 0, tax: 0, total: 4500, refunded: 0 }, discount_display: undefined, shipping_methods: [] })
    expect(rows(o)).toEqual([{ kind: 'subtotal', amount: 5000 }, { kind: 'discount', amount: -500 }])
  })
})

describe('variant', () => {
  it('names the options the title does not already say', () => {
    expect(variant({ name: 'Shirt - Blue', attributes: [{ name: 'Color', value: 'Blue' }, { name: 'Size', value: 'S' }] })).toBe('S')
    expect(variant({ name: 'Mug', attributes: [] })).toBe('')
  })
})

describe('translator', () => {
  it('takes the theme receipt string, then the checkout string, then the default', () => {
    const t = translator({ receipt_thank_you: 'Merci !', summary: 'Récapitulatif', receipt_number: 'Commande {{ number }}' })
    expect(t('thank_you')).toBe('Merci !')
    expect(t('summary')).toBe('Récapitulatif')
    expect(t('total')).toBe('Total')
    expect(t('number', { number: '#7' })).toBe('Commande #7')
  })
  it('fills {name} and {{ name }} placeholders alike', () => {
    const t = translator({ receipt_confirmation: 'Sent to {{email}}.', receipt_pay: 'Pay {amount}' })
    expect(t('confirmation', { email: 'a@b.c' })).toBe('Sent to a@b.c.')
    expect(t('pay', { amount: '$1' })).toBe('Pay $1')
  })
  it('keeps a translated heading over an English default it has no translation for', () => {
    // A theme that translated "Thank you for your order!" but not the greeting by name.
    const t = translator({ receipt_thank_you: 'Merci pour votre commande !' })
    expect(t.heading('Alex')).toBe('Merci pour votre commande !')
    expect(translator({}).heading('Alex')).toBe('Thank you, Alex!')
    expect(translator({}).heading('')).toBe('Thank you for your order!')
    expect(translator({ receipt_thank_you_name: 'Merci, {{ name }} !' }).heading('Alex')).toBe('Merci, Alex !')
  })
})

describe('twoColumns', () => {
  it('keeps the order layout while the order loads, one column for every other state', () => {
    // There is no layout setting: the order is always beside the summary on wide screens.
    expect(twoColumns('loading')).toBe(true)
    expect(twoColumns('order')).toBe(true)
    for (const state of ['verify_email', 'login_required', 'missing', 'error'] as const) expect(twoColumns(state)).toBe(false)
  })
})

describe('orderAccountHref', () => {
  it('links to the order inside the shopper account in the same market', () => {
    expect(orderAccountHref('', '1042')).toBe('/account/orders/1042')
    expect(orderAccountHref('/de', 'PW 1042')).toBe('/de/account/orders/PW%201042')
    expect(orderAccountHref('/fr', '')).toBe('/fr/account')
  })
})

describe('bank transfer', () => {
  it('a bank transfer reads as values to copy, not a sentence', async () => {
    const { shownAccounts, transferRows } = await import('./model')
    const transfer = { reference: 'RF12-3456-7890-1234', amount: 4250, currency: 'EUR', account_holder: 'Stichting Mollie Payments', iban: 'NL53ABNA0627535577', bic: 'ABNANL2A' }
    // As Bridge sends it: the transfer, plus the sentence and account row kept for older pages.
    const mollie = order({ status: 'on-hold', currency: 'EUR', payment_state: 'awaiting_action', bank_transfer: transfer,
      payment_instructions: 'Transfer the order total with the payment reference RF12-3456-7890-1234. We start on your order when it arrives.',
      bank_accounts: [{ account_name: 'Stichting Mollie Payments', bank_name: '', account_number: '', sort_code: '', iban: 'NL53ABNA0627535577', bic: 'ABNANL2A' }] })
    const money = (minor: number) => '€' + (minor / 100).toFixed(2)
    expect(stage(mollie)).toBe('awaiting_payment')
    expect(shownInstructions(mollie)).toBe('')
    expect(shownAccounts(mollie)).toEqual([])
    expect(transferRows(mollie, money, 'en')).toEqual([
      { key: 'transfer_amount', shown: '€42.50', copy: '42.50' },
      { key: 'transfer_reference', shown: 'RF12-3456-7890-1234', copy: 'RF12-3456-7890-1234' },
      { key: 'transfer_holder', shown: 'Stichting Mollie Payments', copy: 'Stichting Mollie Payments' },
      { key: 'iban', shown: 'NL53 ABNA 0627 5355 77', copy: 'NL53ABNA0627535577' },
      { key: 'bic', shown: 'ABNANL2A', copy: 'ABNANL2A' },
    ])
    // The amount is copied as a German banking app reads it; a missing BIC is left out.
    expect(transferRows({ ...mollie, bank_transfer: { ...transfer, amount: 123456, bic: '' } }, money, 'de').map((r) => [r.key, r.copy])).toEqual([
      ['transfer_amount', '1234,56'], ['transfer_reference', 'RF12-3456-7890-1234'], ['transfer_holder', 'Stichting Mollie Payments'], ['iban', 'NL53ABNA0627535577'],
    ])
    // A zero-decimal currency copies whole units.
    expect(transferRows({ ...mollie, currency_decimals: 0, bank_transfer: { ...transfer, amount: 5000, currency: 'JPY' } }, (m) => '¥' + m, 'en')[0]).toEqual({ key: 'transfer_amount', shown: '¥5000', copy: '5000' })
    // An ordinary bank transfer (bacs) keeps its instructions and accounts; no transfer rows.
    const bacs = order({ status: 'on-hold', payment_instructions: 'Pay into our account.', bank_accounts: [{ account_name: 'Shop', iban: 'DE89370400440532013000' }] })
    expect(shownInstructions(bacs)).toBe('Pay into our account.')
    expect(shownAccounts(bacs)).toHaveLength(1)
    expect(transferRows(bacs, money, 'en')).toEqual([])
    // Strings: every label has English words.
    const t = translator({})
    expect(['transfer_text', 'transfer_amount', 'transfer_reference', 'transfer_holder', 'copy', 'copied'].map((k) => t(k))).toEqual([
      'Transfer the amount below with this reference. Your order ships once the money arrives.', 'Amount', 'Reference', 'Account holder', 'Copy', 'Copied'])
    expect(t('copy_label', { label: 'IBAN' })).toBe('Copy IBAN')
  })
})

describe('pickup orders', () => {
  it('a pickup order shows its point and who collects it', async () => {
    const { delivery } = await import('./model')
    const home = { first_name: 'Lena', last_name: 'Vogel', address_1: 'Torstraße 5', city: 'Berlin', postcode: '10119', country: 'Germany' }
    // The order's shipping address is the point (Bridge writes it so), with the shopper's name.
    const atPoint = { first_name: 'Lena', last_name: 'Vogel', company: 'Packstation 105', address_1: 'Invalidenstraße 1', address_2: 'Postnummer 12345678', city: 'Berlin', postcode: '10115', country: 'Germany' }
    const pickup_point = { carrier_name: 'DHL', name: 'Packstation 105', type: 'locker', street: 'Invalidenstraße', house_number: '1', postcode: '10115', city: 'Berlin', country: 'DE' }
    expect(delivery({ shipping_address: atPoint, billing_address: home, pickup_point })).toEqual({
      label: 'pickup_point', lines: ['Packstation 105', 'DHL', 'Invalidenstraße 1, 10115 Berlin'], collector: 'Lena Vogel', same: false,
    })
    // Even a billing address equal to the point is never "same as shipping" for a pickup order.
    expect(delivery({ shipping_address: atPoint, billing_address: atPoint, pickup_point }).same).toBe(false)
    // Any other order reads as before.
    expect(delivery({ shipping_address: home, billing_address: home })).toEqual({ label: 'shipping_address', lines: addressLines(home), collector: '', same: true })
    expect(delivery({ shipping_address: home, billing_address: home, pickup_point: null }).label).toBe('shipping_address')
    expect(translator(undefined)('pickup_point')).toBe('Pickup point')
    expect(translator(undefined)('collected_by')).toBe('Collected by')
  })
})

describe('translator', () => {
  it('the receipt counts in Polish plural forms', () => {
    const strings = { receipt_items_one: '{{ count }} produkt', receipt_items_other: '{{ count }} produktu', receipt_items_few: '{{ count }} produkty', receipt_items_many: '{{ count }} produktów' }
    const pl = translator(strings, 'pl-PL')
    expect([1, 3, 5, 24].map((count) => pl(count === 1 ? 'items_one' : 'items_other', { count }))).toEqual(['1 produkt', '3 produkty', '5 produktów', '24 produkty'])
    expect(translator(strings, 'en')('items_other', { count: 3 })).toBe('3 produktu')
    expect(translator(undefined, 'pl')('items_other', { count: 3 })).toBe('3 items')
  })

  it('bank transfer instructions carry the amount and the order reference', async () => {
    const { bankAccountRows } = await import('./model')
    const money = (minor: number) => '€' + (minor / 100).toFixed(2)
    const bacs = order({
      number: '1042',
      status: 'on-hold',
      currency: 'EUR',
      currency_decimals: 2,
      payment_method: 'bacs',
      totals: { subtotal: 4250, discount: 0, shipping: 0, tax: 0, total: 4250, refunded: 0 },
      bank_accounts: [{ account_name: 'Shop GmbH', bank_name: 'Sparkasse', iban: 'DE89370400440532013000', bic: 'COBADEFFXXX' }],
    })
    expect(bankAccountRows(bacs, money, 'en')).toEqual([
      { key: 'transfer_amount', shown: '€42.50', copy: '42.50' },
      { key: 'transfer_reference', shown: '#1042', copy: '1042' },
      { key: 'account_name', shown: 'Shop GmbH', copy: 'Shop GmbH' },
      { key: 'bank_name', shown: 'Sparkasse', copy: 'Sparkasse' },
      { key: 'iban', shown: 'DE89 3704 0044 0532 0130 00', copy: 'DE89370400440532013000' },
      { key: 'bic', shown: 'COBADEFFXXX', copy: 'COBADEFFXXX' },
    ])
  })
})

it('claims confirmation only after provider acceptance', () => {
  expect(confirmationRecipient(order({email:'a@example.test'}))).toBe('')
  expect(confirmationRecipient(order({email:'a@example.test', confirmation_sent:true}))).toBe('a@example.test')
})
