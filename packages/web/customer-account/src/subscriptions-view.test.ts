// One page draws every subscription: the same markup and the theme's own words, whatever paid for the first order.
import { readFileSync } from 'node:fs'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it, vi } from 'vitest'

import type { AccountApi } from './api'
import { configFrom } from './config'
import { Ctx, type AppContext } from './context'
import { translator } from './strings'
import type { Contract } from './subscriptions'
import { SubscriptionsView } from './views/Subscriptions'

// Effects do not run in a server render: the load answers at once with what the API stub returns.
vi.mock('./ui', async (original) => ({
  ...(await original<typeof import('./ui')>()),
  useLoad: (fetch: () => unknown) => ({ data: fetch(), error: null, loading: false, reload: () => {} }),
}))

const contract: Contract = {
  id: 'c1', version: 1, product_id: 7, product_title: 'House blend', quantity: 1, orders: ['103', '102', '101'], status: 'active', block_reason: '',
  first_paid: true, processing: false, timezone: 'America/Los_Angeles', weeks: 4, next_due_at: '2028-01-07T17:00:00Z',
  address: { first_name: 'Ada', last_name: 'Byron', address_1: '1 Main St', city: 'Reno', country: 'US' } as Contract['address'],
  currency: 'USD', unit_cap: 3700, shipping_cap: 500, total_cap: 4200, terms: '', accepted_at: '2027-12-10T10:00:00Z',
  payment_order: '', retry_order: '', retry_total: 0,
}

function page(over: Partial<Contract>, opts: { id?: string; strings?: Record<string, string>; locale?: string; title?: string } = {}) {
  const order = vi.fn(() => ({ payment_method_title: opts.title }))
  const api = { purchases: () => ({ contracts: [{ ...contract, ...over }], stripe_publishable_key: 'pk_test_x' }), order } as unknown as AccountApi
  const locale = opts.locale ?? 'en'
  const value = { config: configFrom({ locale }), t: translator(opts.strings ?? {}, locale), api } as unknown as AppContext
  const html = renderToStaticMarkup(createElement(Ctx.Provider, { value }, createElement(SubscriptionsView, { id: opts.id })))
  return { html, text: html.replace(/<[^>]+>/g, '\n').replace(/\n+/g, '\n'), order }
}

it('names the payment of a simulated subscription as its first order does, and says test nowhere else', () => {
  const { html, text, order } = page({ sample_order: true }, { id: 'c1', title: 'Test payment — no charge' })
  expect(order).toHaveBeenCalledExactlyOnceWith('101')
  expect(text).toContain('Test payment — no charge')
  expect(text.replace('Test payment — no charge', '')).not.toMatch(/\btest/i)
  expect(text).toContain('Delivery schedule')
  expect(text).toContain('Friday, January 7, 2028')
  expect(text).toContain('No charge scheduled')
  expect(text).not.toMatch(/email you|Next charge|Stripe/)
  expect(html).not.toContain('data-action="card"')
  for (const action of ['date', 'skip', 'frequency', 'address', 'pause', 'cancel']) expect(html).toContain(`data-action="${action}"`)
  expect(page({ sample_order: true }).text).not.toMatch(/\btest|Next charge/i)
})

it('keeps the card, the notice and the charge of a subscription paid with Stripe', () => {
  const { html, text, order } = page({}, { id: 'c1' })
  expect(order).not.toHaveBeenCalled()
  expect(text).toContain('Next charge')
  expect(text).toContain('We’ll email you the exact amount before each charge. It can’t be more than $42.00 without your approval.')
  expect(text).toContain('Card via Stripe')
  expect(html).toContain('data-action="card"')
  expect(page({ notice_total: 4100 }, { id: 'c1' }).text).toContain('$41.00')
})

it('takes the words of a simulated subscription from the theme, in its language', () => {
  for (const [file, locale] of [['de', 'de'], ['fr', 'fr'], ['zh-CN', 'zh-CN']] as const) {
    const words = JSON.parse(readFileSync(new URL(`../../../go/starter/theme/locales/${file}.json`, import.meta.url), 'utf8')).customer.subscriptions as Record<string, string>
    const strings = Object.fromEntries(Object.entries(words).map(([key, text]) => ['subscriptions.' + key, text]))
    const { text } = page({ sample_order: true }, { id: 'c1', strings, locale, title: 'X' })
    expect(text, file).toContain(words.schedule)
    expect(text, file).toContain(words.none)
    expect(text, file).not.toContain(words.next)
  }
})
