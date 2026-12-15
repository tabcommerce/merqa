(() => {
  const pending = new Map()
  const base = '/__merqa/challenge/'
  const actions = new Set(['account_code', 'sign_in', 'email_code', 'email_change', 'form', 'payment'])
  // Older Safari has no AbortSignal.timeout.
  const timeoutSignal = (ms) => {
    if (typeof AbortSignal.timeout === 'function') return AbortSignal.timeout(ms)
    const controller = new AbortController()
    setTimeout(() => controller.abort(), ms)
    return controller.signal
  }

  async function solve(action) {
    const response = await fetch(base + action, { method: 'POST', credentials: 'same-origin', cache: 'no-store', signal: timeoutSignal(12000) })
    if (!response.ok) throw new Error('Could not request security verification.')
    const challenge = await response.json()
    const serverDate = Date.parse(response.headers.get('Date') || '')
    const rawTtl = Number.isFinite(serverDate) && Number.isFinite(challenge.expires_at) ? (challenge.expires_at * 1000 - serverDate) : 120000
    const ttlMs = Math.min(300000, Math.max(5000, rawTtl))
    const expiration = Date.now() + ttlMs
    const worker = new Worker(base + 'worker.js')
    try {
      const counter = await new Promise((resolve, reject) => {
        const fail = () => reject(new Error('Could not complete security verification.'))
        worker.onerror = fail
        worker.onmessage = ({ data }) => Number.isInteger(data.counter) ? resolve(data.counter) : fail()
        worker.postMessage({ ...challenge, expires_at: Math.floor(expiration / 1000) })
      })
      return { proof: `${challenge.token}:${counter}`, expiration }
    } finally {
      worker.terminate()
    }
  }

  function prewarm(action) {
    if (!actions.has(action) || pending.has(action)) return
    const task = solve(action).catch(() => null)
    pending.set(action, task)
    // A proof is usable briefly even when the shopper never submits the form.
    setTimeout(() => { if (pending.get(action) === task) pending.delete(action) }, 60000)
  }

  async function take(action) {
    if (!actions.has(action)) throw new Error('Unknown verification action.')
    const task = pending.get(action)
    pending.delete(action)
    const prepared = task && await task
    if (prepared && prepared.expiration > Date.now() + 1000) return prepared.proof
    return (await solve(action)).proof
  }

  window.MerqaChallenge = { prewarm, take }
  const action = document.currentScript?.dataset.action
  // A signed-in shopper never needs a sign-in proof: start the work when an address is being typed
  // on the sign-in view (.merqa-ac-auth), not in the email fields of a signed-in profile or address.
  if (action === 'account') {
    document.addEventListener('focusin', (event) => {
      const target = event.target
      if (target?.matches?.('input[type="email"], input[autocomplete="email"]') && target.closest?.('.merqa-ac-auth')) prewarm('account_code')
    })
  }
  if (action === 'form') prewarm('form')
})()
