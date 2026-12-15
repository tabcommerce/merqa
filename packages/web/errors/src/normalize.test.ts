import { describe, expect, it } from 'vitest'

import { isNetworkError, normalizeBody, normalizeError, stripCode, supportDetails } from './normalize'

class AdminApiError extends Error {
  status = 422
  code = 'unprocessable_entity'
  method = 'PATCH'
  requestId = 'req-1'
  details = [{ field: 'body.title', message: 'expected length >= 1' }, { message: 'x', details: { retry_after: 12 } }]
}

describe('normalizeError', () => {
  it('reads an Admin ApiError by its fields', () => {
    const n = normalizeError(new AdminApiError('validation failed'))
    expect(n).toMatchObject({ status: 422, code: 'unprocessable_entity', method: 'PATCH', requestId: 'req-1', serverMessage: 'validation failed', retryAfter: 12 })
    expect(n.fields).toEqual([{ path: 'body.title', message: 'expected length >= 1' }, { path: '', message: 'x' }])
  })

  it('treats every browser wording of a dropped connection as network', () => {
    for (const text of ['Failed to fetch', 'Load failed', 'NetworkError when attempting to fetch resource.', 'network error']) {
      expect(normalizeError(new TypeError(text)).network).toBe(true)
      expect(isNetworkError(new TypeError(text))).toBe(true)
    }
    expect(normalizeError(new TypeError('x is undefined')).network).toBe(false)
  })

  it('reads app fields and plan names', () => {
    const problem = Object.assign(new Error('Available on the Grow plan'), { status: 402, code: 'plan_required', planName: 'Grow', fields: [{ field: 'name', message: 'Enter a name.' }] })
    const n = normalizeError(problem)
    expect(n.planName).toBe('Grow')
    expect(n.fields).toEqual([{ path: 'name', message: 'Enter a name.' }])
  })

  it('marks cancelled requests as aborted', () => {
    expect(normalizeError(Object.assign(new Error('aborted'), { name: 'AbortError' }))).toMatchObject({ aborted: true, code: 'aborted' })
  })

  it('quotes a Woo refusal without its code prefix', () => {
    expect(normalizeError({ status: 422, code: 'woo_rejected', message: 'merqa_bad_request: variation_id must be set' }).wooMessage).toBe('variation_id must be set')
    expect(stripCode('Invalid or duplicated SKU.')).toBe('Invalid or duplicated SKU.')
  })

  it('reads Woo’s refusal from a wrapped answer, never the API’s wrapper', () => {
    // services/api/internal/http/wooerr: the API's own sentence, Woo's words in a detail without a field.
    const wrapped = { status: 422, code: 'woo_rejected', message: 'WooCommerce refused the request.', details: [{ message: 'Media storage is unavailable.', details: { woo_code: 'merqa_media_storage_unavailable' } }] }
    expect(normalizeError(wrapped).wooMessage).toBe('Media storage is unavailable.')
    expect(normalizeBody(422, { error: wrapped }).wooMessage).toBe('Media storage is unavailable.')
    // A detail naming a field is the field's problem, not the refusal.
    expect(normalizeError({ ...wrapped, details: [{ field: 'body.sku', message: 'Taken.' }] }).wooMessage).toBeUndefined()
    expect(normalizeError({ status: 422, code: 'woo_rejected', message: 'WooCommerce refused the request.' }).wooMessage).toBeUndefined()
    expect(normalizeError({ status: 502, code: 'woo_rejected', message: 'WooCommerce could not complete the request.' }).wooMessage).toBeUndefined()
    expect(normalizeError({ status: 422, code: 'merqa_x', wooMessage: 'WooCommerce refused the request.', message: 'merqa_x: Stock is locked.' }).wooMessage).toBe('Stock is locked.')
    // The surface's own wooMessage wins over the detail.
    expect(normalizeError({ ...wrapped, wooMessage: 'merqa_media_storage_unavailable: Storage is off.' }).wooMessage).toBe('Storage is off.')
  })

  it('reads a raw body', () => {
    const n = normalizeBody(422, { error: { code: 'invalid_fields', message: 'bad', details: [{ field: 'shipping_address.postcode', message: 'Enter a valid ZIP.' }], request_id: 'r' } }, 'post')
    expect(n).toMatchObject({ status: 422, code: 'invalid_fields', method: 'POST', requestId: 'r' })
    expect(n.fields[0]).toEqual({ path: 'shipping_address.postcode', message: 'Enter a valid ZIP.' })
  })
})

describe('supportDetails', () => {
  it('carries status, code, the server message and the request id', () => {
    expect(supportDetails(normalizeError({ status: 500, code: 'internal_server_error', message: 'Internal Server Error', requestId: 'abc' }))).toBe('500 internal_server_error: Internal Server Error · request abc')
    expect(supportDetails(normalizeError(new TypeError('Failed to fetch')))).toBe('network: Failed to fetch')
  })

  it('carries Woo’s code and words for a wrapped refusal instead of the wrapper', () => {
    const wrapped = { status: 422, code: 'woo_rejected', message: 'WooCommerce refused the request.', requestId: 'r1', details: [{ message: 'Media storage is unavailable.', details: { woo_code: 'merqa_media_storage_unavailable' } }] }
    expect(supportDetails(normalizeError(wrapped))).toBe('422 woo_rejected (merqa_media_storage_unavailable): Media storage is unavailable. · request r1')
    // A direct message keeps its words; a detail that says the same adds nothing.
    expect(supportDetails(normalizeError({ status: 422, code: 'woo_rejected', message: 'Invalid or duplicated SKU.', details: [{ message: 'Invalid or duplicated SKU.', details: { woo_code: 'woocommerce_rest_product_invalid_sku' } }] })))
      .toBe('422 woo_rejected (woocommerce_rest_product_invalid_sku): Invalid or duplicated SKU.')
    expect(supportDetails(normalizeError({ status: 422, code: 'woo_rejected', message: 'Invalid or duplicated SKU.' }))).toBe('422 woo_rejected: Invalid or duplicated SKU.')
  })
})
