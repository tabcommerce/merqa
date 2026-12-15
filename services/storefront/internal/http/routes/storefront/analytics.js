// First-party aggregate counting and bounded source attribution. No third-party requests.
;(function () {
  'use strict'
  const w = window
  const doc = document
  // Always on (analytics.md "Always on"): Storefront loads this on live pages only;
  // the visitor's consent is the only switch.
  if (w.MerqaAnalytics) return
  const cookie = name => {
    const part = String(doc.cookie || '').split(';').map(s => s.trim()).find(s => s.startsWith(name + '='))
    return part ? part.slice(name.length + 1) : ''
  }
  const policy = w.MerqaConsent
  let allowed = policy ? policy.get().analytics : cookie('merqa_tracking') !== 'denied' && w.MerqaAnalyticsConsent !== false
  const canMeasure = () => allowed && (!policy || policy.get().analytics)
  let visits = null
  let scanDiscovery = () => {}
  const remember = (name, value, age) => { doc.cookie = name + '=' + value + '; Max-Age=' + age + '; Path=/; SameSite=Lax' + (w.location.protocol === 'https:' ? '; Secure' : '') }
  const clear = () => {
    try { w.sessionStorage.removeItem('merqa_cart_counts') } catch (_) {}
    for (const key of ['merqa_attribution', 'merqa_visit']) { try { w.localStorage.removeItem(key) } catch (_) {} }
    remember('merqa_attribution', '', 0)
  }
  w.MerqaAnalytics = { consent (granted) {
    if (policy) { policy.set({analytics:granted===true,marketing:granted===true}); return }
    const next = granted === true
    w.MerqaGoogleConsent?.(next)
    remember('merqa_tracking', granted === true ? 'granted' : 'denied', 31536000)
    w.MerqaMetaConsent?.(next)
    if (next === allowed) { if (!next) clear(); return }
    allowed = next
    clear()
    if (allowed) { visits = sessions(); attribution(); scanDiscovery() }
  } }
  if (policy) doc.addEventListener('merqa:consent-change', () => {
    const next = policy.get().analytics
    if (next === allowed) return
    allowed = next
    visits = null
    if (allowed) {visits = sessions(); attribution(); scanDiscovery()}
  })
  else doc.addEventListener('merqa:consent', e => w.MerqaAnalytics.consent(e && e.detail && e.detail.granted === true))
  const marketingStore = doc.querySelector?.('meta[name="merqa-marketing-events"]')
  const canMarket = () => Boolean(marketingStore && w.__merqaEmailSession === true && policy?.get().marketing && !w.navigator?.webdriver)
  let marketingEpoch = 0
  doc.addEventListener('merqa:consent-change', () => { marketingEpoch++ })
  let shopperRead
  const observe = async (topic, product) => {
    if (!canMarket() || !Number.isSafeInteger(product) || product <= 0) return
    const page = doc.querySelector('meta[name="merqa-consent"]')?.dataset
    if (!page?.market || !page.store) return
    const epoch = marketingEpoch
    try {
      shopperRead ??= w.fetch('/__merqa/consent.js?shopper=1', {
        credentials:'same-origin', referrer:w.location.origin + w.location.pathname, referrerPolicy:'same-origin',
      }).then(response => response.ok && response.json()).finally(() => { shopperRead = null })
      if (await shopperRead !== true || epoch !== marketingEpoch || !canMarket()) return
      void w.fetch('/__merqa/marketing?market=' + encodeURIComponent(page.market), {
        method:'POST', credentials:'same-origin', keepalive:true, referrer:w.location.origin + w.location.pathname,
        referrerPolicy:'same-origin', headers:{'Content-Type':'application/json'},
        body:JSON.stringify({topic, product}),
      }).catch(() => {})
    } catch (_) { /* Skip an unavailable observation. */ }
  }
  if (canMarket()) observe('product.viewed', Number(doc.querySelector('meta[name="merqa-product-id"]')?.content))
  // Sessions first: the attribution cookie names the session (cur).
  if (allowed) { visits = sessions(); attribution() } else if (!policy) clear()
  if ((w.navigator || {}).webdriver !== true) { watchCart(); watchCheckout(); watchDiscovery() }

  function watchDiscovery () {
    let lastSearch = ''
    const impressed = new WeakSet()
    const context = () => {
      const data = doc.body?.dataset || {}
      const params = new URLSearchParams()
      if (data.market) params.set('market', data.market)
      if (data.locale) params.set('locale', data.locale)
      return params.toString()
    }
    const send = (event) => {
      if (!canMeasure() || typeof w.fetch !== 'function' || typeof w.crypto?.randomUUID !== 'function') return false
      const query = context()
      void w.fetch('/api/storefront/v1/discovery/events' + (query ? '?' + query : ''), {
        method: 'POST', credentials: 'same-origin', keepalive: true,
        headers: {'Content-Type': 'application/json'}, body: JSON.stringify({id: w.crypto.randomUUID(), ...event}),
      }).catch(() => {})
      return true
    }
    const recommendation = (node, kind) => {
      const d = node?.dataset || {}, source = Number(d.discoverySource), target = Number(d.discoveryTarget)
      if (!Number.isSafeInteger(source) || source < 1 || !Number.isSafeInteger(target) || target < 1 || !['related','complementary'].includes(d.discoveryGroup)) return false
      return send({kind, source_id: source, target_id: target, group: d.discoveryGroup})
    }
    const observer = typeof w.IntersectionObserver === 'function' ? new w.IntersectionObserver(entries => {
      for (const entry of entries) {
        if (!entry.isIntersecting || entry.intersectionRatio < 0.5 || impressed.has(entry.target)) continue
        if (recommendation(entry.target, 'recommendation_impression')) { impressed.add(entry.target); observer.unobserve(entry.target) }
      }
    }, {threshold: 0.5}) : null
    scanDiscovery = () => {
      if (!canMeasure()) return
      for (const node of doc.querySelectorAll('[data-discovery-query]')) {
        const query = node.dataset?.discoveryQuery || '', key = context() + '|' + query
        if (query.length >= 2 && query.length <= 100 && key !== lastSearch && send({kind: 'search', query})) lastSearch = key
      }
      if (observer) for (const node of doc.querySelectorAll('[data-discovery-source]')) if (!impressed.has(node)) observer.observe(node)
    }
    doc.addEventListener('click', event => {
      const node = event.target?.closest?.('[data-discovery-source]')
      if (node && event.target?.closest?.('a[href]')) recommendation(node, 'recommendation_click')
    })
    doc.addEventListener('merqa:catalog:updated', scanDiscovery)
    if (doc.readyState === 'loading') doc.addEventListener('DOMContentLoaded', scanDiscovery)
    else scanDiscovery()
  }

  function attribution () {
    if (!canMeasure() || (w.navigator || {}).webdriver === true) return
    const now = Date.now(), windowMs = 30 * 86400000
    const valid = t => t && Number.isSafeInteger(t.t) && t.t > 0 && t.t <= now && now - t.t < windowMs && typeof t.p === 'string' && /^\/(?!\/)[^?#\r\n]{0,199}$/.test(t.p) && typeof t.r === 'string' && /^[a-zA-Z0-9.-]{0,253}$/.test(t.r) && ['us', 'um', 'uc'].every(k => typeof t[k] === 'string' && /^[a-zA-Z0-9_.~ -]{0,100}$/.test(t[k]))
    const safe = (s, n) => String(s || '').replace(/[^a-zA-Z0-9_.~ -]/g, '').slice(0, n)
    const host = String(w.location.hostname || '').toLowerCase()
    let r = '', internal = false
    try {
      r = new URL(doc.referrer).hostname.toLowerCase()
      const bare = host.replace(/^www\./, '')
      if (r === host || r === bare || r.endsWith('.' + bare)) { r = ''; internal = true }
    } catch (_) {}
    const q = new URLSearchParams(internal ? '' : (w.location.search || ''))
    const incoming = { t: now, p: String(w.location.pathname || '/').split(/[?#]/)[0].slice(0, 200), r,
      us: safe(q.get('utm_source'), 100), um: safe(q.get('utm_medium'), 100), uc: safe(q.get('utm_campaign'), 100) }
    try {
      let old = JSON.parse(w.localStorage.getItem('merqa_attribution') || 'null')
      if (!old || old.v !== 1) old = null
      const previous = old && valid(old.last) ? old.last : null
      // Internal navigation and refresh preserve the actual touch timestamp.
      const nav = w.performance?.getEntriesByType?.('navigation')?.[0]?.type
      const arrival = nav !== 'reload' && nav !== 'back_forward' && (incoming.r || incoming.us || incoming.um)
      const last = arrival || !previous ? incoming : previous
      const first = old && valid(old.first) && old.first.t <= last.t ? old.first : last
      if (!save({v: 1, first, last}, now)) clear()
    } catch (_) { remember('merqa_attribution', '', 0) }
  }

  // Writes the touches with cur, the current merqa_visit's start and landing
  // (analytics.md "Converted sessions"); without cur when that would not fit.
  function save (touches, now) {
    let visit = null
    try { visit = JSON.parse(w.localStorage.getItem('merqa_visit') || 'null') } catch (_) { visit = null }
    const cur = visit && typeof visit.s === 'number' && visit.d && typeof visit.d === 'object' ? Object.assign({ s: visit.s }, typeof visit.n === 'string' ? { n: visit.n } : {}, { d: visit.d }) : null
    for (const value of cur ? [Object.assign({}, touches, { cur }), touches] : [touches]) {
      const json = JSON.stringify(value), encoded = encodeURIComponent(json)
      if (encoded.length > 3800) continue
      w.localStorage.setItem('merqa_attribution', json)
      remember('merqa_attribution', encoded, Math.max(1, Math.floor((30 * 86400000 - (now - touches.last.t)) / 1000)))
      return true
    }
    return false
  }

  // A session opened after the page loaded: rename it in the cookie.
  function renamed () {
    try {
      const old = JSON.parse(w.localStorage.getItem('merqa_attribution') || 'null')
      if (old && old.v === 1 && old.first && old.last) save({v: 1, first: old.first, last: old.last}, Date.now())
    } catch (_) { /* attribution stays as it was */ }
  }

  // ----- First-party sessions -----
  // localStorage merqa_visit = {s, a, c, k, n, d}: session start, last activity,
  // the cart and checkout milestones already sent, a random per-session nonce
  // (GA4's session id; new each session, never in a beacon) and the landing
  // context. No session cookie or visitor identifier.
  function sessions () {
    const nav = w.navigator || {}
    if (nav.webdriver === true) return null
    const key = 'merqa_visit'
    const idle = 30 * 60 * 1000
    const send = beacon(w.fetch)
    const host = String(w.location.hostname || '').toLowerCase()
    const bare = host.replace(/^www\./, '')
    // The store host and its subdomains (checkout.<domain>) are one site.
    const internal = (h) => h === host || h === bare || h.endsWith('.' + bare)
    const referrer = () => {
      let h = ''
      try { h = doc.referrer ? new URL(doc.referrer).hostname.toLowerCase() : '' } catch (_) { h = '' }
      return h && !internal(h) ? h : ''
    }
    const landing = (r) => {
      let query = null
      try { query = new URLSearchParams(w.location.search || '') } catch (_) { query = null }
      const utm = (name) => String((query && query.get(name)) || '').slice(0, 100)
      return { p: String(w.location.pathname || '/').slice(0, 200), r, us: utm('utm_source'), um: utm('utm_medium'), uc: utm('utm_campaign') }
    }
    let kind = ''
    try {
      const entry = w.performance && typeof w.performance.getEntriesByType === 'function' ? w.performance.getEntriesByType('navigation')[0] : null
      kind = entry ? String(entry.type) : ''
    } catch (_) { kind = '' }
    const revisit = kind === 'reload' || kind === 'back_forward'

    let storage = null
    try { storage = w.localStorage; storage.getItem(key) } catch (_) { storage = null }
    const read = () => {
      try {
        const v = JSON.parse(storage.getItem(key) || 'null')
        return v && typeof v === 'object' && typeof v.s === 'number' && typeof v.a === 'number' && v.d && typeof v.d === 'object' ? v : null
      } catch (_) { return null }
    }
    const write = (v) => { try { storage.setItem(key, JSON.stringify(v)); return true } catch (_) { return false } }
    const live = (v, t) => Boolean(v) && t - v.a < idle && t >= v.s
    const open = (t, r) => ({ s: t, a: t, c: 0, k: 0, n: nonce(), d: landing(r) })

    const now = Date.now()
    let visit = storage ? read() : null
    if (storage) {
      if (live(visit, now)) {
        visit.a = now
        if (!write(visit)) storage = null
      } else {
        // Any load after 30 idle minutes starts a visit, a reload included.
        visit = open(now, referrer())
        if (write(visit)) send(Object.assign({ e: 's' }, visit.d))
        else storage = null
      }
    }
    if (!storage) {
      // No storage: only an external arrival counts, and no milestones.
      const r = referrer()
      if (!revisit && r) send(Object.assign({ e: 's' }, landing(r)))
      return { cart () {}, checkout () {} }
    }

    // A milestone outside a live session starts one first: the current path
    // as landing, no referrer.
    const milestone = (flag) => {
      if (!canMeasure()) return
      const t = Date.now()
      visit = read() // another tab may have sent it already
      if (!live(visit, t)) {
        visit = open(t, '')
        send(Object.assign({ e: 's' }, visit.d))
        write(visit)
        renamed()
      }
      if (!visit[flag]) {
        visit[flag] = 1
        send(Object.assign({ e: flag }, visit.d))
      }
      visit.a = t
      write(visit)
    }
    const api = {
      // Every cart change is activity; the session's first addition is its milestone.
      cart (added) {
        if (!canMeasure()) return
        if (added) return milestone('c')
        const t = Date.now()
        visit = read()
        if (live(visit, t)) {
          visit.a = t
          write(visit)
        }
      },
      checkout () { milestone('k') },
    }
    return api
  }

  function watchCheckout () {
    // Native checkout: the click or submit that leaves for checkout.<domain>,
    // or for the storefront's own checkout path (<prefix>/checkout), which
    // hands over to it. On the platform checkout the page's own start below
    // finds the milestone already sent.
    const checkoutHost = 'checkout.' + String(w.location.hostname || '').toLowerCase().replace(/^www\./, '')
    const leavesForCheckout = (raw) => {
      if (!raw) return false
      try {
        const u = new URL(raw, w.location.href)
        return u.hostname.toLowerCase() === checkoutHost || (u.origin === w.location.origin && /^(?:\/(?!(?:pages|blogs|products|collections)\/)[^/]+){0,2}\/checkout$/.test(u.pathname))
      } catch (_) { return false }
    }
    doc.addEventListener('click', (event) => {
      const target = event.target
      const link = target && typeof target.closest === 'function' ? target.closest('a[href]') : null
      if (link && link.getAttribute('aria-disabled') !== 'true' && leavesForCheckout(link.getAttribute('href'))) visits?.checkout()
    }, true)
    doc.addEventListener('submit', (event) => {
      const form = event.target
      if (form && typeof form.getAttribute === 'function' && leavesForCheckout(form.getAttribute('action'))) visits?.checkout()
    }, true)
    // The platform checkout page: checkout.js announces the checkout's start.
    doc.addEventListener('merqa:analytics', (event) => {
      if (event && event.detail && event.detail.event === 'begin_checkout') visits?.checkout()
    })
  }

  // A random session nonce: randomUUID, else 16 random bytes, else Math.random.
  function nonce () {
    const c = w.crypto
    try { if (c && typeof c.randomUUID === 'function') return c.randomUUID() } catch (_) { /* next */ }
    let bytes = null
    try { if (c && typeof c.getRandomValues === 'function') bytes = Array.from(c.getRandomValues(new Uint8Array(16))) } catch (_) { bytes = null }
    if (!bytes) bytes = Array.from({ length: 16 }, () => Math.floor(Math.random() * 256))
    return bytes.map((b) => (b < 16 ? '0' : '') + b.toString(16)).join('')
  }

  // sendBeacon to the store's own origin, else a keepalive fetch. Failures are ignored.
  function beacon (fetch) {
    return (body) => {
      if (!canMeasure()) return
      const market = doc.querySelector?.('meta[name="merqa-consent"]')?.dataset?.market
      const endpoint = '/__merqa/v' + (market ? '?market='+encodeURIComponent(market) : '')
      const data = JSON.stringify(body)
      const nav = w.navigator || {}
      try {
        const blob = typeof w.Blob === 'function' ? new w.Blob([data], { type: 'text/plain' }) : data
        if (typeof nav.sendBeacon === 'function' && nav.sendBeacon(endpoint, blob)) return
      } catch (_) { /* fall back to fetch */ }
      try {
        if (typeof fetch !== 'function') return
        const sent = fetch.call(w, endpoint, { method: 'POST', body: data, keepalive: true, credentials: 'same-origin', headers: { 'Content-Type': 'text/plain' } })
        if (sent && typeof sent.catch === 'function') sent.catch(() => {})
      } catch (_) { /* ignored */ }
    }
  }

  // ----- Cart answers -----
  // Same-origin Storefront API cart answers, whoever asked for them: the
  // quantity changes between the tab's last cart answer and this one.
  function lines (cart) {
    const out = {}
    for (const line of cart.items) {
      if (!line || line.is_gift || !line.key) continue
      const quantity = Number(line.quantity) || 0
      out[line.key] = { item_id: String(line.id), quantity, ...(line.feed_ids && {feed_ids:line.feed_ids}) }
    }
    return out
  }

  function watchCart () {
    const snapshotKey = 'merqa_cart_counts'
    const marketing = () => !!w.MerqaFunnel && !!policy?.get().marketing
    let marketingCart = null
    doc.addEventListener('merqa:consent-change',()=>{ if(!marketing()) marketingCart=null })
    const onCart = (cart, method, path, body, eligible) => {
      const report=eligible && marketing()
      if ((!canMeasure() && !report) || !cart || !Array.isArray(cart.items)) return
      const now = lines(cart)
      let before = null
      if (canMeasure()) {
        try { before = JSON.parse(w.sessionStorage.getItem(snapshotKey) || 'null') } catch (_) { before = null }
        try { w.sessionStorage.setItem(snapshotKey, JSON.stringify(now)) } catch (_) { /* no storage: adds still count */ }
      } else before = marketingCart
      if (report) marketingCart = now
      const added = []
      const removed = []
      if (method !== 'GET') {
        if (before && typeof before === 'object') {
          for (const key of new Set(Object.keys(before).concat(Object.keys(now)))) {
            const delta = ((now[key] && now[key].quantity) || 0) - ((before[key] && before[key].quantity) || 0)
            const line = now[key] || before[key]
            if (delta > 0) added.push(Object.assign({}, line, { key, quantity: delta }))
            if (delta < 0) removed.push(Object.assign({}, line, { quantity: -delta }))
          }
        } else if (method === 'POST' && /\/cart\/items$/.test(path) && body && typeof body.id !== 'undefined') {
          const match = Object.entries(now).find(([, line]) => line.item_id === String(body.id))
          if (match) added.push({ ...match[1], key: match[0], quantity: Number(body.quantity) || 1 })
        }
      }
      if (added.length && report) w.MerqaFunnel('AddToCart',cart,added)
      if (canMeasure() && added.length && w.MerqaGoogleConsent) doc.dispatchEvent(new CustomEvent('merqa:analytics', {detail:{event:'add_to_cart',cart,added}}))
      if (visits && (added.length || removed.length)) visits.cart(added.length > 0)
    }
    const fetch = w.fetch
    if (typeof fetch !== 'function') return
    w.fetch = function (input, init) {
      const answer = fetch.apply(this, arguments)
      let path = ''
      try {
        // A Request has url; a string or URL object stringifies to the address.
        const u = new URL(input && typeof input === 'object' && typeof input.url === 'string' ? input.url : String(input), w.location.href)
        if (u.origin === w.location.origin && /^\/api\/storefront\/v1\/cart(\/|$)/.test(u.pathname)) path = u.pathname
      } catch (_) { path = '' }
      const eligible = marketing()
      const marketAtStart = canMarket()
      const epoch = marketingEpoch
      if (!path || (!canMeasure() && !marketAtStart && !eligible)) return answer
      const method = String((init && init.method) || (input && input.method) || 'GET').toUpperCase()
      let body = null
      try { body = init && typeof init.body === 'string' ? JSON.parse(init.body) : null } catch (_) { body = null }
      return answer.then((response) => {
        if (response && response.ok && typeof response.clone === 'function') {
          response.clone().json().then((json) => {
            const cart = json?.data
            if (marketAtStart && epoch === marketingEpoch && method === 'POST' && /\/cart\/items$/.test(path)) {
              const id = Number(body?.id)
              if (cart?.items?.some(line => !line.is_gift && Number(line.id) === id)) observe('cart.added', id)
            }
            onCart(cart, method, path, body, eligible && epoch === marketingEpoch)
          }, () => {})
        }
        return response
      })
    }
  }

})()
