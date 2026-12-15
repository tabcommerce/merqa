import test from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import {existsSync, readFileSync} from 'node:fs'
const source = name => readFileSync(new URL(name,import.meta.url),'utf8')
const receiptPart = new URL('./google-tag-receipt.js',import.meta.url)
// What /__merqa/google-tag.js serves on the receipt pages (google_tag.go receiptTagScript).
const script = existsSync(receiptPart) ? source('google-tag.js').replace('/* receipt */',readFileSync(receiptPart,'utf8')) : source('google-tag.js')
const settle = async () => { for (let i = 0; i < 30; i++) await new Promise(resolve => setImmediate(resolve)) }
const hour = 3600e3

// One browser: cookies, IndexedDB and BroadcastChannel are shared by its tabs; sessionStorage
// belongs to a tab and survives its reloads. A transaction runs alone, as IndexedDB guarantees.
function browser() {
 const jar = new Map(), databases = new Map(), channels = [], posted = [], opened = []
 const idb = {
  open(name) {
   opened.push(name)
   const request = {}
   setImmediate(() => {
    let db = databases.get(name)
    const fresh = !db
    if (fresh) databases.set(name, db = new Map())
    const stores = db
    request.result = {
     createObjectStore(store) { stores.set(store, new Map()) },
     close() {},
     transaction(store) {
      const data = stores.get(store), queue = [], tx = {objectStore: () => ({
       add(value, key) { const r = {}; queue.push(() => {
        if (data.has(key)) { let prevented = false; r.onerror?.({preventDefault() { prevented = true }, target: {error: {name: 'ConstraintError'}}}); return prevented }
        data.set(key, value); r.onsuccess?.({target: r}); return true
       }); return r },
       openCursor() { const r = {}; queue.push(() => {
        for (const [key, value] of [...data]) { let next = false; r.onsuccess({target: {result: {key, value, delete() { data.delete(key) }, continue() { next = true }}}}); if (!next) return true }
        r.onsuccess({target: {result: null}}); return true
       }); return r },
      })}
      setImmediate(() => {
       const before = new Map(data)
       for (const step of queue) if (!step()) { data.clear(); for (const [k, v] of before) data.set(k, v); tx.onabort?.(); return }
       tx.oncomplete?.()
      })
      return tx
     },
    }
    if (fresh) request.onupgradeneeded?.()
    request.onsuccess?.()
   })
   return request
  },
  deleteDatabase(name) { databases.delete(name); return {} },
 }
 const local = storage()
 return {jar, databases, channels, posted, opened, idb, local,
  marker: id => databases.get('merqa_gtm_purchases')?.get('sent')?.has(id) ?? false}
}

function storage() {
 const data = new Map()
 return {get length() { return data.size }, key: i => [...data.keys()][i], getItem: k => data.get(k) ?? null,
  setItem: (k, v) => data.set(k, String(v)), removeItem: k => data.delete(k), keys: () => [...data.keys()]}
}

// The receipt API's purchase entry, as cart/receipt_purchase.go writes it (any path naming a
// receipt here, so the page's own path check is exercised).
function purchaseTiming(url, body, now) {
 const o = body?.data?.order
 if (!String(url).includes('receipt') || body?.data?.state !== 'order' || !['processing', 'completed'].includes(o?.status)) return []
 const age = now - Date.parse(o.created_at)
 if (!(age > -3e5 && age < 864e5)) return []
 return [{name: 'merqa-purchase', duration: Math.max(age, 0), description: `${o.number} ${o.currency} ${o.totals.total} ${o.currency_decimals}`}]
}

// A page's resource timeline: the browser records every request the page makes, whoever made it,
// when its response ends; observers hear of it a task later.
function timeline(origin) {
 const entries = [], observers = [], start = Date.now()
 const performance = {timeOrigin: start, now: () => Date.now() - start, getEntriesByType: type => type === 'resource' ? [...entries] : []}
 class PerformanceObserver { constructor(cb) { this.cb = cb } observe() { observers.push(this) } disconnect() {} }
 // begin(url) at request start; the returned end(serverTiming) when the response ends.
 const begin = url => {
  const startTime = performance.now()
  return serverTiming => {
   const entry = {name: new URL(url, origin).href, entryType: 'resource', startTime, responseEnd: performance.now(), serverTiming}
   entries.push(entry)
   for (const o of observers) setImmediate(() => o.cb({getEntries: () => [entry]}))
  }
 }
 return {performance, PerformanceObserver, begin}
}

// One answer of the receipt API to a request on url: its response and the timeline entry.
async function answerFor(rt, url, answer) {
 const end = rt.begin(url)
 const {status = 200, body, now = Date.now(), gate} = answer
 if (gate) await gate
 end(status < 300 ? purchaseTiming(url, body, now) : [])
 return {ok: status < 300, status, headers: {get: k => k.toLowerCase() === 'date' ? new Date(now).toUTCString() : null}, clone: () => ({json: async () => body})}
}

// A required-market receipt page: consent bootstrap, then the receipt adapter, then the page's read.
function tab(b, {session = storage(), name = 'tab', defer = false} = {}) {
 const events = new Map(), windowEvents = new Map(), frames = []
 const rt = timeline('https://shop.test')
 let answer = null
 const on = (map, type, fn) => map.set(type, [...(map.get(type) || []), fn])
 const fire = (map, e) => { for (const fn of map.get(e.type) || []) fn(e) }
 const doc = {
  currentScript: null, body: {appendChild: f => frames.push(f)},
  createElement: () => { const f = {setAttribute() {}, remove() { f.removed = true }, contentWindow: {postMessage: m => b.posted.push({tab: name, message: JSON.parse(JSON.stringify(m))})}}; return f },
  querySelector: s => s.includes('merqa-consent') && s.startsWith('meta') ? {content: 'required', dataset: {store: 'store-1', market: 'de'}} : s.includes('merqa-tag-enabled') || s.includes('merqa-receipt') ? {} : null,
  addEventListener: (type, fn) => on(events, type, fn), dispatchEvent: e => fire(events, e),
  get cookie() { return [...b.jar].map(([k, v]) => k + '=' + v).join('; ') },
  set cookie(line) { const pair = line.split(';')[0], i = pair.indexOf('='); if (line.includes('Max-Age=0;')) b.jar.delete(pair.slice(0, i)); else b.jar.set(pair.slice(0, i), pair.slice(i + 1)) },
 }
 class Channel {
  constructor(id) { this.id = id; b.channels.push(this) }
  postMessage(m) { for (const c of b.channels) if (c !== this && c.id === this.id && !c.closed) setImmediate(() => c.onmessage?.({data: m})) }
 }
 const w = {
  location: new URL('https://shop.test/de/checkouts/thank-you/?key=wc_order_private'), navigator: {},
  addEventListener: (type, fn) => on(windowEvents, type, fn), sessionStorage: session, localStorage: b.local, indexedDB: b.idb, BroadcastChannel: Channel,
  performance: rt.performance, PerformanceObserver: rt.PerformanceObserver,
  fetch: async url => String(url).includes('receipt') ? answerFor(rt, url, answer) : {ok: true},
  XMLHttpRequest: class {
   open(method, url) { this.url = url }
   send() { void answerFor(rt, this.url, answer).then(async r => { this.status = r.status; this.responseText = JSON.stringify(await r.clone().json()); this.onload?.() }) }
  },
 }
 const ctx = vm.createContext({window: w, document: doc, URL, CustomEvent: class { constructor(type, o) { this.type = type; this.detail = o?.detail } }})
 for (const code of [source('consent-read.js'), source('consent.js')]) vm.runInContext(code, ctx)
 const t = {w, doc, frames, session, ctx,
  // The deferred tag script runs (at once unless defer).
  load() { vm.runInContext(script, ctx) },
  // A theme read with XMLHttpRequest.
  async xhr(body, options = {}, path = '/api/storefront/v1/orders/receipt') { answer = {body, ...options}; const x = new w.XMLHttpRequest(); x.open('POST', path); x.send('{"key":"wc_order_private"}'); await settle() },
  frame: () => frames.findLast(f => !f.removed),
  // The sandboxed container finished loading.
  ready() { const f = t.frame(); if (f) fire(windowEvents, {type: 'message', source: f.contentWindow, origin: 'null', data: 'merqa-tag-ready'}) },
  async read(body, options = {}, path = '/api/storefront/v1/orders/receipt') { answer = {body, ...options}; await w.fetch(path, {method: 'POST', body: '{"key":"wc_order_private","email":"ada@example.test"}'}); await settle() },
  choose(analytics, marketing) { w.MerqaConsent.set({analytics, marketing}) },
 }
 if (!defer) t.load()
 return t
}

const paid = (number = 'DE-42', created = new Date(Date.now() - 2 * 60e3)) => ({data: {state: 'order', order: {number, status: 'processing', currency: 'EUR', currency_decimals: 2, totals: {total: 4990}, created_at: created.toISOString(), email: 'ada@example.test', billing_address: {first_name: 'Ada'}}}})
const purchases = b => b.posted.filter(p => p.message.event === 'purchase')
const nothingStored = (b, ...tabs) => {
 assert.deepEqual(b.opened, [], 'IndexedDB untouched')
 for (const t of tabs) assert.deepEqual(t.session.keys().filter(k => k.includes('gtm')), [])
 assert.deepEqual(b.local.keys().filter(k => k.includes('gtm')), [])
}
test('only explicit consent loads the isolated Google container and sanitized commerce events',()=>{
 const listeners={},frames=[],sent=[]
 const child={postMessage:m=>sent.push(m)}
 const doc={cookie:'',addEventListener:(k,f)=>listeners[k]=f,querySelector:s=>s.includes("merqa-tag-enabled") ? {} : null,createElement:()=>({contentWindow:child,setAttribute(){},remove(){frames.pop()}}),body:{appendChild:f=>frames.push(f)}}
 const w={document:doc,addEventListener:(k,f)=>listeners[k]=f,sessionStorage:{getItem(){},setItem(){}},location:{protocol:'https:'}}
 vm.runInNewContext(script,{window:w,document:doc})
 assert.equal(frames.length,0)
 listeners['merqa:consent']({detail:{granted:true}})
 assert.equal(frames.length,1)
 listeners.message({source:child,origin:'null',data:'merqa-tag-ready'})
 listeners['merqa:analytics']({detail:{event:'begin_checkout',cart:{currency:'USD',currency_decimals:2,total:2900,items:[{id:675,quantity:1}],email:'secret@example.test'},key:'private'}})
 assert.equal(sent.at(-1).event,'begin_checkout')
 assert.equal(sent.at(-1).ecommerce.value,29)
 assert.equal(sent.at(-1).ecommerce.items[0].item_id,'675')
 const mapped={id:675,quantity:1,feed_ids:{google:'gla_675',meta:'SKU_675'}}
 listeners['merqa:analytics']({detail:{event:'add_to_cart',cart:{},added:[mapped]}})
 assert.equal(sent.at(-1).ecommerce.items[0].item_id,'gla_675')
 assert.doesNotMatch(JSON.stringify(sent),/secret|private/)
 listeners['merqa:consent']({detail:{granted:false}})
 assert.equal(frames.length,0)
})

test('receipt events require a confirmed order, deduplicate and survive a grant during the read',async()=>{
 const listeners={},sent=[],frames=[],b=browser()
 const rt=timeline('https://demo.example')
 let receipt,gate
 const child={postMessage:m=>sent.push(m)}
 const doc={cookie:'merqa_tracking=granted',addEventListener:(k,f)=>listeners[k]=f,
  querySelector:s=>s.includes('merqa-product-id') ? null : {},createElement:()=>({contentWindow:child,setAttribute(){},remove(){}}),body:{appendChild:f=>frames.push(f)}}
 const w={document:doc,addEventListener:(k,f)=>listeners[k]=f,location:new URL('https://demo.example/checkouts/thank-you/?key=private'),
  sessionStorage:storage(),indexedDB:b.idb,performance:rt.performance,PerformanceObserver:rt.PerformanceObserver,
  fetch:async(url)=>url.includes('receipt')?answerFor(rt,url,{body:receipt,gate}):{ok:false}}
 vm.runInNewContext(script,{window:w,document:doc,URL})
 const grant=()=>listeners.message({origin:'null',source:child,data:'merqa-tag-ready'})
 grant()
 const order={number:'M-123',currency:'USD',currency_decimals:2,totals:{total:1800},email:'secret@example.test',status:'pending',created_at:new Date().toISOString()}
 const read=async(path='/api/storefront/v1/orders/receipt')=>{await w.fetch(path);await settle()}
 receipt={data:{state:'verify_email'}}
 await read()
 receipt={data:{state:'order',order}}
 await read()
 order.status='on-hold'
 await read()
 order.status='processing'
 await read('/api/storefront/v1/orders/7/receipt-copy')
 assert.equal(sent.length,0)
 let release
 gate=new Promise(r=>release=r)
 const inFlight=read()
 gate=undefined
 w.MerqaGoogleConsent(false)
 w.MerqaGoogleConsent(true)
 grant()
 release()
 await inFlight
 await read()
 await read()
 assert.deepEqual(JSON.parse(JSON.stringify(sent)),[{event:'purchase',ecommerce:{currency:'USD',value:18,transaction_id:'M-123'}}])
 assert.deepEqual(w.sessionStorage.keys(),[])
})

test('a storefront without a configured tag does not install the adapter',()=>{
 const doc={cookie:'merqa_tracking=granted',querySelector:()=>null}
 const w={}
 vm.runInNewContext(script,{document:doc,window:w})
 assert.equal(w.MerqaGoogleConsent,undefined)
})

test('a required receipt without the consent bootstrap never reads the former grant', () => {
 const doc = {
  querySelector:s => s.includes('merqa-consent') ? {content:'required'} : {},
  get cookie(){throw Error('optional cookie read')},
 }
 const w={MerqaAnalyticsConsent:true}
 vm.runInNewContext(script,{window:w,document:doc})
 assert.equal(w.MerqaGoogleConsent,undefined)
})

test('receipt then grant sends the purchase once after the grant', async () => {
 const b = browser(), t = tab(b)
 await t.read(paid())
 assert.equal(t.frames.length, 0)
 assert.deepEqual(b.posted, [])
 nothingStored(b, t)
 t.choose(true, true)
 assert.equal(t.frames.length, 1)
 await settle()
 assert.deepEqual(b.posted, [], 'nothing before the container is ready')
 t.ready()
 await settle()
 assert.deepEqual(purchases(b).map(p => p.message), [{event: 'purchase', ecommerce: {currency: 'EUR', value: 49.9, transaction_id: 'DE-42'}}])
 assert.doesNotMatch(JSON.stringify(b.posted), /ada|private|Ada/)
 t.ready(); await t.read(paid()); await settle()
 assert.equal(purchases(b).length, 1)
})

test('grant then receipt sends the purchase once', async () => {
 const b = browser(), shop = tab(b)
 shop.choose(true, true)
 const t = tab(b)
 assert.equal(t.frames.length, 1)
 t.ready()
 await t.read(paid())
 assert.equal(purchases(b).length, 1)
 assert.equal(b.marker('DE-42'), true)
})

test('two tabs of one browser send one purchase', async () => {
 const b = browser(), first = tab(b, {name: 'first'}), second = tab(b, {name: 'second'})
 await first.read(paid()); await second.read(paid())
 second.choose(true, true)
 await settle()
 assert.equal(first.frames.length, 1, 'the other tab follows the grant')
 first.ready(); second.ready()
 await settle()
 assert.equal(purchases(b).length, 1)
 // A third tab opened from the confirmation email afterwards.
 const third = tab(b, {name: 'third'}); third.ready(); await third.read(paid())
 assert.equal(purchases(b).length, 1)
})

test('a reload does not send the purchase again', async () => {
 const b = browser(), t = tab(b)
 t.choose(true, true); t.ready(); await t.read(paid())
 assert.equal(purchases(b).length, 1)
 const reloaded = tab(b, {session: t.session})
 reloaded.ready(); await reloaded.read(paid())
 const fresh = tab(b) // same browser, a new tab session
 fresh.ready(); await fresh.read(paid())
 assert.equal(purchases(b).length, 1)
})

test('withdrawal then grant never resends on the same page', async () => {
 const b = browser(), t = tab(b), other = tab(b, {name: 'other'})
 await t.read(paid())
 t.choose(true, true); t.ready(); await settle()
 assert.equal(purchases(b).length, 1)
 // Another tab shows the receipt too and finds the order already sent.
 other.ready(); await other.read(paid())
 assert.equal(purchases(b).length, 1)
 t.choose(true, false); await settle()
 assert.equal(t.frame(), undefined)
 assert.equal(other.frame(), undefined)
 assert.equal(b.databases.has('merqa_gtm_purchases'), false, 'withdrawal erases the marker')
 t.choose(true, true); await settle(); t.ready(); other.ready(); await settle()
 assert.equal(purchases(b).length, 1)
 // After a reload the erased marker no longer protects this fresh order (analytics.md).
 const reloaded = tab(b, {session: t.session})
 reloaded.ready(); await reloaded.read(paid())
 assert.equal(purchases(b).length, 2)
})

test('a receipt opened a day later sends nothing', async () => {
 const b = browser(), t = tab(b)
 t.choose(true, true); t.ready()
 await t.read(paid('DE-7', new Date(Date.now() - 25 * hour)))
 const unreadable = paid('DE-8'); unreadable.data.order.created_at = ''
 await t.read(unreadable)
 await t.read(paid('DE-9', new Date(Date.now() - 2 * hour)), {now: Date.now() + 23 * hour})
 assert.deepEqual(purchases(b), [])
 // The page shows a fresh order and the grant comes after the deadline passed.
 const late = tab(b, {name: 'late'})
 await late.read(paid('DE-10', new Date(Date.now() - 2 * hour)), {now: Date.now() + 22 * hour - 1000})
 vm.runInContext('{ const now = Date.now; Date.now = () => now() + 2000 }', late.ctx)
 late.choose(true, true); late.ready(); await settle()
 assert.deepEqual(purchases(b), [])
})

test('one grant alone sends nothing and stores nothing', async () => {
 for (const [analytics, marketing] of [[true, false], [false, true], [false, false]]) {
  const b = browser(), t = tab(b)
  await t.read(paid())
  t.choose(analytics, marketing); t.ready(); await settle()
  await t.read(paid())
  assert.equal(t.frames.length, 0)
  assert.deepEqual(b.posted, [])
  nothingStored(b, t)
 }
})

test('a browser without IndexedDB sends no purchase', async () => {
 const b = browser()
 b.idb.open = () => { throw Error('storage blocked') }
 const t = tab(b)
 t.choose(true, true); t.ready(); await t.read(paid())
 assert.deepEqual(purchases(b), [])
})

test('a read that finished before the adapter ran is seen', async () => {
 // An inline theme script reads the receipt while the page is still parsing.
 const b = browser(), t = tab(b, {defer: true})
 await t.read(paid())
 t.load(); await settle()
 assert.deepEqual(b.posted, [])
 nothingStored(b, t)
 t.choose(true, true); t.ready(); await settle()
 assert.deepEqual(purchases(b).map(p => p.message.ecommerce.transaction_id), ['DE-42'])
 // Granted earlier, and a read still in flight when the adapter ran.
 const granted = browser(); tab(granted).choose(true, true)
 const late = tab(granted, {defer: true})
 let release
 const reading = late.read(paid('DE-43'), {gate: new Promise(r => release = r)})
 late.load(); late.ready(); release(); await reading; await settle()
 assert.deepEqual(purchases(granted).map(p => p.message.ecommerce.transaction_id), ['DE-43'])
})

test('an XMLHttpRequest read is seen', async () => {
 const b = browser(), t = tab(b)
 await t.xhr(paid())
 assert.deepEqual(b.posted, [])
 nothingStored(b, t)
 t.choose(true, true); t.ready(); await settle()
 assert.equal(purchases(b).length, 1)
})

test('the older receipt address is seen and the latest answer decides', async () => {
 const b = browser(), t = tab(b)
 await t.read(paid(), {}, '/api/storefront/v1/orders/77/receipt')
 t.choose(true, true); t.ready(); await settle()
 // The order is the answer's number, not the id in the address.
 assert.deepEqual(purchases(b).map(p => p.message.ecommerce.transaction_id), ['DE-42'])
 const other = browser(), page = tab(other)
 await page.read(paid('DE-50'))
 await page.read({data: {state: 'verify_email'}})
 page.choose(true, true); page.ready(); await settle()
 assert.deepEqual(purchases(other), [])
 // Two reads overlap: the answer that arrives last is the one the page shows.
 for (const [last, want] of [['paid', ['DE-61']], ['unpaid', []]]) {
  const b2 = browser(), p2 = tab(b2)
  let releasePaid, releaseUnpaid
  const paidRead = p2.read(paid('DE-61'), {gate: new Promise(r => releasePaid = r)})
  const unpaid = paid('DE-61'); unpaid.data.order.status = 'pending'
  const unpaidRead = p2.read(unpaid, {gate: new Promise(r => releaseUnpaid = r)})
  await settle()
  if (last === 'paid') { releaseUnpaid(); await settle(); releasePaid() } else { releasePaid(); await settle(); releaseUnpaid() }
  await Promise.all([paidRead, unpaidRead])
  p2.choose(true, true); p2.ready(); await settle()
  assert.deepEqual(purchases(b2).map(p => p.message.ecommerce.transaction_id), want, last + ' last')
 }
})
