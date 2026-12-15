// Geography is a suggestion only. The server never puts visitor country in cached HTML.
;(() => {
  const allowed = () => globalThis.MerqaConsent ? globalThis.MerqaConsent.get().analytics : document.querySelector?.('meta[name="merqa-consent"]')?.content !== 'required'
  let activePanel
  let requested = false
  async function recommend() {
    if (!allowed()) { activePanel?.remove(); return }
    if (requested) return
    requested = true
    const key = 'merqa-market-preference-until'
    try { if (Number(localStorage.getItem(key)) > Date.now()) return } catch (_) { /* Storage is optional. */ }
    if (/^(?:\/(?!(?:pages|blogs|products|collections)\/)[^/]+){0,2}\/(?:checkouts?|cart|account)(?:\/|$)/.test(location.pathname)) return
    // No recommendation is asked again a day later, a failure (server or network) an hour later.
    const quiet = (ms) => { if (!allowed()) return; try { localStorage.setItem(key, String(Date.now() + ms)) } catch (_) {} }
    try {
      const response = await fetch('/api/storefront/v1/markets/recommendation', {method:'POST', credentials:'same-origin', headers:{'Content-Type':'application/json'}, body:JSON.stringify({path:location.pathname})})
      if (!response.ok) return quiet(3600000)
      const {data} = await response.json()
      if (!allowed()) return
      if (!data || !data.url || !data.market) return quiet(86400000)
      const target = new URL(data.url, location.origin)
      if (target.protocol !== 'https:' && target.origin !== location.origin) return
      const panel = document.createElement('aside')
      panel.setAttribute('aria-label', 'Market recommendation')
      panel.style.cssText = 'position:fixed;inset:auto 16px 16px;max-width:440px;margin-left:auto;padding:20px;background:#fff;color:#202020;border:1px solid #ddd;border-radius:12px;box-shadow:0 4px 20px #0002;z-index:1000;font:14px/1.5 system-ui'
      const message = document.createElement('p')
      message.textContent = `Shopping from ${data.name}? Visit this market to shop in ${data.currency}.`
      message.style.margin = '0 0 12px'
      const accept = document.createElement('a')
      accept.href = target.href
      accept.textContent = `Visit ${data.name}`
      accept.style.cssText = 'display:inline-block;margin-right:20px;color:#005bd3;text-decoration:underline'
      const dismiss = document.createElement('button')
      dismiss.type = 'button'
      dismiss.textContent = 'Stay here'
      dismiss.style.cssText = 'background:none;border:0;font:inherit;color:inherit;cursor:pointer;padding:6px'
      const remember = () => { quiet(30*86400000); panel.remove() }
      accept.addEventListener('click', remember)
      dismiss.addEventListener('click', remember)
      panel.append(message, accept, dismiss)
      activePanel = panel
      document.body.append(panel)
    } catch (_) { quiet(3600000) /* A recommendation must never prevent shopping. */ }
  }
  document.addEventListener?.('merqa:consent-change',recommend)
  recommend()
})()
