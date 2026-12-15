import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import { test } from 'node:test'

const worker = readFileSync(new URL('../../../services/storefront/internal/http/routes/challenge/worker.js', import.meta.url), 'utf8')
const token = 'signed-shop-challenge-fixture.'.repeat(8)
const now = 1700000000

async function solve(challenge) {
  let posted
  const self = { postMessage: message => { posted = message } }
  runInNewContext(worker, { self, TextEncoder, Uint8Array, Date: { now: () => now * 1000 } })
  await self.onmessage({ data: challenge })
  return posted
}

test('the worker solves the existing SHA-256 wire format without per-digest Web Crypto calls', async () => {
  for (const bits of [14, 18]) {
    const { counter } = await solve({ token, bits, expires_at: now + 120 })
    assert.ok(Number.isInteger(counter) && counter >= 0 && counter <= 0xffffffff)
    const hash = createHash('sha256').update(token + ':' + counter).digest().readUInt32BE(0)
    assert.equal(hash >>> (32 - bits), 0)
  }
})

test('the worker refuses expired or invalid challenges', async () => {
  assert.equal((await solve(null)).error, true)
  assert.equal((await solve({ token, bits: 14, expires_at: now })).error, true)
  assert.equal((await solve({ token, bits: 25, expires_at: now + 120 })).error, true)
  assert.equal((await solve({ token: '', bits: 14, expires_at: now + 120 })).error, true)
})

// WEB-12: older Safari has no AbortSignal.timeout; the client still asks for a challenge.
test('the challenge client requests a challenge without AbortSignal.timeout', async () => {
  const client = readFileSync(new URL('../../../services/storefront/internal/http/routes/challenge/client.js', import.meta.url), 'utf8')
  const window = {}
  const requests = []
  runInNewContext(client, {
    window, document: {}, AbortSignal: {}, AbortController, setTimeout, clearTimeout, Date,
    fetch: async (url, init) => { requests.push([url, init]); return { ok: false } },
  })
  await assert.rejects(window.MerqaChallenge.take('form'), /Could not request security verification/)
  assert.equal(requests.length, 1)
  assert.equal(requests[0][0], '/__merqa/challenge/form')
  assert.equal(requests[0][1].signal.aborted, false)
})
