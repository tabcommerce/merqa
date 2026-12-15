// Shared purpose reader for the private bootstrap and the public runtime loader.
function merqaConsentReader(w,doc) {
  const config = doc.querySelector('meta[name="merqa-consent"]')
  const mode = config?.content === 'legacy' ? 'legacy' : 'required'
  const store = config?.dataset?.store || ''
  const secure = w.location.protocol === 'https:'
  const key = secure ? '__Host-merqa_consent' : 'merqa_consent'
  // A market that asks keeps a choice 180 days from the decision. One that does not ask keeps it (an opt-out
  // above all) for as long as the browser allows, about 400 days, and the server renews it on every visit.
  const age = (mode === 'required' ? 180 : 400) * 86400
  function cookies(name) {
    try { return String(doc.cookie || '').split(';').map(s=>s.trim()).filter(s=>s.startsWith(name+'=')).map(s=>s.slice(name.length+1)) }
    catch (_) { return [] }
  }
  // Global Privacy Control: a veto where the market asks; elsewhere an opt-out of marketing until the shopper chooses here.
  const signal = () => w.navigator?.globalPrivacyControl === true || w.__merqaGPC === true
  const gpc = () => mode === 'required' && signal()
  // The one readable choice of this store, as [flags, raw cookie value]; undefined when there is none.
  function stored(values) {
    const [version,scope,bits,stamp,...extra] = String(values[0]).split('.')
    const now = Date.now()/1000
    if (values.length !== 1 || extra.length || version !== 'v1' || !store || scope !== store || !/^[01]{2}$/.test(bits) || !/^\d+$/.test(stamp) || +stamp <= 0 || +stamp > now+300) return
    if (mode === 'required' && +stamp <= now-180*86400) return
    return [bits,values[0]]
  }
  function get() {
    const off = {mode,decided:false,analytics:false,marketing:false}
    if (gpc()) return {...off,decided:true}
    const values = cookies(key)
    if (values.length) {
      const choice = stored(values)
      if (!choice) return off
      return {mode,decided:true,analytics:choice[0][0]==='1',marketing:choice[0][1]==='1'}
    }
    const old = cookies('merqa_tracking')
    if (old.length > 1 || old[0] === 'denied' || w.MerqaAnalyticsConsent === false) return {...off,decided:true}
    if (mode === 'required') return off
    // A market that does not ask: allowed until the shopper opts out.
    const grant = old[0] === 'granted'
    return {mode,decided:grant,analytics:true,marketing:grant || !signal()}
  }
  return {get,gpc,cookies,config,store,secure,key,age,mode}
}
