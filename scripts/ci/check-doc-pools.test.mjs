// The connection budget in Project_W_ARCHITECTURE.md §3.3 and the pool line in docs/ops/theme-development.md must
// state the pool defaults the code has (plan 2026-12-04-ops-bundle-boundary, INV-ARCH-CONNECTION-BUDGET-CURRENT):
// an operator sizes PostgreSQL's max_connections from these numbers.
//
// ponytail: the defaults are read lexically from each service's PoolConfigFromEnv call and from platformdb; a
// different call shape fails here with the file named, not silently.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'

const read = (path) => readFileSync(path, 'utf8')

export const SERVICES = [
  { name: 'API', file: 'services/api/internal/svc/service_context.go' },
  { name: 'Storefront', file: 'services/storefront/internal/svc/service_context.go' },
  { name: 'Jobs', file: 'services/jobs/internal/svc/config.go' },
]
// Processes that keep pgx's own pool size, max(4, NumCPU): the document says so, so none may set one.
export const PGX_DEFAULT = [
  'services/db-migrator/internal/bootstrap/run.go',
]
export const DOCUMENTS = ['Project_W_ARCHITECTURE.md', 'docs/ops/theme-development.md']

const UNIT = { Second: 's', Minute: 'm' }
const duration = (n, unit) => `${n}${UNIT[unit]}`

/** A service's PoolConfigFromEnv(dsn, getenv, maxConns, statement) defaults, or an error naming the file. */
export function serviceDefaults(source, file) {
  const m = /PoolConfigFromEnv\(\s*\w+\s*,\s*(?:func\([^)]*\)[^{]*\{[^}]*\}|[\w.]+)\s*,\s*(\d+)\s*,\s*(\d+)\s*\*\s*time\.(Second|Minute)\s*\)/.exec(source)
  if (!m) throw new Error(`${file}: no PoolConfigFromEnv(dsn, getenv, maxConns, n*time.Second|Minute) call`)
  return { maxConns: Number(m[1]), statement: duration(m[2], m[3]) }
}

/** platformdb's lock and idle-in-transaction defaults. */
export function platformDefaults(source) {
  const lock = /LockTimeout:\s*(\d+)\s*\*\s*time\.(Second|Minute)/.exec(source)
  const idle = /DefaultIdleInTransactionTimeout\s*=\s*(\d+)\s*\*\s*time\.(Second|Minute)/.exec(source)
  if (!lock || !idle) throw new Error('packages/go/platform/db/postgres.go: lock or idle-in-transaction default not found')
  return { lock: duration(lock[1], lock[2]), idle: duration(idle[1], idle[2]) }
}

/** The values a document gives inside `` `NAME` (…) ``: per service when names are given, else the one value. */
function stated(markdown, name) {
  const m = new RegExp('`' + name + '` \\(([^)]*)\\)').exec(markdown)
  if (!m) return null
  const perService = Object.fromEntries([...m[1].matchAll(/(API|Storefront|Jobs) `?(\d+[sm]?)`?/g)].map((x) => [x[1], x[2]]))
  return Object.keys(perService).length ? perService : m[1].replaceAll('`', '').trim()
}

/** One message per difference between a document and the code; none means they agree. */
export function compare(markdown, { services, platform }) {
  const problems = []
  const maxConns = stated(markdown, 'POSTGRES_MAX_CONNS')
  const statement = stated(markdown, 'POSTGRES_STATEMENT_TIMEOUT')
  for (const [name, want] of [['POSTGRES_LOCK_TIMEOUT', platform.lock], ['POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT', platform.idle]]) {
    const got = stated(markdown, name)
    if (got !== want) problems.push(`${name}: the document says ${JSON.stringify(got)}, the code ${want}`)
  }
  for (const [service, d] of Object.entries(services)) {
    if (maxConns?.[service] !== String(d.maxConns)) problems.push(`${service} POSTGRES_MAX_CONNS: the document says ${maxConns?.[service]}, the code ${d.maxConns}`)
    if (statement?.[service] !== d.statement) problems.push(`${service} POSTGRES_STATEMENT_TIMEOUT: the document says ${statement?.[service]}, the code ${d.statement}`)
  }
  return problems
}

const code = () => ({
  services: Object.fromEntries(SERVICES.map(({ name, file }) => [name, serviceDefaults(read(file), file)])),
  platform: platformDefaults(read('packages/go/platform/db/postgres.go')),
})

test('the documents state the pool defaults the code has', () => {
  const defaults = code()
  // The numbers the budget in §3.3 is computed from; a change here is a change to that arithmetic too.
  assert.deepEqual(defaults, {
    services: { API: { maxConns: 5, statement: '60s' }, Storefront: { maxConns: 5, statement: '15s' }, Jobs: { maxConns: 4, statement: '12m' } },
    platform: { lock: '10s', idle: '60s' },
  })
  const payments = /config\.MaxConns = (\d+)/.exec(read('services/api/internal/bootstrap/payment_process.go'))
  assert.equal(Number(payments?.[1]), 2, 'Payments pool default')
  const coreTotal = Object.values(defaults.services).reduce((total, service) => total + service.maxConns, Number(payments[1]))
  assert.equal(coreTotal, 16)
  for (const document of DOCUMENTS) assert.deepEqual(compare(read(document), defaults), [], document)
  for (const file of PGX_DEFAULT) assert.doesNotMatch(read(file), /MaxConns/, `${file} sets its own pool size; the budget counts it at pgx's default`)
})

test('a document whose numbers differ from the code fails', () => {
  const defaults = { services: { API: { maxConns: 20, statement: '60s' }, Jobs: { maxConns: 32, statement: '12m' } }, platform: { lock: '10s', idle: '60s' } }
  const good = 'Pools: `POSTGRES_MAX_CONNS` (API 20, Jobs 32), `POSTGRES_STATEMENT_TIMEOUT` (API `60s`, Jobs `12m`), `POSTGRES_LOCK_TIMEOUT` (`10s`) and `POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT` (`60s`).'
  assert.deepEqual(compare(good, defaults), [])
  // The stale line this check replaced: Jobs missing, as when it "kept pgxpool defaults".
  assert.deepEqual(compare(good.replace(', Jobs 32', ''), defaults), ['Jobs POSTGRES_MAX_CONNS: the document says undefined, the code 32'])
  assert.deepEqual(compare(good.replace('API `60s`', 'API `30s`'), defaults), ['API POSTGRES_STATEMENT_TIMEOUT: the document says 30s, the code 60s'])
  assert.deepEqual(compare(good.replace('(`10s`)', '(`5s`)'), defaults), ['POSTGRES_LOCK_TIMEOUT: the document says "5s", the code 10s'])
  assert.throws(() => serviceDefaults('cfg := PoolConfig{MaxConns: 20}', 'x.go'), /x\.go: no PoolConfigFromEnv/)
  assert.deepEqual(serviceDefaults('platformdb.PoolConfigFromEnv(dsn, func(key string) string { return platformconfig.String(key, "") }, 32, 12*time.Minute)', 'jobs'), { maxConns: 32, statement: '12m' })
})
