// Writes the Admin API and public API OpenAPI documents generated from Huma
// route registration. --check fails when a committed contract has drifted
// from the Go routes.
import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync, existsSync } from 'node:fs'
import { checkRefs } from './check-refs.mjs'

execFileSync('go', ['run', './services/api/cmd/errorcatalog', ...(process.argv.includes('--check') ? ['--check'] : [])], { stdio: 'inherit' })

const contracts = [
  ['packages/contracts/openapi/public-admin-api.openapi.yaml', ['--public']],
  ['packages/contracts/openapi/admin-api.openapi.yaml', []],
]
let drift = false
for (const [target, args] of contracts) {
  const spec = execFileSync('go', ['run', './cmd/openapi', ...args], {
    cwd: 'services/api',
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
    // The Admin contract is over Node's default 1 MiB.
    maxBuffer: 64 << 20,
  })
  if (process.argv.includes('--check')) {
    const current = existsSync(target) ? readFileSync(target, 'utf8') : ''
    if (current !== spec) {
      console.error(`${target} is out of date; run pnpm openapi:export`)
      drift = true
    } else console.log(`${target} is up to date`)
  } else {
    writeFileSync(target, spec)
    console.log(`wrote ${target}`)
  }
}
if (process.argv.includes('--check')) {
  const errors = checkRefs('packages/contracts/openapi')
  if (errors.length) {
    console.error(errors.join('\n'))
    drift = true
  }
}
if (drift) process.exit(1)
