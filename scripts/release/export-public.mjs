// Local staging only. A second reviewer must inspect the result before publication.
import { createHash } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { basename, dirname, join, resolve } from 'node:path'
import { checkCleanRoom, closedRoots, scanFile } from '../ci/check-clean-room.mjs'
import { internal, secret } from '../../packaging/fetch-artifacts.mjs'

// Only these reviewed templates may replace internal files or populate .github.
const templates = new Map([
  ['scripts/release/public/README.md', 'README.md'],
  ['scripts/release/public/CONTRIBUTING.md', 'CONTRIBUTING.md'],
  ['scripts/release/public/SECURITY.md', 'SECURITY.md'],
  ['scripts/release/public/bug_report.yml', '.github/ISSUE_TEMPLATE/bug_report.yml'],
  ['scripts/release/public/feature_request.yml', '.github/ISSUE_TEMPLATE/feature_request.yml'],
  ['scripts/release/public/verify.mjs', 'scripts/ci/verify.mjs'],
  ['scripts/release/public/verify.yml', '.github/workflows/verify.yml'],
])

function publicContent(path, bytes) {
  if (path === 'package.json') {
    const pkg = JSON.parse(bytes)
    for (const script of Object.keys(pkg.scripts ?? {})) {
      if (script.startsWith('verify:')) delete pkg.scripts[script]
    }
    pkg.scripts['verify:source'] = 'node scripts/ci/verify.mjs --source-only'
    return Buffer.from(JSON.stringify(pkg, null, 2) + '\n')
  }
  if (path === 'Project_W_ARCHITECTURE.md') {
    // Keep link text when the linked document is intentionally private.
    return Buffer.from(bytes.toString().replace(/\[([^\]\n]+)\]\((?:\.\/)?(?:Project_W_PRD\.md|docs\/(?:plan|product|benchmarks)\/[^)]+)\)/g, '$1'))
  }
  return bytes
}

const files = new Set([
  ...templates.keys(),
  'README.md', 'Project_W_ARCHITECTURE.md', 'LICENSE', 'LICENSE-BINARIES', '.gitignore',
  '.dockerignore', 'go.mod', 'go.sum', 'go.work', 'go.work.sum', 'package.json',
  'pnpm-workspace.yaml', 'pnpm-lock.yaml', 'packages/web/README.md',
  'scripts/dev/server.sh', 'scripts/release/public-fixtures.json',
  'scripts/release/export-public.mjs', 'scripts/release/export-public.test.mjs',
])
const directories = [
  'apps/merqa-migrator', 'sample-store', 'db', 'docs/self-hosting', 'docs/api', 'docs/guides', 'docs/theme-development',
  'packages/contracts', 'packages/go/domain', 'packages/go/offline', 'packages/go/platform',
  'packages/go/starter', 'packages/go/themeproto', 'packages/web/checkout', 'packages/web/customer-account',
  'packages/web/errors', 'packages/web/i18n', 'packages/web/starter-styles', 'packages/web/storefront-challenge',
  'packages/web/storefront-ui', 'packaging', 'services/api', 'services/db-migrator', 'services/jobs', 'services/server',
  'services/storefront', 'scripts/ci', 'scripts/db', 'scripts/openapi',
]
const excluded = [
  '.agents', 'AGENTS.md', 'CLAUDE.md', 'Project_W_PRD.md', 'docs/ops', 'docs/audit', 'docs/plan',
  'docs/ai', 'docs/benchmarks', 'docs/brand', 'docs/design', 'docs/product', 'output',
  'skills', 'scripts/bench', 'scripts/deploy', 'scripts/perf', 'scripts/test', 'scripts/themes',
  'scripts/release/test-env', 'scripts/release/test-env.mjs', 'scripts/release/test-env.config.example.json',
  ...closedRoots,
]
const under = (paths, file) => paths.some(path => file === path || file.startsWith(path + '/'))

function checkPath(path) {
  if (under(excluded, path) || !(files.has(path) || under(directories, path)) ||
      /[\\\x00-\x1f]|(?:^|\/)(?:\.\.?|\.git[^/]*|\.env(?:\.[^/]*)?|\.npmrc|id_rsa)(?:\/|$)|\.(?:pem|key|p12)$/i.test(path.replace(/^\.gitignore$/, ''))) {
    throw new Error('forbidden public path: ' + path)
  }
}

// The store ships loopback examples and test vectors for hostile input. Bind
// reviewed false positives to the exact path and ordered matching lines. Never apply
// this inventory to source, binary, private repository or path restrictions.
const reviewed = JSON.parse(readFileSync(new URL('public-fixtures.json', import.meta.url)))
const privateReference = /(?:root@|ssh\s+\S+@)[\w.-]+|docs\/ops\/[\w./-]*|\/(?:home|Users)\/train\/|[\w-]+\/merqa-host\b(?!-)/i

function findings(text) {
  const values = []
  for (const pattern of [secret, internal, privateReference]) {
    for (const match of text.matchAll(new RegExp(pattern.source, 'ig'))) {
      const [value] = match
      if (/^https?:\/\/(?:localhost|127\.0\.0\.1)$/i.test(value)) continue
      const end = text.indexOf('\n', match.index + value.length)
      values.push(text.slice(text.lastIndexOf('\n', match.index) + 1, end === -1 ? undefined : end))
    }
  }
  return values
}

export function checkPublicFile(path, bytes) {
  checkPath(path)
  scanFile(path, bytes)
  const text = path + '\n' + bytes.toString('latin1')
  const matches = findings(text)
  if (matches.length && reviewed[path]?.sha256 !== createHash('sha256').update(JSON.stringify(matches)).digest('hex')) {
    throw new Error('private data in ' + path)
  }
}

// Do not inherit a caller's index, alternates, remotes, hooks, signing or filters.
function git(cwd, args, input) {
  return execFileSync('git', args, {
    cwd, input, maxBuffer: 128 << 20,
    env: { PATH: process.env.PATH, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' },
  })
}

export function exportPublic(source, destination) {
  const root = realpathSync(source)
  const target = join(realpathSync(dirname(resolve(destination))), basename(resolve(destination)))
  if (target === root || (target.startsWith(root + '/') && !target.startsWith(join(root, '.tmp') + '/'))) {
    throw new Error('choose a target outside the source repository or under .tmp/')
  }
  const listing = git(root, ['ls-tree', '-rz', 'HEAD']).toString('utf8').split('\0').filter(Boolean)
  const selected = []
  const replaced = new Set(listing.map(row => templates.get(row.split('\t')[1])).filter(Boolean))
  for (const row of listing) {
    const [meta, path] = row.split(/\t(.*)/s)
    if (under(excluded, path) || (path.startsWith('scripts/dev/') && !files.has(path)) ||
        /^services\/(?:api|db-migrator|jobs|storefront)\/\.env\.example$/.test(path)) continue
    checkPath(path)
    if (replaced.has(path)) continue
    const [mode, type, oid] = meta.split(' ')
    if (type !== 'blob' || !['100644', '100755'].includes(mode)) throw new Error('forbidden link or submodule: ' + path)
    selected.push({ mode, path, oid })
  }
  mkdirSync(target, { mode: 0o700 })
  try {
    // Read selected blobs by immutable object ID, without copying private Git history.
    for (let i = 0; i < selected.length; i += 64) {
      const group = selected.slice(i, i + 64)
      const data = git(root, ['cat-file', '--batch'], group.map(f => f.oid + '\n').join(''))
      let offset = 0
      for (const { oid, mode, path } of group) {
        const end = data.indexOf(10, offset)
        const [id, type, length] = data.toString('ascii', offset, end).split(' ')
        if (id !== oid || type !== 'blob' || !/^\d+$/.test(length)) throw new Error('invalid blob ' + path)
        const bytes = data.subarray(end + 1, end + 1 + Number(length))
        offset = end + 2 + Number(length)
        checkPublicFile(path, bytes)
        const output = templates.get(path) ?? path
        const content = publicContent(output, bytes)
        if (content !== bytes) checkPublicFile(path, content)
        mkdirSync(join(target, dirname(output)), { recursive: true })
        writeFileSync(join(target, output), content, { mode: parseInt(mode, 8), flag: 'wx' })
      }
    }
    git(target, ['init', '-q', '--template=', '-b', 'main'])
    git(target, ['add', '-f', '--', '.'])
    git(target, ['-c', 'user.name=Merqa', '-c', 'user.email=release@merqa.invalid', 'commit', '-qm', 'Initial public source'])
    checkCleanRoom(target)
  } catch (error) {
    rmSync(target, { recursive: true, force: true })
    throw error
  }
}

if (import.meta.main) {
  if (process.argv.length !== 3) throw new Error('expected a new local export directory')
  exportPublic(process.cwd(), process.argv[2])
  console.log('Local export ready for independent review.')
}
