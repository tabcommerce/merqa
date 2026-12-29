import { Button, Card, Empty, Pagination } from '@project-w/storefront-ui'
import { ChevronDown } from 'lucide-react'
import * as React from 'react'

import type { CompanyPurchase } from '../../../deposits'
import type { CompanyPayment, OrderRow } from '../api'
import { useApp } from '../context'
import { date, money } from '../format'
import { dueText, orderFacts, payHref, payLabel, statusLabel } from '../order-state'
import { href } from '../routes'
import { OrdersSkeleton } from '../skeletons'
import { LoadError, Thumb, useLoad, useTitle } from '../ui'
import { BuyAgain } from './BuyAgain'

/** One card per order, newest first: a shopper's purchases, not a table of records. */
export function OrdersView({ page }: { page: number }) {
  const { config, t, api, navigate, account } = useApp()
  const load = useLoad(() => api.orders(page), [page])
  useTitle(t('account.orders'))
  const rows = load.data?.orders ?? []
  // A customer who also buys for a company sees which orders are their own.
  const mixed = Boolean(account.company_locations?.length || rows.some((o) => o.company_purchase))
  // Without a single photo on the page every card would open with an empty frame.
  const photos = rows.some((o) => o.items.some((i) => i.image))
  return (
    <div className="merqa-ac-stack">
      <h1 className="merqa-ac-title">{t('account.orders')}</h1>
      {load.loading && !load.data ? (
        <OrdersSkeleton />
      ) : load.error ? (
        <LoadError error={load.error} onRetry={load.reload} />
      ) : !rows.length ? (
        <Card>
          <Empty heading={t('account.no_orders')} action={{ content: t('account.start_shopping'), url: config.home_url }} />
        </Card>
      ) : (
        <>
          <ul className="merqa-ac-orders">
            {rows.map((o, i) => <OrderCard key={o.id} order={o} index={i} mixed={mixed} photos={photos} />)}
          </ul>
          {load.data!.pages > 1 ? (
            <div className="merqa-ac-pages">
              <Pagination page={load.data!.page} pageCount={load.data!.pages} onPageChange={(n) => navigate(href({ name: 'orders', page: n }, config.prefix))} />
            </div>
          ) : null}
        </>
      )}
    </div>
  )
}

/**
 * One order as a purchase: the goods first, then where it stands in plain words, over its number, day and total in small
 * print; whom it is for and what is owed now close the card, with one way on beside them. Orders of the same goods
 * differ by their location and PO number, so those stay on the card; the company and the names of the three open from them.
 */
function OrderCard({ order: o, index, mixed, photos }: { order: OrderRow; index: number; mixed: boolean; photos: boolean }) {
  const { config, t } = useApp()
  const m = (n: number) => money(n, o.currency, o.currency_decimals, config.locale)
  const facts = orderFacts(o)
  const lines = o.line_count ?? o.items.length
  const [failed, setFailed] = React.useState<string[]>([])
  const goods = o.items.map((item) => failed.includes(item.image) ? { ...item, image: '' } : item)
    .sort((a, b) => +!a.image - +!b.image)
  // Keep the product identifiable when a thumbnail URL no longer works.
  function imageFailed(event: React.SyntheticEvent) {
    const src = event.target instanceof HTMLImageElement && event.target.getAttribute('src')
    if (src) setFailed((urls) => [...urls, src])
  }
  // Goods with photos stand side by side, up to four, or three and how many more; else one photo or frame beside the names.
  const many = lines > 1 && goods[0]?.image
  const shown = many ? goods.slice(0, lines > 4 ? 3 : 4) : [goods[0]]
  const rest = many ? lines - shown.length : 0
  // A photo says its name to a screen reader; what has none is named in print.
  const names = (many ? shown.filter((i) => !i?.image) : goods).map((i) => i?.name).join(' · ')
  const owed = o.company_payment
  const pay = payHref(o)
  const payText = t(payLabel(owed))
  return (
    <li className="merqa-ac-order-card" style={{ '--i': Math.min(index, 8) } as React.CSSProperties}>
      <div className="merqa-ac-order-card__item">
        {photos ? (
          <div className="merqa-ac-order-card__goods" onErrorCapture={imageFailed}>
            {shown.map((i, n) => <Thumb key={n} src={i?.image ?? ''} alt={(many && i?.name) || ''} />)}
            {rest > 0 ? <span className="merqa-ac-thumb" dir="ltr">+{rest}</span> : null}
          </div>
        ) : null}
        <div>
          {names ? <p className="merqa-ac-order-card__name">{names}</p> : null}
          <p className="merqa-ac-meta">{o.item_count === 1 ? t('account.item') : t('account.items', { count: o.item_count })}</p>
        </div>
      </div>
      <div className="merqa-ac-order-card__body">
        <div className="merqa-ac-order-card__head">
          <p className="merqa-ac-order-card__status">
            {facts.length ? <Said facts={facts.map(([label, fact]) => [label, t(fact.key)])} /> : statusLabel(o.status, o.status_name, o.shipment_state, t)}
          </p>
          <p className="merqa-ac-meta">
            <a className="merqa-ac-order-card__number" href={href({ name: 'order', id: o.id }, config.prefix)} aria-label={t('order.title', { name: '#' + o.number })}>#{o.number}</a>
            {'\u00a0· '}<span>{date(o.created_at, config.locale)}</span>
            {'\u00a0· '}<span className="merqa-ac-num"><span className="merqa-ac-sr">{t('order.total')} </span>{m(o.total)}</span>
          </p>
        </div>
        <div className="merqa-ac-order-card__more">
          {o.company_purchase ? <Buyer of={o.company_purchase} /> : mixed ? <p>{t('company_personal')}</p> : null}
          {owed ? <Owed payment={owed} amount={m(owed.amount)} /> : null}
        </div>
        <div className="merqa-ac-order-card__action">
          {pay ? <Button variant="primary" asChild><a href={pay} aria-label={`${payText}: #${o.number}`}>{payText}</a></Button> : <BuyAgain id={o.id} number={o.number} />}
        </div>
      </div>
    </li>
  )
}

/** Facts side by side in plain words; what each one is, a screen reader says first. */
function Said({ facts }: { facts: readonly (readonly [label: string, value: string])[] }) {
  const { t } = useApp()
  return facts.map(([label, value]) => (
    <span key={label} className="merqa-ac-said"><span className="merqa-ac-sr">{t(label)} </span>{value}</span>
  ))
}

/** Whom a company order is for: the location and PO number as they are, opening to the company and each one's name. */
function Buyer({ of: { company, location, po = '' } }: { of: CompanyPurchase }) {
  const { t } = useApp()
  const facts = ([['order.company', company], ['order.location', location], ['order.po', po]] as const).filter(([, value]) => value)
  if (!facts.length) return null
  return (
    <details className="merqa-ac-order-card__buyer">
      <summary>
        <span><Said facts={location || po ? facts.filter(([label]) => label !== 'order.company') : facts} /></span>
        <ChevronDown size={14} strokeWidth={1.75} aria-hidden="true" />
      </summary>
      <dl>{facts.map(([label, value]) => <div key={label}><dt>{t(label)}</dt><dd>{value}</dd></div>)}</dl>
    </details>
  )
}

/** What a company owes on the order now, by its own name and day, so it is never read as the total. */
function Owed({ payment, amount }: { payment: CompanyPayment; amount: string }) {
  const { config, t } = useApp()
  const due = dueText(payment.due_at, t, (value) => date(value, config.locale))
  return (
    <dl className="merqa-ac-order-card__owed">
      <dt>{t(payment.part === 'balance' ? 'company_balance' : 'order.payment')}</dt>
      <dd className="merqa-ac-num">{amount}</dd>
      {due ? <dd className={'merqa-ac-order-card__due' + (Date.parse(payment.due_at!) < Date.now() ? ' is-late' : '')}>{due}</dd> : null}
    </dl>
  )
}
