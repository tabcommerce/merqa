// Reuse of plan gate passes (docs/plan/2026-11-28-plan-gate-reuse.md). When
// several plans are closed on the same source, verify-plan --run runs each gate
// once and later plans reuse the stored pass.
//
// The key is the gate id, its command and a digest of what the gate can read,
// tracked source by working-tree content (untracked source blocks reuse);
// installed dependencies, libraries linked from outside the repository, the
// Node version and verify-cache's build environment. Added here: the Go
// version, the environment variables the gate scripts read, and for gates that
// diff against `git merge-base HEAD main` the file tree at that merge base.
// Left out are only files that record runs and change no behaviour (METADATA).
//
// Only passes are stored, and only when the key did not change while the gate
// ran. A pass is reused while younger than its gate's limit.
import { spawnSync } from 'node:child_process'
import { createHash, createHmac, randomBytes } from 'node:crypto'
import { existsSync, linkSync, lstatSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { homedir } from 'node:os'
import { join } from 'node:path'

import { buildContext, directoryDigest, fingerprintEnvironment, readInputs, v2Runtime } from './verify-cache.mjs'

export const NO_REUSE_ENV = 'PLAN_GATES_NO_REUSE'

export function reuseOptions(entry, noReuse) {
  return {
    enabled: !noReuse && !['1', 'true'].includes(process.env[NO_REUSE_ENV]),
    invocation: ['node', `scripts/ci/${entry}.mjs`, ...process.argv.slice(2)],
  }
}

// A gate without a policy of its own may depend on state the key cannot see; its reuse is bounded at 12 hours.
export const DEMO_GATE_MAX_AGE_HOURS = 12
// Local-class gates exercise reproducible inputs; the bound is for tests that read
// the clock and for machine state outside the key (embedded PostgreSQL
// binaries, Go module cache).
export const LOCAL_GATE_MAX_AGE_HOURS = 7 * 24

// diff_base: the gate diffs the tree against `git merge-base HEAD main`.
// recheck: a command rerun when the pass is reused, for a step of the gate
// that reads plan files.
export const GATE_REUSE_POLICY = {
  'repo-fast': { max_age_hours: LOCAL_GATE_MAX_AGE_HOURS, recheck: ['node', 'scripts/ci/verify-plans.mjs'] },
  'plan-harness': { max_age_hours: LOCAL_GATE_MAX_AGE_HOURS },
  openapi: { max_age_hours: LOCAL_GATE_MAX_AGE_HOURS },
}
// A gate registered later without a policy gets the short bound and a merge-base key.
export const DEFAULT_GATE_REUSE_POLICY = { max_age_hours: DEMO_GATE_MAX_AGE_HOURS, diff_base: 'main' }

export function gateReusePolicy(gateId) {
  return GATE_REUSE_POLICY[gateId] ?? DEFAULT_GATE_REUSE_POLICY
}

// Files that record runs and change no behaviour:
// - docs/plan/**: plans and their evidence, rewritten by every closure. The
//   plan-sensitive step (verify-plans) reruns on reuse.
export function isReuseMetadata(path) {
  return path.startsWith('docs/plan/')
}

// Environment variables the gate scripts and their tests read.
function gateEnvironment(name) {
  if (name === NO_REUSE_ENV) return false
  return /^(PW_|PROJECTW_|STRIPE_|WOO_|WP_|MERQA_|VITE_|GO|DOCKER_|COMPOSER_|CGO_|PG|LC_|PHP_|GIT_|PYTHON|XDG_|PNPM_)/.test(name) || ['PATH', 'HOME', 'TMPDIR', 'BASH_ENV', 'LANG', 'TZ', 'NODE_ENV', 'NODE_OPTIONS', 'CI'].includes(name)
}

const sha = (...parts) => parts.reduce((hash, part) => hash.update(part).update('\0'), createHash('sha256')).digest('hex')

function capture(root, command, args, env) {
  const result = spawnSync(command, args, { cwd: root, encoding: 'utf8', env, maxBuffer: 256 << 20, stdio: ['ignore', 'pipe', 'ignore'] })
  return result.status === 0 ? result.stdout : ''
}

// readGateInputs reads once what the keys of a run are made from.
export function readGateInputs(root, env = process.env) {
  const inputs = readInputs(root, env, { trackedOnly: true })
  // Gate selection still sees new sources. Never use or issue a receipt for
  // untracked code: it isn't in the tracked-source fingerprint.
  let cacheable = !inputs.untracked.some(path => !isReuseMetadata(path))
  const entries = [...inputs.files]
    .filter(([path]) => !isReuseMetadata(path))
    .map(([path, { digest, tracked }]) => {
      const stat = lstatSync(join(root, path))
      if (!stat.isFile()) cacheable = false // link target may be outside the key
      return [path, digest, tracked, stat.mode]
    }).sort()
  const source = sha(JSON.stringify(entries))
  // Only remove audited independent inputs. Unknown inputs invalidate every gate.
  const excluding = ignore => sha(JSON.stringify(entries.filter(([path]) => !ignore(path))))
  const sources = {
    openapi: excluding(v2Runtime), // errorcatalog also scans v1 PHP
    // The registry self-test enumerates *paths*, even ones whose content it doesn't read.
    'plan-harness': sha(excluding(v2Runtime), JSON.stringify([...inputs.files.keys()].sort())),
  }
  // Migration prerequisites may require a particular plan path to exist. Only an
  // enrolled contract's metadata is covered by the verify-plans recheck.
  sources['repo-fast'] = sha(source, JSON.stringify([...inputs.files].filter(([path]) => isReuseMetadata(path) &&
    !/^docs\/plan\/evidence\/.+-verification\.json$/.test(path)).map(([path, { digest, tracked }]) => [path,
      path.startsWith('docs/plan/') && path.endsWith('.md') && /^```json[ \t]+plan-contract\s*$/m.test(readFileSync(join(root,path),'utf8')) ? 'enrollment' : digest, tracked]).sort()))
  const directory = path => existsSync(join(root, path)) ? directoryDigest(join(root, path)) : 'missing'
  // Installed tools are external inputs, not sources.
  sources['repo-fast'] = sha(sources['repo-fast'], directory('apps/bridge/v2/tools/vendor'))
  const index = capture(root, 'git', ['ls-files', '--stage', '-z']).split('\0').filter(row => row && !isReuseMetadata(row.slice(row.indexOf('\t') + 1)))
  sources['repo-fast'] = sha(sources['repo-fast'], JSON.stringify(index),
    capture(root, 'git', ['config', '--null', '--get-regexp', '^core\\.(filemode|ignorecase|quotepath)$']),
    ...[['bash', '--version'], ['python3', '--version'], ['tar', '--version'], ['flock', '--version'], ['git', '--version']].map(([cmd,arg]) => capture(root, cmd, [arg])))
  const environment = JSON.stringify(Object.entries(fingerprintEnvironment(root, env)).filter(([name]) => gateEnvironment(name)).sort())
  const goVersion = capture(root, 'go', ['env', 'GOVERSION'], { ...process.env, ...env }).trim()
  let build
  try { build = buildContext(root, env) } catch { /* an unidentified build cannot be reused */ }
  sources['repo-fast'] = sha(sources['repo-fast'], build ?? '')
  const php = capture(root, 'php', ['-r', 'echo serialize([PHP_VERSION, get_loaded_extensions(), ini_get_all(null, false)]);'])
  const pnpm = capture(root, 'pnpm', ['--version'])
  const testDB = join(root, 'tmp/pgtest/dsn')
  const common = sha(inputs.common, environment, goVersion, process.platform, process.arch, php, pnpm)
  const database = existsSync(testDB) ? sha(readFileSync(testDB)) : 'missing'
  const diffBases = {}
  for (const ref of new Set(Object.values(GATE_REUSE_POLICY).concat(DEFAULT_GATE_REUSE_POLICY).map((policy) => policy.diff_base).filter(Boolean))) {
    const base = capture(root, 'git', ['merge-base', 'HEAD', ref]).trim()
    // The merge-base commit moves when plan files are committed on main; its
    // files do not. Key on the tree without metadata.
    const entries = base ? capture(root, 'git', ['ls-tree', '-r', '-z', '--full-tree', base]).split('\0').filter((entry) => {
      const path = entry.slice(entry.indexOf('\t') + 1)
      return entry && !isReuseMetadata(path)
    }) : ['<no merge base>']
    diffBases[ref] = base && entries.length ? sha(...entries) : ''
  }
  cacheable &&= !!(goVersion && php && pnpm)
  const cacheableFor = gate => cacheable && !(gate === 'plan-harness' && inputs.untracked.length) &&
    !(gate === 'repo-fast' && (!build || inputs.untracked.some(path => !/^docs\/plan\/evidence\/.+-verification\.json$/.test(path))))
  return { source, sources, common, database, diffBases, cacheableFor }
}

export function gateReuseKey(inputs, gateId, command, target = '') {
  const policy = gateReusePolicy(gateId)
  const diffBase = policy.diff_base ? inputs.diffBases[policy.diff_base] ?? '' : ''
  // repo-fast starts and validates its own worktree PostgreSQL. Explicit
  // overrides are already fingerprinted in the inherited environment.
  const database = gateId === 'repo-fast' ? '' : inputs.database ?? ''
  return `sha256:${sha('plan-gate-v2', gateId, JSON.stringify(command), inputs.common, inputs.sources?.[gateId] ?? inputs.source, database, diffBase, target)}`
}

// Every gate reads only this checkout: there is no outside target whose generation a pass depends on.
// The value stays part of the receipt key so receipts stored before remain addressable.
export function gateTarget() {
  return ''
}

function gateStoreID(root) {
  const gitDir = capture(root, 'git', ['rev-parse', '--path-format=absolute', '--git-common-dir']).trim()
  if (!gitDir) throw new Error('gate receipt store needs a Git worktree')
  return sha(gitDir)
}

function cacheFor(id) {
  return join(process.env.XDG_CACHE_HOME || join(homedir(), '.cache'), 'merqa', 'plan-gates', id)
}

export function gateCacheDirectory(root) {
  return cacheFor(gateStoreID(root))
}

// Linked worktrees of one local repository share receipts and a signing key.
// Copied JSON receipts from other repositories cannot authorize reuse.
export function openGateStore(root) {
  const id = gateStoreID(root)
  const dir = cacheFor(id)
  const state = join(process.env.XDG_STATE_HOME || join(homedir(), '.local', 'state'), 'merqa', 'plan-gates')
  const secretPath = join(state, `${id}.key`)
  const file = (key) => join(dir, `${key.replace(/^sha256:/, '')}.json`)
  const sign = record => createHmac('sha256', readFileSync(secretPath)).update(JSON.stringify(record)).digest('hex')
  return {
    read(key) {
      try {
        const { signature, ...record } = JSON.parse(readFileSync(file(key), 'utf8'))
        return signature === sign(record) ? record : undefined
      } catch {
        return undefined
      }
    },
    invalidate(key) { rmSync(file(key), { force: true }) },
    invalidateGate(id) {
      for (const name of existsSync(dir) ? readdirSync(dir) : []) {
        if (!/^[a-f0-9]{64}\.json$/.test(name)) continue
        const key = `sha256:${name.slice(0, -5)}`
        if (this.read(key)?.gate === id) this.invalidate(key)
      }
    },
    store(key, record) {
      mkdirSync(dir, { recursive: true, mode: 0o700 })
      mkdirSync(state, { recursive: true, mode: 0o700 })
      if (!existsSync(secretPath)) {
        const candidate = `${secretPath}.${process.pid}.tmp`
        writeFileSync(candidate, randomBytes(32), { mode: 0o600, flag: 'wx' })
        try { linkSync(candidate, secretPath) }
        catch (error) { if (error.code !== 'EEXIST') throw error }
        finally { rmSync(candidate) }
      }
      const temporary = `${file(key)}.${process.pid}.tmp`
      writeFileSync(temporary, `${JSON.stringify({ ...record, signature: sign(record) }, null, 2)}\n`)
      renameSync(temporary, file(key))
    },
  }
}

// findReusablePass returns { record } for a valid, fresh stored pass, or
// { reason } why the gate runs.
export function findReusablePass(store, key, { gateId, command, now = Date.now() }) {
  const record = store.read(key)
  if (!record) return { reason: 'no stored pass' }
  const completed = Date.parse(record.completed_at)
  const valid = record.schema_version === 2 && record.exit_code === 0 && record.status === 'passed' && record.key === key && record.gate === gateId &&
    JSON.stringify(record.command) === JSON.stringify(command) && Number.isFinite(completed) &&
    typeof record.plan === 'string' && typeof record.started_at === 'string'
  if (!valid) return { reason: 'stored pass is unreadable' }
  const ageHours = (now - completed) / 3600_000
  if (ageHours < 0) return { reason: 'stored pass is dated in the future' }
  const limit = gateReusePolicy(gateId).max_age_hours
  if (ageHours > limit) return { reason: `stored pass expired: ${ageHours.toFixed(1)} h old, limit ${limit} h` }
  return { record, age_hours: ageHours }
}
