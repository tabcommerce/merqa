// The platform checkout page (architecture §7.3): a quiet form beside a receipt. Every decision is
// in the store (store.ts) and the model; these components only draw it.
import { customizationFields } from '../ui/CustomizationFields'
import { useSignal, useSignalEffect } from '@preact/signals'
import type { ComponentChildren } from 'preact'
import { useEffect, useErrorBoundary, useMemo, useRef } from 'preact/hooks'

import * as M from '../model'
import * as P from '../pickup'
import { flow as makeFlow } from '../payment/engine'
import type { Action } from '../payment/engine'
import type { BlockTarget, ContentBlock, Field } from '../types'
import { Combobox } from '../ui/Combobox'
import { FooterSlot } from '../ui/footer'
import { Block, Blocks } from '../ui/blocks'
import { Deposit } from '../ui/Deposit'
import { Icon } from '../ui/icons'
import { Legal } from '../ui/legal'
import { lockPanels, PaymentMethods, paymentWords } from '../ui/PaymentMethods'
import { useQuery } from '../ui/query'
import { Pickup } from './Pickup'
import type { Group, Store } from './store'

const wideQuery = typeof window !== 'undefined' ? window.matchMedia('(min-width: 1000px)') : null
// Phones: the final review before the button is compact, its item details open in place.
const phoneQuery = typeof window !== 'undefined' ? window.matchMedia('(max-width: 559px)') : null

export const useWide = () => useQuery(wideQuery)

/** What a purchase other than the cart says about itself (purchase/Checkout.tsx): its product's terms and the agreement. Everything else on the page is shared. */
export type Slots = {
  /** Above the form. */
  notice?: ComponentChildren
  /** Under the product in the summary. */
  line: ComponentChildren
  /** Whether the product's own amount is known beside the total. */
  priced: boolean
  /** The total's name, and what follows it. */
  total: string
  due?: ComponentChildren
  /** Above the box the shopper agrees with. */
  agreement?: ComponentChildren
}

function ActionNode({ action }: { action?: Action }) {
  if (!action) return null
  if (action.href) return <a href={action.href}>{action.text}</a>
  return <button type="button" class="merqa-co-link-button" onClick={action.run}>{action.text}</button>
}

function Banner({ store }: { store: Store }) {
  const box = useRef<HTMLDivElement>(null)
  // A market without the location's catalog is said as long as it lasts, behind any other message.
  const problem = store.catalogProblem.value
  const banner = store.banner.value ?? (problem ? { message: problem, kind: 'error', action: store.cartLink() } : null)
  // The shopper is usually at the pay button, far below the banner; a background save's note stays put.
  useSignalEffect(() => { const b = store.banner.value; if (b && b.kind !== 'info' && !b.still) box.current?.scrollIntoView({ block: 'nearest', behavior: 'smooth' }) })
  return (
    <div ref={box} class="merqa-co-banner-slot" role="alert" aria-live="assertive">
      {banner ? (
        <div class={'merqa-co-banner' + (banner.kind === 'info' ? ' merqa-co-banner--info' : '')}>
          <Icon name={banner.kind === 'info' ? 'info' : 'alert'} class="merqa-co-banner__icon" />
          <div class="merqa-co-banner__text"><span>{banner.message}</span><ActionNode action={banner.action} /></div>
        </div>
      ) : null}
    </div>
  )
}

/** A form section; `region` marks it for the theme editor's selection in a preview (checkout-layout.md "Editor"). */
function Section({ id, title, note, aside, region, children }: { id: string; title: string; note?: string; aside?: ComponentChildren; region?: string; children: ComponentChildren }) {
  return (
    <section class="merqa-co-card" aria-labelledby={'merqa-co-' + id + '-heading'} data-step={id} data-merqa-section={region}>
      <div class="merqa-co-card__head"><h2 id={'merqa-co-' + id + '-heading'} class="merqa-co-card__title">{title}</h2>{aside}</div>
      {note ? <p class="merqa-co-card__note">{note}</p> : null}
      <div class="merqa-co-card__body">{children}</div>
    </section>
  )
}

function ErrorLine({ id, message }: { id: string; message?: string }) {
  return <p id={id} class="merqa-co-error" hidden={!message}>{message}</p>
}

function autocomplete(group: Group, f: Field) {
  if (!f.autocomplete) return undefined
  if (group === 'shipping_address') return 'shipping ' + f.autocomplete
  if (group === 'billing_address' && f.key !== 'email') return 'billing ' + f.autocomplete
  return f.autocomplete
}

/** One input of the form, from Woo's field definition. */
function Control({ store, group, field: f, kind, width }: { store: Store; group: Group; field: Field; kind?: 'shipping' | 'billing'; width?: 'half' | 'third' }) {
  const { t, form } = store
  const id = M.inputId(group, f.key)
  const error = store.errors.value[id]
  const value = store.values.value[group][f.key]
  const busy = store.busy.value || store.locked(group, f.key)
  const label = f.required ? f.label : (f.optional_label && /\(/.test(f.optional_label) ? f.optional_label : t('optional', { label: f.label }))
  const size = width ? ` merqa-co-field--${width}` : ''
  const set = (v: unknown) => store.setField(group, f.key, v)
  const changed = () => store.fieldChanged(group, f.key)
  const common = { id, name: f.key, 'aria-describedby': id + '-error', 'aria-invalid': error ? ('true' as const) : undefined, required: f.required, disabled: busy }
  if (f.type === 'checkbox') {
    return (
      <div class="merqa-co-field">
        <label class="merqa-co-check"><input {...common} type="checkbox" checked={value === true || value === '1'} onChange={(e) => set(e.currentTarget.checked)} /><span>{label}</span></label>
        <ErrorLine id={id + '-error'} message={error} />
      </div>
    )
  }
  const country = group === 'additional_fields' ? '' : (store.values.value[group].country || '')
  const choices = f.key === 'country'
    ? (kind === 'shipping' ? M.shippingCountryState(t, form, String(value || '')).options : M.countries(form, 'billing')).map((c) => ({ value: c.code, label: c.name }))
    : f.key === 'state' ? M.states(form, country).map((s) => ({ value: s.code, label: s.name }))
      : f.options || []
  // Country and a listed state search as you type, like the account center's address form.
  if (f.key === 'country' || (f.key === 'state' && choices.length)) {
    return <Combobox id={id} label={label} options={choices} value={String(value || '')} autocomplete={autocomplete(group, f)} required={f.required} disabled={busy}
      error={error} t={t} size={size} onChange={(v) => { set(v); changed() }} />
  }
  if (f.type === 'select' || f.type === 'country') {
    return (
      <div class={'merqa-co-field' + size}>
        <select {...common} class="merqa-co-select" autocomplete={autocomplete(group, f)} value={String(value ?? '')} onChange={(e) => { set(e.currentTarget.value); changed() }}>
          <option value="">{t('select')}</option>
          {choices.map((c) => <option key={c.value} value={c.value}>{c.label}</option>)}
        </select>
        <Icon name="chevron" class="merqa-co-select__icon" />
        <label for={id}>{label}</label>
        <ErrorLine id={id + '-error'} message={error} />
      </div>
    )
  }
  const type = f.type === 'email' || f.type === 'tel' ? f.type : 'text'
  // The label floats inside the field: shown as the placeholder until there is a value, then above it.
  return (
    <div class={'merqa-co-field' + size}>
      <input {...common} class="merqa-co-input" type={type as "text"} dir="auto" value={String(value ?? '')} autocomplete={autocomplete(group, f)} placeholder={label}
        onInput={(e) => set(e.currentTarget.value)} onChange={changed} />
      <label for={id}>{label}</label>
      <ErrorLine id={id + '-error'} message={error} />
    </div>
  )
}

function Fields({ store, group, fields, kind }: { store: Store; group: Group; fields: Field[]; kind?: 'shipping' | 'billing' }) {
  const widths = M.fieldWidths(fields.map((f) => f.key))
  return <div class="merqa-co-fields">{fields.map((f) => <Control key={f.key} store={store} group={group} field={f} kind={kind} width={widths[f.key]} />)}</div>
}

/** Order fields and the note: inside the delivery section (delivery instructions, gift message), or payment when nothing ships. */
function Extra({ store }: { store: Store }) {
  const { t } = store
  const noteId = M.inputId('customer_note', '')
  const textarea = useRef<HTMLTextAreaElement>(null)
  return (
    <div class="merqa-co-extra">
      <div class="merqa-co-fields">
        {store.orderFields.map((f) => <Control key={f.key} store={store} group="additional_fields" field={f} />)}
        {store.noteOpen.value ? null : (
          <div class="merqa-co-field">
            <button type="button" class="merqa-co-ghost" aria-expanded="false" aria-controls={noteId} disabled={store.busy.value}
              onClick={() => { store.noteOpen.value = true; requestAnimationFrame(() => textarea.current?.focus()) }}>
              <Icon name="note" small /><span>{t('add_note')}</span>
            </button>
          </div>
        )}
        <div class="merqa-co-field merqa-co-field--note" hidden={!store.noteOpen.value}>
          <label for={noteId}>{t('note')}</label>
          <textarea ref={textarea} id={noteId} class="merqa-co-textarea" maxLength={2000} name="customer_note" placeholder={t('note_placeholder')} disabled={store.busy.value}
            value={store.note.value} onInput={(e) => { store.note.value = e.currentTarget.value }} />
        </div>
      </div>
    </div>
  )
}

function Shipping({ store }: { store: Store }) {
  const { t } = store
  const c = store.checkout.value!
  const ready = store.addressReady.value
  const none = !c.shipping_packages.length || c.shipping_packages.every((p) => !p.rates.length)
  return (
    <>
      <div id="merqa-co-shipping" tabIndex={-1}>
        {!ready || none ? <p class="merqa-co-placeholder"><Icon name="truck" /><span>{t(ready ? 'no_rates' : 'no_shipping')}</span></p> : null}
        {ready ? c.shipping_packages.map((p) => (
          <div key={p.package_id}>
            {c.shipping_packages.length > 1 ? <p class="merqa-co-package-name">{p.name}</p> : null}
            {p.rates.length ? (
              <div class="merqa-co-tiles" role="radiogroup" aria-label={p.name || t('shipping_method')}>
                {p.rates.map((r) => {
                  // A pickup option says what it is and who carries it; chosen, the picker opens under it.
                  const detail = [P.isPickup(r) ? P.optionLine(t, r, store.config.locale || 'en') : '', M.rateDetail(t, r)].filter(Boolean).join(' · ')
                  return (
                    <div key={r.rate_id} class="merqa-co-option">
                      <label class="merqa-co-tile">
                        <input type="radio" class="merqa-co-tile__input" name={'rate-' + p.package_id} value={r.rate_id} checked={r.selected} disabled={store.busy.value}
                          onChange={() => void store.selectRate(p.package_id, r.rate_id)} />
                        <span class="merqa-co-tile__mark" aria-hidden="true" />
                        <span class="merqa-co-tile__body">
                          <span class="merqa-co-tile__title">{r.name}</span>
                          {detail ? <span class="merqa-co-tile__detail">{detail}</span> : null}
                          {r.selected ? <ShipmentLines lines={M.shipmentLines(t, r, (n) => store.money(n))} /> : null}
                        </span>
                        <span class="merqa-co-tile__price">{r.price === 0 ? t('free') : store.money(r.price)}</span>
                      </label>
                      {r.selected && P.isPickup(r) ? <Pickup store={store} pkg={String(p.package_id)} rate={r} /> : null}
                    </div>
                  )
                })}
              </div>
            ) : null}
          </div>
        )) : null}
      </div>
      <ErrorLine id="merqa-co-shipping-error" message={store.errors.value['merqa-co-shipping']} />
      <p class="merqa-co-visually-hidden" role="status" aria-live="polite">{store.announce.value}</p>
    </>
  )
}

/** A split order's shipments under the chosen rate (shipping.md "Presentation"): price, or Included when covered. */
function ShipmentLines({ lines }: { lines: { label: string; detail: string; price: string }[] }) {
  if (!lines.length) return null
  return (
    <span class="merqa-co-shipments">
      {lines.map((l) => (
        <span key={l.label} class="merqa-co-shipment">
          <span class="merqa-co-shipment__name">{l.label}<span class="merqa-co-shipment__detail">{l.detail}</span></span>
          <span class="merqa-co-shipment__price">{l.price}</span>
        </span>
      ))}
    </span>
  )
}

function Payment({ store }: { store: Store }) {
  const { t } = store
  const c = store.checkout.value!
  const id = M.inputId('payment_method', '')
  return (
    <>
      <div id={id} tabIndex={-1}>
        <PaymentMethods methods={store.methods.value} selected={store.payment.value} mounted={store.mounted} total={c.cart.total} currency={c.cart.currency} country={c.billing_address.country} mollieMethods={c.mollie_methods}
          locale={store.config.locale || 'en'} preview={Boolean(store.config.preview)} disabled={store.busy.value} {...paymentWords(t)}
          onSelect={(m) => { store.payment.value = m; store.track('add_payment_info', { payment_type: m }) }}
          onMountError={(message, m) => { if (m === store.payment.value) store.say(message || t('payment_unavailable')) }} />
      </div>
      <ErrorLine id={id + '-error'} message={store.errors.value[id]} />
      {store.deposit.value ? <Deposit {...store.deposit.value} t={t} money={store.money} /> : null}
      <div class="merqa-co-billing">
        {c.needs_shipping ? (
          <label class="merqa-co-check">
            <input type="checkbox" checked={store.billingSame.value} disabled={store.busy.value || M.fixedBilling(store.location.value)}
              onChange={(e) => { store.billingSame.value = e.currentTarget.checked; store.scheduleAddressUpdate() }} />
            <span>{t('same_as_delivery')}</span>
          </label>
        ) : <h3 class="merqa-co-subtitle">{t('billing')}</h3>}
        {!store.billingSame.value || !c.needs_shipping ? <Fields store={store} group="billing_address" fields={store.addressFields('billing_address')} kind="billing" /> : null}
      </div>
    </>
  )
}

/** The pay button names the amount: "Pay $829.66" / "Place order · $X". It belongs to the form wherever it is drawn. */
function Pay({ store, slots, buttonRef }: { store: Store; slots?: Slots; buttonRef?: { current: HTMLButtonElement | null } }) {
  const { t } = store
  const c = store.checkout.value!
  const phone = useQuery(phoneQuery)
  const amount = store.money(store.totals.value.total)
  const selectedMethod = store.methods.value.find((m) => m.id === store.payment.value)
  const blocked = store.blocked.value
  const label = M.needsReview(store.location.value) ? t('company_review') : M.submitLabel(t, {
    method: selectedMethod,
    methodId: store.payment.value,
    needsPayment: c.needs_payment,
    amount,
    page: true,
  })
  const busy = store.busy.value
  return (
    <div class="merqa-co-pay">
      {slots?.agreement}
      {/* The market's links, boxes and final review, with nothing between them and the button. */}
      <Legal t={t} checkout={c} checked={store.checked.value} errors={store.errors.value} disabled={busy} onToggle={store.toggleAcknowledgement}
        termsNotice={store.termsNotice.value} review={store.review.value} money={store.money} compact={phone.value} pressNotice={store.pressNotice.value} />
      <button ref={buttonRef} id="merqa-co-submit" type="submit" form="merqa-co-form" class="merqa-co-submit" disabled={busy || blocked || !store.methods.value.length} aria-busy={busy ? 'true' : 'false'}>
        <span>{c.order_button_label || (busy ? t('submitting') : label)}</span>
      </button>
      <ContentBlocks store={store} target="checkout_payment" />
    </div>
  )
}

/**
 * The theme's content blocks of a section (checkout-layout.md "Blocks"):
 * Information's above the form, Shipping's under the shipping methods,
 * Payment's under the pay button, Order summary's under the totals. `region`
 * is the section's preview id when it is not the target's name.
 */
function ContentBlocks({ store, target, region }: { store: Store; target: BlockTarget; region?: string }) {
  const { t, config } = store
  void store.revision.value // re-renders when an editor preview takes new blocks
  return <Blocks blocks={config.blocks?.[target] ?? []} target={target} region={region} t={t} />
}


function Coupon({ store }: { store: Store }) {
  const { t, coupon } = store
  const input = useRef<HTMLInputElement>(null)
  const codes = store.checkout.value!.cart.discounts.filter((d) => d.code && d.method !== 'automatic' && !/^merqa-auto-/i.test(d.code))
  const hasText = coupon.text.value.trim().length > 0
  return (
    <div class="merqa-co-coupon">
      <form id="merqa-co-coupon-form" class="merqa-co-coupon-form" onSubmit={(e) => { e.preventDefault(); const code = coupon.text.value.trim(); if (code) void store.changeCoupon('POST', code) }}>
        <div class="merqa-co-coupon-row">
          <div class="merqa-co-field">
            <input ref={input} class="merqa-co-input merqa-co-input--dark" id="merqa-co-coupon" autocomplete="off" maxLength={200} placeholder={t('coupon')} aria-invalid={coupon.error.value ? 'true' : undefined} aria-describedby="merqa-co-coupon-error"
              value={coupon.text.value} onInput={(e) => { coupon.text.value = e.currentTarget.value }} />
            <label for="merqa-co-coupon">{t('coupon')}</label>
          </div>
          <button type="submit" class="merqa-co-coupon-button" disabled={!hasText || coupon.busy.value || store.busy.value} aria-busy={coupon.busy.value ? 'true' : undefined}>{t('apply')}</button>
        </div>
        <p class="merqa-co-error merqa-co-error--dark" role="status" id="merqa-co-coupon-error" hidden={!coupon.error.value}>{coupon.error.value}</p>
        <div class="merqa-co-coupons">
          {codes.map((d) => (
            <button key={d.code} type="button" class="merqa-co-coupon-tag" aria-label={t('remove') + ' ' + M.discountLabel(d, '')} disabled={store.busy.value} onClick={() => void store.changeCoupon('DELETE', d.code!)}>
              <Icon name="tag" small /><span>{M.discountLabel(d, t('discount'))}</span><span class="merqa-co-x" aria-hidden="true">×</span>
            </button>
          ))}
        </div>
      </form>
    </div>
  )
}

/** The receipt: items, the discount code, amounts in one column, the total. */
export function Summary({ store, wide, slots, detailsRef }: { store: Store; wide: boolean; slots?: Slots; detailsRef?: { current: HTMLDetailsElement | null } }) {
  const { t } = store
  const c = store.checkout.value!
  const cart = c.cart
  const shown = store.totals.value
  const count = cart.items.reduce((n, i) => n + i.quantity, 0)
  const known = shown.ready && M.shippingChosen(c)
  const priced = slots?.priced !== false
  const total = slots?.total || t('total')
  return (
    <OrderSummary t={t} wide={wide} detailsRef={detailsRef} total={store.money(shown.total)} detail={t('items', { count })}>
      <h2 class="merqa-co-visually-hidden">{t('summary')}</h2>
      {/* Wide screens: the order is led by what the shopper pays, in the store's heading type. */}
      <div class="merqa-co-summary__lead" aria-hidden="true">
        <span class="merqa-co-summary__lead-label">{total}</span>
        <span class="merqa-co-summary__lead-amount"><span>{store.money(shown.total)}</span><span class="merqa-co-summary__lead-currency">{cart.currency}</span></span>
        <span class="merqa-co-summary__lead-note">{t('items', { count })}{known ? '' : ' · ' + t('shipping_after_address')}</span>
      </div>
      <ul class="merqa-co-items">
        {cart.items.map((item) => {
          const variant = M.variantText(c, item)
          const {before, price, discounts} = M.displayLine(item, item.key, cart.discount_display)
          return (
            <li key={item.key} class="merqa-co-item">
              <span class="merqa-co-item__media">
                {item.image ? <img src={item.image} alt="" loading="lazy" /> : <Icon name="image" class="merqa-co-item__placeholder" />}
                <span class="merqa-co-item__qty" aria-label={t('quantity', { count: item.quantity })}>{item.quantity}</span>
              </span>
              <span class="merqa-co-item__text">
                <span class="merqa-co-item__title">{item.title}</span>
                {variant ? <span class="merqa-co-item__variant">{variant}</span> : null}
                {customizationFields(item.customization)}
                {slots?.line}
                {/* The price lines in the theme's order: unit price, prior price, tax and shipping, delivery time. */}
                {item.unit_price && <small class="merqa-co-item__meta">{store.money(item.unit_price.amount)} / {item.unit_price.reference}</small>}
                {item.lowest_prior_price != null ? <small class="merqa-co-item__meta">{t('lowest_prior_price')} {store.money(item.lowest_prior_price)}</small> : null}
                {item.tax_shipping_notice && <small class="merqa-co-item__meta">{t(`tax_${item.tax_shipping_notice.tax}`)} · {item.tax_shipping_notice.shipping_url
                  ? <a href={item.tax_shipping_notice.shipping_url}>{(item.tax_shipping_notice.shipping_text || t(`shipping_${item.tax_shipping_notice.shipping}`))}</a>
                  : (item.tax_shipping_notice.shipping_text || t(`shipping_${item.tax_shipping_notice.shipping}`))}</small>}
                {item.delivery_time && <small class="merqa-co-item__meta">{item.delivery_time.varies ? t('delivery_varies') : t('delivery_time')+' '+item.delivery_time.text}</small>}
                {item.is_gift ? <span class="merqa-co-item__gift">{item.gift_title || t('gift')}</span> : null}
                {discounts.map((d) => <span class="merqa-co-item__saving"><Icon name="tag" small /><span>{M.discountLabel(d,t('discount'))}</span><span>−{store.money(d.amount)}</span></span>)}

              </span>
              <span class="merqa-co-item__price">
                {!priced ? null : item.is_gift && price === 0 ? <span class="merqa-co-item__now">{t('free')}</span>
                  : before > price ? <><s class="merqa-co-item__was">{store.money(before)}</s><span class="merqa-co-item__now">{store.money(price)}</span></>
                    : <span class="merqa-co-item__now">{store.money(price)}</span>}
              </span>
            </li>
          )
        })}
      </ul>
      {slots ? null : <Coupon store={store} />}
      <dl class="merqa-co-totals">
        {priced ? <><dt><span>{t('subtotal')}</span></dt><dd><span>{store.money(cart.discount_display?.subtotal ?? cart.subtotal)}</span></dd></> : null}
        {(cart.discount_display?.discounts ?? cart.discounts).map((d, i) => [
          <dt key={'dt' + i} class="merqa-co-totals__saving"><span class="merqa-co-pill"><Icon name="tag" small /><span>{M.discountLabel(d, t('discount'))}</span></span></dt>,
          <dd key={'dd' + i} class="merqa-co-totals__saving"><span>{d.amount ? '−' + store.money(d.amount) : ''}</span></dd>,
        ])}
        {c.needs_shipping ? [
          <dt key="sdt"><span>{t('shipping')}</span></dt>,
          <dd key="sdd"><span class={known ? undefined : 'merqa-co-totals__pending'}>{!known ? t('shipping_pending') : cart.shipping_total === 0 ? t('free') : store.money(cart.shipping_total)}</span></dd>,
          // Where a pickup order goes: the point, so the shopper's own address is not taken for it.
          ...(known ? P.selectedPickups(c).map(({ packageId, rate }) => (
            <dd key={'pk' + packageId} class="merqa-co-totals__pickup">
              <Icon name="pin" small /><span><span class="merqa-co-totals__pickup-label">{t('pickup_label')}</span>{' '}
                {rate.pickup!.point ? [rate.pickup!.point.name + ', ' + P.pointLine(rate.pickup!.point), P.parcelsText(t, rate)].filter(Boolean).join(' · ') : <span class="merqa-co-totals__pending">{t('pickup_not_chosen')}</span>}</span>
            </dd>
          )) : []),
        ] : null}
        {(c.fees || []).map((fee, i) => [<dt key={'fdt' + i}><span>{fee.name}</span></dt>, <dd key={'fdd' + i}><span>{store.money(fee.total)}</span></dd>])}
        {!shown.tax && store.taxStatus.value ? [<dt key="t0"><span>{t('tax')}</span></dt>, <dd key="d0"><span>{store.money(0)}</span></dd>] : null}
        {shown.tax ? [<dt key="tdt" class={cart.tax_included ? 'merqa-co-totals__included' : undefined}><span>{M.taxLabel(t, cart.tax_included)}</span></dt>, <dd key="tdd" class={cart.tax_included ? 'merqa-co-totals__included' : undefined}><span>{store.money(shown.tax)}</span></dd>] : null}
        {store.taxStatus.value ? <dd class="merqa-co-totals__note">{store.taxStatus.value}</dd> : null}
      </dl>
      <div class="merqa-co-grand">
        <span class="merqa-co-grand__label">{total}</span>
        <span class="merqa-co-grand__amount"><span class="merqa-co-grand__currency">{cart.currency}</span><span>{store.money(shown.total)}</span></span>
      </div>
      {store.deposit.value ? <Deposit rows={store.deposit.value.rows} t={t} money={store.money} /> : null}
      {slots?.due}
      <ContentBlocks store={store} target="checkout_order_summary" region="summary" />
    </OrderSummary>
  )
}

/** The collapsible receipt around it: a bar with the total on narrow screens, open beside the form on wide ones. */
function OrderSummary({ t, wide, detailsRef, total, detail, children }: {
  t: Store['t']; wide: boolean; detailsRef?: { current: HTMLDetailsElement | null }
  total: string; detail: string; children: ComponentChildren
}) {
  const always = wide
  const open = useSignal(always)
  useEffect(() => { if (always) open.value = true }, [always])
  return (
    <div class="merqa-co-receipt">
      <details ref={detailsRef} class="merqa-co-summary" open={open.value} onToggle={(e) => { open.value = (e.currentTarget as HTMLDetailsElement).open }}>
        <summary class="merqa-co-summary__bar" aria-label={open.value ? t('hide_summary') : t('show_summary')}>
          <span class="merqa-co-summary__head">
            <span class="merqa-co-summary__label"><span class="merqa-co-summary__title">{t('summary')}</span><span class="merqa-co-summary__count">{detail}</span></span>
          </span>
          <span class="merqa-co-summary__end"><span class="merqa-co-summary__total">{total}</span><span class="merqa-co-summary__chevron"><Icon name="chevron" /></span></span>
        </summary>
        <div class="merqa-co-summary__body">
          {children}
        </div>
      </details>
    </div>
  )
}

/** Phones: once the summary has scrolled away, a bar keeps the total and the pay button in reach until the real button is on screen. */
function PayBar({ store, watch }: { store: Store; watch: { button: { current: HTMLElement | null }; summary: { current: HTMLElement | null } } }) {
  const visible = useSignal(false)
  useEffect(() => {
    if (!('IntersectionObserver' in window)) return
    const seen = { button: false, summary: true }
    const sync = () => { visible.value = !seen.button && !seen.summary && !(wideQuery?.matches) }
    const observers = (['button', 'summary'] as const).map((key) => {
      const target = watch[key].current
      if (!target) return null
      const o = new IntersectionObserver((entries) => { seen[key] = entries[entries.length - 1]!.isIntersecting; sync() })
      o.observe(target)
      return o
    })
    return () => observers.forEach((o) => o?.disconnect())
  }, [watch.button.current, watch.summary.current])
  const show = visible.value
  return (
    <div class={'merqa-co-paybar' + (show ? ' is-visible' : '')} aria-hidden={show ? 'false' : 'true'} {...{ inert: !show }}>
      <div class="merqa-co-paybar__info"><span class="merqa-co-paybar__label">{store.t('total')}</span><span class="merqa-co-paybar__total">{store.money(store.totals.value.total)}</span></div>
      <button type="button" class="merqa-co-submit merqa-co-submit--compact" disabled={store.busy.value || store.blocked.value}
        onClick={() => { const b = watch.button.current as HTMLButtonElement | null; b?.scrollIntoView({ block: 'center', behavior: 'smooth' }); b?.click() }}>
        <span>{M.needsReview(store.location.value) ? store.t('company_review') : M.isOfflineMethod(store.payment.value) || store.checkout.value?.needs_payment === false ? store.t('complete_order') : store.t('pay_short')}</span>
      </button>
    </div>
  )
}

/** Whom a signed-in buyer orders for; nothing for everyone else. */
function Company({ store, children }: { store: Store; children?: ComponentChildren }) {
  const { t } = store
  const c = store.checkout.value!
  return c.company_locations?.length ? (
    <Section id="company" title={t('company_buying')} region={store.config.preview ? 'checkout_information' : undefined}>
      <div class="merqa-co-fields">
        <div class="merqa-co-field">
          <label for="company-location">{t('company_location')}</label>
          <select id="company-location" class="merqa-co-select" disabled={store.updating.value || store.busy.value} value={c.company_location_id ?? ''} onChange={(e) => void store.chooseCompany(e.currentTarget.value)}>
            <option value="">{t('company_personal')}</option>
            {c.company_locations.map((row) => <option key={row.id} value={row.id}>{row.company} · {row.name}</option>)}
          </select>
        </div>
        {children}
      </div>
    </Section>
  ) : null
}

function CheckoutForm({ store, wide, slots }: { store: Store; wide: boolean; slots?: Slots }) {
  const { t, config } = store
  const c = store.checkout.value!
  // The editor's sections (checkout-layout.md "Editor"): Information, Shipping and Payment, marked only in a preview.
  const mark = (region: string) => (config.preview ? region : undefined)
  const button = useRef<HTMLButtonElement>(null)
  const details = useRef<HTMLDetailsElement>(null)
  return (
    <>
      <div class="merqa-co-grid">
        <div class="merqa-co-main">
          <ContentBlocks store={store} target="checkout_information" />
          <Banner store={store} />
          {slots?.notice}
          <form id="merqa-co-form" class="merqa-co-form" noValidate onSubmit={(e) => { e.preventDefault(); void store.submit() }}>
            <Company store={store}>
              {store.location.value && <div class="merqa-co-field">
                <label for="company-po">{t('company_po')}</label>
                <input id="company-po" class="merqa-co-input" value={store.purchaseOrder.value} disabled={store.busy.value} maxLength={100} onInput={e=>{store.purchaseOrder.value=e.currentTarget.value}} />
                {store.location.value.terms>0&&<p>{t('company_terms',{days:store.location.value.terms})}</p>}
                {c.needs_shipping&&M.onceAddress(store.location.value)?<p>{t('company_once_address')}</p>:null}
                {M.needsReview(store.location.value)&&<p>{t('company_review_notice')}</p>}
              </div>}
            </Company>
            <Section id="contact" title={t('contact')} region={mark('checkout_information')} aside={config.preview || config.signed_in ? null : <a class="merqa-co-card__link" href={M.signInHref(config.prefix || '', window.location.pathname + window.location.search)}>{t('sign_in')}</a>}>
              <div class="merqa-co-fields">
                {store.contactFields.map((f) => <Control key={f.key} store={store} group={f.key === 'email' ? 'billing_address' : 'additional_fields'} field={f} />)}
                {/* "Email me with news and offers": the store's own subscription, sent only once an order exists. */}
                {config.newsletter ? (
                  <div class="merqa-co-field"><label class="merqa-co-check"><input type="checkbox" id="merqa-co-news" checked={store.news.value} disabled={store.busy.value} onChange={(e) => { store.news.value = e.currentTarget.checked }} /><span>{t('news')}</span></label></div>
                ) : null}
              </div>
            </Section>
            {c.needs_shipping ? (
              <>
                <Section id="delivery" title={t('delivery')} region={mark('shipping')}>
                  <Fields store={store} group="shipping_address" fields={store.addressFields('shipping_address')} kind="shipping" />
                  <Extra store={store} />
                </Section>
                <Section id="shipping" title={t('shipping_method')} region={mark('shipping')}><Shipping store={store} /><ContentBlocks store={store} target="checkout_shipping" region="shipping" /></Section>
              </>
            ) : null}
            <Section id="payment" title={t('payment')} note={t('secure_payment_short')} region={mark('checkout_payment')}>
              <Payment store={store} />
              {c.needs_shipping ? null : <Extra store={store} />}
            </Section>
            <Pay store={store} slots={slots} buttonRef={button} />
          </form>
          <FooterSlot />
        </div>
        <aside class="merqa-co-aside" aria-label={t('summary')} data-merqa-section={config.preview ? 'summary' : undefined}>
          <div class="merqa-co-aside__inner">
            <Summary store={store} wide={wide} slots={slots} detailsRef={details} />
          </div>
        </aside>
      </div>
      {c.order_button_label || c.show_final_summary || c.acknowledgements?.length || c.policy_links?.length || c.policy_introduction ? null : <PayBar store={store} watch={{ button, summary: details }} />}
    </>
  )
}

function Single({ children }: { children: ComponentChildren }) {
  return <div class="merqa-co-grid merqa-co-grid--single"><div class="merqa-co-main">{children}<FooterSlot /></div></div>
}

/** Back from a bank page: the server is asked where the payment stands; the shopper is told, and not offered to pay again. */
function Checking({ store }: { store: Store }) {
  const { t } = store
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => heading.current?.focus(), [])
  const banner = store.banner.value
  // No footer slot of its own: the form below keeps the store's footer while this shows.
  return (
    <div class="merqa-co-grid merqa-co-grid--single"><div class="merqa-co-main">
      <div class="merqa-co-card merqa-co-state-card merqa-co-checking">
        <span class="merqa-co-state-icon"><Icon name="clock" /></span>
        <h1 ref={heading} tabIndex={-1}>{t('checking_title')}</h1>
        <p class="merqa-co-state-muted" role="status">{banner?.message || t('processing')}</p>
        {banner?.action ? <div class="merqa-co-state-actions"><ActionNode action={banner.action} /></div> : null}
      </div>
    </div></div>
  )
}

function Done({ store }: { store: Store }) {
  const { t, config } = store
  const order = store.doneOrder.value!
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => heading.current?.focus(), [])
  return (
    <Single>
      <div class="merqa-co-card merqa-co-done merqa-co-state-card">
        <span class="merqa-co-state-icon merqa-co-state-icon--accent"><Icon name="circleCheck" /></span>
        <h1 ref={heading} tabIndex={-1}>{t('thank_you')}</h1>
        <p>{t('order_number', { number: String(order.number) })}</p>
        <div class="merqa-co-state-actions">
          <a class="merqa-co-button-link" href={config.home_url}>{t('continue')}</a>
          {order.number ? <a class="merqa-co-ty-secondary" href={(config.prefix || '') + '/account/orders/' + encodeURIComponent(String(order.number))}>{t('view_order')}</a> : null}
        </div>
      </div>
    </Single>
  )
}

function Empty({ store }: { store: Store }) {
  // The market hides every item of a cart that may still hold them: not an empty cart, another choice brings them back.
  if (store.catalogProblem.value) return <Single><Banner store={store} /><Company store={store} /></Single>
  return (
    <Single>
      <div class="merqa-co-card merqa-co-empty merqa-co-state-card">
        <span class="merqa-co-state-icon"><Icon name="bag" /></span>
        <h1>{store.t('empty')}</h1>
        <p class="merqa-co-state-muted">{store.t('empty_text')}</p>
        <div class="merqa-co-state-actions">
          <a class="merqa-co-button-link" href={store.config.home_url}>{store.t('continue')}</a>
        </div>
      </div>
    </Single>
  )
}

function Failed({ store }: { store: Store }) {
  return (
    <Single>
      <div class="merqa-co-card merqa-co-empty merqa-co-state-card">
        <span class="merqa-co-state-icon merqa-co-state-icon--error"><Icon name="alert" /></span>
        {/* The heading is the alert; the banner below carries only a reason the store gave, never the heading again. */}
        <div role="alert"><h1>{store.t('load_failed')}</h1></div>
        <Banner store={store} />
        <div class="merqa-co-state-actions">
          <button type="button" class="merqa-co-button-link merqa-co-button-link--btn" onClick={() => window.location.reload()}>{store.t('reload_checkout')}</button>
          <a class="merqa-co-ty-secondary" href={store.config.cart_url}>{store.t('back_to_cart')}</a>
        </div>
      </div>
    </Single>
  )
}

/** The server's loading shape (checkout.html), kept as drawn until the first answer: one markup for both. */
function Skeleton({ html }: { html: string }) {
  return <div class="merqa-co-skeleton-host" dangerouslySetInnerHTML={{ __html: html }} />
}

// ----- Pay page: an existing order (storefront-api "Order payment") -----
function PayPage({ store }: { store: Store }) {
  const { t, config } = store
  const pay = config.pay!
  if (pay.state === 'verify_email') {
    // A plain form post to this address: the server asks the Bridge again with the typed email.
    return (
      <Single>
        <Banner store={store} />
        <form class="merqa-co-form merqa-co-card merqa-co-verify merqa-co-state-box" method="post" action={window.location.pathname + window.location.search}>
          <span class="merqa-co-state-icon"><Icon name="lock" /></span>
          <h1 class="merqa-co-title">{t('pay_verify_title')}</h1><p>{t('pay_verify_text')}</p>
          {pay.failed ? <p class="merqa-co-error" role="alert">{t('pay_verify_failed')}</p> : null}
          <div class="merqa-co-field"><input id="merqa-pay-email" class="merqa-co-input" type="email" name="email" required maxLength={254} autocomplete="email" placeholder={t('pay_email')} /><label for="merqa-pay-email">{t('pay_email')}</label></div>
          <button type="submit" class="merqa-co-submit">{t('pay_verify')}</button>
        </form>
      </Single>
    )
  }
  return (
    <>
      {store.checking.value ? <Checking store={store} /> : null}
      <div class="merqa-co-form-host" hidden={store.checking.value}><PayOrder store={store} /></div>
    </>
  )
}

function PayOrder({ store }: { store: Store }) {
  const { t, config } = store
  const pay = config.pay!
  const order = pay.order
  // The key names the order (order-numbers.md); the page never knows its internal id.
  const path = 'orders/pay'
  const who: Record<string, string> = { key: pay.key }
  if (pay.email) who.email = pay.email
  const follow = M.payFollowUps(who)
  const methods = useMemo(() => M.payMethods(pay.payment_methods, store.hosts), [])
  const chosen = useSignal(methods[0]?.id || '')
  const money = (n: number) => M.money(n, order.currency, order.currency_decimals, config.locale)
  const flow = useMemo(() => makeFlow({ t, components: store.components, pending: store.marker, cartURL: config.cart_url, surface: store.surface,
    ops: { complete: () => store.api(...follow.complete), resume: () => store.api(...follow.resume), status: () => store.api(...follow.status), pollOutcome: M.payPollOutcome } }), [])
  // Back from a bank page: checking until the server answers.
  useEffect(() => { if (store.marker.get()) { store.checking.value = store.marker.away(); void flow.poll() } }, [])
  const submit = async () => {
    if (store.busy.value || !chosen.value) return
    store.say('')
    store.busy.value = true
    let data: { key: string; value: string }[] = []
    try { data = await store.mounted.collect(chosen.value, M.payBilling(order)) } catch (error) { store.busy.value = false; return store.say((error as Error).message || t('payment_unavailable')) }
    const body: Record<string, unknown> = { payment_method: chosen.value, ...who }
    if (data.length) body.payment_data = data
    store.marker.set(true)
    const res = await store.api('POST', path, body)
    await flow.handle(M.outcome(res.status, res.body), true)
  }
  const busy = store.busy.value
  const totals: [string, string][] = [[t('subtotal'), money(order.discount_display?.subtotal ?? order.totals.subtotal)]]
  if (order.discount_display) {
    for (const d of order.discount_display.discounts) totals.push([M.discountLabel(d,t('discount')), '−' + money(d.amount)])
  } else if (order.totals.discount) totals.push([t('discount'), '−' + money(order.totals.discount)])
  if (order.totals.shipping) totals.push([t('shipping'), money(order.totals.shipping)])
  if (order.totals.tax) totals.push([M.taxLabel(t, order.tax_included), money(order.totals.tax)])
  return (
    <div class="merqa-co-grid">
      <div class="merqa-co-main">
        <Banner store={store} />
        <form class="merqa-co-form" noValidate onSubmit={(e) => { e.preventDefault(); void submit() }}>
          <h1 class="merqa-co-title">{t('pay_title', { number: order.number })}</h1>
          <Section id="payment" title={t('payment')} note={t('secure_payment_short')}>
            <div id={M.inputId('payment_method', '')} tabIndex={-1}>
              <PaymentMethods methods={methods} selected={chosen.value} onSelect={(m) => { chosen.value = m }} mounted={store.mounted} total={order.totals.total} currency={order.currency} country={M.payBilling(order).country} mollieMethods={pay.mollie_methods}
                locale={config.locale || 'en'} preview={false} disabled={busy} {...paymentWords(t)} onMountError={(message) => store.say(message || t('payment_unavailable'))} />
            </div>
          </Section>
          <button type="submit" class="merqa-co-submit" disabled={busy || !methods.length} aria-busy={busy ? 'true' : 'false'}><span>{busy ? t('pay_submitting') : t('pay_submit')}</span></button>
        </form>
        <FooterSlot />
      </div>
      <aside class="merqa-co-aside" aria-label={t('summary')}>
        <div class="merqa-co-aside__inner">
          <div class="merqa-co-receipt">
            <details class="merqa-co-summary" open>
              <summary class="merqa-co-summary__bar"><span class="merqa-co-summary__head"><span class="merqa-co-summary__label"><span class="merqa-co-summary__title">{t('summary')}</span></span></span>
                <span class="merqa-co-summary__end"><span class="merqa-co-summary__total">{money(order.totals.total)}</span></span></summary>
              <div class="merqa-co-summary__body">
                <ul class="merqa-co-items">
                  {order.line_items.map((item: any, i: number) => (
                    <li key={i} class="merqa-co-item">
                      <span class="merqa-co-item__media">{item.image ? <img src={item.image} alt="" loading="lazy" /> : <Icon name="image" class="merqa-co-item__placeholder" />}<span class="merqa-co-item__qty">{item.quantity}</span></span>
                      <span class="merqa-co-item__text"><span class="merqa-co-item__title">{item.name}</span>
                      {M.displayLine(item,i,order.discount_display).discounts.map(d=><span class="merqa-co-item__saving">{M.discountLabel(d,t('discount'))} −{money(d.amount)}</span>)}</span>
                      <span class="merqa-co-item__price"><span class="merqa-co-item__now">{money(M.displayLine(item,i,order.discount_display).price)}</span></span>
                    </li>
                  ))}
                </ul>
                <dl class="merqa-co-totals">{totals.map(([label, value]) => [<dt key={label + 't'}>{label}</dt>, <dd key={label + 'd'}>{value}</dd>])}</dl>
                <div class="merqa-co-grand"><span class="merqa-co-grand__label">{t('total')}</span><span class="merqa-co-grand__amount"><span class="merqa-co-grand__currency">{order.currency}</span><span>{money(order.totals.total)}</span></span></div>
              </div>
            </details>
          </div>
        </div>
      </aside>
    </div>
  )
}

export function App({ store, root, skeleton, slots }: { store: Store; root: HTMLElement; skeleton: string; slots?: Slots }) {
  const wide = useWide()
  useEffect(() => { void store.start() }, [])
  // Amounts dim while Woo recalculates; the page is busy until the first answer.
  useSignalEffect(() => { root.classList.toggle('is-updating', store.updating.value) })
  useSignalEffect(() => { if (store.view.value !== 'loading') root.removeAttribute('aria-busy') })
  // Hosted fields are outside the component tree: lock them with everything else while paying.
  useSignalEffect(() => { lockPanels(root, store.busy.value) })
  // A part of the page that fails to draw must not leave the shopper on the skeleton (N-5): say the
  // checkout could not load, with reload and back-to-cart, as when the cart itself fails.
  const [crashed] = useErrorBoundary((error) => { console.error(error); store.view.value = 'failed' })
  const view = crashed ? 'failed' : store.view.value
  return (
    <>
      {view === 'loading' ? <Skeleton html={skeleton} /> : null}
      {view === 'form' && store.checking.value ? <Checking store={store} /> : null}
      {/* Kept mounted while checking: the provider's fields stay attached for the form that follows. */}
      {view === 'form' ? <div class="merqa-co-form-host" hidden={store.checking.value}><CheckoutForm store={store} wide={wide.value} slots={slots} /></div> : null}
      {view === 'pay' ? <PayPage store={store} /> : null}
      {view === 'done' ? <Done store={store} /> : null}
      {view === 'empty' ? <Empty store={store} /> : null}
      {view === 'failed' ? <Failed store={store} /> : null}
      <p class="merqa-co-visually-hidden" role="status">{store.updating.value ? store.t('updating') : ''}</p>
    </>
  )
}
