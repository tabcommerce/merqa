import { Badge, Banner, Button, Card, Empty, FormLayout, SkeletonText, useToast } from '@project-w/storefront-ui'
import { useEffect, useRef, useState } from 'react'

import { authenticate, mountCard } from '../../../checkout/src/purchase/stripe'
import { addressLines, toPayload } from '../address'
import { ApiError, errorText } from '../api'
import { ChallengeSlot } from '../code'
import { useApp } from '../context'
import { date, money } from '../format'
import { href } from '../routes'
import { availableChanges, cardSubmission, chargeDate, followPayment, localDay, needsConsent, type Contract, type Operation, type Purchases, type Quote, type Schedule } from '../subscriptions'
import { LoadError, useLoad, useTitle } from '../ui'
import { AddressFields } from './Profile'

export function SubscriptionsView() {
  const { api, config, t } = useApp()
  const load = useLoad(() => api.purchases(), [])
  const [notice, setNotice] = useState('')
  useTitle(t('subscriptions.title'))
  return (
    <div className="merqa-ac-stack merqa-ac-stack--narrow">
      <div className="merqa-ac-row">
        <h1 className="merqa-ac-title">{t('subscriptions.title')}</h1>
        <Button variant="plain" onClick={load.reload} disabled={load.loading}>{t('subscriptions.refresh')}</Button>
      </div>
      {notice && <div role="alert"><Banner tone="warning">{notice}</Banner></div>}
      {load.loading ? <Card><SkeletonText lines={4} /></Card>
        : load.error || !load.data ? <LoadError error={load.error} onRetry={load.reload} />
        : !load.data.contracts.length ? (
          <Card><Empty heading={t('subscriptions.empty')} action={{ content: t('account.start_shopping'), url: config.home_url }} /></Card>
        ) : load.data.contracts.map((c) => (
          <Subscription key={c.id} contract={c} catalog={load.data!} refresh={(message = '') => { setNotice(message); load.reload() }} />
        ))}
    </div>
  )
}

type Props = { contract: Contract; catalog: Purchases; refresh: (message?: string) => void }

function Subscription({ contract: c, catalog, refresh }: Props) {
  const { config, t } = useApp()
  const [op, setOp] = useState<Operation | null>(null)
  const price = (n: number) => money(n, c.currency, 2, config.locale)
  const actions = availableChanges(c).filter(action =>
    config.preview || catalog.stripe_publishable_key || (action !== 'card' && action !== 'retry'))
  const active = c.status === 'active' && !c.block_reason
  const status = c.status === 'active' && c.block_reason ? 'paused' : c.status
  const problem = actions.includes('authorize') ? 'changed' : c.block_reason === 'payment_declined' ? 'declined'
    : actions.includes('resume') ? 'new_date' : 'contact'
  return (
    <Card>
      <div className="merqa-ac-stack merqa-ac-stack--tight">
        <div className="merqa-ac-row merqa-ac-row--top">
          <div className="merqa-ac-row__body">
            <h2 className="merqa-ac-sub-product">{c.product_title || t('subscriptions.product', { number: c.product_id })}</h2>
            <span className="merqa-ac-meta">{t('order.quantity', { count: c.quantity })} · {t('subscriptions.weeks', { count: c.weeks })}</span>
          </div>
          <Badge tone={active ? 'success' : status === 'cancelled' ? undefined : 'attention'}>{t('subscriptions.' + status)}</Badge>
        </div>
        {c.processing && <Banner tone="warning">{t('subscriptions.processing')}</Banner>}
        {c.block_reason && c.status !== 'cancelled' && !c.processing && <Banner tone="warning">{t('subscriptions.' + problem)}</Banner>}
        <dl className="merqa-ac-details">
          <div className="merqa-ac-details__item">
            <dt>{t('subscriptions.next')}</dt>
            <dd>{active && c.next_due_at ? chargeDate(c.next_due_at, c.timezone, config.locale) : t('subscriptions.none')}</dd>
          </div>
          <div className="merqa-ac-details__item">
            <dt>{t('subscriptions.limit')}</dt>
            <dd className="merqa-ac-num"><strong>{price(c.total_cap)}</strong>
              {c.notice_total != null && <span>{t('subscriptions.noticed', { amount: price(c.notice_total) })}</span>}
            </dd>
          </div>
          <div className="merqa-ac-details__item">
            <dt>{t('order.shipping_address')}</dt>
            <dd>{addressLines(c.address, []).map((line, i) => <span key={i}>{line}</span>)}</dd>
          </div>
        </dl>
        <details className="merqa-ac-sub-details">
          <summary>{t('subscriptions.terms')}</summary>
          <p>{t('subscriptions.caps', { unit: price(c.unit_cap), shipping: price(c.shipping_cap), total: price(c.total_cap) })}</p>
          <p>{c.terms}</p>
          <span className="merqa-ac-meta">{t('subscriptions.accepted', { date: date(c.accepted_at, config.locale) })}</span>
        </details>
        {!!c.orders.length && <div className="merqa-ac-actions merqa-ac-actions--start">
          <span className="merqa-ac-meta">{t('account.order_history')}</span>
          {c.orders.map((id) => <a key={id} href={href({ name: 'order', id }, config.prefix)}>#{id}</a>)}
        </div>}
        {op ? <Editor contract={c} catalog={catalog} refresh={refresh} op={op} close={() => setOp(null)} /> :
          !!actions.length && <div className="merqa-ac-actions merqa-ac-actions--start">
            {actions.map((action) => (
              <Button key={action} onClick={() => setOp(action)} critical={action === 'cancel'}
                variant={action === 'cancel' ? 'tertiary' : ['payment', 'retry', 'authorize', 'resume'].includes(action) ? 'primary' : 'secondary'}>
                {t('subscriptions.' + action)}
              </Button>
            ))}
          </div>}
      </div>
    </Card>
  )
}

type CardField = Awaited<ReturnType<typeof mountCard>>
type EditorProps = Props & { op: Operation; close: () => void }

function Editor({ contract: c, catalog, op, refresh, close }: EditorProps) {
  const { api, config, t } = useApp()
  const toast = useToast()
  const { locale, preview } = config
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
  const target = useRef<HTMLDivElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  const scheduleChange = op === 'resume' || op === 'address' || op === 'frequency' || op === 'authorize'
  const newCard = op === 'card' || op === 'retry'
  const withAddress = op === 'address' || op === 'authorize'
  const shipping = useLoad(async () => withAddress ? (await api.addresses()).countries.shipping : [], [withAddress])
  const { stripe_publishable_key: publishable_key, stripe_account } = catalog
  const unavailable = t('subscriptions.card_error')
  const amount = money(c.retry_total, c.currency, 2, locale)
  const order = op === 'retry' ? c.retry_order : c.payment_order
  useEffect(() => { heading.current?.focus() }, [review])
  useEffect(() => {
    if (!target.current || preview) return
    let disposed = false
    let mounted: CardField | undefined
    mountCard(target.current, { publishable_key, stripe_account }, locale, unavailable).then((field) => {
      if (disposed) return field.destroy()
      mounted = field
      setCard(field)
    }, () => { if (!disposed) setError(unavailable) })
    return () => { disposed = true; mounted?.destroy() }
  }, [preview, publishable_key, stripe_account, locale, unavailable])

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
          refresh()
          return
        }
        await api.replaceCard(id, body)
      } else {
        await api.changePurchase(id, { version, action: op })
      }
      toast.show({ content: t('subscriptions.saved') })
      refresh()
    } catch (err) {
      if (submittedPayment) {
        refresh(t('subscriptions.check_order'))
      } else if (err instanceof ApiError && err.code === 'purchase_changed') {
        // The server also checks increases to the notice's individual components.
        if (review && !renew) setRenew(true)
        else refresh(t('subscriptions.stale'))
      } else if (newCard) setError(unavailable)
      else if (err instanceof ApiError && err.code === 'invalid_purchase') setError(t('subscriptions.invalid'))
      else setError(errorText(err, t))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="merqa-ac-sub-editor">
      <h3 tabIndex={-1} ref={heading} className="merqa-ac-card-heading">{t('subscriptions.' + op)}</h3>
      <form onSubmit={(event) => { event.preventDefault(); void submit() }}>
        <fieldset disabled={busy}>
          <FormLayout>
            {scheduleChange && !review && <>
              {withAddress && (shipping.error ? <LoadError error={shipping.error} onRetry={shipping.reload} /> :
                shipping.data ? <AddressFields kind="shipping" draft={address} setDraft={setAddress} countries={shipping.data} /> : <SkeletonText lines={3} />)}
              <FormLayout.Group columns={2}>
                <label className="merqa-ac-sub-field">
                  {t('subscriptions.next')}
                  <input type="date" required max="2100-12-31" value={day} onChange={(e) => setDay(e.currentTarget.value)} />
                </label>
                {(op === 'frequency' || op === 'authorize') && <label className="merqa-ac-sub-field">
                  {t('subscriptions.interval')}
                  <select value={weeks} onChange={(e) => setWeeks(Number(e.currentTarget.value))}>
                    {[4, 6, 8].map((n) => <option key={n} value={n}>{t('subscriptions.weeks', { count: n })}</option>)}
                  </select>
                </label>}
              </FormLayout.Group>
              <span className="merqa-ac-meta">{t('subscriptions.date_help', { zone: c.timezone })}</span>
            </>}
            {review && <>
              <Review quote={review.quote} contract={c} />
              {review.schedule.address && <address className="merqa-ac-address">{addressLines(review.schedule.address, []).join(', ')}</address>}
              {renew && <Banner tone="warning">{t('subscriptions.renew')}</Banner>}
              {!renew && op !== 'resume' && c.status === 'paused' && <Banner>{t('subscriptions.still_paused')}</Banner>}
            </>}
            {op === 'payment' && <span>{t('subscriptions.continue', { number: order })}</span>}
            {op === 'retry' && <span>{t('subscriptions.retry_order', { number: order, amount })}</span>}
            {newCard && <>
              <span>{t('subscriptions.test_card')}</span>
              {preview ? <span>{t('subscriptions.preview')}</span> : <div className="merqa-ac-sub-card" ref={target} />}
              <p className="merqa-ac-sub-terms">{c.terms}</p>
            </>}
            {(newCard || (renew && review)) && <label className="merqa-ac-sub-check">
              <input type="checkbox" checked={consent} onChange={(e) => setConsent(e.currentTarget.checked)} />
              {t(newCard ? 'subscriptions.save_card' : 'subscriptions.accept')}
            </label>}
            {op === 'retry' && <label className="merqa-ac-sub-check">
              <input type="checkbox" checked={payNow} onChange={(e) => setPayNow(e.currentTarget.checked)} />
              {t('subscriptions.confirm_payment', { amount, number: order })}
            </label>}
            {(op === 'skip' || op === 'cancel' || op === 'pause') && <span>{t('subscriptions.' + op + '_help')}</span>}
            {(newCard || op === 'payment') && <ChallengeSlot />}
            {error && <div role="alert"><Banner tone="critical">{error}</Banner></div>}
            <div className="merqa-ac-actions merqa-ac-actions--start">
              <Button type="submit" variant="primary" critical={op === 'cancel'} loading={busy} disabled={disabled}>
                {scheduleChange && !review ? t('subscriptions.review') : renew ? t('subscriptions.approve') : t('subscriptions.' + op)}
              </Button>
              {review && <Button onClick={() => { setReview(null); setConsent(false); setError('') }}>{t('addresses.edit')}</Button>}
              <Button variant="plain" onClick={close}>{t('subscriptions.back')}</Button>
            </div>
          </FormLayout>
        </fieldset>
      </form>
    </div>
  )
}

function Review({ quote: q, contract: c }: { quote: Quote; contract: Contract }) {
  const { config, t } = useApp()
  const price = (n: number) => money(n, q.currency, 2, config.locale)
  return (
    <>
      <strong>{chargeDate(q.next_due_at, c.timezone, config.locale)} · {t('subscriptions.weeks', { count: q.weeks })}</strong>
      <div className="merqa-ac-rows merqa-ac-num">
        <div className="merqa-ac-row"><span>{t('subscriptions.unit')} · {t('order.quantity', { count: q.quantity })}</span><span>{price(q.unit)}</span></div>
        <div className="merqa-ac-row"><span>{t('order.shipping')}</span><span>{price(q.shipping)}</span></div>
        <div className="merqa-ac-row"><span>{t('order.tax')}</span><span>{price(q.tax)}</span></div>
        <div className="merqa-ac-row"><strong>{t('order.total')}</strong><strong>{price(q.total)}</strong></div>
      </div>
      <p className="merqa-ac-sub-terms">{q.terms}</p>
    </>
  )
}
