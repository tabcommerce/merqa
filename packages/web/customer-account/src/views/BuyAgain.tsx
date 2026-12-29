import { Banner, Button, Modal } from '@project-w/storefront-ui'
import { RotateCcw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'

import { ApiError, buyerOf, errorText, type Cart, type Order, type OrderLine } from '../api'
import { buyers, priceChanges, type Buyers, type PriceChange } from '../buy-again'
import { useApp } from '../context'
import { money } from '../format'
import { Alert } from '../ui'

type Outcome = { changes: PriceChange[]; skipped: OrderLine[] }
/** who: the choice still to make, absent once there is an outcome. */
type Step = { order: Order; who?: { buyers: Buyers; cart: Cart }; outcome?: Outcome }

/** What the cart got when it differs from the order; null when there is nothing to say. */
function outcomeOf(order: Order, added: OrderLine[], cart: Cart | null): Outcome | null {
  const outcome = { changes: cart ? priceChanges(order, cart) : [], skipped: order.line_items.filter((l) => !added.includes(l)) }
  return outcome.changes.length || outcome.skipped.length ? outcome : null
}

/**
 * BuyAgain puts an order's items back in the cart at the store's current prices and opens it. A customer who buys for a
 * company first says whom the new order is for; the cart opens at once unless a price moved or an item stayed out, which
 * is said first. Never a filled bar that reads as the main button: outlined in the list, quieter still on the order's page.
 * id: the order's address (an order read by it carries no id of its own); number: the order the button is about, in a list.
 */
export function BuyAgain({ id, number, order }: { id: string; number?: string; order?: Order }) {
  const { config, t, api, account } = useApp()
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState('')
  const [step, setStep] = useState<Step | null>(null)
  const openCart = () => {
    setStep(null)
    if (!config.preview) window.location.assign(config.cart_url)
  }
  const start = async () => {
    setBusy(true)
    setFailed('')
    try {
      const o = order ?? (await api.order(id))
      const who = buyers(o.company_purchase, account.company_locations)
      if (who) return setStep({ order: o, who: { buyers: who, cart: await api.cart() } })
      const { added, cart } = await api.addToCart(o.line_items)
      if (!added.length) return setFailed(t('order.buy_again_failed'))
      const outcome = outcomeOf(o, added, cart)
      if (outcome) setStep({ order: o, outcome })
      else openCart()
    } catch (error) {
      setFailed(errorText(error, t))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="merqa-ac-buy-again">
      <Button variant={number ? 'secondary' : 'tertiary'} icon={number ? null : <RotateCcw size={16} strokeWidth={1.75} />} onClick={() => void start()} loading={busy}
        aria-label={number ? `${t('order.buy_again')}: #${number}` : undefined}>{t('order.buy_again')}</Button>
      {failed ? <p className="merqa-ac-error" role="alert">{failed}</p> : null}
      {step ? <AgainDialog {...step} onCart={openCart} onClose={() => setStep(null)} /> : null}
    </div>
  )
}

/**
 * Whom the new order is for, then what the cart got where it differs from the order. The store confirms the buyer before
 * anything is added; a refusal never falls back to another one.
 */
function AgainDialog({ order: o, who, outcome: known, onCart, onClose }: Step & { onCart: () => void; onClose: () => void }) {
  const { config, t, api, account } = useApp()
  const [choice, setChoice] = useState(who?.buyers.initial ?? null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [stopped, setStopped] = useState(false)
  const [outcome, setOutcome] = useState(known)
  const result = useRef<HTMLDivElement>(null)
  useEffect(() => { if (outcome) result.current?.focus() }, [outcome])
  const m = (n: number) => money(n, o.currency, o.currency_decimals, config.locale)
  const nameOf = (id: string) => {
    if (!id) return t('company_personal')
    const l = account.company_locations?.find((x) => x.id === id)
    return l ? [l.company, l.name].filter(Boolean).join(' · ') : t('company_location')
  }
  // The cart has one buyer: choosing another reprices what is already in it, which the button then says.
  const inCart = who?.cart.items.length ? buyerOf(who.cart) : null
  const switches = choice !== null && inCart !== null && inCart !== choice
  const submit = async () => {
    if (choice === null || busy) return
    setBusy(true)
    setError('')
    try {
      const { added, cart } = await api.addToCart(o.line_items, choice)
      if (!added.length) return setError(t('order.buy_again_failed'))
      const next = outcomeOf(o, added, cart)
      if (next) setOutcome(next)
      else onCart()
    } catch (err) {
      const code = err instanceof ApiError ? err.code : ''
      if (code === 'buyer_changed') {
        setStopped(true)
        setError(t('again.stopped', { name: nameOf(choice) }))
      } else if (code === 'cart_changed') {
        setError(t('again.unavailable', { name: nameOf(choice) }))
        setChoice(null)
      } else setError(errorText(err, t))
    } finally {
      setBusy(false)
    }
  }
  const viewCart = { content: t('wishlist.view_cart'), onAction: onCart }
  if (outcome) {
    return (
      <Modal open title={t('again.added')} onClose={onClose} primaryAction={viewCart}>
        <Modal.Section>
          <div ref={result} tabIndex={-1} className="merqa-ac-step merqa-ac-result merqa-ac-stack merqa-ac-stack--tight">
            {outcome.changes.length ? (
              <section>
                <h3 className="merqa-ac-card-heading">{t('again.changed')}</h3>
                <dl className="merqa-ac-totals">
                  {outcome.changes.map((c, i) => (
                    <div key={i}><dt>{c.name}</dt><dd className="merqa-ac-num"><s className="merqa-ac-meta">{m(c.before)}</s> <strong>{m(c.after)}</strong></dd></div>
                  ))}
                </dl>
              </section>
            ) : null}
            {outcome.skipped.length ? (
              <section>
                <h3 className="merqa-ac-card-heading">{t('again.skipped')}</h3>
                <ul className="merqa-ac-result__list">{outcome.skipped.map((l) => <li key={l.id}>{l.name}</li>)}</ul>
              </section>
            ) : null}
          </div>
        </Modal.Section>
      </Modal>
    )
  }
  return (
    <Modal open title={t('order.buy_again')} onClose={() => { if (!busy) onClose() }}
      primaryAction={stopped ? viewCart : { content: t(switches ? 'again.switch' : 'wishlist.add'), onAction: () => void submit(), loading: busy, disabled: choice === null }}
      secondaryActions={[{ content: t('addresses.cancel'), onAction: onClose, disabled: busy }]}>
      <Modal.Section>
        <div className="merqa-ac-step merqa-ac-stack merqa-ac-stack--tight">
          {error ? <Alert>{error}</Alert> : who?.buyers.lost ? <Banner tone="warning">{t('again.lost', { name: who.buyers.lost })}</Banner> : null}
          {stopped ? null : (
            <>
              <fieldset className="merqa-ac-buyers" disabled={busy}>
                <legend>{t('again.who')}</legend>
                {who?.buyers.options.map((id) => (
                  <label key={id} className="merqa-ac-buyers__option">
                    <input type="radio" name="merqa-again-buyer" value={id} checked={choice === id} onChange={() => { setChoice(id); setError('') }} />
                    <span>{nameOf(id)}</span>
                  </label>
                ))}
              </fieldset>
              <div role="status">{switches ? <Banner tone="warning">{t('again.occupied', { name: nameOf(inCart) })}</Banner> : null}</div>
              <p className="merqa-ac-step__lead">{t('again.prices')}</p>
            </>
          )}
        </div>
      </Modal.Section>
    </Modal>
  )
}
