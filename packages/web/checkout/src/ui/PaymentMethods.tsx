// The payment methods, shared by the platform checkout page and the <merqa-payment> element.
//   One method: nothing to choose. A method with fields shows just its fields; one without shows
//   its name and the store's description.
//   Several: a list of rows (radio and name); the chosen row opens what it needs — the provider's
//   hosted fields (card), where the shopper goes next (PayPal), or the store's own words (cash on
//   delivery, bank transfer).
// Hosted fields mount once per method into an element this component leaves alone (the provider
// owns its children). In the editor's preview nothing loads from a provider: the card fields are
// drawn as they will look.
import { useEffect, useRef } from 'preact/hooks'

import { paymentData } from '../model'
import type { Provider, Providers } from '../payment/providers'
import type { T } from '../strings'
import type { PaymentMethod } from '../types'
import { Icon } from './icons'

type Entry = { method: PaymentMethod; ready: Promise<void> | null }

/** The mounted methods of one list, and how to collect their payment data. */
export class Mounted {
  entries: Record<string, Entry> = {}
  key = ''
  constructor(readonly components: Providers) {}
  /** Forget mounted fields when the list of methods changes (a recalculation keeps them). */
  sync(methods: PaymentMethod[]) {
    const key = methods.map(m => m.config?.stripe_generation ? JSON.stringify([m.id, m.config.stripe_generation, m.config.stripe_account]) : m.id + m.has_fields).join('|')
    if (key !== this.key) { this.key = key; this.entries = {} }
    for (const method of methods) if (this.entries[method.id]) this.entries[method.id]!.method = method
  }
  provider(method: PaymentMethod): Provider | undefined { return method.component ? this.components[method.component] : undefined }
  /** The selected method's payment_data, after its fields finished mounting; [] when it has none. */
  async collect(id: string, billing: Record<string, string>) {
    const entry = this.entries[id]
    const provider = entry && this.provider(entry.method)
    if (!entry || !provider) return []
    await entry.ready
    return paymentData(await provider.paymentData(billing), entry.method.config?.mode)
  }
  update(total: number, currency: string, country?: string, mollie?: unknown[]) {
    for (const entry of Object.values(this.entries)) {
      if (entry.ready) this.provider(entry.method)?.update(total, currency, { country, methods: entry.method.component === 'mollie' ? mollie : entry.method.config?.connect_methods })
    }
  }
}

export type CardLabels = { number: string; expiry: string; cvc: string; preview: string }

type Props = {
  methods: PaymentMethod[]
  selected: string
  onSelect(id: string): void
  mounted: Mounted
  total: number
  currency: string
  /** Mollie's methods for this cart or order (checkout.mollie_methods, or the pay page's); undefined without Mollie. */
  mollieMethods?: unknown[]
  country?: string
  locale: string
  preview: boolean
  disabled: boolean
  label: string
  emptyText: string
  onMountError(message: string, id: string): void
  /** The test gateway's instructions, shown in their own note while the store offers it. */
  testNote?: { title: string; text: string; help: string }
  /** How the card fields are drawn in the editor's preview. */
  card: CardLabels
}

/** The list's own words, the same on every checkout. */
export const paymentWords = (t: T): Pick<Props, 'label' | 'emptyText' | 'testNote' | 'card'> => ({
  label: t('payment'), emptyText: t('no_payment'),
  testNote: { title: t('test_mode'), text: t('test_notice'), help: t('test_card_help') },
  card: { number: t('card_number'), expiry: t('card_expiry'), cvc: t('card_cvc'), preview: t('card_preview') },
})

/** The fields a provider drew are outside the component tree: a page locks them with everything else while it pays. */
export function lockPanels(root: Element | null, on: boolean) {
  root?.querySelectorAll<HTMLInputElement>('.merqa-co-payment-panel input').forEach((input) => { input.disabled = on })
}

/** The card fields as they will look: the editor's preview loads nothing from the provider. */
function CardPreview({ card }: { card: CardLabels }) {
  return (
    <div class="merqa-co-payment-panel">
      <div class="merqa-co-fields" aria-hidden="true">
        <div class="merqa-co-field"><input class="merqa-co-input" disabled placeholder={card.number} tabIndex={-1} /></div>
        <div class="merqa-co-field merqa-co-field--half"><input class="merqa-co-input" disabled placeholder={card.expiry} tabIndex={-1} /></div>
        <div class="merqa-co-field merqa-co-field--half"><input class="merqa-co-input" disabled placeholder={card.cvc} tabIndex={-1} /></div>
      </div>
      <p class="merqa-co-hint">{card.preview}</p>
    </div>
  )
}

function Panel({ method, active, mounted, total, currency, country, mollieMethods, locale, preview, onMountError, card }: { method: PaymentMethod; active: boolean } & Pick<Props, 'mounted' | 'total' | 'currency' | 'country' | 'mollieMethods' | 'locale' | 'preview' | 'onMountError' | 'card'>) {
  const box = useRef<HTMLDivElement>(null)
  // Stripe loads from the provider: in a preview it is drawn instead. The test gateway and the
  // PayPal note are local, so the preview shows the real thing.
  const drawn = preview && method.component === 'stripe'
  useEffect(() => {
    // Mount the first time the method is shown.
    if (!active || drawn || !box.current) return
    const entry = mounted.entries[method.id] || (mounted.entries[method.id] = { method, ready: null })
    if (entry.ready) return
    const provider = mounted.provider(method)
    if (!provider) return
    // Mollie's list for this cart goes with the mount too: a panel first shown after the list's own update (a method
    // chosen later, the return from Mollie) would otherwise never receive it.
    entry.ready = provider.mount(box.current, { ...(method.config || {}), locale, shopper_country: country, ...(method.component === 'mollie' ? { cart_methods: mollieMethods } : {}) }, total, currency)
    // The provider's own mount error is for developers: the page says payment options could not load.
    entry.ready.catch(() => { entry.ready = null; onMountError('', method.id) })
  }, [active, method.id, mounted.key])
  if (drawn) return active ? <CardPreview card={card} /> : null
  return <div ref={box} class="merqa-co-payment-panel" hidden={!active} />
}

export function PaymentMethods(props: Props) {
  const { methods, selected, onSelect, mounted, disabled, label, emptyText } = props
  mounted.sync(methods)
  const offers = JSON.stringify(methods.find(m => m.component === 'stripe')?.config?.connect_methods) + JSON.stringify(props.mollieMethods)
  useEffect(() => { mounted.update(props.total, props.currency, props.country, props.mollieMethods) }, [props.total, props.currency, props.country, offers])
  // No method for this cart (or none set up): say so plainly, as Shipping does without rates (N-5).
  if (!methods.length) return <p class="merqa-co-placeholder" role="status" data-payment-empty><Icon name="card" /><span>{emptyText}</span></p>
  const single = methods.length === 1
  // An enabled test gateway puts the whole store in test mode: say so above the list, whichever
  // method is chosen, so switching methods never moves the list.
  const testing = methods.some((m) => m.component === 'test')
  return (
    <>
      {/* The built-in test gateway explains itself in a note of its own, above the methods. */}
      {testing && props.testNote ? (
        <div id="merqa-test-note" class="merqa-co-testnote" role="note">
          <Icon name="info" small />
          <div><p class="merqa-co-testnote__title">{props.testNote.title}</p><p>{props.testNote.text}</p><p>{props.testNote.help}</p></div>
        </div>
      ) : null}
      <div class={'merqa-co-tiles' + (single ? ' merqa-co-tiles--single' : '')} role={single ? undefined : 'radiogroup'} aria-label={label}>
        {methods.map((m) => {
          const active = m.id === selected
          return (
            <div key={m.id} class={'merqa-co-option' + (active ? ' is-selected' : '')} data-method={m.id}>
              {/* One method with fields: its fields are the whole answer, no row above them. */}
              {single && m.component ? null : (
                <label class="merqa-co-tile">
                  <input type="radio" class="merqa-co-tile__input" name="payment_method" value={m.id} checked={active} disabled={disabled || single} onChange={() => onSelect(m.id)} />
                  <span class="merqa-co-tile__mark" aria-hidden="true" />
                  <span class="merqa-co-tile__body"><span class="merqa-co-tile__title">{m.title}</span></span>
                </label>
              )}
              {m.component ? <Panel key={mounted.key + m.id} method={m} active={active} {...props} />
                : active && m.description ? <div class="merqa-co-payment-panel merqa-co-payment-panel--text"><p class="merqa-co-hint">{m.description}</p></div> : null}
            </div>
          )
        })}
      </div>
    </>
  )
}
