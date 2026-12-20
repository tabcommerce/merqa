import { Banner, Button, Card, Checkbox, DateField, Empty, FormLayout, Layout, Modal, Skeleton, SkeletonDisplayText, SkeletonText, useToast, type ModalAction } from '@project-w/storefront-ui'
import { ArrowUp, ChevronLeft, ChevronRight, CircleCheck, CirclePause, CircleX, Clock, Info, TriangleAlert, type LucideIcon } from 'lucide-react'
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'

import { authenticate, mountCard } from '../../../checkout/src/purchase/stripe'
import { addressLines, toPayload } from '../address'
import { ApiError, errorText } from '../api'
import { ChallengeSlot } from '../code'
import { useApp } from '../context'
import { date, money } from '../format'
import { href } from '../routes'
import {
  availableChanges, cardSubmission, chargeDate, chargeParts, dateWords, followPayment, keepsCard, localDay, needsConsent, scheduleDays, stepNeeds, variantOf, zoneName,
  type Contract, type Need, type Operation, type Purchases, type Quote, type Schedule,
} from '../subscriptions'
import { LoadError, StateLine, useLoad, useTitle } from '../ui'
import { AddressFields } from './Profile'

// Two levels and one task at a time: the list is one card with a row per subscription and its Manage link; a
// subscription's own page (?view=subscriptions&subscription=<id>) shows what comes next and what can change; each change
// opens a short dialog for that one task, which asks again before it charges, changes the limits or cancels.
// Amounts keep their meaning: the total a notice named is the next charge; the agreed limits are only ever limits.

/** The actions that fix a blocked subscription: its page offers the one that applies above everything else. */
const LEAD: Operation[] = ['payment', 'retry', 'authorize', 'resume']

const STATES: Record<string, [LucideIcon, string]> = {
  active: [CircleCheck, 'success'], paused: [CirclePause, 'attention'], pending: [Clock, 'attention'], cancelled: [CircleX, ''],
}

/** A dialog's task: a change the store knows, or the next date alone (the store's frequency change with the same weeks). */
type Task = Operation | 'date'

/** What the toast says once a change is saved, where "updated" would say too little. */
const DONE: Partial<Record<Task, string>> = { pause: 'paused_done', cancel: 'cancelled_done', skip: 'skipped_done', card: 'card_saved' }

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
        ? <Card><ul className="merqa-ac-subs">{data.contracts.map((c) => <Overview key={c.id} contract={c} catalog={data} />)}</ul></Card>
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
  // A decline with no payment left to make here says so, rather than pointing at a button that is not there.
  const problem = actions.includes('authorize') ? 'changed'
    : c.block_reason === 'payment_declined' ? (actions.includes('retry') || actions.includes('payment') ? 'declined' : 'declined_final')
    : actions.includes('resume') ? 'new_date' : 'contact'
  const variant = variantOf(c, catalog.contracts)
  const alert = c.processing ? t('subscriptions.processing') : c.block_reason && c.status !== 'cancelled' ? t('subscriptions.' + problem) : ''
  const lead = actions.find((action) => LEAD.includes(action))
  return {
    actions,
    status,
    title: c.product_title || t('subscriptions.product', { number: c.product_id }),
    /** Which form of the product, where the store names it or two subscriptions would otherwise read alike. */
    variant: !variant ? '' : 'title' in variant ? variant.title : t('subscriptions.variant', { number: variant.number }),
    quantity: t('order.quantity', { count: c.quantity }),
    words: dateWords(c),
    weeks: t('subscriptions.weeks', { count: c.weeks }),
    /** The charge that comes next: none while the subscription is paused, blocked or ended. */
    next: status === 'active' && c.next_due_at ? c.next_due_at : '',
    lead,
    /** What the customer reads about a blocked subscription, with the action that fixes it. */
    help: alert || (lead === 'resume' ? t('subscriptions.new_date') : lead === 'payment' ? t('subscriptions.continue', { number: c.payment_order }) : ''),
    /** A payment under way only needs following, and a pause the customer chose is no problem; anything else needs them. */
    tone: lead === 'payment' || c.processing || (lead === 'resume' && !c.block_reason) ? 'info' as const : 'warning' as const,
    price: (n: number) => money(n, c.currency, 2, config.locale),
  }
}

type Summary = ReturnType<typeof useSummary>

function Status({ summary: s }: { summary: Summary }) {
  const { t } = useApp()
  const [icon, tone] = STATES[s.status] ?? [Clock, '']
  return <StateLine icon={icon} tone={tone} label={t('subscriptions.' + s.status)} />
}

/** When, in the contract's zone: the weekday and date, then the time and the zone's name. */
function useWhen(c: Contract, value: string) {
  const { config } = useApp()
  return useMemo(() => {
    if (!value) return null
    const parts = chargeParts(value, c.timezone, config.locale)
    // The browser does not know the zone: the exact instant, and the zone as the store names it.
    return parts ? { date: parts.date, meta: `${parts.time} · ${parts.zone}` } : { date: chargeDate(value, c.timezone, config.locale), meta: c.timezone }
  }, [c.timezone, config.locale, value])
}

/** The next charge in words: the date carries the weight, its time and zone under it. No calendar leaf repeats it. */
function NextCharge({ contract: c, summary: s, size, children }: { contract: Contract; summary: Summary; size: 'small' | 'large'; children?: ReactNode }) {
  const { t } = useApp()
  const when = useWhen(c, s.next)
  return (
    <div className={`merqa-ac-next merqa-ac-next--${size}`}>
      <div className="merqa-ac-next__text">
        <span className="merqa-ac-next__label">{t(s.words.label)}</span>
        {when ? <>
          <span className="merqa-ac-next__date">{when.date}</span>
          <span className="merqa-ac-next__meta">{when.meta}</span>
          {size === 'large' && <ChargeAmount contract={c} summary={s} />}
        </> : <span className="merqa-ac-next__date merqa-ac-next__date--none">{t('subscriptions.none')}</span>}
      </div>
      {children}
    </div>
  )
}

/**
 * What the next charge comes to: the total the store's notice named, or, before a notice, that one will name it and
 * the limit it cannot pass. The limit is never shown as the price. A contract the store cannot charge says so.
 */
function ChargeAmount({ contract: c, summary: s }: { contract: Contract; summary: Summary }) {
  const { t } = useApp()
  if (c.notice_total == null) return <span className="merqa-ac-next__amount">{t(s.words.amount, { total: s.price(c.total_cap) })}</span>
  const [before, after = ''] = t('subscriptions.noticed', { amount: '\u0000' }).split('\u0000')
  return <span className="merqa-ac-next__amount">{before}<strong className="merqa-ac-num">{s.price(c.notice_total)}</strong>{after}</span>
}

/**
 * One subscription in the list: a row of what it is and where it stands, when it charges next, and the way in. The
 * Manage link covers the row; on a phone its words are for screen readers and the chevron shows the way.
 */
function Overview({ contract: c, catalog }: { contract: Contract; catalog: Purchases }) {
  const { config, t } = useApp()
  const s = useSummary(c, catalog)
  const id = useId()
  return (
    <li className="merqa-ac-sub">
      <article className="merqa-ac-sub__inner" aria-labelledby={id}>
        <div className="merqa-ac-sub__what">
          <h2 id={id} className="merqa-ac-sub__title">{s.title}</h2>
          <p className="merqa-ac-sub__plan"><Status summary={s} /><span>{[s.variant, s.quantity, s.weeks].filter(Boolean).join(' · ')}</span></p>
        </div>
        <NextCharge contract={c} summary={s} size="small" />
        <a className="merqa-ac-sub__link" href={href({ name: 'subscriptions', id: c.id }, config.prefix)} data-manage-subscription={c.id} aria-describedby={id}>
          <span className="merqa-ac-sub__manage">{t('subscriptions.manage')}</span>
          <ChevronRight size={18} aria-hidden="true" />
        </a>
        {s.help && <p className={'merqa-ac-sub__alert' + (s.tone === 'info' ? ' merqa-ac-sub__alert--info' : '')}>
          {s.tone === 'info' ? <Info size={16} aria-hidden="true" /> : <TriangleAlert size={16} aria-hidden="true" />}
          <span>{s.help}</span>
        </p>}
      </article>
    </li>
  )
}

type DetailProps = { contract: Contract; catalog: Purchases; notice: string; refresh: (message?: string) => void }

/**
 * The detail page puts the next charge first (its date, what it comes to and the two ways to move it), then the
 * frequency, address and payment method, and the pause and cancel actions last. The agreed limits, the store's own
 * terms and the orders so far sit beside the card.
 */
function Detail({ contract: c, catalog, notice, refresh }: DetailProps) {
  const { config, t } = useApp()
  const s = useSummary(c, catalog)
  const [op, setOp] = useState<Task | null>(null)
  const ids = useId()
  const has = (action: Operation) => s.actions.includes(action)
  const start = (action: Task) => () => setOp(action)
  const [name, ...rest] = addressLines(c.address, [])
  const first = c.orders.at(-1) // newest first
  const stops = (['pause', 'cancel'] as const).filter(has)
  const title = useRef<HTMLHeadingElement>(null)
  const reloaded = useRef(false)
  // A change reloads the subscription. If it removed the button that opened the dialog (Cancel, Pause), focus would
  // fall to the page's start: it goes to the heading instead.
  useEffect(() => {
    if (!reloaded.current) { reloaded.current = true; return }
    if (!document.activeElement || document.activeElement === document.body) title.current?.focus({ preventScroll: true })
  }, [c])
  const change = (action: Operation, labelId: string) => has(action)
    ? <Button variant="plain" data-action={action} aria-describedby={labelId} onClick={start(action)}>{t('subscriptions.change')}</Button>
    : null
  return (
    <>
      <header className="merqa-ac-head">
        <a className="merqa-ac-up" href={href({ name: 'subscriptions' }, config.prefix)} aria-label={t('subscriptions.title')}>
          <ChevronLeft size={20} aria-hidden="true" />
        </a>
        <div className="merqa-ac-head__text">
          <h1 ref={title} tabIndex={-1} className="merqa-ac-title">{s.title}</h1>
          <p className="merqa-ac-head__meta"><Status summary={s} /><span>{[s.variant, s.quantity].filter(Boolean).join(' · ')}</span></p>
        </div>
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
          <Card>
            <div className="merqa-ac-plan">
              <NextCharge contract={c} summary={s} size="large">
                {/* The date has its own way in, beside the one that skips it: neither hides under Frequency. */}
                {has('skip') && <div className="merqa-ac-next__actions">
                  {has('frequency') && <Button variant="plain" data-action="date" onClick={start('date')}>{t('subscriptions.change_date')}</Button>}
                  <Button variant="plain" data-action="skip" onClick={start('skip')}>{t('subscriptions.skip')}</Button>
                </div>}
              </NextCharge>
              <ul className="merqa-ac-rows">
                <Row id={`${ids}-weeks`} label={t('subscriptions.interval')} actions={change('frequency', `${ids}-weeks`)}>{s.weeks}</Row>
                <Row id={`${ids}-address`} label={t('order.shipping_address')} actions={change('address', `${ids}-address`)}>
                  <address className="merqa-ac-address">
                    <span>{name}</span>
                    {rest.length ? <span>{rest.join(', ')}</span> : null}
                  </address>
                </Row>
                <Row id={`${ids}-card`} label={t('order.payment')} actions={change('card', `${ids}-card`)}>
                  {keepsCard(c) ? t('subscriptions.card_on_file') : first && <OrderPayment number={first} />}
                </Row>
                {!!stops.length && (
                  <li className="merqa-ac-row merqa-ac-plan__actions">
                    {stops.map((action) => (
                      // Cancelling stands last, in the error colour, and asks again in its dialog before it stops anything.
                      <Button key={action} variant="plain" critical={action === 'cancel'} data-action={action} onClick={start(action)}>
                        {t('subscriptions.' + action)}
                      </Button>
                    ))}
                  </li>
                )}
              </ul>
            </div>
          </Card>
        </Layout.Section>
        <Layout.Section variant="oneThird">
          {/* The limits read as limits: three quiet rows under a sentence that says what they are, none set as a price. */}
          <section className="merqa-ac-aside" aria-labelledby={`${ids}-terms`}>
            <h2 id={`${ids}-terms`} className="merqa-ac-aside__title">{t('subscriptions.terms')}</h2>
            <p>{t('subscriptions.limits_help')}</p>
            <dl className="merqa-ac-totals">
              <div><dt>{t('subscriptions.unit')}</dt><dd className="merqa-ac-num">{s.price(c.unit_cap)}</dd></div>
              <div><dt>{t('order.shipping')}</dt><dd className="merqa-ac-num">{s.price(c.shipping_cap)}</dd></div>
              <div><dt>{t('order.total')}</dt><dd className="merqa-ac-num">{s.price(c.total_cap)}</dd></div>
            </dl>
            <p className="merqa-ac-meta">{t('subscriptions.accepted', { date: date(c.accepted_at, config.locale) })}</p>
          </section>
          {c.terms && (
            <section className="merqa-ac-aside" aria-labelledby={`${ids}-store`}>
              <h2 id={`${ids}-store`} className="merqa-ac-aside__title">{t('subscriptions.store_terms')}</h2>
              <StoreTerms text={c.terms} />
            </section>
          )}
          {!!c.orders.length && (
            <section className="merqa-ac-aside" aria-labelledby={`${ids}-orders`}>
              <h2 id={`${ids}-orders`} className="merqa-ac-aside__title">{t('account.order_history')}</h2>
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
            </section>
          )}
        </Layout.Section>
      </Layout>
      {op && <Step key={op} op={op} contract={c} catalog={catalog} summary={s} onSwitch={setOp} onClose={() => setOp(null)}
        onDone={(message) => { setOp(null); refresh(message) }} />}
    </>
  )
}

/** Row is a fact of the subscription: its label, its value and the quiet actions that change it. */
function Row({ id, label, actions, children }: { id: string; label: string; actions?: ReactNode; children: ReactNode }) {
  return (
    <li className="merqa-ac-row">
      <div className="merqa-ac-row__body">
        <span id={id} className="merqa-ac-row__label">{label}</span>
        <div className="merqa-ac-row__value">{children}</div>
      </div>
      {actions ? <div className="merqa-ac-row__actions">{actions}</div> : null}
    </li>
  )
}

/** The payment method of an order, as the order's own page names it. */
function OrderPayment({ number }: { number: string }) {
  const { api } = useApp()
  const load = useLoad(() => api.order(number), [number])
  if (load.data) return load.data.payment_method_title
  return load.loading ? <Skeleton width={160} height={14} /> : <LoadError error={load.error} onRetry={load.reload} />
}

/** Terms longer than a short paragraph start folded on the page. */
const LONG_TERMS = 280

/**
 * StoreTerms is the store's own wording, in the language it was written in. On the page a long text folds behind
 * one button, so it does not push the orders away; in a dialog that asks for consent it is always shown whole.
 */
function StoreTerms({ text, whole }: { text: string; whole?: boolean }) {
  const { t } = useApp()
  const [open, setOpen] = useState(false)
  const id = useId()
  const long = !whole && (text.length > LONG_TERMS || text.split('\n').length > 4)
  return (
    <>
      <p id={id} className={'merqa-ac-sub-terms' + (long && !open ? ' merqa-ac-sub-terms--folded' : '')}>{text}</p>
      {long && <Button variant="plain" aria-expanded={open} aria-controls={id} onClick={() => setOpen((v) => !v)}>
        {t(open ? 'subscriptions.terms_less' : 'subscriptions.terms_more')}
      </Button>}
    </>
  )
}

/** The store's terms inside a dialog: named as the store's, so a text in another language is no surprise. */
function StepTerms({ text }: { text: string }) {
  const { t } = useApp()
  if (!text) return null
  return (
    <div className="merqa-ac-step__terms">
      <span className="merqa-ac-next__label">{t('subscriptions.store_terms')}</span>
      <StoreTerms text={text} whole />
    </div>
  )
}

/** Agree is a consent box with what is missing said under it when the customer tried to go on without it. */
function Agree({ checked, onChange, label, error }: { checked: boolean; onChange: (checked: boolean) => void; label: string; error?: string }) {
  return (
    <div className="merqa-ac-need" data-need={error ? '' : undefined}>
      <Checkbox checked={checked} onChange={onChange} label={label} />
      {error ? <p className="merqa-ac-error" role="alert">{error}</p> : null}
    </div>
  )
}

type CardField = Awaited<ReturnType<typeof mountCard>>

type StepProps = {
  op: Task; contract: Contract; catalog: Purchases; summary: Summary
  onSwitch: (op: Task) => void; onClose: () => void; onDone: (message?: string) => void
}

/**
 * Step is the dialog of one action: its form or confirmation, then, for a schedule change, the store's quote to
 * review before anything changes. Each opens from the contract's current values. Its button stays usable and says
 * what is still missing; it sends nothing until the date, the consent and the payment confirmation are all there.
 */
function Step({ op, contract: c, catalog, summary: s, onSwitch, onClose, onDone }: StepProps) {
  const { api, config, t } = useApp()
  const toast = useToast()
  const { locale, preview } = config
  // The store has no action for the date alone: it is a frequency change that keeps the weeks.
  const action: Operation = op === 'date' ? 'frequency' : op
  const days = useMemo(() => scheduleDays(c.timezone), [c.timezone])
  const [day, setDay] = useState(() => op !== 'resume' && c.next_due_at ? localDay(c.next_due_at, c.timezone) : '')
  const [weeks, setWeeks] = useState(c.weeks)
  const [address, setAddress] = useState(c.address)
  const [review, setReview] = useState<{ schedule: Schedule; quote: Quote } | null>(null)
  const [consent, setConsent] = useState(false)
  const [payNow, setPayNow] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [needs, setNeeds] = useState<{ list: Need[]; asked: number }>({ list: [], asked: 0 })
  const [card, setCard] = useState<CardField | null>(null)
  const [renew, setRenew] = useState(op === 'authorize')
  // New prices with a date that still stands need no form first: the store is asked at once and the dialog opens on
  // its answer. Edit brings the address, date and frequency back.
  const [asking, setAsking] = useState(() => op === 'authorize' && !!day && !!days.min && day >= days.min)
  // The dialog portal mounts after this component. Start the card field once its host exists.
  const [target, setTarget] = useState<HTMLDivElement | null>(null)
  const form = useRef<HTMLFormElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  const edited = useRef(false)
  const scheduleChange = action === 'resume' || action === 'address' || action === 'frequency' || action === 'authorize'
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
  // A refused step shows what is missing: focus goes to the first of it.
  useEffect(() => {
    if (needs.asked) form.current?.querySelector<HTMLElement>('[data-need] input, [data-need] button')?.focus()
  }, [needs.asked])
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
  const need = (kind: Need) => needs.list.includes(kind)
  const met = (kind: Need) => setNeeds((n) => (n.list.includes(kind) ? { ...n, list: n.list.filter((k) => k !== kind) } : n))
  // Only what is still loading disables the button; what the customer has yet to give is said when they press it.
  const disabled = (newCard && !card) || (scheduleChange && !review && withAddress && !shipping.data && !asking)
  const submit = async () => {
    if (busy || disabled) return
    const lacking = stepNeeds({ choosing: scheduleChange && !review, day, consentAsked: newCard || (renew && !!review), consent, paying: op === 'retry', payNow })
    if (lacking.length) {
      setNeeds((n) => ({ list: lacking, asked: n.asked + 1 }))
      return
    }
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
          await api.changePurchase(id, { ...review.schedule, action: action as 'frequency' | 'resume' | 'address' })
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
        await api.changePurchase(id, { version, action: action as 'pause' | 'cancel' | 'skip' })
      }
      toast.show({ content: t('subscriptions.' + (DONE[op] ?? 'saved')) })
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
      setAsking(false)
    }
  }
  const asked = useRef(false)
  useEffect(() => {
    if (!asking || asked.current) return
    asked.current = true
    void submit()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const confirm = op === 'date' ? 'subscriptions.change_date' : 'subscriptions.' + op
  const primary: ModalAction = {
    // The button that charges says how much.
    content: scheduleChange && !review ? t('subscriptions.review') : renew ? t('subscriptions.approve')
      : op === 'retry' ? t('subscriptions.pay_amount', { amount }) : t(confirm),
    onAction: () => form.current?.requestSubmit(), disabled, loading: busy || asking, destructive: op === 'cancel',
  }
  const secondary: ModalAction[] = review
    ? [{ content: t('addresses.edit'), onAction: () => { edited.current = true; setReview(null); setConsent(false); setError(''); setNeeds({ list: [], asked: 0 }) }, disabled: busy }]
    : [{ content: t(op === 'cancel' ? 'subscriptions.keep' : 'subscriptions.back'), onAction: onClose, disabled: busy }]
  const weekChoices = [...new Set([c.weeks, 4, 6, 8])].sort((a, b) => a - b)
  const frequency = (op === 'frequency' || op === 'authorize') && (
    <fieldset className="merqa-ac-choice">
      <legend>{t('subscriptions.interval')}</legend>
      <div className="merqa-ac-choice__options">
        {weekChoices.map((n) => (
          <label key={n} className="merqa-ac-choice__option">
            <input type="radio" name={`${c.id}-weeks`} value={n} checked={weeks === n} onChange={() => setWeeks(n)} />
            <span>{t('subscriptions.weeks', { count: n })}</span>
          </label>
        ))}
      </div>
    </fieldset>
  )
  return (
    <Modal open title={t(op === 'cancel' ? 'subscriptions.cancel_confirm' : confirm)} onClose={() => { if (!busy) onClose() }}
      primaryAction={primary} secondaryActions={secondary}>
      <Modal.Section>
        <form ref={form} className="merqa-ac-step" data-step={op} noValidate onSubmit={(event) => { event.preventDefault(); void submit() }}>
          <fieldset disabled={busy}>
            <FormLayout>
              {scheduleChange && !review && (asking ? <SkeletonText lines={4} /> : <>
                {/* The dialog opens on what the customer came to change: the frequency before its date. */}
                {op === 'frequency' && frequency}
                {withAddress && (shipping.error ? <LoadError error={shipping.error} onRetry={shipping.reload} /> :
                  shipping.data ? <AddressFields kind="shipping" draft={address} setDraft={setAddress} countries={shipping.data} /> : <SkeletonText lines={3} />)}
                <div className="merqa-ac-need" data-need={need('date') ? '' : undefined}>
                  <DateField label={t(s.words.label)} placeholder={t('subscriptions.choose_date')} value={day}
                    onChange={(value) => { setDay(value); met('date') }}
                    min={days.min || undefined} max="2100-12-31" today={days.today || undefined} locale={locale}
                    helpText={s.words.help ? t(s.words.help, { zone }) : zone} />
                  {need('date') ? <p className="merqa-ac-error" role="alert">{t('subscriptions.choose_date')}</p> : null}
                </div>
                {op === 'authorize' && frequency}
              </>)}
              {review && <>
                <h3 tabIndex={-1} ref={heading} className="merqa-ac-step__title">{t('subscriptions.review')}</h3>
                <Review quote={review.quote} contract={c} schedule={review.schedule} renew={renew} />
                {renew && <Banner tone="warning">{t('subscriptions.renew')}</Banner>}
                {!renew && op !== 'resume' && c.status === 'paused' && <Banner>{t('subscriptions.still_paused')}</Banner>}
              </>}
              {op === 'skip' && <>
                <p className="merqa-ac-step__lead">{t('subscriptions.skip_help')}</p>
                {s.next && <StepDate contract={c} value={s.next} label={t('subscriptions.skipping')} />}
              </>}
              {op === 'pause' && <>
                {s.next && <StepDate contract={c} value={s.next} label={t(s.words.label)} />}
                <p className="merqa-ac-step__lead">{t('subscriptions.pause_help')}</p>
              </>}
              {op === 'cancel' && <>
                <div className="merqa-ac-step__fact">
                  <strong>{s.title}</strong>
                  <span className="merqa-ac-meta">{[s.variant, s.quantity, s.weeks].filter(Boolean).join(' · ')}</span>
                </div>
                <p className="merqa-ac-step__lead">{t('subscriptions.cancel_help')}</p>
                {/* A way to stop for now sits beside the way to stop for good; cancelling stays one press away. */}
                {s.actions.includes('pause') && <div className="merqa-ac-actions merqa-ac-actions--start">
                  <Button variant="plain" data-switch="pause" onClick={() => onSwitch('pause')}>{t('subscriptions.pause_instead')}</Button>
                </div>}
              </>}
              {op === 'payment' && <p className="merqa-ac-step__lead">{t('subscriptions.continue', { number: order })}</p>}
              {op === 'retry' && <p className="merqa-ac-step__lead">{t('subscriptions.retry_order', { number: order, amount })}</p>}
              {newCard && <>
                <span className="merqa-ac-meta">{t('subscriptions.test_card')}</span>
                {preview ? <span>{t('subscriptions.preview')}</span> : <div className="merqa-ac-sub-card" ref={setTarget} />}
                <StepTerms text={c.terms} />
              </>}
              {(newCard || (renew && review)) && <Agree checked={consent} onChange={(value) => { setConsent(value); met('consent') }}
                label={t(newCard ? 'subscriptions.save_card' : 'subscriptions.accept')} error={need('consent') ? t('subscriptions.need_consent') : undefined} />}
              {op === 'retry' && <Agree checked={payNow} onChange={(value) => { setPayNow(value); met('payment') }}
                label={t('subscriptions.confirm_payment', { amount, number: order })} error={need('payment') ? t('subscriptions.need_consent') : undefined} />}
              {(newCard || op === 'payment') && <ChallengeSlot />}
              {error && <div role="alert"><Banner tone="critical">{error}</Banner></div>}
            </FormLayout>
          </fieldset>
        </form>
      </Modal.Section>
    </Modal>
  )
}

/** StepDate is a charge the dialog acts on, in the words the subscription's page uses. */
function StepDate({ contract: c, value, label }: { contract: Contract; value: string; label: string }) {
  const when = useWhen(c, value)
  if (!when) return null
  return (
    <div className="merqa-ac-step__fact">
      <span className="merqa-ac-next__label">{label}</span>
      <strong>{when.date}</strong>
      <span className="merqa-ac-meta">{when.meta}</span>
    </div>
  )
}

/**
 * Review is the store's quote for a schedule change: when, how often, where, and what each order costs, the item
 * price beside its quantity so the lines add up to the total. Where approval would replace a limit, each amount that
 * differs shows the limit that stands today, and the ones that rise are marked.
 */
function Review({ quote: q, contract: c, schedule, renew }: { quote: Quote; contract: Contract; schedule: Schedule; renew: boolean }) {
  const { config, t } = useApp()
  const when = useWhen(c, q.next_due_at)
  const price = (n: number) => money(n, q.currency, 2, config.locale)
  const limit = (cap: number, value: number) => (renew && value !== cap ? t('subscriptions.limit_now', { amount: price(cap) }) : '')
  const noticed = renew && c.notice_total != null && q.total !== c.notice_total ? t('subscriptions.noticed', { amount: price(c.notice_total) }) : ''
  const rows: { label: string; value: ReactNode; raised?: boolean; total?: boolean; notes?: string[] }[] = [
    { label: t('subscriptions.unit'), value: q.quantity > 1 ? `${q.quantity} × ${price(q.unit)}` : price(q.unit), raised: renew && q.unit > c.unit_cap, notes: [limit(c.unit_cap, q.unit)] },
    { label: t('order.shipping'), value: price(q.shipping), raised: renew && q.shipping > c.shipping_cap, notes: [limit(c.shipping_cap, q.shipping)] },
    { label: t('order.tax'), value: price(q.tax) },
    { label: t('order.total'), value: price(q.total), total: true, notes: [limit(c.total_cap, q.total), noticed],
      raised: renew && (q.total > c.total_cap || (c.notice_total != null && q.total > c.notice_total)) },
  ]
  return (
    <>
      <dl className="merqa-ac-facts merqa-ac-review">
        <div className="merqa-ac-facts__item">
          <dt>{t(dateWords(c).label)}</dt>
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
        {rows.map((row) => (
          <div key={row.label} className={[row.total ? 'merqa-ac-totals__total' : '', row.raised ? 'is-raised' : ''].filter(Boolean).join(' ') || undefined}>
            <dt>{row.label}{row.notes?.filter(Boolean).map((note) => <span key={note} className="merqa-ac-meta">{note}</span>)}</dt>
            <dd className="merqa-ac-num">{row.raised ? <ArrowUp size={14} aria-hidden="true" /> : null}{row.value}</dd>
          </div>
        ))}
      </dl>
      <StepTerms text={q.terms} />
    </>
  )
}

function ListSkeleton() {
  return (
    <div className="merqa-ac-stack" aria-hidden="true">
      <SkeletonDisplayText maxWidth="10ch" />
      <Card>
        <ul className="merqa-ac-subs">
          {[0, 1].map((i) => (
            <li key={i} className="merqa-ac-sub">
              <div className="merqa-ac-sub__inner">
                <div className="merqa-ac-sub__what"><Skeleton width="55%" height={18} /><Skeleton width={160} height={14} /></div>
                <div className="merqa-ac-next merqa-ac-next--small"><div className="merqa-ac-next__text"><SkeletonText lines={2} /></div></div>
              </div>
            </li>
          ))}
        </ul>
      </Card>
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
            <div className="merqa-ac-plan" aria-hidden="true">
              <div className="merqa-ac-skeleton"><Skeleton width={88} height={12} /><Skeleton width="60%" height={24} /><Skeleton width={160} height={12} /></div>
              <div className="merqa-ac-rows">
                {[0, 1, 2].map((i) => <div key={i} className="merqa-ac-row"><div className="merqa-ac-row__body"><Skeleton width={96} height={12} /><Skeleton width="50%" height={14} /></div></div>)}
              </div>
            </div>
          </Card>
        </Layout.Section>
        <Layout.Section variant="oneThird">
          <div className="merqa-ac-aside" aria-hidden="true"><SkeletonText lines={5} /></div>
        </Layout.Section>
      </Layout>
    </>
  )
}
