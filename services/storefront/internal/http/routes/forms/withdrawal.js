// The withdrawal page (packages/contracts/withdrawal.md): statement, review, confirmation and receipt.
// The statement, its key and its review proof stay in this document only. Elements are found by the ids
// templates/withdrawal.liquid prints; those the first minimal template lacks are optional.
(() => {
  const form = document.querySelector('form[data-market]')
  if (!form) return
  const $ = (id) => document.getElementById(id)
  const statement = $('statement')
  const actions = $('actions')
  const confirm = $('confirm')
  const edit = $('edit')
  const error = $('error')
  const fieldset = form.querySelector('fieldset')
  const FIELDS = ['name', 'order_reference', 'email', 'part']
  const selection = new URLSearchParams({ market: form.dataset.market, locale: form.dataset.locale })
  const show = (el, visible) => { if (el) el.hidden = !visible }
  const retry = form.dataset.retry || ''
  // The reviewed statement with its key and proof, until a receipt; and the input its key belongs to.
  let reviewed
  let key
  let keyFor
  let busy = false

  const input = () => {
    const out = {}
    for (const name of FIELDS) out[name] = String(form.elements[name]?.value ?? '').trim()
    return out
  }
  const fieldErrors = () => form.querySelectorAll('[data-error-for]')
  function setFieldErrors(names) {
    let first = null
    for (const message of fieldErrors()) {
      const name = message.dataset.errorFor
      const field = form.elements[name]
      const bad = names.includes(name)
      message.textContent = bad ? message.dataset.message || retry : ''
      message.hidden = !bad
      if (bad) field?.setAttribute('aria-invalid', 'true')
      else field?.removeAttribute('aria-invalid')
      if (bad && !first) first = field
    }
    first?.focus()
    return Boolean(first)
  }
  // Templates without field messages keep the browser's own required checks.
  function invalid(values) {
    if (!fieldErrors().length) return []
    const out = []
    if (!values.name) out.push('name')
    if (!values.order_reference) out.push('order_reference')
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(values.email)) out.push('email')
    return out
  }

  class Refusal extends Error {
    constructor(status, body) { super('refused'); this.status = status; this.body = body }
  }
  async function send(step, body) {
    const headers = { 'Content-Type': 'application/json' }
    if (step === 'confirm' && window.MerqaChallenge) headers['X-Merqa-PoW-Proof'] = await window.MerqaChallenge.take('form')
    const response = await fetch('/api/storefront/v1/forms/withdrawal/' + step + '?' + selection, {
      method: 'POST', credentials: 'same-origin', cache: 'no-store', headers, body: JSON.stringify(body),
    })
    let result = {}
    try { result = await response.json() } catch { result = {} }
    if (!response.ok) throw new Refusal(response.status, result)
    return result.data
  }
  // Only the page's own words: what the server says is not in the shopper's language. Field refusals of the
  // statement step land on their fields.
  function showError(e, onFields) {
    if (onFields && e instanceof Refusal && e.status === 422) {
      const names = (e.body?.errors || []).map((x) => String(x?.location || '').replace(/^body\./, '')).filter((n) => FIELDS.includes(n))
      if (names.length && setFieldErrors(names)) return
    }
    error.textContent = e instanceof Refusal && e.status === 429 ? form.dataset.rateLimited || retry : retry
  }

  function showFields(data) {
    for (const field of statement.querySelectorAll('[data-field]')) {
      field.textContent = data[field.dataset.field] || field.dataset.whole || ''
    }
  }
  function when(iso) {
    const date = new Date(iso)
    if (!iso || Number.isNaN(date.getTime())) return iso || ''
    try {
      return new Intl.DateTimeFormat(document.documentElement.lang || undefined, { dateStyle: 'long', timeStyle: 'long' }).format(date)
    } catch {
      return iso
    }
  }
  /** The receipt as text: the declaration, each field with its label, and the time also in UTC. */
  function receiptText(title, receivedAt) {
    const lines = [title, '', statement.querySelector('p')?.textContent || '', '']
    for (const field of statement.querySelectorAll('[data-field]')) {
      const label = field.previousElementSibling?.textContent || field.dataset.field
      lines.push(label + ': ' + field.textContent + (field.dataset.field === 'received_at' ? ' (' + receivedAt + ')' : ''))
    }
    return lines.join('\n') + '\n'
  }

  form.addEventListener('submit', async (event) => {
    event.preventDefault()
    if (busy) return
    const values = input()
    error.textContent = ''
    if (setFieldErrors(invalid(values))) return
    // An unchanged statement keeps its key, so a review after Edit cannot become a second statement.
    const shape = JSON.stringify(values)
    if (!key || keyFor !== shape) { key = crypto.randomUUID(); keyFor = shape }
    busy = true
    if (fieldset) fieldset.disabled = true
    try {
      const result = await send('review', { ...values, idempotency_key: key })
      reviewed = { ...result.statement, idempotency_key: key, confirmation: result.confirmation }
      showFields(result.statement)
      form.hidden = true
      statement.hidden = actions.hidden = false
      show($('statement-title'), true)
      ;($('statement-title') || confirm).focus()
    } catch (e) {
      showError(e, true)
    } finally {
      busy = false
      if (fieldset) fieldset.disabled = false
    }
  })

  edit.addEventListener('click', () => {
    if (busy || !reviewed) return
    reviewed = undefined
    statement.hidden = actions.hidden = true
    form.hidden = false
    error.textContent = ''
    form.elements.name?.focus()
  })

  confirm.addEventListener('click', async () => {
    if (busy || !reviewed) return
    busy = confirm.disabled = edit.disabled = true
    confirm.setAttribute('aria-busy', 'true')
    error.textContent = ''
    try {
      // A lost answer leaves `reviewed` as it was: the retry is the same request and gets the same receipt.
      const receipt = await send('confirm', reviewed)
      reviewed = key = keyFor = undefined
      showFields({ ...receipt.statement, received_at: when(receipt.received_at) })
      const title = $('receipt-title')
      show($('statement-title'), false)
      show(title, true)
      show($('time-label'), true)
      show($('time-row'), true)
      show($('email-sent'), true)
      actions.hidden = true
      show($('keep'), true)
      const save = $('save')
      if (save) {
        save.href = URL.createObjectURL(new Blob([receiptText(title?.textContent || '', receipt.received_at)], { type: 'text/plain;charset=utf-8' }))
        save.hidden = false
      }
      // The first minimal template's heading cannot take focus.
      ;(title?.getAttribute('tabindex') === '-1' ? title : save)?.focus()
    } catch (e) {
      showError(e, false)
    } finally {
      busy = confirm.disabled = edit.disabled = false
      confirm.removeAttribute('aria-busy')
    }
  })

  $('print')?.addEventListener('click', () => window.print())
})()
