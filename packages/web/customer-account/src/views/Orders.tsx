import { Button, Card, Empty, Pagination } from '@project-w/storefront-ui'
import { RotateCcw } from 'lucide-react'
import { useState } from 'react'
import type * as React from 'react'

import { companyName, orderDeposit, waitsFor } from '../../../deposits'
import type { OrderRow } from '../api'
import { useApp } from '../context'
import { date, money } from '../format'
import { href } from '../routes'
import { OrdersSkeleton } from '../skeletons'
import { LoadError, StatusLine, Thumbs, useLoad, useTitle } from '../ui'
import { payHref, statusLabel } from '../order-state'

/** One card per order, newest first. */
export function OrdersView({ page }: { page: number }) {
  const { config, t, api, navigate, account } = useApp()
  const load = useLoad(() => api.orders(page), [page])
  useTitle(t('account.orders'))
  // A customer who also buys for a company sees which orders are their own.
  const mixed = Boolean(account.company_locations?.length || load.data?.orders.some((o) => o.company_purchase))
  return (
    <div className="merqa-ac-stack">
      <h1 className="merqa-ac-title">{t('account.orders')}</h1>
      {load.loading && !load.data ? (
        <OrdersSkeleton />
      ) : load.error ? (
        <LoadError error={load.error} onRetry={load.reload} />
      ) : !load.data!.orders.length ? (
        <Card>
          <Empty heading={t('account.no_orders')} action={{ content: t('account.start_shopping'), url: config.home_url }} />
        </Card>
      ) : (
        <>
          <ul className="merqa-ac-orders">
            {load.data!.orders.map((o, i) => <OrderCard key={o.id} order={o} index={i} mixed={mixed} />)}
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

function OrderCard({ order: o, index, mixed }: { order: OrderRow; index: number; mixed: boolean }) {
  const { config, t } = useApp()
  const view = href({ name: 'order', id: o.id }, config.prefix)
  const title = t('order.title', { name: '#' + o.number })
  const split = orderDeposit(t, o, config.locale)
  const waits = waitsFor(t, o, split)
  const label = waits || statusLabel(o.status, o.status_name, o.shipment_state, t)
  const buyer = o.company_purchase
  const pay = payHref(o)
  return (
    <li className="merqa-ac-order-card" style={{ '--i': Math.min(index, 8) } as React.CSSProperties}>
      <div className="merqa-ac-order-card__head">
        <StatusLine status={waits ? 'pending' : o.status} label={label} shipping={o.shipment_state} />
        <span className="merqa-ac-meta">{date(o.created_at, config.locale)}</span>
      </div>
      {/* The photos open the order too; keyboards and screen readers use the order number's link below. */}
      <a className="merqa-ac-order-card__thumbs" href={view} tabIndex={-1} aria-hidden="true">
        <Thumbs items={o.items} total={o.item_count} />
      </a>
      <div className="merqa-ac-order-card__footer">
        <div className="merqa-ac-order-card__body">
          <a className="merqa-ac-order-card__number" href={view}>{title}</a>
          <div className="merqa-ac-order-card__items">
            <span>{o.item_count === 1 ? t('account.item') : t('account.items', { count: o.item_count })}</span>
            <span aria-hidden="true">·</span>
            <span className="merqa-ac-order-card__total merqa-ac-num">{money(o.total, o.currency, o.currency_decimals, config.locale)}</span>
            {!waits && split?.rows.length ? <><span aria-hidden="true">·</span><span>{split.status}</span></> : null}
          </div>
          {buyer || mixed ? (
            <div className="merqa-ac-order-card__buyer">
              <span>{buyer ? companyName(buyer) : t('company_personal')}</span>
              {buyer?.po ? <span>{t('company_po_number', { number: buyer.po })}</span> : null}
            </div>
          ) : null}
        </div>
        {pay ? <Button variant="primary" asChild><a href={pay}>{t('order.pay_now')}</a></Button> : <BuyAgain orderId={o.id} />}
      </div>
    </li>
  )
}

/**
 * BuyAgain puts the order's items back in the cart and opens it: a quiet action on an order's card and on its page,
 * never a filled bar that reads as the page's main button (or as a disabled one).
 */
export function BuyAgain({ orderId, lines }: { orderId: string; lines?: { product_id: number; variation_id: number; quantity: number }[] }) {
  const { config, t, api } = useApp()
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const run = async () => {
    setBusy(true)
    setFailed(false)
    try {
      const items = lines ?? (await api.order(orderId)).line_items
      const added = await api.buyAgain(items)
      if (added > 0) {
        if (!config.preview) window.location.assign(config.cart_url)
      } else setFailed(true)
    } catch {
      setFailed(true)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="merqa-ac-buy-again">
      <Button variant="tertiary" icon={<RotateCcw size={16} strokeWidth={1.75} />} onClick={run} loading={busy}>{t('order.buy_again')}</Button>
      {failed ? <p className="merqa-ac-error" role="alert">{t('order.buy_again_failed')}</p> : null}
    </div>
  )
}
