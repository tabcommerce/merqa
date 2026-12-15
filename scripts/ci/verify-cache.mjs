// Remembers which steps of pnpm verify passed, by a digest of everything the
// step can read. A step whose digest has a stored pass is not run again.
//
// A key that leaves out something a step reads makes verify skip a step it
// should have run, so the inputs are drawn wide:
// - a step that reads the whole tree (treeKey) depends on every file git does
//   not ignore, on which of them are tracked, and with history on the commit;
// - a web package's test or build (packageKey) depends on its own files and on
//   every file outside the app packages (shared web packages, embedded bundles
//   beside Go code, contracts, docs, scripts), except the kinds no web step
//   reads: Go sources and modules, migrations, plans;
// - every key depends on the installed dependencies, on libraries linked from
//   outside the repository (their sources and their ignored build output), on
//   the Node version and on the environment variables builds read.
// Only passes are stored. Nothing is restored: verify needs a step's verdict,
// not its output.
//
// ponytail: stored passes are never pruned (one small file each); delete
// node_modules/.cache/verify at any time. A test that depends on the date or
// on a service outside these inputs is not rerun until its inputs change;
// pnpm verify --force runs everything.
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { basename, delimiter, join, relative, resolve } from 'node:path'

const sha = (...parts) => parts.reduce((hash, part) => hash.update(part).update('\0'), createHash('sha256')).digest('hex')

// The web checkout checks v1 provider sentences, not the separate v2 plugin.
export const v2Runtime = path => /^apps\/bridge\/v2\/(?:includes\/\w+\.php|merqa-bridge-v2\.php)$/.test(path)
// What a web step outside its own package never reads.
const NOT_WEB = (path) => path.endsWith('.go') || ['go.mod', 'go.sum', 'go.work', 'go.work.sum'].includes(basename(path)) ||
  path.startsWith('db/') || path.startsWith('docs/plan/') || v2Runtime(path)
// Environment that changes what a build or test does.
const ENVIRONMENT = (name) => name.startsWith('VITE_') || ['NODE_ENV', 'NODE_OPTIONS', 'CI', 'GOFLAGS'].includes(name)

// Offline gates get build tools and the disposable test database, not site
// selectors, provider credentials or opt-ins for live Go/browser fixtures.
export function offlineEnvironment(env) {
  return Object.fromEntries(Object.entries(env).filter(([k]) =>
    /^(GO|CGO_|LC_|XDG_|VITE_|PNPM_|GIT_CONFIG_|PYTHON)/.test(k) ||
    ['CC','CXX','PATH','HOME','TMPDIR','USER','LOGNAME','LANG','TZ','CI','NODE_ENV','NODE_OPTIONS','PROJECTW_TEST_DSN','PLAN_GATES_NO_REUSE','PW_VERIFY_GO_P','PW_VERIFY_WEB_CONCURRENCY','PW_TESTDB_TMPFS','MERQA_ARTIFACTS_DIR'].includes(k)))
}

// pnpm prepends the current worktree's bin directory, even when it is absent.
export function fingerprintEnvironment(root, env) {
  const localBin = join(resolve(root), 'node_modules/.bin')
  if (!env.PATH?.split(delimiter).includes(localBin)) return env
  const localTools = existsSync(localBin) ? directoryDigest(localBin) : 'missing'
  return { ...env, PATH: env.PATH.split(delimiter).map(path => path === localBin ? `workspace-bin=${localTools}` : path).join(delimiter) }
}

// Part of the repo-fast receipt. go env also resolves persisted go env -w
// settings, not just inherited variables.
export function buildContext(root, env) {
  const effective = { ...env, GOFLAGS: env.GOFLAGS || '-trimpath' }
  const config = JSON.parse(execFileSync('go', ['env', '-json'], { cwd: root, env: effective, stdio: ['ignore','pipe','ignore'] }))
  if (!effective.GOWORK && config.GOWORK === join(realpathSync(root), 'go.work')) config.GOWORK = 'workspace:go.work'
  delete config.GOGCCFLAGS // contains a fresh temporary build directory
  return sha(JSON.stringify(config), JSON.stringify(Object.entries(fingerprintEnvironment(root, offlineEnvironment(effective))).filter(([k]) => k !== 'PLAN_GATES_NO_REUSE').sort()))
}

export function fileDigest(path) {
  const stat = lstatSync(path, { throwIfNoEntry: false })
  if (!stat || stat.isDirectory()) return null
  return stat.isSymbolicLink() ? sha('link', readlinkSync(path)) : sha('file', String(stat.mode & 0o111), readFileSync(path))
}

// directoryDigest covers every file under dir except dependencies and git's own.
export function directoryDigest(dir) {
  const entries = []
  const walk = (at) => {
    for (const entry of readdirSync(at, { withFileTypes: true })) {
      if (entry.name === 'node_modules' || entry.name === '.git') continue
      const path = join(at, entry.name)
      if (entry.isDirectory()) walk(path)
      else entries.push([relative(dir, path), fileDigest(path)])
    }
  }
  walk(dir)
  const installed = join(dir, 'node_modules/.pnpm/lock.yaml')
  return sha(JSON.stringify(entries.sort()), existsSync(installed) ? readFileSync(installed) : '')
}

export function workspacePackages(root) {
  const dirs = []
  for (const [, pattern] of readFileSync(join(root, 'pnpm-workspace.yaml'), 'utf8').matchAll(/^\s*-\s*["']?([^"'\s]+)["']?\s*$/gm)) {
    if (!pattern.endsWith('/*')) dirs.push(pattern)
    else {
      const parent = pattern.slice(0, -2)
      for (const entry of readdirSync(join(root, parent), { withFileTypes: true })) if (entry.isDirectory()) dirs.push(`${parent}/${entry.name}`)
    }
  }
  return dirs.filter((dir) => existsSync(join(root, dir, 'package.json'))).sort().map((dir) => {
    const manifest = JSON.parse(readFileSync(join(root, dir, 'package.json'), 'utf8'))
    return { name: manifest.name, dir, scripts: manifest.scripts ?? {}, manifest }
  })
}

// readInputs reads once what every key of a run is made from.
export function readInputs(root, env = process.env, { trackedOnly = false } = {}) {
  root = realpathSync(root)
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8', maxBuffer: 256 << 20, stdio: ['ignore', 'pipe', 'ignore'] })
  const files = new Map()
  const untracked = []
  for (const [tracked, args] of [[true, ['--cached']], [false, ['--others', '--exclude-standard']]]) {
    for (const path of git('ls-files', '-z', ...args).split('\0')) {
      if (!tracked && trackedOnly) { if (path) untracked.push(path); continue }
      const digest = path && fileDigest(join(root, path))
      if (digest) files.set(path, { digest, tracked })
    }
  }
  let head = ''
  try { head = git('rev-parse', 'HEAD').trim() } catch { /* no commit yet */ }

  const packages = workspacePackages(root)
  const linked = new Set()
  for (const { dir, manifest } of packages) {
    for (const group of [manifest.dependencies, manifest.devDependencies, manifest.peerDependencies]) {
      for (const target of Object.values(group ?? {})) {
        if (!target.startsWith('link:')) continue
        const path = resolve(root, dir, target.slice('link:'.length))
        if (relative(root, path).startsWith('..') && existsSync(path)) linked.add(realpathSync(path))
      }
    }
  }
  const installed = join(root, 'node_modules/.pnpm/lock.yaml')
  const common = sha(
    process.version,
    JSON.stringify(Object.entries(env).filter(([name]) => ENVIRONMENT(name)).sort()),
    existsSync(installed) ? readFileSync(installed) : '',
    ...[...linked].sort().map(directoryDigest),
  )
  return { files, head, packages, common, untracked }
}

// Local, synthetic harness tests start Git, Go, shell, PHP and Python workers.
// Unlike a web build they also inspect the index and fixture inputs under
// ignored directories. This key is NOT for the DB or PHPStan preflight.
// Never persist or print raw configuration or environment values.
export function fixtureContext(root, env = process.env) {
  const run = (command, args) => execFileSync(command, args, { cwd: root, env, stdio: ['ignore', 'pipe', 'ignore'], maxBuffer: 64 << 20 })
  const dirs = ['apps/bridge/v2/tools/vendor']
  return sha('repo-fixtures', JSON.stringify(Object.entries(env).sort()),
    run('git', ['version']), run('git', ['config', '--null', '--list']), run('git', ['show-ref', '--head']), run('git', ['ls-files', '-z', '--stage']),
    run('go', ['env', '-json', 'GOVERSION', 'GOOS', 'GOARCH', 'GOFLAGS', 'GOTOOLCHAIN']),
    run('bash', ['--version']), run('python3', ['--version']), run('tar', ['--version']), run('flock', ['--version']),
    run('php', ['-r', 'echo serialize([PHP_VERSION, get_loaded_extensions(), ini_get_all(null, false)]);']),
    ...dirs.map(dir => existsSync(join(root, dir)) ? directoryDigest(join(root, dir)) : 'missing'))
}

// treeKey is for a step that may read any file of the repository; with
// history, also what is committed.
export function treeKey(inputs, command, { history = false } = {}) {
  return sha('tree', command, inputs.common, history ? inputs.head : '',
    JSON.stringify([...inputs.files].map(([path, { digest, tracked }]) => [path, digest, tracked]).sort()))
}

// packageKey is for a script of one workspace package.
export function packageKey(inputs, name, script) {
  const pkg = inputs.packages.find((candidate) => candidate.name === name)
  if (!pkg) throw new Error(`verify-cache: no workspace package ${name}`)
  const within = (path, dir) => path.startsWith(`${dir}/`)
  // Shared web packages live under packages/; an app never reads another app.
  const otherApps = inputs.packages.filter((other) => other !== pkg && !other.dir.startsWith('packages/')).map((other) => other.dir)
  const entries = []
  for (const [path, { digest }] of inputs.files) {
    if (within(path, pkg.dir) || (!otherApps.some((dir) => within(path, dir)) && !NOT_WEB(path))) entries.push([path, digest])
  }
  return sha('package', name, script, inputs.common, JSON.stringify(entries.sort()))
}

// openCache stores passes as files named by key under dir.
export function openCache(dir, { force = false } = {}) {
  return {
    has: (key) => !force && existsSync(join(dir, key)),
    invalidate: (key) => rmSync(join(dir, key), { force: true }),
    store(key, label) {
      mkdirSync(dir, { recursive: true })
      writeFileSync(join(dir, key), `${new Date().toISOString()} ${label}\n`)
    },
  }
}
