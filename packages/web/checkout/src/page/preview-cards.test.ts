// @vitest-environment jsdom
// The editor turns the theme's card layout on and off in place: a refreshed preview of the checkout or the thank-you page
// takes that one body class from the fresh page and leaves every other class on the body alone.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { sampleOrder } from '../receipt/model'
import { words } from '../test-words'

const CARDS = 'merqa-co-body--cards'
const config = { home_url: '/', cart_url: '/cart/', locale: 'en', strings: words(), form: { countries: [], shipping_countries: [], address_locale: {}, payment_methods: [], fields: { contact: [], address: [], order: [] } },
  preview: { order: sampleOrder('USD', 2, { first: 'Mug', second: 'Plate', rate: 'Standard', payment: 'Card' }) } }
/** The page as the server sends it, its config escaped as html/template does. */
const page = (body: string, data = JSON.stringify(config)) => `<!doctype html><html><head><style nonce="n">:root{}</style></head><body class="${body}">
  <header class="merqa-co-header"><a class="merqa-co-shop" href="/">Shop</a></header><main id="merqa-checkout" data-config="${data.replace(/&/g, '&amp;').replace(/"/g, '&#34;')}"></main></body></html>`
const refresh = () => (window as unknown as { __merqaShellRefresh(url: string): Promise<boolean> }).__merqaShellRefresh(location.origin + location.pathname + '?__merqa_seq=2')
const stores = {
  checkout: async () => { await (await import('./store')).createStore(config as any).start() },
  receipt: async () => { await (await import('../receipt/store')).createStore(config as any, '').start() },
}
let answer: { status: number; html: string }
beforeEach(() => {
  delete (window as any).__merqaShellRefresh
  vi.stubGlobal('fetch', vi.fn(async () => new Response(answer.html, { status: answer.status })))
  // Another script's class, and a class only the fresh page has: neither is this refresh's to move.
  document.body.className = 'merqa-co-body has-consent'
})
afterEach(() => vi.unstubAllGlobals())
const classes = () => [...document.body.classList]

it.each(Object.entries(stores))('%s: follows the card layout on and off, and no other class', async (_, open) => {
  await open()
  answer = { status: 200, html: page('merqa-co-body ' + CARDS + ' elsewhere') }
  for (let i = 0; i < 2; i++) {
    expect(await refresh()).toBe(true)
    expect(classes()).toEqual(['merqa-co-body', 'has-consent', CARDS])
  }
  answer = { status: 200, html: page('merqa-co-body') }
  expect(await refresh()).toBe(true)
  expect(classes()).toEqual(['merqa-co-body', 'has-consent'])
})

it.each(Object.entries(stores))('%s: keeps the layout when the fresh page cannot be used', async (_, open) => {
  await open()
  document.body.classList.add(CARDS)
  for (const next of [{ status: 500, html: '' }, { status: 200, html: page('merqa-co-body', '{') }]) {
    answer = next
    expect(await refresh()).toBe(false)
    expect(classes()).toContain(CARDS)
  }
})
