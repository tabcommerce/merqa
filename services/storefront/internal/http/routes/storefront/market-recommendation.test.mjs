// The market recommendation script (market-recommendation.js) in a sandbox:
// how often it asks the origin.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import vm from 'node:vm'

const source = readFileSync(new URL('./market-recommendation.js', import.meta.url), 'utf8')
const settle = () => new Promise((resolve) => setImmediate(resolve))

async function run (storage, answer) {
  const calls = []
  vm.runInNewContext(source, {
    localStorage: { getItem: (k) => (k in storage ? storage[k] : null), setItem: (k, v) => { storage[k] = String(v) } },
    location: { pathname: '/products/hat/', origin: 'https://shop.test' },
    Date,
    URL,
    JSON,
    Number,
    String,
    document: { createElement: () => ({ style: {}, setAttribute () {}, addEventListener () {}, append () {} }), body: { append () {} } },
    fetch: async (path, init) => { calls.push(path); return answer() },
  })
  await settle()
  await settle()
  return calls.length
}

test('an empty recommendation is remembered', async () => {
  const storage = {}
  const empty = () => ({ ok: true, json: async () => ({ data: null }) })
  assert.equal(await run(storage, empty), 1)
  assert.equal(await run(storage, empty), 0, 'asked again after the origin said there is no recommendation')
  // A failed request is remembered briefly too.
  const failing = {}
  assert.equal(await run(failing, () => ({ ok: false, json: async () => ({}) })), 1)
  assert.equal(await run(failing, () => ({ ok: false, json: async () => ({}) })), 0)
})

test('a recommendation request that never reaches the origin is quiet for an hour', async () => {
  const storage = {}
  const offline = () => { throw new TypeError('Failed to fetch') }
  const before = Date.now()
  assert.equal(await run(storage, offline), 1)
  assert.equal(await run(storage, offline), 0, 'asked again on the next page after a network failure')
  const until = Number(storage['merqa-market-preference-until'])
  assert.ok(until >= before + 3600000 && until <= Date.now() + 3600000, `quiet until ${until - before} ms later, want one hour`)
})
