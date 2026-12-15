// Only this trusted adapter runs in the storefront. Merchant tags run in an opaque-origin frame.
;(function (w, doc) {
  if (w.MerqaGoogleConsent || !doc.querySelector('meta[name="merqa-tag-enabled"]')) return
  if (!w.MerqaConsent && doc.querySelector('meta[name="merqa-consent"]')?.content === 'required') return
  let frame = null
  let ready = false
  let pending = []
  let onReady = () => {}
  function deliver(message) {
    if (!frame || !ready || (w.MerqaConsent && !allowed())) return
    // The sandbox deliberately has no targetable origin. Only its current WindowProxy receives events.
    frame.contentWindow.postMessage(message, '*')
  }
  function send(event, ecommerce) {
    if (!frame || (w.MerqaConsent && !allowed())) return
    const message = {event, ecommerce}
    if (ready) deliver(message)
    else if (pending.length < 100) pending.push(message)
  }
  function allowed() {
    const s = w.MerqaConsent?.get()
    return s?.analytics === true && s?.marketing === true
  }
  function consent(granted) {
    if (granted !== true || (w.MerqaConsent && !allowed())) {
      frame?.remove()
      frame = null
      ready = false
      pending = []
      return
    }
    if (frame || !doc.body) return
    frame = doc.createElement('iframe')
    frame.hidden = true
    frame.title = 'Google Tag Manager'
    frame.referrerPolicy = 'no-referrer'
    frame.setAttribute('sandbox', 'allow-scripts')
    const market = doc.querySelector('meta[name="merqa-consent"]')?.dataset?.market
    frame.src = '/__merqa/google-tag-frame'+(market?'?market='+encodeURIComponent(market):'')
    doc.body.appendChild(frame)
    const product = doc.querySelector('meta[name="merqa-product-id"]')
    const id = product?.dataset?.google || product?.content
    if (id) send('view_item', {items:[{item_id:id}]})
  }
  w.MerqaGoogleConsent = consent
  w.addEventListener('message', e => {
    if (!frame || e.source !== frame.contentWindow || e.origin !== 'null' || e.data !== 'merqa-tag-ready' || ready) return
    ready = true
    pending.forEach(deliver)
    pending = []
    onReady()
  })
  if (w.MerqaConsent) doc.addEventListener('merqa:consent-change',()=>consent(allowed()))
  else doc.addEventListener('merqa:consent', e => consent(e.detail?.granted === true))
  function amounts(data, total) {
    const digits = data.currency_decimals
    if (!/^[A-Z]{3}$/.test(data.currency) || !Number.isInteger(digits) || digits < 0 || digits > 6 || !Number.isSafeInteger(total) || total < 0) return null
    return {currency:data.currency, value:total / (10 ** digits)}
  }
  function items(lines) {
    return (Array.isArray(lines) ? lines : []).slice(0,200).flatMap(line => {
      const id = String(line?.feed_ids?.google ?? line?.item_id ?? line?.id ?? '')
      return id && [...id].length <= 50 && Number.isSafeInteger(line.quantity) && line.quantity > 0 ? [{item_id:id, quantity:line.quantity}] : []
    })
  }
  doc.addEventListener('merqa:analytics', e => {
    if (!frame || (w.MerqaConsent && !allowed())) return
    const {event,cart,added} = e.detail || {}
    if (!cart) return
    if (event === 'begin_checkout') {
      const value = amounts(cart,cart.total)
      if (value) send(event,{...value,items:items(cart.items)})
    } else if (event === 'add_to_cart') {
      const addedItems = items(added)
      if (addedItems.length) send(event,{items:addedItems})
    }
  })
  /* receipt */
  if (w.MerqaConsent) { consent(allowed()); return }
  const preference = String(doc.cookie || '').split(';').map(s=>s.trim()).find(s=>s.startsWith('merqa_tracking='))
  consent(preference !== 'merqa_tracking=denied' && w.MerqaAnalyticsConsent !== false && (preference === 'merqa_tracking=granted' || w.MerqaAnalyticsConsent === true))
})(window, document)
