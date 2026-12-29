import { describe, expect, it, vi } from 'vitest'

import { ApiError, createApi, errorKey, errorText, formErrors, performSignOut } from './api'
import { defaults, translator } from './strings'

const en = translator({})

const config = { prefix: '/eu', market: 'eu', locale_code: 'fr_FR' }

function respond(status: number, body: unknown) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }))
}

describe('api', () => {
  it('turns API answers into form state', async () => {
    const calls: { url: string; init: RequestInit }[] = []
    let next: () => Promise<Response> = () => respond(200, { data: { signed_in: false, customer: null } })
    const fetcher = vi.fn((url: string, init: RequestInit) => {
      calls.push({ url, init })
      return next()
    })
    const signedOut = vi.fn()
    const challenge = vi.fn(async () => 'turnstile-token')
    const api = createApi(config, { fetch: fetcher as unknown as typeof fetch, challenge, onSignedOut: signedOut })

    const state = await api.state()
    expect(state.signed_in).toBe(false)
    expect(calls[0]!.url).toBe('/api/storefront/v1/account?market=eu&locale=fr_FR')
    expect(calls[0]!.init.credentials).toBe('same-origin')

    // Code calls carry a fresh challenge token; others do not.
    next = () => respond(200, { data: { resend_after: 60 } })
    expect(await api.sendCode('a@x.test')).toEqual({ resend_after: 60 })
    expect(calls.at(-1)!.url).toBe('/api/storefront/v1/account/code?market=eu&locale=fr_FR')
    expect(JSON.parse(calls.at(-1)!.init.body as string)).toEqual({ email: 'a@x.test' })
    next = () => respond(200, { data: { signed_in: true, customer: { id: 1, email: 'a@x.test', first_name: '', last_name: '', display_name: 'a' } } })
    await api.signIn('a@x.test', '123456')
    const signIn = calls.at(-1)!
    expect(signIn.url).toBe('/api/storefront/v1/account/sign-in?market=eu&locale=fr_FR')
    expect((signIn.init.headers as Record<string, string>)['X-Merqa-Turnstile-Token']).toBe('turnstile-token')
    expect((signIn.init.headers as Record<string, string>)['Content-Type']).toBe('application/json')
    expect(JSON.parse(signIn.init.body as string)).toEqual({ email: 'a@x.test', code: '123456' })
    next = () => respond(200, { data: { billing: {}, shipping: {}, countries: { billing: [], shipping: [] } } })
    await api.saveAddress('billing', { country: 'US' })
    expect((calls.at(-1)!.init.headers as Record<string, string>)['X-Merqa-Turnstile-Token']).toBeUndefined()
    expect(calls.at(-1)!.init.method).toBe('PUT')
    expect(challenge).toHaveBeenCalledTimes(2)

    // Field errors by field, in the form's names.
    next = () => respond(400, { error: { code: 'invalid_address', message: 'Check the address.', details: [{ field: 'billing_postcode', message: 'ZIP is required.' }, { field: 'billing_state', message: 'State is required.' }] } })
    const refused = await api.saveAddress('billing', {}).catch((e) => e)
    expect(refused).toBeInstanceOf(ApiError)
    expect(formErrors(refused, en)).toEqual({ text: defaults['errors.fields'], fields: { postcode: 'ZIP is required.', state: 'State is required.' }, banner: null })
    next = () => respond(400, { error: { code: 'invalid_profile', message: 'Check.', details: [{ field: 'account_display_name', message: 'Required.' }] } })
    expect(formErrors(await api.saveProfile({ first_name: '', last_name: '', display_name: '' }).catch((e) => e), en).fields).toEqual({ display_name: 'Required.' })
    next = () => respond(422, { error: { code: 'unprocessable_entity', message: 'validation failed', details: [{ field: 'body.email', message: 'expected length >= 3' }] } })
    expect(formErrors(await api.sendCode('').catch((e: unknown) => e), en).fields).toEqual({ email: defaults['errors.field'] })

    // 401 sends the shopper back to sign in, once per answer.
    next = () => respond(401, { error: { code: 'sign_in_required', message: 'Sign in to continue.' } })
    const ended = await api.orders(1).catch((e) => e)
    expect(ended.code).toBe('sign_in_required')
    expect(signedOut).toHaveBeenCalledTimes(1)
    // A refused code is not a lost session.
    next = () => respond(400, { error: { code: 'invalid_code', message: 'That code is incorrect or has expired.' } })
    expect(formErrors(await api.signIn('a@x.test', '000000').catch((e: unknown) => e), en)).toEqual({ text: defaults['errors.invalid_code'], fields: {}, banner: defaults['errors.invalid_code'] })
    expect(signedOut).toHaveBeenCalledTimes(1)
    // Email change: the code goes to the new address, then the change carries it.
    next = () => respond(200, { data: { resend_after: 60 } })
    await api.sendEmailCode('new@x.test')
    expect(calls.at(-1)!.url).toBe('/api/storefront/v1/account/email/code?market=eu&locale=fr_FR')
    next = () => respond(200, { data: { signed_in: true, customer: { id: 1, email: 'new@x.test', first_name: '', last_name: '', display_name: 'a' } } })
    expect((await api.changeEmail('new@x.test', '654321')).customer?.email).toBe('new@x.test')
    expect(JSON.parse(calls.at(-1)!.init.body as string)).toEqual({ email: 'new@x.test', code: '654321' })

    // Challenge, rate limit and network failures are retryable.
    next = () => respond(403, { error: { code: 'challenge_required', message: 'Security verification could not complete.' } })
    expect((await api.signIn('a@x.test', '123456').catch((e: unknown) => e) as ApiError).retryable).toBe(true)
    next = () => Promise.reject(new TypeError('Failed to fetch'))
    const offline = await api.orders(2).catch((e) => e)
    expect(offline.retryable).toBe(true)
    expect(offline.code).toBe('network')
    next = () => respond(503, { error: { code: 'account_unavailable', message: 'Your account is temporarily unavailable.' } })
    expect((await api.addresses().catch((e) => e)).retryable).toBe(true)
    next = () => respond(400, { error: { code: 'invalid_request', message: 'No.' } })
    expect((await api.requestService('41', { kind: 'return', reason: '', idempotency_key: 'k' }).catch((e) => e)).retryable).toBe(false)
    expect(calls.at(-1)!.url).toBe('/api/storefront/v1/account/orders/41/requests?market=eu&locale=fr_FR')
  })

  it('buys again through the cart API and counts what went in', async () => {
    const urls: string[] = []
    const fetcher = vi.fn((url: string, init: RequestInit) => {
      urls.push(url)
      const body = JSON.parse(init.body as string)
      return body.id === 99 ? respond(400, { error: { code: 'bad_request', message: 'Gone' } }) : respond(200, { data: {} })
    })
    const api = createApi(config, { fetch: fetcher as unknown as typeof fetch, onSignedOut: () => {} })
    const { added } = await api.addToCart([{ product_id: 5, variation_id: 12, quantity: 2 }, { product_id: 99, variation_id: 0, quantity: 1 }])
    expect(added).toHaveLength(1)
    expect(urls[0]).toBe('/api/storefront/v1/cart/items?market=eu&locale=fr_FR')
    expect(JSON.parse(fetcher.mock.calls[0]![1].body as string)).toEqual({ id: 12, quantity: 2 })
  })

  it('hides attachments the customer has no access to, and reports a real failure', async () => {
    let answer = () => respond(200, { data: [{ id: 'f' }] })
    const fetcher = vi.fn((_url: string, _init: RequestInit) => answer())
    const api = createApi(config, { fetch: fetcher as unknown as typeof fetch, onSignedOut: () => {} })
    expect(await api.attachments('41')).toEqual([{ id: 'f' }])
    expect(fetcher.mock.calls[0]![0]).toBe('/api/storefront/v1/account/attachments?market=eu&locale=fr_FR')
    expect(JSON.parse(fetcher.mock.calls[0]![1].body as string)).toEqual({ order: '41' })
    answer = () => respond(200, { data: null })
    expect(await api.attachments('41')).toEqual([])
    answer = () => respond(404, { error: { code: 'no_order' } })
    expect(await api.attachments('41')).toEqual([])
    answer = () => respond(503, { error: { code: 'account_unavailable' } })
    await expect(api.attachments('41')).rejects.toMatchObject({ status: 503 })
  })

  it('sends no challenge header when the page has no challenge client', async () => {
    const fetcher = vi.fn((_url: string, _init: RequestInit) => respond(200, { data: {} }))
    const api = createApi(config, { fetch: fetcher as unknown as typeof fetch, challenge: async () => null, onSignedOut: () => {} })
    await api.sendCode('a@x.test')
    expect((fetcher.mock.calls[0]![1].headers as Record<string, string>)['X-Merqa-Turnstile-Token']).toBeUndefined()
  })

  it('localizes known API error codes when a translator is supplied', () => {
    const t = (key: string) => ({
      'errors.invalid_code': 'Code invalide ou expiré.',
      'errors.network': 'Connexion impossible.',
    }[key] ?? key)
    expect(formErrors(new ApiError(400, 'invalid_code', 'That code is incorrect.'), t).text).toBe('Code invalide ou expiré.')
    expect(formErrors(new ApiError(0, 'network', 'Failed to fetch'), t).text).toBe('Connexion impossible.')
    // Unknown codes get their class's sentence, never the server's message.
    expect(formErrors(new ApiError(400, 'custom_woo_error', 'Store specific error.'), t).text).toBe('errors.refused')
  })

  it('words every failure by its class and never shows the server text', () => {
    expect(errorKey(new ApiError(500, 'internal_server_error', 'Internal Server Error'))).toBe('account.error')
    expect(errorKey(new ApiError(502, 'error', 'Bad Gateway'))).toBe('account.error')
    expect(errorKey(new TypeError('Failed to fetch'))).toBe('errors.network')
    expect(errorKey(new ApiError(0, 'network', 'network error'))).toBe('errors.network')
    expect(errorKey(new ApiError(429, 'too_many_requests', 'Too Many Requests'))).toBe('errors.rate_limited')
    expect(errorKey(new ApiError(401, 'sign_in_required', 'Sign in to continue.'))).toBe('account.signed_out')
    expect(errorKey(new ApiError(404, 'order_not_found', 'order not found'))).toBe('account.not_found')
    expect(errorKey(new ApiError(400, 'bad_request', 'Enter a reason and a valid request identity.'))).toBe('errors.refused')
    expect(errorKey(new ApiError(422, 'unprocessable_entity', 'validation failed', [{ field: 'body.email', message: 'expected length >= 3' }]))).toBe('errors.fields')
    expect(errorKey(new Error('boom'))).toBe('account.error')
    for (const error of [new ApiError(500, 'internal_server_error', 'Internal Server Error'), new TypeError('Failed to fetch')]) {
      expect(errorText(error, en)).not.toMatch(/Internal Server Error|Failed to fetch/)
    }
  })

  it('ships every class sentence in each theme language', async () => {
    const { readFileSync } = await import('node:fs')
    const dir = new URL('../../../go/starter/theme/locales/', import.meta.url)
    for (const key of ['errors.refused', 'errors.fields', 'errors.field', 'errors.network', 'errors.rate_limited', 'errors.account_unavailable', 'account.error', 'account.not_found', 'account.signed_out']) {
      const [group, name] = key.split('.')
      for (const locale of ['en.default', 'de', 'es', 'fr', 'ja', 'ar', 'nl', 'pl', 'it', 'pt', 'sv', 'da', 'nb', 'fi', 'cs']) {
        const tree = JSON.parse(readFileSync(new URL(locale + '.json', dir), 'utf8'))
        expect(tree.customer?.[group!]?.[name!], `${locale} customer.${key}`).toBeTruthy()
      }
    }
  })

  it('a failed sign-out keeps the session', async () => {
    const setAccount = vi.fn()
    const navigate = vi.fn()
    const onError = vi.fn()
    await performSignOut(
      { logout: async () => { throw new ApiError(500, 'internal_server_error', 'Server failure') } },
      setAccount,
      navigate,
      onError,
      en,
      '/eu/',
    )
    expect(setAccount).not.toHaveBeenCalled()
    expect(navigate).not.toHaveBeenCalled()
    expect(onError).toHaveBeenCalledWith(defaults['account.error'])

    setAccount.mockClear()
    navigate.mockClear()
    onError.mockClear()
    const signedOut = { signed_in: false, customer: null }
    await performSignOut({ logout: async () => signedOut }, setAccount, navigate, onError, en, '/eu/')
    expect(setAccount).toHaveBeenCalledWith(signedOut)
    expect(navigate).toHaveBeenCalledWith('/eu/', { replace: true })
    expect(onError).not.toHaveBeenCalled()
  })

  it("server failures use the account's own words", () => {
    const known = new Set(['postcode', 'state'])
    const unknownFieldErr = new ApiError(400, 'invalid_address', 'Check.', [
      { field: 'billing_tax_id', message: 'Internal VAT failure.' },
    ])
    const withUnknown = formErrors(unknownFieldErr, en, known)
    expect(withUnknown.banner).toBe(defaults['errors.fields'])

    const shippingEmailErr = new ApiError(400, 'invalid_address', 'Check.', [
      { field: 'shipping_email', message: 'Bad email' },
    ])
    expect(formErrors(shippingEmailErr, en, known).banner).toBe(defaults['errors.fields'])

    const onlyKnown = formErrors(
      new ApiError(400, 'invalid_address', 'Check.', [{ field: 'billing_postcode', message: 'ZIP is required.' }]),
      en,
      known,
    )
    expect(onlyKnown.banner).toBeNull()

    const raw500 = formErrors(new ApiError(500, 'internal_server_error', 'SQLSTATE 42000 raw trace'), en, known)
    expect(raw500.banner).toBe(defaults['account.error'])
    expect(raw500.text).not.toContain('SQLSTATE')
  })
})

describe('purchase contracts', () => {
  it('never repeats a payment challenge without a proof', async () => {
    const send = vi.fn(async () => respond(403, { error: { code: 'payment_challenge_required' } }))
    const api = createApi(config, { fetch: send, challenge: async () => null, onSignedOut: vi.fn() })
    await expect(api.purchasePayment('abc', { order_number: '42' })).rejects.toMatchObject({ code: 'payment_challenge_required' })
    expect(send).toHaveBeenCalledTimes(1)
  })

  it('continues the original order with a requested payment proof, never replays an uncertain submission', async () => {
    const send = vi.fn<typeof fetch>()
      .mockImplementationOnce(() => respond(403, { error: { code: 'payment_challenge_required' } }))
      .mockImplementationOnce(() => respond(200, { data: { order: { number: 'MQ-42' } } }))
      .mockRejectedValueOnce(new TypeError())
    const api = createApi(config, { fetch: send, challenge: async () => 'proof', onSignedOut: vi.fn() })
    const order = { order_number: 'MQ-42' }
    await api.purchasePayment('abc', order)
    expect(send.mock.calls[1]?.[0]).toBe('/api/storefront/v1/account/purchase-contracts/abc/payment?market=eu&locale=fr_FR')
    expect(send.mock.calls[1]?.[1]).toMatchObject({
      method: 'POST', credentials: 'same-origin', body: JSON.stringify(order), headers: { 'X-Merqa-Turnstile-Token': 'proof' },
    })
    const retry = { ...order, version: 2, payment_method: 'pm_new', expected_total: 2300, currency: 'USD', confirm_payment: true, accept_recurring: true }
    await expect(api.purchasePayment('abc', retry)).rejects.toMatchObject({ code: 'network' })
    expect(send.mock.calls[2]?.[0]).toContain('/purchase-contracts/abc/retry?')
    expect(send.mock.calls[2]?.[1]?.body).toBe(JSON.stringify(retry))
    expect(send).toHaveBeenCalledTimes(3)
  })
})
