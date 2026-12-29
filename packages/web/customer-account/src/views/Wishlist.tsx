import { Button, Card, Empty, useToast } from '@project-w/storefront-ui'
import { ImageIcon, ShoppingBag, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type * as React from 'react'

import type { Wishlist, WishlistItem } from '../api'
import { useApp } from '../context'
import { money } from '../format'
import { WishlistSkeleton } from '../skeletons'
import { Img, LoadError, useLoad, useTitle } from '../ui'

/**
 * Wishlist: the customer's saved products as cards, newest first, photo first
 * and then name and price. A product with one variant goes to the cart from
 * here; one with options opens its page; sold-out products stay listed, marked
 * on the photo. Removing takes the card away at once
 * and puts it back if the store refuses.
 */
export function WishlistView() {
  const { config, t, api } = useApp()
  const load = useLoad(() => api.wishlist(), [])
  const [list, setList] = useState<Wishlist | null>(null)
  const toast = useToast()
  const [busy, setBusy] = useState<number | null>(null)
  const headingRef = useRef<HTMLHeadingElement>(null)
  const listRef = useRef<HTMLUListElement>(null)
  const pendingFocus = useRef<number | null>(null)
  useTitle(t('account.wishlist'))
  const current = list ?? load.data

  useEffect(() => {
    if (pendingFocus.current === null) return
    const idx = pendingFocus.current
    pendingFocus.current = null
    if (idx >= 0) {
      const card = listRef.current?.children.item(idx) as HTMLElement | null
      const next = card?.querySelector<HTMLElement>('.merqa-ac-product__remove, a.merqa-ac-product__title')
      if (next) { next.focus(); return }
    }
    headingRef.current?.focus()
  }, [current?.items.length])

  const add = async (item: WishlistItem) => {
    if (busy === item.product_id) return
    setBusy(item.product_id)
    const added = await api.addToCart([{ product_id: item.product_id, variation_id: item.variant_id, quantity: 1 }]).then((r) => r.added.length, () => 0)
    setBusy(null)
    toast.show(added
      ? { content: t('wishlist.added', { name: item.title }), action: { content: t('wishlist.view_cart'), onAction: () => window.location.assign(config.cart_url) } }
      : { tone: 'critical', content: t('wishlist.add_failed') })
  }
  const remove = async (item: WishlistItem, index: number) => {
    if (!current) return
    const before = current
    const next = current.items.filter((i) => i.product_id !== item.product_id)
    pendingFocus.current = next.length ? Math.min(index, next.length - 1) : -1
    setList({ ...current, items: next })
    try {
      await api.removeFromWishlist(item.product_id)
    } catch {
      pendingFocus.current = null
      setList(before)
      toast.show({ tone: 'critical', content: t('wishlist.remove_failed') })
    }
  }

  return (
    <div className="merqa-ac-stack">
      <div className="merqa-ac-page-head">
        <h1 ref={headingRef} tabIndex={-1} className="merqa-ac-title">{t('account.wishlist')}</h1>
        {current?.items.length ? <span className="merqa-ac-meta">{t('wishlist.count', { count: current.items.length })}</span> : null}
      </div>
      {load.loading && !current ? (
        <WishlistSkeleton />
      ) : load.error || !current ? (
        <LoadError error={load.error} onRetry={load.reload} />
      ) : !current.items.length ? (
        <Card>
          <Empty heading={t('wishlist.empty')} action={{ content: t('account.start_shopping'), url: config.home_url }}>
            <p>{t('wishlist.empty_text')}</p>
          </Empty>
        </Card>
      ) : (
        <ul ref={listRef} className="merqa-ac-products">
          {current.items.map((item, i) => {
            const m = (n: number) => money(n, current.currency, current.currency_decimals, config.locale)
            return (
              <li key={item.product_id} className={'merqa-ac-product' + (item.in_stock ? '' : ' merqa-ac-product--sold-out')} style={{ '--i': Math.min(i, 8) } as React.CSSProperties}>
                <a className="merqa-ac-product__media" href={item.url} tabIndex={-1} aria-hidden="true">
                  {item.image ? <Img src={item.image} alt="" /> : <ImageIcon size={24} strokeWidth={1.5} />}
                </a>
                <button type="button" className="merqa-ac-product__remove" aria-label={t('wishlist.remove_label', { name: item.title })} onClick={() => void remove(item, i)}>
                  <X size={16} strokeWidth={1.75} aria-hidden="true" />
                </button>
                <div className="merqa-ac-product__body">
                  <a className="merqa-ac-product__title" href={item.url}>{item.title}</a>
                  {/* The theme's price block: price and struck price, then unit price, prior price, tax and shipping, delivery time. */}
                  <span className="merqa-ac-product__price merqa-ac-num">
                    <span className="merqa-ac-product__amount">
                      {item.price_varies ? t('wishlist.from', { price: m(item.price) }) : m(item.price)}
                      {item.compare_at && item.compare_at > item.price ? <s>{m(item.compare_at)}</s> : null}
                    </span>
                    {item.unit_price && <small>{item.unit_price.varies ? t('wishlist.from', { price: m(item.unit_price.amount) }) : m(item.unit_price.amount)} / {item.unit_price.reference}</small>}
                    {item.lowest_prior_price != null ? <small>{t('wishlist.lowest_prior_price')} {m(item.lowest_prior_price)}</small> : null}
                    {item.tax_shipping_notice && <small>{t(`wishlist.tax_${item.tax_shipping_notice.tax}`)} · {item.tax_shipping_notice.shipping_url
                      ? <a href={item.tax_shipping_notice.shipping_url}>{(item.tax_shipping_notice.shipping_text || t(`wishlist.shipping_${item.tax_shipping_notice.shipping}`))}</a>
                      : (item.tax_shipping_notice.shipping_text || t(`wishlist.shipping_${item.tax_shipping_notice.shipping}`))}</small>}
                    {item.delivery_time && <small>{item.delivery_time.varies ? t('wishlist.delivery_varies') : t('wishlist.delivery_time')+' '+item.delivery_time.text}</small>}
                  </span>
                </div>
                {item.in_stock ? (
                  <div className="merqa-ac-product__action">
                    {item.variant_id ? (
                      <Button variant="plain" icon={<ShoppingBag size={16} strokeWidth={1.75} />} loading={busy === item.product_id} onClick={() => void add(item)}>{t('wishlist.add')}</Button>
                    ) : (
                      <Button variant="plain" asChild><a href={item.url}>{t('wishlist.choose')}</a></Button>
                    )}
                  </div>
                ) : <span className="merqa-ac-product__badge">{t('wishlist.sold_out')}</span>}
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
