import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import { runInNewContext } from 'node:vm'

const source = await readFile(new URL('./withdrawal.js', import.meta.url), 'utf8')
const settle = () => new Promise(setImmediate)
const FIELDS = ['name', 'order_reference', 'email', 'part']
const MESSAGES = { name: 'Enter your name.', order_reference: 'Enter the reference.', email: 'Enter a valid email.' }
const NEW_IDS = ['statement-title', 'time-row', 'email-sent', 'keep', 'print']

/**
 * The page at its browser boundary: the ids and attributes templates/withdrawal.liquid prints (`first` is the
 * 2.4.4 minimal template: no field errors, review title, time row, email sentence or print), a fetch that answers
 * from `respond`, and the shopper's input.
 */
function page({ first = false, respond, input = {}, challenge } = {}) {
  const state = { focused: null, calls: [], printed: 0 }
  const el = (id, extra = {}) => ({
    id, hidden: false, disabled: false, textContent: '', dataset: {}, attrs: {}, listeners: {},
    setAttribute(k, v) { this.attrs[k] = String(v) }, removeAttribute(k) { delete this.attrs[k] }, getAttribute(k) { return this.attrs[k] ?? null },
    focus() { state.focused = this.id }, addEventListener(type, fn) { this.listeners[type] = fn }, ...extra,
  })
  const values = { name: 'Ada', order_reference: 'DE-42', email: 'ada@example.test', part: '', ...input }
  const inputs = Object.fromEntries(FIELDS.map(name => [name, el('input-' + name, { name, value: values[name] })]))
  const errors = first ? [] : Object.keys(MESSAGES).map(name => el('error-' + name, { hidden: true, dataset: { errorFor: name, message: MESSAGES[name] } }))
  const fieldset = el('fieldset')
  const form = el('form', {
    dataset: { market: 'de', locale: 'de_DE', retry: 'Try again', ...(first ? {} : { rateLimited: 'Too many' }) },
    elements: inputs, querySelector: s => (s === 'fieldset' ? fieldset : null),
    querySelectorAll: s => (s === '[data-error-for]' ? errors : []),
  })
  const ids = Object.fromEntries(['statement', 'actions', 'confirm', 'edit', 'error', 'receipt-title', 'time-label', 'save', ...NEW_IDS].map(id => [id, el(id)]))
  for (const id of ['statement', 'actions', 'receipt-title', 'save', 'statement-title', 'time-row', 'email-sent', 'keep']) ids[id].hidden = true
  if (first) { ids['time-label'].hidden = true; for (const id of NEW_IDS) delete ids[id] } else ids['receipt-title'].attrs.tabindex = ids['statement-title'].attrs.tabindex = '-1'
  const labels = { name: 'Name', order_reference: 'Reference', email: 'Email', part: 'Items', received_at: 'Received' }
  const fields = [...FIELDS, 'received_at'].map(field => el('field-' + field, { dataset: { field, ...(field === 'part' ? { whole: 'Whole contract' } : {}) }, previousElementSibling: { textContent: labels[field] } }))
  ids.statement.querySelectorAll = s => (s === '[data-field]' ? fields : [])
  ids.statement.querySelector = s => (s === 'p' ? { textContent: 'I withdraw from the contract identified below.' } : null)
  let n = 0
  const window = { print: () => { state.printed++ } }
  if (challenge) window.MerqaChallenge = { take: challenge }
  runInNewContext(source, {
    document: { querySelector: s => (s === 'form[data-market]' ? form : null), getElementById: id => ids[id] ?? null, documentElement: { lang: 'en' } },
    window, URLSearchParams, URL: { createObjectURL: blob => { state.blob = blob; return 'blob:receipt' } }, Blob, JSON,
    crypto: { randomUUID: () => `withdrawal-intent-${++n}` },
    fetch: async (url, options) => {
      state.calls.push({ url, body: JSON.parse(options.body), headers: options.headers })
      return respond(state.calls.length, state.calls.at(-1))
    },
  })
  const click = async id => { const done = ids[id].listeners.click(); await settle(); return done }
  const submit = async () => { const done = form.listeners.submit({ preventDefault() {} }); await settle(); return done }
  return { state, form, fieldset, inputs, errors, ids, fields, click, submit, field: name => fields.find(f => f.dataset.field === name) }
}

const ok = data => ({ ok: true, status: 200, json: async () => ({ data }) })
const fail = (status, body = {}) => ({ ok: false, status, json: async () => body })
const reviewed = body => ok({ statement: { name: body.name, order_reference: body.order_reference, email: body.email, part: body.part }, confirmation: 'a'.repeat(64) })

test('withdrawal requires a separate confirmation and reuses its intent after a lost response', async () => {
  let lose = true
  let release
  const p = page({ input: { part: 'Blue shirt' }, respond: (i, call) => {
    if (call.url.includes('/review')) return reviewed(call.body)
    if (lose) return new Promise((_, reject) => { release = () => reject(new Error('connection lost')) })
    return ok({ statement: { name: 'Ada', order_reference: 'DE-42', email: 'ada@example.test', part: 'Blue shirt' }, received_at: '2026-11-29T12:30:01Z' })
  } })
  assert.equal(p.state.calls.length, 0)
  await p.submit()
  assert.equal(p.state.calls.length, 1)
  assert.match(p.state.calls[0].url, /\/api\/storefront\/v1\/forms\/withdrawal\/review\?market=de&locale=de_DE$/)
  assert.equal(p.state.calls[0].body.idempotency_key, 'withdrawal-intent-1')
  assert.equal(p.form.hidden, true)
  assert.equal(p.ids.statement.hidden, false)
  assert.equal(p.ids.actions.hidden, false)
  assert.equal(p.field('part').textContent, 'Blue shirt')
  assert.equal(p.state.focused, 'statement-title', 'the review is announced from its heading')

  // A double click sends one confirmation; the lost answer leaves the same request to retry.
  const first = p.click('confirm')
  await p.click('confirm')
  assert.equal(p.state.calls.length, 2)
  assert.match(p.state.calls[1].url, /withdrawal\/confirm\?market=de&locale=de_DE$/)
  assert.equal(p.state.calls[1].body.confirmation, 'a'.repeat(64))
  assert.equal(p.ids.confirm.disabled, true)
  release()
  await first
  assert.equal(p.ids.error.textContent, 'Try again')
  assert.equal(p.ids.confirm.disabled, false)
  assert.equal(p.ids['time-row'].hidden, true, 'no receipt before an answer')
  lose = false
  await p.click('confirm')
  assert.equal(p.state.calls.length, 3)
  assert.deepEqual(p.state.calls[2], p.state.calls[1])

  // The receipt: the submitted fields and the time, nothing about the order.
  assert.equal(p.ids.error.textContent, '')
  assert.equal(p.ids['receipt-title'].hidden, false)
  assert.equal(p.ids['statement-title'].hidden, true)
  assert.equal(p.ids.actions.hidden, true)
  assert.equal(p.ids['time-row'].hidden, false)
  assert.match(p.field('received_at').textContent, /2026/)
  assert.equal(p.ids['email-sent'].hidden, false)
  assert.equal(p.ids.keep.hidden, false)
  assert.equal(p.ids.save.hidden, false)
  assert.equal(p.ids.save.href, 'blob:receipt')
  const text = await p.state.blob.text()
  for (const line of ['I withdraw from the contract identified below.', 'Name: Ada', 'Reference: DE-42', 'Email: ada@example.test', 'Items: Blue shirt', '2026-11-29T12:30:01Z']) assert.ok(text.includes(line), line)
  assert.equal(p.state.focused, 'receipt-title')
  await p.click('print')
  assert.equal(p.state.printed, 1)
  await p.click('confirm')
  assert.equal(p.state.calls.length, 3, 'a receipt is final')
})

test('withdrawal shows field errors tied to their inputs and sends nothing until they are fixed', async () => {
  let answer = (call) => reviewed(call.body)
  const p = page({ input: { name: '  ', email: 'not-an-email' }, respond: (i, call) => answer(call) })
  await p.submit()
  assert.equal(p.state.calls.length, 0)
  const [name, reference, email] = p.errors
  assert.equal(p.inputs.name.attrs['aria-invalid'], 'true')
  assert.equal(name.hidden, false)
  assert.equal(name.textContent, 'Enter your name.')
  assert.equal(reference.hidden, true)
  assert.equal(p.inputs.order_reference.attrs['aria-invalid'], undefined)
  assert.equal(email.hidden, false)
  assert.equal(p.inputs.email.attrs['aria-invalid'], 'true')
  assert.equal(p.state.focused, 'input-name', 'focus moves to the first field to fix')

  p.inputs.name.value = 'Ada'
  p.inputs.email.value = 'ada@example.test'
  answer = () => fail(422, { detail: 'validation failed', errors: [{ location: 'body.email', message: 'expected string to be RFC 5322 email' }] })
  await p.submit()
  assert.equal(p.state.calls.length, 1)
  assert.equal(name.hidden, true)
  assert.equal(p.inputs.name.attrs['aria-invalid'], undefined)
  assert.equal(email.hidden, false, 'the server refusal lands on its field')
  assert.equal(email.textContent, 'Enter a valid email.')
  assert.equal(p.state.focused, 'input-email')
  assert.equal(p.ids.error.textContent, '')
  assert.equal(p.fieldset.disabled, false)

  answer = () => fail(429, { detail: 'Too Many Requests' })
  await p.submit()
  assert.equal(p.ids.error.textContent, 'Too many', 'the page says it in its own language')
  assert.equal(p.form.hidden, false)
})

test('withdrawal sends a proof-of-work proof with the confirmation only', async () => {
  let proofs = 0
  let broken = false
  const p = page({
    challenge: async action => { assert.equal(action, 'form'); if (broken) throw new Error('Could not complete security verification.'); return 'proof-' + ++proofs },
    respond: (i, call) => (call.url.includes('/review') ? reviewed(call.body) : ok({ statement: call.body, received_at: '2026-11-29T12:30:01Z' })),
  })
  await p.submit()
  assert.equal(p.state.calls[0].headers['X-Merqa-PoW-Proof'], undefined)
  broken = true
  await p.click('confirm')
  assert.equal(p.state.calls.length, 1, 'no confirmation without a proof')
  assert.equal(p.ids.error.textContent, 'Try again')
  broken = false
  await p.click('confirm')
  assert.equal(p.state.calls[1].headers['X-Merqa-PoW-Proof'], 'proof-1')
})

test('withdrawal keeps the key for an unchanged statement and starts a new one after a change', async () => {
  const p = page({ respond: (i, call) => (call.url.includes('/review') ? reviewed(call.body) : ok({ statement: call.body, received_at: '2026-11-29T12:30:01Z' })) })
  await p.submit()
  await p.click('edit')
  assert.equal(p.form.hidden, false)
  assert.equal(p.ids.statement.hidden, true)
  assert.equal(p.state.focused, 'input-name')
  await p.submit()
  assert.equal(p.state.calls[1].body.idempotency_key, 'withdrawal-intent-1', 'the same statement keeps its key')
  await p.click('edit')
  p.inputs.part.value = 'Blue shirt'
  await p.submit()
  assert.equal(p.state.calls[2].body.idempotency_key, 'withdrawal-intent-2')
  await p.click('confirm')
  assert.equal(p.state.calls[3].body.idempotency_key, 'withdrawal-intent-2')
  assert.equal(p.state.calls[3].body.part, 'Blue shirt')
})

test('withdrawal still drives the first minimal template', async () => {
  const p = page({ first: true, respond: (i, call) => (call.url.includes('/review') ? reviewed(call.body) : ok({ statement: call.body, received_at: '2026-11-29T12:30:01Z' })) })
  await p.submit()
  assert.equal(p.state.calls.length, 1)
  assert.equal(p.field('part').textContent, 'Whole contract')
  assert.equal(p.state.focused, 'confirm')
  await p.click('confirm')
  assert.equal(p.state.calls.length, 2)
  assert.equal(p.ids['receipt-title'].hidden, false)
  assert.equal(p.ids['time-label'].hidden, false)
  assert.equal(p.ids.save.hidden, false)
  assert.equal(p.state.focused, 'save')
})
