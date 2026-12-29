import { describe, expect, it } from 'vitest'

import { href, pageKey, parse, safeReturn } from './routes'

describe('routes', () => {
  it('maps customer account addresses to views and back', () => {
    const cases: [string, string, ReturnType<typeof parse>][] = [
      ['/account', '', { name: 'home' }],
      ['/account/orders', '', { name: 'orders', page: 1 }],
      ['/account/orders', '?page=3', { name: 'orders', page: 3 }],
      ['/account/orders', '?view=downloads', { name: 'downloads' }],
      ['/account/orders', '?view=subscriptions', { name: 'subscriptions' }],
      // One subscription's page stays on the subscriptions document, which alone allows the card field.
      ['/account/orders', '?view=subscriptions&subscription=0b7e5f8a-1c2d-4e3f-8a9b-0c1d2e3f4a5b', { name: 'subscriptions', id: '0b7e5f8a-1c2d-4e3f-8a9b-0c1d2e3f4a5b' }],
      ['/account/orders/41', '', { name: 'order', id: '41' }],
      // Orders are addressed by the number the customer sees (order-numbers.md), prefix and suffix included.
      ['/account/orders/MQ-1001-EU', '', { name: 'order', id: 'MQ-1001-EU' }],
      ['/account/addresses', '', { name: 'addresses', editing: null }],
      ['/account/addresses/shipping', '', { name: 'addresses', editing: 'shipping' }],
      ['/account/profile', '', { name: 'profile' }],
      ['/account/wishlist', '', { name: 'wishlist' }],
    ]
    for (const prefix of ['', '/eu']) {
      for (const [path, search, view] of cases) {
        expect(parse(prefix + path, search, prefix), prefix + path + search).toEqual(view)
        expect(href(view, prefix)).toBe(prefix + path + search)
      }
    }
    for (const path of ['/account/', '/my-account', '/my-account/orders/', '/account/view-order/41', '/account/orders/x', '/account/downloads', '/account/wishlist/2', '/eu/account', '/account//orders']) {
      expect(parse(path, '', '')).toEqual({ name: 'unknown' })
    }
    expect(parse('/account/orders', '?page=0', '')).toEqual({ name: 'unknown' })
    expect(parse('/account/orders', '?view=subscriptions&subscription=../x', '')).toEqual({ name: 'unknown' })
    expect(parse('/account/login', '', '')).toEqual({ name: 'home' })
  })

  it('tells one page from another, also where only the query differs', () => {
    const key = (path: string, search = '') => pageKey(parse(path, search, ''))
    expect(key('/account')).toBe(key('/account/orders'))
    expect(new Set([key('/account/orders'), key('/account/orders', '?page=2'), key('/account/orders', '?view=downloads'), key('/account/orders/41'), key('/account/orders/42')]).size).toBe(5)
    // An address dialog opens and closes on Profile without drawing the page again.
    expect(key('/account/addresses/billing')).toBe(key('/account/profile'))
  })

  it('returns only to paths on this site', () => {
    const good = ['/cart/', '/fr/checkout/order-received/7/?key=wc_order_x', '/account/orders/4']
    for (const t of good) expect(safeReturn(t)).toBe(t)
    for (const t of ['//evil.test/', 'https://evil.test/', '/\\evil.test', 'javascript:alert(1)', '', 'cart/', '/a\r\nb', '/a\tb', null])
      expect(safeReturn(t), String(t)).toBeNull()
    expect(safeReturn('/' + 'a'.repeat(2048))).toBeNull()
  })
})
