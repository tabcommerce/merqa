// @ts-nocheck — fixtures are partial API shapes, as the API's own answers are.
import assert from 'node:assert/strict'
import { test } from 'vitest'

import { makeApi, pageApi } from './api'
import * as P from './pickup'
import { pickupDefaults, pickupGerman, translator } from './strings'

const t = translator(undefined, 'en', { en: pickupDefaults, de: pickupGerman })
const point = (extra = {}) => ({
  id: '1000001', carrier: 'dhl', carrier_name: 'DHL', name: 'Packstation 105', type: 'locker', street: 'Invalidenstraße', house_number: '1',
  postcode: '10115', city: 'Berlin', country: 'DE', latitude: 52.5, longitude: 13.4, distance_m: 420, post_number: 'none',
  opening_hours: [{ day: 1, open: '00:00', close: '24:00' }], ...extra,
})
const pickupRate = (extra = {}) => ({ rate_id: 'merqa_shipping:42', name: 'Pickup point', price: 390, selected: true, pickup: { carriers: [{ code: 'dhl', name: 'DHL' }, { code: 'dpd', name: 'DPD' }], point: null }, ...extra })
const homeRate = (extra = {}) => ({ rate_id: 'merqa_shipping:7', name: 'Standard', price: 490, selected: false, ...extra })

test('every checkout page call carries the pickup capability', async () => {
  const sent = []
  const answers = []
  globalThis.fetch = async (url, init) => {
    sent.push({ url, method: init.method, headers: { ...init.headers } })
    const next = answers.shift() || { status: 200, body: { data: {} } }
    return { status: next.status, json: async () => next.body }
  }
  globalThis.window = { MerqaChallenge: { take: async () => 'proof' } }
  try {
    const api = pageApi({ market: 'de', locale_code: 'de' })
    const calls = [
      ['GET', 'checkout'], ['PUT', 'checkout/customer', {}], ['PUT', 'checkout/shipping', {}],
      ['GET', 'checkout/pickup-points?rate_id=merqa_shipping%3A42'], ['PUT', 'checkout/pickup-point', {}],
      ['POST', 'cart/coupons', { code: 'x' }], ['DELETE', 'cart/coupons/x'], ['GET', 'cart'],
      ['POST', 'checkout/payment', {}], ['GET', 'checkout/status'], ['POST', 'orders/pay', {}],
    ]
    for (const [method, path, body] of calls) await api(method, path, body)
    // A submit the store answers with a challenge is sent again with the proof, and the capability.
    answers.push({ status: 403, body: { error: { code: 'payment_challenge_required' } } })
    await api('POST', 'checkout', {})
    assert.equal(sent.length, calls.length + 2)
    for (const s of sent) assert.equal(s.headers['X-Merqa-Checkout-Capabilities'], 'pickup_points', s.method + ' ' + s.url)
    assert.equal(sent.at(-1).headers['X-Merqa-PoW-Proof'], 'proof')
    assert.ok(sent[3].url.startsWith('/api/storefront/v1/checkout/pickup-points?rate_id=merqa_shipping%3A42&market=de&locale=de'), sent[3].url)

    // The theme's payment element and the receipt draw no picker: they never ask for pickup rates.
    sent.length = 0
    const plain = makeApi({ market: 'de' })
    await plain('GET', 'checkout')
    await plain('POST', 'checkout', {})
    for (const s of sent) assert.equal(s.headers['X-Merqa-Checkout-Capabilities'], undefined)
  } finally {
    delete globalThis.window
    delete globalThis.fetch
  }
})

test('a selected pickup rate without a point blocks the order', () => {
  const c = (packages, needs = true) => ({ needs_shipping: needs, shipping_packages: packages })
  assert.deepEqual(P.missingPoints(c([{ package_id: 0, name: '', rates: [pickupRate(), homeRate()] }])).map((m) => [m.packageId, m.rate.rate_id]), [['0', 'merqa_shipping:42']])
  // A point chosen, another rate selected, or nothing to ship: nothing is missing.
  assert.deepEqual(P.missingPoints(c([{ package_id: 0, name: '', rates: [pickupRate({ pickup: { carriers: [], point: point() } })] }])), [])
  assert.deepEqual(P.missingPoints(c([{ package_id: 0, name: '', rates: [pickupRate({ selected: false }), homeRate({ selected: true })] }])), [])
  assert.deepEqual(P.missingPoints(c([{ package_id: 0, name: '', rates: [pickupRate()] }], false)), [])
  // Each package on its own: the second still needs its point.
  const two = c([{ package_id: 0, name: 'A', rates: [pickupRate({ pickup: { carriers: [], point: point() } })] }, { package_id: 1, name: 'B', rates: [pickupRate()] }])
  assert.deepEqual(P.missingPoints(two).map((m) => m.packageId), ['1'])
  assert.deepEqual(P.selectedPickups(two).map((m) => m.packageId), ['0', '1'])
  assert.equal(P.isPickup(homeRate()), false)
  assert.equal(P.isPickup(pickupRate()), true)
})

test('the search sends only the rate, postcode and city', () => {
  assert.equal(P.searchPath('merqa_shipping:42'), 'checkout/pickup-points?rate_id=merqa_shipping%3A42')
  assert.equal(P.searchPath('merqa_shipping:42', ' 80331 ', ' München '), 'checkout/pickup-points?rate_id=merqa_shipping%3A42&postcode=80331&city=M%C3%BCnchen')
  assert.equal(P.searchPath('merqa_shipping:42', '', 'Köln'), 'checkout/pickup-points?rate_id=merqa_shipping%3A42&city=K%C3%B6ln')
  // Lengths the API accepts, never more.
  assert.equal(new URLSearchParams(P.searchPath('r', '1'.repeat(20), 'x'.repeat(100)).split('?')[1]).get('postcode').length, 12)
  assert.equal(new URLSearchParams(P.searchPath('r', '1', 'x'.repeat(100)).split('?')[1]).get('city').length, 80)
})

test('search and selection answers map to picker states', () => {
  const ok = P.answer({ status: 200, body: { data: { rate_id: 'r', country: 'DE', postcode: '10115', city: 'Berlin', points: [point()] } } })
  assert.equal(ok.kind, 'ok')
  assert.equal(ok.data.points.length, 1)
  const err = (status, code, details) => P.answer({ status, body: { error: { code, message: 'server words', details } } }).kind
  assert.equal(err(422, 'pickup_location_not_found', [{ field: 'postcode', message: 'x' }]), 'not_found')
  assert.equal(err(429, 'pickup_search_limited'), 'limited')
  assert.equal(err(503, 'pickup_unavailable'), 'unavailable')
  assert.equal(err(503, 'pickup_central_only'), 'unavailable')
  assert.equal(P.answer({ status: 0, body: null }).kind, 'unavailable')
  assert.equal(err(500, 'internal'), 'unavailable')
  assert.equal(err(404, 'pickup_rate_unavailable'), 'gone')
  assert.equal(err(409, 'pickup_point_unavailable'), 'closed')
  assert.equal(err(409, 'pickup_point_required'), 'again')
  // A point in another tax area than the typed address (pickup-points.md "Tax"): its own words.
  assert.equal(err(409, 'pickup_point_tax_area'), 'tax_area')
  assert.equal(err(422, 'invalid_post_number', [{ field: 'post_number', message: 'x' }]), 'post_number')
  // The API's own schema check on the post number field is the same mistake for the shopper.
  assert.equal(err(422, 'unprocessable_entity', [{ field: 'body.post_number', message: 'x' }]), 'post_number')
  assert.equal(err(422, 'unprocessable_entity', [{ field: 'body.point_id', message: 'x' }]), 'again')
  // Each refusal has the page's own words, never the server's.
  for (const kind of ['not_found', 'limited', 'unavailable', 'gone', 'closed', 'again', 'post_number', 'tax_area']) {
    const words = P.refusalText(t, kind)
    assert.ok(words && words !== 'server words' && !words.startsWith('pickup_'), kind)
  }
})

test('a chosen point is checked again before submit when it is old', () => {
  const now = 1_000_000_000
  assert.equal(P.needsCheck(undefined, now), true, 'chosen before this page loaded')
  assert.equal(P.needsCheck(now - 9 * 60_000, now), false)
  assert.equal(P.needsCheck(now - 11 * 60_000, now), true)
  for (const kind of ['ok', 'unavailable', 'limited']) assert.equal(P.goesOn(kind), true, kind)
  for (const kind of ['closed', 'again', 'post_number', 'gone', 'not_found']) assert.equal(P.goesOn(kind), false, kind)
  // The re-check names the same point and the post number the shopper gave.
  assert.deepEqual(P.selectBody('0', pickupRate(), point({ post_number: 'required', post_number_value: '12345678' })),
    { package_id: '0', rate_id: 'merqa_shipping:42', point_id: '1000001', post_number: '12345678' })
  assert.deepEqual(P.selectBody(0, pickupRate(), point()), { package_id: '0', rate_id: 'merqa_shipping:42', point_id: '1000001' })
})

test('the post number follows the rule of the point', () => {
  const dhl = point({ post_number: 'required' })
  assert.equal(P.postNumberError(t, dhl, ''), t('pickup_post_number_missing'))
  assert.equal(P.postNumberError(t, dhl, '12345'), t('pickup_post_number_digits'))
  assert.equal(P.postNumberError(t, dhl, '12345678901'), t('pickup_post_number_digits'))
  assert.equal(P.postNumberError(t, dhl, ' 123456 '), '')
  const optional = point({ carrier: 'inpost', post_number: 'optional' })
  assert.equal(P.postNumberError(t, optional, ''), '', 'optional is not nagged')
  assert.equal(P.postNumberError(t, optional, 'AB-12 3'), '')
  assert.equal(P.postNumberError(t, optional, 'a/b'), t('pickup_post_number_invalid'))
  assert.equal(P.postNumberError(t, point(), 'anything'), '', 'none asks nothing')
  assert.deepEqual(P.postNumberField(dhl), { asked: true, required: true, hint: true })
  assert.deepEqual(P.postNumberField(optional), { asked: true, required: false, hint: false })
  assert.deepEqual(P.postNumberField(point()), { asked: false, required: false, hint: false })
  // Sent only where it is asked, trimmed; an empty optional one is left out.
  assert.deepEqual(P.selectBody('0', pickupRate(), point(), ' 123 '), { package_id: '0', rate_id: 'merqa_shipping:42', point_id: '1000001' })
  assert.deepEqual(P.selectBody('0', pickupRate(), optional, ' '), { package_id: '0', rate_id: 'merqa_shipping:42', point_id: '1000001' })
  assert.deepEqual(P.selectBody('0', pickupRate(), dhl, ' 123456 ').post_number, '123456')
})

test('distances, opening hours and addresses follow the locale', () => {
  assert.equal(P.distance(420, 'en'), '420 m')
  assert.equal(P.distance(1260, 'en'), '1.3 km')
  assert.equal(P.distance(1260, 'de'), '1,3 km')
  assert.equal(P.distance(12600, 'en'), '13 km')
  assert.equal(P.distance(null, 'en'), '')

  const hours = [
    { day: 1, open: '08:00', close: '12:30' }, { day: 1, open: '14:00', close: '20:00' },
    { day: 2, open: '00:00', close: '24:00' }, { day: 3, open: '09:00', close: '18:00' },
  ]
  // 24-hour clock in German, 12-hour in American English; split days, all day and closed in words.
  assert.equal(P.dayHours(t, hours, 1, 'de'), '8:00–12:30, 14:00–20:00')
  assert.match(P.dayHours(t, hours, 1, 'en-US'), /^8:00\sAM–12:30\sPM, 2:00\sPM–8:00\sPM$/)
  assert.equal(P.dayHours(t, hours, 2, 'de'), t('pickup_24h'))
  assert.equal(P.dayHours(t, hours, 7, 'de'), t('pickup_closed'))
  // Today at a glance: Monday 2026-11-30, Tuesday, Sunday; unknown hours say nothing.
  assert.equal(P.today(t, hours, new Date(2026, 10, 30), 'de'), t('pickup_today', { hours: '8:00–12:30, 14:00–20:00' }))
  assert.equal(P.today(t, hours, new Date(2026, 11, 1), 'de'), t('pickup_24h'))
  assert.equal(P.today(t, hours, new Date(2026, 10, 29), 'de'), t('pickup_closed_today'))
  assert.equal(P.today(t, [], new Date(2026, 10, 29), 'de'), '')

  // The week starts on the locale's first day; the names are the locale's.
  assert.deepEqual(P.week('de'), [1, 2, 3, 4, 5, 6, 7])
  assert.deepEqual(P.week('en-US'), [7, 1, 2, 3, 4, 5, 6])
  assert.equal(P.week('ar')[0], 6)
  assert.equal(P.dayName(1, 'de'), 'Montag')
  assert.equal(P.dayName(7, 'en'), 'Sunday')
  // Without Intl week information the region decides.
  assert.equal(P.firstDayOfRegion('US'), 7)
  assert.equal(P.firstDayOfRegion('EG'), 6)
  assert.equal(P.firstDayOfRegion('DE'), 1)

  // Street and town in the country's order.
  assert.equal(P.pointLine(point()), 'Invalidenstraße 1, 10115 Berlin')
  assert.equal(P.pointLine(point({ country: 'FR', street: 'rue de Rivoli', house_number: '12', postcode: '75001', city: 'Paris' })), '12 rue de Rivoli, 75001 Paris')
  assert.equal(P.pointLine(point({ country: 'GB', street: 'High Street', house_number: '5', postcode: 'SW1A 1AA', city: 'London' })), '5 High Street, London SW1A 1AA')
  assert.equal(P.pointLine(point({ house_number: '' })), 'Invalidenstraße, 10115 Berlin')

  // The option says what it is and who carries it.
  assert.equal(P.carriers(pickupRate(), 'en'), 'DHL, DPD')
  assert.equal(P.optionLine(t, pickupRate({ name: 'Parcel lockers' }), 'en'), t('pickup_option', { carriers: 'DHL, DPD' }))
  assert.equal(P.optionLine(t, pickupRate(), 'en'), 'DHL, DPD', 'a name that says it is not repeated')
  assert.equal(P.typeText(t, 'locker'), t('pickup_type_locker'))
  assert.equal(P.typeText(t, 'mystery'), t('pickup_type_shop'))
})

test('a point or option the store dropped is noticed, changes by the shopper are not', () => {
  const chosen = point({ post_number: 'none' })
  const c = (rates, address = { country: 'DE' }) => ({ needs_shipping: true, shipping_address: address, shipping_packages: [{ package_id: 0, name: '', rates }] })
  const before = c([pickupRate({ pickup: { carriers: [], point: chosen } }), homeRate()])
  // Heavier cart or carrier gone: the same option, no point.
  assert.deepEqual(P.lostPickups(before, c([pickupRate(), homeRate()])).map((l) => [l.packageId, l.kind, l.point.id]), [['0', 'point', '1000001']])
  // The option switched off: another rate is now the package's choice.
  assert.deepEqual(P.lostPickups(before, c([homeRate({ selected: true })])).map((l) => l.kind), ['option'])
  // Nothing lost: the point is still there; no point before; a new shipping country.
  assert.deepEqual(P.lostPickups(before, before), [])
  assert.deepEqual(P.lostPickups(c([pickupRate(), homeRate()]), c([pickupRate({ selected: false }), homeRate({ selected: true })])), [])
  assert.deepEqual(P.lostPickups(before, c([pickupRate(), homeRate()], { country: 'NL' })), [])
})

test('a limited answer is asked once more after a short wait', async () => {
  const limited = { status: 429, body: { error: { code: 'pickup_search_limited' } } }
  const fine = { status: 200, body: { data: {} } }
  let calls = 0
  const waits = []
  const wait = async (ms) => { waits.push(ms) }
  const seq = (...answers) => async () => answers[Math.min(calls++, answers.length - 1)]
  assert.equal((await P.retryLimited(seq(limited, fine), wait)).status, 200)
  assert.deepEqual([calls, waits], [2, [P.RETRY_AFTER]])
  calls = 0; waits.length = 0
  assert.equal((await P.retryLimited(seq(limited, limited, fine), wait)).status, 429, 'only once')
  assert.equal(calls, 2)
  calls = 0; waits.length = 0
  assert.equal((await P.retryLimited(seq(fine), wait)).status, 200)
  assert.deepEqual([calls, waits], [1, []])
})

test('a limited answer is asked again after the wait the store names', async () => {
  const limited = (seconds) => ({ status: 429, body: { error: { code: 'pickup_search_limited', details: [{ field: 'pickup', message: 'x', details: { retry_after: seconds } }] } } })
  const fine = { status: 200, body: { data: {} } }
  let calls = 0
  const waits = []
  const wait = async (ms) => { waits.push(ms) }
  const seq = (...answers) => async () => answers[Math.min(calls++, answers.length - 1)]
  assert.equal((await P.retryLimited(seq(limited(17), fine), wait)).status, 200)
  assert.deepEqual([calls, waits], [2, [17000]])
  calls = 0; waits.length = 0
  assert.equal((await P.retryLimited(seq(limited(30), fine), wait)).status, 200)
  assert.deepEqual([calls, waits], [2, [P.MAX_RETRY_AFTER]])
  // Longer than the page waits: the shopper sees it at once, nothing is asked again.
  calls = 0; waits.length = 0
  assert.equal((await P.retryLimited(seq(limited(3571), fine), wait)).status, 429)
  assert.deepEqual([calls, waits], [1, []])
  // A wait that is not a positive number is no wait named.
  for (const odd of [0, -5, 'soon', null]) assert.equal(P.retryWait(limited(odd)), P.RETRY_AFTER, String(odd))
  assert.equal(P.retryWait(limited(1.2)), 2000)
})

test('an order of several parcels says so at the option', () => {
  const several = pickupRate({ pickup: { carriers: [{ code: 'dhl', name: 'DHL' }], point: null, parcels: 3 } })
  assert.equal(P.parcels(pickupRate()), 1, 'an older store does not say')
  assert.equal(P.parcelsText(t, pickupRate({ pickup: { carriers: [], point: null, parcels: 1 } })), '')
  assert.equal(P.parcelsText(t, several), '3 parcels')
  assert.equal(P.optionLine(t, several, 'en'), 'DHL · 3 parcels')
  const de = translator(undefined, 'de', { en: pickupDefaults, de: pickupGerman })
  assert.equal(P.parcelsText(de, several), '3 Pakete')
})
