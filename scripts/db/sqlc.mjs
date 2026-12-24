// Generate core queries everywhere, plus edition-owned queries when present.
import { existsSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
// Each app generates queries against its own private store.
const domains = ['customdata', 'billing', 'mailbudget', 'commerce/pricing', 'commerce/catalogstock', 'platformevents', 'downloads', 'support', 'supportwake', 'placements'].map(name => `packages/go/domain/${name}`).filter(dir => existsSync(`${dir}/sqlc.yaml`))
for (const cwd of [...domains, 'services/api', 'services/storefront', 'services/storefront/internal/modules/cachepolicy', 'services/jobs']) {
 const configurations = ['sqlc.yaml', ...['ee', 'cloud'].map(edition => `internal/${edition}/persistence/postgres/sqlc.yaml`).filter(path => existsSync(`${cwd}/${path}`))]
 for (const config of configurations) {
  const result = spawnSync('sqlc', ['generate', '-f', config], { cwd, stdio: 'inherit' })
  if (result.error) throw result.error
  if (result.status !== 0) process.exit(result.status ?? 1)
 }
}
