import { describe, expect, it } from 'vitest'

import { addressLines, changeCountry, isEmpty, sameAddress, statesFor, toPayload } from './address'

const countries = [
  { code: 'US', name: 'United States', states: [{ code: 'CA', name: 'California' }, { code: 'NY', name: 'New York' }] },
  { code: 'CA', name: 'Canada', states: [{ code: 'ON', name: 'Ontario' }] },
  { code: 'GB', name: 'United Kingdom', states: [] },
]

describe('address', () => {
  it('address form follows the chosen country', () => {
    expect(statesFor(countries, 'US').map((s) => s.code)).toEqual(['CA', 'NY'])
    expect(statesFor(countries, 'GB')).toEqual([])
    expect(statesFor(countries, 'ZZ')).toEqual([])
    // A state that is the new country's stays; another is cleared.
    expect(changeCountry({ country: 'US', state: 'CA', city: 'SF' }, 'CA', countries)).toEqual({ country: 'CA', state: '', city: 'SF' })
    expect(changeCountry({ country: 'GB', state: 'Kent' }, 'US', countries)).toEqual({ country: 'US', state: '' })
    // Into a country without a state list: free text, start empty when coming from a list.
    expect(changeCountry({ country: 'US', state: 'NY' }, 'GB', countries)).toEqual({ country: 'GB', state: '' })
    expect(changeCountry({ country: '', state: 'Kent' }, 'GB', countries)).toEqual({ country: 'GB', state: 'Kent' })
    // Woo's fields go as typed (trimmed); shipping never sends an email.
    expect(toPayload({ first_name: ' Ann ', country: 'US', email: 'a@x.test' }, 'shipping')).toEqual({ first_name: 'Ann', country: 'US' })
    expect(toPayload({ first_name: 'Ann', email: ' a@x.test ' }, 'billing')).toEqual({ first_name: 'Ann', email: 'a@x.test' })
    // Display lines use country and state names.
    expect(addressLines({ first_name: 'Ann', last_name: 'Lee', address_1: '1 Main St', city: 'SF', state: 'CA', postcode: '94110', country: 'US' }, countries))
      .toEqual(['Ann Lee', '1 Main St', 'SF, California 94110', 'United States'])
    expect(isEmpty({ country: 'US' })).toBe(true)
    expect(isEmpty({ country: 'US', address_1: '1 Main St' })).toBe(false)
  })

  it('billing reads as the shipping address when the two are the same place', () => {
    const shipping = { first_name: 'Ann', last_name: 'Lee', address_1: '1 Main St', city: 'SF', state: 'CA', postcode: '94110', country: 'US' }
    // Billing's email is not part of the place; spacing alone is no difference.
    expect(sameAddress(shipping, { ...shipping, email: 'a@x.test' })).toBe(true)
    expect(sameAddress(shipping, { ...shipping, city: ' SF ' })).toBe(true)
    // Order addresses carry names with codes beside them.
    expect(sameAddress({ ...shipping, state: 'California', state_code: 'CA' }, { ...shipping, state: 'California', state_code: 'CA' })).toBe(true)
    expect(sameAddress(shipping, { ...shipping, address_2: 'Apt 4' })).toBe(false)
    expect(sameAddress(shipping, { ...shipping, phone: '555' })).toBe(false)
    // Two empty addresses are not "the same": there is nothing to show.
    expect(sameAddress({ country: 'US' }, { country: 'US' })).toBe(false)
  })
})

describe('pickup orders', () => {
  it('a pickup order shows its point and who collects it', async () => {
    const { orderDelivery } = await import('./address')
    const home = { first_name: 'Lena', last_name: 'Vogel', address_1: 'Torstraße 5', city: 'Berlin', postcode: '10119', country: 'DE' }
    const atPoint = { first_name: 'Lena', last_name: 'Vogel', company: 'Packstation 105', address_1: 'Invalidenstraße 1', city: 'Berlin', postcode: '10115', country: 'DE' }
    const pickup_point = { carrier_name: 'DHL', name: 'Packstation 105', type: 'locker', street: 'Invalidenstraße', house_number: '1', postcode: '10115', city: 'Berlin', country: 'DE' }
    expect(orderDelivery({ shipping_address: atPoint, billing_address: home, pickup_point }, [])).toEqual({ pickup: true, lines: ['Packstation 105', 'DHL', 'Invalidenstraße 1, 10115 Berlin'], collector: 'Lena Vogel', same: false })
    expect(orderDelivery({ shipping_address: atPoint, billing_address: atPoint, pickup_point }, []).same).toBe(false)
    expect(orderDelivery({ shipping_address: atPoint, billing_address: home, pickup_point: { ...pickup_point, country: 'FR', street: 'rue de Rivoli', house_number: '12', postcode: '75001', city: 'Paris' } }, []).lines[2]).toBe('12 rue de Rivoli, 75001 Paris')
    expect(orderDelivery({ shipping_address: home, billing_address: home }, [])).toEqual({ pickup: false, lines: addressLines(home, []), collector: '', same: true })
  })

  it('the pickup words ship in each theme language', async () => {
    const { readFileSync } = await import('node:fs')
    const { defaults } = await import('./strings')
    const dir = new URL('../../../go/starter/theme/locales/', import.meta.url)
    for (const key of ['order.pickup_point', 'order.collected_by']) {
      expect(defaults[key]).toBeTruthy()
      const [group, name] = key.split('.')
      for (const locale of ['en.default', 'de', 'es', 'fr', 'ja', 'ar', 'nl', 'pl', 'it', 'pt', 'sv', 'da', 'nb', 'fi', 'cs']) {
        const tree = JSON.parse(readFileSync(new URL(locale + '.json', dir), 'utf8'))
        expect(tree.customer?.[group!]?.[name!], `${locale} customer.${key}`).toBeTruthy()
      }
      const en = JSON.parse(readFileSync(new URL('en.default.json', dir), 'utf8'))
      expect(en.customer[group!][name!]).toBe(defaults[key])
    }
  })
})
