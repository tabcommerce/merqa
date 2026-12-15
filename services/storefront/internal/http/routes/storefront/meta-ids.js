// Loaded as part of the first-party runtime on live pages. The script address contains only the enablement bit.
;(function(w, doc) {
  const src = (typeof runtimeScript === 'undefined' ? doc.currentScript : runtimeScript)?.src
  const enabled = !!src && new URL(src).searchParams.get('meta') === '1'
  const cookie = name => {
    const values = (doc.cookie || '').split(';').map(s => s.trim()).filter(s => s.startsWith(name + '='))
    return values.length === 1 ? values[0].slice(name.length + 1) : ''
  }
  function write(name, value, age) {
    doc.cookie = name + '=' + value + '; Max-Age=' + age + '; Path=/; SameSite=Lax' + (w.location.protocol === 'https:' ? '; Secure' : '')
  }
  function apply(granted) {
    if (w.MerqaConsent && (!enabled || !w.MerqaConsent.get().marketing)) return
    if (!enabled || !granted || (!w.MerqaConsent && cookie('merqa_tracking') !== 'granted')) {
      for (const name of ['_fbp','_fbc']) if (cookie(name)) write(name, '', 0)
      return
    }
    const prefix = 'fb.1.' + Date.now() + '.'
    if (!/^fb\.1\.\d{13}\.\d{1,20}$/.test(cookie('_fbp') || '')) {
      write('_fbp', prefix + w.crypto.getRandomValues(new Uint32Array(1))[0], 7776000)
    }
    const click = new URL(w.location.href).searchParams.get('fbclid')
    if (click && /^[A-Za-z0-9_-]{1,500}$/.test(click) && cookie('_fbc')?.split('.').slice(3).join('.') !== click) {
      write('_fbc', prefix + click, 7776000)
    }
  }
  if (w.MerqaAnalyticsConsent === false && cookie('merqa_tracking') === 'granted') {
    write('merqa_tracking', 'denied', 31536000)
  }
  if (enabled && w.MerqaConsent && !w.navigator?.webdriver) {
    w.MerqaFunnel = (name,cart,lines) => {
      if (!w.MerqaConsent.get().marketing || !Array.isArray(lines) || !lines.length || lines.length>64) return
      const input={name,ids:lines.map(l=>String(l.feed_ids?.meta ?? l.item_id ?? l.id)),quantities:lines.map(l=>l.quantity)}
      let minor=cart.total
      if (name==='AddToCart') {
        if (!w.crypto?.randomUUID) return
        input.action=w.crypto.randomUUID()
        minor=lines.reduce((sum,line)=>{
          const item=cart.items.find(i=>i.key===line.key)
          return sum+(item ? Math.round(item.subtotal*line.quantity/item.quantity) : NaN)
        },0)
      }
      if (Number.isSafeInteger(minor) && minor>=0 && /^[A-Z]{3}$/.test(cart.currency) && Number.isInteger(cart.currency_decimals) && cart.currency_decimals>=0 && cart.currency_decimals<=6) {
        input.value=minor/10**cart.currency_decimals
        input.currency=cart.currency
      }
      const market=doc.querySelector('meta[name="merqa-consent"]')?.dataset?.market || ''
      void w.fetch('/__merqa/v?funnel=1&market='+encodeURIComponent(market),{method:'POST',keepalive:true,credentials:'same-origin',body:JSON.stringify(input)}).catch(()=>{})
    }
    doc.addEventListener('merqa:analytics',e=>{
      const {event,cart}=e.detail || {}
      if(event==='begin_checkout' && cart) w.MerqaFunnel('InitiateCheckout',cart,cart.items?.filter(i=>!i.is_gift))
    })
  }
  w.MerqaMetaConsent = apply
  if (w.MerqaConsent) {
    doc.addEventListener('merqa:consent-change',()=>apply(w.MerqaConsent.get().marketing))
    apply(w.MerqaConsent.get().marketing)
  } else apply(cookie('merqa_tracking') === 'granted')
})(window,document)
