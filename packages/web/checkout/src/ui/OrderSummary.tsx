// The order beside the form, the same on the checkout, the pay page and the thank-you page: a bar with the total that
// folds it on narrow screens, open on wide ones. What the order holds is the page's own (children).
import { useSignal } from '@preact/signals'
import type { ComponentChildren } from 'preact'
import { useEffect } from 'preact/hooks'

import type { T } from '../strings'
import { Icon } from './shared-icons'

export function OrderSummary({ t, wide, detailsRef, title, total, currency, items, note, children }: {
  t: T; wide: boolean; detailsRef?: { current: HTMLDetailsElement | null }
  /** The total's name and amount, and how many items it is for. */
  title: string; total: string; currency: string; items: string
  /** What the total still lacks. */
  note?: string
  children: ComponentChildren
}) {
  const open = useSignal(wide)
  useEffect(() => { if (wide) open.value = true }, [wide])
  return (
    <div class="merqa-co-receipt">
      <details ref={detailsRef} class="merqa-co-summary" open={open.value} onToggle={(e) => { open.value = (e.currentTarget as HTMLDetailsElement).open }}>
        {/* The name replaces the bar's text for a screen reader, so it says the count and the amount too. */}
        <summary class="merqa-co-summary__bar" aria-label={[t(open.value ? 'hide_summary' : 'show_summary'), items, total].join(', ')}>
          <span class="merqa-co-summary__head">
            <span class="merqa-co-summary__label"><span class="merqa-co-summary__title">{t('summary')}</span><span class="merqa-co-summary__count">{items}</span></span>
          </span>
          <span class="merqa-co-summary__end"><span class="merqa-co-summary__total">{total}</span><span class="merqa-co-summary__chevron"><Icon name="chevron" /></span></span>
        </summary>
        <div class="merqa-co-summary__body">
          <h2 class="merqa-co-visually-hidden">{t('summary')}</h2>
          {/* Wide screens, where a layout leads with it (cards.css): what the shopper pays, in the store's heading type. */}
          <div class="merqa-co-summary__lead" aria-hidden="true">
            <span class="merqa-co-summary__lead-label">{title}</span>
            <span class="merqa-co-summary__lead-amount"><span>{total}</span><span class="merqa-co-summary__lead-currency">{currency}</span></span>
            <span class="merqa-co-summary__lead-note">{items}{note ? ' · ' + note : ''}</span>
          </div>
          {children}
        </div>
      </details>
    </div>
  )
}

/** An item's picture with its quantity on the corner. */
export function ItemMedia({ t, image, quantity }: { t: T; image?: string | null; quantity: number }) {
  return (
    <span class="merqa-co-item__media">
      {image ? <img src={image} alt="" loading="lazy" /> : <Icon name="image" class="merqa-co-item__placeholder" />}
      <span class="merqa-co-item__qty" role="img" aria-label={t('quantity', { count: quantity })}>{quantity}</span>
    </span>
  )
}

/** The closing total under the amounts. */
export function Grand({ title, currency, total }: { title: string; currency: string; total: string }) {
  return (
    <div class="merqa-co-grand">
      <span class="merqa-co-grand__label">{title}</span>
      <span class="merqa-co-grand__amount"><span class="merqa-co-grand__currency">{currency}</span><span>{total}</span></span>
    </div>
  )
}
