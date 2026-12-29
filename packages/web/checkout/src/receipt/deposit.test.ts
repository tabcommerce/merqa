// @vitest-environment jsdom
// A company order's deposit after checkout (packages/web/deposits.ts), in every language the account center carries too.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { expect, it, vi } from 'vitest'
import account from '../../../deposit-words.json'
import { orderDeposit, type Deposit } from '../../../deposits'
import { languages, words } from '../test-words'
import { bankAccountRows, payURL, sampleOrder, translator, type ReceiptOrder } from './model'

const split: Deposit = { percent: 30, amount: 3000, balance: 7000, terms: 30 }
const company = { location_id: '7', company: 'ABC', location: 'Depot', po: 'PO-9', terms: 30, review: true, tax_exempt: true }
const order = (over: Partial<ReceiptOrder> = {}): ReceiptOrder => ({
  ...sampleOrder('USD', 2, { first: 'Cup', second: 'Plate', rate: 'Standard', payment: 'Net 30' }), status: 'pending', status_name: 'Pending payment', payment_state: 'none', needs_payment: true, company_deposit: split, ...over,
})
const t = translator(words(), 'en')

it('asks for what is still open, and for nothing once paid, ended or not yet approved', () => {
  expect(orderDeposit(t, order(), 'en')).toMatchObject({ status: 'Deposit due', rows: [{ label: 'Deposit (30%)', amount: 3000 }, { amount: 7000 }] })
  const received = orderDeposit(t, order({ company_deposit: { ...split, received: true } }), 'en')!
  expect(received.status).toBe('Partially paid')
  expect(received.note).toBe('Terms for the remaining balance: Net 30 days.')
  expect(orderDeposit(t, order({ status: 'processing', company_deposit: { ...split, received: true, settled: true } }), 'en')).toEqual({ status: 'Paid in full', rows: [], note: '' })
  expect(orderDeposit(t, order({ status: 'checkout-draft' }), 'en')).toMatchObject({ status: '', note: 'The deposit is collected only after the order is approved.' })
  for (const status of ['cancelled', 'refunded']) expect(orderDeposit(t, order({ status }), 'en')).toBeNull()
  expect(orderDeposit(t, order({ company_deposit: undefined }), 'en')).toBeNull()
})

it('never offers to charge the whole total online, nor names it as the transfer', () => {
  expect(payURL(order(), '', 'k')).toBe('')
  expect(payURL(order({ status: 'checkout-draft', company_deposit: undefined }), '', 'k')).toBe('')
  expect(payURL(order({ company_deposit: undefined }), '', 'k')).toContain('/checkouts/pay')
  const transfer = (o: ReceiptOrder) => bankAccountRows({ ...o, bank_accounts: [{ iban: 'DE89' }] }, String, 'en')[0]!.shown
  expect(transfer(order())).toBe('3000')
  expect(transfer(order({ company_deposit: { ...split, received: true } }))).toBe('7000')
  expect(transfer(order({ company_deposit: undefined }))).toBe('8900')
})

it('draws each state on the page', async () => {
  window.matchMedia = ((media: string) => ({ media, matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  const [{ App }, { createStore }] = [await import('./App'), await import('./store')]
  const draw = async (o: ReceiptOrder, box = 'status') => {
    vi.stubGlobal('fetch', vi.fn(async (url: string) => new Response(JSON.stringify({ data: String(url).includes('receipt') ? { state: 'order', order: o } : [] }), { headers: { 'Content-Type': 'application/json' } })))
    const host = document.body.appendChild(document.createElement('div'))
    const store = createStore({ home_url: '/', locale: 'en', strings: words() }, 'k')
    store.start()
    await act(async () => { render(h(App as any, { store, root: host, skeleton: '' }), host); for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r)) })
    const text = host.querySelector(`[aria-labelledby=merqa-co-ty-${box}]`)!.textContent!
    act(() => render(null, host))
    host.remove()
    return text
  }
  expect(await draw(order())).toMatch(/^Deposit due.*\$30\.00.*\$70\.00.*Nothing is charged online/)
  const paid = await draw(order({ status: 'processing', payment_state: 'paid', needs_payment: false, company_deposit: { ...split, received: true, settled: true } }))
  expect(paid).toContain('Paid in full')
  expect(paid).not.toMatch(/Deposit|balance|\$70/)
  const draft = await draw(order({ status: 'checkout-draft', needs_payment: false, payment_instructions: 'Pay into our account.' }))
  expect(draft).toContain('collected only after the order is approved')
  expect(draft).not.toMatch(/Pay into our account|Deposit due/)
  expect(draft).toMatch(/^Waiting for approval/)
  expect(await draw(order({ company_deposit: undefined }))).not.toContain('Deposit')
  expect(await draw(order({ company_deposit: { ...split, received: true } }))).toMatch(/^Partially paid.*\$70\.00/)
  // A card payment on its way or disputed: never "Deposit due", nor how to pay it again.
  for (const [received, amount] of [[false, '$30.00'], [true, '$70.00']] as const) {
    const confirming = await draw(order({ payment_state: 'processing', company_deposit: { ...split, received } }))
    expect(confirming).toMatch(/^Your bank is processing the payment/)
    expect(confirming).toContain(amount)
    expect(confirming).not.toMatch(/Deposit due|following the store/)
  }
  expect(await draw(order({ payment_state: 'disputed', company_deposit: { ...split, received: true } }))).toMatch(/^This payment is disputed/)
  const bare = await draw(order({ status: 'checkout-draft', status_name: 'checkout-draft', company_deposit: undefined, company_purchase: company }))
  expect(bare).toMatch(/^Waiting for approval.*Payment is due after the order is approved/)
  expect(bare).not.toContain('checkout-draft')

  const details = await draw(order({ company_purchase: company }), 'details')
  for (const text of ['Company location', 'ABC · Depot', 'Purchase order number: PO-9', 'Net 30 days', 'Tax exempt']) expect(details).toContain(text)
  expect(await draw(order({ company_purchase: { ...company, po: '', terms: 0, tax_exempt: false } }), 'details')).not.toMatch(/Purchase order|Net 0|Tax exempt/)
  expect(await draw(order(), 'details')).not.toContain('Company location')
  vi.unstubAllGlobals()
})

it('has the same words in all languages, the account center’s copy included', () => {
  expect(Object.keys(account).sort()).toEqual([...languages].sort())
  for (const lang of languages) {
    const own = words(lang)
    for (const [key, text] of Object.entries(account[lang as keyof typeof account])) expect(own[key], `${lang} ${key}`).toBe(text)
    const view = orderDeposit(translator(own, lang), order(), lang)!
    expect(JSON.stringify(view), lang).not.toMatch(/[{]{2}|company_/)
  }
})
