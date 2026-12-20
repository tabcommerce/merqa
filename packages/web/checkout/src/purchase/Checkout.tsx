// A purchase plan never creates a cart checkout store, even on an invalid link.
import { useSignal, useSignalEffect } from '@preact/signals'
import type { ComponentChildren } from 'preact'
import { useEffect, useMemo, useRef } from 'preact/hooks'

import { purchaseApi } from '../api'
import * as M from '../model'
import { Fields, OrderSummary, useWide } from '../page/App'
import type { PageConfig, Store } from '../page/store'
import { providers } from '../payment/providers'
import { translator, type T } from '../strings'
import type { Address, Api, CheckoutForm, PaymentMethod } from '../types'
import { FooterSlot } from '../ui/footer'
import { Icon } from '../ui/icons'
import { lockPanels, Mounted, PaymentMethods, paymentWords } from '../ui/PaymentMethods'
import {
  contracts, finishPayment, planQuery, purchaseMoney, purchaseSelection, purchaseSubtotal, quoteChanges, realSaving, restoredOutcome, sampleMethod, sampleRefusal, savedAddress, subscribed,
  subscriptionHref, zoneName, type Plan, type PaymentOutcome, type Quote, type QuoteChange,
} from './model'
import { authenticate, mountCard } from './stripe'
import { purchaseStrings, sampleStrings } from './strings'
import './purchase.css'

type Card = Awaited<ReturnType<typeof mountCard>>
type Selection = NonNullable<ReturnType<typeof purchaseSelection>>
type Offer = { input: { plan_id: string; quantity: number; address: Address; timezone: string }; quote: Quote }
type Props = { config: PageConfig; query: URLSearchParams; root: HTMLElement; skeleton: string }
// What a paid result repeats from the summary, as it was shown when the customer agreed.
type Recap = { title: string; detail: string; total: string; next: string }
// The words of both kinds of subscription checkout: only a sample store's page draws the sample ones.
const words = { en: { ...purchaseStrings.en, ...sampleStrings.en }, de: { ...purchaseStrings.de, ...sampleStrings.de } }
type Mark = { icon: Parameters<typeof Icon>[0]['name']; tone?: 'accent' | 'error' }

// Each outcome reads at a glance, in the cart checkout's state-card grammar.
const stateMarks: Record<PaymentOutcome['state'] | 'login' | 'unavailable', Mark> = {
  active: { icon: 'circleCheck', tone: 'accent' }, paid: { icon: 'circleCheck', tone: 'accent' },
  verify: { icon: 'lock' }, pending: { icon: 'clock' }, unknown: { icon: 'clock' },
  declined: { icon: 'alert', tone: 'error' }, login: { icon: 'lock' }, unavailable: { icon: 'alert' },
}

const variantName = (t: T, plan: Plan) => plan.variant_id > 0 ? plan.variant_title || t('purchase_variant', { id: plan.variant_id }) : ''
const chargeTime = (at: string, timeZone: string, locale: string) =>
  new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeStyle: 'short', timeZone }).format(new Date(at))

export function PurchaseCheckout({ config, query, root, skeleton }: Props) {
  const locale = (config.locale || config.locale_code || 'en').replace(/_/g, '-')
  const t = useMemo(() => translator(config.strings, locale, words), [config])
  const api = useMemo(() => purchaseApi(config), [config])
  const selection = useMemo(() => purchaseSelection(query), [query])
  const plan = useSignal<Plan | null>(null)
  const outcome = useSignal<PaymentOutcome | null>(restoredOutcome(history.state))
  const recap = useSignal<Recap | null>(null)
  // A sample store opens a throwaway account when the delivery address is complete, so it never asks for one first.
  const sample = sampleMethod(config.form)
  const signIn = useSignal(!config.signed_in && !sample)
  const loading = useSignal(Boolean(selection && !outcome.value))
  const offline = useSignal(false)
  const list = (config.prefix || '') + '/account/orders?view=subscriptions'
  const heading = useRef<HTMLHeadingElement>(null)
  const settled = !loading.value && !(plan.value && selection && !outcome.value && !signIn.value)
  // The page swaps its whole content: move focus to the new heading, as the cart checkout's result states do.
  useEffect(() => { if (settled) heading.current?.focus() }, [settled, outcome.value, signIn.value])

  // The plan as the store offers it now: null once it is gone. A read that failed says nothing, so the last answer stays.
  async function offered(chosen: Selection) {
    const { status, body } = await api('GET', planQuery(chosen))
    if (!status || status >= 500) return undefined
    const offers: Plan[] = body?.data?.plans || []
    return offers.find(p => p.id === chosen.plan_id && p.product_id === chosen.product_id) || null
  }
  useEffect(() => {
    if (!selection || outcome.peek()) return
    void offered(selection).then(found => {
      plan.value = found || null
      offline.value = found === undefined
      loading.value = false
    })
  }, [selection])
  useEffect(() => { root.setAttribute('aria-busy', String(loading.value)) }, [loading.value])
  if (loading.value) return <div class="merqa-co-skeleton-host" dangerouslySetInnerHTML={{ __html: skeleton }} />

  const state = (mark: Mark, title: string, lead: string, actions: ComponentChildren, extra?: ComponentChildren) =>
    <section class="merqa-co-state-card" role="status">
      <span class={'merqa-co-state-icon' + (mark.tone ? ' merqa-co-state-icon--' + mark.tone : '')}><Icon name={mark.icon} /></span>
      <h1 ref={heading} tabIndex={-1} class="merqa-co-title">{title}</h1>
      <p class="merqa-co-state-muted">{lead}</p>
      {extra}
      <div class="merqa-co-state-actions">{actions}</div>
    </section>
  const single = (card: ComponentChildren) => <div class="merqa-co-grid merqa-co-grid--single"><div class="merqa-co-main">{card}<FooterSlot /></div></div>

  const result = outcome.value
  if (result) {
    const paid = result.state === 'active' || result.state === 'paid'
    // Only a subscription the store matched exactly is linked directly. Every other way out is the customer's own list.
    const label = result.retry ? 'purchase_retry' : result.contract ? 'purchase_open' : 'purchase_manage'
    return single(state(stateMarks[result.state], t('purchase_' + result.state + '_title'), t(result.retry ? 'purchase_declined_retry' : sample && paid ? 'sample_done' : 'purchase_' + result.state), <>
      <a class="merqa-co-button-link" href={subscriptionHref(list, result.contract)}>{t(label)}</a>
      {paid && <a class="merqa-co-ty-secondary" href={config.home_url}>{t('continue')}</a>}
    </>, <>
      {result.number && <p class="merqa-co-purchase__number">{t('order_number', { number: result.number })}</p>}
      {paid && recap.value && <div class="merqa-co-purchase__recap">
        <p class="merqa-co-purchase__recap-title">{recap.value.title}</p>
        <p class="merqa-co-hint">{recap.value.detail}</p>
        <dl class="merqa-co-totals">
          <dt>{t('total')}</dt><dd>{recap.value.total}</dd>
          <dt>{t(sample ? 'sample_next' : 'purchase_next')}</dt><dd>{recap.value.next}</dd>
        </dl>
      </div>}
    </>))
  }
  if (!plan.value || !selection) {
    return single(offline.value
      ? state(stateMarks.unavailable, t('purchase_title'), t('network'), <button type="button" class="merqa-co-button-link merqa-co-button-link--btn" onClick={() => location.reload()}>{t('retry')}</button>)
      : state(stateMarks.unavailable, t('purchase_unavailable_title'), t('purchase_unavailable'), <a class="merqa-co-button-link" href={config.home_url}>{t('continue')}</a>))
  }
  // A visitor sees what they are about to subscribe to and why an account comes first. Signing in returns here.
  if (signIn.value) {
    return <div class="merqa-co-grid merqa-co-purchase">
      <div class="merqa-co-main">
        {state(stateMarks.login, t('purchase_login_title'), t('purchase_login'),
          <a class="merqa-co-button-link" href={M.signInHref(config.prefix || '', location.pathname + location.search)}>{t('sign_in')}</a>)}
        <FooterSlot />
      </div>
      <aside class="merqa-co-aside"><Summary t={t} locale={locale} plan={plan.value} quantity={selection.quantity} level="h2" /></aside>
    </div>
  }
  const chosen = selection
  return <Enrollment api={api} form={M.localizeForm(config.form, t)} t={t} locale={locale} plan={plan.value} selection={chosen} list={list} sample={sample} signedIn={Boolean(config.signed_in)}
    refresh={async () => {
      const found = await offered(chosen)
      if (found !== undefined) plan.value = found
      return plan.value
    }}
    onLogin={() => { signIn.value = true }} onResult={(shownOutcome, shown) => {
      // The outcome survives a reload. The address, the card and every amount stay out of history.
      history.replaceState({ ...history.state, purchaseSent: true, purchaseOutcome: shownOutcome }, '')
      recap.value = shown
      outcome.value = shownOutcome
    }} />
}

type SummaryProps = { t: T; locale: string; plan: Plan; quantity: number; level: 'h1' | 'h2'; offer?: Offer | null; was?: string; sample?: boolean }

// What recurs (item, frequency, a real saving), what is due today, then when and how much it repeats.
function Summary({ t, locale, plan, quantity, level: Title, offer, was, sample }: SummaryProps) {
  const quote = offer?.quote
  const wide = useWide().value
  const applied = quote || plan
  const amount = (value: number) => purchaseMoney(value, applied.currency, locale)
  const subtotal = purchaseSubtotal(plan, quote)
  const saving = realSaving(plan, quote)
  const once = saving > 0 ? amount(plan.one_time_unit!).text : ''
  const variant = variantName(t, plan)
  const due = quote && amount(quote.total)
  const zone = quote && offer ? zoneName(offer.input.timezone, locale, new Date(quote.next_due_at)) : ''
  return <section class="merqa-co-aside__inner" aria-live="polite">
    <OrderSummary t={t} wide={wide} total={due?.text ?? amount(plan.subtotal).text} detail={t('purchase_frequency', { count: applied.weeks })}>
      <p class="merqa-co-purchase__kicker">{t('purchase_title')}</p>
      <Title class="merqa-co-ty-hero__title">{plan.product_title}</Title>
      <div class="merqa-co-ty-hero__eyebrow">
        {variant && <span>{variant}</span>}
        <span>{t('quantity', { count: quantity })}</span>
      </div>
      <div class="merqa-co-purchase__tags">
        <span class="merqa-co-purchase__tag">{t('purchase_frequency', { count: applied.weeks })}</span>
        {saving > 0 && <span class="merqa-co-purchase__tag merqa-co-purchase__tag--saving">
          {t('purchase_saving', { percent: new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 0 }).format(saving / 100) })}
        </span>}
      </div>
      <dl class="merqa-co-totals">
        <dt>{t('purchase_unit')}</dt>
        <dd class="merqa-co-purchase__unit">
          {once && <><span class="merqa-co-visually-hidden">{t('purchase_once', { amount: once })}</span><s aria-hidden="true">{once}</s></>}
          <span>{amount(applied.unit).text}</span>
        </dd>
        {subtotal !== null && <><dt>{t('subtotal')}</dt><dd>{amount(subtotal).text}</dd></>}
        {quote && <>
          <dt>{t('shipping')}</dt><dd>{amount(quote.shipping).text}</dd>
          <dt>{t('tax')}</dt><dd>{amount(quote.tax).text}</dd>
        </>}
      </dl>
      {quote && due ? <>
        <div class="merqa-co-grand">
          <span class="merqa-co-grand__label">{t('purchase_due')}</span>
          <span class="merqa-co-grand__amount">{due.code && <span class="merqa-co-grand__currency">{due.code}</span>}<span>{due.text}</span></span>
        </div>
        {was && <p class="merqa-co-purchase__was merqa-co-purchase__was--total">{t('purchase_was', { value: was })}</p>}
        <div class="merqa-co-purchase__next">
          <Icon name="clock" small />
          <div>
            <p class="merqa-co-hint">{t(sample ? 'sample_next' : 'purchase_next')}</p>
            <time dateTime={quote.next_due_at}>{chargeTime(quote.next_due_at, offer!.input.timezone, locale)}</time>
            {zone && <p class="merqa-co-purchase__zone">{zone}</p>}
            {!sample && <p class="merqa-co-purchase__expected">{t('purchase_next_total', { amount: due.text })}</p>}
          </div>
        </div>
      </> : <p class="merqa-co-purchase__preview merqa-co-hint">{t('purchase_preview')}</p>}
    </OrderSummary>
  </section>
}

type EnrollmentProps = {
  api: Api; form: CheckoutForm; t: T; locale: string; plan: Plan; selection: Selection
  list: string; sample?: PaymentMethod; signedIn: boolean; refresh(): Promise<Plan | null>; onLogin(): void; onResult(result: PaymentOutcome, recap: Recap | null): void
}

function Enrollment({ api, form, t, locale, plan, selection, list, sample, signedIn, refresh, onLogin, onResult }: EnrollmentProps) {
  const stripe = form.payment_methods.find(m => m.component === 'stripe')?.config
  const paymentError = t('payment_unavailable')
  const busy = useSignal(false)
  const errors = useSignal<Record<string, string>>({})
  const ships = M.countries(form, 'shipping')
  const values = useSignal<Store['values']['value']>({
    shipping_address: { country: ships[0]?.code || '' }, billing_address: {}, additional_fields: {},
  })
  const shipping = values.value.shipping_address
  const asked = (country: string) => M.addressFields(form, country).filter(f => f.key !== 'email' && !f.key.includes('/'))
  const fields = asked(shipping.country || '')
  const typed = useRef(false)
  const store = {
    t, form, errors, values, busy, fieldChanged() {},
    setField(_group: string, key: string, value: unknown) {
      if (busy.peek()) return
      const current = values.value.shipping_address
      if (current[key] === value) return
      invalidate()
      const address = { ...current, [key]: value }
      if (key === 'country') address.state = M.carryState(form, String(value), current.state || '')
      values.value = { ...values.value, shipping_address: address }
      typed.current = true
    },
  }
  const offer = useSignal<Offer | null>(null)
  // The quote the customer last agreed to see, kept when the store answers with a new one.
  const revised = useSignal<{ changes: QuoteChange[]; before: Quote } | null>(null)
  const message = useSignal('')
  const accepted = useSignal(false)
  const unticked = useSignal(false)
  const card = useSignal<Card | null>(null)
  const cardFailed = useSignal(false)
  // A sample store takes the other checkouts' own test fields.
  const mounted = useMemo(() => new Mounted(providers(t)), [])
  const page = useRef<HTMLFormElement>(null)
  useSignalEffect(() => lockPanels(page.current, busy.value))
  const existing = useSignal(false)
  const host = useRef<HTMLDivElement>(null)
  const quote = offer.value?.quote
  const quoting = useSignal(false)
  const failed = useSignal(false)
  const session = useRef<Promise<number> | null>(null)
  const complete = fields.every(f => !f.required || String(shipping[f.key] || '').trim())
  const change = useRef<HTMLDivElement>(null)
  const consent = useRef<HTMLInputElement>(null)
  const money = (value: number, currency = quote?.currency || plan.currency) => purchaseMoney(value, currency, locale).text
  const frequency = (weeks: number) => t('purchase_frequency', { count: weeks })

  // Two quiet reads of the customer's own account: a subscription they already have for this item, and their saved
  // address. Neither blocks the form, and a typed address is never overwritten. A visitor has no account to read.
  useEffect(() => {
    if (!signedIn) return
    let live = true
    void api('GET', contracts).then(({ body }) => { if (live) existing.value = subscribed(body?.data?.contracts, plan) }).catch(() => {})
    void api('GET', 'account/addresses').then(({ status, body }) => {
      const saved = status === 200 && body?.data?.shipping
      if (!live || !saved || typed.current || offer.peek()) return
      const address = savedAddress(saved, ships.map(c => c.code), asked(String(saved.country || '')).map(f => f.key))
      if (address) values.value = { ...values.peek(), shipping_address: { ...address, state: M.carryState(form, address.country || '', address.state || '') } }
    }).catch(() => {})
    return () => { live = false }
  }, [])

  // Keep card data in its original provider fields throughout delivery edits.
  useEffect(() => {
    if (!host.current) return
    let disposed = false
    cardFailed.value = false
    void mountCard(host.current, stripe || {}, locale, paymentError).then(mounted => {
      if (disposed) mounted.destroy()
      else card.value = mounted
    }).catch(() => { if (!disposed) { cardFailed.value = true; message.value = paymentError } })
    return () => { disposed = true; card.peek()?.destroy(); card.value = null }
  }, [])

  // Debounce address edits without locking the form or moving keyboard focus.
  useEffect(() => {
    if (!complete) return
    const timer = setTimeout(() => { void review() }, 320)
    return () => clearTimeout(timer)
  }, [shipping])

  // A new quote after a refused payment: read out what changed before the customer agrees again.
  useEffect(() => { if (revised.value) change.current?.focus() }, [revised.value])

  function invalidate() {
    failed.value = false
    quoting.value = false
    offer.value = null
    revised.value = null
    accepted.value = false
    unticked.value = false
    message.value = ''
  }

  async function price(input: Offer['input']) {
    if (sample) {
      // Concurrent edits must not open different accounts or race to set the session cookie.
      session.current ??= api('POST', 'account/sample-session', {}).then(r => r.status, () => 0)
      const status = await session.current
      if (status !== 200) {
        session.current = null
        return { status: 0, error: t(!status || status === 429 || status >= 500 ? 'network' : 'purchase_unavailable') }
      }
    }
    const { status, body } = await api('POST', contracts + '/quote', input)
    const q: Quote | undefined = body?.data
    if (status === 200 && q?.quote_digest && q.plan_id === input.plan_id && q.quantity === input.quantity) return { quote: q }
    const code = body?.error?.code
    return { status, error: t(!status || status >= 500 ? 'network' : code === 'out_of_stock' ? 'purchase_stock' : status === 409 ? 'purchase_area' : 'purchase_address') }
  }

  async function review() {
    const address: Address = {}
    for (const f of fields) address[f.key] = String(shipping[f.key] || '').trim()
    const input = { address, timezone: Intl.DateTimeFormat().resolvedOptions().timeZone, plan_id: selection.plan_id, quantity: selection.quantity }
    if (values.peek().shipping_address !== shipping || quoting.peek()) return
    quoting.value = true
    failed.value = false
    message.value = ''
    try {
      let priced = await price(input)
      if (values.peek().shipping_address !== shipping) return
      if (priced.status === 401 && sample) {
        session.current = null
        priced = await price(input)
        if (values.peek().shipping_address !== shipping) return
      }
      if (priced.status === 401 && !sample) return onLogin()
      if (priced.quote) offer.value = { input, quote: priced.quote }
      else message.value = priced.error
    } catch {
      if (values.peek().shipping_address === shipping) message.value = t('network')
    } finally {
      if (values.peek().shipping_address === shipping) {
        quoting.value = false
        failed.value = !offer.peek()
      }
    }
  }

  // The store refused the agreed quote before taking payment. Ask again for the same address and show the new
  // quote beside the old one. The earlier consent is void: the customer agrees to the new amounts or leaves.
  async function requote(previous: Offer) {
    if (!await refresh()) return
    const priced = await price(previous.input)
    if (priced.status === 401) return onLogin()
    if (!priced.quote) {
      invalidate()
      failed.value = true
      message.value = priced.error
      return
    }
    accepted.value = false
    offer.value = { input: previous.input, quote: priced.quote }
    revised.value = { changes: quoteChanges(previous.quote, priced.quote), before: previous.quote }
  }

  async function pay(current: Offer) {
    // The button stays active so a click can say what is missing.
    if (!accepted.value) {
      unticked.value = true
      consent.current?.focus()
      return
    }
    if (!sample && !card.value) {
      message.value = cardFailed.value ? paymentError : t('purchase_card_loading')
      return
    }
    const { input, quote } = current
    const idempotency_key = crypto.randomUUID()
    // The test fields give one digit, the simulated result. What else was typed in them stays there.
    const payment_method = sample ? sample.id + ':' + (await mounted.collect(sample.id, {}))[0]!.value : await card.value!.paymentMethod()
    // On reload or a return from the bank, direct the customer to their orders.
    // Neither the address, payment method nor any client secret goes in history.
    history.replaceState({ ...history.state, purchaseSent: true }, '')
    const answer = await api('POST', contracts + '/checkout', {
      ...input, quote_digest: quote.quote_digest, payment_method, accept_recurring: true, idempotency_key,
    })
    const code = answer.body?.error?.code
    const refusal = sample && sampleRefusal(answer)
    if (refusal || answer.status === 401 || code === 'purchase_changed' || code === 'purchase_unavailable') {
      history.replaceState({ ...history.state, purchaseSent: false }, '')
      if (refusal) {
        message.value = t(refusal)
        return
      }
      if (answer.status === 401 && !sample) return onLogin()
      if (answer.status === 401) session.current = null
      return requote(current)
    }
    const shown = {
      title: plan.product_title, total: money(quote.total, quote.currency), next: chargeTime(quote.next_due_at, input.timezone, locale),
      detail: [variantName(t, plan), t('quantity', { count: input.quantity }), frequency(quote.weeks)].filter(Boolean).join(' · '),
    }
    onResult(await finishPayment(api, answer, action => authenticate(action, locale, paymentError, stripe)), shown)
  }

  async function submit() {
    if (busy.value || quoting.value) return
    if (!offer.value) {
      if (failed.value && complete) await review()
      return
    }
    busy.value = true
    message.value = ''
    unticked.value = false
    try {
      await pay(offer.value)
    } catch (error) {
      if (history.state?.purchaseSent) onResult({ state: 'unknown' }, null)
      else message.value = error instanceof Error && offer.value ? error.message : t('load_failed')
    } finally { busy.value = false }
  }

  const before = revised.value?.before
  const changes = revised.value?.changes || []
  const labels = { unit: 'purchase_unit', shipping: 'shipping', tax: 'tax', total: 'purchase_due', weeks: 'purchase_schedule', terms: 'purchase_terms' }
  const wasTotal = before && quote && changes.some(c => c.key === 'total') ? money(before.total, before.currency) : ''
  return <div class="merqa-co-grid merqa-co-purchase">
    <div class="merqa-co-main">
      <form ref={page} class="merqa-co-form" onSubmit={event => { event.preventDefault(); void submit() }}>
        {existing.value && <div class="merqa-co-banner merqa-co-banner--info" role="status">
          <Icon name="info" class="merqa-co-banner__icon" />
          <div class="merqa-co-banner__text"><span>{t('purchase_existing')}</span><a class="merqa-co-purchase__link" href={list}>{t('purchase_manage')}</a></div>
        </div>}
        <section class="merqa-co-card">
          <div class="merqa-co-card__head"><h2 class="merqa-co-card__title">{t('delivery')}</h2></div>
          {sample && <div class="merqa-co-testnote" role="note"><Icon name="info" small /><p>{t('sample_address')}</p></div>}
          <Fields store={store} group="shipping_address" fields={fields} kind="shipping" />
        </section>
        <section class="merqa-co-card" aria-live="polite">
          <div class="merqa-co-card__head"><h2 class="merqa-co-card__title">{t('shipping')}</h2></div>
          {quote ? <dl class="merqa-co-totals"><dt>{frequency(quote.weeks)}</dt><dd>{money(quote.shipping)}</dd></dl>
            : <p class="merqa-co-hint">{!complete ? t('purchase_preview') : failed.value ? t('shipping_pending') : t('updating')}</p>}
        </section>
        <section class="merqa-co-card">
          <div class="merqa-co-card__head"><h2 class="merqa-co-card__title">{t('payment')}</h2></div>
          {sample
            ? <PaymentMethods methods={[sample]} selected={sample.id} onSelect={() => {}} mounted={mounted} total={quote?.total ?? 0} currency={quote?.currency ?? plan.currency} locale={locale} preview={false} disabled={busy.value}
              {...paymentWords(t)} onMountError={() => { message.value = paymentError }} />
            : <>
              <div class="merqa-co-testnote"><Icon name="info" small /><p>{t('purchase_test')}</p></div>
              <div class="merqa-co-purchase__card" ref={host} />
            </>}
        </section>
        {quote && before && <div ref={change} tabIndex={-1} role="status" class="merqa-co-banner merqa-co-banner--info merqa-co-purchase__revised">
          <Icon name="info" class="merqa-co-banner__icon" />
          <div class="merqa-co-purchase__revised-body">
            <p>{t(changes.length ? 'purchase_changed' : 'purchase_refreshed')}</p>
            {changes.length > 0 && <>
              <p class="merqa-co-purchase__revised-title">{t('purchase_changes')}</p>
              <dl class="merqa-co-purchase__changes">
                {changes.map(c => <div key={c.key}>
                  <dt>{t(labels[c.key])}</dt>
                  {c.key === 'terms' ? <dd>{t('purchase_terms_updated')}</dd> : <dd>
                    <span class="merqa-co-purchase__was">{t('purchase_was', { value: c.key === 'weeks' ? frequency(c.before) : money(c.before, before.currency) })}</span>
                    <strong>{c.key === 'weeks' ? frequency(c.after) : money(c.after, quote.currency)}</strong>
                  </dd>}
                </div>)}
              </dl>
            </>}
          </div>
        </div>}
        {/* The agreement reads as one unit: the consent with its amounts first, the store's terms and the reminder promise below it. */}
        {quote && <section class={'merqa-co-purchase__consent' + (unticked.value ? ' merqa-co-purchase__consent--missing' : '')}>
          <label class="merqa-co-check">
            <input ref={consent} type="checkbox" aria-required="true" aria-invalid={unticked.value} aria-describedby={unticked.value ? 'merqa-co-purchase-consent-error' : undefined}
              checked={accepted.value} disabled={busy.value} onChange={e => { accepted.value = e.currentTarget.checked; unticked.value = false }} />
            <span>{sample ? t('sample_consent') : t('purchase_consent', { count: quote.weeks, unit: money(quote.unit), shipping: money(quote.shipping), total: money(quote.total) })}</span>
          </label>
          {unticked.value && <p id="merqa-co-purchase-consent-error" role="alert" class="merqa-co-error merqa-co-purchase__missing">{t(sample ? 'acknowledgement_required' : 'purchase_consent_required')}</p>}
          <div class="merqa-co-purchase__fine">
            {quote.terms && <div>
              <p class="merqa-co-purchase__terms-title">{t('purchase_terms')}</p>
              <p class="merqa-co-purchase__terms" dir="auto">{quote.terms}</p>
            </div>}
            <p>{!sample && t('purchase_notice') + ' '}<a href={list}>{t('purchase_manage')}</a></p>
          </div>
        </section>}
        <div class="merqa-co-pay">
          {message.value && <div role="alert" class="merqa-co-banner">
            <Icon name="alert" class="merqa-co-banner__icon" />
            <div class="merqa-co-banner__text"><span>{message.value}</span></div>
          </div>}
          <button type="submit" class="merqa-co-submit" aria-busy={busy.value || quoting.value} disabled={busy.value || (!quote && !failed.value)}>
            {quote ? t('purchase_pay', { amount: money(quote.total) }) : failed.value ? t('retry') : complete ? t('updating') : t('pay_short')}
          </button>
        </div>
      </form>
      <FooterSlot />
    </div>
    <aside class="merqa-co-aside">
      <Summary t={t} locale={locale} plan={plan} quantity={selection.quantity} level="h1" offer={offer.value} was={wasTotal} sample={Boolean(sample)} />
    </aside>
  </div>
}
