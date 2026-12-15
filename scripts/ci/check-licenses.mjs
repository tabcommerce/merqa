import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { dirname } from 'node:path'
import { closedRoots } from './check-clean-room.mjs'

const components = new Set([
  '.agents', 'apps', 'db', 'docs', 'packages', 'packaging', 'sample-store',
  'scripts', 'services', 'skills',
])
const modules = new Set([
  '.', 'packages/go/domain', 'packages/go/platform',
  'packages/go/starter', 'packages/go/themeproto', 'packages/go/offline/cel',
  'packages/go/offline/discountprops', 'packages/go/offline/woov3',
  'packages/web/checkout', 'packages/web/customer-account', 'packages/web/errors',
  'packages/web/i18n', 'packages/web/starter-styles', 'packages/web/storefront-challenge',
  'packages/web/storefront-ui', 'services/api', 'services/db-migrator',
  'services/jobs', 'services/server', 'services/storefront',
])
const licenses = new Map([
  ['LICENSE-BINARIES', 'Merqa Binary License'],
  ['apps/merqa-migrator/LICENSE', 'GPL-2.0-or-later'],
  ['packages/go/starter/LICENSE', 'MIT License'],
  ['packaging/THIRD_PARTY_NOTICES.md', 'third-party notices'],
])

export function licenseFor(path) {
  if (path === '.github/workflows/verify.yml' ||
      path === '.github/ISSUE_TEMPLATE/bug_report.yml' ||
      path === '.github/ISSUE_TEMPLATE/feature_request.yml') return 'LICENSE'
  if ((path.includes('/') && !components.has(path.split('/')[0])) ||
      (/(^|\/)(go\.mod|package\.json)$/.test(path) && !modules.has(dirname(path)))) {
    throw new Error(`unmapped licence for ${path}`)
  }
  if (path.startsWith('apps/merqa-migrator/')) return 'apps/merqa-migrator/LICENSE'
  if (path.startsWith('packages/go/starter/theme/')) return 'packages/go/starter/LICENSE'
  if (closedRoots.some(root => path === root || path.startsWith(root + '/'))) throw new Error('unmapped closed source ' + path)
  return 'LICENSE'
}

export function checkManifest(files) {
  for (const name of ['LICENSE', 'LICENSE-BINARIES', 'THIRD_PARTY_NOTICES.md']) {
    if (!files.includes(name)) throw new Error(`missing ${name} at release root`)
  }
}

// Pin https://www.apache.org/licenses/LICENSE-2.0.txt. A future-license appendix
// can contain the entire Apache text while imposing different terms today.
export function checkCoreLicense(text) {
  const digest = createHash('sha256').update(text.replace(/\r\n/g, '\n')).digest('hex')
  if (digest !== 'cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30') {
    throw new Error('invalid licence in LICENSE: expected Apache-2.0')
  }
}

export function checkLicenses() {
  checkCoreLicense(readFileSync('LICENSE', 'utf8'))
  const paths = execFileSync('git', ['ls-files', '-z'], { encoding: 'utf8', maxBuffer: 8 << 20 })
  for (const path of paths.split('\0').filter(Boolean)) licenseFor(path)
  for (const [file, marker] of licenses) {
    if (!readFileSync(file, 'utf8').includes(marker)) throw new Error(`invalid licence in ${file}`)
  }
}

// Pass one or more newline-delimited release file lists, relative to each bundle root.
if (import.meta.main) {
  checkLicenses()
  for (const file of process.argv.slice(2)) checkManifest(readFileSync(file, 'utf8').split(/\r?\n/))
  console.log('Licence coverage passed. Release manifests checked:', process.argv.length - 2)
}
