// O-9 (s6 regression 3): a checkout that could not load said so twice, in the page heading and again in the
// banner under it, with a second reload link. The failed page now says it once; the banner carries only a
// reason the store gave for the cart, without repeating the page's own links.
import { afterEach, expect, it, vi } from 'vitest'
import { createStore } from './page/store'

afterEach(() => vi.unstubAllGlobals())

const form = { countries: [], shipping_countries: [], payment_methods: [], fields: { address: [], order: [], contact: [] }, address_locale: {} } as any

async function failedWith(status: number, error: { code: string; message: string }) {
  vi.stubGlobal('window', { location: { pathname: '/checkout/', href: 'https://shop.test/checkout/', search: '' } })
  vi.stubGlobal('document', { dispatchEvent: () => true })
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ error }), { status, headers: { 'Content-Type': 'application/json' } })))
  const store = createStore({ home_url: '/', cart_url: '/cart/', locale: 'de', locale_code: 'de_DE', form })
  await store.start()
  expect(store.view.value).toBe('failed')
  return store
}

it('a checkout that could not load leaves the banner to the page heading', async () => {
  const store = await failedWith(500, { code: 'internal', message: 'injected' })
  expect(store.banner.value).toBeNull()
})

it('a cart the store refused keeps its reason under the heading, without a second cart link', async () => {
  const store = await failedWith(409, { code: 'cart_expired', message: 'Ihr Warenkorb ist abgelaufen.' })
  expect(store.banner.value).toMatchObject({ message: 'Ihr Warenkorb ist abgelaufen.', kind: 'error' })
  expect(store.banner.value?.action).toBeUndefined()
})
