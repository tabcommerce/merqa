// The pay page's order (storefront-api "Order payment"): the checkout's provider fields and payment flow on an order that
// already exists. It has no cart to read again: what the store changed since the page loaded comes with a reload.
import { computed, signal } from '@preact/signals'

import { depositView } from '../../../deposits'
import * as M from '../model'
import { flow as makeFlow, type Surface } from '../payment/engine'
import type { Store } from './store'

export function orderPayment(store: Store) {
  const { t, config, errors, busy } = store
  const pay = config.pay!
  const order = pay.order
  const boxes = pay.acknowledgements || []
  // The key names the order (order-numbers.md); the page never knows its internal id.
  const who: Record<string, string> = { key: pay.key }
  if (pay.email) who.email = pay.email
  const follow = M.payFollowUps(who)
  const money = (n: number) => M.money(n, order.currency, order.currency_decimals, config.locale)
  const total: number = order.totals.total
  const due = pay.amount_due ?? total
  const part = pay.payment_part === 'deposit' || pay.payment_part === 'balance' ? pay.payment_part : undefined
  const split = part && order.company_deposit ? depositView(t, { ...order.company_deposit, received: true }, 'placed', config.locale) : null
  const methods = M.payMethods(pay.payment_methods, store.hosts)
  const chosen = signal(methods[0]?.id || '')
  const checked = signal<string[]>([])
  const method = computed(() => methods.find((m) => m.id === chosen.value))
  /** Cash on delivery and transfers complete the order here; only an online method takes money now. */
  const label = computed(() => (busy.value ? t(M.isOfflineMethod(chosen.value) ? 'submitting' : 'pay_submitting')
    : M.submitLabel(t, { method: method.value, methodId: chosen.value, amount: money(due), page: true, part })))

  const reload = (message: string) => store.say(message, 'error', { text: t('reload_checkout'), run: () => window.location.reload() })
  const surface: Surface = {
    ...store.surface,
    done: (o) => store.surface.done(o.number ? o : { ...o, number: order.number }),
    choose: (component) => { const m = methods.find((x) => x.component === component); if (m) chosen.value = m.id },
    refresh: (message) => { reload(message || t('updated')); return true },
    terms: (message) => { checked.value = []; reload(message) },
    pickup: () => store.say(t('pickup_unpayable')),
  }
  const flow = makeFlow({ t, components: store.components, pending: store.marker, cartURL: config.cart_url, surface, ops: {
    complete: () => store.api(...follow.complete),
    // Opened from an email the browser holds no cart of this order: its payment is then read by the order's key.
    resume: async () => {
      const res = await store.api(...follow.resume)
      return res.body?.error?.code === 'no_payment' ? store.api(...follow.complete) : res
    },
    status: () => store.api(...follow.status), pollOutcome: (data) => M.payPollOutcome(data, part),
  } })

  /** Back from a bank page: checking until the server answers. */
  function start() {
    if (!store.marker.get()) return
    store.checking.value = store.marker.away()
    void flow.poll()
  }

  function toggle(proof: string, on: boolean) {
    checked.value = on ? [...checked.value.filter((p) => p !== proof), proof] : checked.value.filter((p) => p !== proof)
    if (on) errors.value = Object.fromEntries(Object.entries(errors.value).filter(([id]) => !boxes.some((b) => b.proof === proof && id === M.acknowledgementId(b.id))))
  }

  async function submit() {
    if (busy.value || !method.value) return
    store.say('')
    errors.value = {}
    // Required boxes block before any payment data is read (a wallet sheet opens only after this).
    const missing = M.missingAcknowledgements(boxes, checked.value, t('acknowledgement_required'))
    if (missing.length) return void store.showErrors(missing)
    busy.value = true
    let data: M.PaymentData
    try {
      data = await store.mounted.collect(chosen.value, M.payBilling(order))
    } catch (error) {
      busy.value = false
      return store.say((error as Error).message || t('payment_unavailable'))
    }
    // The agreement and the amount the shopper saw travel with the payment: the store refuses it when either changed.
    data = [...data, ...M.generationData(method.value), ...M.acceptedProofs(boxes, checked.value).map((value) => ({ key: 'digital_delivery', value })),
      ...M.instalmentData(pay.amount_due, part)]
    const body: Record<string, unknown> = { payment_method: chosen.value, ...who }
    if (data.length) body.payment_data = data
    store.marker.set(true)
    const res = await store.api('POST', 'orders/pay', body)
    await flow.handle(M.outcome(res.status, res.body), true)
  }

  return { order, methods, chosen, checked, boxes, total, due, part, split, label, money, start, submit, toggle }
}
