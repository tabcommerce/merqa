import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const retired = /^(?:apps\/(?:bridge|merqa-migrator)|packages\/go\/(?:domain\/(?:bridgerotation|commerce\/(?:mirror|bridge))|platform\/bridgesign)|services\/[^/]+\/internal\/integrations\/(?:woo|bridge))(?:\/|$)/

const retiredRelation = /^(?:mirror_\w+|shadow_coupon_source|shadow_tax_source|billing_limits|billing_plan_limits|billing_plans|woo_connections|bridge_config_state|review_native_imports|review_native_outbox|analytics_order_receipts|discount_create_receipts|store_speed_comparisons|speed_comparison_budget)$/i

// Go comments may document the retired protocol. Check string literals, including
// adjacent concatenated literals, in production Go packages.
function containsRetiredEndpoint(path, source) {
  const tokens = /"(?:\\.|[^"\\])*"|`[^`]*`|'(?:\\.|[^'\\])*'|\/\/[^\n]*|\/\*[\s\S]*?\*\//g
  const code = source.replace(tokens, token => token.startsWith('/') ? ' ' : token)
  const outboundHTTP = /\.(?:Get|Post|Do|NewRequest|NewRequestWithContext)\s*\(/.test(code)
  // The importer's temporary read-only connection is the only outbound
  // Woo client. Keep the prohibition for all other modules and all writes.
  const reader = path === 'services/api/internal/modules/imports/woo.go'
  if (reader && (/\.(?:Post|PostForm)\s*\(|\.Method\s*=/.test(code) ||
      /\.NewRequest(?:WithContext)?\s*\((?!\s*(?:\w+\s*,\s*)?http\.MethodGet\s*,)/.test(code))) return true
  let previousEnd = -1
  let value = ''
  for (const literal of code.matchAll(/"(?:\\.|[^"\\])*"|`[^`]*`/g)) {
    if (previousEnd < 0 || code.slice(previousEnd, literal.index).trim() !== '+') value = ''
    value += literal[0].slice(1, -1)
    if (/\/merqa(?:-migrator)?\/v[12](?:\/|$)/.test(value) ||
        (!reader && outboundHTTP && /\/wc\/v3(?:\/|$)/.test(value))) return true
    previousEnd = literal.index + literal[0].length
  }
  return false
}

export function violations(paths, schema, readSource = path => readFileSync(path, 'utf8')) {
  const problems = paths.filter(path => retired.test(path) ||
    (/^(?:services|packages\/go)\/.+\.go$/.test(path) && !path.endsWith('_test.go') &&
      !/\/(?:testdata|testsupport|testutil)\//.test(path) && containsRetiredEndpoint(path, readSource(path))))
  const relations = /^\s*CREATE\s+(?:(?:UNLOGGED\s+)?TABLE|(?:MATERIALIZED\s+)?VIEW)\s+(?:IF NOT EXISTS\s+)?((?:"?\w+"?\.)?"?(\w+)"?)(?=\s|\()/gim
  for (const [, qualifiedName, name] of schema.matchAll(relations)) {
    if (retiredRelation.test(name)) problems.push(qualifiedName)
  }
  return problems
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const paths = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], { encoding: 'utf8', maxBuffer: 64 << 20 })
  const problems = violations(paths.split('\0').filter(path => path && existsSync(path)), readFileSync('db/schema.sql', 'utf8'))
  if (problems.length) {
    console.error(problems.join('\n'))
    process.exitCode = 1
  }
}
