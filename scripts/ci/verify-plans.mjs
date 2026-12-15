import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { collectPlanChangeSets, collectRepositoryFiles, committedPlanSource, discoverPlanContracts, inspectPlanPolicies, matchGlob, normalizePath, parseExecutionStatus, parsePlanContract, verifyPlanContracts } from './plan-harness-lib.mjs'
import { openGateStore } from './plan-gate-reuse.mjs'
import { fileDigest } from './verify-cache.mjs'

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const verifier = resolve(repoRoot, 'scripts/ci/verify-plan.mjs')
const plans = discoverPlanContracts(repoRoot)
const git = (...args) => execFileSync('git', args, { cwd: repoRoot, maxBuffer: 32 << 20 }).toString()
const sha = (...parts) => parts.reduce((h, p) => h.update(p).update('\0'), createHash('sha256')).digest('hex')
// Check upstream metadata even when all enrollment receipts are reusable.
const { failures: policyFailures, exemptions, editedPlans } = inspectPlanPolicies(repoRoot, plans, { repositoryWide: true })
if (policyFailures.length > 0) {
  for (const message of policyFailures) console.error(`Plan Harness: ${message}`)
  process.exit(1)
}
// Only clean committed enrollments are validated against immutable source
// snapshots. Dirty/untracked plans (and their tests) always use the verifier.
const store = openGateStore(repoRoot)
function snapshot() {
  const shallow = git('rev-parse', '--git-path', 'shallow').trim()
  const harness = sha(process.version, existsSync(shallow) ? readFileSync(shallow) : '', git('for-each-ref', 'refs/replace'),
    ...['verify-plans', 'verify-plan', 'plan-harness-lib', 'plan-gate-reuse', 'verify-cache'].map(name => readFileSync(resolve(repoRoot, `scripts/ci/${name}.mjs`))),
    readFileSync(resolve(repoRoot, 'packages/contracts/verification/plan-gates.json')))
  // Memoize path history lookups at an immutable tip. The tip itself is not
  // a plan input: only the enrollment revision returned by git log is.
  const head = git('rev-parse', 'HEAD').trim()
  const historyKey = 'sha256:' + sha('enrollment-history', harness, head)
  const history = store.read(historyKey)
  const sources = history?.key === historyKey ? history.sources : {}
  let newSources = false
  const paths = collectRepositoryFiles(repoRoot), files = new Set(paths)
  const digests = new Map(), patterns = new Map()
  const digest = path => {
    if (!digests.has(path)) digests.set(path, fileDigest(resolve(repoRoot, path)))
    return digests.get(path)
  }
  const scopeDigest = pattern => {
    if (!patterns.has(pattern)) {
      const prefix = pattern.split(/[?*]/, 1)[0]
      const matches = prefix === pattern ? (files.has(pattern) ? [pattern] : []) : paths.filter(p => p.startsWith(prefix) && matchGlob(p, pattern))
      patterns.set(pattern, sha(JSON.stringify(matches.map(p => [p, digest(p)]))))
    }
    return patterns.get(pattern)
  }
  const tracked = new Set(git('ls-files', '-z', '--', 'docs/plan').split('\0'))
  const dirty = new Set(git('status', '--porcelain=v1', '-z', '--no-renames', '--untracked-files=all', '--', 'docs/plan').split('\0').map(s => s.slice(3)))
  const pins = new Map()
  const bases = new Map()
  for (const plan of plans) {
    if (dirty.has(plan) || !tracked.has(plan)) continue
    const text = readFileSync(resolve(repoRoot, plan))
    const c = parsePlanContract(text.toString())
    const evidence = c.evidence_path
    if (!/^docs\/plan\/[\w./-]+\.json$/.test(evidence) || evidence.split('/').includes('..') || dirty.has(evidence)) continue
    if (!tracked.has(evidence) && (existsSync(resolve(repoRoot, evidence)) || /\*\*Execution Status:\*\*\s*completed\b/.test(text))) continue
    const status = parseExecutionStatus(text.toString())
    if (!sources[plan]) {
      sources[plan] = committedPlanSource(repoRoot, plan, evidence, status, head)
      newSources = true
    }
    const source = sources[plan]
    if (!source) continue
    const evidenceText = tracked.has(evidence) ? readFileSync(resolve(repoRoot, evidence), 'utf8') : ''
    const base = (evidenceText && JSON.parse(evidenceText).base_commit) || c.base_ref
    let range = base
    if (/^[0-9a-f]{40}$/.test(base)) {
      bases.set(plan, base)
    } else {
      // A symbolic base is an input only through what the verifier observes:
      // the changed paths (including out-of-scope changes) and landing ancestry.
      const delta = collectPlanChangeSets(repoRoot, { contract: c, baseCommit: base, sourceRef: source,
        frozenLanded: c.evidence_binding === 'landed_tree', metadataPaths: [plan, evidence] })
      if (delta.failures.length) continue
      range = JSON.stringify(status === 'idle' ? delta.scopedChangedFiles : [delta.allChangedFiles, delta.landedChangedFiles])
    }
    const tests = (c.acceptance_cases ?? []).flatMap(item => (item.tests ?? []).map(test => test.file))
    const inputs = [...new Set([...c.scope_paths, ...tests].map(normalizePath))].map(scopeDigest)
    const exemption = exemptions[plan] ?? ''
    const edited = (exemption || status === 'completed') && editedPlans.has(plan) ? 'edited' : ''
    pins.set(plan, 'sha256:' + sha('enrolled-plan', harness, plan, text, evidenceText, source, range, exemption, edited, ...inputs))
  }
  // An immutable base need not be reachable from HEAD. Do not reuse its
  // historical verdict if Git has since pruned the object.
  if (bases.size) {
    const output = execFileSync('git', ['cat-file', '--batch-check'], { cwd: repoRoot, encoding: 'utf8', input: [...new Set(bases.values())].join('\n') + '\n' })
    const present = new Set([...output.matchAll(/^([a-f0-9]{40}) commit /gm)].map(m => m[1]))
    for (const [plan, base] of bases) if (!present.has(base)) pins.delete(plan)
  }
  if (newSources) store.store(historyKey, { key: historyKey, sources })
  return pins
}
const before = snapshot()
const pending = plans.filter(plan => process.argv.includes('--force') || !before.has(plan) || store.read(before.get(plan))?.key !== before.get(plan))
for (const plan of pending) if (before.has(plan)) store.invalidate(before.get(plan))
const { failures, diagnostics } = await verifyPlanContracts(repoRoot, pending, verifier)

if (pending.some(plan => before.has(plan) && !failures.includes(plan))) {
  const after = snapshot()
  for (const plan of pending) {
    const key = before.get(plan)
    if (key && !failures.includes(plan) && after.get(plan) === key) store.store(key, { key, plan })
  }
}
if (failures.length > 0) {
  process.stderr.write(diagnostics)
  console.error(`Plan Harness: enrolled plan validation failed: ${failures.join(', ')}`)
  process.exit(1)
}

console.log(`Plan Harness: validated ${plans.length} enrolled plan contract${plans.length === 1 ? '' : 's'} (${plans.length - pending.length} unchanged enrollment inputs)`)
