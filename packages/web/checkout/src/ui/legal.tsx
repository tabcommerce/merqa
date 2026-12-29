// The market's legal places directly above a placing control (checkout-layout.md "Merchant acknowledgements",
// "Policy links", "Final summary"), shared by the platform checkout page and the <merqa-payment> element:
// the policy introduction and links, the acknowledgement boxes, the final review, then the line asking for
// another press. The merchant's texts are drawn as plain text; every decision is in model.ts.
import { customizationFields } from './CustomizationFields'
import { useSignal } from '@preact/signals'

import * as M from '../model'
import type { T } from '../strings'
import { Deposit } from './Deposit'
import type { PolicyLink } from '../types'

/** A policy opens in a new tab, so the checkout and what the shopper typed stay where they are. */
function Policy({ t, link }: { t: T; link: PolicyLink }) {
  const href = M.policyHref(link.url)
  if (!href) return <span>{link.title}</span>
  return <a href={href} target="_blank" rel="noopener">{link.title}<span class="merqa-co-visually-hidden"> ({t('new_tab')})</span></a>
}

function Links({ t, links }: { t: T; links: PolicyLink[] }) {
  return <>{links.map((link, i) => <>{i ? ' · ' : ''}<Policy key={link.type + link.url} t={t} link={link} /></>)}</>
}

export type Review = ReturnType<typeof M.reviewLines>

/**
 * The final review: each item with what the merchant says about it, then the summary's rows and total. On a phone
 * it is compact: names, prices and totals stay, and the item details open in place under a button.
 */
function FinalReview({ t, review, money, compact }: { t: T; review: Review; money: (n: number) => string; compact: boolean }) {
  const open = useSignal(false)
  const detailed = review.items.some((i) => i.characteristics || i.delivery || i.term)
  const shown = !compact || open.value
  return (
    <section class={'merqa-co-review' + (compact ? ' merqa-co-review--compact' : '')} aria-labelledby="merqa-legal-review-title">
      <div class="merqa-co-review__head">
        <h2 id="merqa-legal-review-title" class="merqa-co-review__title">{t('review_title')}</h2>
        {compact && detailed ? (
          <button type="button" class="merqa-co-link-button merqa-co-review__toggle" aria-expanded={open.value ? 'true' : 'false'} aria-controls="merqa-legal-review-items"
            onClick={() => { open.value = !open.value }}>{t(open.value ? 'hide_details' : 'show_details')}</button>
        ) : null}
      </div>
      <ul id="merqa-legal-review-items" class="merqa-co-review__items">
        {review.items.map((item) => (
          <li key={item.key} class="merqa-co-review__item">
            <span class="merqa-co-review__line">
              <span class="merqa-co-review__name">{item.quantity} × {item.title}{item.variant ? <span class="merqa-co-review__variant"> · {item.variant}</span> : null}</span>
              <span class="merqa-co-review__amount">{money(item.price)}</span>
            </span>
            {customizationFields(item.customization, 'merqa-co-review__meta')}
            {shown && item.characteristics ? <span class="merqa-co-review__text">{item.characteristics}</span> : null}
            {shown && item.term ? <small class="merqa-co-review__meta">{item.term}</small> : null}
            {shown && item.delivery ? <small class="merqa-co-review__meta">{item.delivery}</small> : null}
          </li>
        ))}
      </ul>
      <dl class="merqa-co-review__rows">
        {review.rows.map((row, i) => [
          <dt key={'t' + i}>{row.label}{row.note ? <span class="merqa-co-review__note">{row.note}</span> : null}</dt>,
          <dd key={'d' + i}>{row.amount === null ? t('shipping_pending') : row.amount === 0 && row.kind === 'shipping' ? t('free') : (row.amount < 0 ? '−' + money(-row.amount) : money(row.amount))}</dd>,
        ])}
        <dt class="merqa-co-review__total">{t('total')}</dt>
        <dd class="merqa-co-review__total">{money(review.total)}</dd>
      </dl>
      {review.deposit ? <Deposit {...review.deposit} t={t} money={money} /> : null}
    </section>
  )
}

export type LegalProps = {
  t: T
  checkout: Parameters<typeof M.hasLegalPlaces>[0]
  /** Proofs of the boxes the shopper checked. */
  checked: string[]
  errors: Record<string, string>
  disabled: boolean
  onToggle(proof: string, on: boolean): void
  /** "The terms were updated", drawn above the boxes after a stale submit. */
  termsNotice: string
  /** The final review when the market asks for it (show_final_summary). */
  review: Review | null
  money(amount: number): string
  compact: boolean
  /** The line asking for another press after a change at the final refresh, directly above the button. */
  pressNotice: string
}

export function Legal(props: LegalProps) {
  const { t, checkout: c, checked, errors } = props
  const links = c.policy_links || []
  const boxes = c.acknowledgements || []
  if (!M.hasLegalPlaces(c)) return null
  return (
    <div class="merqa-co-legal">
      <div role="alert">{props.termsNotice ? <p class="merqa-co-legal__notice">{props.termsNotice}</p> : null}</div>
      {c.policy_introduction || links.length ? (
        <div class="merqa-co-policies">
          {c.policy_introduction ? <p class="merqa-co-policies__intro">{c.policy_introduction}</p> : null}
          {links.length ? <p class="merqa-co-policies__links"><Links t={t} links={links} /></p> : null}
        </div>
      ) : null}
      {boxes.length ? (
        <div class="merqa-co-acks">
          {boxes.map((box) => {
            const id = M.acknowledgementId(box.id)
            const error = errors[id]
            return (
              <div key={box.id} class="merqa-co-field merqa-co-ack">
                <label class="merqa-co-check">
                  <input type="checkbox" id={id} name={'acknowledgement-' + box.id} checked={checked.includes(box.proof)} disabled={props.disabled}
                    required={box.required} aria-invalid={error ? 'true' : undefined} aria-describedby={id + '-error'}
                    onChange={(e) => props.onToggle(box.proof, e.currentTarget.checked)} />
                  <span>{box.text}{box.links.length ? <> <Links t={t} links={box.links} /></> : null}</span>
                </label>
                <p id={id + '-error'} class="merqa-co-error" hidden={!error}>{error}</p>
              </div>
            )
          })}
        </div>
      ) : null}
      {props.review ? <FinalReview t={t} review={props.review} money={props.money} compact={props.compact} /> : null}
      <div role="alert">{props.pressNotice ? <p class="merqa-co-legal__press">{props.pressNotice}</p> : null}</div>
    </div>
  )
}
