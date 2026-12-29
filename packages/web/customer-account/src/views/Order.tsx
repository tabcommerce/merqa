import { Badge, Banner, Button, Card, CopyButton, Empty, FormLayout, Input, Layout, useToast } from '@project-w/storefront-ui'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'

import { isDraft, orderDeposit, waitsFor } from '../../../deposits'
import { addressLines, orderDelivery } from '../address'
import { ORDER_STATUS_REGION, OrderStatusBlocks } from '../blocks'
import { ApiError, type Order, type OrderLine, errorText } from '../api'
import { useApp } from '../context'
import { VISIBLE_LINES, date, foldedLines, lineOptions, money, newKey, reviewEntry, withdrawalHref } from '../format'
import { href } from '../routes'
import { type Stage, dueText, fileState, payHref, payLabel, requestStatus, shownInstructions, stage, statusLabel, transferRows, unshipped, updateText } from '../order-state'
import { OrderSkeleton } from '../skeletons'
import { LoadError, ParcelState, ReturnState, Thumb, useLoad, useNarrow, useTitle } from '../ui'
import { Attachments } from './Attachments'
import { BuyAgain } from './BuyAgain'
import { OrderDownloads } from './Downloads'

/**
 * OrderView is the order status page: where the order stands, its parcels and returns, its items and the money.
 * id is the order's address, and what everything asked about it names it by: an order read by it carries no id.
 */
export function OrderView({ id }: { id: string }) {
  const { config, t, api } = useApp()
  const narrow = useNarrow()
  const load = useLoad(() => api.order(id), [id])
  const [order, setOrder] = useState<Order | null>(null)
  const current = order ?? load.data
  useTitle(current ? t('order.title', { name: '#' + current.number }) : t('account.order'))
  // The way back to the orders sits beside the title, not on a line of its own.
  const up = (
    <a className="merqa-ac-up" href={href({ name: 'orders', page: 1 }, config.prefix)} aria-label={t('account.orders')}>
      <ChevronLeft size={20} aria-hidden="true" />
    </a>
  )
  const bare = (body: ReactNode) => (
    <div className="merqa-ac-stack">
      <header className="merqa-ac-head">{up}<div className="merqa-ac-head__text"><h1 className="merqa-ac-title">{t('account.order')}</h1></div></header>
      {body}
    </div>
  )
  if (load.loading && !current) return <OrderSkeleton up={up} />
  if (load.error instanceof ApiError && load.error.code === 'no_order') return bare(<Card><Empty heading={t('order.not_found')} /></Card>)
  if (load.error || !current) return bare(<LoadError error={load.error} onRetry={load.reload} />)
  const o = current
  const m = (n: number) => money(n, o.currency, o.currency_decimals, config.locale)
  const st = stage(o)
  const split = orderDeposit(t, o, config.locale)
  const pay = payHref(o)
  const company = o.company_purchase
  const balanceDue = dueText(o.company_deposit?.balance_due_at, t, (d) => date(d, config.locale))
  const digital = o.line_items.some((l) => l.digital)
  // Files that are ready come first, and are all there is to say about an order of nothing else.
  const files = digital && fileState(o, st) === 'ready'
  const onlyFiles = files && !split && !o.company_payment && st.kind === 'progress' && o.line_items.every((l) => l.virtual)
  const downloads = digital ? <OrderDownloads id={id} order={o} /> : null
  const shipping = orderDelivery(o, [])
  const billing = addressLines(o.billing_address, [])
  const details = [
    company?.company ? { term: t('order.company'), lines: [company.company] } : null,
    company?.location ? { term: t('order.location'), lines: [company.location] } : null,
    company?.po ? { term: t('order.po'), lines: [company.po] } : null,
    company && company.terms > 0 ? { term: t('order.terms'), lines: [t('company_terms', { days: company.terms })] } : null,
    company?.reverse_charge || company?.tax_exempt ? { term: t('order.tax'), lines: [t(company.reverse_charge ? 'company_reverse_charge' : 'company_tax_exempt')] } : null,
    o.email ? { term: t('order.contact'), lines: [o.email] } : null,
    o.payment_method_title ? { term: t('order.payment'), lines: [o.payment_method_title] } : null,
    shipping.lines.length ? { term: t(shipping.pickup ? 'order.pickup_point' : 'order.shipping_address'), lines: shipping.lines } : null,
    shipping.collector ? { term: t('order.collected_by'), lines: [shipping.collector] } : null,
    billing.length ? { term: t('order.billing_address'), lines: shipping.same ? [t('addresses.same_as_shipping')] : billing } : null,
    o.shipping_methods?.length ? { term: t('order.shipping_method'), lines: o.shipping_methods } : null,
  ].filter((d): d is { term: string; lines: string[] } => d !== null)
  const units = o.line_items.reduce((n, l) => n + l.quantity, 0)
  // The withdrawal page with this order identified, where the market offers it (withdrawal.md).
  const withdraw = withdrawalHref(o.withdrawal_url)
  // Contact, payment, addresses and shipping: the sidebar, or right under the status on a phone, not past everything else.
  const facts = details.length ? (
    <Card title={t('order.details')}>
      <dl className="merqa-ac-facts">
        {details.map((d) => (
          <div key={d.term} className="merqa-ac-facts__item">
            <dt>{d.term}</dt>
            <dd>{d.lines.map((l, i) => <span key={i}>{l}</span>)}</dd>
          </div>
        ))}
      </dl>
    </Card>
  ) : null
  return (
    <div className="merqa-ac-stack">
      <header className={'merqa-ac-order-head' + (pay || withdraw ? '' : ' merqa-ac-order-head--quiet')}>
        <div className="merqa-ac-head">
          {up}
          <div className="merqa-ac-head__text">
            <h1 className="merqa-ac-title">{t('order.title', { name: '#' + o.number })}</h1>
            <p className="merqa-ac-head__meta">
              {t('order.placed', { date: date(o.created_at, config.locale) })} · {units === 1 ? t('account.item') : t('account.items', { count: units })}
            </p>
          </div>
        </div>
        <div className="merqa-ac-order-head__actions">
          {pay ? <Button variant="primary" asChild><a href={pay}>{t(payLabel(o.company_payment))}</a></Button> : <BuyAgain id={id} order={o} />}
          {withdraw ? <Button asChild><a href={withdraw}>{t('order.withdraw')}</a></Button> : null}
        </div>
      </header>
      {o.replacement_for ? (
        <Banner tone="info" action={{ content: t('order.view_order'), url: href({ name: 'order', id: o.replacement_for.id }, config.prefix) }}>
          {t('order.replaces', { name: '#' + o.replacement_for.number })}
        </Banner>
      ) : null}
      <Layout>
        <Layout.Section>
          <div className="merqa-ac-stack merqa-ac-stack--tight">
            <OrderStatusBlocks blocks={config.order_status_blocks} />
            {/* The editor's Order status section (customer-account-pages.md "Editor"), marked only in a preview. */}
            <div className="merqa-ac-stack merqa-ac-stack--tight" data-merqa-section={config.preview ? ORDER_STATUS_REGION : undefined}>
              {files ? downloads : null}
              {onlyFiles ? null : <StatusCard order={o} stage={st} money={m} />}
              {files ? null : downloads}
            </div>
            <Attachments order={id} />
            {narrow ? facts : null}
            {o.shipments.length ? <Shipments order={o} stage={st} /> : null}
            {o.returns.length ? <Returns order={o} /> : null}
            {/* The items and what they came to in one card: the totals close the list under a hairline. */}
            <Card title={t('order.items')}>
              <Lines orderNumber={o.number} lines={o.line_items} money={m} display={o.discount_display} />
              <h3 className="merqa-ac-sr">{t('order.summary')}</h3>
              <dl className="merqa-ac-totals">
                <div><dt>{t('order.subtotal')}</dt><dd className="merqa-ac-num">{m(o.discount_display?.subtotal ?? o.totals.subtotal)}</dd></div>
                {o.discount_display ? o.discount_display.discounts.map((d,i)=><div key={i}><dt>{d.title || d.code.toUpperCase() || t('order.discount')}</dt><dd className="merqa-ac-num">−{m(d.amount)}</dd></div>) : o.totals.discount ? <div><dt>{t('order.discount')}</dt><dd className="merqa-ac-num">−{m(o.totals.discount)}</dd></div> : null}
                <div><dt>{t('order.shipping')}</dt><dd className="merqa-ac-num">{o.totals.shipping ? m(o.totals.shipping) : t('order.free')}</dd></div>
                {o.totals.tax ? <div><dt>{t(o.tax_included ? 'wishlist.tax_included' : 'order.tax')}</dt><dd className="merqa-ac-num">{m(o.totals.tax)}</dd></div> : null}
                <div className="merqa-ac-totals__total"><dt>{t('order.total')}</dt><dd className="merqa-ac-num"><span className="merqa-ac-currency">{o.currency}</span>{m(o.totals.total)}</dd></div>
                {split?.rows.map((r, i) => (
                  <div key={r.label}>
                    <dt>{r.label}{i === 1 && balanceDue ? <span className="merqa-ac-meta">{balanceDue}</span> : null}</dt>
                    <dd className="merqa-ac-num">{m(r.amount)}</dd>
                  </div>
                ))}
                {o.refunds.length
                  ? o.refunds.map((r) => (
                    <div key={r.id} className="merqa-ac-totals__refund">
                      <dt>{[t('order.refund'), date(r.created_at, config.locale), r.reason].filter(Boolean).join(' · ')}</dt>
                      <dd className="merqa-ac-num">−{m(r.amount)}</dd>
                    </div>
                  ))
                  : o.totals.refunded ? <div className="merqa-ac-totals__refund"><dt>{t('order.refunded')}</dt><dd className="merqa-ac-num">−{m(o.totals.refunded)}</dd></div> : null}
                {o.totals.refunded ? (
                  <div className="merqa-ac-totals__net"><dt>{t('order.net_payment')}</dt><dd className="merqa-ac-num">{m(o.totals.total - o.totals.refunded)}</dd></div>
                ) : null}
              </dl>
            </Card>
            <ServiceRequests id={id} order={o} onChange={setOrder} />
          </div>
        </Layout.Section>
        {!narrow && facts ? (
          <Layout.Section variant="oneThird">
            <div className="merqa-ac-stack merqa-ac-stack--tight">{facts}</div>
          </Layout.Section>
        ) : null}
      </Layout>
    </div>
  )
}

const STEPS = ['order.step_placed', 'order.step_processing', 'order.step_shipped', 'order.step_completed'] as const

/**
 * StatusCard says where the order stands: progress while it is being
 * fulfilled (placed, being prepared, shipped, completed), what is needed when
 * it waits for payment, and the outcome when it was cancelled or refunded;
 * then the notes the store sent.
 */
function StatusCard({ order: o, stage: st, money: m }: { order: Order; stage: Stage; money: (n: number) => string }) {
  const { config, t } = useApp()
  const pay = payHref(o)
  const lastShipped = o.shipments.filter((s) => s.status === 'shipped' && s.shipped_at).map((s) => s.shipped_at).sort().pop()
  let title = statusLabel(o.status, o.status_name, 'none', t)
  let text: string | null = null
  if (st.kind === 'unpaid') [title, text] = [t('order.unpaid_title'), t('order.awaiting_payment')]
  else if (st.kind === 'failed') [title, text] = [t('order.failed_title'), pay ? t('order.failed_text') : null]
  else if (st.kind === 'on_hold') [title, text] = [t('order.on_hold_title'), t('order.on_hold_text')]
  else if (st.kind === 'bank_processing') [title, text] = [t('order.bank_processing_title'), t('order.bank_processing_text')]
  else if (st.kind === 'disputed') [title, text] = [t('order.disputed_title'), t('order.disputed_text')]
  else if (st.kind === 'cancelled') [title, text] = [t('order.cancelled_title'), [t('order.cancelled_text'), o.totals.refunded ? t('order.refunded_text', { amount: m(o.totals.refunded) }) : ''].filter(Boolean).join(' ')]
  else if (st.kind === 'refunded') [title, text] = [t('order.refunded_title'), t('order.refunded_text', { amount: m(o.totals.refunded || o.totals.total) })]
  else if (st.kind === 'progress') {
    title = st.step === 3 ? t('order.step_completed') : st.step === 2 ? (st.shipping === 'partial' ? t('order.partially_shipped') : t('order.step_shipped')) : t('order.step_processing')
    text = st.step >= 2 && lastShipped ? t('order.shipped_on', { date: date(lastShipped, config.locale) }) : null
  }
  // A company order waiting for its deposit or balance is headed by that; one on its way keeps its own status.
  const split = orderDeposit(t, o, config.locale)
  const waits = waitsFor(t, o, split)
  // An instalment paid here is not one to pay by the store's instructions: only the terms of the balance are left to say.
  const note = pay && split && o.company_deposit ? orderDeposit(t, { ...o, company_deposit: { ...o.company_deposit, received: true } }, config.locale)!.note : split?.note
  if (waits) [title, text] = [waits, note || (isDraft(o) ? t('company_review_notice') : null)]
  const owed = isDraft(o) ? null : o.company_payment
  const owedLabel = owed && (owed.part === 'full' ? t('order.payment_due') : split?.rows[owed.part === 'deposit' ? 0 : 1]?.label ?? t('order.payment_due'))
  // A provider bank transfer is told by its values, never by Bridge's English sentence.
  const transfer = st.kind === 'unpaid' || st.kind === 'on_hold' ? transferRows(o, m, config.locale) : []
  if (transfer.length) text = t('order.transfer_text')
  const instructions = shownInstructions(o, st) || null
  return (
    <Card>
      <div className="merqa-ac-status">
        <div className="merqa-ac-status__head">
          <h2 className="merqa-ac-status__title">{title}</h2>
          {text ? <p className="merqa-ac-status__text">{text}</p> : null}
          {split && !waits ? <p className="merqa-ac-status__text">{[split.status, note].filter(Boolean).join(' · ')}</p> : null}
        </div>
        {owed ? (
          <dl className="merqa-ac-owed">
            <dt>{owedLabel}</dt>
            <dd className="merqa-ac-owed__amount merqa-ac-num">{m(owed.amount)}</dd>
            {owed.due_at ? <dd className="merqa-ac-meta">{dueText(owed.due_at, t, (d) => date(d, config.locale))}</dd> : null}
          </dl>
        ) : null}
        {st.kind === 'progress' ? (
          <ol className="merqa-ac-steps" aria-label={t('order.progress')}>
            {STEPS.map((key, i) => {
              const label = i === 2 && st.shipping === 'partial' ? t('order.partially_shipped') : t(key)
              return (
                <li key={key} className={'merqa-ac-steps__step' + (i <= st.step ? ' is-done' : '') + (i === st.step ? ' is-current' : '')} aria-current={i === st.step ? 'step' : undefined}>
                  <span className="merqa-ac-steps__label">{label}</span>
                  {i === 0 ? <span className="merqa-ac-meta">{date(o.created_at, config.locale)}</span> : null}
                  {i === 2 && lastShipped ? <span className="merqa-ac-meta">{date(lastShipped, config.locale)}</span> : null}
                </li>
              )
            })}
          </ol>
        ) : null}
        {instructions ? <p className="merqa-ac-status__instructions">{instructions}</p> : null}
        {transfer.length ? (
          <dl className="merqa-ac-transfer">
            {transfer.map((row) => (
              <div key={row.key} className="merqa-ac-transfer__row">
                <dt className="merqa-ac-meta">{t(row.key)}</dt>
                <dd><span className="merqa-ac-transfer__value">{row.shown}</span><CopyButton value={row.copy} accessibilityLabel={t('order.copy_label', { label: t(row.key) })} /></dd>
              </div>
            ))}
          </dl>
        ) : null}
        {o.updates.length ? (
          <div className="merqa-ac-updates">
            <h3 className="merqa-ac-card-heading">{t('order.updates')}</h3>
            <ol>
              {o.updates.map((u, i) => (
                <li key={i}><time dateTime={u.date} className="merqa-ac-meta">{date(u.date, config.locale)}</time><p>{updateText(u, t)}</p></li>
              ))}
            </ol>
          </div>
        ) : null}
      </div>
    </Card>
  )
}

/** Items is a strip of line photos with their quantities (the first six, then how many more), for parcels and returns. */
function Items({ order: o, items }: { order: Order; items: { line_id: number; quantity: number }[] }) {
  const { t } = useApp()
  const lines = new Map(o.line_items.map((l) => [l.id, l]))
  const shown = items.slice(0, 6)
  const count = items.reduce((n, i) => n + i.quantity, 0)
  return (
    <div className="merqa-ac-strip">
      <ul className="merqa-ac-strip__items">
        {shown.map((i) => {
          const line = lines.get(i.line_id)
          return <li key={i.line_id}><Thumb src={line?.image ?? ''} alt={line?.name ?? ''} quantity={i.quantity} size="small" /></li>
        })}
        {items.length > shown.length ? <li className="merqa-ac-strip__more" aria-hidden="true">+{items.length - shown.length}</li> : null}
      </ul>
      <span className="merqa-ac-meta">{count === 1 ? t('account.item') : t('account.items', { count })}</span>
    </div>
  )
}

function safeHttpUrl(raw: string | undefined): string | null {
  if (!raw) return null
  try {
    const u = new URL(raw)
    return u.protocol === 'https:' || u.protocol === 'http:' ? u.href : null
  } catch {
    return null
  }
}

/** Shipments are the order's parcels: shipped with carrier, tracking and date, or being prepared; then what is in no parcel yet. */
function Shipments({ order: o, stage: st }: { order: Order; stage: Stage }) {
  const { config, t } = useApp()
  const rest = st.kind === 'progress' && st.step < 3 ? unshipped(o) : []
  return (
    <Card title={t('order.shipments')}>
      <ol className="merqa-ac-parcels">
        {o.shipments.map((s, i) => {
          const trackingHref = safeHttpUrl(s.tracking_url)
          return (
          <li key={s.id} className="merqa-ac-parcel">
            <div className="merqa-ac-parcel__head">
              <div className="merqa-ac-parcel__title">
                <span className="merqa-ac-parcel__name">{t('order.shipment', { number: i + 1 })}</span>
                <ParcelState shipped={s.status === 'shipped'} label={s.status === 'shipped' ? t('order.step_shipped') : t('order.preparing')} />
              </div>
              {trackingHref ? (
                <Button asChild><a href={trackingHref} target="_blank" rel="noopener noreferrer">{t('order.track')}</a></Button>
              ) : null}
            </div>
            {s.status === 'shipped' ? (
              <p className="merqa-ac-meta">
                {[s.shipped_at ? t('order.shipped_on', { date: date(s.shipped_at, config.locale) }) : '', s.carrier].filter(Boolean).join(' · ')}
                {s.tracking_number ? <>{s.shipped_at || s.carrier ? ' · ' : ''}<span className="merqa-ac-num">{s.tracking_number}</span></> : null}
              </p>
            ) : null}
            <Items order={o} items={s.items} />
          </li>
          )
        })}
        {rest.length ? (
          <li className="merqa-ac-parcel">
            <div className="merqa-ac-parcel__head"><span className="merqa-ac-parcel__name">{t('order.not_shipped')}</span></div>
            <Items order={o} items={rest.map((r) => ({ line_id: r.line.id, quantity: r.quantity }))} />
          </li>
        ) : null}
      </ol>
    </Card>
  )
}

/** Returns the store authorized: their state, what comes back (and arrived) and the replacement order of an exchange. */
function Returns({ order: o }: { order: Order }) {
  const { config, t } = useApp()
  return (
    <Card title={t('order.returns')}>
      <ol className="merqa-ac-parcels">
        {o.returns.map((r, i) => {
          const count = r.items.reduce((n, x) => n + x.quantity, 0)
          const received = r.items.reduce((n, x) => n + x.received, 0)
          return (
            <li key={r.id} className="merqa-ac-parcel">
              <div className="merqa-ac-parcel__head">
                <div className="merqa-ac-parcel__title">
                  <span className="merqa-ac-parcel__name">{t('order.return', { number: i + 1 })}</span>
                  <ReturnState status={r.status} label={t('order.return_' + r.status)} />
                </div>
              </div>
              <p className="merqa-ac-meta">
                {[r.created_at ? t('order.return_started', { date: date(r.created_at, config.locale) }) : '', r.status === 'partially_received' ? t('order.return_progress', { received, count }) : ''].filter(Boolean).join(' · ')}
              </p>
              <Items order={o} items={r.items} />
              {r.replacement ? (
                <a className="merqa-ac-parcel__link" href={href({ name: 'order', id: r.replacement.id }, config.prefix)}>
                  <span>{t('order.replacement', { name: '#' + r.replacement.number })}</span>
                  {r.replacement.status || r.replacement.status_name ? <span className="merqa-ac-parcel__state">{statusLabel(r.replacement.status, r.replacement.status_name, 'none', t)}</span> : null}
                  <ChevronRight size={16} aria-hidden="true" />
                </a>
              ) : null}
            </li>
          )
        })}
      </ol>
    </Card>
  )
}

/**
 * Lines are the order's items in the main column: photo, name, options,
 * quantity and line price (the price before a discount struck through), and
 * Write a review (or Edit review) where the line takes one.
 * Past five lines the rest fold behind one control, so a 20- or 80-line
 * order keeps the page readable; showing them moves focus to the first
 * line that appeared.
 */
function Lines({ orderNumber, lines, money: m, display }: { orderNumber: string; lines: OrderLine[]; display?: Order['discount_display']; money: (n: number) => string }) {
  const { t } = useApp()
  const [open, setOpen] = useState(false)
  const folded = foldedLines(lines.length)
  const shown = folded && !open ? lines.slice(0, VISIBLE_LINES) : lines
  const reveal = (el: HTMLLIElement | null) => {
    if (el && open) el.focus({ preventScroll: true })
  }
  return (
    <div className="merqa-ac-lines-wrap">
      <ul className="merqa-ac-lines">
        {shown.map((l, i) => {
          const savings = display?.lines[i] ?? []
          const price = l.subtotal - savings.reduce((sum,d)=>sum+d.amount,0)
          const review = reviewEntry(orderNumber, l)
          return (
          <li key={i} className="merqa-ac-lines__row" ref={folded && i === VISIBLE_LINES ? reveal : undefined} tabIndex={folded && i === VISIBLE_LINES ? -1 : undefined}>
            <Thumb src={l.image} alt={l.name} />
            <span className="merqa-ac-lines__name">
              <span>{l.name}</span>
              <span className="merqa-ac-meta">{[...lineOptions(l), t('order.quantity', { count: l.quantity })].join(' · ')}</span>
              {savings.map((d,n)=><span className="merqa-ac-meta" key={n}>{d.title || d.code.toUpperCase() || t('order.discount')} −{m(d.amount)}</span>)}
              {l.refunded_quantity || l.returned_quantity ? (
                <span className="merqa-ac-lines__state">
                  {[l.refunded_quantity ? t('order.line_refunded', { count: l.refunded_quantity }) : '', l.returned_quantity ? t('order.line_returned', { count: l.returned_quantity }) : ''].filter(Boolean).join(' · ')}
                </span>
              ) : null}
              {review ? <span className="merqa-ac-lines__review"><Button variant="plain" asChild><a href={review.href}>{t(review.label)}</a></Button></span> : null}
            </span>
            <span className="merqa-ac-lines__price merqa-ac-num">
              {l.subtotal > price ? <s className="merqa-ac-meta">{m(l.subtotal)}</s> : null}
              <span>{m(price)}</span>
            </span>
          </li>
        )})}
      </ul>
      {folded ? (
        <div className="merqa-ac-lines__more">
          <Button variant="plain" onClick={() => setOpen((v) => !v)} aria-expanded={open}>
            {open ? t('order.show_fewer') : t('order.show_more', { count: folded })}
          </Button>
        </div>
      ) : null}
    </div>
  )
}

/** ServiceRequests: return or cancellation requests (not refunds); one key per attempt, reused on retry. */
function ServiceRequests({ id, order, onChange }: { id: string; order: Order; onChange: (o: Order) => void }) {
  const { t, api } = useApp()
  const sr = order.service_requests
  const [kind, setKind] = useState<'return' | 'cancel' | null>(null)
  const [reason, setReason] = useState('')
  const [key, setKey] = useState(newKey)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const errRef = useRef<HTMLDivElement>(null)
  const toast = useToast()
  useEffect(() => { if (error) errRef.current?.focus() }, [error])
  // Going back from the form returns to the button that opened it.
  const openers = useRef<HTMLDivElement>(null)
  const opened = useRef<'return' | 'cancel' | null>(null)
  useEffect(() => {
    if (!kind && opened.current) openers.current?.querySelector<HTMLElement>(`[data-kind="${opened.current}"]`)?.focus()
    opened.current = kind
  }, [kind])
  const pending = sr.requests.filter((r) => r.status === 'pending' || r.status === 'requested')
  if (!sr.can_return && !sr.can_cancel && !sr.requests.length) return null
  const send = async () => {
    if (!kind || busy) return
    setBusy(true)
    setError(null)
    try {
      onChange(await api.requestService(id, { kind, reason, idempotency_key: key }))
      toast.show({ content: t('order.request_saved') })
      setKind(null)
      setReason('')
      setKey(newKey())
    } catch (err) {
      // A lost answer is retried with the same key; a refusal starts over with a new one.
      if (!(err instanceof ApiError && err.retryable)) setKey(newKey())
      setError(errorText(err, t))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Card title={t('order.help')}>
      <div className="merqa-ac-stack merqa-ac-stack--tight">
        {sr.requests.map((r) => {
          const req = requestStatus(r.status, t)
          return (
            <div key={r.id} className="merqa-ac-request">
              <span>{r.kind === 'return' ? t('order.request_return_label') : t('order.request_cancel_label')}</span>
              <Badge tone={req.tone}>{req.label}</Badge>
              {r.response ? <p className="merqa-ac-meta">{r.response}</p> : null}
            </div>
          )
        })}
        {kind ? (
          <FormLayout>
            {error ? <div ref={errRef} tabIndex={-1}><Banner tone="critical">{error}</Banner></div> : null}
            <p className="merqa-ac-step__title">{t(kind === 'return' ? 'order.request_return_label' : 'order.request_cancel_label')}</p>
            <Input label={t('order.request_reason')} multiline={3} autoFocus maxLength={1000} value={reason} onChange={setReason} />
            <div className="merqa-ac-actions">
              <Button onClick={() => setKind(null)} disabled={busy}>{t('addresses.cancel')}</Button>
              <Button variant="primary" onClick={send} loading={busy}>{t('order.request_submit')}</Button>
            </div>
          </FormLayout>
        ) : pending.length === 0 ? (
          <div ref={openers} className="merqa-ac-actions merqa-ac-actions--start">
            {sr.can_return ? <Button data-kind="return" onClick={() => setKind('return')}>{t('order.request_return')}</Button> : null}
            {sr.can_cancel ? <Button data-kind="cancel" onClick={() => setKind('cancel')}>{t('order.request_cancel')}</Button> : null}
          </div>
        ) : null}
      </div>
    </Card>
  )
}
