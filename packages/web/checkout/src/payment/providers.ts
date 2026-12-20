// Payment provider components (the page side of the provider strategy): mount the provider's
// hosted fields into a container the UI owns, collect payment_data, finish a next action.
// The Storefront's CSP lists the origins each may load from (routes/storefront/checkout.go).
import { formatExpiry, withAttendedDeadline, withDeadline } from '../model'
import type { T } from '../strings'
import type { Action } from '../types'
import { applePayReady, mollieChoices, mollieData, mollieLine, mollieTitle, type MollieMethod } from './mollie'

type ShopperMethods = { country?: string; methods?: unknown }

export type Provider = {
  mount(container: HTMLElement, config: Record<string, unknown> & { locale?: string }, amount: number, currency: string): Promise<void>
  update(amount: number, currency: string, shopper?: ShopperMethods): void
  paymentData(billing: Record<string, string>): Promise<Record<string, string>>
  handleNextAction?(action: Action): Promise<void>
  /** The store says Stripe refused the shopper's one-time code: the method's own words, said at its field, which is readied for a new code. */
  failure?(): string | undefined
  /** A one-time code from this tab may still be waiting on the shopper's banking app (BLIK, across a reload). */
  awaitingCode?(): boolean
  /** The payment has a result (paid or failed): nothing waits on the banking app any more. */
  settled?(): void
}

// The hosted fields live outside the component tree: plain elements, text always as textContent.
function el(tag: string, props: Record<string, string> = {}, children: (Node | null)[] = []) {
  const node = document.createElement(tag)
  for (const [key, value] of Object.entries(props)) {
    if (key === 'text') node.textContent = value
    else if (key === 'class') node.className = value
    else node.setAttribute(key, value)
  }
  for (const child of children) if (child) node.append(child)
  return node
}

// The built-in test gateway, like a card form that takes no card: one digit picks the result (1 approves, 2 declines,
// 3 is a gateway error; the Storefront answers). What is typed is checked here and never sent: only the digit leaves.
/** One digit: 1, 2 or 3, or '' for anything else. */
const testResult = (value: string) => /^\s*([123])\s*$/.exec(value)?.[1] || ''

/** Compare the validated expiry month with the current UTC month. */
const unexpired = (value: string) => {
  const match = /^(0[1-9]|1[0-2])\/(\d\d)$/.exec(value)
  return match && match[2] + '-' + match[1] >= new Date().toISOString().slice(2, 7)
}

function testGateway(t: T): Provider {
  // One per field: marks it right or wrong and returns the wrong one's input and message.
  let checks: (() => { input: HTMLInputElement; message: string } | false)[] = []
  let number: HTMLInputElement
  const field = (key: string, ok: (value: string) => unknown, clean?: (value: string) => string) => {
    const id = 'merqa-test-' + key
    const label = t('test_card_' + key)
    const message = t('test_bad_' + key)
    // No name attribute: a theme's form around the element never submits these. The data attributes ask password managers to stay away.
    const input = el('input', { id, type: 'text', class: 'merqa-co-input', inputmode: clean ? 'numeric' : 'text', autocomplete: 'off', spellcheck: 'false', 'data-1p-ignore': '', 'data-lpignore': 'true', 'data-bwignore': '',
      placeholder: label, 'aria-required': 'true', 'aria-describedby': id + '-error' + (clean === testResult ? ' merqa-test-note' : '') }) as HTMLInputElement
    const problem = el('p', { id: id + '-error', class: 'merqa-co-error', 'aria-live': clean === testResult ? 'assertive' : 'off' })
    const mark = (wrong: boolean) => {
      problem.textContent = wrong ? message : ''
      input.setAttribute('aria-invalid', String(wrong))
      return wrong && { input, message }
    }
    checks.push(() => mark(!ok(input.value.trim())))
    input.addEventListener('input', () => {
      const typed = input.value
      if (clean) input.value = clean(typed)
      // Only the number says so while it is typed: a real card number (typed, pasted or filled in) is refused whole.
      mark(clean === testResult && !!typed && !input.value)
    })
    return el('div', { class: checks.length > 2 ? 'merqa-co-field merqa-co-field--half' : 'merqa-co-field' }, [input, el('label', { for: id, text: label }), problem])
  }
  return {
    async mount(container) {
      checks = []
      const first = field('number', testResult, testResult)
      number = first.firstChild as HTMLInputElement
      // The number's one digit is replaced by the next one typed.
      number.addEventListener('focus', () => number.select())
      // The instructions are a note beside the method list (PaymentMethods), not part of the fields.
      container.replaceChildren(el('div', { class: 'merqa-co-fields' }, [
        first,
        field('name', Boolean),
        // MM/YY as it is typed, like a provider's own card field.
        field('expiry', unexpired, formatExpiry),
        field('cvv', (value) => /^\d{3}$/.test(value), (value) => value.replace(/\D/g, '').slice(0, 3)),
      ]))
    },
    update() {},
    async paymentData() {
      const wrong = checks.map((check) => check()).find(Boolean)
      if (wrong) {
        // The page locks the fields while it pays: focus once it has unlocked them.
        setTimeout(() => { wrong.input.focus({ preventScroll: true }); wrong.input.scrollIntoView({ block: 'center', behavior: 'smooth' }) })
        throw new Error(wrong.message)
      }
      return { merqa_test_result: testResult(number.value) }
    },
  }
}

function paypal(t: T): Provider {
  return {
    async mount(container) { container.replaceChildren(el('p', { class: 'merqa-co-hint', text: t('paypal_continue') })) },
    update() {},
    async paymentData() { return {} },
  }
}

// Mollie: the shopper picks one of the methods the Bridge listed for this cart, each in the API's order with its name and
// one plain line, drawn like the Stripe regional list (radio rows); each pays on Mollie's hosted page (the submit answers a
// redirect). Choosing moves the selection without redrawing, so keyboard focus stays on the radio. No offer left for
// this cart (amount bounds; checkout.mollie_methods empty): the area says so and other methods stay usable.
function mollie(t: T): Provider {
  let host: HTMLElement | null = null
  let config: Record<string, unknown> = {}
  let offers: MollieMethod[] = []
  let cart: unknown
  let chosen = ''
  const offer = (amount: number, currency: string) => mollieChoices(cart, config.methods, amount, currency).filter((m) => m.id !== 'applepay' || applePayReady(typeof window === 'undefined' ? undefined : window))
  const draw = () => {
    if (!host) return
    if (!offers.length) return host.replaceChildren(el('p', { class: 'merqa-co-hint', text: t('mollie_unavailable_order') }))
    if (!offers.some((m) => m.id === chosen)) chosen = offers[0]!.id
    const single = offers.length === 1
    const rows: { id: string; row: HTMLElement }[] = []
    const mark = () => { for (const r of rows) r.row.className = 'merqa-co-option' + (r.id === chosen ? ' is-selected' : '') }
    for (const m of offers) {
      const input = el('input', { type: 'radio', class: 'merqa-co-tile__input', name: 'merqa-mollie-method', value: m.id }) as HTMLInputElement
      input.checked = m.id === chosen
      input.addEventListener('change', () => { if (input.checked) { chosen = m.id; mark() } })
      const body = el('span', { class: 'merqa-co-tile__body' }, [el('span', { class: 'merqa-co-tile__title', text: mollieTitle(m, t) }), el('span', { class: 'merqa-co-tile__detail', text: mollieLine(m, t) })])
      const row = el('div', { class: 'merqa-co-option' + (m.id === chosen ? ' is-selected' : ''), 'data-method': m.id },
        [el('label', { class: 'merqa-co-tile' }, [input, el('span', { class: 'merqa-co-tile__mark', 'aria-hidden': 'true' }), body])])
      rows.push({ id: m.id, row })
    }
    // One method: nothing to choose, so no radio group (the row still says what happens next).
    host.replaceChildren(el('div', single ? { class: 'merqa-co-tiles merqa-co-tiles--single' } : { class: 'merqa-co-tiles merqa-co-methods', role: 'radiogroup', 'aria-label': t('payment') }, rows.map((r) => r.row)))
  }
  return {
    async mount(container, cfg, amount, currency) {
      host = container
      config = cfg
      // The cart's (or order's) own list from Mollie, as the panel mounts; the form names only the merchant's choice.
      cart = cfg.cart_methods
      offers = offer(amount, currency)
      draw()
    },
    update(amount, currency, shopper) {
      if (shopper && 'methods' in shopper) cart = shopper.methods
      const before = offers.map((m) => m.id).join()
      offers = offer(amount, currency)
      if (offers.map((m) => m.id).join() !== before) draw()
    },
    async paymentData() {
      try {
        return mollieData(chosen, offers, config.mollie_generation)
      } catch {
        throw new Error(t('mollie_unavailable_order'))
      }
    },
  }
}

declare global { interface Window { Stripe?: any } }

// Stripe's Klarna currencies; the account's country narrows them (its element then fails to load).
const KLARNA_CURRENCIES = ['aud', 'cad', 'chf', 'czk', 'dkk', 'eur', 'gbp', 'nok', 'nzd', 'pln', 'ron', 'sek', 'usd']

// Stripe's currencies and amount limits (minor units) for each Connect local method (payments-relay.md "Connect local
// methods"). Display only: Woo and the relay check the final order again.
const MAX = 99999999
const CONNECT: Record<string, Record<string, [number, number]>> = {
  ideal: { eur: [50, MAX] }, bancontact: { eur: [50, MAX] }, eps: { eur: [100, MAX] }, p24: { eur: [50, MAX], pln: [200, MAX] },
  blik: { pln: [200, MAX] }, twint: { chf: [50, 500000] }, wero: { eur: [50, MAX] }, sepa_debit: { eur: [50, 1000000] },
}

function stripe(t: T): Provider {
  // Methods Woo confirms on an automatic intent that allows the selected one alone (checkout-takeover.md).
  type RegionalMethod = 'bancontact' | 'ideal' | 'eps' | 'p24' | 'blik' | 'twint' | 'wero' | 'sepa_debit' | 'klarna'
  // Brand names stay as the brands write them; the debit's name is the shopper's language.
  const labels: Record<RegionalMethod, string> = { bancontact: 'Bancontact', ideal: 'iDEAL | Wero', eps: 'EPS', p24: 'Przelewy24', blik: 'BLIK', twint: 'TWINT', wero: 'Wero', sepa_debit: t('sepa_debit_title'), klarna: 'Klarna' }
  // One plain line per method before the shopper commits: where the payment finishes, or what the debit means.
  // Stripe's element draws the method's own mark and, for SEPA, its mandate naming the creditor.
  const lines: Partial<Record<RegionalMethod, string>> = {
    ideal: t('bank_redirect'), bancontact: t('bank_redirect'), eps: t('bank_redirect'), p24: t('bank_redirect'), blik: t('blik_line'),
    twint: t('app_confirm', { app: 'TWINT' }), wero: t('app_confirm', { app: 'Wero' }), sepa_debit: t('sepa_debit_line'),
  }
  // The order: card and wallets, the shopper's own method, the other bank and app methods, the debit, Klarna.
  const ORDER: RegionalMethod[] = ['ideal', 'bancontact', 'eps', 'p24', 'blik', 'twint', 'wero', 'sepa_debit', 'klarna']
  const LOCAL: Record<string, RegionalMethod> = { NL: 'ideal', BE: 'bancontact', AT: 'eps', PL: 'blik', CH: 'twint' }
  const ranked = (methods: RegionalMethod[], country: unknown) => {
    const own = typeof country === 'string' ? LOCAL[country] : undefined
    return [...methods].sort((a, b) => (a === own ? -1 : b === own ? 1 : ORDER.indexOf(a) - ORDER.indexOf(b)))
  }
  // `code`: BLIK's own field (no Stripe element) and the line under it that says what is wrong with the code.
  type StripeFields = { elements: any; payment: any; tokens: boolean; method: () => string; code?: HTMLInputElement; codeError?: HTMLElement }
  // This tab sent a BLIK code (sessionStorage): after a reload the page keeps BLIK chosen and asks why a failed order failed.
  const CODE_SENT = 'merqa-stripe-blik-sent'
  const tab = (): Storage | null => { try { return typeof sessionStorage === 'undefined' ? null : sessionStorage } catch { return null } }
  const codeSent = (on?: boolean) => {
    const store = tab()
    try {
      if (on === undefined) return store?.getItem(CODE_SENT) === '1'
      if (on) store?.setItem(CODE_SENT, '1')
      else store?.removeItem(CODE_SENT)
    } catch { /* private mode */ }
    return false
  }
  const codeProblem = (fields: StripeFields, message: string) => {
    const { code, codeError } = fields
    if (!code || !codeError) return
    codeError.textContent = message
    if (message) code.setAttribute('aria-invalid', 'true')
    else code.removeAttribute?.('aria-invalid')
    if (message) code.focus()
  }
  let client: any = null, loading: Promise<void> | null = null
  let ready: Promise<StripeFields> | null = null
  let mounted: StripeFields | null = null
  let updateFields: Provider['update'] = () => {}
  let generation = ''
  // The payment fields on the page; the Stripe input frames are mounted inside it.
  let host: HTMLElement | null = null
  const load = () => loading || (loading = new Promise<void>((resolve, reject) => {
    if (window.Stripe) return resolve()
    const script = document.createElement('script')
    script.src = 'https://js.stripe.com/v3/'
    script.onload = () => resolve()
    script.onerror = () => { loading = null; reject(new Error(t('payment_unavailable'))) }
    document.head.append(script)
  }))
  const css = (name: string, fallback: string) => getComputedStyle(document.body).getPropertyValue(name).trim() || fallback
  // BLIK: the six-digit code from the shopper's banking app, typed here. Stripe does not support BLIK with an element
  // mounted before the intent exists, so Woo creates the intent with the code (checkout-takeover.md).
  const codeField = (container: HTMLElement): StripeFields => {
    const input = el('input', { id: 'merqa-blik-code', type: 'text', class: 'merqa-co-input', inputmode: 'numeric', autocomplete: 'one-time-code',
      maxlength: '7', spellcheck: 'false', placeholder: t('blik_code'), 'aria-describedby': 'merqa-blik-code-error' }) as HTMLInputElement
    const problem = el('p', { id: 'merqa-blik-code-error', class: 'merqa-co-error' })
    container.replaceChildren(el('div', { class: 'merqa-co-fields' }, [el('div', { class: 'merqa-co-field' }, [input, el('label', { for: 'merqa-blik-code', text: t('blik_code') }), problem])]))
    return { elements: { update() {} }, payment: { destroy() {} }, tokens: false, method: () => 'blik', code: input, codeError: problem }
  }
  // Link in the card and wallet element: only with confirmation tokens and while the Stripe account has not turned it off.
  async function mountPayment(container: HTMLElement, locale: string, amount: number, currency: string, tokenMode: boolean, regional?: RegionalMethod, link = tokenMode): Promise<StripeFields> {
    const hosted = client.elements({
      mode: 'payment', amount, currency, paymentMethodCreation: 'manual', locale,
      ...(regional ? { allowedPaymentMethodTypes: [regional] } : { paymentMethodTypes: tokenMode && link ? ['card', 'link'] : ['card'] }),
      appearance: { variables: { colorPrimary: css('--merqa-accent', '#1c1c1b'), colorText: css('--merqa-text', '#1c1c1b'), colorBackground: '#ffffff', fontFamily: css('--merqa-font-body', 'system-ui, sans-serif'), borderRadius: css('--merqa-radius', '8px') } },
    })
    const payment = hosted.create('payment', {
      layout: 'tabs', wallets: tokenMode ? { ...(link ? {} : { link: 'never' }), applePay: 'auto', googlePay: 'auto' } : { link: 'never', applePay: 'never', googlePay: 'never' },
      fields: { billingDetails: { name: 'never', email: 'never', phone: 'never', address: 'never' } },
      // The SEPA mandate (Stripe's localized text, naming the creditor) stays visible above the order button.
      ...(regional === 'sepa_debit' ? { terms: { sepaDebit: 'always' } } : {}),
    })
    const loadMessage = t(regional ? 'stripe_regional_unavailable' : 'payment_unavailable')
    let selectedMethod = ''
    payment.on('change', (event: { value?: { type?: string } }) => { selectedMethod = event.value?.type || '' })
    try {
      await withDeadline(new Promise<void>((resolve, reject) => {
        payment.on('ready', resolve)
        payment.on('loaderror', () => reject(new Error(loadMessage)))
        payment.mount(container)
      }), 15000, loadMessage)
    } catch (error) {
      payment.destroy()
      throw error
    }
    // Only a regional element issues a ConfirmationToken. Everything the card and wallet element collects, Link included
    // (its Bank tab, a Link-saved card, Klarna offered through Link), goes to Woo as a payment method that Woo confirms
    // manually: Stripe refuses manual confirmation of an Elements-issued token and cannot offer Link alone.
    return { elements: hosted, payment, tokens: regional !== undefined, method: () => selectedMethod }
  }
  return {
    async mount(container, config, amount, currency) {
      try { await withDeadline(load(), 15000, t('payment_unavailable')) } catch (error) { loading = null; throw error }
      // The page's language, not the browser's; Stripe falls back to English for languages it lacks.
      const locale = config.locale?.split('-')[0] || 'en'
      const account = typeof config.stripe_account === 'string' ? config.stripe_account : ''
      generation = typeof config.stripe_generation === 'string' ? config.stripe_generation : ''
      client = window.Stripe!(config.publishable_key, { locale, ...(account ? { stripeAccount: account } : {}) })
      let total = amount, code = currency.toLowerCase()
      const fields = el('div', { class: 'merqa-co-field' })
      host = fields
      // Currencies where the card and wallet element failed to load with Link and fell back to card only. Kept for the
      // page: a later load with Link may show Klarna twice, which is better than offering none.
      const withoutLink = new Set<string>()
      // Bridge says link: false when the Stripe account has Link off: Stripe would refuse a link payment method on Woo's
      // intent, so the element runs without Link (unknown keeps it).
      const link = config.link !== false
      // In USD, Link adds its own Klarna tab to the card and wallet element whatever methods it gets; the selector leaves
      // Klarna to that tab while the element runs with Link (checkout-takeover.md).
      const linkKlarna = (currency: string) => currency === 'usd' && config.confirmation_tokens === true && link && !withoutLink.has(currency)
      const connect = generation !== ''
      let country = config.shopper_country
      let offers = config.connect_methods as Partial<Record<RegionalMethod, string[]>> | undefined
      const fits = (method: RegionalMethod, currency: string) => {
        const limit = CONNECT[method]?.[currency]
        return !!limit && total >= limit[0] && total <= limit[1] && typeof country === 'string' && !!offers?.[method]?.includes(country)
      }
      const choices = (currency: string): RegionalMethod[] => ranked(connect
        // In the Netherlands iDEAL is "iDEAL | Wero": Wero is listed only when iDEAL is not.
        ? (Object.keys(CONNECT) as RegionalMethod[]).filter(method => fits(method, currency) && !(method === 'wero' && country === 'NL' && fits('ideal', currency)))
        : [
        ...(config.regional_confirmation_tokens === true && currency === 'eur' ? ['ideal', 'sepa_debit'] as const : []),
        ...(config.klarna_confirmation_tokens === true && KLARNA_CURRENCIES.includes(currency) && !linkKlarna(currency) ? ['klarna'] as const : []),
      ], country)
      // The methods as radios (native keyboard and labels), card and wallets first; the chosen one holds the Stripe fields.
      const regionalOffered = connect || config.regional_confirmation_tokens === true || config.klarna_confirmation_tokens === true
      // A reload while a BLIK code waits on the banking app keeps BLIK chosen, its field ready.
      let chosen: RegionalMethod | '' = codeSent() && choices(code).includes('blik') ? 'blik' : ''
      const layout = el('div', { class: 'merqa-co-tiles merqa-co-methods', role: 'radiogroup', 'aria-label': t('payment') })
      let rows: { value: RegionalMethod | ''; row: HTMLElement }[] = []
      // Choosing moves the fields into the chosen row without redrawing the list, so keyboard focus stays on the radio.
      const choose = (value: RegionalMethod | '') => {
        chosen = value
        for (const r of rows) {
          r.row.className = 'merqa-co-option' + (r.value === chosen ? ' is-selected' : '')
          if (r.value === chosen) r.row.append(fields)
        }
        void render()
      }
      const option = (value: RegionalMethod | '', title: string, line?: string) => {
        const input = el('input', { type: 'radio', class: 'merqa-co-tile__input', name: 'merqa-stripe-method', value }) as HTMLInputElement
        input.checked = value === chosen
        input.addEventListener('change', () => choose(value))
        const body = el('span', { class: 'merqa-co-tile__body' }, [el('span', { class: 'merqa-co-tile__title', text: title }), line ? el('span', { class: 'merqa-co-tile__detail', text: line }) : null])
        const row = el('div', { class: 'merqa-co-option' + (value === chosen ? ' is-selected' : ''), 'data-method': value || 'card' },
          [el('label', { class: 'merqa-co-tile' }, [input, el('span', { class: 'merqa-co-tile__mark', 'aria-hidden': 'true' }), body])])
        if (value === chosen) row.append(fields)
        rows.push({ value, row })
        return row
      }
      const showFields = () => {
        const methods = choices(code)
        rows = []
        if (regionalOffered && methods.length > 0) {
          layout.replaceChildren(option('', t('stripe_card_and_wallets')), ...methods.map(method => option(method, labels[method], lines[method])))
          container.replaceChildren(layout)
        } else {
          container.replaceChildren(fields)
        }
      }
      showFields()

      let renders = 0
      function render() {
        const run = ++renders
        const regional = choices(code).find(method => method === chosen)
        const initialAmount = total, initialCurrency = code
        const target = el('div', {})
        const status = regional ? el('div', { role: 'status' }) : null
        // Keep the fields' height while one Stripe element replaces another, so nothing below jumps.
        const height = (fields as HTMLElement).offsetHeight
        if (height && fields.style) fields.style.minHeight = height + 'px'
        const settle = () => { if (run === renders && fields.style) fields.style.minHeight = '' }
        mounted?.payment.destroy()
        mounted = null
        fields.replaceChildren(...(status ? [target, status] : [target]))
        const fieldsReady = (async () => {
          if (regional === 'blik') return codeField(target)
          if (regional) return mountPayment(target, locale, initialAmount, initialCurrency, true, regional)
          if (config.confirmation_tokens === true) {
            try {
              return await mountPayment(target, locale, initialAmount, initialCurrency, true, undefined, link)
            } catch {
              // Keep card checkout available when the merchant's other methods are ineligible. Without Link there is no
              // Klarna tab in the element, so the selector offers Stripe's Klarna; the fields hold no Stripe element yet.
              const offered = choices(initialCurrency).length
              withoutLink.add(initialCurrency)
              if (run === renders && choices(initialCurrency).length !== offered) showFields()
            }
          }
          return mountPayment(target, locale, initialAmount, initialCurrency, false)
        })()
        ready = fieldsReady
        void fieldsReady.then(settle, settle)
        void fieldsReady.then(result => {
          if (ready !== fieldsReady) return result.payment.destroy()
          mounted = result
          if (initialAmount !== total || initialCurrency !== code) result.elements.update({ amount: total, currency: code })
        }, () => {
          if (ready === fieldsReady && status) {
            status.append(el('p', { class: 'merqa-co-hint', text: t('stripe_regional_unavailable') }))
          }
        })
        return fieldsReady
      }
      updateFields = (nextAmount, nextCurrency, shopper) => {
        const previousChoices = choices(code).join()
        if (shopper) {
          country = shopper.country
          offers = shopper.methods as typeof offers
        }
        total = nextAmount
        const next = nextCurrency.toLowerCase()
        const currencyChanged = code !== next
        code = next
        if (regionalOffered && (currencyChanged || previousChoices !== choices(code).join())) {
          const before = chosen
          chosen = !currencyChanged && before && choices(code).includes(before) ? before : ''
          showFields()
          if (currencyChanged || chosen !== before) void render()
          else mounted?.elements.update({ amount: total, currency: code })
        } else {
          mounted?.elements.update({ amount: total, currency: code })
        }
      }
      await render()
    },
    update(amount, currency, shopper) { updateFields(amount, currency, shopper) },
    async paymentData(billing): Promise<Record<string, string>> {
      const attempt = ready
      if (!attempt) throw new Error(t('payment_unavailable'))
      const fields = await attempt
      const { elements, tokens, method, code } = fields
      if (ready !== attempt) throw new Error(t('payment_retry'))
      if (code) {
        const value = code.value.replace(/\s/g, '')
        if (!/^[0-9]{6}$/.test(value)) {
          codeProblem(fields, t('blik_code_invalid'))
          throw new Error(t('blik_code_invalid'))
        }
        codeProblem(fields, '')
        codeSent(true)
        const data: Record<string, string> = { merqa_stripe_method_type: 'blik', merqa_blik_code: value }
        if (generation) data.merqa_stripe_generation = generation
        return data
      }
      codeSent(false)
      // Submitting and creating the payment method may open Stripe's own window (Link's modal, a wallet sheet, Klarna's
      // popup): wait for the buyer there. Only a stall while they are on this page releases the form (checkout-takeover.md);
      // focus left in the card input, a frame inside these fields, is on this page. Link's modal frame is outside them.
      const attended = <R>(work: Promise<R>) => withAttendedDeadline(work, 15000, t('payment_unavailable'), document, host)
      const submitted = await attended(elements.submit()) as any
      if (submitted.error) throw new Error(submitted.error.message)
      const billingDetails = {
        name: [billing.first_name, billing.last_name].filter(Boolean).join(' '), email: billing.email || '', phone: billing.phone || '',
        address: { line1: billing.address_1 || '', line2: billing.address_2 || '', city: billing.city || '', state: billing.state || '', postal_code: billing.postcode || '', country: billing.country || '' },
      }
      if (tokens && method() !== 'card') {
        const created = await attended(client.createConfirmationToken({ elements, params: { payment_method_data: { billing_details: billingDetails } } })) as any
        if (ready !== attempt) throw new Error(t('payment_retry'))
        if (created.error) throw new Error(created.error.message)
        const token = created.confirmationToken
        if (typeof token?.id !== 'string' || typeof token.payment_method_preview?.type !== 'string') throw new Error(t('payment_unavailable'))
        if (token.payment_method_preview.type !== 'card') {
          const data: Record<string, string> = { merqa_confirmation_token: token.id, merqa_stripe_method_type: token.payment_method_preview.type }
          if (generation) data.merqa_stripe_generation = generation
          return data
        }
      }
      // A browser-issued token cannot be confirmed by a manual intent.
      const created = await attended(client.createPaymentMethod({ elements, params: { billing_details: billingDetails } })) as any
      if (ready !== attempt) throw new Error(t('payment_retry'))
      if (created.error) throw new Error(created.error.message)
      const data: Record<string, string> = { merqa_payment_method: created.paymentMethod.id }
      if (generation) data.merqa_stripe_generation = generation
      return data
    },
    failure() {
      if (!mounted?.code) return undefined
      // A BLIK code works once: the field is emptied and says so, ready for a new code from the banking app.
      mounted.code.value = ''
      codeSent(false)
      codeProblem(mounted, t('blik_failed'))
      return t('blik_failed')
    },
    awaitingCode() { return codeSent() === true },
    settled() { codeSent(false) },
    async handleNextAction(action) {
      const key = action.data.publishable_key
      let paymentClient = client
      if (key) {
        await withDeadline(load(), 15000, t('payment_unavailable'))
        const account = action.data.stripe_account
        paymentClient = window.Stripe!(key, account ? { stripeAccount: account } : {})
      }
      if (!paymentClient) throw new Error(t('payment_unavailable'))
      const done = await paymentClient.handleNextAction({ clientSecret: action.data.client_secret })
      if (done.error) throw new Error(done.error.message)
    },
  }
}

export type Providers = Record<string, Provider>

export const providers = (t: T): Providers => ({ test: testGateway(t), paypal: paypal(t), stripe: stripe(t), mollie: mollie(t) })

export const hosts = (components: Providers) => (type: string) => Object.prototype.hasOwnProperty.call(components, type)
