// <merqa-payment>: the platform's payment element on a theme's own checkout page
// (packages/contracts/checkout-takeover.md). The theme owns the page; the element owns the payment
// methods, the provider's hosted fields, the pay button and everything after it, through the
// engine and the method list the platform checkout page uses.
import { signal } from '@preact/signals'
import { render } from 'preact'

import './element.css'
import { makeApi, pendingKey, sessionStore, sharedStore } from '../api'
import * as M from '../model'
import type { Details } from '../model'
import { flow as makeFlow, pendingMarker, submitOrder, type Action } from '../payment/engine'
import { hosts as hostsOf, providers } from '../payment/providers'
import { translator } from '../strings'
import type { Checkout, PaymentMethod } from '../types'
import { Icon } from '../ui/icons'
import { Legal } from '../ui/legal'
import { Mounted, PaymentMethods } from '../ui/PaymentMethods'
import { paysOnEnter } from './enter'

type Config = { market?: string; locale_code?: string; locale?: string; cart_url?: string; preview?: boolean; form?: { payment_methods?: PaymentMethod[] }; strings?: Record<string, string> }

const source = document.getElementById('merqa-payment-config')
let config: Config | null = null
try { config = source ? JSON.parse(source.textContent || '{}') : null } catch { config = null }

if (config && typeof customElements !== 'undefined' && !customElements.get('merqa-payment')) {
  const cfg = config
  const t = translator(cfg.strings, cfg.locale_code || cfg.locale)
  // Reads work in the editor's preview (the preview host shops the real cart); paying is refused there
  // by pay() and by the Storefront.
  const api = makeApi({ market: cfg.market, locale_code: cfg.locale_code })
  const form = { payment_methods: cfg.form?.payment_methods || [] }
  const cartURL = cfg.cart_url || '/cart'
  // Phones: the final review above the button is compact, its item details open in place.
  const phone = typeof window.matchMedia === 'function' ? window.matchMedia('(max-width: 559px)') : null

  class PaymentElement extends HTMLElement {
    /** The theme's order details (or false to stop, having shown its own errors). */
    details: (() => Promise<Details | false | null> | Details | false | null) | null = null
    private checkout = signal<Checkout | null>(null)
    private chosen = signal('')
    private busyState = signal(false)
    private notice = signal<{ message: string; kind: 'error' | 'info'; action?: Action } | null>(null)
    private done = signal<{ number?: string } | null>(null)
    // The market's legal places, drawn above the button unless the theme draws them (legal="theme"): the boxes the
    // shopper checked (their proofs), errors on the boxes, the line above them after a stale submit, the line above
    // the button after a change at the final refresh.
    private checked = signal<string[]>([])
    private boxErrors = signal<Record<string, string>>({})
    private termsNotice = signal('')
    private pressNotice = signal('')
    private compact = signal(Boolean(phone?.matches))
    // Back from a bank page: the server is asked where the payment stands.
    private checking = signal(false)
    private components = providers(t)
    private hosts = hostsOf(this.components)
    private mounted = new Mounted(this.components)
    private marker = pendingMarker(pendingKey(cfg.market, cfg.locale_code), Boolean(cfg.preview), sessionStore(), sharedStore())
    private flow = makeFlow({ t, components: this.components, pending: this.marker, cartURL,
      ops: { complete: () => api('POST', 'checkout/payment', {}), resume: () => api('POST', 'checkout/payment/resume', {}), status: () => api('GET', 'checkout/status'), pollOutcome: M.pollOutcome },
      surface: {
        busy: (on) => { this.busy(on); if (!on) this.checking.value = false },
        say: (message, kind, action) => this.say(message, kind, action),
        fields: (list, message) => { this.say(message, 'error', undefined, false); this.emit('merqa-payment:error', { message, fields: list.map((f) => ({ field: f.path, message: f.message })) }) },
        done: (order) => { this.done.value = order },
        refresh: () => this.load(),
        empty: () => this.say(t('empty'), 'error', { text: t('back_to_cart'), href: cartURL }),
        choose: (component) => { const m = this.methods().find((x) => x.component === component); if (m) this.chosen.value = m.id },
        retry: () => void this.load(),
        terms: (message) => {
          this.checked.value = []
          this.boxErrors.value = {}
          if (this.ownsLegal()) { this.termsNotice.value = message; this.emit('merqa-payment:error', { message, fields: [] }) }
          else this.say(message, 'info')
          this.emit('merqa-payment:acknowledgements', { changed: true })
        },
      } })
    private started = false
    private onChanged = (event: Event) => {
      const detail = (event as CustomEvent).detail
      if (detail && detail.source !== 'merqa-payment' && detail.checkout) this.refresh(detail.checkout)
    }

    connectedCallback() {
      if (this.started) return
      this.started = true
      this.setAttribute('aria-busy', 'true')
      document.addEventListener('merqa:checkout:changed', this.onChanged)
      phone?.addEventListener?.('change', this.onPhone)
      this.addEventListener('keydown', (event) => { if (paysOnEnter(event)) { event.preventDefault(); void this.pay() } })
      render(<this.View />, this)
      void this.load().then(() => {
        // Back from a bank page (also in a new tab): checking until the server answers.
        if (this.marker.get()) { this.checking.value = this.marker.away(); return this.flow.poll() }
        if (!cfg.preview && this.checkout.value) this.track('begin_checkout')
      })
    }

    disconnectedCallback() { document.removeEventListener('merqa:checkout:changed', this.onChanged); phone?.removeEventListener?.('change', this.onPhone) }
    private onPhone = () => { this.compact.value = Boolean(phone?.matches) }
    /** The element draws the boxes, links and review unless the theme says it draws them itself. */
    private ownsLegal() { return this.getAttribute('legal') !== 'theme' }
    private toggle = (proof: string, on: boolean) => {
      this.checked.value = on ? [...this.checked.value.filter((p) => p !== proof), proof] : this.checked.value.filter((p) => p !== proof)
      const box = this.checkout.value?.acknowledgements?.find((b) => b.proof === proof)
      if (on && box && this.boxErrors.value[M.acknowledgementId(box.id)]) {
        const rest = { ...this.boxErrors.value }
        delete rest[M.acknowledgementId(box.id)]
        this.boxErrors.value = rest
      }
    }
    /** Errors on the required boxes still unchecked; the first takes focus. */
    private markMissing(boxes: { id: string; message: string }[]) {
      this.boxErrors.value = Object.fromEntries(boxes.map((b) => [b.id, b.message]))
      requestAnimationFrame(() => { const first = boxes[0] && document.getElementById(boxes[0].id); if (first) { first.focus({ preventScroll: true }); first.scrollIntoView({ block: 'center', behavior: 'smooth' }) } })
    }

    /** A newer checkout answer, from the theme or the element's own calls. */
    refresh(checkout: Checkout) {
      if (!checkout || !checkout.cart) return
      this.checkout.value = checkout
      // Only boxes still offered with the same text and links (the same proof) stay checked.
      const kept = M.keepChecked(this.checked.value, checkout.acknowledgements)
      if (kept.length !== this.checked.value.length) this.checked.value = kept
      this.removeAttribute('aria-busy')
      const list = this.methods()
      if (!list.some((m) => m.id === this.chosen.value)) this.chosen.value = list[0]?.id || ''
    }

    private methods() { return this.checkout.value ? M.paymentMethods(form, this.checkout.value, this.hosts) : [] }
    private emit(name: string, detail: unknown) { this.dispatchEvent(new CustomEvent(name, { bubbles: true, detail })) }
    private track(event: string, extra?: Record<string, unknown>) {
      if (cfg.preview || !this.checkout.value) return
      document.dispatchEvent(new CustomEvent('merqa:analytics', { detail: { event, cart: this.checkout.value.cart, ...extra } }))
    }
    private busy(on: boolean) { this.busyState.value = on; this.emit('merqa-payment:busy', { busy: on }) }
    private say(message: string, kind: 'error' | 'info' = 'error', action?: Action, announce = true) {
      this.notice.value = message ? { message, kind, action } : null
      if (message && kind !== 'info' && announce) this.emit('merqa-payment:error', { message, fields: [] })
    }

    private async load() {
      const res = await api('GET', 'checkout')
      if (res.status === 200 && res.body?.data) return this.refresh(res.body.data)
      this.removeAttribute('aria-busy')
      this.say(t('load_failed'), 'error', { text: t('retry'), run: () => { this.say(''); void this.load() } })
    }

    // Locked from the first click, before the theme's details() answers: a second click is ignored.
    private pay = M.singleFlight(() => this.payOnce())

    private async payOnce() {
      const c = this.checkout.value
      if (this.busyState.value || !c || !this.chosen.value) return
      if (cfg.preview) return this.say(t('preview'), 'info')
      this.say('')
      this.termsNotice.value = ''
      this.pressNotice.value = ''
      const owns = this.ownsLegal()
      // Required boxes first: nothing is asked of the theme or the provider (a wallet sheet) while one is unchecked.
      if (owns) {
        const missing = M.missingAcknowledgements(c.acknowledgements, this.checked.value, t('acknowledgement_required'))
        if (missing.length) return this.markMissing(missing)
      }
      let details: Details | null = null
      if (typeof this.details === 'function') {
        try {
          const answer = await this.details()
          if (answer === false) return
          details = answer || null
        } catch (error) { return this.say((error as Error)?.message || t('fix_fields')) }
      }
      this.busy(true)
      const method = this.chosen.value
      let sent
      try {
        sent = await submitOrder({ api, shown: M.expectedTotal(c), shownLabel: c.order_button_label, details, method, collect: (billing) => this.mounted.collect(method, billing), sending: () => this.marker.set(true),
          acknowledged: owns ? this.checked.value : undefined })
      } catch (error) {
        // The shopper's card details are incomplete or the provider failed before any order.
        this.busy(false)
        return this.say((error as Error)?.message || t('payment_unavailable'))
      }
      if (sent.kind === 'unsaved') {
        this.busy(false)
        const outcome = M.outcome(sent.res.status, sent.res.body)
        // Woo rejected the address: hand the theme the fields it names, like an order's field errors.
        if (outcome.kind === 'fields') return this.flow.handle(outcome)
        return this.say(('message' in outcome && outcome.message) || t('network'), 'error', { text: t('retry'), run: () => { this.say(''); void this.pay() } })
      }
      this.refresh(sent.checkout)
      document.dispatchEvent(new CustomEvent('merqa:checkout:changed', { detail: { source: 'merqa-payment', checkout: sent.checkout } }))
      if (sent.kind === 'moved') {
        this.busy(false)
        // A market with legal places: the shopper presses again knowingly, told beside the button what changed.
        if (!M.hasLegalPlaces(sent.checkout)) return this.say(t('updated'), 'info')
        const money = (n: number) => M.money(n, sent.checkout.cart.currency, sent.checkout.cart.currency_decimals, cfg.locale)
        this.pressNotice.value = M.pressAgain(t, { total: M.expectedTotal(c), label: c.order_button_label }, sent.checkout, money)
        this.emit('merqa-payment:error', { message: this.pressNotice.value, fields: [] })
        return void requestAnimationFrame(() => this.querySelector<HTMLButtonElement>('.merqa-co-submit')?.focus({ preventScroll: true }))
      }
      if (sent.kind === 'unaccepted') {
        this.busy(false)
        return this.markMissing(M.missingAcknowledgements(sent.checkout.acknowledgements, this.checked.value, t('acknowledgement_required')))
      }
      const res = sent.res
      if (res.status >= 200 && res.status < 300 && res.body?.data) this.emit('merqa-payment:placed', { order: res.body.data.order })
      return this.flow.handle(M.outcome(res.status, res.body), true)
    }

    private View = () => {
      const c = this.checkout.value
      const order = this.done.value
      if (order) return <div class="merqa-pay__done"><p>{t('thank_you')}</p><p>{t('order_number', { number: String(order.number) })}</p></div>
      const busy = this.busyState.value
      const n = this.notice.value
      const amount = c ? M.money(M.expectedTotal(c), c.cart.currency, c.cart.currency_decimals, cfg.locale) : ''
      const money = (v: number) => (c ? M.money(v, c.cart.currency, c.cart.currency_decimals, cfg.locale) : '')
      if (this.checking.value) {
        return (
          <div class="merqa-pay__checking" role="status">
            <p class="merqa-pay__checking-title">{t('checking_title')}</p>
            <p>{n?.message || t('processing')}</p>
            {n?.action ? (n.action.href ? <a href={n.action.href}>{n.action.text}</a> : <button type="button" class="merqa-pay__action" onClick={n.action.run}>{n.action.text}</button>) : null}
          </div>
        )
      }
      return (
        <>
          {c ? (
            <PaymentMethods methods={this.methods()} selected={this.chosen.value} mounted={this.mounted} total={c.cart.total} currency={c.cart.currency} country={c.billing_address.country} mollieMethods={c.mollie_methods} locale={cfg.locale || 'en'}
              preview={Boolean(cfg.preview)} disabled={busy} label={t('payment')} emptyText={t('no_payment')} testNote={{ title: t('test_mode'), text: t('test_notice'), help: t('test_card_help') }} card={{ number: t('card_number'), expiry: t('card_expiry'), cvc: t('card_cvc'), preview: t('card_preview') }}
              onSelect={(m) => { this.chosen.value = m; this.track('add_payment_info', { payment_type: m }) }}
              onMountError={(message, m) => { if (m === this.chosen.value) this.say(message || t('payment_unavailable')) }} />
          ) : null}
          <div class="merqa-pay__message" role="alert" aria-live="assertive">
            {n ? (
              <div class={'merqa-pay__notice' + (n.kind === 'info' ? ' merqa-pay__notice--info' : '')}>
                <span>{n.message}</span>
                {n.action ? (n.action.href ? <a href={n.action.href}>{n.action.text}</a> : <button type="button" class="merqa-pay__action" onClick={n.action.run}>{n.action.text}</button>) : null}
              </div>
            ) : null}
          </div>
          {c && this.ownsLegal() ? (
            <Legal t={t} checkout={c} checked={this.checked.value} errors={this.boxErrors.value} disabled={busy} onToggle={this.toggle} termsNotice={this.termsNotice.value}
              review={c.show_final_summary ? M.reviewLines(t, c, { ready: true, locale: cfg.locale || 'en' }) : null} money={money} compact={this.compact.value} pressNotice={this.pressNotice.value} />
          ) : null}
          <button type="button" class="merqa-co-submit" disabled={busy || !c || !this.chosen.value} aria-busy={busy ? 'true' : 'false'} onClick={() => void this.pay()}>
            <span>{c?.order_button_label || (busy ? t('submitting') : !c ? t('pay_short') : M.submitLabel(t, { method: this.methods().find((m) => m.id === this.chosen.value), methodId: this.chosen.value, needsPayment: c.needs_payment, amount }))}</span>
          </button>
          <p class="merqa-co-trust"><Icon name="lock" small /><span>{t('secure_payment_short')}</span></p>
        </>
      )
    }
  }

  customElements.define('merqa-payment', PaymentElement)
}
