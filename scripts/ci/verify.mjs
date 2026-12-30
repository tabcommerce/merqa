// Both verification modes check the contributor workflow from this checkout.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const sourceOnly = process.argv[2] === '--source-only'
if (process.argv.length > (sourceOnly ? 3 : 2)) throw new Error('usage: verify.mjs [--source-only]')

const run = (tool, ...args) => {
  console.log('$', tool, ...args)
  execFileSync(tool, args, { stdio: 'inherit' })
}
process.env.GOFLAGS ||= '-trimpath'
const modules = [...readFileSync('go.work', 'utf8').matchAll(/^\s+(\.\/\S+)$/gm)].map(m => m[1] + '/...')
if (!modules.length) throw new Error('empty Go workspace')
const temp = mkdtempSync(join(tmpdir(), 'merqa-public-'))
try {
  run('go', 'build', '-trimpath', '-buildvcs=false', '-o', join(temp, 'merqa-server'), './services/server/cmd/merqa-server')
} finally {
  rmSync(temp, { recursive: true, force: true })
}
for (const name of ['workflow-files', 'public-docs', 'doc-tables',
  'licenses', 'no-engine', 'no-woo-runtime', 'no-functions', 'no-app-platform',
  'go-sql', 'store-scope', 'store-export', 'go-modules', 'merchant-docs', 'i18n', 'error-ui']) {
  run('node', 'scripts/ci/check-' + name + '.mjs')
}
run('node', '--test', 'packaging/fetch-artifacts.test.mjs', 'packaging/preview.test.mjs',
  'scripts/ci/check-packaging.test.mjs', 'scripts/ci/check-licenses.test.mjs',
  'scripts/ci/check-public-docs.test.mjs', 'scripts/ci/check-skills.test.mjs', 'scripts/ci/check-doc-pools.test.mjs',
  'scripts/ci/check-doc-tables.test.mjs', 'scripts/ci/check-merchant-docs.test.mjs', 'scripts/openapi/check-refs.test.mjs')
run('pnpm', 'openapi:check')
run('pnpm', '-r', 'test')
run('go', 'vet', ...modules)
if (!process.env.PROJECTW_TEST_DSN) {
  console.log('$ starting the isolated PostgreSQL test database')
  process.env.PROJECTW_TEST_DSN = execFileSync('go', ['run', './services/db-migrator/cmd/testdb', 'up'], {
    encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'],
  }).trim().split('\n').pop()
}
// These suites run without downloading or executing the proprietary renderer.
// The full check always runs the entire workspace and fails on missing artifacts.
const suites = sourceOnly
  ? ['./packages/go/domain/commerce/...', './packages/go/offline/cel/...', './packages/go/platform/...']
  : modules
run('go', 'test', '-p', process.env.PW_VERIFY_GO_P || '4', ...suites)
