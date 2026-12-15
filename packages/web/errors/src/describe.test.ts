import { afterEach, describe, expect, it } from 'vitest'
import { createTranslator, setTranslator } from '@project-w/i18n'

import { describeError, errorText } from './describe'

afterEach(() => setTranslator(createTranslator('en', {})))

const SERVER_TEXT = ['Internal Server Error', 'validation failed', 'product not found', 'Too Many Requests', 'you do not have access to this store', 'store connection unavailable', 'Failed to fetch', 'expected length >= 1', 'merqa_bad_request']

const CASES: [string, unknown, Parameters<typeof describeError>[1]][] = [
  ['500 load', { status: 500, code: 'internal_server_error', message: 'Internal Server Error' }, { subject: 'Products', verb: 'load' }],
  ['500 save', { status: 500, code: 'internal_server_error', message: 'Internal Server Error', method: 'PATCH' }, { subject: 'Product', verb: 'save' }],
  ['422 fields', { status: 422, code: 'unprocessable_entity', message: 'validation failed', details: [{ field: 'body.name', message: 'expected length >= 1' }] }, { subject: 'Product', verb: 'save' }],
  ['404', { status: 404, code: 'product_not_found', message: 'product not found' }, { subject: 'Product', verb: 'load' }],
  ['403', { status: 403, code: 'store_forbidden', message: 'you do not have access to this store' }, {}],
  ['429', { status: 429, code: 'too_many_requests', message: 'Too Many Requests' }, {}],
  ['network', new TypeError('Failed to fetch'), { verb: 'load' }],
  ['woo', { status: 503, code: 'woo_not_connected', message: 'store connection unavailable' }, {}],
  ['bridge', { status: 422, code: 'woo_rejected', message: 'merqa_bad_request: variation_id must be set' }, { subject: 'Product', verb: 'save' }],
]

describe('describeError', () => {
  it('server text never becomes the title or body', () => {
    for (const [name, error, ctx] of CASES) {
      const d = describeError(error, ctx)
      for (const text of SERVER_TEXT) {
        expect(d.title, name).not.toContain(text)
        expect(d.body, name).not.toContain(text)
        expect(d.sentence, name).not.toContain(text)
      }
      expect(d.title, name).not.toBe('Something went wrong')
      expect(d.title, name).toBeTruthy()
    }
  })

  it('keeps the server text for support', () => {
    const d = describeError({ status: 500, code: 'internal_server_error', message: 'Internal Server Error', requestId: 'r1' })
    expect(d.details).toBe('500 internal_server_error: Internal Server Error · request r1')
  })

  it('says what a merchant can do about an official theme', () => {
    const of = (status: number, code: string) => describeError({ status, code }, { subject: 'Maison', verb: 'add', write: false })
    expect(of(503, 'theme_download_failed')).toMatchObject({ title: 'Maison not added', body: 'The theme couldn’t be downloaded. Try again.', actions: [{ kind: 'retry' }] })
    expect(of(503, 'theme_catalog_unavailable')).toMatchObject({ body: 'The official themes can’t be reached right now. Try again in a few minutes.', actions: [{ kind: 'retry' }] })
    expect(of(409, 'theme_engine_upgrade_required')).toMatchObject({ body: 'This theme needs a newer version of Merqa. Update Merqa first.', actions: [] })
    expect(of(409, 'theme_catalog_changed')).toMatchObject({ title: 'Maison not added', body: 'The official themes changed. Check the list, then try again.' })
  })

  it('titles by subject and verb, or by class', () => {
    expect(describeError({ status: 500 }, { subject: 'Product', verb: 'save' })).toMatchObject({ title: 'Product not saved', body: 'Merqa had a problem. Your changes are still here.' })
    expect(describeError({ status: 500 }, { subject: 'Products', verb: 'load' })).toMatchObject({ title: 'Products couldn’t load', body: 'Merqa had a problem. Try again in a moment.' })
    expect(describeError(new TypeError('Failed to fetch'), { subject: 'Products', verb: 'load' }).body).toBe('Check your internet connection.')
    expect(describeError({ status: 500 }).title).toBe('Merqa had a problem')
    expect(describeError(new TypeError('Load failed')).title).toBe('No connection')
    expect(describeError({ status: 403, code: 'forbidden' }).title).toBe('You don’t have access')
    expect(describeError({ status: 404, code: 'product_not_found' }, { subject: 'Product' })).toMatchObject({ title: 'This product doesn’t exist', body: 'It may have been deleted.' })
  })

  it('actions follow the class', () => {
    const kinds = (error: unknown, ctx = {}) => describeError(error, ctx).actions.map((a) => a.kind)
    expect(kinds({ status: 500, method: 'PATCH' }, { verb: 'save' })).toEqual(['retry'])
    expect(kinds({ status: 504, code: 'woo_unreachable', method: 'PATCH' })).toEqual(['check'])
    expect(kinds(new TypeError('Failed to fetch'), { verb: 'save' })).toEqual(['check'])
    expect(kinds({ status: 409, code: 'edit_conflict' })).toEqual(['getLatest'])
    expect(kinds({ status: 503, code: 'woo_not_connected' })).toEqual([])
    expect(kinds({ status: 402, code: 'feature_required' })).toEqual(['plans'])
    expect(kinds({ status: 422, code: 'unprocessable_entity', details: [{ field: 'body.name', message: 'x' }] })).toEqual([])
    expect(kinds({ status: 403, code: 'owner_required' })).toEqual([])
    for (const error of [{ status: 500 }, { status: 504, code: 'woo_unreachable' }, { status: 409, code: 'edit_conflict' }, new TypeError('Failed to fetch')]) {
      expect(describeError(error).actions.map((a) => a.label)).not.toContain('Reload')
    }
  })

  it('an unknown outcome is one Not confirmed, never Not saved', () => {
    const d = describeError({ status: 504, code: 'woo_unreachable', method: 'PUT' }, { subject: 'Product', verb: 'save' })
    expect(d).toMatchObject({ cls: 'unconfirmed', tone: 'warning', title: 'Not confirmed', body: 'Merqa didn’t answer, so this may or may not have saved.', fixedTitle: true })
  })

  it('a conflict keeps the draft in its words', () => {
    expect(describeError({ status: 409, code: 'edit_conflict' }, { subject: 'Product', verb: 'save' })).toMatchObject({ title: 'Changed elsewhere', body: 'Someone saved this product after you opened it. Get the latest version, then save your changes again.' })
  })

  it('a conflict on delete says the record was kept, not that changes need saving', () => {
    expect(describeError({ status: 409, code: 'edit_conflict' }, { subject: 'Collection', verb: 'delete' })).toMatchObject({ title: 'Changed elsewhere', body: 'Someone saved this collection after you opened it, so it was not deleted. Check the latest version, then delete it again.' })
    expect(describeError({ status: 409, code: 'edit_conflict' }, { verb: 'delete' }).body).toBe('This was changed after you opened it, so it was not deleted. Check the latest version, then delete it again.')
  })

  it('uses the numbers the server sends', () => {
    expect(describeError({ status: 409, code: 'inventory_changed', details: [{ message: 'x', details: { current_quantity: 7 } }] }).body).toBe('The stock changed to 7 after you opened it. Get the latest numbers, then try again.')
    expect(describeError({ status: 429, code: 'too_many_requests', details: [{ message: 'x', details: { retry_after: 30 } }] }).body).toBe('Wait 30 seconds, then try again.')
    expect(describeError({ status: 422, code: 'sku_taken', details: [{ field: 'body.sku', message: 'Invalid or duplicated SKU.' }] }, { known: ['sku'] }).fieldErrors).toEqual({ sku: 'This SKU is already used by another product.' })
    expect(describeError({ status: 422, code: 'slug_taken', details: [{ field: 'body.slug', message: 'x' }] }, { known: ['slug'] }).fieldErrors).toEqual({ slug: 'This handle is already used.' })
  })

  it('words a shipping provider’s answers as the provider’s, never as a change made elsewhere', () => {
    const rates = { subject: 'Rates', verb: 'load' as const }
    const label = { subject: 'Shipping label', verb: 'save' as const }
    expect(describeError({ status: 502, code: 'carrier_unavailable', message: 'Shippo could not calculate rates right now. Try again.' }, rates)).toMatchObject({ cls: 'failed', title: 'Rates couldn’t load', body: 'The shipping provider didn’t answer. Try again in a moment.', actions: [{ kind: 'retry' }] })
    expect(describeError({ status: 502, code: 'invalid_provider_response' }, rates)).toMatchObject({ cls: 'failed', body: 'The shipping provider didn’t answer. Try again in a moment.' })
    expect(describeError({ status: 409, code: 'credential_rejected', method: 'POST' }, label)).toMatchObject({ cls: 'blocked', body: 'The shipping provider no longer accepts the saved key. Connect it again in Settings › Shipping and delivery.' })
    expect(describeError({ status: 422, code: 'no_rates' }, rates)).toMatchObject({ cls: 'refused', body: 'No rates for this parcel. Check its size and weight.' })
    expect(describeError({ status: 422, code: 'shipment_rejected' }, rates).body).toBe('The shipping provider didn’t accept this shipment. Check the addresses and the parcel.')
    for (const code of ['rate_expired', 'rate_mismatch', 'label_conflict']) {
      expect(describeError({ status: 409, code, method: 'POST' }, label)).toMatchObject({ cls: 'refused', fixedTitle: false, body: 'The rates changed. Get rates again, then choose one.' })
    }
  })

  it('words each hosted sign-up security check failure, and the wait a header-only 429 asks for', () => {
    const create = { subject: 'Account', verb: 'create' as const }
    expect(describeError({ status: 403, code: 'signup_proof_required', method: 'POST' }, create)).toMatchObject({ cls: 'refused', title: 'Account not created', body: 'This page is out of date. Reload it, then sign up again.', actions: [] })
    expect(describeError({ status: 403, code: 'signup_proof_invalid', method: 'POST' }, create)).toMatchObject({ cls: 'failed', body: 'The security check didn’t go through. Try again.', actions: [{ kind: 'retry' }] })
    expect(describeError({ status: 503, code: 'signup_proof_unavailable', method: 'POST' }, create)).toMatchObject({ cls: 'failed', body: 'Security checks are unavailable right now. Try again in a few minutes.' })
    expect(describeError({ status: 0, code: 'signup_proof_offline', method: 'POST' }, create)).toMatchObject({ cls: 'failed', body: 'Couldn’t reach Merqa. Check your internet connection, then try again.' })
    expect(errorText({ status: 0, code: 'signup_proof_incomplete' })).toBe('The security check couldn’t finish in this browser. Reload the page, then try again.')
    expect(describeError({ status: 429, code: 'signup_challenge_throttled', retryAfter: 600 }, create)).toMatchObject({ cls: 'rate_limited', body: 'Wait 10 minutes, then try again.' })
    expect(describeError({ status: 429, code: 'signup_challenge_throttled', retryAfter: 1 }, create).body).toBe('Wait 1 second, then try again.')
    expect(describeError({ status: 429, code: 'too_many_requests', retryAfter: 120 }).body).toBe('Wait 2 minutes, then try again.')
    // An outage without its own words keeps the generic sentence.
    expect(describeError({ status: 503, code: 'account_email_unavailable', method: 'POST' }, create).body).toBe('Merqa had a problem. Your changes are still here.')
  })

  it('quotes Woo’s refusal under our own words', () => {
    const d = describeError({ status: 422, code: 'woo_rejected', message: 'Invalid or duplicated SKU.' }, { subject: 'Product', verb: 'save' })
    expect(d).toMatchObject({ title: 'Product not saved', body: 'Merqa refused the change.', quote: 'Invalid or duplicated SKU.' })
  })

  it('quotes Woo’s own refusal from a wrapped answer, never the API’s wrapper', () => {
    const wrapped = { status: 422, code: 'woo_rejected', message: 'WooCommerce refused the request.', details: [{ message: 'Media storage is unavailable.', details: { woo_code: 'merqa_media_storage_unavailable' } }] }
    const d = describeError(wrapped, { subject: 'Media settings', verb: 'save' })
    expect(d).toMatchObject({ cls: 'refused', body: 'Merqa refused the change.', quote: 'Media storage is unavailable.' })
    expect(d.details).toBe('422 woo_rejected (merqa_media_storage_unavailable): Media storage is unavailable.')
    // Only the wrapper: no quote that repeats the body.
    const bare = describeError({ status: 422, code: 'woo_rejected', message: 'WooCommerce refused the request.' }, { subject: 'Media settings', verb: 'save' })
    expect(bare.quote).toBeUndefined()
    expect(bare.body).toBe('This change was refused, so nothing was changed.')
  })

  it('maps 422 details to fields', () => {
    const d = describeError({ status: 422, code: 'unprocessable_entity', details: [{ field: 'body.amount', message: 'expected number >= 0' }, { field: 'body.other', message: 'expected length >= 1' }] }, { verb: 'save', subject: 'Discount', known: ['amount'], labels: { amount: 'Amount' } })
    expect(d.fieldErrors).toEqual({ amount: 'Enter 0 or more.' })
    expect(d.unmatched).toEqual(['Other: Fill in this field.'])
  })

  it('uses the surface’s own words for a code it knows', () => {
    expect(errorText({ status: 409, code: 'disconnect_first', localized: 'Disconnect your current account first.' })).toBe('Disconnect your current account first.')
  })

  it('translates', () => {
    setTranslator(createTranslator('zh-CN', { '{subject} not saved': '{subject}未保存', Product: '商品', 'Merqa had a problem. Your changes are still here.': 'Merqa 出现问题，你的修改仍保留在页面上。' }))
    expect(describeError({ status: 500 }, { subject: '商品', verb: 'save' })).toMatchObject({ title: '商品未保存', body: 'Merqa 出现问题，你的修改仍保留在页面上。' })
  })
})
