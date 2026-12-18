import { Banner, Button, Card, Checkbox, DateField, Empty, FormLayout, Layout, Modal, Skeleton, SkeletonDisplayText, SkeletonText, useToast, type ModalAction } from '@project-w/storefront-ui'
import { ChevronRight, CircleCheck, CirclePause, CircleX, Clock, CreditCard, Info, MapPin, Repeat, TriangleAlert, type LucideIcon } from 'lucide-react'
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'

import { authenticate, mountCard } from '../../../checkout/src/purchase/stripe'
import { addressLines, toPayload } from '../address'
import { ApiError, errorText } from '../api'
import { ChallengeSlot } from '../code'
import { useApp } from '../context'
import { date, money } from '../format'
import { href } from '../routes'
import {
  availableChanges, cardSubmission, chargeDate, chargeParts, followPayment, localDay, needsConsent, scheduleDays, zoneName,
  type Contract, type Operation, type Purchases, type Quote, type Schedule,
} from '../subscriptions'
import { LoadError, StateLine, useLoad, useTitle } from '../ui'
import { AddressFields } from './Profile'

// Two levels and one task at a time: the list has a card per subscription with one Manage link; a subscription's own
// page (?view=subscriptions&subscription=<id>) shows what comes next and what can change; each change opens a short
// dialog for that one task, which asks again before it charges, changes the limits or cancels.

/** The actions that fix a blocked subscription: its page offers the one that applies above everything else. */
const LEAD: Operation[] = ['payment', 'retry', 'authorize', 'resume']

const STATES: Record<string, [LucideIcon, string]> = {
  active: [CircleCheck, 'success'], paused: [CirclePause, 'attention'], pending: [Clock, 'attention'], cancelled: [CircleX, ''],
}

export function SubscriptionsView({ id }: { id?: string }) {
  const { api, config, t } = useApp()
  const load = useLoad(() => api.purchases(), [])
  const [notice, setNotice] = useState('')
  const root = useRef<HTMLDivElement>(null)
  const shown = useRef(id)
  const data = load.data
  const contract = id ? data?.contracts.find((c) => c.id === id) : undefined
  useTitle(contract?.product_title || t('subscriptions.title'))

  // The address changes within this document (the card field needs its policy), so the router does not move focus:
  // a subscription's page focuses its heading, and back on the list the Manage link it came from.
  useEffect(() => {
    if (shown.current === id) return
    const from = shown.current
    shown.current = id
    setNotice('')
    const link = !id && from ? root.current?.querySelector<HTMLElement>(`[data-manage-subscription="${CSS.escape(from)}"]`) : null
    const heading = root.current?.querySelector<HTMLElement>('h1')
    if (heading) heading.tabIndex = -1
    ;(link ?? heading)?.focus()
  }, [id])

  let content: ReactNode
  if (!data) {
    content = load.loading ? (id ? <DetailSkeleton /> : <ListSkeleton />)
      : <><h1 className="merqa-ac-title">{t('subscriptions.title')}</h1><LoadError error={load.error} onRetry={load.reload} /></>
  } else if (id) {
    content = contract
      ? <Detail key={contract.id} contract={contract} catalog={data} notice={notice} refresh={(message = '') => { setNotice(message); load.reload() }} />
      : <Card><Empty heading={t('subscriptions.not_found')} action={{ content: t('subscriptions.title'), url: href({ name: 'subscriptions' }, config.prefix) }} /></Card>
  } else {
    content = <>
      <h1 className="merqa-ac-title">{t('subscriptions.title')}</h1>
      {data.contracts.length
        ? <ul className="merqa-ac-subs">{data.contracts.map((c) => <Overview key={c.id} contract={c} catalog={data} />)}</ul>
        : <Card><Empty heading={t('subscriptions.empty')} action={{ content: t('account.start_shopping'), url: config.home_url }} /></Card>}
    </>
  }
  return <div ref={root} className="merqa-ac-stack merqa-ac-subs-page">{content}</div>
}

/** What the list and a subscription's page both say about it. */
function useSummary(c: Contract, catalog: Purchases) {
  const { config, t } = useApp()
  const actions = availableChanges(c).filter((action) =>
    config.preview || catalog.stripe_publishable_key || (action !== 'card' && action !== 'retry'))
  const status = c.status === 'active' && c.block_reason ? 'paused' : c.status
  const problem = actions.includes('authorize') ? 'changed' : c.block_reason === 'payment_declined' ? 'declined'
    : actions.includes('resume') ? 'new_date' : 'contact'
  const alert = c.processing ? t('subscriptions.processing') : c.block_reason && c.status !== 'cancelled' ? t('subscriptions.' + problem) : ''
  const lead = actions.find((action) => LEAD.includes(action))
  return {
    actions,
    status,
    title: c.product_title || t('subscriptions.product', { number: c.product_id }),
    quantity: t('order.quantity', { count: c.quantity }),
    weeks: t('subscriptions.weeks', { count: c.weeks }),
    /** The charge that comes next: none while the subscription is paused, blocked or ended. */
    next: status === 'active' && c.next_due_at ? c.next_due_at : '',
    alert,
    lead,
    /** What the customer reads about a blocked subscription, with the action that fixes it. */
    help: alert || (lead === 'resume' ? t('subscriptions.new_date') : lead === 'payment' ? t('subscriptions.continue', { number: c.payment_order }) : ''),
    /** A payment under way only needs following; anything else needs the customer. */
    tone: lead === 'payment' || c.processing ? 'info' as const : 'warning' as const,
    price: (n: number) => money(n, c.currency, 2, config.locale),
  }
}

type Summary = ReturnType<typeof useSummary>

function Status({ summary: s }: { summary: Summary }) {
  const { t } = useApp()
  const [icon, tone] = STATES[s.status] ?? [Clock, '']
  return <StateLine icon={icon} tone={tone} label={t('subscriptions.' + s.status)} />
}

/** DateTile is a day as a small calendar leaf: the month over the day, or an icon when nothing is scheduled. */
function DateTile({ parts, icon: Icon = CirclePause }: { parts: { month: string; day: string } | null; icon?: LucideIcon }) {
  return parts ? (
    <span className="merqa-ac-tile" aria-hidden="true">
      <span className="merqa-ac-tile__month">{parts.month}</span>
      <span className="merqa-ac-tile__day">{parts.day}</span>
    </span>
  ) : <span className="merqa-ac-tile merqa-ac-tile--none" aria-hidden="true"><Icon size={20} strokeWidth={1.75} /></span>
}

/** When, in the contract's zone: the weekday and date, then the time and the zone's name. */
function useWhen(c: Contract, value: string) {
  const { config } = useApp()
  return useMemo(() => {
    if (!value) return null
    const parts = chargeParts(value, c.timezone, config.locale)
    // The browser does not know the zone: the exact instant, and the zone as the store names it.
    return parts ? { ...parts, meta: `${parts.time} · ${parts.zone}` } : { month: '', day: '', date: chargeDate(value, c.timezone, config.locale), meta: c.timezone, unknown: true }
  }, [c.timezone, config.locale, value])
}

function NextCharge({ contract: c, summary: s, size }: { contract: Contract; summary: Summary; size: 'small' | 'large' }) {
  const { t } = useApp()
  const when = useWhen(c, s.next)
  return (
    <div className={`merqa-ac-next merqa-ac-next--${size}`}>
      <DateTile parts={when && !('unknown' in when) ? when : null} icon={s.status === 'cancelled' ? CircleX : CirclePause} />
      <div className="merqa-ac-next__text">
        <span className="merqa-ac-next__label">{t('subscriptions.next')}</span>
        {when ? <>
          <span className="merqa-ac-next__date">{when.date}</span>
          <span className="merqa-ac-next__meta">{when.meta}</span>
        </> : <span className="merqa-ac-next__date merqa-ac-next__date--none">{t('subscriptions.none')}</span>}
      </div>
    </div>
  )
}

/** One subscription in the list: what it is, where it stands, when it charges next, and the one way in. */
function Overview({ contract: c, catalog }: { contract: Contract; catalog: Purchases }) {
  const { config, t } = useApp()
  const s = useSummary(c, catalog)
  const id = useId()
  return (
    <li className="merqa-ac-subcard">
      <Card>
        <article className="merqa-ac-subcard__inner" aria-labelledby={id}>
          <div className="merqa-ac-subcard__what">
            <Status summary={s} />
            <h2 id={id} className="merqa-ac-subcard__title">{s.title}</h2>
            <p className="merqa-ac-subcard__plan">{s.quantity} · {s.weeks}</p>
          </div>
          <NextCharge contract={c} summary={s} size="small" />
          {s.help && <p className={'merqa-ac-subcard__alert' + (s.tone === 'info' ? ' merqa-ac-subcard__alert--info' : '')}>
            {s.tone === 'info' ? <Info size={16} aria-hidden="true" /> : <TriangleAlert size={16} aria-hidden="true" />}
            <span>{s.help}</span>
          </p>}
          <div className="merqa-ac-subcard__action">
            <Button variant={s.lead ? 'primary' : 'secondary'} fullWidth asChild>
              <a href={href({ name: 'subscriptions', id: c.id }, config.prefix)} data-manage-subscription={c.id} aria-describedby={id}>
                {t('subscriptions.manage')}
              </a>
            </Button>
          </div>
        </article>
      </Card>
    </li>
  )
}

type DetailProps = { contract: Contract; catalog: Purchases; notice: string; refresh: (message?: string) => void }

/**
 * A subscription's own page. The main column holds what comes next and what the customer changes, with pausing and
 * cancelling apart at its end; the side column holds the agreed limits and the orders so far.
 */
function Detail({ contract: c, catalog, notice, refresh }: DetailProps) {
  const { config, t } = useApp()
  const s = useSummary(c, catalog)
  const [op, setOp] = useState<Operation | null>(null)
  const ids = useId()
  const has = (action: Operation) => s.actions.includes(action)
  const start = (action: Operation) => () => setOp(action)
  const lines = addressLines(c.address, [])
  const stops = (['pause', 'cancel'] as const).filter(has)
  const title = useRef<HTMLHeadingElement>(null)
  const reloaded = useRef(false)
  // A change reloads the subscription. If it removed the button that opened the dialog (Cancel, Pause), focus would
  // fall to the page's start: it goes to the heading instead.
  useEffect(() => {
    if (!reloaded.current) { reloaded.current = true; return }
    if (!document.activeElement || document.activeElement === document.body) title.current?.focus({ preventScroll: true })
  }, [c])
  return (
    <>
      <header className="merqa-ac-subhead">
        <h1 ref={title} tabIndex={-1} className="merqa-ac-title">{s.title}</h1>
        <p className="merqa-ac-subhead__meta"><Status summary={s} /><span>{s.quantity}</span></p>
      </header>
      {notice && <div role="alert"><Banner tone="warning">{notice}</Banner></div>}
      {s.help && (
        <Banner tone={s.tone}>
          <div className="merqa-ac-sub-alert">
            <p>{s.help}</p>
            {s.lead && <Button variant="primary" data-action={s.lead} onClick={start(s.lead)}>{t('subscriptions.' + s.lead)}</Button>}
          </div>
        </Banner>
      )}
      <Layout>
        <Layout.Section>
          <Card title={t('subscriptions.schedule')}>
            <div className="merqa-ac-plan">
              <NextCharge contract={c} summary={s} size="large" />
              <div className="merqa-ac-plan__foot">
                <span className="merqa-ac-plan__repeat"><Repeat size={16} aria-hidden="true" />{s.weeks}</span>
                {(has('skip') || has('frequency')) && <div className="merqa-ac-plan__actions">
                  {has('skip') && <Button data-action="skip" onClick={start('skip')}>{t('subscriptions.skip')}</Button>}
                  {has('frequency') && <Button data-action="frequency" onClick={start('frequency')}>{t('subscriptions.frequency')}</Button>}
                </div>}
              </div>
            </div>
          </Card>
          <Card title={t('subscriptions.details')}>
            <ul className="merqa-ac-settings">
              <Setting icon={MapPin} label={t('order.shipping_address')} id={`${ids}-address`} action={has('address') ? 'address' : undefined} onStart={setOp}>
                <address className="merqa-ac-address">{lines.map((line, i) => <span key={i}>{line}</span>)}</address>
              </Setting>
              <Setting icon={CreditCard} label={t('order.payment')} id={`${ids}-card`} action={has('card') ? 'card' : undefined} onStart={setOp}>
                {t('subscriptions.card_on_file')}
              </Setting>
            </ul>
          </Card>
          {!!stops.length && (
            <Card title={t('subscriptions.stop_title')}>
              <ul className="merqa-ac-settings">
                {stops.map((action) => (
                  <li key={action} className="merqa-ac-stop">
                    <p>{t(action === 'pause' ? 'subscriptions.pause_help' : 'subscriptions.cancel_short')}</p>
                    {/* Cancelling stands last and asks again in its dialog before it stops the subscription. */}
                    <Button variant={action === 'cancel' ? 'plain' : 'secondary'} critical={action === 'cancel'} data-action={action} onClick={start(action)}>
                      {t('subscriptions.' + action)}
                    </Button>
                  </li>
                ))}
              </ul>
            </Card>
          )}
        </Layout.Section>
        <Layout.Section variant="oneThird">
          <Card title={t('subscriptions.terms')}>
            <div className="merqa-ac-limits">
              <div className="merqa-ac-limits__total">
                <span>{t('subscriptions.limit')}</span>
                <strong className="merqa-ac-num">{s.price(c.total_cap)}</strong>
              </div>
              <p>{t('subscriptions.caps', { unit: s.price(c.unit_cap), shipping: s.price(c.shipping_cap), total: s.price(c.total_cap) })}</p>
              {c.notice_total != null && <p>{t('subscriptions.noticed', { amount: s.price(c.notice_total) })}</p>}
              <p className="merqa-ac-sub-terms">{c.terms}</p>
              <p className="merqa-ac-meta">{t('subscriptions.accepted', { date: date(c.accepted_at, config.locale) })}</p>
            </div>
          </Card>
          {!!c.orders.length && (
            <Card title={t('account.order_history')}>
              <ul className="merqa-ac-sub-orders">
                {c.orders.map((number) => (
                  <li key={number}>
                    <a href={href({ name: 'order', id: number }, config.prefix)}>
                      <span>{t('order.title', { name: '#' + number })}</span>
                      <ChevronRight size={16} aria-hidden="true" />
                    </a>
                  </li>
                ))}
              </ul>
            </Card>
          )}
        </Layout.Section>
      </Layout>
      {op && <Step key={op} op={op} contract={c} catalog={catalog} summary={s} onClose={() => setOp(null)} onDone={(message) => { setOp(null); refresh(message) }} />}
    </>
  )
}

/** Setting is a row of a settings card: what it is, its value, and Change when the store allows it. */
function Setting({ icon: Icon, label, id, action, onStart, children }: {
  icon: LucideIcon; label: string; id: string; action?: Operation; onStart: (action: Operation) => void; children: ReactNode
}) {
  const { t } = useApp()
  return (
    <li className="merqa-ac-setting">
      <span className="merqa-ac-setting__icon" aria-hidden="true"><Icon size={18} strokeWidth={1.75} /></span>
      <div className="merqa-ac-setting__body">
        <span id={id} className="merqa-ac-setting__label">{label}</span>
        <div className="merqa-ac-setting__value">{children}</div>
      </div>
      {action && <Button variant="plain" data-action={action} aria-describedby={id} onClick={() => onStart(action)}>{t('subscriptions.change')}</Button>}
    </li>
  )
}

type CardField = Awaited<ReturnType<typeof mountCard>>

type StepProps = { op: Operation; contract: Contract; catalog: Purchases; summary: Summary; onClose: () => void; onDone: (message?: string) => void }

/**
 * Step is the dialog of one action: its form or confirmation, then, for a schedule change, the store's quote to
 * review before anything changes. Each opens from the contract's current values.
 */
function Step({ op, contract: c, catalog, summary: s, onClose, onDone }: StepProps) {
  const { api, config, t } = useApp()
  const toast = useToast()
  const { locale, preview } = config
  const days = useMemo(() => scheduleDays(c.timezone), [c.timezone])
  const [day, setDay] = useState(() => op !== 'resume' && c.next_due_at ? localDay(c.next_due_at, c.timezone) : '')
  const [weeks, setWeeks] = useState(c.weeks)
  const [address, setAddress] = useState(c.address)
  const [review, setReview] = useState<{ schedule: Schedule; quote: Quote } | null>(null)
  const [consent, setConsent] = useState(false)
  const [payNow, setPayNow] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [card, setCard] = useState<CardField | null>(null)
  const [renew, setRenew] = useState(op === 'authorize')
  // The dialog portal mounts after this component. Start the card field once its host exists.
  const [target, setTarget] = useState<HTMLDivElement | null>(null)
  const form = useRef<HTMLFormElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  const edited = useRef(false)
  const scheduleChange = op === 'resume' || op === 'address' || op === 'frequency' || op === 'authorize'
  const newCard = op === 'card' || op === 'retry'
  const withAddress = op === 'address' || op === 'authorize'
  const shipping = useLoad(async () => withAddress ? (await api.addresses()).countries.shipping : [], [withAddress])
  const { stripe_publishable_key: publishable_key, stripe_account } = catalog
  const unavailable = t('subscriptions.card_error')
  const amount = money(c.retry_total, c.currency, 2, locale)
  const order = op === 'retry' ? c.retry_order : c.payment_order
  const zone = useMemo(() => zoneName(c.timezone, locale), [c.timezone, locale])
  // The review replaces the form: focus goes to its heading. Edit brings the form back: focus goes to its first field.
  useEffect(() => {
    if (review) heading.current?.focus()
    else if (edited.current) form.current?.querySelector<HTMLElement>('input, select, button')?.focus()
  }, [review])
  useEffect(() => {
    if (!newCard || !target || preview) return
    let disposed = false
    let mounted: CardField | undefined
    mountCard(target, { publishable_key, stripe_account }, locale, unavailable).then((field) => {
      if (disposed) return field.destroy()
      mounted = field
      setCard(field)
    }, () => { if (!disposed) setError(unavailable) })
    return () => { disposed = true; mounted?.destroy(); setCard(null) }
  }, [newCard, target, preview, publishable_key, stripe_account, locale, unavailable])

  const finish = (message?: string) => onDone(message)
  const disabled = (newCard && !card) || ((newCard || (renew && !!review)) && !consent) || (op === 'retry' && !payNow) ||
    (scheduleChange && !review && (!day || (withAddress && !shipping.data)))
  const submit = async () => {
    if (busy || disabled) return
    setError('')
    setBusy(true)
    const { id, version } = c
    let submittedPayment = false
    try {
      if (scheduleChange) {
        if (!review) {
          const schedule = { version, date: day, weeks, ...(withAddress ? { address: toPayload(address, 'shipping') } : {}) }
          const quote = await api.quotePurchase(id, schedule)
          setRenew(op === 'authorize' || needsConsent(c, quote))
          setReview({ schedule, quote })
          return
        }
        if (renew || op === 'authorize') {
          await api.changePurchase(id, { ...review.schedule, action: 'authorize', quote_digest: review.quote.quote_digest, accept_recurring: true })
        } else {
          await api.changePurchase(id, { ...review.schedule, action: op })
        }
      } else if (newCard || op === 'payment') {
        const body = op === 'payment' ? { order_number: order } : cardSubmission(c, op, await card!.paymentMethod(), consent, payNow)
        if (!body) return
        submittedPayment = true
        if ('order_number' in body) {
          const answer = await api.purchasePayment(id, body)
          const status = await followPayment(order, answer, (action) => authenticate(action, locale, unavailable, { publishable_key, stripe_account }),
            (request) => api.purchasePayment(id, request))
          toast.show({ content: t(status === 'success' ? 'subscriptions.paid' : 'subscriptions.pending_order', { number: order }) })
          finish()
          return
        }
        await api.replaceCard(id, body)
      } else {
        await api.changePurchase(id, { version, action: op })
      }
      toast.show({ content: t('subscriptions.saved') })
      finish()
    } catch (err) {
      if (submittedPayment) {
        finish(t('subscriptions.check_order'))
      } else if (err instanceof ApiError && err.code === 'purchase_changed') {
        // The server also checks increases to the notice's individual components.
        if (review && !renew) setRenew(true)
        else finish(t('subscriptions.stale'))
      } else if (newCard) setError(unavailable)
      else if (err instanceof ApiError && err.code === 'invalid_purchase') setError(t('subscriptions.invalid'))
      else setError(errorText(err, t))
    } finally {
      setBusy(false)
    }
  }

  const primary: ModalAction = {
    content: scheduleChange && !review ? t('subscriptions.review') : renew ? t('subscriptions.approve') : t('subscriptions.' + op),
    onAction: () => form.current?.requestSubmit(), disabled, loading: busy, destructive: op === 'cancel',
  }
  const secondary: ModalAction[] = review
    ? [{ content: t('addresses.edit'), onAction: () => { edited.current = true; setReview(null); setConsent(false); setError('') }, disabled: busy }]
    : [{ content: t(op === 'cancel' ? 'subscriptions.keep' : 'subscriptions.back'), onAction: onClose, disabled: busy }]
  const weekChoices = [...new Set([c.weeks, 4, 6, 8])].sort((a, b) => a - b)
  return (
    <Modal open title={t(op === 'cancel' ? 'subscriptions.cancel_confirm' : 'subscriptions.' + op)} onClose={() => { if (!busy) onClose() }}
      primaryAction={primary} secondaryActions={secondary}>
      <Modal.Section>
        <form ref={form} className="merqa-ac-step" data-step={op} onSubmit={(event) => { event.preventDefault(); void submit() }}>
          <fieldset disabled={busy}>
            <FormLayout>
              {scheduleChange && !review && <>
                {withAddress && (shipping.error ? <LoadError error={shipping.error} onRetry={shipping.reload} /> :
                  shipping.data ? <AddressFields kind="shipping" draft={address} setDraft={setAddress} countries={shipping.data} /> : <SkeletonText lines={3} />)}
                <DateField label={t('subscriptions.next')} placeholder={t('subscriptions.choose_date')} value={day} onChange={setDay}
                  min={days.min || undefined} max="2100-12-31" today={days.today || undefined} locale={locale}
                  helpText={t('subscriptions.date_help', { zone })} />
                {(op === 'frequency' || op === 'authorize') && <fieldset className="merqa-ac-choice">
                  <legend>{t('subscriptions.interval')}</legend>
                  <div className="merqa-ac-choice__options">
                    {weekChoices.map((n) => (
                      <label key={n} className="merqa-ac-choice__option">
                        <input type="radio" name={`${c.id}-weeks`} value={n} checked={weeks === n} onChange={() => setWeeks(n)} />
                        <span>{t('subscriptions.weeks', { count: n })}</span>
                      </label>
                    ))}
                  </div>
                </fieldset>}
              </>}
              {review && <>
                <h3 tabIndex={-1} ref={heading} className="merqa-ac-step__title">{t('subscriptions.review')}</h3>
                <Review quote={review.quote} contract={c} schedule={review.schedule} />
                {renew && <Banner tone="warning">{t('subscriptions.renew')}</Banner>}
                {!renew && op !== 'resume' && c.status === 'paused' && <Banner>{t('subscriptions.still_paused')}</Banner>}
              </>}
              {op === 'skip' && <>
                <p className="merqa-ac-step__lead">{t('subscriptions.skip_help')}</p>
                {s.next && <StepDate contract={c} value={s.next} label={t('subscriptions.skipping')} />}
              </>}
              {op === 'pause' && <p className="merqa-ac-step__lead">{t('subscriptions.pause_help')}</p>}
              {op === 'cancel' && <>
                <div className="merqa-ac-step__fact">
                  <strong>{s.title}</strong>
                  <span className="merqa-ac-meta">{s.quantity} · {s.weeks}</span>
                </div>
                <p className="merqa-ac-step__lead">{t('subscriptions.cancel_help')}</p>
              </>}
              {op === 'payment' && <p className="merqa-ac-step__lead">{t('subscriptions.continue', { number: order })}</p>}
              {op === 'retry' && <p className="merqa-ac-step__lead">{t('subscriptions.retry_order', { number: order, amount })}</p>}
              {newCard && <>
                <span className="merqa-ac-meta">{t('subscriptions.test_card')}</span>
                {preview ? <span>{t('subscriptions.preview')}</span> : <div className="merqa-ac-sub-card" ref={setTarget} />}
                <p className="merqa-ac-sub-terms merqa-ac-step__terms">{c.terms}</p>
              </>}
              {(newCard || (renew && review)) && <Checkbox checked={consent} onChange={setConsent}
                label={t(newCard ? 'subscriptions.save_card' : 'subscriptions.accept')} />}
              {op === 'retry' && <Checkbox checked={payNow} onChange={setPayNow}
                label={t('subscriptions.confirm_payment', { amount, number: order })} />}
              {(newCard || op === 'payment') && <ChallengeSlot />}
              {error && <div role="alert"><Banner tone="critical">{error}</Banner></div>}
            </FormLayout>
          </fieldset>
        </form>
      </Modal.Section>
    </Modal>
  )
}

/** StepDate is a charge the dialog acts on, as on the subscription's page. */
function StepDate({ contract: c, value, label }: { contract: Contract; value: string; label: string }) {
  const when = useWhen(c, value)
  if (!when) return null
  return (
    <div className="merqa-ac-step__fact merqa-ac-step__fact--date">
      <DateTile parts={'unknown' in when ? null : when} />
      <div className="merqa-ac-next__text">
        <span className="merqa-ac-next__label">{label}</span>
        <strong>{when.date}</strong>
        <span className="merqa-ac-meta">{when.meta}</span>
      </div>
    </div>
  )
}

/** Review is the store's quote for a schedule change: when, how often, where, and what each order costs. */
function Review({ quote: q, contract: c, schedule }: { quote: Quote; contract: Contract; schedule: Schedule }) {
  const { config, t } = useApp()
  const when = useWhen(c, q.next_due_at)
  const price = (n: number) => money(n, q.currency, 2, config.locale)
  return (
    <>
      <dl className="merqa-ac-facts merqa-ac-review">
        <div className="merqa-ac-facts__item">
          <dt>{t('subscriptions.next')}</dt>
          <dd><span>{when?.date}</span><span className="merqa-ac-meta">{when?.meta}</span></dd>
        </div>
        <div className="merqa-ac-facts__item">
          <dt>{t('subscriptions.interval')}</dt>
          <dd>{t('subscriptions.weeks', { count: q.weeks })}</dd>
        </div>
        {schedule.address && <div className="merqa-ac-facts__item">
          <dt>{t('order.shipping_address')}</dt>
          <dd>{addressLines(schedule.address, []).map((line, i) => <span key={i}>{line}</span>)}</dd>
        </div>}
      </dl>
      <dl className="merqa-ac-totals merqa-ac-review__totals">
        <div><dt>{t('subscriptions.unit')} · {t('order.quantity', { count: q.quantity })}</dt><dd className="merqa-ac-num">{price(q.unit)}</dd></div>
        <div><dt>{t('order.shipping')}</dt><dd className="merqa-ac-num">{price(q.shipping)}</dd></div>
        <div><dt>{t('order.tax')}</dt><dd className="merqa-ac-num">{price(q.tax)}</dd></div>
        <div className="merqa-ac-totals__total"><dt>{t('order.total')}</dt><dd className="merqa-ac-num">{price(q.total)}</dd></div>
      </dl>
      <p className="merqa-ac-sub-terms merqa-ac-step__terms">{q.terms}</p>
    </>
  )
}

function ListSkeleton() {
  return (
    <div className="merqa-ac-stack" aria-hidden="true">
      <SkeletonDisplayText maxWidth="10ch" />
      <div className="merqa-ac-subs">
        {[0, 1].map((i) => (
          <Card key={i}>
            <div className="merqa-ac-skeleton">
              <Skeleton width={72} height={14} />
              <Skeleton width="55%" height={18} />
              <div className="merqa-ac-next merqa-ac-next--small">
                <Skeleton width={48} height={52} borderRadius="200" />
                <SkeletonText lines={2} />
              </div>
            </div>
          </Card>
        ))}
      </div>
    </div>
  )
}

function DetailSkeleton() {
  return (
    <>
      <div className="merqa-ac-stack merqa-ac-stack--tight" aria-hidden="true">
        <SkeletonDisplayText maxWidth="14ch" />
        <Skeleton width={120} height={14} />
      </div>
      <Layout>
        <Layout.Section>
          <Card>
            <div className="merqa-ac-next merqa-ac-next--large">
              <Skeleton width={60} height={64} borderRadius="200" />
              <SkeletonText lines={3} />
            </div>
          </Card>
          <Card><SkeletonText lines={4} /></Card>
        </Layout.Section>
        <Layout.Section variant="oneThird">
          <Card><SkeletonText lines={5} /></Card>
        </Layout.Section>
      </Layout>
    </>
  )
}
