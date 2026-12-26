import {afterEach, expect, it, vi} from 'vitest'
import {createStore} from './store'

afterEach(() => vi.unstubAllGlobals())

it('keeps the personal and each company delivery address separate during checkout', async () => {
  vi.stubGlobal('window', {location: {pathname: '/checkout/', href: 'https://shop.test/checkout/', search: ''}})
  vi.stubGlobal('document', {dispatchEvent: () => true})
  const home = {country: 'US', address_1: 'Home', address_2: 'Apt 3'}
  const order = {
    cart: {items: [{key: 'a', quantity: 1}], currency: 'USD', total: 3, currency_decimals: 2},
    needs_shipping: true, billing_address: {}, shipping_address: home, shipping_packages: [], payment_methods: [], problems: [],
    company_locations: [
      {id: '7', company: 'ABC', address: {country: 'US', address_1: 'Warehouse'}},
      {id: '8', company: 'ABC', flexible: true, address: {}},
    ],
  }
  vi.stubGlobal('fetch', vi.fn(async (_, options) => new Response(JSON.stringify({data: {...order, ...JSON.parse(options?.body || '{}')}}),
    {headers: {'Content-Type': 'application/json'}})))
  const form = {countries: [{code:'US', name:'United States', states:[]}], shipping_countries:['US'], payment_methods:[], fields:{address:[], order:[], contact:[]}, address_locale:{}}
  const store = createStore({home_url:'/', cart_url:'/cart/', form: form as any})
  await store.start()
  expect(store.view.value).toBe('form')
  await store.chooseCompany('7')
  expect(store.values.value.shipping_address.address_1).toBe('Warehouse')
  expect(store.values.value.shipping_address.address_2).toBeFalsy()
  await store.chooseCompany('8')
  expect(store.values.value.shipping_address.address_1).toBeFalsy()
  store.setField('shipping_address', 'address_1', 'Annex')
  store.purchaseOrder.value = 'Test'
  await store.chooseCompany('')
  expect(store.purchaseOrder.value).toBe('')
  expect(store.values.value.shipping_address).toEqual(home)
  await store.chooseCompany('8')
  expect(store.values.value.shipping_address.address_1).toBe('Annex')
})
