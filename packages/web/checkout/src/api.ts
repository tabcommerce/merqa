// The Storefront checkout API for one page: its market and language on every call. Placing or paying an
// order takes no challenge (edge.md): a check at the pay button costs paid orders. Only while the store is
// under attack does the Bridge ask for one (payment_challenge_required): the same submit is then sent once
// more with a proof from the challenge client loaded on the page.
import { transport } from './model'
import type { Answer, Api } from './types'

/**
 * The checkout page draws a pickup point picker, so every call it makes says so (pickup-points.md "Clients"):
 * the store computes pickup rates only for such calls, and a submit without it is refused.
 */
export const pageApi = (config: { market?: string; locale_code?: string; preview?: unknown }) => makeApi({ ...config, capabilities: 'pickup_points' })

export const purchaseApi = (config: { market?: string; locale_code?: string; preview?: unknown }) =>
  makeApi(config, /^account\/purchase-contracts\/(?:checkout|[^/]+\/(?:card|payment|retry))$/)

export function makeApi({ market, locale_code, preview, capabilities }: { market?: string; locale_code?: string; preview?: unknown; capabilities?: string },
  submits = /^(checkout(?:\/payment\/resume)?|orders\/pay|orders\/\d+\/pay)$/): Api {
  const q = new URLSearchParams()
  if (market) q.set('market', market)
  if (locale_code) q.set('locale', locale_code)
  const suffix = q.toString()
  const send = transport({ preview, fetch: (...args) => fetch(...args) })
  const base: Record<string, string> = capabilities ? { 'Content-Type': 'application/json', 'X-Merqa-Checkout-Capabilities': capabilities } : { 'Content-Type': 'application/json' }
  return async (method, path, body): Promise<Answer> => {
    try {
      const joined = suffix ? path + (path.includes('?') ? '&' : '?') + suffix : path
      const answer = await send(method, joined, body, base)
      if (method !== 'POST' || !submits.test(path) || answer.status !== 403 || answer.body?.error?.code !== 'payment_challenge_required') return answer
      const client = window as { MerqaChallenge?: { take: (action: 'payment') => Promise<string> }; MerqaTurnstile?: () => Promise<string> }
      const headers: Record<string, string> = { ...base }
      try {
        if (client.MerqaChallenge) headers['X-Merqa-PoW-Proof'] = await client.MerqaChallenge.take('payment')
        else if (client.MerqaTurnstile) headers['X-Merqa-Turnstile-Token'] = await client.MerqaTurnstile()
        else return answer
      } catch { return answer }
      return await send(method, joined, body, headers)
    } catch {
      return { status: 0, body: null }
    }
  }
}

/** The key the pending marker lives under: one per checkout address and market, and per order and instalment on the pay page. */
export function pendingKey(market?: string, locale_code?: string, order?: string, part?: string) {
  const q = new URLSearchParams()
  if (market) q.set('market', market)
  if (locale_code) q.set('locale', locale_code)
  const s = q.toString()
  return 'merqa:payment:' + window.location.pathname + ':' + (s ? '?' + s : '') + (order ? '#' + order + (part ? ':' + part : '') : '')
}

export const sessionStore = (): Storage | null => { try { return window.sessionStorage } catch { return null } }

/** Storage every tab of this store shares: where a bank app's new tab finds the trip marker (payment/engine.ts). */
export const sharedStore = (): Storage | null => { try { return window.localStorage } catch { return null } }
