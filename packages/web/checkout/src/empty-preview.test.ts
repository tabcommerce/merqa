import { afterEach, expect, it, vi } from 'vitest'
import { createStore as checkout } from './page/store'
import { createStore as receipt } from './receipt/store'

afterEach(() => vi.unstubAllGlobals())

it('renders an empty preview instead of synthesizing priced items without source units', async () => {
  vi.stubGlobal('window', { location: { pathname: '/checkout' } })
  const fetch = vi.fn()
  vi.stubGlobal('fetch', fetch)
  const config = { home_url: '/', cart_url: '/cart', preview: { session: 'preview', adminOrigin: '', empty_sample: true },
    form: { countries: [], shipping_countries: [], payment_methods: [], fields: { address: [], order: [], contact: [] }, address_locale: {} } }
  const cart = checkout(config)
  await cart.start()
  expect(cart.view.value).toBe('empty')
  expect(cart.checkout.value).toBeNull()
  const order = receipt(config, '')
  order.start()
  expect(order.view.value.state).toBe('missing')
  expect(order.order.value).toBeNull()
  expect(fetch).not.toHaveBeenCalled()
})
