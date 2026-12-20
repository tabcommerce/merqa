// The checkout page's own store (page/store.ts) for a subscription: the same fields, checks and messages, with the plan's
// quote in place of the cart's prices and the subscription's submit in place of the cart's. The cart API is never called.
import { batch, computed, effect, signal, untracked } from '@preact/signals'

import * as M from '../model'
import { createStore, type Group, type PageConfig, type Store } from '../page/store'
import type { Provider } from '../payment/providers'
import type { T } from '../strings'
import type { Address, Api, PaymentMethod } from '../types'
import {
  consentBox, contracts, finishPayment, purchaseCheckout, purchaseMoney, purchaseSubtotal, quoteChanges, sampleRefusal, savedAddress, subscribed,
  type PaymentOutcome, type Plan, type Quote, type QuoteChange,
} from './model'
import { authenticate, mountCard } from './stripe'

type Input = { plan_id: string; quantity: number; timezone: string; address: Address; billing_address?: Address }
export type Offer = { input: Input; quote: Quote }
// What a paid result repeats from the summary, as it was shown when the customer agreed.
export type Recap = { title: string; detail: string; total: string; next: string }

export const variantName = (t: T, plan: Plan) => plan.variant_id > 0 ? plan.variant_title || t('purchase_variant', { id: plan.variant_id }) : ''
export const chargeTime = (at: string, timeZone: string, locale: string) =>
  new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeStyle: 'short', timeZone }).format(new Date(at))

// The Stripe card field, drawn by the page's payment section like any other provider's. Only its test token is collected.
// Stripe saves the card and charges it again, so the method states that itself, under its field: the authorization for the
// quote on screen and the reminder before each charge. The box the customer ticks agrees to it with the store's terms.
function stripeCard(t: T, locale: string, config: NonNullable<PaymentMethod['config']>) {
  let card: Awaited<ReturnType<typeof mountCard>> | null = null
  let gone = false
  const unavailable = t('payment_unavailable')
  const authorization = document.createElement('p')
  authorization.className = 'merqa-co-purchase__authorization'
  const provider: Provider = {
    async mount(container) {
      const note = document.createElement('p')
      const field = document.createElement('div')
      note.className = 'merqa-co-testnote'
      note.textContent = t('purchase_test')
      field.className = 'merqa-co-purchase__card'
      container.replaceChildren(note, field, authorization)
      const mounted = await mountCard(field, config, locale, unavailable)
      if (gone) mounted.destroy()
      else card = mounted
    },
    update() {},
    async paymentData() {
      if (!card) throw new Error(unavailable)
      return { payment_method: await card.paymentMethod() }
    },
  }
  return { provider, authorization, destroy() { gone = true; card?.destroy(); card = null } }
}

type Options = {
  config: PageConfig; t: T; locale: string; api: Api; plan: Plan; quantity: number; sample?: PaymentMethod
  /** The plan as the store offers it now: null once it is gone. */
  refresh(): Promise<Plan | null>
  onLogin(): void
  onResult(result: PaymentOutcome, recap: Recap | null): void
}

export function purchaseStore({ config, t, locale, api, plan: first, quantity, sample, refresh, onLogin, onResult }: Options) {
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone
  const stripe = config.form.payment_methods?.find(m => m.component === 'stripe')
  const card = stripeCard(t, locale, stripe?.config || {})
  const method = (sample || stripe)?.id || ''
  const plan = signal(first)
  // The quote on screen. It can be agreed to only while `current` is true: an edited address voids it at once.
  const offer = signal<Offer | null>(null)
  const current = signal(false)
  // The store does not deliver this subscription to the typed address.
  const refused = signal(false)
  // The quote the customer last agreed to see, kept when the store answers with a new one.
  const revised = signal<{ changes: QuoteChange[]; before: Quote } | null>(null)
  const existing = signal(false)
  const page = createStore(config, { components: { stripe: card.provider }, ready: () => Boolean(offer.value) || refused.value })
  const { values, billingSame } = page
  const emailId = M.inputId('billing_address', 'email')
  const money = (amount: number, currency = (offer.value?.quote || plan.value).currency) => purchaseMoney(amount, currency, locale).text
  let touched = false
  let disposed = false

  const typed = (group: 'shipping_address' | 'billing_address') => {
    const address: Address = {}
    const fields = page.addressFields(group)
    for (const f of fields) address[f.key] = String(values.value[group][f.key] || '').trim()
    return { address, complete: fields.every(f => !f.required || address[f.key]) }
  }
  // What a quote is asked for. The email is no part of it. Another billing address counts once it is complete; until
  // then the form's own checks hold the submit.
  const asked = computed(() => {
    const delivery = typed('shipping_address')
    const billing = billingSame.value ? null : typed('billing_address')
    const input: Input = { address: delivery.address, timezone, plan_id: first.id, quantity }
    if (billing?.complete) input.billing_address = billing.address
    return { input, complete: delivery.complete, key: JSON.stringify(input) }
  })

  const view = () => {
    const quote = offer.value?.quote
    return purchaseCheckout(plan.value, quantity, method, variantName(t, plan.value), quote, {
      shipping: t('shipping'), button: quote ? t('purchase_pay', { amount: money(quote.total) }) : '',
      consent: !quote ? '' : `${t('purchase_agree')} ${t('purchase_frequency', { count: quote.weeks })} · ${t('purchase_next_total', { amount: money(quote.total) })} · ${t('subscription_ongoing')}`,
    })
  }
  /** Shows a quote, or the plan alone. The earlier consent is void either way, also when the store repeats a quote. */
  function show(next: Offer | null, change: typeof revised.value = null) {
    batch(() => {
      offer.value = next
      current.value = Boolean(next)
      revised.value = change
      page.checked.value = []
      page.checkout.value = view()
    })
    const quote = next?.quote
    card.authorization.textContent = quote ? t('purchase_consent', { count: quote.weeks, unit: money(quote.unit), shipping: money(quote.shipping), total: money(quote.total) }) + '\n\n' + t('purchase_notice') : ''
  }

  // The last quote's complaint goes with the next edit. Any other message stays.
  let problem = ''
  function complain(message: string, still: boolean) {
    problem = message
    page.say(message, 'error', message === t('network') ? { text: t('retry'), run: () => void ask() } : undefined, still)
  }
  function settle() {
    if (problem && page.banner.peek()?.message === problem) page.say('')
    problem = ''
    refused.value = false
  }

  // A sample store opens a throwaway account for the first quote. Concurrent edits must not open different accounts or
  // race to set the session cookie.
  let session: Promise<number> | null = null
  async function price(input: Input): Promise<{ quote?: Quote; status: number; error: string }> {
    if (sample) {
      session ??= api('POST', 'account/sample-session', {}).then(r => r.status)
      const status = await session
      if (status !== 200) {
        session = null
        return { status: 0, error: t(!status || status === 429 || status >= 500 ? 'network' : 'purchase_unavailable') }
      }
    }
    const { status, body } = await api('POST', contracts + '/quote', input)
    const quote: Quote | undefined = body?.data
    if (status === 200 && quote?.quote_digest && quote.plan_id === input.plan_id && quote.quantity === input.quantity) return { quote, status, error: '' }
    const stock = body?.error?.code === 'out_of_stock'
    return { status: status === 409 && !stock ? 409 : status === 401 ? 401 : 0, error: t(!status || status >= 500 ? 'network' : stock ? 'purchase_stock' : status === 409 ? 'purchase_area' : 'purchase_address') }
  }
  async function priced(input: Input) {
    const answer = await price(input)
    if (answer.status !== 401 || !sample) return answer
    // The throwaway account expired: a new one asks once more.
    session = null
    return price(input)
  }

  let timer: ReturnType<typeof setTimeout> | undefined
  let asking: Promise<void> | null = null
  /** Prices the address on screen. An edit meanwhile drops the answer. */
  function ask(): Promise<void> {
    clearTimeout(timer)
    if (asking) return asking
    const { input } = asked.peek()
    settle()
    page.updating.value = true
    const work = priced(input).then(async answer => {
      if (asking !== work) return
      // The price moved since the plan was read: its own line must agree with the new total.
      if (answer.quote && purchaseSubtotal(plan.value, answer.quote) === null) {
        const found = await refresh()
        if (asking !== work || !found) return
        plan.value = found
      }
      asking = null
      page.updating.value = false
      if (answer.status === 401 && !sample) return onLogin()
      if (!answer.quote) { refused.value = answer.status === 409; complain(answer.error, true) }
      show(answer.quote ? { input, quote: answer.quote } : null)
    })
    return (asking = work)
  }

  page.adopt(view())
  page.view.value = 'form'
  // Every edit of an address voids the quote, then prices the new one without locking the form or moving the focus. The
  // old amounts stay, dimmed, while the next ones come.
  let seen = asked.peek().key
  const stop = effect(() => {
    const { key, complete } = asked.value
    if (key === seen) return
    seen = key
    untracked(() => batch(() => {
      clearTimeout(timer)
      asking = null
      settle()
      current.value = false
      revised.value = null
      page.checked.value = []
      page.updating.value = complete
      if (complete) timer = setTimeout(() => void ask(), 320)
      else show(null)
    }))
  })

  /** The shared checks. Without a current quote there is nothing yet to choose or agree to. */
  const missing = () => {
    const list = page.localErrors()
    return current.value ? list : list.filter(e => e.id !== 'merqa-co-shipping' && e.id !== M.acknowledgementId(consentBox))
  }

  // The store refused the agreed quote before taking payment. Ask again for the same address and show the new
  // quote beside the old one. The customer agrees to the new amounts or leaves.
  async function requote(previous: Offer) {
    const found = await refresh()
    if (!found) return
    plan.value = found
    const answer = await priced(previous.input)
    if (answer.status === 401 && !sample) return onLogin()
    if (answer.quote) return show({ input: previous.input, quote: answer.quote }, { changes: quoteChanges(previous.quote, answer.quote), before: previous.quote })
    show(null)
    complain(answer.error, false)
  }

  const sent = (on: boolean) => history.replaceState({ ...history.state, purchaseSent: on }, '')

  async function pay(agreed: Offer) {
    const { input, quote } = agreed
    const email = page.addresses().billing.email!
    const note = page.note.value.trim()
    // The test fields give one digit, the simulated result; the card field gives its test token. What was typed stays there.
    const [collected] = await page.mounted.collect(method, {})
    const payment_method = sample ? sample.id + ':' + collected!.value : collected!.value
    // On reload or a return from the bank, direct the customer to their orders.
    // Neither the email, address, payment method nor any client secret goes in history.
    sent(true)
    const answer = await api('POST', contracts + '/checkout', {
      ...input, contact_email: email, ...(note ? { customer_note: note } : {}),
      quote_digest: quote.quote_digest, payment_method, accept_recurring: true, idempotency_key: crypto.randomUUID(),
    })
    const code = answer.body?.error?.code
    const refusal = sample && sampleRefusal(answer)
    if (refusal) {
      sent(false)
      return page.say(t(refusal))
    }
    // Checked before anything is made, so it is never an unknown payment. The quote already passed with this address:
    // without a named field the email is what is left.
    if (answer.status === 422 && (code === 'invalid_purchase' || code === 'unprocessable_entity')) {
      sent(false)
      const details: { field?: string }[] = M.list(answer.body.error.details)
      return details.length && !details.some(d => d.field?.includes('contact_email')) ? page.say(t('fix_fields'))
        : void page.showErrors([{ id: emailId, message: t('bad_email') }])
    }
    if (answer.status === 401 || code === 'purchase_changed' || code === 'purchase_unavailable') {
      sent(false)
      if (answer.status === 401 && !sample) return onLogin()
      if (answer.status === 401) session = null
      return requote(agreed)
    }
    if (answer.status === 200) void page.subscribeAfterOrder(email)
    const recap = {
      title: plan.value.product_title, total: money(quote.total, quote.currency), next: chargeTime(quote.next_due_at, timezone, locale),
      detail: [variantName(t, plan.value), t('quantity', { count: quantity }), t('purchase_frequency', { count: quote.weeks })].filter(Boolean).join(' · '),
    }
    onResult(await finishPayment(api, answer, action => authenticate(action, locale, t('payment_unavailable'), stripe?.config)), recap)
  }

  async function submit() {
    if (page.busy.value) return
    page.errors.value = {}
    page.say('')
    let list = missing()
    if (!list.length && !current.value) {
      // Pressed before the price came: wait for it, then the customer still has to agree to it.
      await ask()
      if (!current.value) {
        if (problem) complain(problem, false)
        return
      }
      await new Promise(resolve => setTimeout(resolve))
      list = missing()
    }
    if (list.length) return void page.showErrors(list)
    page.busy.value = true
    try {
      await pay(offer.value!)
    } catch (error) {
      if (history.state?.purchaseSent) onResult({ state: 'unknown' }, null)
      else page.say((error as Error).message || t('load_failed'))
    } finally { page.busy.value = false }
  }

  // Two quiet reads of the customer's own account: a subscription they already have for this item, and their saved
  // address and email. Neither blocks the form, and nothing typed is overwritten. A visitor has no account to read.
  async function start() {
    if (!config.signed_in) return
    void api('GET', contracts).then(({ body }) => { if (!disposed) existing.value = subscribed(body?.data?.contracts, plan.value) })
    const { status, body } = await api('GET', 'account/addresses')
    if (disposed || status !== 200 || !body?.data) return
    const { billing, shipping } = body.data
    // A sample account's email is made up by the store: the customer is asked for their own.
    if (!sample && typeof billing?.email === 'string' && !values.value.billing_address.email) page.setField('billing_address', 'email', billing.email)
    if (touched || offer.value) return
    const { form } = page
    const address = savedAddress(shipping, M.countries(form, 'shipping').map(c => c.code), M.addressFields(form, String(shipping?.country || '')).map(f => f.key))
    if (address) values.value = { ...values.value, shipping_address: { ...address, state: M.carryState(form, address.country || '', address.state || '') } }
  }

  const store: Store = {
    ...page, money, submit, start,
    setField(group: Group, key: string, value: unknown) {
      if (page.busy.value) return
      if (group === 'shipping_address') touched = true
      page.setField(group, key, value)
    },
  }
  return { store, money, plan, offer, revised, existing, dispose() { disposed = true; clearTimeout(timer); asking = null; stop(); card.destroy() } }
}

export type PurchaseStore = ReturnType<typeof purchaseStore>
