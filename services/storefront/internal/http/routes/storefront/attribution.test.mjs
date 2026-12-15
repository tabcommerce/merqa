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
function page ({ config, cookies = {}, host = 'www.shop.test', answer, storage, promos = [], path = '/cart/', search = '', referrer = '', navigation = 'navigate', at = 0, webdriver = false, beacon = true, noStorage = false } = {}) {
  const listeners = {}
  const jar = Object.assign({}, cookies)
  const writes = []
  const head = []
  const body = []
  const observed = promos
  let observer = null
  const memory = (initial = {}) => {
    const data = Object.assign({}, initial)
    return { getItem: (k) => (k in data ? data[k] : null), setItem: (k, v) => { data[k] = String(v) }, removeItem: k => { delete data[k] }, data }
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
    document, URL, URLSearchParams, Date: FakeDate, Blob, navigator,
    performance: { getEntriesByType: (type) => (type === 'navigation' ? [{ type: navigation }] : []) },
    location: { hostname: host, protocol: 'https:', href: `https://${host}${path}${search}`, origin: `https://${host}`, pathname: path, search },
    localStorage: memory(storage?.local), sessionStorage: memory(storage?.session),
    IntersectionObserver: class { constructor (fn) { observer = { fn, watched: [], unwatched: [] }; this.o = observer } observe (el) { this.o.watched.push(el) } unobserve (el) { this.o.unwatched.push(el) } },
    fetch: async (input, init) => {
      calls.push([input, init])
      const reply = answer ? answer(input, init) : { status: 404, body: {} }
      return { ok: reply.status >= 200 && reply.status < 300, status: reply.status, clone: () => ({ json: async () => reply.body }) }
    },
  }
  if (noStorage) Object.defineProperty(window, 'localStorage', { get () { throw new Error('SecurityError') } })
  window.window = window
  vm.runInNewContext(source, window)
  const entries = () => Array.from(window.dataLayer || []).map((e) => JSON.parse(JSON.stringify(Array.from(e))))
  return {
    window, jar, writes, head, body, calls, listeners, observed, beacons, clock,
    sent: () => beacons.map((b) => b.body),
    visit: () => (noStorage ? null : JSON.parse(window.localStorage.data.merqa_visit || 'null')),
    entries,
    events: (name) => entries().filter((e) => e[0] === 'event' && (!name || e[1] === name)).map((e) => e.slice(1)),
    fire: (type, event) => { for (const fn of listeners[type] || []) fn(event) },
    observer: () => observer,
  }
}

const day = 86400000, start = 1793000000000
const own = { sessions: true }
const state = p => ({ local: p.window.localStorage.data })
const chosen = p => JSON.parse(decodeURIComponent(p.jar.merqa_attribution || 'null'))
test('attribution keeps last non-direct across sessions and expires', () => {
 const first = page({ config: own, at: start, search: '?utm_source=instagram&utm_medium=paid_social&utm_campaign=launch' })
 assert.equal(chosen(first)?.last?.us, 'instagram')
 const direct = page({ config: own, at: start+day, storage: state(first) })
 assert.equal(chosen(direct)?.last?.us, 'instagram')
 const email = page({ config: own, at: start+2*day, storage: state(direct), search: '?utm_source=newsletter&utm_medium=email' })
 assert.equal(chosen(email)?.last?.us, 'newsletter')
 assert.equal(chosen(email)?.first?.us, 'instagram')
 const expired = page({ config: own, at: start+33*day, storage: state(email) })
 assert.equal(chosen(expired)?.last?.us, '')
 assert.equal(chosen(expired)?.last?.t, start+33*day)
 assert.ok(first.writes.every(v => !v.includes('Domain=')), 'host-only context')
})
test('legacy GA configuration never contacts Google', () => {
 const p = page({config: {...own, measurement_id:'G-TEST1234', consent_mode:'banner'}, at:start})
 assert.equal(p.head.length,0)
 assert.equal(p.window.dataLayer,undefined)
 assert.ok(p.calls.every(([url]) => String(url).startsWith('/__merqa/')))
})
test('attribution revocation clears context and stops collection', () => {
 const p = page({config:own,at:start,search:'?utm_source=email&utm_medium=email'})
 p.window.MerqaAnalytics.consent(false)
 assert.equal(chosen(p),null)
 assert.equal(p.window.localStorage.data.merqa_attribution,undefined)
 const n=p.sent().length
 p.fire('merqa:analytics',{detail:{event:'begin_checkout'}})
 assert.equal(p.sent().length,n)
 const next=page({config:own,at:start+day,cookies:p.jar,storage:state(p)})
 assert.equal(next.sent().length,0)
 assert.equal(chosen(next),null)
})
test('unavailable storage and automation do not invent attribution', () => {
 for (const opts of [{noStorage:true},{webdriver:true}]) {
  const p=page({config:own,at:start,...opts})
  assert.equal(chosen(p),null)
 }
})

test('repeated consent changes keep a single checkout milestone', () => {
 const p=page({config:own,at:start})
 p.window.MerqaAnalytics.consent(false)
 p.window.MerqaAnalytics.consent(true)
 p.window.MerqaAnalytics.consent(true)
 const n=p.sent().length
 p.fire('merqa:analytics',{detail:{event:'begin_checkout'}})
 p.fire('merqa:analytics',{detail:{event:'begin_checkout'}})
 assert.equal(p.sent().length,n+1)
 assert.equal(p.sent().at(-1).e,'k')
 p.window.MerqaAnalytics.consent(false)
 p.fire('merqa:analytics',{detail:{event:'begin_checkout'}})
 assert.equal(p.sent().length,n+1)
})

test('internal links cannot renew or replace attribution with copied UTM tags', () => {
 const initial=page({config:own,at:start,search:'?utm_source=instagram&utm_medium=paid_social'})
 const internal=page({config:own,at:start+day,storage:state(initial),referrer:'https://www.shop.test/products',search:'?utm_source=newsletter&utm_medium=email'})
 assert.equal(chosen(internal).last.us,'instagram')
 assert.equal(chosen(internal).last.t,start)
})
