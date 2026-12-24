// The thank-you page's state and actions (packages/contracts/order-received-page.md). Components
// render from these signals; every decision is in model.ts and the one read goes through the
// same checkout API boundary as the checkout page (the editor preview never reads).
import { computed, signal } from '@preact/signals'

import { makeApi } from '../api'
import type { PurchaseFile, OrderFile } from '../../../downloads'
import * as M from '../model'
import { CHECKOUT_SHELL as SHELL, startLiveRefresh } from '../preview-refresh'
import type { BlockTarget, ContentBlock } from '../types'
import { answerView, payURL, sampleOrder, translator, type ReceiptOrder, type View } from './model'

export type ReceiptConfig = {
  /** The thank-you page: the order key is in the page address (order-received-page.md). */
  receipt?: boolean
  recovery_id?: string
  market?: string
  locale_code?: string
  locale?: string
  prefix?: string
  home_url: string
  cart_url?: string
  /** Content blocks by target (checkout-layout.md); the thank-you page shows thank_you_order_status. */
  blocks?: Partial<Record<BlockTarget, ContentBlock[]>>
  strings?: Record<string, string>
  preview?: (M.Preview & { scenario?: string }) | null
}

export function createStore(config: ReceiptConfig, key: string) {
  const t = translator(config.strings, config.locale_code || config.locale)
  const api = makeApi(config)
  const prefix = config.prefix || ''

  const view = signal<View>({ state: 'loading' })
  // Bumped when an editor preview takes new page config in place.
  const revision = signal(0)
  const busy = signal(false)
  const email = signal('')

  const order = computed(() => (view.value.state === 'order' ? view.value.order : null))
  const pay = computed(() => (order.value ? payURL(order.value, prefix, key) : ''))
  const money = (amount: number) => {
    const o = order.value!
    return M.money(amount, o.currency, o.currency_decimals, config.locale)
  }

  /** The one read: the key from the page address and, once asked for, the billing email. */
  async function read(withEmail = '') {
    busy.value = true
    try {
      const res = await api('POST', 'orders/receipt', { key, email: withEmail })
      view.value = answerView(res.status, res.body)
    } finally {
      busy.value = false
    }
  }

  function retry() {
    if (busy.value || config.preview) return
    void read(email.value.trim())
  }

  /** The theme editor: a sample order in the store's currency. The editor bridge selects, navigates and says `ready`. */
  function startPreview(preview: NonNullable<ReceiptConfig['preview']>) {
    // Editor changes update this page in place: brand and header (and the page's blocks, read from config).
    startLiveRefresh<ReceiptConfig>(SHELL, (next) => {
      Object.assign(config, next, { preview: config.preview })
      revision.value++
    })
    if (preview.empty_sample) { view.value = { state: 'missing' }; return }
    const sample: ReceiptOrder = sampleOrder(preview.currency || 'USD', preview.currency_decimals ?? 2, {
      first: t('preview_item'), second: t('preview_item_2'), rate: t('preview_rate'), payment: t('payment'),
    })
    const scenario = preview.scenario || ''
    const stages: Record<string, Partial<ReceiptOrder>> = {
      pending: { status: 'pending', status_name: 'Pending payment', needs_payment: true },
      'on-hold': { status: 'on-hold', status_name: 'On hold', payment_instructions: 'Make your payment directly into our bank account. Use your order number as the payment reference.', bank_accounts: [{ account_name: 'Sample Store', bank_name: 'Sample Bank', account_number: '12345678', sort_code: '00-00-00', iban: '', bic: '' }] },
      failed: { status: 'failed', status_name: 'Failed', needs_payment: true },
    }
    if (scenario === 'verify-email' || scenario === 'verify-failed') view.value = { state: 'verify_email', failed: scenario === 'verify-failed' }
    else if (scenario === 'login-required') view.value = { state: 'login_required' }
    else if (scenario === 'missing' || scenario === 'error') view.value = { state: scenario }
    else view.value = { state: 'order', order: { ...sample, ...(stages[scenario] || {}) } }
  }

  function start() {
    if (config.preview) startPreview(config.preview)
    else void read()
  }

  const access = () => ({ key, email: email.value.trim() })
  async function files(attachments: boolean) {
    const res = await api('POST', attachments ? 'account/attachments' : 'account/downloads', access())
    return res.status === 200 ? res.body?.data as (PurchaseFile | OrderFile)[] : undefined
  }
  return { access, files, config, revision, t, prefix, view, busy, email, order, pay, money, verify: retry, retry, start }
}

export type Store = ReturnType<typeof createStore>
