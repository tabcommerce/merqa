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
import { contracts, finishPayment, planQuery, purchaseSelection, purchaseSubtotal, type Plan, type PaymentOutcome, type Quote } from './model'
import { authenticate, mountCard } from './stripe'
import { purchaseStrings } from './strings'
import './purchase.css'

type Card = Awaited<ReturnType<typeof mountCard>>
type Selection = NonNullable<ReturnType<typeof purchaseSelection>>
type Offer = { input: { plan_id: string; quantity: number; address: Address; timezone: string }; quote: Quote }
type Props = { config: PageConfig; query: URLSearchParams; root: HTMLElement; skeleton: string }

export function PurchaseCheckout({ config, query, root, skeleton }: Props) {
  const locale = (config.locale || config.locale_code || 'en').replace(/_/g, '-')
  const t = useMemo(() => translator(config.strings, locale, purchaseStrings), [config])
  const api = useMemo(() => purchaseApi(config), [config])
  const selection = useMemo(() => purchaseSelection(query), [query])
  const plan = useSignal<Plan | null>(null)
  const outcome = useSignal<PaymentOutcome | null>(history.state?.purchaseSent ? { state: 'unknown' } : null)
  const signIn = useSignal(!config.signed_in)
  const loading = useSignal(Boolean(selection && !outcome.value))
  const unavailable = useSignal('purchase_unavailable')
  const manage = (config.prefix || '') + '/account/orders?view=subscriptions'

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
    return <div class="merqa-co-grid merqa-co-grid--single"><div class="merqa-co-main">
      <section class="merqa-co-state-card" role="status">
        <h1 class="merqa-co-title">{result?.number ? t('order_number', { number: result.number }) : t('purchase_title')}</h1>
        <p class="merqa-co-state-muted">{t(result ? 'purchase_' + result.state : login ? 'purchase_login' : unavailable.value)}</p>
        <a class="merqa-co-button-link" href={href}>{t(login ? 'sign_in' : result ? 'purchase_manage' : 'continue')}</a>
      </section>
      <FooterSlot />
    </div></div>
  }
  return <Enrollment api={api} form={M.localizeForm(config.form, t)} t={t} locale={locale} plan={plan.value}
    selection={selection} manage={manage} onLogin={() => { signIn.value = true }} onResult={result => { outcome.value = result }} />
}

type EnrollmentProps = {
  api: Api; form: CheckoutForm; t: T; locale: string; plan: Plan; selection: Selection
  manage: string; onLogin(): void; onResult(result: PaymentOutcome): void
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
  const summary = useRef<HTMLElement>(null)
  const format = (value: number) => M.money(value, quote?.currency || plan.currency, 2, locale)
  const applied = quote || plan
  const subtotal = purchaseSubtotal(plan, quote)
  const percent = new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 2 }).format(applied.discount_bps / 10000)

  useEffect(() => {
    if (!quote || !host.current) return
    summary.current?.focus()
    let disposed = false
    void mountCard(host.current, stripe || {}, locale, paymentError).then(mounted => {
      if (disposed) mounted.destroy()
      else card.value = mounted
    }).catch(() => { if (!disposed) message.value = paymentError })
    return () => { disposed = true; card.peek()?.destroy(); card.value = null }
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
    onResult(await finishPayment(api, answer, action => authenticate(action, locale, paymentError, stripe)))
  }

  async function submit() {
    if (busy.value) return
    busy.value = true
    message.value = ''
    try {
      if (offer.value) await pay(offer.value)
      else await review()
    } catch (error) {
      if (history.state?.purchaseSent) onResult({ state: 'unknown' })
      else message.value = error instanceof Error && offer.value ? error.message : t('load_failed')
    } finally { busy.value = false }
  }

  const address = offer.value?.input.address
  return <div class="merqa-co-grid merqa-co-purchase">
    <div class="merqa-co-main">
      <form class="merqa-co-form" onSubmit={event => { event.preventDefault(); void submit() }}>
        <section class="merqa-co-card">
          <div class="merqa-co-card__head">
            <h2 class="merqa-co-card__title">{t('delivery')}</h2>
            {quote && <button type="button" class="merqa-co-link-button merqa-co-card__link" disabled={busy.value} onClick={edit}>{t('purchase_edit')}</button>}
          </div>
          {address ? <div>
            <strong>{address.first_name} {address.last_name}</strong>
            <p class="merqa-co-hint">{[address.company, address.address_1, address.address_2, address.city, address.state, address.postcode, address.country].filter(Boolean).join(', ')}</p>
          </div> : <Fields store={store} group="shipping_address" fields={fields} kind="shipping" />}
        </section>
        {quote && <section class="merqa-co-pay">
          <h2 class="merqa-co-card__title">{t('payment')} · Stripe</h2>
          <p class="merqa-co-hint">{t('purchase_test')}</p>
          <div class="merqa-co-purchase__card" ref={host} />
          <div class="merqa-co-purchase__terms">{quote.terms}</div>
          <label class="merqa-co-check">
            <input type="checkbox" required checked={accepted.value} disabled={busy.value}
              onChange={e => { accepted.value = e.currentTarget.checked }} />
            <span>{t('purchase_consent', { weeks: quote.weeks, unit: format(quote.unit), shipping: format(quote.shipping), total: format(quote.total) })}</span>
          </label>
          <p class="merqa-co-hint">{t('purchase_notice')} <a href={manage}>{t('purchase_manage')}</a></p>
        </section>}
        <div class="merqa-co-pay">
          {message.value && <div role="alert" class="merqa-co-banner">{message.value}</div>}
          <button type="submit" class="merqa-co-submit" aria-busy={busy.value} disabled={busy.value || Boolean(quote && (!card.value || !accepted.value))}>
            {quote ? t('purchase_pay', { amount: format(quote.total) }) : t('purchase_review')}
          </button>
        </div>
      </form>
      <FooterSlot />
    </div>
    <aside class="merqa-co-aside">
      <section ref={summary} class="merqa-co-aside__inner" tabIndex={-1} aria-live="polite">
        <div class="merqa-co-ty-hero__eyebrow"><span>{t('purchase_title')}</span><span>{t('purchase_frequency', { weeks: applied.weeks })}</span></div>
        <h1 class="merqa-co-ty-hero__title">{plan.product_title}</h1>
        <div class="merqa-co-ty-hero__eyebrow">
          <span>{t('quantity', { count: selection.quantity })}</span>
          {plan.variant_id > 0 && <span>{plan.variant_title || t('purchase_variant', { id: plan.variant_id })}</span>}
          {applied.discount_bps > 0 && <span class="merqa-co-totals__saving">{t('purchase_discount', { percent })}</span>}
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
            <p class="merqa-co-hint">{t('purchase_next')}</p>
            <time dateTime={quote.next_due_at}>{new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeStyle: 'short', timeZone: offer.value?.input.timezone }).format(new Date(quote.next_due_at))}</time>
            <p class="merqa-co-hint">{offer.value?.input.timezone}</p>
          </div>
        </> : <p class="merqa-co-purchase__next merqa-co-hint">{t('purchase_preview')}</p>}
      </section>
    </aside>
  </div>
}
