// The platform checkout page's state and actions. Components render from these signals; every
// decision is in model.ts and every call goes through the checkout API in order (serial queue).
import { batch, computed, effect, signal, untracked } from '@preact/signals'

import { pageApi, pendingKey, sessionStore, sharedStore } from '../api'
import * as M from '../model'
import * as P from '../pickup'
import { flow as makeFlow, pendingMarker, type Action, type Surface } from '../payment/engine'
import { hosts as hostsOf, providers, type Providers } from '../payment/providers'
import { CHECKOUT_SHELL as SHELL, startLiveRefresh } from '../preview-refresh'
import { translator } from '../strings'
import type { Acknowledgement, Address, BlockTarget, Checkout, CheckoutForm, CompanyLocation, ContentBlock, Field, Order, PaymentMethod, PaymentPart } from '../types'
import { Mounted } from '../ui/PaymentMethods'

export type PayConfig = {
  key: string
  state: 'pay' | 'verify_email'
  failed?: boolean
  email?: string
  order?: any
  payment_methods?: PaymentMethod[]
  /** Mollie's methods for this order's total, currency and billing country. */
  mollie_methods?: unknown[]
  /** The agreements the order still asks for, as on the checkout; their proofs travel in payment_data. */
  acknowledgements?: Acknowledgement[]
  /** What is to pay now, in minor units, when it is not the order's total. */
  amount_due?: number
  /** The company instalment that amount is; absent for a whole order. */
  payment_part?: PaymentPart
}

export type PageConfig = {
  market?: string
  locale_code?: string
  locale?: string
  prefix?: string
  home_url: string
  cart_url: string
  preview?: (M.Preview & { scenario?: string }) | null
  /** Content blocks by target (checkout-layout.md). */
  blocks?: Partial<Record<BlockTarget, ContentBlock[]>>
  form: CheckoutForm
  strings?: Record<string, string>
  pay?: PayConfig
  newsletter?: boolean
  /** The page was requested with a customer session: Contact offers no "Sign in". */
  signed_in?: boolean
}

export type Group = 'billing_address' | 'shipping_address' | 'additional_fields'
// still: said by a background save while the shopper types elsewhere; it must not move the page.
export type Banner = { message: string; kind: 'error' | 'info'; action?: Action; still?: boolean } | null
const ADDRESS_KEYS = ['country', 'state', 'postcode', 'city', 'address_1']

/**
 * One package's pickup point picker, in page memory only: the place searched, the points found, the point marked
 * in the list, the post number typed, and what the store said. `open` shows the list while a point is chosen.
 */
export type Picker = {
  phase: 'idle' | 'loading' | 'results' | 'refused'
  refusal?: P.Refusal
  found?: P.Found
  postcode: string
  city: string
  searched?: string
  auto?: boolean
  marked: string
  number: string
  numberError: string
  closed: string[]
  pointError: string
  notice: string
  selecting: boolean
  open: boolean
  more: boolean
}
export const pickerId = (packageId: string) => 'merqa-co-pickup-' + packageId.replace(/[^a-z0-9_-]/gi, '_')
const EMAIL = /^(?=.{1,254}$)[^\s@]+@[^\s@]+\.[^\s@]+$/

/** A purchase that is not the cart (purchase/store.ts) prices and places itself: an edit here never writes the cart. */
export type Own = {
  /** Payment fields drawn in place of the page's own. */
  components?: Partial<Providers>
  /** Whether its price, delivery included, is known. */
  ready(): boolean
}

export function createStore(config: PageConfig, own?: Own) {
  const t = translator(config.strings, config.locale_code || config.locale)
  const form = M.localizeForm(config.form, t)
  const api = pageApi(config)
  const components = { ...providers(t), ...own?.components } as Providers
  const hosts = hostsOf(components)
  const mounted = new Mounted(components)
  const queue = M.serialQueue()
  const marker = pendingMarker(pendingKey(config.market, config.locale_code, config.pay?.order?.number, config.pay?.payment_part), Boolean(config.preview), sessionStore(), sharedStore())

  // Bumped when an editor preview takes new page config in place.
  const revision = signal(0)
  const view = signal<'loading' | 'form' | 'done' | 'empty' | 'failed' | 'pay'>('loading')
  const checkout = signal<Checkout | null>(null)
  const location = computed(() => checkout.value?.company_locations?.find(l=>l.id===checkout.value?.company_location_id))
  /** Why this market cannot sell the chosen location's catalog. The checkout is then only a preview of retail prices: nothing but another choice is sent. */
  const catalogProblem = computed(() => checkout.value?.problems?.find((p) => p.code === 'company_catalog_unavailable')?.message)
  const purchaseOrder = signal('')
  // Each destination owns what was typed for it in this checkout: '' is the personal order, else the location's id.
  type Destination = { shipping: Address; billing: Address; same: boolean }
  const typed = new Map<string, Destination>()
  /** The buyer's name and phone in an address; what a location filled in itself is the location's, not the buyer's. */
  const person = (a: Record<string, any> = {}, own: Address = {}) =>
    Object.fromEntries(['first_name', 'last_name', 'phone'].filter((k) => String(a[k] ?? '').trim() && a[k] !== own[k]).map((k) => [k, a[k]])) as Address
  const has = (a: Address | undefined) => String(a?.address_1 ?? '').trim()
  // A company order is accepted only for the signed-in buyer's own email: it is filled in, not left to a refusal.
  const buyerEmail = signal('')
  async function findBuyer() {
    if (!buyerEmail.value) buyerEmail.value = String((await api('GET', 'account')).body?.data?.customer?.email ?? '')
  }
  /**
   * The addresses to show on the way from one destination to another: the location's own, else what was typed for it,
   * never another destination's. The buyer's contact goes along; a different name on a kept billing address stays.
   */
  function destination(from: CompanyLocation | undefined, l: CompanyLocation | undefined, needsShipping: boolean): Destination {
    const kept = typed.get(l?.id ?? '')
    const own = (a?: Address): Address => ({ country: firstCountry('shipping'), ...(l && { company: l.company }), ...a })
    const shipping = !M.fixedDelivery(l) && kept ? kept.shipping : own(l?.address)
    const mine = M.fixedBilling(l) ? undefined : kept?.billing
    const now = values.value
    const payer = billingSame.value ? {} : person(now.billing_address, from?.billing_address ?? from?.address)
    const buyer = { ...person(typed.get('')?.shipping), ...payer, ...person(now.shipping_address, from?.address) }
    return {
      shipping: { ...shipping, ...buyer },
      billing: {
        ...(mine ? { ...buyer, ...mine, ...payer } : { ...(M.fixedBilling(l) ? own(l!.billing_address) : l ? shipping : { country: firstCountry('billing') }), ...buyer, ...payer }),
        email: (l ? buyerEmail.value : from && typed.get('')?.billing.email) || (now.billing_address.email ?? ''),
      },
      same: needsShipping && !M.fixedBilling(l) && (kept?.same ?? true),
    }
  }
  const show = (d: Destination) => batch(() => {
    values.value = { ...values.value, shipping_address: d.shipping, billing_address: d.billing }
    billingSame.value = d.same
  })
  const chooseCompany = (id: string) => queue.run(() => withUpdating(async () => {
    const c = checkout.value
    if (!c) return
    clearTimeout(addressTimer)
    const from = location.value
    const preview = Boolean(catalogProblem.value)
    if (id) await findBuyer()
    // A preview without items drew no form: nothing was typed.
    if (c.cart.items.length) typed.set(from?.id ?? '', { shipping: values.value.shipping_address, billing: values.value.billing_address, same: billingSame.value })
    const next = destination(from, c.company_locations?.find((l) => l.id === id), c.needs_shipping)
    const before = values.value.billing_address.email
    const res = await api('PUT', 'checkout/customer', { company_location_id: id, ...(preview ? null : { shipping_address: next.shipping, billing_address: next.same ? { ...next.shipping, email: next.billing.email } : next.billing }) })
    if (res.status !== 200 || !res.body?.data) {
      // The store no longer lets the buyer order for it: the choices are read again.
      if (res.status === 409) await reload()
      say(M.shownMessage(res.status, res.body) || t('network'), 'error', catalogProblem.value ? cartLink() : undefined)
      return
    }
    batch(() => {
      const answer = checkout.value = res.body!.data as Checkout
      const shown = destination(from, location.value, answer.needs_shipping)
      const typing = values.value.billing_address.email
      // The email may have been typed on while the store answered: it stays, not the one kept for the personal order.
      const email = id || typing === before ? shown.billing.email : typing
      // The store's own reading of the addresses comes first; its answer to a preview has none of the choice yet.
      const { shipping_address, billing_address } = preview ? {} as Checkout : answer
      show({ shipping: shipping_address ?? shown.shipping, billing: { ...(!shown.same && billing_address || shown.billing), email }, same: shown.same })
      purchaseOrder.value = ''
      errors.value = {}
      addressAccepted()
    })
    if (!preview) return
    say('')
    open()
    tell()
  }))
  /** A newer checkout. When the store took the location away or changed its address, the page follows it. */
  function take(next: Checkout) {
    const was = location.value
    checkout.value = next
    const now = location.value
    if (was && (now?.id !== was.id || (now.revision !== was.revision && (M.fixedDelivery(now) || M.fixedBilling(now))))) show(destination(was, now, next.needs_shipping))
  }
  /** Address lines the location decides; the contact stays the buyer's. */
  const locked = (group: Group, key: string) => key === 'email' ? Boolean(group === 'billing_address' && location.value && buyerEmail.value) : [...ADDRESS_KEYS, 'address_2'].includes(key)
    && (group === 'shipping_address' ? M.fixedDelivery(location.value) : group === 'billing_address' && M.fixedBilling(location.value))
  const doneOrder = signal<Order | null>(null)
  const values = signal<Record<Group, Record<string, any>>>({ billing_address: {}, shipping_address: {}, additional_fields: {} })
  const billingSame = signal(true)
  const payment = signal('')
  const busy = signal(false)
  const updating = signal(false)
  const banner = signal<Banner>(null)
  const errors = signal<Record<string, string>>({})
  const note = signal('')
  const noteOpen = signal(false)
  const news = signal(false)
  const coupon = { open: signal(false), text: signal(''), error: signal(''), busy: signal(false) }
  // The market's legal places (checkout-layout.md): the boxes the shopper checked (their proofs), the line above
  // the boxes after a stale submit, the line above the button after a change at the final refresh.
  const checked = signal<string[]>([])
  const termsNotice = signal('')
  const pressNotice = signal('')
  // Back from a bank page: the page asks the server and shows that it is checking until it answers.
  const checking = signal(false)
  // Pickup point pickers by package; when each package's point was last verified on this page (never stored).
  const pickers = signal<Record<string, Picker>>({})
  const verifiedAt: Record<string, number> = {}
  const announce = signal('')
  // Who answers completion and status: the cart's checkout, or an order on the pay page.
  const ops = {
    complete: () => api('POST', 'checkout/payment', {}), resume: () => api('POST', 'checkout/payment/resume', {}),
    status: () => api('GET', 'checkout/status'),
    pollOutcome: M.pollOutcome as (data: any) => any,
  }

  const money = (amount: number) => {
    const c = checkout.value!.cart
    return M.money(amount, c.currency, c.currency_decimals, config.locale)
  }

  // ----- Fields -----
  const firstCountry = (kind: 'shipping' | 'billing') => M.countries(form, kind)[0]?.code || ''
  const countryOf = (group: 'shipping_address' | 'billing_address') => values.value[group].country || firstCountry(group === 'shipping_address' ? 'shipping' : 'billing')
  const contactFields = form.fields.contact.filter((f) => !f.hidden)
  const orderFields = form.fields.order.filter((f) => !f.hidden)
  const addressFields = (group: 'shipping_address' | 'billing_address'): Field[] => M.addressFields(form, countryOf(group)).filter((f) => {
    if (f.key === 'email') return false
    return !M.waivesAddress(checkout.value, payment.value) || !['first_name', 'last_name', 'company', 'address_1', 'address_2', 'phone'].includes(f.key)
  })

  /** The inputs on screen now, as [group, field] pairs (contact email lives in billing). */
  function visibleFields(): [Group, Field][] {
    const c = checkout.value
    const out: [Group, Field][] = []
    for (const f of contactFields) out.push([f.key === 'email' ? 'billing_address' : 'additional_fields', f])
    if (c?.needs_shipping) for (const f of addressFields('shipping_address')) out.push(['shipping_address', f])
    if (!billingSame.value || !c?.needs_shipping) for (const f of addressFields('billing_address')) out.push(['billing_address', f])
    for (const f of orderFields) out.push(['additional_fields', f])
    return out
  }

  function dropError(id: string) {
    const rest = { ...errors.value }
    delete rest[id]
    errors.value = rest
  }
  function setField(group: Group, key: string, value: any) {
    const next = { ...values.value, [group]: { ...values.value[group], [key]: value } }
    if (key === 'country' && group !== 'additional_fields') next[group].state = M.carryState(form, value, next[group].state || '')
    values.value = next
    // A corrected field drops its error at once; the banner goes with the last one.
    const id = M.inputId(group, key)
    const country = group === 'shipping_address' && key === 'country' && M.shippingCountryState(t, form, String(value || ''))
    if (country || (errors.value[id] && (typeof value === 'boolean' ? value : String(value ?? '').trim()))) {
      dropError(id)
      if (country && country.unsupported) errors.value = { ...errors.value, [id]: country.error }
      if (!Object.keys(errors.value).length && banner.value?.kind === 'error') banner.value = null
    }
  }
  /** After a change the store must price (country, state, city, postcode, street): ask Woo. */
  function fieldChanged(group: Group, key: string) {
    if ((group === 'shipping_address' || group === 'billing_address') && ADDRESS_KEYS.includes(key)) scheduleAddressUpdate()
  }

  function addresses() {
    const shipping = checkout.value?.needs_shipping ? { ...values.value.shipping_address } : null
    const billing = billingSame.value && shipping ? { ...shipping } : { ...values.value.billing_address }
    billing.email = String(values.value.billing_address.email || '').trim()
    for (const a of [shipping, billing]) if (a) for (const k of Object.keys(a)) if (typeof a[k] === 'string') a[k] = a[k].trim()
    return { shipping: shipping as Address | null, billing: billing as Address }
  }

  // Shipping methods show once the delivery address has a street, city and postal code;
  // until then the totals leave shipping out and say so.
  const addressReady = computed(() => {
    if (own) return own.ready()
    const c = checkout.value
    if (!c || !c.needs_shipping) return true
    const s = values.value.shipping_address
    const postcode = addressFields('shipping_address').find((f) => f.key === 'postcode')
    return Boolean(String(s.address_1 || '').trim() && String(s.city || '').trim() && (!postcode || !postcode.required || String(s.postcode || '').trim()))
  })
  const selectedRates = () => (checkout.value?.shipping_packages || []).flatMap((p) => p.rates.filter((r) => r.selected))
  /** What the summary shows: the cart's numbers, without shipping (and its tax) until an address is in. */
  const totals = computed(() => M.shownTotals(checkout.value!.cart, selectedRates(), addressReady.value))
  const taxStatus = computed(() => M.taxStatus(t, checkout.value!))
  /** A card on company terms pays the deposit; every other order and method settles the whole total. */
  const part = computed<PaymentPart | undefined>(() => {
    const c = checkout.value
    return c?.company_deposit && c.payment_methods.includes('company_terms') && payment.value && payment.value !== 'company_terms' ? 'deposit' : undefined
  })
  /** What the chosen method takes now. */
  const due = computed(() => (part.value ? checkout.value!.company_deposit!.amount : checkout.value!.cart.total))
  const deposit = computed(() => {
    const c = checkout.value
    return c && M.depositQuote(t, c, addressReady.value && M.shippingChosen(c), config.locale || 'en', Boolean(part.value))
  })
  /** The final review before the button, when the market asks for it. */
  const review = computed(() => {
    const c = checkout.value
    return c && c.show_final_summary ? M.reviewLines(t, c, { ready: addressReady.value, locale: config.locale || 'en', card: Boolean(part.value) }) : null
  })
  // A newer checkout keeps only boxes it still offers with the same text and links (the same proof).
  effect(() => {
    const boxes = checkout.value?.acknowledgements
    const kept = M.keepChecked(checked.peek(), boxes)
    if (kept.length !== checked.peek().length) checked.value = kept
  })
  function toggleAcknowledgement(proof: string, on: boolean) {
    checked.value = on ? [...checked.value.filter((p) => p !== proof), proof] : checked.value.filter((p) => p !== proof)
    const box = checkout.value?.acknowledgements?.find((b) => b.proof === proof)
    const id = box ? M.acknowledgementId(box.id) : ''
    if (on && errors.value[id]) dropError(id)
  }
  const methods = computed(() => {
    const c=checkout.value
    if(!c)return []
    const buyer=location.value
    if(buyer&&c.payment_methods.includes('company_terms'))return M.companyMethods(t,form,c,buyer,hosts)
    return M.paymentMethods(form,c,hosts)
  })
  const marketShippingProblem = computed(() => M.marketShippingProblem(t, form, checkout.value))
  /** Nothing can be ordered here, whatever the form says. */
  const blocked = computed(() => Boolean(catalogProblem.value || marketShippingProblem.value))
  // The chosen method stays valid when the list changes.
  effect(() => {
    const list = methods.value
    if (!list.some((m) => m.id === payment.peek())) payment.value = list[0]?.id || ''
  })

  // ----- Messages -----
  const say = (message: string, kind: 'error' | 'info' = 'error', action?: Action, still = false) => { banner.value = message ? { message, kind, action, still } : null }
  const cartLink = (): Action => ({ text: t('back_to_cart'), href: config.cart_url })
  /** Field errors under their inputs; the banner only for what has no input here. Returns the banner text. */
  function showErrors(list: { id: string; message: string }[], focus = true) {
    const placed = M.placeErrors(list, billingSame.value, (id) => document.getElementById(id) != null)
    const next = placed.errors
    errors.value = next
    // Never clears another message (a submit clears the banner itself before asking).
    if (placed.banner) say(placed.banner, 'error', undefined, !focus)
    // Focus the first one once it is drawn (not while the shopper is still typing elsewhere).
    if (focus) requestAnimationFrame(() => {
      const first = Object.keys(next).map((id) => document.getElementById(id)).find(Boolean)
      if (first) { first.focus({ preventScroll: true }); first.scrollIntoView({ block: 'center', behavior: 'smooth' }) }
    })
    return placed.banner
  }

  // Checkout milestones for the optional first-party runtime (analytics.js).
  const track = (event: string, extra?: Record<string, unknown>) => {
    if (config.preview || config.pay || !checkout.value) return
    document.dispatchEvent(new CustomEvent('merqa:analytics', { detail: { event, cart: checkout.value.cart, ...extra } }))
  }

  // ----- Calls -----
  const withUpdating = async <T,>(work: () => Promise<T>) => { updating.value = true; try { return await work() } finally { updating.value = false } }

  let addressProblem = ''
  /** The address is accepted now: its old complaint goes. */
  function addressAccepted() {
    if (addressProblem && banner.peek()?.message === addressProblem) say('')
    addressProblem = ''
  }
  async function refreshAddress(submitting = false) {
    const { shipping, billing } = addresses()
    const body: Record<string, Address> = { billing_address: billing }
    if (shipping) body.shipping_address = shipping
    const res = await api('PUT', 'checkout/customer', body)
    if (res.status !== 200 || !res.body) {
      // Woo rejects an address (a 4-digit US ZIP) here, before any order: mark the fields it names.
      const outcome = M.outcome(res.status, res.body)
      if (outcome.kind === 'fields') {
        addressProblem = outcome.fields.length ? showErrors(outcome.fields, submitting) : outcome.message
        if (!outcome.fields.length) say(addressProblem, 'error', undefined, !submitting)
      } else say(M.shownMessage(res.status, res.body) || t('network'), 'error', undefined, !submitting)
      return false
    }
    take(res.body.data)
    // Points listed for the address as it was typed follow a new postcode or town (never a place the shopper searched).
    const place = typedPlace()
    for (const { packageId, rate } of P.selectedPickups(checkout.value!)) {
      const state = pickers.peek()[packageId]
      if (state?.auto && !rate.pickup!.point && state.phase !== 'loading' && state.searched !== place.postcode + '|' + place.city) void searchPoints(packageId, true)
    }
    addressAccepted()
    return true
  }
  let addressTimer: ReturnType<typeof setTimeout> | undefined
  function scheduleAddressUpdate(wait = 400) {
    clearTimeout(addressTimer)
    if (busy.value || config.preview || own) return
    addressTimer = setTimeout(() => void queue.run(async () => { if (checkout.value!.cart.items.length && !catalogProblem.value) await withUpdating(() => refreshAddress()) }), wait)
  }
  async function selectRate(packageID: string | number, rateID: string) {
    if (busy.value || config.preview || own) return
    await queue.run(() => withUpdating(async () => {
      shopperChose.add(String(packageID))
      const res = await api('PUT', 'checkout/shipping', { package_id: String(packageID), rate_id: rateID })
      if (res.status === 200 && res.body) {
        checkout.value = res.body.data
        const rate = checkout.value!.shipping_packages.flatMap((p) => p.rates).find((r) => r.rate_id === rateID)
        // A pickup option needs a point: the points near the typed address come at once, the shopper having chosen it.
        if (rate && P.isPickup(rate) && !rate.pickup!.point) queueMicrotask(() => void searchPoints(String(packageID), true))
        else if (rate) track('add_shipping_info', { shipping_tier: rate.name })
      } else say(M.shownMessage(res.status, res.body) || t('network'))
    }))
  }
  async function reload() {
    // The pay page keeps its error and retry; reading the (empty) cart would show "cart is empty".
    if (!M.refreshReadsCart(config)) return
    const res = await api('GET', 'checkout')
    if (res.status === 200 && res.body) {
      if (view.value === 'empty') {
        billingSame.value = true
        adopt(res.body.data)
        open()
      } else {
        take(res.body.data)
        if (isEmpty()) view.value = 'empty'
      }
    }
  }
  async function changeCoupon(method: 'POST' | 'DELETE', code: string) {
    if (busy.value || config.preview) return
    batch(() => { coupon.busy.value = true; coupon.error.value = '' })
    await queue.run(() => withUpdating(async () => {
      const res = await api(method, 'cart/coupons' + (method === 'DELETE' ? '/' + encodeURIComponent(code) : ''), method === 'POST' ? { code } : undefined)
      if (res.status !== 200 || !res.body) { coupon.error.value = M.couponError(t, res.status, code); return }
      await reload()
      coupon.text.value = ''
    }))
    coupon.busy.value = false
  }

  // ----- Pickup points (pickup-points.md "Shopper-facing Storefront API") -----
  const typedPlace = () => ({ postcode: String(values.value.shipping_address.postcode || '').trim(), city: String(values.value.shipping_address.city || '').trim() })
  const picker = (pkg: string): Picker => pickers.value[pkg] || { phase: 'idle', ...typedPlace(), marked: '', number: '', numberError: '', closed: [], pointError: '', notice: '', selecting: false, open: false, more: false }
  const setPicker = (pkg: string, patch: Partial<Picker>) => { pickers.value = { ...pickers.value, [pkg]: { ...picker(pkg), ...patch } } }
  const focusLater = (id: string) => requestAnimationFrame(() => { const el = document.getElementById(id); if (el) { el.focus({ preventScroll: true }); el.scrollIntoView({ block: 'center', behavior: 'smooth' }) } })
  const pickupRate = (pkg: string) => (checkout.value?.shipping_packages || []).find((p) => String(p.package_id) === pkg)?.rates.find((r) => r.selected && P.isPickup(r))
  const searches: Record<string, number> = {}
  const pause = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))
  // Packages whose pickup choice the shopper is changing right now: what the store answers then is theirs, not a loss.
  const shopperChose = new Set<string>()
  let previous: Checkout | null = null
  // Set when the page itself said what the store changed about a pickup choice (a reload after cart_changed).
  let explained = false
  // A point (or the pickup option) the store dropped by itself is said at the option, never left as a silent switch.
  effect(() => {
    const next = checkout.value
    const prev = previous
    previous = next
    if (!prev || !next || config.preview) return
    const lost = P.lostPickups(prev, next).filter((l) => !shopperChose.has(l.packageId))
    shopperChose.clear()
    if (lost.length) explained = true
    untracked(() => {
      for (const l of lost) {
        if (l.kind === 'option') { say(t('pickup_option_lost'), 'error'); focusLater('merqa-co-shipping'); continue }
        // Points near the one that was chosen: the shopper picks another in the same place.
        setPicker(l.packageId, { postcode: l.point.postcode, city: l.point.city, open: true, notice: t('pickup_point_lost') })
        void searchPoints(l.packageId)
        focusLater(pickerId(l.packageId))
      }
    })
  })
  /** The option vanished (the cart changed): read the checkout again and say so; the other options stay. */
  async function pickupGone() {
    await queue.run(() => withUpdating(() => reload()))
    say(t('pickup_gone'), 'error')
  }

  /** Points near a place: the one typed in the search, else the shopper's address; only postcode and town are sent. */
  async function searchPoints(pkg: string, auto = false) {
    const rate = pickupRate(pkg)
    if (!rate || config.preview) return
    const place = auto ? typedPlace() : { postcode: picker(pkg).postcode, city: picker(pkg).city }
    const run = (searches[pkg] = (searches[pkg] || 0) + 1)
    const keep = errors.value[pickerId(pkg)] ? { ...errors.value } : null
    if (keep) { delete keep[pickerId(pkg)]; errors.value = keep }
    setPicker(pkg, { phase: 'loading', ...place, auto, searched: place.postcode + '|' + place.city, marked: '', numberError: '', pointError: '', more: false, refusal: undefined })
    announce.value = t('pickup_loading')
    const a = P.answer(await P.retryLimited(() => api('GET', P.searchPath(rate.rate_id, place.postcode, place.city)), pause))
    if (run !== searches[pkg] || pickupRate(pkg)?.rate_id !== rate.rate_id) return
    if (a.kind === 'gone') { setPicker(pkg, { phase: 'idle' }); return void pickupGone() }
    if (a.kind !== 'ok') {
      setPicker(pkg, { phase: 'refused', refusal: a.kind })
      announce.value = P.refusalText(t, a.kind)
      if (a.kind === 'not_found') focusLater(pickerId(pkg) + '-postcode')
      return
    }
    const found = a.data as P.Found
    const where = [found.postcode, found.city].filter(Boolean).join(' ')
    setPicker(pkg, { phase: 'results', found, postcode: found.postcode || place.postcode, city: found.city || place.city })
    announce.value = found.points.length ? t('pickup_near', { place: where }) : t('pickup_none', { place: where })
  }

  function markPoint(pkg: string, id: string) {
    const chosen = pickupRate(pkg)?.pickup?.point
    setPicker(pkg, { marked: id, number: chosen && chosen.id === id ? chosen.post_number_value || '' : '', numberError: '', pointError: '' })
  }

  /** The marked point, with its post number where asked: the store checks it with the carrier and selects the rate. */
  async function choosePoint(pkg: string) {
    const rate = pickupRate(pkg)
    const state = picker(pkg)
    const point = state.found?.points.find((p) => p.id === state.marked)
    if (!rate || !point || busy.value || state.selecting) return
    const wrong = P.postNumberError(t, point, state.number)
    if (wrong) { setPicker(pkg, { numberError: wrong }); return focusLater(pickerId(pkg) + '-number') }
    setPicker(pkg, { selecting: true, pointError: '', numberError: '' })
    const res = await queue.run(() => withUpdating(() => P.retryLimited(() => api('PUT', 'checkout/pickup-point', P.selectBody(pkg, rate, point, state.number)), pause)))
    const a = P.answer(res)
    setPicker(pkg, { selecting: false })
    if (a.kind === 'ok') {
      shopperChose.add(pkg)
      checkout.value = a.data
      verifiedAt[pkg] = Date.now()
      dropError(pickerId(pkg))
      setPicker(pkg, { open: false, notice: '' })
      announce.value = t('pickup_chosen', { name: point.name })
      track('add_shipping_info', { shipping_tier: rate.name })
      return focusLater(pickerId(pkg) + '-chosen')
    }
    if (a.kind === 'gone') return void pickupGone()
    if (a.kind === 'post_number') { setPicker(pkg, { numberError: P.refusalText(t, a.kind) }); return focusLater(pickerId(pkg) + '-number') }
    setPicker(pkg, { pointError: P.refusalText(t, a.kind), closed: a.kind === 'closed' ? [...state.closed, point.id] : state.closed })
    announce.value = P.refusalText(t, a.kind)
  }

  /** Change: the list again, near the chosen point's town unless a search already shows points. */
  function changePoint(pkg: string, notice = '') {
    const state = picker(pkg)
    const point = pickupRate(pkg)?.pickup?.point
    setPicker(pkg, { open: true, notice })
    if (state.phase !== 'results' && point) { setPicker(pkg, { postcode: point.postcode, city: point.city }); void searchPoints(pkg) }
    else if (state.phase === 'idle') void searchPoints(pkg, true)
    focusLater(pickerId(pkg))
  }

  /** After a refusal at the order button: the picker opens with what happened, the closed point no longer offered. */
  function reopenPicker(pkg: string, kind: P.Refusal) {
    if (kind === 'gone') return void pickupGone()
    const point = pickupRate(pkg)?.pickup?.point
    if (kind === 'closed' && point) setPicker(pkg, { closed: [...picker(pkg).closed, point.id], marked: '' })
    changePoint(pkg, kind === 'closed' ? t('pickup_point_closed') : kind === 'post_number' ? t('pickup_post_number_invalid') : kind === 'tax_area' ? t('pickup_tax_area') : t('pickup_again'))
  }

  /** Right before the order: a point verified over 10 minutes ago (or before this page) is asked again; only a definite no stops. */
  async function recheckPoints() {
    for (const { packageId, rate } of P.selectedPickups(checkout.value!)) {
      const point = rate.pickup!.point
      if (!point || !P.needsCheck(verifiedAt[packageId], Date.now())) continue
      const a = P.answer(await queue.run(() => api('PUT', 'checkout/pickup-point', P.selectBody(packageId, rate, point))))
      if (a.kind === 'ok') { checkout.value = a.data; verifiedAt[packageId] = Date.now() }
      else if (!P.goesOn(a.kind)) { reopenPicker(packageId, a.kind); return false }
    }
    return true
  }

  /** Missing required inputs, before asking Woo. */
  function localErrors() {
    const out: { id: string; message: string }[] = []
    if (checkout.value?.needs_shipping) {
      const state = M.shippingCountryState(t, form, values.value.shipping_address.country)
      if (state.unsupported) out.push({ id: M.inputId('shipping_address', 'country'), message: state.error })
    }
    for (const [group, f] of visibleFields()) {
      const id = M.inputId(group, f.key)
      const value = values.value[group][f.key]
      const filled = f.type === 'checkbox' ? value === true : String(value ?? '').trim() !== ''
      // The page's own words, not the browser's: they follow the store's language.
      if (f.required && !filled) out.push({ id, message: M.requiredFieldError(t, f, config.locale_code || config.locale) })
      else if (f.type === 'email' && filled && !EMAIL.test(String(value).trim())) out.push({ id, message: t('bad_email') })
    }
    if (checkout.value && !M.shippingChosen(checkout.value)) out.push({ id: 'merqa-co-shipping', message: t('choose_shipping') })
    // A pickup option needs its point: the error sits in the picker, which takes the focus.
    if (checkout.value) for (const m of P.missingPoints(checkout.value)) out.push({ id: pickerId(m.packageId), message: t('pickup_missing') })
    if (!payment.value) out.push({ id: M.inputId('payment_method', ''), message: t('no_payment') })
    // Required boxes block before any payment data is read (a wallet sheet opens only after this).
    out.push(...M.missingAcknowledgements(checkout.value?.acknowledgements, checked.value, t('acknowledgement_required')))
    return out
  }

  // ----- After a submit: the shared payment flow, drawn on this page -----
  const surface: Surface = {
    busy: (on) => { busy.value = on; if (!on) checking.value = false },
    say,
    fields: (list, message) => { if (list.length) showErrors(list); else say(message) },
    done: (order) => { batch(() => { doneOrder.value = order; view.value = 'done' }) },
    refresh: async () => { explained = false; await reload(); return explained },
    empty: () => { marker.set(false); view.value = 'empty' },
    choose: (component) => { const m = methods.value.find((x) => x.component === component); if (m) payment.value = m.id },
    retry: () => { if (config.pay) window.location.reload(); else void reload() },
    // The texts changed: every box starts unchecked again, and the line above them says why.
    pickup: (reason) => { for (const p of P.selectedPickups(checkout.value!)) reopenPicker(p.packageId, reason === 'tax_area' ? 'tax_area' : 'again') },
    terms: (message) => {
      batch(() => { checked.value = []; termsNotice.value = message })
      requestAnimationFrame(() => document.querySelector<HTMLElement>('.merqa-co-ack input')?.focus({ preventScroll: false }))
    },
  }
  const flow = makeFlow({ t, components, ops, pending: marker, cartURL: config.cart_url, surface })

  async function submit() {
    if (busy.value || catalogProblem.value) return
    if (config.preview) return say(t('preview'), 'info')
    if (marketShippingProblem.value) return say(marketShippingProblem.value, 'error', cartLink())
    errors.value = {}
    say('')
    batch(() => { termsNotice.value = ''; pressNotice.value = '' })
    const missing = localErrors()
    if (missing.length) return void showErrors(missing)
    busy.value = true
    clearTimeout(addressTimer)
    const shown: M.Shown = { total: M.expectedTotal(checkout.value!), label: checkout.value!.order_button_label }
    const previousLocation=location.value
    const agreed={ due: due.value, method: payment.value }
    const refreshed = await queue.run(() => refreshAddress(true))
    if(previousLocation?.id!==location.value?.id || previousLocation?.revision!==location.value?.revision) {
      busy.value=false
      say(t('updated'))
      return
    }
    // Nor another instalment, or another method in place of one the store no longer offers.
    if (!refreshed || M.moved(shown, checkout.value!) || due.value !== agreed.due || payment.value !== agreed.method) {
      busy.value = false
      if (!refreshed) return
      // A market with legal places: the shopper presses again knowingly, told beside the button what changed.
      if (M.hasLegalPlaces(checkout.value!)) {
        pressNotice.value = M.pressAgain(t, shown, checkout.value!, money)
        requestAnimationFrame(() => document.getElementById('merqa-co-submit')?.focus({ preventScroll: true }))
      } else say(t('updated'))
      return
    }
    const final = localErrors()
    if (final.length) { busy.value = false; return void showErrors(final) }
    if (!(await recheckPoints())) { busy.value = false; return }
    let data: M.PaymentData = []
    try {
      data = await mounted.collect(payment.value, addresses().billing)
    } catch (error) {
      busy.value = false
      return say((error as Error).message || t('payment_unavailable'))
    }
    const { shipping, billing } = addresses()
    const body: Record<string, unknown> = { billing_address: billing, payment_method: payment.value, expected_total: M.expectedTotal(checkout.value!) }
    if (location.value) {
      body.company_location_id=location.value.id
      body.company_revision=location.value.revision
      body.purchase_order=purchaseOrder.value.trim()
    }
    data.push(...M.generationData(form.payment_methods.find(method => method.id === payment.value)), ...(part.value ? M.instalmentData(due.value, part.value) : []))
    if (data.length) body.payment_data = data
    if (shipping) body.shipping_address = shipping
    // Only the boxes the shopper checked in this checkout.
    const accepted = M.acceptedProofs(checkout.value!.acknowledgements, checked.value)
    if (accepted.length) body.accepted_acknowledgements = accepted
    // Every additional field on screen, as the shopper left it (an unticked box is false).
    const extra = Object.fromEntries(contactFields.filter((f) => f.key !== 'email').concat(orderFields).map((f) => {
      const v = values.value.additional_fields[f.key]
      return [f.key, f.type === 'checkbox' ? v === true : String(v ?? '').trim()]
    }))
    if (Object.keys(extra).length) body.additional_fields = extra
    if (note.value.trim()) body.customer_note = note.value.trim()
    marker.set(true)
    const res = await api('POST', 'checkout', body)
    if (res.status >= 200 && res.status < 300) subscribeAfterOrder(billing.email || '')
    await flow.handle(M.outcome(res.status, res.body), true)
  }

  // "Email me with news and offers": the store's own subscription, sent only once an order exists.
  async function subscribeAfterOrder(email: string) {
    if (config.preview || !news.value || !email) return
    const key = window.crypto?.randomUUID ? window.crypto.randomUUID() : 'co-' + Date.now() + '-' + Math.random().toString(36).slice(2, 10)
    const headers: Record<string, string> = { 'Content-Type': 'application/json' }
    const client = window as { MerqaChallenge?: { take: (action: string) => Promise<string> } }
    if (client.MerqaChallenge) {
      try { headers['X-Merqa-PoW-Proof'] = await client.MerqaChallenge.take('form') } catch { return }
    }
    fetch('/api/storefront/v1/forms/subscribe', { method: 'POST', credentials: 'same-origin', keepalive: true, headers,
      body: JSON.stringify({ email, consent: true, idempotency_key: key }) }).catch(() => {})
  }

  // ----- Start -----
  function adopt(c: Checkout) {
    const shippingState = M.shippingCountryState(t, form, c.shipping_address?.country)
    batch(() => {
      checkout.value = c
      values.value = {
        billing_address: { ...c.billing_address, country: c.billing_address?.country || firstCountry('billing') },
        shipping_address: { ...c.shipping_address, country: shippingState.country },
        additional_fields: {},
      }
      if (c.needs_shipping && shippingState.unsupported) {
        errors.value = { ...errors.value, [M.inputId('shipping_address', 'country')]: shippingState.error }
      }
      if (!c.needs_shipping) billingSame.value = false
      const l = location.value
      if (l) arrive(l, c.needs_shipping)
    })
  }
  /**
   * Loaded with a location already chosen, in a theme's cart or before a reload. A billing address that is not the
   * company's is what the cart held for a personal order: it waits there, and the page shows the location's own.
   */
  function arrive(l: CompanyLocation, needsShipping: boolean) {
    const { shipping_address: shipping, billing_address: billing } = values.value
    const line = has(billing)
    const company = Boolean(line) && (billing.company === l.company || line === has(shipping) || line === has(l.billing_address))
    // Another billing address typed for the company before a reload stays.
    const same = !company || line === has(shipping)
    if (!company) {
      const { email: _, ...mine } = billing
      typed.set('', { shipping: { ...mine, country: M.shippingCountryState(t, form, billing.country).country }, billing, same: true })
    }
    if (has(shipping)) typed.set(l.id, { shipping, billing: company ? billing : shipping, same })
    billingSame.value = same && !M.fixedBilling(l) && needsShipping
    show(destination(l, l, needsShipping))
  }

  // The cart's order note (set on the cart page) carries into the checkout's note.
  async function prefillNote() {
    const fill = (v: unknown) => { if (typeof v === 'string' && v.trim() && !note.value) { note.value = v; noteOpen.value = true } }
    if (typeof checkout.value!.cart.note === 'string') return fill(checkout.value!.cart.note)
    const res = await api('GET', 'cart')
    if (res.status === 200 && res.body?.data) fill(res.body.data.note)
  }

  const isEmpty = () => !checkout.value!.cart.items.length && !marker.get()
  /** The page filled in an address the store has not priced yet: delivery and tax follow it now. */
  function tell() {
    const { shipping, billing } = addresses()
    const told = checkout.value!
    if ((shipping && has(shipping) !== has(told.shipping_address)) || has(billing) !== has(told.billing_address)) scheduleAddressUpdate(0)
  }
  /** What the cart is now: on arrival, and once another choice ends a preview. */
  function open() {
    const arriving = view.value === 'loading'
    // After a switch, a cart whose items the choice cannot order says so on the form.
    if (isEmpty() && (arriving || catalogProblem.value || !checkout.value!.problems?.length)) { view.value = 'empty'; return }
    if (view.value !== 'form') {
      view.value = 'form'
      void prefillNote()
      // Back from a bank page (also in a new tab): say the payment is being checked until the server answers.
      if (marker.get()) { checking.value = marker.away(); void flow.poll(); return }
      track('begin_checkout')
    }
    // Stop-sales market shipping issues, or an item that sold out since it was added: said now, not after a refused submit.
    const problem = catalogProblem.value ? '' : marketShippingProblem.peek() || M.problemsMessage(checkout.value, t, config.locale)
    if (problem) say(problem, 'error', cartLink())
  }

  async function start() {
    const preview = config.preview
    if (preview) {
      // Editor changes update this page in place (blocks re-render; brand and header come with them).
      // The editor bridge selects, navigates and says `ready` for the page (architecture §4.4).
      startLiveRefresh<PageConfig>(SHELL, (next) => {
        config.blocks = next.blocks
        revision.value++
      })
      if (preview.empty_sample) { view.value = 'empty'; return }
      adopt(M.previewCheckout(form, preview.currency || 'USD', preview.currency_decimals || 0, [t('preview_item'), t('preview_item_2'), t('preview_rate')], config.locale))
      if (preview.scenario === 'empty') view.value = 'empty'
      else if (preview.scenario === 'success') batch(() => { doneOrder.value = { number: 'SAMPLE-10001' }; view.value = 'done' })
      else {
        view.value = 'form'
        say(preview.scenario === 'error' ? 'Synthetic checkout error. No order was submitted.' : t('preview'), preview.scenario === 'error' ? 'error' : 'info')
      }
      return
    }
    if (config.pay) { view.value = 'pay'; return }
    const res = await api('GET', 'checkout')
    if (res.status === 200 && res.body) {
      if (res.body.data.company_location_id) await findBuyer()
      adopt(res.body.data)
      if (location.value && !marker.get()) tell()
      open()
      return
    }
    const outcome = M.outcome(res.status, res.body)
    if (outcome.kind === 'empty') { view.value = 'empty'; return }
    view.value = 'failed'
    // The failed page says the checkout could not load, with its own reload and cart links (O-9): the banner
    // under it adds only the cart's own reason, when the store gave one.
    if (outcome.kind === 'cart' && outcome.message && outcome.message !== t('load_failed')) say(outcome.message, 'error')
  }

  return {
    config, revision, t, form, api, components, hosts, mounted, marker, ops, flow, surface, showErrors, localErrors, addresses, adopt, subscribeAfterOrder,
    view, checkout, location, chooseCompany, locked, taxStatus, deposit, part, due, purchaseOrder, doneOrder, values, billingSame, payment, busy, updating, banner, errors, note, noteOpen, news, coupon,
    checked, termsNotice, pressNotice, checking, review, toggleAcknowledgement,
    pickers, announce, picker, setPicker, searchPoints, markPoint, choosePoint, changePoint,
    contactFields, orderFields, addressFields, addressReady, totals, methods, catalogProblem, blocked, cartLink, money,
    setField, fieldChanged, scheduleAddressUpdate, selectRate, changeCoupon, submit, say, track, start,
  }
}

export type Store = ReturnType<typeof createStore>
