// A subscription bought on the checkout page (page/App.tsx). The form, its checks, payment section and layout are the cart
// checkout's own; this file draws only what a subscription adds: its product's terms, the agreement and the outcome.
// A purchase plan never reads or writes the cart, even on an invalid link.
import { useSignal } from '@preact/signals'
import type { ComponentChildren } from 'preact'
import { useEffect, useMemo, useRef } from 'preact/hooks'

import { purchaseApi } from '../api'
import * as M from '../model'
import { App, Summary, useWide, type Slots } from '../page/App'
import type { PageConfig } from '../page/store'
import { translator, type T } from '../strings'
import { FooterSlot } from '../ui/footer'
import { Icon } from '../ui/icons'
import { planQuery, purchaseMoney, purchaseSelection, purchaseSubtotal, realSaving, restoredOutcome, sampleMethod, subscriptionHref, zoneName, type Plan, type PaymentOutcome } from './model'
import { chargeTime, purchaseStore, type PurchaseStore, type Recap } from './store'
import { purchaseStrings, sampleStrings } from './strings'
import './purchase.css'

type Selection = NonNullable<ReturnType<typeof purchaseSelection>>
type Props = { config: PageConfig; query: URLSearchParams; root: HTMLElement; skeleton: string }
// The words of both kinds of subscription checkout: only a sample store's page draws the sample ones.
const words = { en: { ...purchaseStrings.en, ...sampleStrings.en }, de: { ...purchaseStrings.de, ...sampleStrings.de } }
type Mark = { icon: Parameters<typeof Icon>[0]['name']; tone?: 'accent' | 'error' }

// Each outcome reads at a glance, in the cart checkout's state-card grammar.
const stateMarks: Record<PaymentOutcome['state'] | 'login' | 'unavailable', Mark> = {
  active: { icon: 'circleCheck', tone: 'accent' }, paid: { icon: 'circleCheck', tone: 'accent' },
  verify: { icon: 'lock' }, pending: { icon: 'clock' }, unknown: { icon: 'clock' },
  declined: { icon: 'alert', tone: 'error' }, login: { icon: 'lock' }, unavailable: { icon: 'alert' },
}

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
  const wide = useWide()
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
  const purchase = useMemo(() => plan.peek() && selection && purchaseStore({
    config, t, locale, api, sample, plan: plan.peek()!, quantity: selection.quantity,
    async refresh() {
      const found = await offered(selection)
      if (found !== undefined) plan.value = found
      return plan.value
    },
    onLogin() { signIn.value = true },
    onResult(shownOutcome, shown) {
      // The outcome survives a reload. The email, the address, the card and every amount stay out of history.
      history.replaceState({ ...history.state, purchaseSent: true, purchaseOutcome: shownOutcome }, '')
      recap.value = shown
      outcome.value = shownOutcome
    },
  }), [Boolean(plan.value)])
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
  if (!plan.value || !purchase) {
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
      <aside class="merqa-co-aside"><div class="merqa-co-aside__inner"><Summary store={purchase.store} wide={wide.value} slots={slots({ t, locale, purchase, list, sample: Boolean(sample) })} /></div></aside>
    </div>
  }
  return <PurchaseForm t={t} locale={locale} purchase={purchase} list={list} sample={Boolean(sample)} root={root} skeleton={skeleton} />
}

type View = { t: T; locale: string; purchase: PurchaseStore; list: string; sample: boolean }

/** The cart checkout's page with the subscription's own words in it. */
function PurchaseForm({ root, skeleton, ...view }: View & Pick<Props, 'root' | 'skeleton'>) {
  useEffect(() => view.purchase.dispose, [])
  return <App store={view.purchase.store} root={root} skeleton={skeleton} slots={slots(view)} />
}

function slots({ t, purchase, list, ...view }: View): Slots {
  const quote = purchase.offer.value?.quote
  return {
    notice: purchase.existing.value && <div class="merqa-co-banner merqa-co-banner--info" role="status">
      <Icon name="info" class="merqa-co-banner__icon" />
      <div class="merqa-co-banner__text"><span>{t('purchase_existing')}</span><a class="merqa-co-purchase__link" href={list}>{t('purchase_manage')}</a></div>
    </div>,
    line: <Line t={t} purchase={purchase} list={list} {...view} />,
    priced: purchaseSubtotal(purchase.plan.value, quote) !== null,
    total: t(quote ? 'purchase_due' : 'total'),
    due: quote && <Due t={t} purchase={purchase} list={list} {...view} />,
    agreement: quote && <Agreement t={t} purchase={purchase} list={list} {...view} />,
  }
}

/** Under the product: how often it comes, what one costs, and a saving only when it is real. */
function Line({ t, locale, purchase }: View) {
  const plan = purchase.plan.value
  const quote = purchase.offer.value?.quote
  const applied = quote || plan
  const amount = (value: number) => purchaseMoney(value, applied.currency, locale).text
  const saving = realSaving(plan, quote)
  const once = saving > 0 ? amount(plan.one_time_unit!) : ''
  return <>
    <span class="merqa-co-item__meta merqa-co-purchase__unit">{t('purchase_unit')}{' '}
      {once && <><span class="merqa-co-visually-hidden">{t('purchase_once', { amount: once })}</span><s aria-hidden="true">{once}</s></>}
      <span>{amount(applied.unit)}</span>
    </span>
    <span class="merqa-co-purchase__tags">
      <span class="merqa-co-purchase__tag">{t('purchase_frequency', { count: applied.weeks })}</span>
      {saving > 0 && <span class="merqa-co-purchase__tag merqa-co-purchase__tag--saving">
        {t('purchase_saving', { percent: new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 0 }).format(saving / 100) })}
      </span>}
    </span>
  </>
}

/** Under the total: the one it replaces, then when and how much it repeats. */
function Due({ t, locale, purchase, sample }: View) {
  const { input, quote } = purchase.offer.value!
  const change = purchase.revised.value
  const zone = zoneName(input.timezone, locale, new Date(quote.next_due_at))
  return <>
    {change?.changes.some(c => c.key === 'total') && <p class="merqa-co-purchase__was merqa-co-purchase__was--total">{t('purchase_was', { value: purchaseMoney(change.before.total, change.before.currency, locale).text })}</p>}
    <div class="merqa-co-purchase__next">
      <Icon name="clock" small />
      <div>
        <p class="merqa-co-hint">{t(sample ? 'sample_next' : 'purchase_next')}</p>
        <time dateTime={quote.next_due_at}>{chargeTime(quote.next_due_at, input.timezone, locale)}</time>
        {zone && <p class="merqa-co-purchase__zone">{zone}</p>}
        {!sample && <p class="merqa-co-purchase__expected">{t('purchase_next_total', { amount: purchaseMoney(quote.total, quote.currency, locale).text })}</p>}
      </div>
    </div>
  </>
}

const labels = { unit: 'purchase_unit', shipping: 'shipping', tax: 'tax', total: 'purchase_due', weeks: 'purchase_schedule', terms: 'purchase_terms' }

/** Right above the box the customer ticks: what a new quote changed, the store's terms and the reminder promise. */
function Agreement({ t, locale, purchase, list, sample }: View) {
  const { quote } = purchase.offer.value!
  const change = purchase.revised.value
  const box = useRef<HTMLDivElement>(null)
  // A new quote after a refused payment: read out what changed before the customer agrees again.
  useEffect(() => { if (change) box.current?.focus() }, [change])
  const money = (value: number, currency: string) => purchaseMoney(value, currency, locale).text
  const frequency = (count: number) => t('purchase_frequency', { count })
  return <>
    {change && <div ref={box} tabIndex={-1} role="status" class="merqa-co-banner merqa-co-banner--info merqa-co-purchase__revised">
      <Icon name="info" class="merqa-co-banner__icon" />
      <div class="merqa-co-purchase__revised-body">
        <p>{t(change.changes.length ? 'purchase_changed' : 'purchase_refreshed')}</p>
        {change.changes.length > 0 && <>
          <p class="merqa-co-purchase__revised-title">{t('purchase_changes')}</p>
          <dl class="merqa-co-purchase__changes">
            {change.changes.map(c => <div key={c.key}>
              <dt>{t(labels[c.key])}</dt>
              {c.key === 'terms' ? <dd>{t('purchase_terms_updated')}</dd> : <dd>
                <span class="merqa-co-purchase__was">{t('purchase_was', { value: c.key === 'weeks' ? frequency(c.before) : money(c.before, change.before.currency) })}</span>
                <strong>{c.key === 'weeks' ? frequency(c.after) : money(c.after, quote.currency)}</strong>
              </dd>}
            </div>)}
          </dl>
        </>}
      </div>
    </div>}
    <div class="merqa-co-purchase__fine">
      {quote.terms && <div>
        <p class="merqa-co-purchase__terms-title">{t('purchase_terms')}</p>
        <p class="merqa-co-purchase__terms" dir="auto">{quote.terms}</p>
      </div>}
      <p>{!sample && t('purchase_notice') + ' '}<a href={list}>{t('purchase_manage')}</a></p>
    </div>
  </>
}
