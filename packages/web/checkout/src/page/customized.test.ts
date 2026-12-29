// @vitest-environment jsdom
// A customized line reads the same in the summary, in the final review before the button and on the confirmation page.
import { h, render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { sampleOrder } from '../receipt/model'
import { words } from '../test-words'

const customization = [{ key: 'text', label: 'Engraving', value: '<b>Ann</b>\nLee' }, { key: 'art', label: 'Artwork', value: 'upload:C:\\fakepath\\logo.pdf|JVBERi0xLjQ=' }]
let host: HTMLElement
let data: unknown
beforeEach(() => {
  Element.prototype.scrollIntoView = () => {}
  // A phone: the final review is compact, and still says what is being made.
  window.matchMedia = ((media: string) => ({ media, matches: media.includes('max-width'), addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia
  vi.stubGlobal('fetch', vi.fn(async (url: string) => new Response(JSON.stringify({ data: /attachments|downloads/.test(String(url)) ? [] : data }), { headers: { 'Content-Type': 'application/json' } })))
  host = document.body.appendChild(document.createElement('div'))
})
afterEach(() => { act(() => render(null, host)); host.remove(); vi.unstubAllGlobals() })
const draw = async (App: any, store: any) => {
  await act(async () => { render(h(App, { store, root: host, skeleton: '' }), host) })
  await act(() => new Promise<void>((r) => setTimeout(r, 20)))
}
function reads(selector: string) {
  const text = host.querySelector(selector)!.textContent!
  for (const part of ['Engraving: <b>Ann</b>\nLee', 'Artwork: logo.pdf']) expect(text).toContain(part)
  expect(text).not.toMatch(/fakepath|JVBER|upload:/)
  expect(host.querySelector(`${selector} b`)).toBeNull()
}

it('on the checkout and its final review', async () => {
  data = {
    cart: { items: [{ key: 'a', title: 'Mug', quantity: 1, total: 1000, customization }], discounts: [], subtotal: 1000, shipping_total: 0, tax_total: 0, currency: 'USD', total: 1000, currency_decimals: 2 },
    needs_shipping: false, needs_payment: true, show_final_summary: true, billing_address: {}, shipping_address: {}, shipping_packages: [], payment_methods: ['bacs'], problems: [],
  }
  const form = { countries: [], shipping_countries: [], address_locale: {}, payment_methods: [{ id: 'bacs', title: 'Transfer', description: '', has_fields: false }], fields: { contact: [], address: [], order: [] } }
  const [{ App }, { createStore }] = [await import('./App'), await import('./store')]
  await draw(App, createStore({ home_url: '/', cart_url: '/cart/', locale: 'en', strings: words(), form: form as any }))
  reads('.merqa-co-item')
  reads('.merqa-co-review--compact .merqa-co-review__item')
})

it('on the confirmation page', async () => {
  const order = sampleOrder('USD', 2, { first: 'Mug', second: 'Plate', rate: 'Standard', payment: 'Card' })
  order.line_items[0]!.customization = customization
  data = { state: 'order', order }
  const [{ App }, { createStore }] = [await import('../receipt/App'), await import('../receipt/store')]
  await draw(App, createStore({ home_url: '/', locale: 'en', strings: words() }, 'k'))
  reads('.merqa-co-item')
})
