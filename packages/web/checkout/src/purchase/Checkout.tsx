// A purchase plan never creates a cart checkout store, even on an invalid link.
import { useSignal } from '@preact/signals'
import { useEffect, useMemo, useRef } from 'preact/hooks'

import { purchaseApi } from '../api'
import * as M from '../model'
import { Fields } from '../page/App'
import type { PageConfig, Store } from '../page/store'
import { translator, type T } from '../strings'
import type { Address, Api, CheckoutForm } from '../types'
import { FooterSlot } from '../ui/footer'
import { Icon } from '../ui/icons'
import { contracts, finishPayment, planQuery, purchaseSelection, purchaseSubtotal, type Plan, type PaymentOutcome, type Quote } from './model'
import { authenticate, mountCard } from './stripe'
import { purchaseStrings } from './strings'
import './purchase.css'

type Card = Awaited<ReturnType<typeof mountCard>>
type Selection = NonNullable<ReturnType<typeof purchaseSelection>>
type Offer = { input: { plan_id: string; quantity: number; address: Address; timezone: string }; quote: Quote }
type Props = { config: PageConfig; query: URLSearchParams; root: HTMLElement; skeleton: string }
// What a paid result repeats from the summary, as it was shown when the customer agreed.
type Recap = { title: string; detail: string; total: string; next: string }

export function PurchaseCheckout({ config, query, root, skeleton }: Props) {
  const locale = (config.locale || config.locale_code || 'en').replace(/_/g, '-')
  const t = useMemo(() => translator(config.strings, locale, purchaseStrings), [config])
  const api = useMemo(() => purchaseApi(config), [config])
  const selection = useMemo(() => purchaseSelection(query), [query])
  const plan = useSignal<Plan | null>(null)
  const outcome = useSignal<PaymentOutcome | null>(history.state?.purchaseSent ? { state: 'unknown' } : null)
  const recap = useSignal<Recap | null>(null)
  const signIn = useSignal(!config.signed_in)
  const loading = useSignal(Boolean(selection && !outcome.value))
  const unavailable = useSignal('purchase_unavailable')
  const manage = (config.prefix || '') + '/account/orders?view=subscriptions'
  const heading = useRef<HTMLHeadingElement>(null)
  const settled = !loading.value && !(plan.value && selection && !outcome.value && !signIn.value)
  // The page swaps its whole content: move focus to the new heading, as the cart checkout's result states do.
  useEffect(() => { if (settled) heading.current?.focus() }, [settled, outcome.value, signIn.value])

  useEffect(() => {
    if (!selection || outcome.peek()) return
    void api('GET', planQuery(selection)).then(({ status, body }) => {
      const offers: Plan[] = body?.data?.plans || []
      plan.value = offers.find(p => p.id === selection.plan_id && p.product_id === selection.product_id) || null
      if (!status || status >= 500) unavailable.value = 'network'
      loading.value = false
    })
  }, [selection])
  useEffect(() => { root.setAttribute('aria-busy', String(loading.value)) }, [loading.value])
  if (loading.value) return <div class="merqa-co-skeleton-host" dangerouslySetInnerHTML={{ __html: skeleton }} />
  if (!plan.value || !selection || outcome.value || signIn.value) {
    const result = outcome.value
    const login = !result && !!plan.value && signIn.value
    const href = login ? M.signInHref(config.prefix || '', location.pathname + location.search) : result ? manage : config.home_url
    const mark = result ? stateMarks[result.state] : login ? stateMarks.login : stateMarks.unavailable
    const number = result?.number ? t('order_number', { number: result.number }) : ''
    // A confirmed delivery leads with the confirmation. Other states keep the order number as the title and explain it below.
    const confirmed = result?.state === 'active'
    const paid = confirmed || result?.state === 'paid'
    const lead = confirmed ? number : t(result ? 'purchase_' + result.state : login ? 'purchase_login' : unavailable.value)
    return <div class="merqa-co-grid merqa-co-grid--single"><div class="merqa-co-main">
      <section class="merqa-co-state-card" role="status">
        <span class={'merqa-co-state-icon' + (mark.tone ? ' merqa-co-state-icon--' + mark.tone : '')}><Icon name={mark.icon} /></span>
        <h1 ref={heading} tabIndex={-1} class="merqa-co-title">{confirmed ? t('purchase_active') : number || t('purchase_title')}</h1>
        {lead && <p class="merqa-co-state-muted">{lead}</p>}
        {paid && recap.value && <div class="merqa-co-purchase__recap">
          <p class="merqa-co-purchase__recap-title">{recap.value.title}</p>
          <p class="merqa-co-hint">{recap.value.detail}</p>
          <dl class="merqa-co-totals">
            <dt>{t('total')}</dt><dd>{recap.value.total}</dd>
            <dt>{t('purchase_next')}</dt><dd>{recap.value.next}</dd>
          </dl>
        </div>}
        <div class="merqa-co-state-actions">
          <a class="merqa-co-button-link" href={href}>{t(login ? 'sign_in' : result ? 'purchase_manage' : 'continue')}</a>
          {paid && <a class="merqa-co-ty-secondary" href={config.home_url}>{t('continue')}</a>}
        </div>
      </section>
      <FooterSlot />
    </div></div>
  }
  return <Enrollment api={api} form={M.localizeForm(config.form, t)} t={t} locale={locale} plan={plan.value}
    selection={selection} manage={manage} onLogin={() => { signIn.value = true }} onResult={(result, shown) => { recap.value = shown; outcome.value = result }} />
}

// Each outcome reads at a glance, in the cart checkout's state-card grammar.
const stateMarks: Record<PaymentOutcome['state'] | 'login' | 'unavailable', { icon: Parameters<typeof Icon>[0]['name']; tone?: 'accent' | 'error' }> = {
  active: { icon: 'circleCheck', tone: 'accent' }, paid: { icon: 'circleCheck', tone: 'accent' },
  verify: { icon: 'lock' }, pending: { icon: 'clock' }, unknown: { icon: 'clock' },
  declined: { icon: 'alert', tone: 'error' }, login: { icon: 'lock' }, unavailable: { icon: 'alert' },
}

type EnrollmentProps = {
  api: Api; form: CheckoutForm; t: T; locale: string; plan: Plan; selection: Selection
  manage: string; onLogin(): void; onResult(result: PaymentOutcome, recap: Recap | null): void
}

function Enrollment({ api, form, t, locale, plan, selection, manage, onLogin, onResult }: EnrollmentProps) {
  const stripe = form.payment_methods.find(m => m.component === 'stripe')?.config
  const paymentError = t('payment_unavailable')
  const busy = useSignal(false)
  const errors = useSignal<Record<string, string>>({})
  const values = useSignal<Store['values']['value']>({
    shipping_address: { country: M.countries(form, 'shipping')[0]?.code || '' }, billing_address: {}, additional_fields: {},
  })
  const shipping = values.value.shipping_address
  const fields = M.addressFields(form, shipping.country).filter(f => f.key !== 'email' && !f.key.includes('/'))
  const store = {
    t, form, errors, values, busy, fieldChanged() {},
    setField(_group: string, key: string, value: unknown) {
      const current = values.value.shipping_address
      const address = { ...current, [key]: value }
      if (key === 'country') address.state = M.carryState(form, String(value), current.state || '')
      values.value = { ...values.value, shipping_address: address }
      message.value = ''
    },
  }
  const offer = useSignal<Offer | null>(null)
  const message = useSignal('')
  const accepted = useSignal(false)
  const card = useSignal<Card | null>(null)
  const host = useRef<HTMLDivElement>(null)
  const quote = offer.value?.quote
  const payHeading = useRef<HTMLHeadingElement>(null)
  const delivery = useRef<HTMLElement>(null)
  const submitArea = useRef<HTMLDivElement>(null)
  const reopened = useRef(false)
  const format = (value: number) => M.money(value, quote?.currency || plan.currency, 2, locale)
  const applied = quote || plan
  const subtotal = purchaseSubtotal(plan, quote)
  const percent = new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 2 }).format(applied.discount_bps / 10000)
  const variant = plan.variant_id > 0 ? plan.variant_title || t('purchase_variant', { id: plan.variant_id }) : ''
  const next = quote && new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeStyle: 'short', timeZone: offer.value?.input.timezone }).format(new Date(quote.next_due_at))

  useEffect(() => {
    if (!quote || !host.current) return
    // The card field comes next in the form. The summary announces the new total through its live region.
    payHeading.current?.focus()
    let disposed = false
    void mountCard(host.current, stripe || {}, locale, paymentError).then(mounted => {
      if (disposed) mounted.destroy()
      else card.value = mounted
    }).catch(() => { if (!disposed) message.value = paymentError })
    return () => { disposed = true; card.peek()?.destroy(); card.value = null }
  }, [quote])

  // A rejected quote expands the address form above the alert. Keep the message and retry button in view.
  useEffect(() => {
    if (message.value) submitArea.current?.scrollIntoView({ block: 'nearest' })
  }, [message.value])

  // Edit address removes its own button: put focus on the first address field. Only that click sets the flag, so the first render does not take focus.
  useEffect(() => {
    if (quote || !reopened.current) return
    reopened.current = false
    delivery.current?.querySelector<HTMLElement>('input, select, textarea')?.focus()
  }, [quote])

  function edit() {
    offer.value = null
    accepted.value = false
    message.value = ''
  }

  async function review() {
    const address: Address = {}
    for (const f of fields) address[f.key] = String(shipping[f.key] || '').trim()
    const input = { address, timezone: Intl.DateTimeFormat().resolvedOptions().timeZone, plan_id: selection.plan_id, quantity: selection.quantity }
    const { status, body } = await api('POST', contracts + '/quote', input)
    if (status === 401) return onLogin()
    const q: Quote | undefined = body?.data
    if (status === 200 && q?.quote_digest && q.plan_id === input.plan_id && q.quantity === input.quantity) {
      offer.value = { input, quote: q }
      return
    }
    message.value = t(!status || status >= 500 ? 'network' : body?.error?.code === 'out_of_stock' ? 'purchase_stock' : 'purchase_address')
  }

  async function pay({ input, quote }: Offer) {
    if (!accepted.value || !card.value) return
    const idempotency_key = crypto.randomUUID()
    const payment_method = await card.value.paymentMethod()
    // On reload or a return from the bank, direct the customer to their orders.
    // Neither the address, payment method nor any client secret goes in history.
    history.replaceState({ ...history.state, purchaseSent: true }, '')
    const answer = await api('POST', contracts + '/checkout', {
      ...input, quote_digest: quote.quote_digest, payment_method, accept_recurring: true, idempotency_key,
    })
    if (answer.status === 401 || answer.body?.error?.code === 'purchase_changed' || answer.body?.error?.code === 'purchase_unavailable') {
      history.replaceState({ ...history.state, purchaseSent: false }, '')
      if (answer.status === 401) return onLogin()
      edit()
      message.value = t(answer.body.error.code)
      return
    }
    const shown = {
      title: plan.product_title, total: format(quote.total), next: next || '',
      detail: [variant, t('quantity', { count: input.quantity }), t('purchase_frequency', { weeks: quote.weeks })].filter(Boolean).join(' · '),
    }
    onResult(await finishPayment(api, answer, action => authenticate(action, locale, paymentError, stripe)), shown)
  }

  async function submit() {
    if (busy.value) return
    busy.value = true
    message.value = ''
    try {
      if (offer.value) await pay(offer.value)
      else await review()
    } catch (error) {
      if (history.state?.purchaseSent) onResult({ state: 'unknown' }, null)
      else message.value = error instanceof Error && offer.value ? error.message : t('load_failed')
    } finally { busy.value = false }
  }

  const address = offer.value?.input.address
  return <div class="merqa-co-grid merqa-co-purchase">
    <div class="merqa-co-main">
      <form class="merqa-co-form" onSubmit={event => { event.preventDefault(); void submit() }}>
        <section ref={delivery} class="merqa-co-card">
          <div class="merqa-co-card__head">
            <h2 class="merqa-co-card__title">{t('delivery')}</h2>
            {quote && <button type="button" class="merqa-co-link-button merqa-co-card__link" disabled={busy.value} onClick={() => { reopened.current = true; edit() }}>{t('purchase_edit')}</button>}
          </div>
          {address ? <div>
            <strong>{address.first_name} {address.last_name}</strong>
            <p class="merqa-co-hint">{[address.company, address.address_1, address.address_2, address.city, address.state, address.postcode, address.country].filter(Boolean).join(', ')}</p>
          </div> : <Fields store={store} group="shipping_address" fields={fields} kind="shipping" />}
        </section>
        {quote && <section class="merqa-co-card">
          <div class="merqa-co-card__head"><h2 ref={payHeading} tabIndex={-1} class="merqa-co-card__title">{t('payment')}</h2></div>
          <div class="merqa-co-testnote"><Icon name="info" small /><p>{t('purchase_test')}</p></div>
          <div class="merqa-co-purchase__card" ref={host} />
        </section>}
        {/* The agreement reads as one unit: the consent with its amounts first, the store's terms and the reminder promise below it. */}
        {quote && <section class="merqa-co-purchase__consent">
          <label class="merqa-co-check">
            <input type="checkbox" required checked={accepted.value} disabled={busy.value}
              onChange={e => { accepted.value = e.currentTarget.checked }} />
            <span>{t('purchase_consent', { weeks: quote.weeks, unit: format(quote.unit), shipping: format(quote.shipping), total: format(quote.total) })}</span>
          </label>
          <div class="merqa-co-purchase__fine">
            <p class="merqa-co-purchase__terms">{quote.terms}</p>
            <p>{t('purchase_notice')} <a href={manage}>{t('purchase_manage')}</a></p>
          </div>
        </section>}
        <div class="merqa-co-pay" ref={submitArea}>
          {message.value && <div role="alert" class="merqa-co-banner">
            <Icon name="alert" class="merqa-co-banner__icon" />
            <div class="merqa-co-banner__text"><span>{message.value}</span></div>
          </div>}
          <button type="submit" class="merqa-co-submit" aria-busy={busy.value} disabled={busy.value || Boolean(quote && (!card.value || !accepted.value))}>
            {quote ? t('purchase_pay', { amount: format(quote.total) }) : t('purchase_review')}
          </button>
        </div>
      </form>
      <FooterSlot />
    </div>
    <aside class="merqa-co-aside">
      <section class="merqa-co-aside__inner" aria-live="polite">
        <p class="merqa-co-purchase__kicker">{t('purchase_title')}</p>
        <h1 class="merqa-co-ty-hero__title">{plan.product_title}</h1>
        <div class="merqa-co-ty-hero__eyebrow">
          {variant && <span>{variant}</span>}
          <span>{t('quantity', { count: selection.quantity })}</span>
        </div>
        <div class="merqa-co-purchase__tags">
          <span class="merqa-co-purchase__tag">{t('purchase_frequency', { weeks: applied.weeks })}</span>
          {applied.discount_bps > 0 && <span class="merqa-co-purchase__tag merqa-co-purchase__tag--saving">{t('purchase_discount', { percent })}</span>}
        </div>
        <dl class="merqa-co-totals">
          <dt>{t('purchase_unit')}</dt><dd>{format(applied.unit)}</dd>
          {subtotal !== null && <><dt>{t('subtotal')}</dt><dd>{format(subtotal)}</dd></>}
          {quote && <>
            <dt>{t('shipping')}</dt><dd>{format(quote.shipping)}</dd>
            <dt>{t('tax')}</dt><dd>{format(quote.tax)}</dd>
          </>}
        </dl>
        {quote ? <>
          <div class="merqa-co-grand">
            <span class="merqa-co-grand__label">{t('purchase_due')}</span>
            <span class="merqa-co-grand__amount"><span class="merqa-co-grand__currency">{quote.currency}</span>{format(quote.total)}</span>
          </div>
          <div class="merqa-co-purchase__next">
            <Icon name="clock" small />
            <div>
              <p class="merqa-co-hint">{t('purchase_next')}</p>
              <time dateTime={quote.next_due_at}>{next}</time>
              <p class="merqa-co-purchase__zone">{offer.value?.input.timezone}</p>
            </div>
          </div>
        </> : <p class="merqa-co-purchase__preview merqa-co-hint">{t('purchase_preview')}</p>}
      </section>
    </aside>
  </div>
}
