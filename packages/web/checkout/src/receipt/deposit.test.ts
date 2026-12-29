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
const order = (over: Partial<ReceiptOrder> = {}): ReceiptOrder => ({
  ...sampleOrder('USD', 2, { first: 'Cup', second: 'Plate', rate: 'Standard', payment: 'Net 30' }), status: 'pending', status_name: 'Pending payment', payment_state: 'none', needs_payment: true, company_deposit: split, ...over,
})
const t = translator(words(), 'en')

it('asks for what is still open, and for nothing once paid, ended or not yet approved', () => {
  expect(orderDeposit(t, order(), 'en')).toMatchObject({ status: 'Deposit due', rows: [{ label: 'Deposit (30%)', amount: 3000 }, { amount: 7000 }] })
  const received = orderDeposit(t, order({ company_deposit: { ...split, received: true } }), 'en')!
  expect(received.status).toBe('Deposit received')
  expect(received.note).toBe('Terms for the remaining balance: Net 30 days.')
  expect(orderDeposit(t, order({ status: 'processing', company_deposit: { ...split, received: true, settled: true } }), 'en')).toEqual({ status: 'Paid in full', rows: [], note: '' })
  expect(orderDeposit(t, order({ status: 'checkout-draft' }), 'en')).toMatchObject({ status: '', note: 'The deposit is collected only after the order is approved.' })
  for (const status of ['cancelled', 'refunded']) expect(orderDeposit(t, order({ status }), 'en')).toBeNull()
  expect(orderDeposit(t, order({ company_deposit: undefined }), 'en')).toBeNull()
})

it('never offers to charge the whole total online, nor names it as the transfer', () => {
  expect(payURL(order(), '', 'k')).toBe('')
  expect(payURL(order({ company_deposit: undefined }), '', 'k')).toContain('/checkouts/pay')
  const transfer = (o: ReceiptOrder) => bankAccountRows({ ...o, bank_accounts: [{ iban: 'DE89' }] }, String, 'en')[0]!.shown
  expect(transfer(order())).toBe('3000')
  expect(transfer(order({ company_deposit: { ...split, received: true } }))).toBe('7000')
  expect(transfer(order({ company_deposit: undefined }))).toBe('8900')
})

it('draws each state on the page', async () => {
  window.matchMedia = ((media: string) => ({ media, matches: false, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  const [{ App }, { createStore }] = [await import('./App'), await import('./store')]
  const draw = async (o: ReceiptOrder) => {
    vi.stubGlobal('fetch', vi.fn(async (url: string) => new Response(JSON.stringify({ data: String(url).includes('receipt') ? { state: 'order', order: o } : [] }), { headers: { 'Content-Type': 'application/json' } })))
    const host = document.body.appendChild(document.createElement('div'))
    const store = createStore({ home_url: '/', locale: 'en', strings: words() }, 'k')
    store.start()
    await act(async () => { render(h(App as any, { store, root: host, skeleton: '' }), host); for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r)) })
    const text = host.querySelector('[aria-labelledby=merqa-co-ty-status]')!.textContent!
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
  expect(await draw(order({ company_deposit: undefined }))).not.toContain('Deposit')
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
