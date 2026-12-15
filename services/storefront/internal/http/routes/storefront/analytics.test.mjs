// Analytics runtime (analytics.js, packages/contracts/analytics.md) in a
// sandbox with a small fake page: what reaches dataLayer, the session beacon,
// cookies and storage.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import vm from 'node:vm'

const source = readFileSync(new URL('./analytics.js', import.meta.url), 'utf8')
const tick = () => new Promise((resolve) => setImmediate(resolve))

function element (tag) {
  const handlers = {}
  const attributes = {}
  return {
    tagName: tag.toUpperCase(), style: {}, children: [], textContent: '', removed: false, attributes,
    setAttribute (name, value) { attributes[name] = String(value) },
    getAttribute (name) { return name in attributes ? attributes[name] : null },
    append (...nodes) { this.children.push(...nodes) },
    addEventListener (type, fn) { (handlers[type] ||= []).push(fn) },
    click () { for (const fn of handlers.click || []) fn({ target: this }) },
    remove () { this.removed = true },
  }
}

// page({config, cookies, host, fetch, ...}) runs the runtime once and returns
// the fake page. path/search/referrer/navigation describe the page load, at
// is the clock (ms), webdriver/beacon the browser.
function page ({ session = false, metaFunnel=false, marketingEvents = false, product, mode, config, cookies = {}, host = 'www.shop.test', answer, storage, promos = [], path = '/cart/', search = '', referrer = '', navigation = 'navigate', at = 0, webdriver = false, beacon = true, noStorage = false, crypto } = {}) {
  const listeners = {}
  const jar = Object.assign({}, cookies)
  const writes = []
  const head = []
  const body = []
  const observed = promos
  let observer = null
  const memory = (initial = {}) => {
    const data = Object.assign({}, initial)
    return { removeItem: (k) => { delete data[k] }, getItem: (k) => (k in data ? data[k] : null), setItem: (k, v) => { data[k] = String(v) }, data }
  }
  const calls = []
  const beacons = []
  const clock = { t: at }
  class FakeDate extends Date { static now () { return clock.t } }
  class Blob { constructor (parts, options) { this.parts = parts; this.type = options && options.type } }
  const navigator = { webdriver }
  if (beacon) {
    navigator.sendBeacon = (url, data) => {
      beacons.push({ url, type: data.type, body: JSON.parse(data.parts.join('')) })
      return true
    }
  }
  const document = {
    readyState: 'complete', referrer,
    querySelector: selector => selector.includes('merqa-marketing-events') ? (marketingEvents ? {} : null) : selector.includes('merqa-product-id') ? (product ? {content:product} : null) : mode && selector.includes('merqa-consent') ? {content:mode, dataset:{store:'test-store',market:'de'}} : null,
    dispatchEvent(event) { for (const fn of listeners[event.type] || []) fn(event) },
    getElementById: (id) => (id === 'merqa-analytics' && config !== undefined ? { textContent: typeof config === 'string' ? config : JSON.stringify(config) } : null),
    get cookie () { return Object.entries(jar).map(([k, v]) => `${k}=${v}`).join('; ') },
    set cookie (value) { writes.push(value); const [pair] = value.split(';'); const at = pair.indexOf('='); jar[pair.slice(0, at).trim()] = pair.slice(at + 1) },
    createElement: element,
    head: { appendChild: (node) => head.push(node) },
    body: { appendChild: (node) => body.push(node) },
    addEventListener: (type, fn) => (listeners[type] ||= []).push(fn),
    querySelectorAll: () => observed,
  }
  const window = {
    document, URL, URLSearchParams, CustomEvent: class { constructor(type, options) { this.type=type; this.detail=options?.detail } }, Date: FakeDate, Blob, navigator,
    performance: { getEntriesByType: (type) => (type === 'navigation' ? [{ type: navigation }] : []) },
    location: { hostname: host, protocol: 'https:', href: `https://${host}${path}${search}`, origin: `https://${host}`, pathname: path, search },
    localStorage: memory(storage?.local), sessionStorage: memory(storage?.session),
    IntersectionObserver: class { constructor (fn) { observer = { fn, watched: [], unwatched: [] }; this.o = observer } observe (el) { this.o.watched.push(el) } unobserve (el) { this.o.unwatched.push(el) } },
    fetch: async (input, init) => {
      calls.push([input, init])
      const reply = answer ? await answer(input, init) : { status: 404, body: {} }
      return { ok: reply.status >= 200 && reply.status < 300, status: reply.status, json: async ()=>reply.body, clone: () => ({ json: async () => reply.body }) }
    },
  }
  if (crypto) window.crypto = crypto
  if (noStorage) Object.defineProperty(window, 'localStorage', { get () { throw new Error('SecurityError') } })
  window.__merqaEmailSession = session
  window.window = window
  if (mode) vm.runInNewContext(['consent-read.js','consent.js'].map(n=>readFileSync(new URL(n,import.meta.url),'utf8')).join('\n'),window)
  if(metaFunnel){document.currentScript={src:'https://www.shop.test/__merqa/analytics.js?meta=1'};vm.runInNewContext(readFileSync(new URL('./meta-ids.js',import.meta.url),'utf8'),window)}
  vm.runInNewContext(source, window)
  const entries = () => Array.from(window.dataLayer || []).map((e) => JSON.parse(JSON.stringify(Array.from(e))))
  return {
    window, jar, writes, head, body, calls, listeners, observed, beacons, clock,
    sent: () => beacons.map((b) => b.body),
    // merqa_visit without its random session nonce n (checked on its own).
    visit: () => { if (noStorage) return null; const v = JSON.parse(window.localStorage.data.merqa_visit || 'null'); if (v) delete v.n; return v },
    nonce: () => JSON.parse(window.localStorage.data.merqa_visit || 'null')?.n,
    entries,
    events: (name) => entries().filter((e) => e[0] === 'event' && (!name || e[1] === name)).map((e) => e.slice(1)),
    fire: (type, event) => { for (const fn of listeners[type] || []) fn(event) },
    observer: () => observer,
  }
}

const on = { measurement_id: 'G-TEST1234', consent_mode: 'banner', locale: 'de_DE', currency: 'EUR' }
const cart = (items, extra = {}) => ({ data: Object.assign({ currency: 'EUR', currency_decimals: 2, total: 0, discounts: [], items }, extra) })
const line = (key, id, quantity, subtotal, extra = {}) => Object.assign({ key, id, title: `Item ${id}`, quantity, subtotal, total: subtotal }, extra)

test('required analytics stays silent with stale cookies, starts on grant and stops on withdrawal', () => {
  const p = page({mode:'required',cookies:{merqa_tracking:'granted'}, search:'?utm_source=news',at:100000})
  const api = p.window.MerqaConsent
  assert.equal(p.sent().length,0)
  assert.deepEqual(p.window.localStorage.data,{})
  assert.equal(p.writes.length,0)
  api.set({analytics:false,marketing:true})
  assert.equal(p.sent().length,0)
  api.set({analytics:true,marketing:false})
  assert.equal(p.sent().length,1)
  assert.ok(p.window.localStorage.data.merqa_visit)
  assert.ok(p.jar.merqa_attribution)
  api.set({analytics:false,marketing:false})
  p.fire('merqa:catalog:updated',{})
  assert.equal(p.sent().length,1)
  assert.deepEqual(p.window.localStorage.data,{})
  assert.equal(p.jar.merqa_attribution,'')
  assert.equal(page({mode:'legacy',at:100000}).sent().length,1)
})

const sessionsOn = { sessions: true, locale: 'en_US', currency: 'EUR' }
const minute = 60 * 1000
// next(p, options) loads another page in the same browser: same localStorage.
const next = (p, options) => page({ config: sessionsOn, ...options, storage: { local: p.window.localStorage.data, ...options.storage } })
const start = (fields) => ({ e: 's', p: '/', r: '', us: '', um: '', uc: '', ...fields })

test('first-party session starts once per 30 idle minutes', () => {
  const first = page({ config: sessionsOn, path: '/products/tee', search: '?utm_source=News&utm_medium=email&utm_campaign=fall&x=1', referrer: 'https://www.google.com/search?q=tee', at: 1_000_000 })
  const landing = { p: '/products/tee', r: 'www.google.com', us: 'News', um: 'email', uc: 'fall' }
  assert.deepEqual(first.sent(), [{ e: 's', ...landing }])
  assert.equal(first.beacons[0].url, '/__merqa/v')
  assert.deepEqual(first.visit(), { s: 1_000_000, a: 1_000_000, c: 0, k: 0, d: landing })

  // Activity keeps the session alive past 30 minutes from its start.
  const second = next(first, { path: '/about/', referrer: 'https://www.shop.test/products/tee', at: 1_000_000 + 29 * minute })
  const third = next(second, { path: '/', referrer: 'https://www.shop.test/about/', at: 1_000_000 + 58 * minute })
  assert.deepEqual([...second.sent(), ...third.sent()], [])
  assert.equal(third.visit().a, 1_000_000 + 58 * minute)
  assert.equal(third.visit().s, 1_000_000)

  // 30 minutes without activity: the next page starts a new session.
  const later = next(third, { path: '/shop/', at: 1_000_000 + 88 * minute })
  assert.deepEqual(later.sent(), [start({ p: '/shop/' })])
  assert.deepEqual(later.visit(), { s: 1_000_000 + 88 * minute, a: 1_000_000 + 88 * minute, c: 0, k: 0, d: { p: '/shop/', r: '', us: '', um: '', uc: '' } })
})

test('reload, internal links and checkout returns never start a session', () => {
  const first = page({ config: sessionsOn, path: '/', referrer: 'https://news.example/', at: 0 })
  assert.equal(first.sent().length, 1)
  const loads = [
    { navigation: 'reload', path: '/', at: 5 * minute },
    { path: '/products/tee', referrer: 'https://www.shop.test/', at: 10 * minute },
    { path: '/cart/', referrer: 'https://shop.test/products/tee', at: 12 * minute },
    { path: '/', referrer: 'https://checkout.shop.test/checkouts/thank-you', at: 20 * minute },
    { navigation: 'back_forward', path: '/cart/', at: 25 * minute },
    { path: '/about/', referrer: 'https://www.shop.test/cart/', at: 50 * minute },
  ]
  let p = first
  for (const load of loads) {
    p = next(p, load)
    assert.deepEqual(p.sent(), [], `${load.navigation || 'navigate'} to ${load.path} from ${load.referrer || 'nowhere'}`)
  }
  assert.equal(p.visit().s, 0)
  assert.equal(p.visit().a, 50 * minute)
  // Inside 30 minutes a reload is the same visit; after a longer pause even a
  // reload is a new one, with no referrer to credit.
  p = next(p, { navigation: 'reload', path: '/cart/', at: 90 * minute })
  assert.deepEqual(p.sent(), [start({ p: '/cart/' })])

  // The bare store host counts its www. host and subdomains as internal too.
  const bare = page({ config: sessionsOn, host: 'shop.test', referrer: 'https://www.shop.test/', at: 0 })
  assert.deepEqual(bare.sent(), [start({ p: '/cart/' })], 'a first page from an internal referrer has no referrer')
})

test('sessions are counted with GA4 off', async () => {
  const answer = () => ({ status: 200, body: cart([line('k1', 51, 1, 4200)]) })
  const off = page({ config: sessionsOn, path: '/', referrer: 'https://www.bing.com/', answer })
  assert.deepEqual(off.sent(), [start({ r: 'www.bing.com' })])
  assert.equal(off.window.dataLayer, undefined)
  assert.equal(off.head.length, 0, 'no Google tag')
  assert.equal(off.body.length, 0, 'no banner')
  assert.equal(typeof off.window.MerqaAnalytics.consent, 'function')
  assert.ok(off.writes.every(v => !v.includes('Domain=')))
  await off.window.fetch('/api/storefront/v1/cart/items', { method: 'POST', body: '{"id":51,"quantity":1}' })
  await tick()
  assert.deepEqual(off.sent().map((b) => b.e), ['s', 'c'])

  // Always on (analytics.md "Always on"): no flag enables counting, and a leftover off or legacy
  // GA configuration changes nothing; Google is never loaded.
  for (const config of [on, { ...on, sessions: false }, undefined]) {
    const p = page({ config, path: '/', page: undefined })
    assert.deepEqual(p.sent(), [start()])
    assert.equal(p.head.length, 0)
    assert.equal(p.window.dataLayer, undefined)
  }
})

test('cart and checkout milestones are sent once per session', async () => {
  let reply = cart([line('k1', 51, 1, 4200)])
  const answer = (input, init) => (init && init.method === 'DELETE' ? { status: 200, body: cart([]) } : { status: init && init.method === 'PATCH' ? 409 : 200, body: reply })
  const p = page({ config: sessionsOn, path: '/products/tee', referrer: 'https://www.google.com/', answer, at: 0 })
  const d = { p: '/products/tee', r: 'www.google.com', us: '', um: '', uc: '' }
  // Failed calls and reads are not additions.
  await p.window.fetch('/api/storefront/v1/cart/items', { method: 'PATCH', body: '{"id":51,"quantity":1}' })
  await p.window.fetch('/api/storefront/v1/cart')
  await tick()
  assert.deepEqual(p.sent(), [{ e: 's', ...d }])
  p.clock.t = 2 * minute
  await p.window.fetch('/api/storefront/v1/cart/items', { method: 'POST', body: '{"id":51,"quantity":1}' })
  await tick()
  reply = cart([line('k1', 51, 3, 12600)])
  await p.window.fetch('/api/storefront/v1/cart/items/k1', { method: 'PUT', body: '{"quantity":3}' })
  await tick()
  p.clock.t = 3 * minute
  await p.window.fetch('/api/storefront/v1/cart/items/k1', { method: 'DELETE' })
  await tick()
  assert.deepEqual(p.sent(), [{ e: 's', ...d }, { e: 'c', ...d }], 'the first addition only')
  assert.deepEqual([p.visit().c, p.visit().a], [1, 3 * minute], 'a removal is activity')

  // Native checkout: the click that leaves for checkout.<domain>, once.
  const link = (href, attributes = {}) => ({ target: { closest: (selector) => (selector === 'a[href]' ? { getAttribute: (name) => (name === 'href' ? href : attributes[name] ?? null) } : null) } })
  p.fire('click', link('/checkout', { 'aria-disabled': 'true' }))
  p.fire('click', link('https://elsewhere.test/checkout/'))
  p.fire('click', link('/pages/checkout'))
  p.fire('click', link('/checkouts/thank-you'))
  assert.equal(p.sent().length, 2, 'disabled, foreign and non-checkout links are not a checkout start')
  p.fire('click', link('https://checkout.shop.test/?merqa_handoff=abc'))
  p.fire('click', link('https://checkout.shop.test/'))
  p.fire('submit', { target: { getAttribute: (name) => (name === 'action' ? 'https://checkout.shop.test/' : null) } })
  assert.deepEqual(p.sent().slice(2), [{ e: 'k', ...d }])

  // Another page of the same session: both milestones are already sent.
  reply = cart([line('k2', 60, 1, 1000)])
  const again = next(p, { path: '/cart/', referrer: 'https://www.shop.test/', answer, at: 10 * minute })
  await again.window.fetch('/api/storefront/v1/cart/items', { method: 'POST', body: '{"id":60,"quantity":1}' })
  await tick()
  again.fire('merqa:analytics', { detail: { event: 'begin_checkout', cart: reply.data } })
  assert.deepEqual(again.sent(), [])

  // A new session: the storefront's own checkout link (market prefix) hands
  // over to native checkout; the platform checkout page then finds k sent.
  const fresh = next(again, { path: '/fr/cart/', at: 60 * minute })
  fresh.fire('click', link('/fr/checkout'))
  const checkout = next(fresh, { path: '/fr/checkout', referrer: 'https://www.shop.test/fr/cart/', at: 61 * minute, config: { ...sessionsOn, page: { type: 'checkout' } } })
  checkout.fire('merqa:analytics', { detail: { event: 'begin_checkout', cart: reply.data } })
  const landing = { p: '/fr/cart/', r: '', us: '', um: '', uc: '' }
  assert.deepEqual([...fresh.sent(), ...checkout.sent()], [{ e: 's', ...landing }, { e: 'k', ...landing }])

  // The platform checkout start; a milestone with no live session starts one
  // first, with the current path as landing and no referrer.
  const platform = next(checkout, { path: '/checkout', referrer: 'https://www.shop.test/cart/', at: 100 * minute, config: { ...sessionsOn, page: { type: 'checkout' } } })
  platform.fire('merqa:analytics', { detail: { event: 'begin_checkout', cart: reply.data } })
  platform.fire('merqa:analytics', { detail: { event: 'add_payment_info', cart: reply.data } })
  const here = { p: '/checkout', r: '', us: '', um: '', uc: '' }
  assert.deepEqual(platform.sent(), [{ e: 's', ...here }, { e: 'k', ...here }])
  platform.clock.t = 140 * minute
  platform.fire('click', link('https://checkout.shop.test/'))
  assert.deepEqual(platform.sent().slice(2), [{ e: 's', ...here }, { e: 'k', ...here }])
})

// The product id is distinctive: the stored visit keeps a random hex nonce,
// which can contain any short hex run. Use a non-hex click identifier and
// a fixed nonce containing abc to distinguish identity leakage from coincidence.
test('session beacons carry no identifier and skip automated browsers', async () => {
  const answer = () => ({ status: 200, body: cart([line('k1', 9301477, 1, 4200)]) })
  const long = 'x'.repeat(150)
  const p = page({ crypto: { randomUUID: () => 'abc01234-5678-4abc-9abc-0123456789ab' }, config: { ...sessionsOn, page: { type: 'product', item: { item_id: '9301477', item_name: 'Shirt', price: 42, quantity: 1 } } }, path: '/' + 'p'.repeat(300),
    search: `?utm_source=${long}&utm_medium=cpc&gclid=private-click-id-gclid&fbclid=def&email=ada@example.test`, referrer: 'https://l.facebook.com/l.php?u=x', cookies: { _ga: 'GA1.1.1.2', merqa_cart: 'secret-token' }, answer })
  await p.window.fetch('/api/storefront/v1/cart/items', { method: 'POST', body: '{"id":9301477,"quantity":1}', headers: { 'Cart-Token': 'secret-token' } })
  await tick()
  for (const b of p.beacons) {
    assert.equal(b.url, '/__merqa/v')
    assert.equal(b.type, 'text/plain')
    assert.deepEqual(Object.keys(b.body).sort(), ['e', 'p', 'r', 'uc', 'um', 'us'])
    assert.ok(JSON.stringify(b.body).length <= 1024)
  }
  assert.deepEqual(p.sent()[0], { e: 's', p: '/' + 'p'.repeat(199), r: 'l.facebook.com', us: 'x'.repeat(100), um: 'cpc', uc: '' })
  const all = JSON.stringify(p.beacons) + p.window.localStorage.data.merqa_visit
  for (const secret of ['secret-token', 'GA1.1', 'gclid', 'private-click-id-gclid', 'ada@example.test', '9301477']) assert.ok(!all.includes(secret), `carries ${secret}`)
  assert.deepEqual(Object.keys(JSON.parse(p.window.localStorage.data.merqa_visit)).sort(), ['a', 'c', 'd', 'k', 'n', 's'])
  assert.ok(p.writes.every(v => v.startsWith('merqa_attribution=')), 'only bounded source cookie')

  // Automated browsers send nothing and keep nothing.
  const bot = page({ config: sessionsOn, referrer: 'https://www.google.com/', webdriver: true })
  assert.deepEqual(bot.sent(), [])
  assert.equal(bot.window.localStorage.data.merqa_visit, undefined)
  bot.fire('merqa:analytics', {detail: {event: 'begin_checkout'}})
  assert.deepEqual(bot.sent(), [])

  // Without storage: only an external navigation sends a start; no milestones.
  const loads = [
    [{ referrer: 'https://www.google.com/' }, 1],
    [{ referrer: 'https://www.google.com/', navigation: 'reload' }, 0],
    [{ referrer: 'https://www.google.com/', navigation: 'back_forward' }, 0],
    [{ referrer: 'https://www.shop.test/' }, 0],
    [{}, 0],
  ]
  for (const [load, want] of loads) {
    const blocked = page({ config: sessionsOn, noStorage: true, answer, ...load })
    await blocked.window.fetch('/api/storefront/v1/cart/items', { method: 'POST', body: '{"id":9301477,"quantity":1}' })
    await tick()
    blocked.fire('click', { target: { closest: () => ({ getAttribute: () => 'https://checkout.shop.test/' }) } })
    assert.equal(blocked.sent().length, want, JSON.stringify(load))
  }

  // Without sendBeacon: a keepalive POST to the same origin.
  const old = page({ config: sessionsOn, beacon: false, referrer: 'https://www.google.com/' })
  const [url, init] = old.calls[0]
  assert.equal(url, '/__merqa/v')
  assert.deepEqual({ method: init.method, keepalive: init.keepalive, body: JSON.parse(init.body) }, { method: 'POST', keepalive: true, body: start({ p: '/cart/', r: 'www.google.com' }) })
})

test('attribution cookie carries the current session', () => {
  const cookie = (p) => JSON.parse(decodeURIComponent(p.jar.merqa_attribution || 'null'))
  const bare = (cur) => { const { n, ...rest } = cur || {}; return rest }
  const t0 = 1793000000000
  const first = page({ config: sessionsOn, path: '/products/tee', search: '?utm_source=News&utm_medium=email', referrer: 'https://mail.example/', at: t0 })
  const d = { p: '/products/tee', r: 'mail.example', us: 'News', um: 'email', uc: '' }
  assert.deepEqual(bare(cookie(first).cur), { s: t0, d })
  assert.equal(cookie(first).last.us, 'News', 'touches stay')
  assert.deepEqual(JSON.parse(first.window.localStorage.data.merqa_attribution).cur, cookie(first).cur)

  // Inside the session another page keeps naming the same session.
  const second = next(first, { path: '/cart/', referrer: 'https://www.shop.test/products/tee', at: t0 + 10 * minute })
  assert.deepEqual(cookie(second).cur, cookie(first).cur)

  // A milestone that opens a new session on an idle page renames it before the browser leaves.
  second.clock.t = t0 + 50 * minute
  second.fire('click', { target: { closest: () => ({ getAttribute: (name) => (name === 'href' ? 'https://checkout.shop.test/' : null) }) } })
  assert.deepEqual(bare(cookie(second).cur), { s: t0 + 50 * minute, d: { p: '/cart/', r: '', us: '', um: '', uc: '' } })
  assert.deepEqual(second.sent().map((b) => b.e), ['s', 'k'])
  assert.deepEqual(Object.keys(second.sent()[1]).sort(), ['e', 'p', 'r', 'uc', 'um', 'us'], 'beacons are unchanged')

  // A session context too large for the cookie is left out; the touches stay.
  const wide = '€'.repeat(100)
  const big = page({ config: sessionsOn, path: '/' + 'a'.repeat(199), search: `?utm_source=${wide}&utm_medium=${wide}&utm_campaign=${wide}`, referrer: `https://${'r'.repeat(60)}.${'e'.repeat(60)}.${'f'.repeat(60)}.example/`, at: t0 })
  assert.equal(cookie(big).cur, undefined)
  assert.equal(cookie(big).last.p, '/' + 'a'.repeat(199))
  assert.ok(encodeURIComponent(JSON.stringify(cookie(big))).length <= 3800)

  // Each session has its own random nonce (GA4's session id): in merqa_visit and cur, never in a beacon.
  const nonce = /^[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$/
  assert.match(first.nonce(), nonce)
  assert.equal(cookie(first).cur.n, first.nonce())
  assert.equal(second.nonce() === first.nonce(), false, 'the milestone opened a new session')
  assert.equal(cookie(second).cur.n, second.nonce())
  assert.ok([...first.beacons, ...second.beacons].every((b) => !JSON.stringify(b.body).includes(first.nonce()) && !JSON.stringify(b.body).includes(second.nonce())))
  const uuid = page({ config: sessionsOn, at: t0, crypto: { randomUUID: () => '0f8fad5b-d9cb-469f-a165-70867728950e' } })
  assert.equal(cookie(uuid).cur.n, '0f8fad5b-d9cb-469f-a165-70867728950e')
  const bytes = page({ config: sessionsOn, at: t0, crypto: { getRandomValues: (a) => { a.fill(171); return a } } })
  assert.equal(cookie(bytes).cur.n, 'ab'.repeat(16))
  // A session opened before nonces existed keeps working, without n.
  const legacy = page({ config: sessionsOn, at: t0 + minute, storage: { local: { merqa_visit: JSON.stringify({ s: t0, a: t0, c: 0, k: 0, d }) } } })
  assert.deepEqual(cookie(legacy).cur, { s: t0, d })

  // No storage, no session to name.
  assert.equal(cookie(page({ config: sessionsOn, noStorage: true, referrer: 'https://www.google.com/', at: t0 })), null)
})

test('marketing observations follow both market modes', async () => {
  for (const mode of ['required','legacy']) for (const known of [false,true]) for (const granted of [false,true]) {
    const p = page({session:true, mode,marketingEvents:true, product:'17',at:100000,
      cookies:{'__Host-merqa_consent':'v1.test-store.'+(granted?'01':'10')+'.100'},
      crypto:{getRandomValues: a => a.fill(1)},
      answer: path => ({status:200,body:path.includes('shopper=1')?known:cart([line('tee',17,2)])})})
    const add = () => p.window.fetch('/api/storefront/v1/cart/items',{method:'POST',body:JSON.stringify({id:17,quantity:2})})
    await add()
    await tick()
    const sent = () => p.calls.filter(([path])=>path.startsWith('/__merqa/marketing')).map(([,init])=>JSON.parse(init.body))
    assert.deepEqual(sent(), granted && known ? [{topic:'product.viewed',product:17},{topic:'cart.added',product:17}] : [])
    p.window.MerqaConsent.set({analytics:false,marketing:false})
    await add()
    await tick()
    assert.equal(sent().length,granted && known ? 2 : 0)
  }
})

test('shopper lookup is lazy and needs a possible observation', async () => {
  for (const [flag, grant, session, product, viewReads, addReads] of [
    [true, true, true, '17', 1, 1],
    [true, true, true, undefined, 0, 1],
    [false, true, true, '17', 0, 0],
    [true, false, true, '17', 0, 0],
    [true, true, false, '17', 0, 0],
  ]) {
    const p = page({session, mode:'required', marketingEvents:flag, product, at:100000,
      cookies:{'__Host-merqa_consent':'v1.test-store.'+(grant?'01':'00')+'.100'},
      answer:path=>({status:200, body:path.includes('shopper=1')?false:cart([line('tee',17,1)])})})
    const reads = () => p.calls.filter(([path])=>path.includes('shopper=1')).length
    await tick()
    assert.equal(reads(), viewReads)
    await p.window.fetch('/api/storefront/v1/cart/items',{method:'POST',body:JSON.stringify({id:17,quantity:1})})
    await tick()
    assert.equal(reads(), viewReads + addReads)
    assert.equal(p.calls.filter(([path])=>path.startsWith('/__merqa/marketing')).length, 0)
  }
})

test('a shopper read completing after withdrawal cannot release the earlier view', async () => {
  let finish
  const pending = new Promise(resolve => { finish = resolve })
  const p = page({session:true, mode:'required', marketingEvents:true, product:'17', at:100000,
    cookies:{'__Host-merqa_consent':'v1.test-store.01.100'}, answer:() => pending})
  assert.equal(p.calls.filter(([url]) => url.includes('shopper=1')).length, 1)
  p.window.MerqaConsent.set({analytics:false,marketing:false})
  p.window.MerqaConsent.set({analytics:false,marketing:true})
  finish({status:200, body:true})
  await tick()
  assert.equal(p.calls.filter(([url]) => url.startsWith('/__merqa/marketing')).length, 0)
})

test('granting marketing does not replay a product view or create a browser identity', () => {
  const p = page({mode:'required',session:true,marketingEvents:true,product:'17',at:100000})
  p.window.MerqaConsent.set({analytics:false,marketing:true})
  assert.deepEqual(p.calls.filter(([path])=>path.startsWith('/__merqa/marketing')), [])
  assert.equal(p.window.sessionStorage.getItem('merqa_marketing_visitor'), null)
})

test('grant on an identified session enables subsequent cart events without replay', async () => {
  const p=page({mode:'required',marketingEvents:true,product:'17',at:100000,
    answer:path=>({status:200,body:path.includes('shopper=1')?true:cart([line('tee',17,1)])})})
  p.window.__merqaEmailSession=true
  p.window.MerqaConsent.set({analytics:false,marketing:true})
  await tick()
  assert.equal(p.calls.filter(([path])=>path.includes('shopper=1')).length,0)
  await p.window.fetch('/api/storefront/v1/cart/items',{method:'POST',body:JSON.stringify({id:17,quantity:1})})
  await tick()
  assert.deepEqual(p.calls.filter(([path])=>path.startsWith('/__merqa/marketing')).map(([,init])=>JSON.parse(init.body)),[{topic:'cart.added',product:17}])
})

test('Meta cart milestones need marketing only and erase their snapshot on withdrawal', async () => {
 for(const mode of ['required','legacy']){
  const mapping=mode==='required' ? {feed_ids:{meta:'shirt_51',google:'gla_51'}} : {}
  const expectedID=mapping.feed_ids?.meta ?? '51'
  const basket=cart([line('sku',51,2,4200,mapping)],{total:4200})
  const p=page({mode,metaFunnel:true,at:1790000000000,crypto:{randomUUID:()=> '0e979421-f960-4a76-9882-a76599e59306',getRandomValues:a=>a.fill(42)},answer:()=>({status:200,body:basket})})
  const add=async()=>{await p.window.fetch('/api/storefront/v1/cart/items',{method:'POST',body:JSON.stringify({id:51,quantity:2})});await tick()}
  const begin=()=>p.fire('merqa:analytics',{detail:{event:'begin_checkout',cart:basket.data}})
  const events=()=>p.calls.filter(([url])=>url.includes('funnel=1')).map(([,init])=>JSON.parse(init.body))
  // A market that asks sends nothing before the grant; one that does not ask sends from the first page on.
  await add();begin()
  if(mode==='required'){
   assert.equal(events().length,0)
   p.window.MerqaConsent.set({analytics:false,marketing:true});await add();begin()
  }
  assert.deepEqual(events().map(e=>[e.name,e.ids,e.quantities,e.currency,e.value]),[['AddToCart',[expectedID],[2],'EUR',42],['InitiateCheckout',[expectedID],[2],'EUR',42]])
  // Marketing alone keeps no analytics cart snapshot.
  if(mode==='required')assert.equal(p.window.sessionStorage.getItem('merqa_cart_counts'),null)
  p.window.MerqaConsent.set({analytics:true,marketing:false});await add();begin();assert.equal(events().length,2)
 }
})

test('assembled immutable platform analytics stays within 10 KiB gzip', async () => {
  const { gzipSync } = await import('node:zlib')
  const source = name => readFileSync(new URL(name, import.meta.url), 'utf8')
  const bundle = source('consent-read.js') + source('analytics-loader.js') +
    '\n(function merqaAnalytics(runtimeScript){if(window.MerqaConsent){\n' +
    source('meta-ids.js') + source('google-tag.js') + source('analytics.js') + '\n}});'
  assert.ok(gzipSync(bundle).length <= 10 * 1024)
})
