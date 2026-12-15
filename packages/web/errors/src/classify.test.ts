import { describe, expect, it } from 'vitest'

import { classify } from './classify'
import { normalizeError } from './normalize'

const of = (error: unknown, ctx = {}) => classify(normalizeError(error), ctx)

describe('classify', () => {
  it('exact code, then family, then status', () => {
    expect(of({ status: 409, code: 'edit_conflict' })).toEqual({ cls: 'conflict', source: 'code' })
    expect(of({ status: 404, code: 'widget_not_found' })).toEqual({ cls: 'missing', source: 'family' })
    expect(of({ status: 409, code: 'brand_new_code' })).toEqual({ cls: 'conflict', source: 'status' })
    expect(of(new Error('boom'))).toEqual({ cls: 'failed', source: 'default' })
  })

  it('families follow the status where a suffix means different things', () => {
    expect(of({ status: 429, code: 'invitation_limit' }).cls).toBe('rate_limited')
    expect(of({ status: 402, code: 'seat_limit' }).cls).toBe('plan')
    expect(of({ status: 503, code: 'orders_unavailable' }).cls).toBe('failed')
    expect(of({ status: 422, code: 'pickup_unavailable' }).cls).toBe('refused')
    expect(of({ status: 409, code: 'discount_in_use' }).cls).toBe('refused')
    expect(of({ status: 409, code: 'handle_taken' }).cls).toBe('field')
  })

  it('a lost answer is unconfirmed only for writes', () => {
    expect(of({ status: 504, code: 'woo_unreachable', method: 'PATCH' }).cls).toBe('unconfirmed')
    expect(of({ status: 504, code: 'woo_unreachable', method: 'GET' }).cls).toBe('failed')
    expect(of(new TypeError('Failed to fetch'), { write: true }).cls).toBe('unconfirmed')
    expect(of(new TypeError('Failed to fetch'), { write: true, idempotent: true }).cls).toBe('failed')
    expect(of(new TypeError('Failed to fetch')).cls).toBe('failed')
    expect(of({ status: 500, code: 'internal_server_error', method: 'POST' }).cls).toBe('failed')
  })

  it('422 is a field error only when it names a field', () => {
    expect(of({ status: 422, code: 'unprocessable_entity', details: [{ field: 'body.name', message: 'expected length >= 1' }] }).cls).toBe('field')
    expect(of({ status: 422, code: 'unprocessable_entity', details: [] }).cls).toBe('refused')
    expect(of({ status: 422, code: 'woo_rejected', message: 'Invalid or duplicated SKU.' }).cls).toBe('refused')
  })

  it('external apps: a refusal is never worded as a conflict with someone else’s edit', () => {
    for (const code of ['redirect_uri_not_registered', 'namespace_taken', 'app_handle_changed', 'app_data_purging', 'external_app_uninstalled', 'external_app_scopes']) expect(of({ status: 409, code }).cls).toBe('refused')
    expect(of({ status: 422, code: 'app_metadata_unreachable' }).cls).toBe('failed')
    expect(of({ status: 409, code: 'external_app_conflict' }).cls).toBe('conflict')
  })

  it('setup, plan, permission and session', () => {
    expect(of({ status: 503, code: 'woo_not_connected' }).cls).toBe('blocked')
    expect(of({ status: 402, code: 'feature_required' }).cls).toBe('plan')
    expect(of({ status: 403, code: 'owner_required' }).cls).toBe('permission')
    expect(of({ status: 401, code: 'unauthenticated' }).cls).toBe('session')
    expect(of(Object.assign(new Error(''), { name: 'AbortError' })).cls).toBe('aborted')
  })
})
