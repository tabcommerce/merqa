// Synchronous first-party bootstrap. Shared HTML contains only public market configuration.
;(function (w, doc) {
  if (w.MerqaConsent) return
  const {get,gpc,cookies,config,store,secure,key,age,mode}=merqaConsentReader(w,doc)
  function write(name,value,seconds) {
    try { doc.cookie = name+'='+value+'; Max-Age='+seconds+'; Path=/; SameSite=Lax'+(secure?'; Secure':'') }
    catch (_) { /* A required market without a readable choice stays closed. */ }
  }
  function count(event) {
    const market=config?.dataset?.market || ''
    if (!store || typeof w.fetch !== 'function') return
    void w.fetch('/__merqa/consent-count?event='+event+'&market='+encodeURIComponent(market),{method:'POST',credentials:'same-origin',keepalive:true,referrerPolicy:'no-referrer'}).catch(()=>{})
  }
  // The record is written here so that a choice takes effect at once, and the server then stores the same
  // record again (as it does on every page, with this script): browsers cut the life of a cookie a script
  // wrote, down to seven days, and an opt-out must not lapse that soon. One request at a time, and a
  // late answer never replaces a newer choice.
  let newest, keeping = false
  function record(value,tracking) {
    write(key,value,age)
    // Older adapters understand only a combined grant. Never broaden a partial choice.
    write('merqa_tracking',tracking,age)
    newest=[value,tracking]
    if (!keeping && typeof w.fetch === 'function') { keeping=true; keep() }
  }
  function keep() {
    const sent=newest
    const settle=()=>{
      if (cookies(key)[0]!==newest[0]) { write(key,newest[0],age); write('merqa_tracking',newest[1],age) }
      // Only a newer choice needs a second request. Retrying cannot make a blocked cookie writable.
      if (sent!==newest && cookies(key)[0]===newest[0]) return keep()
      keeping=false
    }
    let request
    try { request=w.fetch('/__merqa/consent-keep?market='+encodeURIComponent(config?.dataset?.market || ''),{method:'POST',credentials:'same-origin',keepalive:true,referrerPolicy:'no-referrer'}) } catch (_) { keeping=false; return }
    Promise.resolve(request).then(()=>settle(),()=>{ keeping=false })
  }
  const emit = () => doc.dispatchEvent(new CustomEvent('merqa:consent-change',{detail:get()}))
  function erasePurposeData(a,m) {
    if (!a) {
      for (const k of ['merqa_visit','merqa_attribution','merqa-market-preference-until']) { try { w.localStorage?.removeItem(k) } catch (_) {} }
      try { w.sessionStorage?.removeItem('merqa_cart_counts') } catch (_) {}
      write('merqa_attribution','',0)
    }
    if (!m) {
      for (const k of ['_fbp','_fbc']) write(k,'',0)
      try { w.localStorage?.removeItem('merqa:recent') } catch (_) {}
    }
    // The Google tag purchase markers (analytics.md); sessionStorage held them before.
    if (!a || !m) { try { w.indexedDB?.deleteDatabase('merqa_gtm_purchases') } catch (_) {} }
    for (const [storageName,prefix,remove] of [['sessionStorage','merqa_gtm_purchase_',!a || !m],['localStorage','merqa-popup:',!m]]) {
      if (!remove) continue
      try {
        const storage=w[storageName]
        for (let i=storage.length-1;i>=0;i--) {
          const key=storage.key(i)
          if (key?.startsWith(prefix)) storage.removeItem(key)
        }
      } catch (_) {}
    }
  }
  let channel
  if (typeof w.BroadcastChannel==='function' && store) {
    try {
      channel=new w.BroadcastChannel('merqa-consent-'+store)
      channel.onmessage=()=>emit()
    } catch (_) {}
  }
  const pendingKey = 'merqa-consent-withdraw-'+store
  function retryWithdrawal() {
    if (typeof w.fetch !== 'function') return
    void w.fetch('/__merqa/consent-withdraw',{method:'POST',credentials:'same-origin',keepalive:true,referrerPolicy:'no-referrer'}).then(response=>{
      if (response.ok) { try { w.sessionStorage?.removeItem(pendingKey) } catch (_) {} }
    }).catch(()=>{})
  }
  function withdrawRecovery() {
    try { w.sessionStorage?.setItem(pendingKey,'1') } catch (_) {}
    retryWithdrawal()
  }
  function resumeWithdrawal() {
    try { if (w.sessionStorage?.getItem(pendingKey)==='1') retryWithdrawal() } catch (_) {}
  }
  w.addEventListener?.('online',resumeWithdrawal)
  // The order credential arrives in the checkout response. Handle a withdrawal
  // made while that request was in flight, after the browser processes its cookies.
  if (typeof w.fetch === 'function') {
    const fetch = w.fetch
    w.fetch = function(input,options) {
      const result = fetch.apply(this,arguments)
      if ((options?.method || input?.method || '').toUpperCase() !== 'POST') return result
      let url
      try { url = new URL(typeof input==='string' ? input : input.url || input.href,w.location.href) } catch (_) { return result }
      if (url.origin===w.location.origin && (url.pathname==='/api/storefront/v1/checkout' || url.pathname==='/__merqa/v' && url.searchParams.has('funnel')) && get().marketing) {
        result.then(response=>{ if (response.ok && !get().marketing) withdrawRecovery() }).catch(()=>{})
      }
      return result
    }
  }
  function set(choice) {
    if (!store || typeof choice?.analytics !== 'boolean' || typeof choice?.marketing !== 'boolean') return
    const a = choice.analytics && !gpc(), m = choice.marketing && !gpc()
    record(['v1',store,Number(a)+''+Number(m),Math.floor(Date.now()/1000)].join('.'),a && m ? 'granted':'denied')
    try { w.localStorage?.removeItem('merqa-privacy') } catch (_) {}
    erasePurposeData(a,m)
    if (!m) withdrawRecovery()
    channel?.postMessage('changed')
    count(a || m ? 'accepted' : 'rejected')
    emit()
  }
  // Construct the full dialog only when it will be shown. The same small
  // control works on Base and on the independent checkout and account shells.
  function loadControls() {
    const host=doc.querySelector('[data-merqa-consent-controls]')
    if (!host) return
    host.dataset.open='true'
    if (host.dataset.loaded) return
    host.dataset.loaded='true'
    const script=doc.createElement('script')
    script.src='/__merqa/consent-controls.js'
    script.onerror=()=>{ delete host.dataset.loaded }
    doc.head.appendChild(script)
  }
  doc.addEventListener('DOMContentLoaded',()=>{
    const host=doc.querySelector('[data-merqa-consent-controls]')
    if (!host) return
    const button=doc.createElement('button')
    button.type='button'
    // The theme's consent.settings as the shell passes it, else the default theme's in its languages (consent.test.mjs keeps them equal).
    const label={de:'Datenschutzeinstellungen',fr:'Paramètres de confidentialité',es:'Configuración de privacidad',ar:'إعدادات الخصوصية',ja:'プライバシー設定',nl:'Privacyinstellingen',pl:'Ustawienia prywatności',it:'Impostazioni privacy',pt:'Definições de privacidade',sv:'Integritetsinställningar',da:'Indstillinger for privatliv',nb:'Personverninnstillinger',fi:'Yksityisyysasetukset',cs:'Nastavení soukromí'}
    let own=''
    try { own=JSON.parse(host.dataset.words||'{}')?.settings || '' } catch (_) { own='' }
    button.textContent=(typeof own==='string' && own.trim()) || label[String(doc.documentElement.lang||'').slice(0,2).toLowerCase().replace(/^n[no]$/,'nb')]||'Privacy settings'
    button.addEventListener('click',()=>open())
    // The checkout pages place the button in their footer's policy row and style it there; the panel stays in the host.
    const entry=doc.querySelector('[data-merqa-consent-entry]')
    if (!entry) {
      Object.assign(button.style,{background:'none',border:'0',padding:'12px 16px',color:'inherit',font:'inherit',fontSize:'13px',textDecoration:'underline',cursor:'pointer'})
      host.style.textAlign='center'
    }
    ;(entry||host).appendChild(button)
    if (mode==='required' && !get().decided) loadControls()
  },{once:true})
  doc.addEventListener('merqa:consent-open',loadControls)
  const open = () => doc.dispatchEvent(new CustomEvent('merqa:consent-open'))
  w.MerqaConsent = Object.freeze({get,set,open,shown:()=>count('shown')})
  resumeWithdrawal()
  if (doc.currentScript?.src && !get().marketing) {
    const bootstrap = new URL(doc.currentScript.src)
    if (bootstrap.pathname === '/__merqa/consent.js' && bootstrap.searchParams.has('view')) {
      erasePurposeData(get().analytics, false)
      withdrawRecovery()
    }
  }
  if (store && gpc() && !cookies(key).some(v=>v.startsWith('v1.'+store+'.00.'))) {
    record(['v1',store,'00',Math.floor(Date.now()/1000)].join('.'),'denied')
    erasePurposeData(false,false)
    withdrawRecovery()
  }
  doc.addEventListener('merqa:consent', e => set({analytics:e.detail?.granted===true,marketing:e.detail?.granted===true}))
})(window, document)
