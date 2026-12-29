// The payment engine shared by the platform checkout page and the <merqa-payment> element
// (packages/contracts/checkout-takeover.md): everything after a submit — next actions, PayPal
// approval, polling, recovery — and the element's submit. Each surface draws its own UI through
// the `surface` it passes.
import * as M from '../model'
import type { Details } from '../model'
import type { T } from '../strings'
import type { Answer, Api, Checkout, FieldError, Order, Outcome } from '../types'
import type { Providers } from './providers'
import { shopperSentence } from './sentences'

/**
 * Set from a submit until its outcome is known: a reload (after 3DS or a lost answer) asks where
 * the payment stands instead of offering a new one. 'away' also records that the shopper left for
 * the provider's page (a Stripe redirect such as iDEAL or Klarna), where they may cancel. A bank app
 * often opens the return in a new tab, which has its own session storage: 'away' is also kept in
 * `shared` (localStorage) for TRIP_LIFETIME, so that tab asks the server too. The marker only makes
 * the page ask; what it shows comes from the answer. The editor's preview keeps it in memory only.
 */
export const TRIP_LIFETIME = 2 * 60 * 60 * 1000

export function pendingMarker(key: string, preview: boolean, storage: Storage | null, shared?: Storage | null, now: () => number = () => Date.now()) {
  let memory = ''
  const store = preview ? null : storage
  const across = preview ? null : shared || null
  const tripped = () => {
    if (!across) return false
    try {
      const at = Number((across.getItem(key) || '').replace(/^away:/, ''))
      return Number.isFinite(at) && at > 0 && now() - at < TRIP_LIFETIME
    } catch { return false }
  }
  const read = () => {
    let own = memory
    if (store) { try { own = store.getItem(key) || '' } catch { own = memory } }
    return own || (tripped() ? 'away' : '')
  }
  return {
    get(): boolean { const v = read(); return v === '1' || v === 'away' },
    away(): boolean { return read() === 'away' },
    set(on: boolean | 'away') {
      memory = on === 'away' ? 'away' : on ? '1' : ''
      if (across) { try { if (on === 'away') across.setItem(key, 'away:' + now()); else across.removeItem(key) } catch { /* private mode */ } }
      if (!store) return
      try { if (memory) store.setItem(key, memory); else store.removeItem(key) } catch { /* private mode */ }
    },
  }
}
export type Pending = ReturnType<typeof pendingMarker>

/** A way forward offered with a message: a button that runs something, or a link. */
export type Action = { text: string; run?: () => void; href?: string }

export type Surface = {
  busy(on: boolean): void
  say(message: string, kind?: 'error' | 'info', action?: Action): void
  fields(list: FieldError[], message: string): void
  done(order: Order): void
  /** Reads the checkout again; true when the page itself then said what changed (a dropped pickup point). */
  refresh(message?: string): Promise<void | boolean> | void | boolean
  empty(): void
  choose(component: string): void
  retry(): void
  /** The acknowledgements changed: clear every box and say so beside them (else the message area says it). */
  terms?(message: string): void
  /** The store refused the pickup point: open the picker (else the message area says it). */
  pickup?(reason?: 'again' | 'tax_area'): void
}

export type Ops = { complete(): Promise<Answer>; resume?(): Promise<Answer>; status(): Promise<Answer>; pollOutcome(data: any): Outcome }

export function flow({ t, components, ops, pending, surface, cartURL, navigate, reload, wait, now, later }: {
  t: T; components: Providers; ops: Ops; pending: Pick<Pending, 'get' | 'set'> & Partial<Pick<Pending, 'away'>>; surface: Surface; cartURL: string
  navigate?: (url: string) => void; reload?: () => void; wait?: (ms: number) => Promise<void>
  now?: () => number; later?: (run: () => void, ms: number) => unknown
}) {
  const go = navigate || ((url: string) => window.location.assign(url))
  const again = reload || (() => window.location.reload())
  const sleep = wait || ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)))
  const clock = now || (() => Date.now())
  const schedule = later || ((run: () => void, ms: number) => setTimeout(run, ms))
  const cartLink = (): Action => ({ text: t('back_to_cart'), href: cartURL })
  // The method's own words for a one-time code the store says Stripe refused (BLIK: get a new code), said at its field too.
  const ownFailure = () => Object.values(components).map((component) => component.failure?.()).find(Boolean)
  // After a reload: a code may be waiting on the banking app, so a failed order is asked why.
  const awaitingCode = () => Object.values(components).some((component) => component.awaitingCode?.())
  // A result (paid, or the store says it failed): no code waits on a banking app any more.
  const settleAll = () => { for (const component of Object.values(components)) component.settled?.() }
  const tryAgain = (): Action => ({ text: t('retry'), run: () => { surface.say(''); surface.retry() } })
  let polling = false
  let cooling = 0

  // Payment protection's wait: the form stays usable (an early submit is refused again, never charged). The
  // message changes at most once a minute so it is not re-announced every second, then says the wait is over.
  function cooldown(seconds: number) {
    const run = ++cooling
    const until = clock() + seconds * 1000
    const tick = () => {
      if (run !== cooling) return
      const left = Math.ceil((until - clock()) / 1000)
      if (left <= 0) return surface.say(t('cooldown_over'), 'info')
      surface.say(t('cooldown', { time: left >= 60 ? Math.ceil(left / 60) + ' min' : left + ' s' }), 'error')
      schedule(tick, left > 60 ? (left - 60 * Math.floor((left - 1) / 60)) * 1000 : left * 1000)
    }
    tick()
  }

  function done(order: Order) {
    settleAll()
    pending.set(false)
    // The order-received page (a theme template) shows the order; the surface's confirmation is the fallback.
    const url = M.receivedURL(order)
    if (url) return go(url)
    return surface.done(order)
  }

  async function handle(outcome: Outcome, submitted = false): Promise<void> {
    switch (outcome.kind) {
      case 'done': return done(outcome.order)
      case 'redirect':
        pending.set('away')
        return go(outcome.url)
      case 'resume':
        surface.busy(true)
        return surface.say(t('processing'), 'info', { text: t('resume_payment'), run: () => void handle({ kind: 'action', action: outcome.action }) })
      case 'action': {
        if (outcome.action.provider === 'paypal') {
          const url = M.paypalApprovalURL(outcome.action)
          if (submitted && url) return go(url)
          surface.choose('paypal')
          pending.set(false); surface.busy(false)
          return surface.say(t('paypal_cancelled'), 'info')
        }
        // The provider's component finishes the step (e.g. 3DS), then the Bridge settles with the provider.
        const component = components[outcome.action.provider]
        if (!component || !component.handleNextAction) return poll()
        try {
          await component.handleNextAction(outcome.action)
        } catch {
          // Completion decides whether authentication failed or can be resumed.
        }
        // The Bridge has the verdict even when the step errored: it may be paid already (a webhook
        // won the race) or failed (the shopper cancelled), and the order must learn either way.
        const res = await (ops.resume || ops.complete)()
        return handle(M.afterAction(M.outcome(res.status, res.body)))
      }
      case 'poll': return poll()
      case 'approve': return approve(outcome.seconds)
      case 'fields':
        pending.set(false); surface.busy(false)
        return surface.fields(outcome.fields.map((f) => (f.message ? f : { ...f, message: t(f.key || 'fix_fields') })), outcome.message || t('fix_fields'))
      case 'refresh': {
        pending.set(false)
        const explained = await surface.refresh(outcome.message)
        surface.busy(false)
        if (explained === true) return
        return surface.say(outcome.message || t('updated'), 'error', cartLink())
      }
      case 'cart':
        pending.set(false); surface.busy(false)
        return surface.say(outcome.message || t('load_failed'), 'error', cartLink())
      case 'reload':
        // The payment component holds the old configuration: only a full page load replaces it.
        pending.set(false); surface.busy(false)
        return surface.say(outcome.message || t('settings_changed'), 'error', { text: t('reload_checkout'), run: again })
      case 'empty': return surface.empty()
      case 'unpayable':
        // Worded by code in the shopper's language; no retry, which could not succeed (only the store can help).
        pending.set(false); surface.busy(false)
        return surface.say(t('pickup_unpayable'), 'error')
      case 'terms':
        // Nothing was placed: read the current texts, then ask for every box again.
        pending.set(false)
        await surface.refresh()
        surface.busy(false)
        return surface.terms ? surface.terms(t('terms_updated')) : surface.say(t('terms_updated'), 'info')
      case 'pickup':
        // Nothing was placed: read the checkout again, then the shopper chooses the point again.
        pending.set(false)
        await surface.refresh()
        surface.busy(false)
        return surface.pickup ? surface.pickup(outcome.reason) : surface.say(t(outcome.reason === 'tax_area' ? 'pickup_tax_area' : 'pickup_again'), 'error')
      case 'unpaid': {
        // Nothing was paid and the form stays usable. A shopper back from the provider's page cancelled
        // or was refused there (Stripe reports both alike): no error, and no reason that blames them.
        const away = pending.away ? pending.away() : false
        pending.set(false); surface.busy(false)
        const own = outcome.code ? ownFailure() : undefined
        settleAll()
        if (own) return surface.say(own, 'error', tryAgain())
        if (outcome.message && !away) return surface.say(shopperSentence(outcome.message, t), 'error', { text: t('retry'), run: () => { surface.say(''); surface.retry() } })
        return surface.say(t('payment_retry'), 'info')
      }
      case 'cooldown':
        pending.set(false); surface.busy(false)
        return cooldown(outcome.seconds)
      default: {
        pending.set(false); surface.busy(false)
        const own = outcome.kind === 'retry' && outcome.code ? ownFailure() : undefined
        if (outcome.kind === 'retry' && outcome.declined) settleAll()
        return surface.say(own || ('message' in outcome && outcome.message && shopperSentence(outcome.message, t)) || t('network'), 'error', tryAgain())
      }
    }
  }

  // BLIK (checkout-takeover.md): the shopper approves in the banking app while the page asks where the payment stands.
  // Only the store's answer decides; past the provider's time and a margin the status check stays one press away.
  async function approve(seconds: number): Promise<void> {
    if (polling) return
    polling = true; surface.busy(true); pending.set(true)
    surface.say(t('blik_approve'), 'info')
    try {
      const deadline = clock() + (seconds + 30) * 1000
      while (clock() < deadline) {
        await sleep(3000)
        const next = await M.checkPayment(ops.status, ops.complete, ops.pollOutcome, true)
        if (next.kind === 'done') return done(next.order)
        if (next.kind === 'unpaid') return handle(next)
        if (next.kind === 'action' || next.kind === 'resume' || next.kind === 'redirect' || next.kind === 'retry') { polling = false; return handle(next) }
      }
      surface.say(t('still_processing'), 'info', { text: t('check_status'), run: () => void poll() })
    } finally { polling = false }
  }

  // After checkout_in_progress or a lost answer: ask, never resubmit.
  async function poll(): Promise<void> {
    if (polling) return
    // Keeps a marker already set ('away' says the shopper went to the provider's page).
    polling = true; surface.busy(true); if (!pending.get()) pending.set(true)
    surface.say(t('processing'), 'info')
    try {
      let resume = ops.resume
      const deadline = Date.now() + 60000
      while (Date.now() < deadline) {
        const next = await M.checkPayment(ops.status, ops.complete, ops.pollOutcome, awaitingCode(), resume)
        resume = undefined
        if (next.kind === 'done') return done(next.order)
        if (next.kind === 'redirect') {
          // The server says the bank page is still waiting for the shopper (they came back without finishing).
          // Nothing is charged until they finish there: the form is usable again (Bridge retires the old bank
          // attempt when they pay another way, or shows the order paid if the bank won) and the bank page stays one press away.
          const url = next.url
          pending.set(false); surface.busy(false)
          return surface.say(t('bank_unfinished'), 'info', { text: t('bank_return'), run: () => { pending.set('away'); go(url) } })
        }
        if (next.kind === 'action' || next.kind === 'resume' || next.kind === 'retry' || next.kind === 'unpaid') return handle(next)
        if (next.kind === 'cooldown') return handle(next)
        if (next.kind === 'approve') { polling = false; return approve(next.seconds) }
        await sleep(2000)
      }
      // Keep submit locked. Only the status query can be retried while the result is unknown.
      surface.say(t('still_processing'), 'info', { text: t('check_status'), run: () => void poll() })
    } finally { polling = false }
  }

  return { handle, poll, done }
}

/**
 * A theme's checkout pays through the element: save the shopper's addresses so Woo prices what they
 * see, stop if the total moved from the one shown, collect the payment data, then place the order
 * with that total. collect(billing) may throw (the card is incomplete); sending() runs just before
 * the order request (set the pending marker there).
 */
export async function submitOrder({ api, shown, shownLabel, details, method, collect, sending, acknowledged }: {
  api: Api; shown: number; shownLabel?: string; details: Details | null; method: string
  collect?: ((billing: Record<string, string>) => Promise<{ key: string; value: string }[]>) | null; sending?: () => void
  /** The proofs of the boxes the element drew and the shopper checked; absent when the theme draws them (its details carry them). */
  acknowledged?: string[]
}): Promise<{ kind: 'unsaved'; res: Answer } | { kind: 'moved'; checkout: Checkout } | { kind: 'unaccepted'; checkout: Checkout; missing: string[] } | { kind: 'sent'; res: Answer; checkout: Checkout }> {
  const d = details || {}
  const addresses: Record<string, unknown> = {}
  if (d.billing_address) addresses.billing_address = d.billing_address
  if (d.shipping_address) addresses.shipping_address = d.shipping_address
  const saved = Object.keys(addresses).length ? await api('PUT', 'checkout/customer', addresses) : await api('GET', 'checkout')
  if (saved.status !== 200 || !saved.body || !saved.body.data) return { kind: 'unsaved', res: saved }
  const checkout = saved.body.data as Checkout
  if (M.moved({ total: shown, label: shownLabel }, checkout)) return { kind: 'moved', checkout }
  // Required boxes of the checkout as it is now, before any payment data (a wallet sheet opens in collect()).
  let own = details
  if (acknowledged) {
    const missing = (checkout.acknowledgements || []).filter((b) => b.required && !acknowledged.includes(b.proof)).map((b) => b.id)
    if (missing.length) return { kind: 'unaccepted', checkout, missing }
    own = { ...(details || {}), accepted_acknowledgements: M.acceptedProofs(checkout.acknowledgements, acknowledged) }
  }
  const draft = M.submitBody(checkout, own, method, [])
  const data = collect ? await collect(draft.billing_address as Record<string, string>) : []
  const body = M.submitBody(checkout, own, method, data)
  if (sending) sending()
  const res = await api('POST', 'checkout', body)
  return { kind: 'sent', res, checkout }
}
