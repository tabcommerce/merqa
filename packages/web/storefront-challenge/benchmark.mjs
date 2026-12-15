// Run the shipped worker in Node's own JS realm. Excludes network and worker startup.
import { createHmac } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { cpus } from 'node:os'
import { performance } from 'node:perf_hooks'

const bits = Number(process.argv[2] ?? 16)
const samples = Number(process.argv[3] ?? 64)
if (!Number.isInteger(bits) || bits < 12 || bits > 24 || !Number.isSafeInteger(samples) || samples < 1) {
  throw new Error('Usage: node benchmark.mjs [12..24 bits] [positive sample count]')
}
const script = readFileSync(new URL('../../../services/storefront/internal/http/routes/challenge/worker.js', import.meta.url), 'utf8')
let counter
const worker = { postMessage(message) { counter = message.counter } }
new Function('self', script)(worker)
const times = []
let attempts = 0
for (let i = -1; i < samples; i++) {
  const payload = Buffer.from(JSON.stringify({
    s: '00000000-0000-0000-0000-000000000000', h: '', a: 'sign_up',
    n: '00000000-0000-4000-8000-' + String(i + 1).padStart(12, '0'), e: 1800000000, b: bits,
  })).toString('base64url')
  const token = payload + '.' + createHmac('sha256', 'benchmark only').update(payload).digest('base64url')
  const start = performance.now()
  worker.onmessage({ data: { token, bits, expires_at: Math.floor(Date.now() / 1000) + 120 } })
  const elapsed = performance.now() - start
  if (!Number.isInteger(counter)) throw new Error('worker expired before solving')
  if (i >= 0) { times.push(elapsed); attempts += counter + 1 }
}
times.sort((a, b) => a - b)
const percentile = p => Math.round(times[Math.ceil(samples * p) - 1])
const total = times.reduce((a, b) => a + b)
console.log(JSON.stringify({ cpu: cpus()[0].model, node: process.version, samples, bits, attempts,
  p50_ms: percentile(.5), p95_ms: percentile(.95), mean_ms: Math.round(total / samples),
  hashes_per_second: Math.round(attempts * 1000 / total) }))
