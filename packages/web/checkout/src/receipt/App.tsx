// The platform thank-you page (packages/contracts/order-received-page.md): where the order stands
// and its details beside the same order summary the checkout drew. Every decision is in the store
// (store.ts) and the model; these components only draw it.
import { customizationFields } from '../ui/CustomizationFields'
import { Downloads } from './Downloads'
import { useSignal, useSignalEffect } from '@preact/signals'
import type { ComponentChildren } from 'preact'
import { useEffect, useRef } from 'preact/hooks'

import { companyLines, isDraft, orderDeposit, waitsFor } from '../../../deposits'
import * as M from '../model'
import { FooterSlot } from '../ui/footer'
import type { BlockTarget } from '../types'
import { Blocks } from '../ui/blocks'
import { Deposit } from '../ui/Deposit'
import { Icon } from '../ui/shared-icons'
import { addressLines, bankAccountRows, date, confirmationRecipient, delivery, heading, orderAccountHref, rows, summaryTotal, shownAccounts, shownInstructions, stage, statusName, transferRows, twoColumns, variant, withdrawalHref, type ReceiptOrder, type Stage } from './model'
import type { Store } from './store'

const wideQuery = typeof window !== 'undefined' ? window.matchMedia('(min-width: 1000px)') : null

function useWide() {
  const wide = useSignal(Boolean(wideQuery?.matches))
  useEffect(() => {
    if (!wideQuery) return
    const on = () => { wide.value = wideQuery.matches }
    wideQuery.addEventListener('change', on)
    return () => wideQuery.removeEventListener('change', on)
  }, [])
  return wide
}

/** A heading that takes focus when drawn: the page changed under a screen reader. */
function Title({ children, class: extra }: { children: ComponentChildren; class?: string }) {
  const ref = useRef<HTMLHeadingElement>(null)
  useEffect(() => ref.current?.focus({ preventScroll: true }), [])
  return <h1 ref={ref} tabIndex={-1} class={extra || 'merqa-co-title'}>{children}</h1>
}

function Single({ children }: { children: ComponentChildren }) {
  return <div class="merqa-co-grid merqa-co-grid--single"><div class="merqa-co-main">{children}</div></div>
}

/** Copies one value; says so for a moment. A browser without clipboard access leaves the value selectable. */
function Copy({ value, label, t }: { value: string; label: string; t: Store['t'] }) {
  const copied = useSignal(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value)
      copied.value = true
      setTimeout(() => { copied.value = false }, 2000)
    } catch { /* The value stays selectable. */ }
  }
  return (
    <button type="button" class="merqa-co-copy" aria-label={t('copy_label', { label })} onClick={() => void copy()}>
      <Icon name={copied.value ? 'check' : 'copy'} small />
      <span aria-live="polite">{copied.value ? t('copied') : t('copy')}</span>
    </button>
  )
}

function BankRows({ store, rows }: { store: Store; rows: { key: string; shown: string; copy: string }[] }) {
  const { t } = store
  return (
    <dl class="merqa-co-ty-bank merqa-co-ty-transfer">
      {rows.map((line) => [
        <dt key={line.key + 't'}>{t(line.key)}</dt>,
        <dd key={line.key + 'd'}><span class="merqa-co-ty-value">{line.shown}</span>{store.config.preview ? null : <Copy value={line.copy} label={t(line.key)} t={t} />}</dd>,
      ])}
    </dl>
  )
}

// ----- Where the order stands -----

const MARK: Record<Stage, { icon: 'circleCheck' | 'clock' | 'circleX' | 'info'; tone: string }> = {
  confirmed: { icon: 'circleCheck', tone: 'done' },
  awaiting_payment: { icon: 'clock', tone: 'wait' },
  bank_processing: { icon: 'clock', tone: 'wait' },
  disputed: { icon: 'info', tone: 'problem' },
  on_hold: { icon: 'clock', tone: 'wait' },
  failed: { icon: 'circleX', tone: 'problem' },
  cancelled: { icon: 'circleX', tone: 'wait' },
  refunded: { icon: 'info', tone: 'wait' },
  other: { icon: 'info', tone: 'wait' },
}

function Hero({ store, order, now }: { store: Store; order: ReceiptOrder; now: Stage }) {
  const { t, config } = store
  const placed = date(order.created_at, config.locale || 'en')
  const mark = MARK[now]
  return (
    <header class={'merqa-co-ty-hero merqa-co-ty-hero--' + mark.tone}>
      <Icon name={mark.icon} class="merqa-co-ty-hero__mark" />
      <div class="merqa-co-ty-hero__text">
        <p class="merqa-co-ty-hero__eyebrow">
          <span>{t('number', { number: '#' + order.number })}</span>
          {placed ? <span>{t('placed', { date: placed })}</span> : null}
        </p>
        <Title class="merqa-co-ty-hero__title">{heading(t, order.billing_address?.first_name || order.shipping_address?.first_name || '')}</Title>
      </div>
    </header>
  )
}

/**
 * The theme's blocks of a thank-you section (checkout-layout.md "Blocks"):
 * Order status's above the status, Order summary's under the totals
 * (preview id `summary`).
 */
function ThankYouBlocks({ store, target = 'thank_you_order_status', region }: { store: Store; target?: BlockTarget; region?: string }) {
  void store.revision.value // re-renders when an editor preview takes new blocks
  return <Blocks blocks={store.config.blocks?.[target] ?? []} target={target} region={region} t={store.t} />
}

function Bank({ store, order }: { store: Store; order: ReceiptOrder }) {
  const accounts = shownAccounts(order)
  if (!accounts.length) return null
  const locale = store.config.locale || 'en'
  return (
    <>
      {accounts.map((account, i) => (
        <BankRows
          key={i}
          store={store}
          rows={bankAccountRows(
            i === 0 ? { ...order, bank_accounts: [account] } : { ...order, number: '', company_deposit: null, totals: { ...order.totals, total: 0 }, bank_accounts: [account] },
            store.money,
            locale,
          )}
        />
      ))}
    </>
  )
}

/** One box: what happens next, and how to pay when the order is still waiting for it. */
function Status({ store, order, now }: { store: Store; order: ReceiptOrder; now: Stage }) {
  const { t } = store
  const key = now === 'awaiting_payment' ? 'pending' : now
  const split = orderDeposit(t, order, store.config.locale || 'en')
  // An order waiting for its deposit or balance is headed by that; one already on its way keeps its own status.
  const waits = waitsFor(t, order, split)
  const title = waits || (now === 'other' ? t('status', { status: statusName(order, t) }) : t(`${key}_title`))
  const hasText = !waits && ['pending', 'bank_processing', 'disputed', 'failed', 'on_hold'].includes(key)
  const recipient = confirmationRecipient(order)
  const confirmation = recipient ? t('confirmation', { email: recipient }) : ''
  // A draft waits for the store's approval: it says nothing about how to pay.
  const instructions = isDraft(order) ? '' : shownInstructions(order)
  const accounts = isDraft(order) ? [] : shownAccounts(order)
  const transfer = transferRows(order, store.money, store.config.locale || 'en')
  // A provider transfer says how to pay in the shopper's words; its values follow under How to pay.
  const text = isDraft(order) && !split ? t('company_review_notice') : hasText ? t(transfer.length && key === 'pending' ? 'transfer_text' : `${key}_text`) : ''
  const pay = store.pay.value
  return (
    <section class="merqa-co-ty-box" aria-labelledby="merqa-co-ty-status" data-merqa-section={store.config.preview ? 'thank_you_order_status' : undefined}>
      <div class="merqa-co-ty-box__part">
        <h2 id="merqa-co-ty-status" class="merqa-co-ty-box__title">{title}</h2>
        {text ? <p>{text}</p> : null}
        {confirmation ? <p>{confirmation}</p> : null}
      </div>
      {split ? <div class="merqa-co-ty-box__part"><Deposit {...split} status={waits ? '' : split.status} t={t} money={store.money} /></div> : null}
      {instructions || accounts.length || transfer.length ? (
        <div class="merqa-co-ty-box__part">
          <h3 class="merqa-co-ty-label">{t('instructions')}</h3>
          {instructions ? <p class="merqa-co-ty-pre">{instructions}</p> : null}
          {accounts.length ? <Bank store={store} order={order} /> : null}
          {transfer.length ? <BankRows store={store} rows={transfer} /> : null}
        </div>
      ) : null}
      {pay ? (
        <div class="merqa-co-ty-box__part">
          <a class="merqa-co-submit merqa-co-ty-pay" href={pay}>{t('pay')} · {store.money(order.totals.total)}</a>
        </div>
      ) : null}
    </section>
  )
}

function Detail({ label, children, wide }: { label: string; children: ComponentChildren; wide?: boolean }) {
  return (
    <div class={'merqa-co-ty-detail' + (wide ? ' merqa-co-ty-detail--wide' : '')}>
      <h3 class="merqa-co-ty-label">{label}</h3>
      {children}
    </div>
  )
}

function Lines({ lines }: { lines: string[] }) {
  return <p>{lines.map((l, i) => <span key={i} class="merqa-co-ty-line">{l}</span>)}</p>
}

function Details({ store, order }: { store: Store; order: ReceiptOrder }) {
  const { t } = store
  const shipping = delivery(order)
  const billing = addressLines(order.billing_address)
  return (
    <section class="merqa-co-ty-box" aria-labelledby="merqa-co-ty-details" data-merqa-section={store.config.preview ? 'customer_information' : undefined}>
      <div class="merqa-co-ty-box__part">
        <h2 id="merqa-co-ty-details" class="merqa-co-ty-box__title">{t('details')}</h2>
        <div class="merqa-co-ty-details">
          {order.email ? <Detail label={t('contact')}><p>{order.email}</p></Detail> : null}
          {order.company_purchase ? <Detail label={t('company_location')}><Lines lines={companyLines(t, order.company_purchase)} /></Detail> : null}
          {order.payment_method_title ? (
            <Detail label={t('payment_method')}>
              <p><span class="merqa-co-ty-line">{order.payment_method_title}</span><span class="merqa-co-ty-line merqa-co-ty-muted">{store.money(order.totals.total)}</span></p>
            </Detail>
          ) : null}
          {shipping.lines.length ? <Detail label={t(shipping.label)}><Lines lines={shipping.lines} /></Detail> : null}
          {shipping.collector ? <Detail label={t('collected_by')}><p>{shipping.collector}</p></Detail> : null}
          {billing.length ? <Detail label={t('billing_address')}>{shipping.same ? <p class="merqa-co-ty-muted">{t('same_address')}</p> : <Lines lines={billing} />}</Detail> : null}
          {order.shipping_methods?.length ? <Detail label={t('shipping_method')}><Lines lines={order.shipping_methods} /></Detail> : null}
          {order.customer_note ? <Detail label={t('note')} wide><p class="merqa-co-ty-pre">{order.customer_note}</p></Detail> : null}
        </div>
      </div>
    </section>
  )
}

// ----- The order summary: the checkout's, without the code field -----

function Summary({ store, order, wide }: { store: Store; order: ReceiptOrder; wide: boolean }) {
  const { t } = store
  const summary = summaryTotal(order.totals)
  const total = store.money(summary.amount)
  const title = t(summary.kind)
  const open = useSignal(wide)
  useEffect(() => { if (wide) open.value = true }, [wide])
  const count = order.line_items.reduce((n, l) => n + l.quantity, 0)
  const items = t('items', { count })
  const label = (r: ReturnType<typeof rows>[number]) => (r.kind === 'discount' ? r.label || t('discount') : t(r.kind))
  return (
    <div class="merqa-co-receipt">
      <details class="merqa-co-summary" open={open.value} onToggle={(e) => { open.value = (e.currentTarget as HTMLDetailsElement).open }}>
        <summary class="merqa-co-summary__bar" aria-label={open.value ? t('hide_summary') : t('show_summary')}>
          <span class="merqa-co-summary__head">
            <span class="merqa-co-summary__label"><span class="merqa-co-summary__title">{t('summary')}</span><span class="merqa-co-summary__count">{items}</span></span>
          </span>
          <span class="merqa-co-summary__end"><span class="merqa-co-summary__total">{total}</span><span class="merqa-co-summary__chevron"><Icon name="chevron" /></span></span>
        </summary>
        <div class="merqa-co-summary__body">
          <h2 class="merqa-co-visually-hidden">{t('summary')}</h2>
          <div class="merqa-co-summary__lead" aria-hidden="true">
            <span class="merqa-co-summary__lead-label">{title}</span>
            <span class="merqa-co-summary__lead-amount"><span>{total}</span><span class="merqa-co-summary__lead-currency">{order.currency}</span></span>
            <span class="merqa-co-summary__lead-note">{items}</span>
          </div>
          <ul class="merqa-co-items">
            {order.line_items.map((line, i) => {
              const { before, price, discounts } = M.displayLine(line, i, order.discount_display)
              const options = variant(line)
              return (
                <li key={i} class="merqa-co-item">
                  <span class="merqa-co-item__media">
                    {line.image ? <img src={line.image} alt="" loading="lazy" /> : <Icon name="image" class="merqa-co-item__placeholder" />}
                    <span class="merqa-co-item__qty" aria-label={t('quantity', { count: line.quantity })}>{line.quantity}</span>
                  </span>
                  <span class="merqa-co-item__text">
                    <span class="merqa-co-item__title">{line.name}</span>
                    {options ? <span class="merqa-co-item__variant">{options}</span> : null}
                    {customizationFields(line.customization)}
                    {discounts.map((d, j) => <span key={j} class="merqa-co-item__saving"><Icon name="tag" small /><span>{M.discountLabel(d, t('discount'))}</span><span>−{store.money(d.amount)}</span></span>)}
                  </span>
                  <span class="merqa-co-item__price">
                    {before > price ? <s class="merqa-co-item__was">{store.money(before)}</s> : null}
                    <span class="merqa-co-item__now">{store.money(price)}</span>
                  </span>
                </li>
              )
            })}
          </ul>
          <dl class="merqa-co-totals">
            {rows(order).map((r, i) => {
              const saving = r.kind === 'discount' ? ' merqa-co-totals__saving' : r.kind === 'tax_included' ? ' merqa-co-totals__included' : ''
              const amount = r.kind === 'shipping' && r.amount === 0 ? t('free') : (r.amount < 0 ? '−' : '') + store.money(Math.abs(r.amount))
              return [
                <dt key={'t' + i} class={saving || undefined}>{r.kind === 'discount' ? <span class="merqa-co-pill"><Icon name="tag" small /><span>{label(r)}</span></span> : <span>{label(r)}</span>}</dt>,
                <dd key={'d' + i} class={saving || undefined}><span>{amount}</span></dd>,
              ]
            })}
          </dl>
          <div class="merqa-co-grand">
            <span class="merqa-co-grand__label">{title}</span>
            <span class="merqa-co-grand__amount"><span class="merqa-co-grand__currency">{order.currency}</span><span>{total}</span></span>
          </div>
          <ThankYouBlocks store={store} target="thank_you_order_summary" region="summary" />
        </div>
      </details>
    </div>
  )
}

function OrderPage({ store, order, wide }: { store: Store; order: ReceiptOrder; wide: boolean }) {
  const { t, config } = store
  const now = stage(order)
  const withdraw = withdrawalHref(order)
  return (
    <div class="merqa-co-grid">
      <div class="merqa-co-main merqa-co-ty">
        <Hero store={store} order={order} now={now} />
        {!config.preview && <Downloads store={store} attachments />}
        {order.line_items.some(l => l.digital) && !config.preview && <Downloads store={store} key={order.payment_state} />}
        <ThankYouBlocks store={store} />
        <Status store={store} order={order} now={now} />
        <Details store={store} order={order} />
        <div class="merqa-co-ty-actions">
          {/* The withdrawal page with this order identified, where the market offers it (withdrawal.md). */}
          {withdraw ? <a class="merqa-co-ty-secondary" href={withdraw}>{t('withdraw')}</a> : null}
          <a class="merqa-co-ty-secondary" href={orderAccountHref(store.prefix, order.number)}>{t('view_order')}</a>
          <a class={store.pay.value ? 'merqa-co-ty-secondary' : 'merqa-co-button-link'} href={config.home_url}>{t('continue')}</a>
        </div>

        <FooterSlot />
      </div>
      <aside class="merqa-co-aside" aria-label={t('summary')} data-merqa-section={store.config.preview ? 'summary' : undefined}>
        <div class="merqa-co-aside__inner">
          <Summary store={store} order={order} wide={wide} />
        </div>
      </aside>
    </div>
  )
}

// ----- Before the order: access, absence, failure -----

function Verify({ store, failed }: { store: Store; failed?: boolean }) {
  const { t } = store
  const busy = store.busy.value
  return (
    <Single>
      <form class="merqa-co-form merqa-co-card merqa-co-verify" onSubmit={(e) => { e.preventDefault(); store.verify() }}>
        <Title>{t('verify_title')}</Title>
        <p>{t('verify_text')}</p>
        <div class="merqa-co-field">
          <input id="merqa-co-ty-email" class="merqa-co-input" type="email" name="email" required maxLength={254} autocomplete="email" placeholder={t('email')}
            aria-invalid={failed ? 'true' : undefined} aria-describedby="merqa-co-ty-email-error" value={store.email.value} onInput={(e) => { store.email.value = e.currentTarget.value }} />
          <label for="merqa-co-ty-email">{t('email')}</label>
          <p id="merqa-co-ty-email-error" class="merqa-co-error" role="alert" hidden={!failed}>{failed ? t('verify_failed') : ''}</p>
        </div>
        <button type="submit" class="merqa-co-submit" disabled={busy || Boolean(store.config.preview)} aria-busy={busy ? 'true' : 'false'}><span>{t('verify')}</span></button>
      </form>
      <FooterSlot />
    </Single>
  )
}

function Notice({ store, title, text, children }: { store: Store; title: string; text?: string; children?: ComponentChildren }) {
  return (
    <Single>
      <div class="merqa-co-card merqa-co-verify">
        <Title>{title}</Title>
        {text ? <p>{text}</p> : null}
        {children}
      </div>
      <FooterSlot />
    </Single>
  )
}

/**
 * The server's loading shape (checkout.html), kept as it was drawn: one markup for both, built from
 * the page's own elements, so nothing moves when the order arrives.
 */
function Skeleton({ html }: { html: string }) {
  return <div class="merqa-co-skeleton-host" dangerouslySetInnerHTML={{ __html: html }} />
}

export function App({ store, root, skeleton }: { store: Store; root: HTMLElement; skeleton: string }) {
  const wide = useWide()
  useEffect(() => { store.start() }, [])
  // The order and its loading shape are two columns; every other state is one centred column.
  useSignalEffect(() => {
    const two = twoColumns(store.view.value.state)
    root.classList.toggle('merqa-co--two_columns', two)
    root.classList.toggle('merqa-co--one_column', !two)
    if (store.view.value.state !== 'loading') root.removeAttribute('aria-busy')
  })
  const { t } = store
  const view = store.view.value
  const login = store.prefix + '/account/login?return_to=' + encodeURIComponent(window.location.pathname + window.location.search)
  return (
    <>
      {view.state === 'loading' ? <Skeleton html={skeleton} /> : null}
      {view.state === 'order' ? <OrderPage store={store} order={view.order} wide={wide.value} /> : null}
      {view.state === 'verify_email' ? <Verify store={store} failed={view.failed} /> : null}
      {view.state === 'login_required' ? (
        <Notice store={store} title={t('login_title')} text={t('login_text')}>
          <a class="merqa-co-submit" href={login}>{t('login')}</a>
        </Notice>
      ) : null}
      {view.state === 'missing' ? (
        <Notice store={store} title={t('missing')} text={t('missing_text')}>
          <a class="merqa-co-button-link" href={store.config.home_url}>{t('continue')}</a>
        </Notice>
      ) : null}
      {view.state === 'error' ? (
        <Notice store={store} title={t('unavailable')} text={t('unavailable_text')}>
          <button type="button" class="merqa-co-submit" disabled={store.busy.value} aria-busy={store.busy.value ? 'true' : 'false'} onClick={store.retry}><span>{t('retry')}</span></button>
        </Notice>
      ) : null}
      <p class="merqa-co-visually-hidden" role="status">{view.state === 'loading' ? t('loading') : ''}</p>
    </>
  )
}
