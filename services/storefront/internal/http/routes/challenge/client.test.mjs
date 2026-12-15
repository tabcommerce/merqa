// The first-party challenge client (client.js) in a sandbox: when it starts
// proof work on its own.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import vm from 'node:vm'

const source = readFileSync(new URL('./client.js', import.meta.url), 'utf8')

function load (action) {
  const listeners = {}
  const requests = []
  const window = {}
  vm.runInNewContext(source, {
    window,
    document: {
      currentScript: { dataset: { action } },
      addEventListener: (type, fn) => { (listeners[type] ||= []).push(fn) },
    },
    fetch: (path) => { requests.push(path); return new Promise(() => {}) },
    AbortSignal: { timeout: () => undefined },
    setTimeout: () => 0,
    Map, Set, Date, Number, Math, Error,
  })
  const focus = (target) => { for (const fn of listeners.focusin || []) fn({ target }) }
  return { requests, focus }
}

// A field matching selector; inside names the ancestors it sits in.
const field = (selector, inside = []) => ({
  matches: (s) => s.split(',').map((x) => x.trim()).includes(selector),
  closest: (s) => (s.split(',').map((x) => x.trim()).some((x) => inside.includes(x)) ? {} : null),
})
// The account center's sign-in view (packages/web/customer-account Auth.tsx) is
// the only view that sends a sign-in code; its page carries merqa-ac-auth.
const signIn = ['.merqa-ac-auth']

test('account proof is prepared only when an email field gets focus', () => {
  const page = load('account')
  assert.deepEqual(page.requests, [], 'a signed-in account page started proof work on load')
  page.focus(field('input[type="password"]', signIn))
  assert.deepEqual(page.requests, [])
  page.focus(field('input[type="email"]', signIn))
  page.focus(field('input[type="email"]', signIn))
  assert.deepEqual(page.requests, ['/__merqa/challenge/account_code'])
  // Forms keep preparing their proof on load.
  assert.deepEqual(load('form').requests, ['/__merqa/challenge/form'])
})

test('email fields outside the sign-in view do not start a sign-in proof', () => {
  const page = load('account')
  // Profile's "Edit email" dialog autofocuses its address field; the billing address has one too.
  page.focus(field('input[type="email"]', ['.loom-Modal__Dialog']))
  page.focus(field('input[autocomplete="email"]'))
  page.focus({ matches: () => true })
  assert.deepEqual(page.requests, [], 'a signed-in shopper editing an address started a sign-in proof')
})
