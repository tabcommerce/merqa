  // Receipt pages only: google_tag.go inserts this into the adapter served at /__merqa/google-tag.js
  // (analytics.md "Google tag purchase"). The receipt API, which releases the order only after its
  // normal customer/email verification, puts a paid fresh order's number, currency, total and age
  // in a Server-Timing entry. The browser keeps it in the page's resource timeline whichever
  // script read the receipt and whenever, so no hook races the theme. Before both grants the
  // order the page shows stays in page memory only.
  if (doc.querySelector('meta[name="merqa-receipt"]') && typeof w.PerformanceObserver === 'function') {
    const day = 864e5
    let shown = null, latest = -1
    const sent = new Set(), claiming = new Set()
    // One marker per order in this browser. IndexedDB runs overlapping write transactions one at
    // a time across tabs, so exactly one tab inserts it. true: inserted, false: already there,
    // null: no answer (no IndexedDB, aborted).
    const claim = id => new Promise(resolve => {
      let db
      const done = won => { try { db?.close() } catch (_) {} resolve(won) }
      try {
        const open = w.indexedDB.open('merqa_gtm_purchases')
        open.onupgradeneeded = () => open.result.createObjectStore('sent')
        open.onerror = () => done(null)
        open.onsuccess = () => {
          db = open.result
          db.onversionchange = () => db.close()
          try {
            const tx = db.transaction('sent', 'readwrite'), store = tx.objectStore('sent'), now = Date.now()
            let won = null
            store.openCursor().onsuccess = e => {
              const c = e.target.result
              if (!c) return
              if (!(c.value > now - 7 * day)) c.delete()
              c.continue()
            }
            const add = store.add(now, id)
            add.onsuccess = () => { won = true }
            add.onerror = e => { e.preventDefault(); won = false }
            tx.oncomplete = () => done(won)
            tx.onabort = () => done(null)
          } catch (_) { done(null) }
        }
      } catch (_) { done(null) }
    })
    const purchase = () => {
      const order = shown
      if (!order || !frame || !ready || (w.MerqaConsent && !allowed()) || Date.now() > order.until || sent.has(order.id) || claiming.has(order.id)) return
      claiming.add(order.id)
      const active = frame
      claim(order.id).then(won => {
        claiming.delete(order.id)
        // Sent from another page of this browser: this page never sends it, also after a withdrawal.
        if (won === false) sent.add(order.id)
        if (!won || frame !== active || !ready || (w.MerqaConsent && !allowed())) return
        sent.add(order.id)
        deliver({event:'purchase', ecommerce:order.ecommerce})
      })
    }
    onReady = purchase
    const receipt = /^\/api\/storefront\/v1\/orders\/(?:[1-9][0-9]*\/)?receipt$/
    // The receipt answer that arrived last is what the page shows; its entry names the order, never the URL.
    const observe = entries => {
      for (const e of entries) {
        let url
        try { url = new URL(e.name) } catch (_) { continue }
        if (url.origin !== w.location.origin || !receipt.test(url.pathname) || e.responseEnd < latest) continue
        latest = e.responseEnd
        shown = null
        const t = Array.from(e.serverTiming || []).find(s => s.name === 'merqa-purchase')
        const [id, currency, total, digits, encoded] = String(t?.description || '').split(' ')
        const value = t && /^\d+$/.test(total) && /^\d$/.test(digits) && amounts({currency, currency_decimals:+digits},+total)
        if (!value || !/^[A-Za-z0-9._-]{1,80}$/.test(id) || !(t.duration >= 0 && t.duration < day)) continue
        let products
        if (encoded) {
          try {
            const bytes = Uint8Array.from(atob(encoded.replace(/-/g,'+').replace(/_/g,'/')), c=>c.charCodeAt(0))
            products = items(JSON.parse(new TextDecoder().decode(bytes)))
          } catch (_) {}
        }
        shown = {id, ecommerce:{...value,transaction_id:id,...(products && {items:products})}, until:w.performance.timeOrigin + e.responseEnd + day - t.duration}
      }
      purchase()
    }
    try {
      new w.PerformanceObserver(list => observe(list.getEntries())).observe({entryTypes:['resource']})
      observe(w.performance.getEntriesByType('resource'))
    } catch (_) {}
  }
