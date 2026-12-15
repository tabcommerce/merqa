import './plan-gate-reuse.test.mjs'
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { copyFileSync, existsSync, mkdtempSync, mkdirSync, readdirSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import test from 'node:test'

import {
  classifyChangedFiles,
  collectChangedFiles,
  collectRepositoryFiles,
  completionSourceRef,
  discoverPlanContracts,
  fingerprintFiles,
  inspectAcceptanceTests,
  loadPlanGateRegistry,
  parseExecutionStatus,
  parsePlanContract,
  runGates,
  selectApplicableGates,
  verifyPlanContracts,
  validatePlan,
  validateRegistry,
} from './plan-harness-lib.mjs'
import { gateCacheDirectory, gateReuseKey, openGateStore, readGateInputs } from './plan-gate-reuse.mjs'

const repoRoot = join(import.meta.dirname, '../..')
// Historical-plan fixtures retain the matrix declaration in force when their evidence was collected.
const historicalSites = ['s1','s2','s3','s4','min','demo','min2','min3','min4','demo2','demo3','demo4']

test('multi-gate scheduling overlaps local gates and queues unknown gates as barriers', async (t) => {
  const output = t.mock.method(console, 'log', () => {})
  const root = mkdtempSync(join(tmpdir(), 'projectw-scheduler-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const ids = ['repo-fast', 'plan-harness', 'openapi', 'new-gate', 'other-gate']
  const first = ids.slice(0, 3)
  const gates = Object.fromEntries(ids.map(id => [id, { command: [process.execPath, '-e', `
    const fs = require('node:fs'), start = Date.now();
    console.log('private stdout for ${id}'); console.error('private stderr for ${id}');
    const finish = () => fs.writeFileSync('${id}.json', JSON.stringify([start, Date.now()]));
    const peers = ${JSON.stringify(first)};
    if (peers.includes('${id}')) {
      const timeout = setTimeout(() => process.exit(9), 10000);
      // A peer can write its marker before macOS starts delivering watch events.
      const poll = setInterval(check, 25);
      fs.writeFileSync('${id}.ready', ''); check();
      function check() { if (peers.every(p => fs.existsSync(p + '.ready'))) { clearInterval(poll); clearTimeout(timeout); setImmediate(finish) } }
    } else finish()`] }]))
  const results = await runGates(root, ids, { gates })
  assert.ok(statSync(join(root, 'tmp')).mode & 0o001, 'an embedded PG that drops root must be able to traverse a fresh tmp')
  assert.equal(statSync(join(root, 'tmp/plan-gates')).mode & 0o777, 0o700, 'gate logs remain private')
  for (const id of ids) assert.equal(results[id].status, 'passed', id)
  const spans = Object.fromEntries(ids.map(id => [id, JSON.parse(readFileSync(join(root, id + '.json')))]))
  assert.ok(Math.max(...first.map(id => spans[id][0])) <= Math.min(...first.map(id => spans[id][1])), 'the three local gates meet at the rendezvous')
  for (const [earlier, later] of [...first.map(id => [id, 'new-gate']), ['new-gate', 'other-gate']]) {
    assert.ok(spans[earlier][1] <= spans[later][0], `${earlier} finishes before ${later}`)
  }
  const lines = output.mock.calls.map(call => call.arguments[0])
  assert.doesNotMatch(lines.join('\n'), /private std(out|err)/)
  for (const id of ids) {
    const path = lines.find(line => line.startsWith(`Plan gate ${id}: scheduled`)).match(/; log: (.+)$/)[1]
    const data = readFileSync(path, 'utf8')
    assert.equal(statSync(path).mode & 0o777, 0o600)
    assert.deepEqual(data.split('\n').filter(line => line.startsWith('private')), [`private stdout for ${id}`, `private stderr for ${id}`])
  }
  await assert.rejects(async () => runGates(root, ['unregistered'], { gates }), /unregistered gate unregistered/)
})

test('a registry may keep the site names of a gate from before the single-store pivot', () => {
  const registry = loadPlanGateRegistry(repoRoot)
  assert.deepEqual(validateRegistry(registry), [])
  for (const gate of Object.values(registry.gates)) assert.equal(gate.sites, undefined)
  registry.gates.openapi.sites = ['s1', 'demo']
  assert.deepEqual(validateRegistry(registry), [])
  registry.gates.openapi.sites = ['s1', 's1']
  assert.match(validateRegistry(registry).join('\n'), /openapi sites must be distinct names/)
})

test('a failing gate drains an active peer, does not start a queued barrier, and fails the CLI', (t) => {
  const f = createReuseFixture(t)
  const reg = loadPlanGateRegistry(f.root)
  for (const [id, source] of Object.entries({
    'plan-harness': `const net = require('node:net'); const server = net.createServer(c => {
      c.end('ready'); server.close(); setTimeout(() => require('node:fs').writeFileSync('tmp/restored', ''), 150)
    }); server.listen('tmp/peer.sock', () => require('node:fs').writeFileSync('tmp/listening', ''))`,
    openapi: `const fs = require('node:fs'); const poll = setInterval(check, 25); check();
      function check() { if (!fs.existsSync('tmp/listening')) return; clearInterval(poll);
        require('node:net').connect('tmp/peer.sock').once('data', () => process.exit(7)) }`,
    'z-unknown': `require('node:fs').writeFileSync('tmp/queued', '')`,
  })) reg.gates[id] = { command: [process.execPath, '-e', source], evidence_paths: ['tests/**'] }
  reg.always_gates = ['plan-harness', 'openapi', 'z-unknown']
  reg.change_classes.source.gates = []
  f.write('packages/contracts/verification/plan-gates.json', JSON.stringify(reg))
  const run = spawnSync(process.execPath, ['scripts/ci/verify-change.mjs', '--run', '--base', 'HEAD'], { cwd: f.root, encoding: 'utf8', timeout: 30000 })
  assert.equal(run.status, 1, run.stderr)
  assert.match(run.stderr, /verification gate failed: openapi/)
  assert.match(run.stdout, /openapi: failed \(exit 7\)/)
  assert.match(run.stdout, /z-unknown: not started/)
  const skipped = run.stdout.match(/z-unknown: not started[^\n]*; log: (.+)/)?.[1]
  assert.ok(skipped && existsSync(skipped), 'the queued gate has a distinct not-started log')
  assert.ok(existsSync(join(f.root, 'tmp/restored')), 'active worker must finish its restore')
  assert.ok(!existsSync(join(f.root, 'tmp/queued')))
})

test('concurrent forced runs cannot resurrect a receipt after the later run fails', async t => {
  const f = createReuseFixture(t)
  const reg = loadPlanGateRegistry(f.root)
  f.write('tests/gate.mjs', `import { mkdirSync } from 'node:fs';
    try { mkdirSync('tmp/first') } catch(e) { if (e.code === 'EEXIST') process.exit(7); throw e }
    await new Promise(resolve => setTimeout(resolve, 250))`)
  const logPaths = []
  const run = async () => (await runGates(f.root, ['fixture-demo'], reg, { origin: 'test', enabled: false, log(line) {
    if (line.includes(': scheduled')) logPaths.push(line.split('; log: ')[1])
  } }))['fixture-demo']
  const pair = await Promise.all([run(), run()])
  assert.deepEqual(pair.map(result => result.exit_code).sort(), [0, 7])
  assert.deepEqual(f.stored(), [])
  assert.equal(new Set(logPaths).size, 2, 'concurrent invocations cannot overwrite each other’s logs')
  for (const path of logPaths) assert.ok(existsSync(path))
})

const registry = {
  schema_version: 1,
  always_gates: ['repo-fast'],
  gates: {
    'repo-fast': { command: ['pnpm', 'verify'], evidence_paths: ['**/*_test.go', '**/*.test.mjs'] },
    'plan-harness': { command: ['node', '--test', 'scripts/ci/plan-harness.test.mjs'], evidence_paths: ['scripts/ci/plan-harness.test.mjs'] },
    postgres: { command: ['pnpm', 'test:integration'], evidence_paths: ['services/**/*_integration_test.go'] },
    functions: { command: ['pnpm', 'gate:functions'], evidence_paths: ['apps/admin/extensions/**/*_test.rs'] },
  },
  change_classes: {
    workflow: { paths: ['AGENTS.md', 'skills/process/**'], gates: ['plan-harness'] },
    database: { paths: ['db/**', 'services/**/internal/persistence/**'], gates: ['postgres'] },
    function: { paths: ['apps/admin/extensions/**'], gates: ['functions'] },
  },
}

test('changed paths deterministically select every matching class and gate', () => {
  const result = classifyChangedFiles(
    [
      'AGENTS.md',
      'db/migrations/000001_example.up.sql',
      'services/job-worker/internal/persistence/postgres/queries/jobs.sql',
      'apps/admin/extensions/discount-core/src/run.ts',
    ],
    registry,
  )

  assert.deepEqual(result.change_classes, ['database', 'function', 'workflow'])
  assert.deepEqual(result.gates, ['functions', 'plan-harness', 'postgres', 'repo-fast'])
  assert.deepEqual(result.unmatched_files, [])
  assert.deepEqual(result.files_by_class.database, [
    'db/migrations/000001_example.up.sql',
    'services/job-worker/internal/persistence/postgres/queries/jobs.sql',
  ])
})

test('unmatched paths stay visible instead of silently receiving only a generic result', () => {
  const result = classifyChangedFiles(['new-surface/worker.ts'], registry)
  assert.deepEqual(result.change_classes, [])
  assert.deepEqual(result.gates, ['repo-fast'])
  assert.deepEqual(result.unmatched_files, ['new-surface/worker.ts'])
})

test('the real registry classifies every current repository file', () => {
  const realRegistry = loadPlanGateRegistry(repoRoot)
  const files = collectRepositoryFiles(repoRoot)
  const result = classifyChangedFiles(files, realRegistry)
  assert.deepEqual(result.unmatched_files, [])
})

test('Bridge and migrator sources are classified and need only the always-on gate', () => {
  const reg = loadPlanGateRegistry(repoRoot)
  for (const file of ['apps/bridge/README.md', 'apps/bridge/v2/readme.txt', 'apps/bridge/scripts/build-wporg.mjs', 'apps/merqa-migrator/merqa-migrator.php']) {
    const result = classifyChangedFiles([file], reg)
    assert.deepEqual(result.unmatched_files, [], file)
    assert.deepEqual(selectApplicableGates([file], reg).gates, reg.always_gates, file)
  }
  assert.deepEqual(Object.keys(reg.gates).sort(), ['app-platform-boundary', 'openapi', 'plan-harness', 'repo-fast'])
})

test('the gate delta keeps both rename endpoints, removals and every workspace layer', (t) => {
  const f = createLandedFixture(t)
  const from = 'apps/bridge/v2/includes/Stock.php', to = 'apps/bridge/v2/Stock.php'
  const shared = 'scripts/test/bridge-remote.mjs', staged = 'scripts/test/bridge-site-state.mjs'
  f.write(from, '<?php'); f.write(shared, 'runner'); f.write(staged, 'audit')
  const base = f.commit('base with v2 plugin and shared tooling')
  f.git('mv', from, to)
  f.git('rm', shared)
  const candidate = f.commit('rename into v1 and delete shared helper')
  // Neither a workspace restoration nor an inverse unstaged edit may mask
  // an input changed by the candidate or staged for the next commit.
  f.write(shared, 'runner'); f.write(staged, 'new audit'); f.git('add', staged); f.write(staged, 'audit')
  const untracked = 'scripts/test/ unknown helper '
  f.write(untracked, 'new')
  const delta = collectChangedFiles(f.root, base)
  for (const file of [from, to, shared, staged, untracked]) assert.ok(delta.includes(file), file)
  const historical = collectChangedFiles(f.root, base, candidate)
  for (const file of [from, to, shared]) assert.ok(historical.includes(file), file)
  assert.ok(!historical.includes(staged) && !historical.includes(untracked))
  assert.deepEqual(classifyChangedFiles(delta, loadPlanGateRegistry(repoRoot)).unmatched_files, [])
  assert.throws(() => collectChangedFiles(f.root, 'missing-base'))
  const orphan = f.git('commit-tree', base + '^{tree}', '-m', 'unrelated base')
  assert.throws(() => collectChangedFiles(f.root, orphan), /not an ancestor/)
})

test('plan contract parser requires exactly one JSON contract and reads terminal status', () => {
  const markdown = planMarkdown(baseContract())
  assert.equal(parsePlanContract(markdown).plan_id, 'fixture-plan')
  assert.equal(parseExecutionStatus(markdown), 'completed')
  assert.throws(() => parsePlanContract('# no contract'), /exactly one fenced `json plan-contract`/)
  assert.throws(
    () => parsePlanContract(`${markdown}\n\n${contractFence(baseContract())}`),
    /exactly one fenced `json plan-contract`/,
  )
})

test('plan validation fails closed for unknown identifiers and broken traceability', () => {
  const contract = baseContract()
  contract.change_classes.push('not-registered')
  contract.required_gates.push('not-registered')
  contract.invariants[0].evidence = ['CASE-MISSING']

  const failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
  })

  assert.match(failures.join('\n'), /unknown change class not-registered/)
  assert.match(failures.join('\n'), /unknown required gate not-registered/)
  assert.match(failures.join('\n'), /INV-001 references unknown acceptance case CASE-MISSING/)
})

test('plan validation requires inferred gates and reports declared classes that do not match the diff', () => {
  const contract = baseContract()
  contract.required_gates = ['repo-fast']
  contract.change_classes = ['workflow', 'database']

  const failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
  })

  assert.match(failures.join('\n'), /missing inferred gate plan-harness/)
  assert.match(failures.join('\n'), /declared change class database has no matching scoped changed file/)
})

test('automated acceptance gates must be required and evidenced', () => {
  const contract = baseContract()
  contract.acceptance_cases[0].gate = 'postgres'

  const failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
  })

  assert.match(failures.join('\n'), /automated acceptance case CASE-001 gate postgres is missing from required_gates/)
})

test('automated acceptance requires real gate-covered test declarations', (t) => {
  const missingContract = baseContract()
  delete missingContract.acceptance_cases[0].tests
  const structuralFailures = validatePlan({
    markdown: planMarkdown(missingContract, 'implementing'),
    contract: missingContract,
    registry,
    changedFiles: ['AGENTS.md'],
  })
  assert.match(structuralFailures.join('\n'), /automated acceptance case CASE-001 must declare non-empty tests/)

  const root = mkdtempSync(join(tmpdir(), 'projectw-plan-tests-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  mkdirSync(join(root, 'tests'), { recursive: true })
  writeFileSync(join(root, 'tests', 'workflow.test.mjs'), "test('proves workflow closure', () => {})\n")

  const localRegistry = structuredClone(registry)
  localRegistry.gates['plan-harness'].evidence_paths = ['tests/**']
  const cases = [{
    id: 'CASE-REAL-TEST',
    kind: 'automated',
    gate: 'plan-harness',
    tests: [{ file: 'tests/workflow.test.mjs', name: 'proves workflow closure' }],
  }]
  const valid = inspectAcceptanceTests(root, cases, localRegistry, { require_declarations: true })
  assert.deepEqual(valid.failures, [])
  assert.deepEqual(valid.proof_files, ['tests/workflow.test.mjs'])

  cases[0].tests[0].name = 'invented test name'
  const missing = inspectAcceptanceTests(root, cases, localRegistry, { require_declarations: true })
  assert.match(missing.failures.join('\n'), /references missing test.*invented test name/)

  writeFileSync(join(root, 'tests', 'bridge.php'), "<?php\n$check('stale save rejected', $ok);\n$check('prefix '.$action, $ok);\n")
  cases[0].tests[0] = { file: 'tests/bridge.php', name: 'stale save rejected' }
  assert.deepEqual(inspectAcceptanceTests(root, cases, localRegistry, { require_declarations: true }).failures, [])
  for (const name of ['stale save', 'prefix ']) {
    cases[0].tests[0] = { file: 'tests/bridge.php', name }
    const partial = inspectAcceptanceTests(root, cases, localRegistry, { require_declarations: true })
    assert.match(partial.failures.join('\n'), /references missing test/, `${name} must not bind to a partial or dynamic Bridge check`)
  }

  cases[0].tests[0] = { file: 'src/not-covered.test.mjs', name: 'invented test name' }
  const uncovered = inspectAcceptanceTests(root, cases, localRegistry, { require_declarations: true })
  assert.match(uncovered.failures.join('\n'), /is not covered by gate plan-harness evidence_paths/)
})

test('idle plans are checked for structure only until scoped work starts', () => {
  const contract = { ...baseContract(), change_classes: ['workflow', 'database'], excluded_paths: [{ path: 'docs/plan/sibling.md', reason: 'Sibling plan.' }] }
  const unrelated = ['docs/plan/other.md', 'services/job-worker/worker.go']
  const idle = validatePlan({ markdown: planMarkdown(contract, 'idle'), contract, registry, changedFiles: [], allChangedFiles: unrelated })
  assert.deepEqual(idle, [])

  const implementing = validatePlan({ markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: [], allChangedFiles: unrelated })
  assert.match(implementing.join('\n'), /fall outside plan scope/)
  assert.match(implementing.join('\n'), /excluded path docs\/plan\/sibling.md matches no out-of-scope changed file/)
  assert.match(implementing.join('\n'), /declared change class database has no matching scoped changed file/)

  const started = validatePlan({
    markdown: planMarkdown(contract, 'idle'), contract, registry,
    changedFiles: ['db/migrations/000002_new.up.sql'], allChangedFiles: ['db/migrations/000002_new.up.sql'],
  })
  assert.match(started.join('\n'), /plan is missing inferred gate postgres/)

  const broken = { ...contract, invariants: [{ id: 'INV-001', type: 'safety', description: 'x', evidence: ['CASE-MISSING'] }] }
  assert.match(validatePlan({ markdown: planMarkdown(broken, 'idle'), contract: broken, registry, changedFiles: [], allChangedFiles: [] }).join('\n'), /unknown acceptance case CASE-MISSING/)
})

test('plan validation refuses changed files omitted from scope unless exclusions are explicit and justified', () => {
  const contract = baseContract()
  const allChangedFiles = ['AGENTS.md', 'services/job-worker/new-worker.go']
  const missing = validatePlan({
    markdown: planMarkdown(contract, 'implementing'),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
    allChangedFiles,
  })
  assert.match(missing.join('\n'), /fall outside plan scope.*new-worker\.go/)

  contract.excluded_paths = [
    { path: 'services/job-worker/**', reason: 'Pre-existing work owned by another plan.' },
  ]
  const explained = validatePlan({
    markdown: planMarkdown(contract, 'implementing'),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
    allChangedFiles,
  })
  assert.doesNotMatch(explained.join('\n'), /fall outside plan scope/)
})

test('semantic whole-repository exclusion globs fail closed', () => {
  for (const path of ['**/*', '**/**', '*/**', '**/**/**']) {
    const contract = baseContract()
    contract.excluded_paths = [{ path, reason: 'Attempt to hide the remaining repository change set.' }]
    const failures = validatePlan({
      markdown: planMarkdown(contract, 'implementing'),
      contract,
      registry,
      changedFiles: ['AGENTS.md'],
      allChangedFiles: ['AGENTS.md', 'services/job-worker/worker.go', 'db/migrations/000001_test.sql'],
    })

    assert.match(failures.join('\n'), /excluded path .* is too broad/, `path ${path}`)
  }
})

test('completed plans require closed risks, manual acceptance, closure review, and gate evidence', () => {
  const contract = baseContract()
  contract.risks[0].status = 'open'
  contract.acceptance_cases.push({
    id: 'CASE-MANUAL',
    kind: 'manual',
    description: 'Development-store behavior',
    status: 'pending',
    evidence: '',
  })

  const failures = validatePlan({
    markdown: planMarkdown(contract),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
  })

  assert.match(failures.join('\n'), /open risk RISK-001/)
  assert.match(failures.join('\n'), /manual acceptance CASE-MANUAL is not passed/)
  assert.match(failures.join('\n'), /closure review must be passed/)
  assert.match(failures.join('\n'), /completion evidence is required/)
})

test('source fingerprint changes when any scoped source content changes', (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-plan-fingerprint-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  mkdirSync(join(root, 'src'), { recursive: true })
  writeFileSync(join(root, 'src', 'a.ts'), 'first\n')
  writeFileSync(join(root, 'src', 'b.ts'), 'stable\n')

  const before = fingerprintFiles(root, ['src/b.ts', 'src/a.ts'])
  writeFileSync(join(root, 'src', 'a.ts'), 'second\n')
  const after = fingerprintFiles(root, ['src/a.ts', 'src/b.ts'])

  assert.notEqual(after.fingerprint, before.fingerprint)
  assert.deepEqual(before.files, ['src/a.ts', 'src/b.ts'])
  assert.deepEqual(after.files, before.files)
})

test('source fingerprint represents deletion as durable source state', (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-plan-deletion-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  mkdirSync(join(root, 'src'), { recursive: true })

  const deleted = fingerprintFiles(root, ['src/removed.ts'])
  writeFileSync(join(root, 'src', 'removed.ts'), 'restored\n')
  const restored = fingerprintFiles(root, ['src/removed.ts'])

  assert.notEqual(deleted.fingerprint, restored.fingerprint)
})

test('completed plan accepts fresh successful evidence for all required gates', () => {
  const contract = baseContract()
  contract.closure_review = {
    status: 'passed',
    reviewer: 'closure-reviewer',
    notes: 'Re-derived the impact surface and checked negative cases.',
    source_fingerprint: 'fresh',
  }
  const evidence = {
    schema_version: 2,
    plan_id: contract.plan_id,
    base_ref: 'HEAD',
    base_commit: 'a'.repeat(40),
    source_fingerprint: 'fresh',
    source_files: ['AGENTS.md'],
    out_of_scope_files: [],
    gates: {
      'plan-harness': { status: 'passed' },
      'repo-fast': { status: 'passed', command: ['pnpm', 'verify'] },
    },
    acceptance_cases: fixtureAcceptanceEvidence(contract),
  }
  evidence.gates['plan-harness'].command = ['node', '--test', 'scripts/ci/plan-harness.test.mjs']

  const failures = validatePlan({
    markdown: planMarkdown(contract),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
    evidence,
    currentFingerprint: { fingerprint: 'fresh', files: ['AGENTS.md'] },
  })

  assert.deepEqual(failures, [])
})

test('completed plan rejects evidence from another base, gate command, or excluded file set', () => {
  const contract = baseContract()
  contract.excluded_paths = [
    { path: 'services/job-worker/**', reason: 'Pre-existing work owned by another plan.' },
  ]
  contract.closure_review = {
    status: 'passed',
    reviewer: 'closure-reviewer',
    notes: 'Re-derived the impact surface.',
    source_fingerprint: 'fresh',
  }
  const evidence = {
    schema_version: 2,
    plan_id: contract.plan_id,
    base_ref: 'origin/dev',
    base_commit: 'a'.repeat(40),
    source_fingerprint: 'fresh',
    source_files: ['AGENTS.md'],
    out_of_scope_files: [],
    gates: {
      'plan-harness': { status: 'passed', command: ['--test', 'node', 'scripts/ci/plan-harness.test.mjs'] },
      'repo-fast': { status: 'passed', command: ['pnpm', 'verify'] },
    },
    acceptance_cases: fixtureAcceptanceEvidence(contract),
  }

  const failures = validatePlan({
    markdown: planMarkdown(contract),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
    allChangedFiles: ['AGENTS.md', 'services/job-worker/new-worker.go'],
    evidence,
    currentFingerprint: { fingerprint: 'fresh', files: ['AGENTS.md'] },
  })

  assert.match(failures.join('\n'), /base_ref does not match/)
  assert.match(failures.join('\n'), /command is stale for gate plan-harness/)
  assert.match(failures.join('\n'), /out-of-scope file set is stale/)
})

test('completed plan accepts an explicitly excluded transient file recorded before closure commit', () => {
  const contract = baseContract()
  contract.excluded_paths = [
    { path: 'WIP-fixture.md', reason: 'Transient planning source was intentionally left outside closure source.' },
  ]
  contract.closure_review = {
    status: 'passed',
    reviewer: 'closure-reviewer',
    notes: 'Re-derived the committed source while retaining the recorded transient exclusion.',
    source_fingerprint: 'fresh',
  }
  const evidence = {
    schema_version: 2,
    plan_id: contract.plan_id,
    base_ref: contract.base_ref,
    base_commit: 'a'.repeat(40),
    source_fingerprint: 'fresh',
    source_files: ['AGENTS.md'],
    out_of_scope_files: ['WIP-fixture.md'],
    gates: {
      'plan-harness': { status: 'passed', command: ['node', '--test', 'scripts/ci/plan-harness.test.mjs'] },
      'repo-fast': { status: 'passed', command: ['pnpm', 'verify'] },
    },
    acceptance_cases: fixtureAcceptanceEvidence(contract),
  }

  const failures = validatePlan({
    markdown: planMarkdown(contract),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
    allChangedFiles: ['AGENTS.md'],
    evidence,
    currentFingerprint: { fingerprint: 'fresh', files: ['AGENTS.md'] },
  })

  assert.deepEqual(failures, [])

  evidence.out_of_scope_files.push('unexplained-scratch.md')
  const unexplainedFailures = validatePlan({
    markdown: planMarkdown(contract),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
    allChangedFiles: ['AGENTS.md'],
    evidence,
    currentFingerprint: { fingerprint: 'fresh', files: ['AGENTS.md'] },
  })
  assert.match(unexplainedFailures.join('\n'), /out-of-scope file set is stale/)
})

test('completed plan rejects missing acceptance execution evidence', () => {
  const contract = baseContract()
  contract.closure_review = {
    status: 'passed',
    reviewer: 'closure-reviewer',
    notes: 'Reviewed the verified source.',
    source_fingerprint: 'fresh',
  }
  const evidence = {
    schema_version: 2,
    plan_id: contract.plan_id,
    base_ref: contract.base_ref,
    base_commit: 'a'.repeat(40),
    source_fingerprint: 'fresh',
    source_files: ['AGENTS.md'],
    out_of_scope_files: [],
    gates: {
      'plan-harness': { status: 'passed', command: ['node', '--test', 'scripts/ci/plan-harness.test.mjs'] },
      'repo-fast': { status: 'passed', command: ['pnpm', 'verify'] },
    },
  }

  const failures = validatePlan({
    markdown: planMarkdown(contract),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
    evidence,
    currentFingerprint: { fingerprint: 'fresh', files: ['AGENTS.md'] },
  })

  assert.match(failures.join('\n'), /completion evidence is missing automated acceptance case CASE-001/)
})

test('liveness plans require every nonterminal state to have a tested resolver', () => {
  const contract = baseContract()
  contract.invariants.push({
    id: 'INV-LIVE',
    type: 'liveness',
    description: 'Deferred work always converges.',
    evidence: ['CASE-001'],
  })
  let failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: ['AGENTS.md'],
  })
  assert.match(failures.join('\n'), /liveness invariants require non-empty state_models/)

  contract.state_models = [{
    id: 'MODEL-JOB',
    resource: 'durable job',
    source_paths: ['src/jobs.ts'],
    states: [
      { name: 'blocked', class: 'blocked', evidence: ['CASE-001'] },
      { name: 'completed', class: 'terminal', evidence: ['CASE-001'] },
    ],
  }]
  failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: ['AGENTS.md'],
  })
  assert.match(failures.join('\n'), /state MODEL-JOB\/blocked must declare resolver/)

  contract.entry_points.push('retry worker')
  contract.state_models[0].states[0].resolver = { mode: 'automatic', entry_point: 'retry worker' }
  contract.state_models[0].transitions = [{
    from: 'blocked', event: 'retry accepted', to: 'completed', evidence: ['CASE-001'],
  }]
  failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: ['AGENTS.md'],
  })
  assert.doesNotMatch(failures.join('\n'), /state_models|MODEL-JOB\/blocked/)
})

test('liveness state models require evidenced transitions from every nonterminal state', () => {
  const contract = baseContract()
  contract.invariants.push({
    id: 'INV-LIVE',
    type: 'liveness',
    description: 'Deferred work always converges.',
    evidence: ['CASE-001'],
  })
  contract.entry_points.push('retry worker')
  contract.state_models = [{
    id: 'MODEL-JOB',
    resource: 'durable job',
    source_paths: ['src/jobs.ts'],
    states: [
      {
        name: 'blocked',
        class: 'blocked',
        resolver: { mode: 'automatic', entry_point: 'retry worker' },
        evidence: ['CASE-001'],
      },
      { name: 'completed', class: 'terminal', evidence: ['CASE-001'] },
    ],
  }]

  let failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: ['AGENTS.md'],
  })
  assert.match(failures.join('\n'), /state model MODEL-JOB must declare non-empty transitions/)

  contract.state_models[0].transitions = [{
    from: 'blocked',
    event: 'retry accepted',
    to: 'completed',
    evidence: ['CASE-001'],
  }]
  failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: ['AGENTS.md'],
  })
  assert.doesNotMatch(failures.join('\n'), /MODEL-JOB.*transition|state MODEL-JOB\/blocked has no evidenced outgoing transition/)

  contract.state_models[0].transitions[0].to = 'blocked'
  failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: ['AGENTS.md'],
  })
  assert.match(failures.join('\n'), /state MODEL-JOB\/blocked cannot reach a terminal state/)
})

test('liveness terminal reachability ignores edges without valid acceptance evidence and rejects closed SCCs', () => {
  const contract = baseContract()
  contract.invariants.push({
    id: 'INV-LIVE',
    type: 'liveness',
    description: 'Deferred work always converges.',
    evidence: ['CASE-001'],
  })
  contract.entry_points.push('retry worker')
  contract.state_models = [{
    id: 'MODEL-JOB',
    resource: 'durable job',
    source_paths: ['src/jobs.ts'],
    states: [
      { name: 'waiting', class: 'transient', resolver: { mode: 'automatic', entry_point: 'retry worker' }, evidence: ['CASE-001'] },
      { name: 'blocked', class: 'blocked', resolver: { mode: 'automatic', entry_point: 'retry worker' }, evidence: ['CASE-001'] },
      { name: 'completed', class: 'terminal', evidence: ['CASE-001'] },
    ],
    transitions: [
      { from: 'waiting', event: 'retry waits', to: 'blocked', evidence: ['CASE-001'] },
      { from: 'blocked', event: 'retry loops', to: 'waiting', evidence: ['CASE-001'] },
      { from: 'blocked', event: 'unproved completion', to: 'completed', evidence: ['CASE-MISSING'] },
    ],
  }]

  const failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: ['AGENTS.md'],
  })

  assert.match(failures.join('\n'), /transition blocked --unproved completion--> completed references unknown acceptance case CASE-MISSING/)
  assert.match(failures.join('\n'), /state MODEL-JOB\/waiting cannot reach a terminal state/)
  assert.match(failures.join('\n'), /state MODEL-JOB\/blocked cannot reach a terminal state/)
})

test('automatic liveness cannot borrow manual evidence to reach terminal', () => {
  const contract = baseContract()
  contract.invariants.push({
    id: 'INV-LIVE',
    type: 'liveness',
    description: 'Automatic deferred work reaches terminal automatically.',
    evidence: ['CASE-001'],
  })
  contract.acceptance_cases.push({
    id: 'CASE-MANUAL',
    kind: 'manual',
    description: 'An operator can force terminal state.',
  })
  contract.entry_points.push('retry worker')
  contract.state_models = [{
    id: 'MODEL-JOB',
    resource: 'durable job',
    source_paths: ['src/jobs.ts'],
    states: [
      { name: 'waiting', class: 'transient', resolver: { mode: 'automatic', entry_point: 'retry worker' }, evidence: ['CASE-001'] },
      { name: 'completed', class: 'terminal', evidence: ['CASE-001'] },
    ],
    transitions: [
      { from: 'waiting', event: 'automatic retry loops', to: 'waiting', evidence: ['CASE-001'] },
      { from: 'waiting', event: 'operator forces completion', to: 'completed', evidence: ['CASE-MANUAL'] },
    ],
  }]

  const failures = validatePlan({
    markdown: planMarkdown(contract, 'implementing'), contract, registry, changedFiles: ['AGENTS.md'],
  })

  assert.match(failures.join('\n'), /state MODEL-JOB\/waiting cannot reach a terminal state/)
})

test('schema v1 and an unbound closure review cannot claim completion', () => {
  const contract = baseContract()
  contract.schema_version = 1
  contract.closure_review = {
    status: 'passed', reviewer: 'closure-reviewer', notes: 'Reviewed a source state.', source_fingerprint: 'stale',
  }
  const evidence = {
    schema_version: 2,
    plan_id: contract.plan_id,
    base_ref: contract.base_ref,
    base_commit: 'a'.repeat(40),
    source_fingerprint: 'fresh',
    source_files: ['AGENTS.md'],
    out_of_scope_files: [],
    gates: {
      'plan-harness': { status: 'passed', command: ['node', '--test', 'scripts/ci/plan-harness.test.mjs'] },
      'repo-fast': { status: 'passed', command: ['pnpm', 'verify'] },
    },
    acceptance_cases: fixtureAcceptanceEvidence(contract),
  }
  const failures = validatePlan({
    markdown: planMarkdown(contract), contract, registry, changedFiles: ['AGENTS.md'], evidence,
    currentFingerprint: { fingerprint: 'fresh', files: ['AGENTS.md'] },
  })
  assert.match(failures.join('\n'), /plan-contract schema_version must be 2/)
  assert.match(failures.join('\n'), /closure review source fingerprint is stale/)
})

test('repository plan discovery includes every enrolled plan and propagates validation failure', async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-plan-discovery-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  mkdirSync(join(root, 'docs', 'plan'), { recursive: true })
  writeFileSync(join(root, 'docs', 'plan', 'first.md'), planMarkdown(baseContract(), 'implementing'))
  writeFileSync(join(root, 'docs', 'plan', 'historical.md'), '# Historical plan without a contract\n')
  writeFileSync(join(root, 'docs', 'plan', 'second.md'), planMarkdown({ ...baseContract(), plan_id: 'second' }, 'implementing'))
  writeFileSync(
    join(root, 'fake-verifier.mjs'),
    "const plan = process.argv[2]; if (plan.endsWith('second.md')) { console.error('invalid second plan'); process.exit(1) }\n",
  )

  const plans = discoverPlanContracts(root)
  assert.deepEqual(plans, [
    'docs/plan/first.md',
    'docs/plan/second.md',
  ])
  const result = await verifyPlanContracts(root, plans, join(root, 'fake-verifier.mjs'))
  assert.deepEqual(result.failures, ['docs/plan/second.md'])
  assert.match(result.diagnostics, /invalid second plan/)
})

test('repository discovery preserves unfinished committed snapshots and rejects dirty enrollment failures', async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-plan-history-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
  git('init', '-q'); git('config', 'user.name', 'Plan Harness Test'); git('config', 'user.email', 'plan-harness@example.invalid')
  mkdirSync(join(root, 'docs/plan'), { recursive: true })
  const plan = 'docs/plan/unfinished.md'
  writeFileSync(join(root, plan), planMarkdown(baseContract(), 'implementing'))
  git('add', '.'); git('commit', '-qm', 'unfinished enrollment')
  const source = git('rev-parse', 'HEAD')
  writeFileSync(join(root, 'future.txt'), 'later work\n')
  git('add', '.'); git('commit', '-qm', 'later feature')
  const verifier = join(root, 'fake-verifier.mjs')
  writeFileSync(verifier, `if (process.argv.includes('--source-ref') && process.argv.at(-1) === '${source}') process.exit(0); console.error('current source rejected'); process.exit(1)\n`)
  assert.deepEqual((await verifyPlanContracts(root, [plan], verifier)).failures, [])
  writeFileSync(join(root, plan), planMarkdown(baseContract(), 'implementation_complete'))
  const dirty = await verifyPlanContracts(root, [plan], verifier)
  assert.deepEqual(dirty.failures, [plan]); assert.match(dirty.diagnostics, /current source rejected/)
  git('checkout', '--', plan)
  mkdirSync(join(root, 'docs/plan/evidence'), { recursive: true })
  writeFileSync(join(root, 'docs/plan/evidence/fixture-plan-verification.json'), '{}\n')
  assert.deepEqual((await verifyPlanContracts(root, [plan], verifier)).failures, [plan], 'untracked evidence must use current source')
})

test('unfinished plans use the latest committed plan or evidence snapshot after proof references change', async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-plan-proof-ref-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
  git('init', '-q'); git('config', 'user.name', 'Plan Harness Test'); git('config', 'user.email', 'plan-harness@example.invalid')
  mkdirSync(join(root, 'docs/plan'), { recursive: true })
  mkdirSync(join(root, 'docs/plan/evidence'), { recursive: true })
  const plan = 'docs/plan/unfinished.md'
  writeFileSync(join(root, plan), planMarkdown(baseContract(), 'verification_complete'))
  writeFileSync(join(root, 'docs/plan/evidence/fixture-plan-verification.json'), '{}\n')
  git('add', '.'); git('commit', '-qm', 'initial evidence')
  const updated = baseContract()
  updated.acceptance_cases[0].description = 'Proof references updated alongside the landed source.'
  writeFileSync(join(root, plan), planMarkdown(updated, 'verification_complete'))
  git('add', '.'); git('commit', '-qm', 'update plan proof bindings')
  const source = git('rev-parse', 'HEAD')
  writeFileSync(join(root, 'future.txt'), 'unrelated later work\n')
  git('add', '.'); git('commit', '-qm', 'later feature')
  const verifier = join(root, 'fake-verifier.mjs')
  writeFileSync(verifier, `if (process.argv.includes('--source-ref') && process.argv.at(-1) === '${source}') process.exit(0); console.error('stale proof source'); process.exit(1)\n`)
  assert.deepEqual((await verifyPlanContracts(root, [plan], verifier)).failures, [])
})

test('completed plans pin their committed closure source and dirty closure files fail open to the working tree', (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-plan-closure-ref-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  mkdirSync(join(root, 'docs', 'plan'), { recursive: true })
  mkdirSync(join(root, 'docs', 'plan', 'evidence'), { recursive: true })
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
  git('init', '-q')
  git('config', 'user.name', 'Plan Harness Test')
  git('config', 'user.email', 'plan-harness@example.invalid')
  writeFileSync(join(root, 'source.txt'), 'base\n')
  git('add', '.')
  git('commit', '-qm', 'base')
  const base = git('rev-parse', 'HEAD')

  writeFileSync(join(root, 'source.txt'), 'closure source\n')
  writeFileSync(join(root, 'docs', 'plan', 'fixture.md'), 'completed plan\n')
  writeFileSync(join(root, 'docs', 'plan', 'evidence', 'fixture.json'), '{}\n')
  git('add', '.')
  git('commit', '-qm', 'close plan')
  const closure = git('rev-parse', 'HEAD')
  const closureFingerprint = fingerprintFiles(root, ['source.txt'], closure).fingerprint

  writeFileSync(join(root, 'source.txt'), 'future unrelated source\n')
  git('add', 'source.txt')
  git('commit', '-qm', 'future source')

  assert.equal(completionSourceRef(
    root,
    'docs/plan/fixture.md',
    'docs/plan/evidence/fixture.json',
    'completed',
  ), closure)
  assert.deepEqual(collectChangedFiles(root, base, closure), [
    'docs/plan/evidence/fixture.json',
    'docs/plan/fixture.md',
    'source.txt',
  ])
  assert.equal(fingerprintFiles(root, ['source.txt'], closure).fingerprint, closureFingerprint)
  assert.notEqual(fingerprintFiles(root, ['source.txt']).fingerprint, closureFingerprint)

  writeFileSync(join(root, 'docs', 'plan', 'fixture.md'), 'completed plan with amended notes\n')
  git('add', 'docs/plan/fixture.md')
  git('commit', '-qm', 'amend plan without regenerating evidence')
  assert.equal(completionSourceRef(
    root,
    'docs/plan/fixture.md',
    'docs/plan/evidence/fixture.json',
    'completed',
  ), closure, 'unchanged evidence must keep its proved source revision')

  writeFileSync(join(root, 'docs', 'plan', 'fixture.md'), 'dirty completed plan\n')
  assert.equal(completionSourceRef(
    root,
    'docs/plan/fixture.md',
    'docs/plan/evidence/fixture.json',
    'completed',
  ), '')
})

test('landed plans scope-check only base..landed_commit so later out-of-scope commits and dirty files pass', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'landed implementation\n')
  const landed = fixture.commit('land plan implementation')
  fixture.write('other/x.txt', 'later unrelated dev work\n')
  fixture.commit('later unrelated commit')
  fixture.write('other/untracked.txt', 'another plan in progress\n')

  const contract = landedFixtureContract(fixture.base, landed)
  fixture.writePlan(contract, 'verification_complete')
  const result = fixture.verify()
  assert.equal(result.status, 0, result.stderr)
  const report = JSON.parse(result.stdout)
  assert.equal(report.landed_commit, landed)
  assert.deepEqual(report.scoped_changed_files, ['src/a.txt'])
})

test('plans without landed_commit keep scope-checking every change since the base', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'implementation in progress\n')
  fixture.commit('implementation slice')
  const contract = landedFixtureContract(fixture.base)
  fixture.writePlan(contract, 'implementing')
  assert.equal(fixture.verify().status, 0)

  fixture.write('other/x.txt', 'unrelated commit\n')
  fixture.commit('unrelated commit')
  fixture.write('other/untracked.txt', 'unrelated dirty file\n')
  const result = fixture.verify()
  assert.equal(result.status, 1)
  assert.match(result.stderr, /changed files fall outside plan scope without an exclusion reason: other\/untracked\.txt, other\/x\.txt/)
})

test('landed plans still reject out-of-scope files inside base..landed_commit', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'landed implementation\n')
  fixture.write('other/x.txt', 'undeclared change landed with the plan\n')
  const landed = fixture.commit('land plan with an undeclared file')
  fixture.write('other/later.txt', 'later unrelated work\n')
  fixture.commit('later unrelated commit')

  const contract = landedFixtureContract(fixture.base, landed)
  fixture.writePlan(contract, 'verification_complete')
  let result = fixture.verify()
  assert.equal(result.status, 1)
  assert.match(
    result.stderr,
    new RegExp(`changed files in base\\.\\.landed_commit ${landed} fall outside plan scope without an exclusion reason: other/x\\.txt$`, 'm'),
  )

  contract.excluded_paths = [{ path: 'other/x.txt', reason: 'Owned by another plan that landed in the same commit.' }]
  fixture.writePlan(contract, 'verification_complete')
  assert.equal(fixture.verify().status, 0)

  contract.excluded_paths.push({ path: 'other/later.txt', reason: 'Attempt to explain work after landing.' })
  fixture.writePlan(contract, 'verification_complete')
  result = fixture.verify()
  assert.equal(result.status, 1)
  assert.match(result.stderr, /excluded path other\/later\.txt matches no out-of-scope changed file/)
})

test('completion consumes the supplemental v1 pass selected by an excluded verification input', (t) => {
  const f = createLandedFixture(t)
  const registry = loadPlanGateRegistry(f.root)
  registry.gates['bridge-woo'] = { sites: historicalSites, trigger_paths: undefined, command: ['node', '--version'], evidence_paths: ['tests/**'], disjoint_paths: ['src/**', 'docs/**'] }
  registry.change_classes.other.gates = ['bridge-woo']
  f.write('packages/contracts/verification/plan-gates.json', JSON.stringify(registry))
  const base = f.commit('register frozen v1 selection')
  const contract = landedFixtureContract(base)
  const excluded = 'other/sibling.txt'
  contract.excluded_paths = [{ path: excluded, reason: 'Sibling implementation in the verification checkout.' }]
  f.write('src/a.txt', 'disjoint implementation\n')
  f.write(excluded, 'v1 input\n')
  f.writePlan(contract, 'verification_complete')
  const run = f.verify(['--run'])
  assert.equal(run.status, 0, run.stderr)
  const evidence = JSON.parse(readFileSync(join(f.root, contract.evidence_path)))
  const passed = evidence.gates['bridge-woo']
  assert.equal(passed.status, 'passed')
  contract.closure_review = { status: 'passed', reviewer: 'fixture', notes: 'Reviewed.', source_fingerprint: evidence.source_fingerprint }
  f.writePlan(contract, 'completed')
  assert.equal(f.verify().status, 0)
  for (const transient of [false, true]) {
    if (transient) rmSync(join(f.root, excluded))
    for (const [result, diagnostic] of [
      [undefined, /missing passed gate bridge-woo/],
      [{ ...passed, status: 'failed' }, /missing passed gate bridge-woo/],
      [{ ...passed, command: ['node'] }, /command is stale for gate bridge-woo/],
      [{ ...passed, reused: true }, /reused gate bridge-woo must record its original run/],
    ]) {
      evidence.gates['bridge-woo'] = result
      f.write(contract.evidence_path, JSON.stringify(evidence))
      const check = f.verify()
      assert.equal(check.status, 1, `excluded input ${transient ? 'only in recorded snapshot' : 'in checkout'}`)
      assert.match(check.stderr, diagnostic)
    }
  }
})

test('historical completion predating frozen v1 uses scoped gates from its own registry', (t) => {
  const f = createLandedFixture(t)
  const registry = loadPlanGateRegistry(f.root)
  registry.gates['bridge-woo'] = { sites: historicalSites, command: ['node', '--version'], evidence_paths: ['tests/**'] }
  registry.change_classes.other.gates = ['bridge-woo']
  f.write('packages/contracts/verification/plan-gates.json', JSON.stringify(registry))
  const contract = landedFixtureContract(f.commit('old registry with scoped v1 rules'))
  contract.excluded_paths = [{ path: 'other/v1.txt', reason: 'Sibling implementation.' }]
  f.write('src/a.txt', 'implementation\n')
  f.write('other/v1.txt', 'sibling v1 input\n')
  const source = f.commit('historical verification source')
  f.writePlan(contract, 'verification_complete')
  const run = f.verify(['--run'])
  assert.equal(run.status, 0, run.stderr)
  const evidence = JSON.parse(readFileSync(join(f.root, contract.evidence_path)))
  assert.deepEqual(Object.keys(evidence.gates), ['repo-fast'])
  contract.closure_review = { status: 'passed', reviewer: 'fixture', notes: 'Reviewed.', source_fingerprint: evidence.source_fingerprint }
  f.writePlan(contract, 'completed')
  registry.gates['bridge-woo'].disjoint_paths = ['src/**']
  f.write('packages/contracts/verification/plan-gates.json', JSON.stringify(registry))
  const check = f.verify(['--source-ref', source])
  assert.equal(check.status, 0, check.stderr)
})

test('verification refuses evidence if an excluded input changes the gate set during the run', (t) => {
  const f = createLandedFixture(t)
  const registry = loadPlanGateRegistry(f.root)
  registry.gates['bridge-woo'] = { sites: historicalSites, command: ['node', '--version'], evidence_paths: ['tests/**'], disjoint_paths: ['src/**', 'other/notes.md'] }
  registry.gates['repo-fast'].command = ['node', '-e', "require('node:fs').writeFileSync('other/v1.txt', 'mid-run v1 input')"]
  f.write('packages/contracts/verification/plan-gates.json', JSON.stringify(registry))
  const contract = landedFixtureContract(f.commit('register fixture gate'))
  contract.excluded_paths = [{ path: 'other/**', reason: 'Sibling checkout inputs.' }]
  f.write('src/a.txt', 'implementation\n')
  f.write('other/notes.md', 'disjoint sibling change\n')
  f.writePlan(contract, 'verification_complete')
  const run = f.verify(['--run'])
  assert.equal(run.status, 1)
  assert.match(run.stderr, /gate selection changed during verification/)
  assert.ok(!existsSync(join(f.root, contract.evidence_path)))
})

test('a clean candidate can bind the landing before the plan records its SHA', (t) => {
  const f = createLandedFixture(t)
  const contract = landedFixtureContract(f.base)
  f.write('src/a.txt', 'candidate\n')
  f.writePlan(contract, 'verification_complete')
  f.git('add', '.')
  f.git('commit', '-qm', 'candidate with verification plan')
  const candidate = f.git('rev-parse', 'HEAD')
  f.write('docs/plan/fixture-plan.md', readFileSync(join(f.root, 'docs/plan/fixture-plan.md'), 'utf8') + '\nUncommitted plan edit\n')
  const dirty = f.verify(['--run', '--bind-head'])
  assert.match(dirty.stderr, /clean candidate/)
  assert.ok(!existsSync(join(f.root, contract.evidence_path)))
  f.writePlan(contract, 'verification_complete')
  const run = f.verify(['--run', '--bind-head'])
  assert.equal(run.status, 0, run.stderr)
  const evidence = JSON.parse(readFileSync(join(f.root, contract.evidence_path)))
  assert.equal(evidence.git_head, candidate)
  assert.equal(evidence.landed_commit, candidate)
  contract.evidence_binding = 'landed_tree'
  contract.landed_commit = candidate
  contract.closure_review = { status: 'passed', reviewer: 'fixture', notes: 'Reviewed.', source_fingerprint: evidence.source_fingerprint }
  f.writePlan(contract, 'completed')
  const completed = f.verify()
  assert.equal(completed.status, 0, completed.stderr)
})

test('landed-tree verification refuses dirty v1 inputs invisible to the frozen selection', (t) => {
  const f = createLandedFixture(t)
  const registry = loadPlanGateRegistry(f.root)
  registry.gates['bridge-woo'] = { sites: historicalSites, command: ['node', '--version'], evidence_paths: ['tests/**'], disjoint_paths: ['src/**', 'docs/**'] }
  f.write('packages/contracts/verification/plan-gates.json', JSON.stringify(registry))
  const base = f.commit('register frozen v1 selection')
  f.write('src/a.txt', 'disjoint implementation\n')
  const contract = landedFixtureContract(base, f.commit('land disjoint implementation'))
  contract.evidence_binding = 'landed_tree'
  f.writePlan(contract, 'verification_complete')
  f.write('other/dirty.txt', 'not in the landed snapshot\n')
  const dirty = f.verify(['--run'])
  assert.equal(dirty.status, 1)
  assert.match(dirty.stderr, /landed.*other\/dirty\.txt/)
  assert.ok(!existsSync(join(f.root, contract.evidence_path)))
  rmSync(join(f.root, 'other/dirty.txt'))
  const clean = f.verify(['--run'])
  assert.equal(clean.status, 0, clean.stderr)
  assert.match(clean.stdout, /bridge-woo: not applicable/)
})

test('a legacy landing cannot bind a supplemental gate solely to an unrecorded post-landing input', (t) => {
  const f = createLandedFixture(t)
  const registry = loadPlanGateRegistry(f.root)
  registry.gates['bridge-woo'] = { sites: historicalSites, command: ['node', '--version'], evidence_paths: ['tests/**'], disjoint_paths: ['src/**'] }
  f.write('packages/contracts/verification/plan-gates.json', JSON.stringify(registry))
  const base = f.commit('register frozen v1 selection')
  f.write('src/a.txt', 'implementation\n')
  const contract = landedFixtureContract(base, f.commit('land disjoint implementation'))
  f.writePlan(contract, 'verification_complete')
  f.write('other/dirty.txt', 'outside the landed scope audit and fingerprint\n')
  const run = f.verify(['--run'])
  assert.equal(run.status, 1)
  assert.match(run.stderr, /supplemental gate depends on unbound post-landing inputs/)
  assert.ok(!existsSync(join(f.root, contract.evidence_path)))
})

test('landed plans verify frozen evidence and report later in-scope edits without rebinding proof', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'landed implementation\n')
  const landed = fixture.commit('land plan implementation')

  const contract = landedFixtureContract(fixture.base, landed)
  contract.evidence_binding = 'landed_tree'
  fixture.writePlan(contract, 'verification_complete')
  const run = fixture.verify(['--run'])
  assert.equal(run.status, 0, run.stderr)
  const evidence = JSON.parse(readFileSync(join(fixture.root, contract.evidence_path), 'utf8'))
  assert.equal(evidence.landed_commit, landed)
  assert.equal(evidence.git_head, landed)
  assert.equal(evidence.base_commit, fixture.base)
  assert.deepEqual(evidence.out_of_scope_files, [])

  contract.closure_review = {
    status: 'passed',
    reviewer: 'closure-reviewer',
    notes: 'Reviewed the landed range.',
    source_fingerprint: evidence.source_fingerprint,
  }
  fixture.writePlan(contract, 'completed')
  const completed = fixture.verify()
  assert.equal(completed.status, 0, completed.stderr)

  fixture.write('other/y.txt', 'more unrelated work\n')
  fixture.commit('another unrelated commit')
  assert.equal(fixture.verify().status, 0, 'out-of-scope work after landing must not stale the evidence')

  fixture.write('src/a.txt', 'in-scope change after landing\n')
  fixture.commit('in-scope change after landing')
  fixture.write('src/untracked.txt', 'another in-scope change\n')
  fixture.write('tests/fixture.test.mjs', "test('replacement test', () => {})\n")
  const historical = fixture.verify()
  assert.equal(historical.status, 0, historical.stderr)
  const report = JSON.parse(historical.stdout)
  assert.equal(report.source_fingerprint, evidence.source_fingerprint)
  assert.deepEqual(report.scoped_changed_files, ['src/a.txt'])
  assert.deepEqual(report.post_landing_scoped_changed_files, ['src/a.txt', 'src/untracked.txt'])

  const evidencePath = join(fixture.root, contract.evidence_path)
  writeFileSync(evidencePath, JSON.stringify({ ...evidence, git_head: fixture.git('rev-parse', 'HEAD') }))
  const wrongHead = fixture.verify()
  assert.equal(wrongHead.status, 1)
  assert.match(wrongHead.stderr, /landed_tree evidence git_head must match landed_commit/)

  delete evidence.landed_commit
  writeFileSync(evidencePath, `${JSON.stringify(evidence, null, 2)}\n`)
  const unbound = fixture.verify()
  assert.equal(unbound.status, 1)
  assert.match(unbound.stderr, /completion evidence landed_commit does not match the plan/)
})

test('a change class registered after a landed_tree proof does not reclassify the frozen proof', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'landed implementation\n')
  const landed = fixture.commit('land plan implementation')
  const contract = landedFixtureContract(fixture.base, landed)
  contract.evidence_binding = 'landed_tree'
  fixture.writePlan(contract, 'verification_complete')
  const run = fixture.verify(['--run'])
  assert.equal(run.status, 0, run.stderr)
  const evidence = JSON.parse(readFileSync(join(fixture.root, contract.evidence_path), 'utf8'))
  contract.closure_review = { status: 'passed', reviewer: 'fixture', notes: 'Reviewed.', source_fingerprint: evidence.source_fingerprint }
  fixture.writePlan(contract, 'completed')
  assert.equal(fixture.verify().status, 0)

  // A later lane claims a file of the landed range for a new class with its own gate.
  const registry = loadPlanGateRegistry(fixture.root)
  registry.gates.later = { command: ['node', '--version'], evidence_paths: ['tests/**'] }
  registry.change_classes.later = { paths: ['src/a.txt'], gates: ['later'] }
  fixture.write('packages/contracts/verification/plan-gates.json', JSON.stringify(registry))
  fixture.commit('register a later change class')
  const frozen = fixture.verify()
  assert.equal(frozen.status, 0, frozen.stderr)
  assert.doesNotMatch(frozen.stderr, /undeclared change class later|missing inferred gate later/)

  // A plan whose proof follows HEAD is still held to the current registry.
  delete contract.evidence_binding
  fixture.writePlan(contract, 'completed')
  const current = fixture.verify()
  assert.equal(current.status, 1)
  assert.match(current.stderr, /scoped changes infer undeclared change class later/)
})

test('legacy landed evidence is checked against its later source snapshot, not the landed tree', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'landed implementation\n')
  const landed = fixture.commit('land plan implementation')
  fixture.write('src/a.txt', 'implementation as verified\n')
  fixture.write('src/b.txt', 'additional file as verified\n')
  fixture.write('tests/fixture.test.mjs', "test('legacy acceptance test', () => {})\n")
  const verified = fixture.commit('update source and tests before proving the plan')
  const contract = landedFixtureContract(fixture.base, landed)
  contract.acceptance_cases[0].tests[0].name = 'legacy acceptance test'
  fixture.writePlan(contract, 'verification_complete')
  const run = fixture.verify(['--run'])
  assert.equal(run.status, 0, run.stderr)
  const evidence = JSON.parse(readFileSync(join(fixture.root, contract.evidence_path), 'utf8'))
  assert.equal(evidence.landed_commit, landed)
  assert.equal(evidence.git_head, verified)
  assert.deepEqual(evidence.changed_files, ['src/a.txt', 'src/b.txt'])
  contract.closure_review = {
    status: 'passed', reviewer: 'closure-reviewer', notes: 'Reviewed the verified snapshot.',
    source_fingerprint: evidence.source_fingerprint,
  }
  fixture.writePlan(contract, 'completed')
  assert.equal(fixture.verify().status, 0)

  fixture.write('src/a.txt', 'dirty change after verification\n')
  const stale = fixture.verify()
  assert.equal(stale.status, 1)
  assert.match(stale.stderr, /completion evidence source fingerprint is stale/)
  const historical = fixture.verify(['--source-ref', verified])
  assert.equal(historical.status, 0, historical.stderr)
  assert.equal(JSON.parse(historical.stdout).source_fingerprint, evidence.source_fingerprint)
})

test('unmarked plans keep checking the verified source even when evidence HEAD equals the landed commit', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'landed implementation\n')
  const landed = fixture.commit('land implementation')
  const contract = landedFixtureContract(fixture.base, landed)
  fixture.write('src/b.txt', 'worktree change included by the old verifier\n')
  fixture.writePlan(contract, 'verification_complete')
  const run = fixture.verify(['--run'])
  assert.equal(run.status, 0, run.stderr)
  const evidence = JSON.parse(readFileSync(join(fixture.root, contract.evidence_path), 'utf8'))
  assert.equal(evidence.git_head, landed)
  assert.deepEqual(evidence.changed_files, ['src/a.txt', 'src/b.txt'])
  contract.closure_review = {
    status: 'passed', reviewer: 'closure-reviewer', notes: 'Reviewed the verified worktree.',
    source_fingerprint: evidence.source_fingerprint,
  }
  fixture.writePlan(contract, 'completed')
  assert.equal(fixture.verify().status, 0)

  fixture.commit('record the worktree change')
  assert.equal(fixture.verify(['--source-ref', 'HEAD']).status, 0)
})

test('unlanded plans reject evidence after a dirty in-scope edit', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'implementation\n')
  fixture.commit('implement plan')
  const contract = landedFixtureContract(fixture.base)
  fixture.writePlan(contract, 'verification_complete')
  const run = fixture.verify(['--run'])
  assert.equal(run.status, 0, run.stderr)
  const evidence = JSON.parse(readFileSync(join(fixture.root, contract.evidence_path), 'utf8'))
  contract.closure_review = {
    status: 'passed', reviewer: 'closure-reviewer', notes: 'Reviewed the implementation.',
    source_fingerprint: evidence.source_fingerprint,
  }
  fixture.writePlan(contract, 'completed')
  assert.equal(fixture.verify().status, 0)

  fixture.write('src/a.txt', 'dirty change after verification\n')
  const stale = fixture.verify()
  assert.equal(stale.status, 1)
  assert.match(stale.stderr, /completion evidence source fingerprint is stale/)
  assert.match(stale.stderr, /closure review source fingerprint is stale/)
})

test('landed_commit must be a full SHA of a real commit between the plan base and HEAD', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'landed implementation\n')
  const landed = fixture.commit('land plan implementation')
  fixture.git('checkout', '-q', '-b', 'side', fixture.base)
  fixture.write('src/a.txt', 'unmerged side work\n')
  const side = fixture.commit('unmerged side commit')
  fixture.git('checkout', '-q', 'main')

  const cases = [
    ['main', 'implementing', /landed_commit must be a full 40-character lowercase commit SHA/],
    [landed.slice(0, 12), 'implementing', /landed_commit must be a full 40-character lowercase commit SHA/],
    ['f'.repeat(40), 'implementing', new RegExp(`landed_commit ${'f'.repeat(40)} is not a commit in this repository`)],
    [side, 'implementing', new RegExp(`landed_commit ${side} is not an ancestor of HEAD`)],
    [fixture.root_commit, 'implementing', new RegExp(`landed_commit ${fixture.root_commit} does not descend from the plan base ${fixture.base} \\(base_ref ${fixture.base}\\)`)],
    [fixture.base, 'implementing', new RegExp(`landed_commit ${fixture.base} range contains no in-scope change since the plan base`)],
    [landed, 'idle', /landed_commit cannot be set while the plan is idle/],
  ]
  for (const [landedCommit, status, expected] of cases) {
    fixture.writePlan(landedFixtureContract(fixture.base, landedCommit), status)
    const result = fixture.verify()
    assert.equal(result.status, 1, `landed_commit ${landedCommit} (${status}) must be rejected`)
    assert.match(result.stderr, expected)
  }

  fixture.writePlan(landedFixtureContract(fixture.base, landed), 'implementing')
  assert.equal(fixture.verify().status, 0)
})

test('landed_commit is validated against the evidence base when evidence pins a different base than base_ref', (t) => {
  const fixture = createLandedFixture(t)
  fixture.write('src/a.txt', 'landed implementation\n')
  const landed = fixture.commit('land plan implementation')
  fixture.write('src/b.txt', 'later in-scope rebaseline\n')
  const evidenceBase = fixture.commit('later evidence base')

  const contract = landedFixtureContract(fixture.base, landed)
  fixture.writePlan(contract, 'verification_complete')
  fixture.write(contract.evidence_path, `${JSON.stringify({
    schema_version: 2,
    plan_id: contract.plan_id,
    base_ref: contract.base_ref,
    base_commit: evidenceBase,
  }, null, 2)}\n`)
  const result = fixture.verify()
  assert.equal(result.status, 1)
  assert.match(
    result.stderr,
    new RegExp(`landed_commit ${landed} does not descend from the plan base ${evidenceBase} \\(evidence base_commit of ${contract.evidence_path}\\)`),
  )
})

test('a non-UI plan cannot claim handwritten UI, even before the files change', (t) => {
  const f = createLandedFixture(t)
  const contract = landedFixtureContract(f.base)
  const uiScopes = ['apps/admin/' + 'src/app/routes/customers/**', 'apps/*/web/src/**', 'outside/view.scss',
    'packages/web/checkout/src/**/index.*']
  contract.scope_paths.push(...uiScopes)
  f.write('src/a.txt', 'backend implementation\n')
  f.writePlan(contract, 'implementing')
  const denied = f.verify()
  assert.equal(denied.status, 1, denied.stderr)
  for (const path of uiScopes) assert.ok(denied.stderr.includes(path), denied.stderr)
  assert.match(denied.stderr, /ui_plan/)
  f.writePlan({ ...contract, ui_plan: true }, 'implementing')
  const allowed = f.verify()
  assert.equal(allowed.status, 0, allowed.stderr)
})

test('a non-UI plan may land web TypeScript contract wiring', (t) => {
  const f = createLandedFixture(t)
  const wiring = 'packages/web/example/src/classify.ts'
  const contract = landedFixtureContract(f.base)
  contract.scope_paths.push(wiring)
  contract.change_classes.push('tooling')
  f.write('src/a.txt', 'backend implementation\n')
  f.write(wiring, "export const classification = { rejected: 'blocked' }\n")
  contract.landed_commit = f.commit('land contract wiring without a renderer')
  f.writePlan(contract, 'implementing')
  const result = f.verify()
  assert.equal(result.status, 0, result.stderr)
})

test('a backend glob may cover untouched handwritten CSS', (t) => {
  const f = createLandedFixture(t)
  f.write('src/routes/forms/subscriptions.css', 'form { display: block; }\n')
  const base = f.commit('existing handwritten stylesheet beside backend routes')
  f.write('src/a.txt', 'backend implementation\n')
  const contract = landedFixtureContract(base, f.commit('land backend without touching CSS'))
  f.writePlan(contract, 'implementing')
  const result = f.verify()
  assert.equal(result.status, 0, result.stderr)
})

test('a non-UI plan cannot land renderers or locales under an exclusion', (t) => {
  const f = createLandedFixture(t)
  const renderers = ['outside/view.tsx', 'outside/view.vue', 'apps/example/src/locales/en.json',
    'apps/example/web/src/locales/en.ts', 'services/example/internal/app/ui/locales/en.json']
  for (const ui of renderers) f.write(ui, 'rendering fixture\n')
  f.write('src/a.txt', 'backend implementation\n')
  const landed = f.commit('land backend plus UI')
  const contract = landedFixtureContract(f.base, landed)
  for (const ui of renderers) contract.excluded_paths.push({ path: ui, reason: 'Owned by a different plan.' })
  f.writePlan(contract, 'implementing')
  const result = f.verify()
  assert.equal(result.status, 1, result.stderr)
  for (const ui of renderers) assert.ok(result.stderr.split('\n')[0].includes(ui), result.stderr)
  assert.match(result.stderr, /ui_plan/)
})

test('a non-UI plan may claim and land known generated frontend output', (t) => {
  const f = createLandedFixture(t)
  const css = 'packages/go/domain/storefront/checkout/dist/checkout.css'
  const contract = landedFixtureContract(f.base)
  contract.scope_paths.push(css, 'apps/admin/' + 'src/shared/api/generated/**', 'apps/admin/' + 'src/ops/generated/**')
  contract.change_classes.push('tooling')
  f.write(css, '/* built stylesheet */\n')
  f.write('src/a.txt', 'backend implementation\n')
  contract.landed_commit = f.commit('land backend and generated stylesheet')
  f.writePlan(contract, 'implementing')
  const result = f.verify()
  assert.equal(result.status, 0, result.stderr)
})

test('legacy UI exemptions cannot grow or exempt an edited plan', (t) => {
  const f = createReuseFixture(t)
  const plan = 'docs/plan/fixture-plan.md', other = 'docs/plan/other.md'
  const manifest = 'packages/contracts/verification/ui-plan-exemptions.json'
  const fingerprint = contract => 'sha256:' + createHash('sha256').update(JSON.stringify(contract)).digest('hex')
  const legacy = { ...f.contract, scope_paths: [...f.contract.scope_paths, 'apps/admin/' + 'src/app/routes/example/**'] }
  const entries = { [plan]: fingerprint(legacy) }
  const writeManifest = plans => f.write(manifest, JSON.stringify({ plans }))
  const check = () => spawnSync(process.execPath, ['scripts/ci/verify-plans.mjs'], { cwd: f.root, encoding: 'utf8' })
  f.writePlan(legacy, 'verification_complete')
  writeManifest(entries)
  f.git('add', '-A')
  f.git('commit', '-qm', 'baseline with one legacy exemption')
  f.git('update-ref', 'refs/remotes/origin/main', 'HEAD')
  const initial = check()
  assert.equal(initial.status, 0, initial.stderr)

  const otherContract = parsePlanContract(readFileSync(join(f.root, other), 'utf8'))
  writeManifest({ ...entries, [other]: fingerprint(otherContract) })
  const expanded = check()
  assert.equal(expanded.status, 1, expanded.stderr)
  assert.match(expanded.stderr, /cannot add.*other\.md/)

  writeManifest(entries)
  f.writePlan(legacy, 'verification_complete', '\nEdited plan prose, same contract fingerprint.\n')
  const edited = check()
  assert.equal(edited.status, 1, edited.stderr)
  assert.match(edited.stderr, /ui_plan/)
  assert.match(edited.stderr, /remove.*exemption/)
  f.writePlan({ ...legacy, ui_plan: true }, 'verification_complete')
  assert.match(check().stderr, /remove.*exemption/)

  writeManifest({})
  const retired = check()
  assert.equal(retired.status, 0, retired.stderr)
})

test('bulk verification detects UI committed after an active plan was enrolled', (t) => {
  const f = createReuseFixture(t)
  const plan = 'docs/plan/fixture-plan.md', ui = 'src/late.tsx'
  const check = () => spawnSync(process.execPath, ['scripts/ci/verify-plans.mjs'], { cwd: f.root, encoding: 'utf8' })
  f.git('update-ref', 'refs/remotes/origin/main', 'HEAD')
  f.git('add', 'docs/plan')
  f.git('commit', '-qm', 'enroll non-UI plan with broad backend scope')
  const before = check()
  assert.equal(before.status, 0, before.stderr)

  f.write(ui, 'export const View = () => null\n')
  f.git('add', ui)
  f.git('commit', '-qm', 'add handwritten UI without editing the plan')
  const after = check()
  assert.equal(after.status, 1, after.stderr)
  assert.match(after.stderr, /src\/late\.tsx.*ui_plan/)
})

test('bulk verification does not attribute earlier UI commits to a stacked backend plan', (t) => {
  const f = createReuseFixture(t)
  f.git('update-ref', 'refs/remotes/origin/main', 'HEAD')
  f.write('src/earlier.css', '.example { display: block }\n')
  f.git('add', 'src/earlier.css')
  f.git('commit', '-qm', 'earlier UI effort')
  f.writePlan({ ...f.contract, base_ref: f.git('rev-parse', 'HEAD') }, 'implementing')
  f.write('src/a.txt', 'stacked backend implementation\n')
  const result = spawnSync(process.execPath, ['scripts/ci/verify-plans.mjs'], { cwd: f.root, encoding: 'utf8' })
  assert.equal(result.status, 0, result.stderr)
})

test('an upstream sealed plan cannot rewrite scope or acceptance without reopening', (t) => {
  const f = createReuseFixture(t)
  const plan = 'docs/plan/fixture-plan.md'
  const sealed = structuredClone(f.contract)
  sealed.closure_review = { status: 'passed', reviewer: 'fixture', notes: 'Previously reviewed.' }
  f.writePlan(sealed, 'verification_complete')
  f.git('add', 'docs/plan')
  f.git('commit', '-qm', 'seal the baseline plan')
  const upstream = f.git('rev-parse', 'HEAD')

  const revised = structuredClone(sealed)
  revised.scope_paths.push('other/new.txt')
  revised.acceptance_cases[0].description = 'Changed acceptance contract.'
  f.writePlan(revised, 'verification_complete')
  f.git('add', plan)
  f.git('commit', '-qm', 'rewrite sealed scope and acceptance')
  const verifyAll = () => spawnSync(process.execPath, ['scripts/ci/verify-plans.mjs'], { cwd: f.root, encoding: 'utf8' })
  const uncached = verifyAll()
  assert.equal(uncached.status, 0, uncached.stderr)
  f.git('update-ref', 'refs/remotes/origin/main', upstream)
  const direct = spawnSync(process.execPath, ['scripts/ci/verify-plan.mjs', plan], { cwd: f.root, encoding: 'utf8' })
  for (const result of [direct, verifyAll()]) {
    assert.equal(result.status, 1, result.stderr)
    assert.match(result.stderr, /scope_paths/)
    assert.match(result.stderr, /acceptance_cases/)
    assert.match(result.stderr, /implementing/)
  }

  f.writePlan(revised, 'implementing')
  assert.equal(verifyAll().status, 1, 'changing execution status alone does not reopen a passed review')
  revised.closure_review = { status: 'pending', notes: 'Reopening to validate an additional backend entry point.' }
  f.writePlan(revised, 'implementing')
  const reopened = verifyAll()
  assert.equal(reopened.status, 0, reopened.stderr)

  f.write(plan, '# Plan without the contract\n')
  const removed = verifyAll()
  assert.equal(removed.status, 1, removed.stderr)
  assert.match(removed.stderr, /cannot remove.*sealed plan contract/)

  f.write('sealed-copy.md', f.git('show', `${upstream}:${plan}`) + '\n')
  rmSync(join(f.root, plan))
  assert.match(verifyAll().stderr, /cannot remove.*sealed plan contract/)
  symlinkSync('../../sealed-copy.md', join(f.root, plan))
  const linked = verifyAll()
  assert.equal(linked.status, 1, linked.stderr)
  assert.match(linked.stderr, /cannot remove.*sealed plan contract/)
})

test('fetching a newly sealed plan does not turn an unchanged branch into a scope rewrite', (t) => {
  const f = createReuseFixture(t)
  const plan = 'docs/plan/fixture-plan.md'
  f.git('add', 'docs/plan')
  f.git('commit', '-qm', 'enroll current plans')
  f.git('switch', '-qc', 'upstream')
  const sealed = { ...f.contract, scope_paths: [...f.contract.scope_paths, 'other/new.txt'] }
  f.writePlan(sealed, 'completed')
  f.write('docs/plan/upstream-only.md', planMarkdown({ ...sealed, plan_id: 'upstream-only' }, 'completed'))
  f.git('add', 'docs/plan')
  f.git('commit', '-qm', 'seal two plans upstream')
  f.git('update-ref', 'refs/remotes/origin/main', 'HEAD')
  f.git('switch', '-q', 'main')
  const all = spawnSync(process.execPath, ['scripts/ci/verify-plans.mjs'], { cwd: f.root, encoding: 'utf8' })
  assert.equal(all.status, 0, all.stderr)

  f.writePlan({ ...f.contract, scope_paths: [...f.contract.scope_paths, 'other/different.txt'] }, 'verification_complete')
  const direct = spawnSync(process.execPath, ['scripts/ci/verify-plan.mjs', plan], { cwd: f.root, encoding: 'utf8' })
  assert.equal(direct.status, 1, direct.stderr)
  assert.match(direct.stderr, /changed frozen scope_paths relative to origin\/main/)
})

test('verify:plan does not write evidence when the plan changes during a gate', (t) => {
  const f = createReuseFixture(t)
  f.write('tests/gate.mjs', `import { appendFileSync } from 'node:fs'; appendFileSync('docs/plan/fixture-plan.md', '\\nChanged during gate.\\n')\n`)
  f.git('add', 'tests/gate.mjs')
  f.git('commit', '-qm', 'make the fixture gate edit its plan')
  f.contract.excluded_paths.push({ path: 'tests/gate.mjs', reason: 'Fixture gate plumbing.' })
  f.writePlan(f.contract, 'verification_complete')
  const result = f.run(['--no-reuse'])
  assert.equal(result.status, 1, result.stderr)
  assert.match(result.stderr, /plan .*changed during verification/)
  assert.equal(existsSync(join(f.root, f.contract.evidence_path)), false)
})

function createLandedFixture(t) {
  const root = mkdtempSync(join(tmpdir(), 'projectw-plan-landed-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
  const write = (path, content) => {
    mkdirSync(dirname(join(root, path)), { recursive: true })
    writeFileSync(join(root, path), content)
  }
  const commit = (message) => {
    git('add', '-A', '--', '.', ':!docs/plan')
    git('commit', '-qm', message)
    return git('rev-parse', 'HEAD')
  }
  git('init', '-q', '-b', 'main')
  git('config', 'user.name', 'Plan Harness Test')
  git('config', 'user.email', 'plan-harness@example.invalid')
  write('README.md', 'fixture\n')
  write('.gitignore', 'node_modules/\ntmp/\n')
  write('pnpm-workspace.yaml', 'packages:\n')
  const rootCommit = commit('root')
  for (const file of ['plan-harness-lib.mjs', 'plan-harness-gate-worker.mjs', 'verify-plan.mjs', 'plan-gate-reuse.mjs', 'verify-cache.mjs']) {
    write(`scripts/ci/${file}`, '')
    copyFileSync(join(repoRoot, 'scripts/ci', file), join(root, 'scripts/ci', file))
  }
  write('packages/contracts/verification/plan-gates.json', `${JSON.stringify({
    schema_version: 1,
    always_gates: ['repo-fast'],
    gates: { 'repo-fast': { command: ['node', '--version'], evidence_paths: ['tests/**'] } },
    change_classes: {
      source: { paths: ['src/**'], gates: [] },
      other: { paths: ['other/**'], gates: [] },
      tooling: { paths: ['README.md', 'docs/**', 'packages/**', 'scripts/**', 'tests/**'], gates: [] },
    },
  }, null, 2)}\n`)
  write('src/a.txt', 'base\n')
  write('tests/fixture.test.mjs', "test('fixture acceptance test', () => {})\n")
  const base = commit('plan base')
  return {
    root,
    root_commit: rootCommit,
    base,
    git,
    write,
    commit,
    writePlan: (contract, status) => write('docs/plan/fixture-plan.md', planMarkdown(contract, status)),
    verify: (args = []) => spawnSync(
      process.execPath,
      ['scripts/ci/verify-plan.mjs', 'docs/plan/fixture-plan.md', '--json', ...args],
      { cwd: root, encoding: 'utf8' },
    ),
  }
}

function landedFixtureContract(base, landedCommit) {
  const contract = baseContract()
  contract.base_ref = base
  if (landedCommit !== undefined) contract.landed_commit = landedCommit
  contract.change_classes = ['source']
  contract.scope_paths = ['src/**']
  contract.excluded_paths = []
  contract.required_gates = ['repo-fast']
  contract.acceptance_cases[0].gate = 'repo-fast'
  contract.acceptance_cases[0].tests = [{ file: 'tests/fixture.test.mjs', name: 'fixture acceptance test' }]
  return contract
}

function baseContract() {
  return {
    schema_version: 2,
    plan_id: 'fixture-plan',
    base_ref: 'HEAD',
    change_classes: ['workflow'],
    scope_paths: ['AGENTS.md'],
    owned_resources: ['agent workflow'],
    entry_points: ['plan execution'],
    invariants: [
      {
        id: 'INV-001',
        type: 'safety',
        description: 'Completion fails closed.',
        evidence: ['CASE-001'],
      },
    ],
    acceptance_cases: [
      {
        id: 'CASE-001',
        kind: 'automated',
        description: 'The focused harness test exercises completion.',
        gate: 'plan-harness',
        tests: [{ file: 'scripts/ci/plan-harness.test.mjs', name: 'fixture acceptance test' }],
      },
    ],
    required_gates: ['plan-harness', 'repo-fast'],
    risks: [
      {
        id: 'RISK-001',
        description: 'Fixture risk.',
        status: 'mitigated',
        mitigation: 'Fixture mitigation.',
      },
    ],
    closure_review: { status: 'pending', reviewer: '', notes: '', source_fingerprint: '' },
    evidence_path: 'docs/plan/evidence/fixture-plan-verification.json',
  }
}

function fixtureAcceptanceEvidence(contract) {
  return Object.fromEntries(contract.acceptance_cases
    .filter((acceptanceCase) => acceptanceCase.kind === 'automated')
    .map((acceptanceCase) => [acceptanceCase.id, { gate: acceptanceCase.gate, tests: acceptanceCase.tests }]))
}

function planMarkdown(contract, status = 'completed') {
  return `# Fixture Implementation Plan

**Goal:** Exercise plan validation.

**Scope:** Fixture only.

**Architecture:** Pure fixture.

**Execution Status:** ${status}

## Execution Contract

${contractFence(contract)}
`
}

function contractFence(contract) {
  return `\`\`\`json plan-contract\n${JSON.stringify(contract, null, 2)}\n\`\`\``
}


test('committed binary fingerprints read files above the child-process default buffer', (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-large-proof-'))
  t.after(() => rmSync(root, {recursive:true, force:true}))
  execFileSync('git', ['init', '-q'], {cwd:root})
  const data = Buffer.alloc(2 * 1024 * 1024 + 7, 0xa9)
  writeFileSync(join(root,'proof.bin'), data)
  execFileSync('git', ['add','proof.bin'], {cwd:root})
  execFileSync('git', ['-c','user.name=Test','-c','user.email=test@example.test','commit','-qm','proof'], {cwd:root})
  assert.deepEqual(fingerprintFiles(root,['proof.bin'],'HEAD'),fingerprintFiles(root,['proof.bin']))
  data[1234]=1
  writeFileSync(join(root,'proof.bin'),data)
  assert.notEqual(fingerprintFiles(root,['proof.bin'],'HEAD').fingerprint,fingerprintFiles(root,['proof.bin']).fingerprint)
})

// Gate result reuse (docs/plan/2026-11-28-plan-gate-reuse.md).

test('gate reuse key covers the working tree but not plan metadata', (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-gate-key-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
  const write = (path, content) => {
    mkdirSync(dirname(join(root, path)), { recursive: true })
    writeFileSync(join(root, path), content)
  }
  git('init', '-q', '-b', 'main')
  git('config', 'user.name', 'Plan Harness Test')
  git('config', 'user.email', 'plan-harness@example.invalid')
  write('.gitignore', 'ignored/\nnode_modules/\n')
  write('pnpm-workspace.yaml', 'packages:\n')
  write('src/a.txt', 'clean\n')
  write('docs/plan/p.md', 'plan\n')
  git('add', '-A')
  git('commit', '-qm', 'base')
  const key = (gate = 'g', command = ['node', 'gate.mjs']) => gateReuseKey(readGateInputs(root, {}), gate, command)

  const clean = key()
  assert.match(clean, /^sha256:[0-9a-f]{64}$/)
  assert.equal(key(), clean, 'the key is deterministic')
  assert.notEqual(key('other'), clean, 'the gate id is part of the key')
  assert.notEqual(key('g', ['node', 'other.mjs']), clean, 'the command is part of the key')

  write('ignored/out.log', 'run output\n')
  assert.equal(key(), clean, 'ignored files are not inputs')
  write('docs/plan/p.md', 'plan with new status\n')
  write('docs/plan/evidence/p-verification.json', '{}\n')
  assert.equal(key(), clean, 'plan files and evidence are not inputs')

  write('src/a.txt', 'dirty\n')
  const dirty = key()
  assert.notEqual(dirty, clean, 'a dirty working tree differs from the clean one')
  write('src/a.txt', 'clean\n')
  assert.equal(key(), clean)
  write('src/new.txt', 'untracked\n')
  assert.equal(key(), clean, 'only tracked sources contribute to the formal fingerprint')
  assert.equal(readGateInputs(root, {}).cacheableFor('openapi'), false, 'untracked source cannot authorize reuse')
  git('add', 'src/new.txt')
  const tracked = key()
  git('reset', '-q', 'src/new.txt')
  assert.notEqual(key(), tracked, 'whether a file is tracked is an input')
  const fast = key('repo-fast')
  const compilerKey = CC => gateReuseKey(readGateInputs(root, { ...process.env, CC }), 'repo-fast', ['pnpm', 'verify'])
  assert.notEqual(compilerKey('gcc'), compilerKey('clang'), 'compiler selection changes the outer build receipt')
  write('src/a.txt', 'staged only'); git('add', 'src/a.txt'); write('src/a.txt', 'clean\n')
  assert.notEqual(key('repo-fast'), fast, 'the export and fixture workers inspect the index too')
  assert.notEqual(gateReuseKey(readGateInputs(root, { STRIPE_SUITES: 'payment-relay' }), 'g', ['node', 'gate.mjs']), key(),
    'environment variables gates read are inputs')
  assert.equal(gateReuseKey(readGateInputs(root, { PLAN_GATES_NO_REUSE: '1' }), 'g', ['node', 'gate.mjs']), key(),
    'the reuse switch itself is not an input')
})

test('verify-plan --run reuses a passed gate when only plan files changed', (t) => {
  const fixture = createReuseFixture(t)
  const first = fixture.run()
  assert.equal(first.status, 0, first.stderr)
  assert.equal(fixture.runs(), 1)
  const firstGate = fixture.evidence().gates['fixture-demo']
  assert.equal(firstGate.status, 'passed')
  assert.equal(firstGate.reused, false)
  assert.match(firstGate.reuse_key, /^sha256:[0-9a-f]{64}$/)
  const firstHead = fixture.git('rev-parse', 'HEAD')

  // Plan and evidence edits, committed on main: HEAD and its merge base with main move.
  fixture.writePlan(fixture.contract, 'verification_complete', '\nNotes from the first closure.\n')
  fixture.git('add', 'docs/plan')
  fixture.git('commit', '-qm', 'plan evidence')
  const second = fixture.run()
  assert.equal(second.status, 0, second.stderr)
  assert.equal(fixture.runs(), 1, 'the gate did not run again')
  assert.match(second.stdout, /fixture-demo: reused/)
  const gate = fixture.evidence().gates['fixture-demo']
  assert.equal(gate.status, 'passed')
  assert.equal(gate.reused, true)
  assert.equal(gate.reuse_key, firstGate.reuse_key)
  assert.deepEqual(gate.command, ['node', 'tests/gate.mjs'])
  assert.equal(gate.reused_from.plan, 'docs/plan/fixture-plan.md')
  assert.equal(gate.reused_from.plan_id, 'fixture-plan')
  assert.equal(gate.reused_from.git_head, firstHead)
  assert.equal(gate.reused_from.started_at, firstGate.started_at)
  assert.equal(gate.reused_from.completed_at, firstGate.completed_at)
  assert.ok(gate.reused_from.invocation.includes('--run'))
  assert.ok(Date.parse(gate.reused_at) >= Date.parse(firstGate.completed_at))
})

test('change and plan share complete passes, including failure invalidation', (t) => {
  const f = createReuseFixture(t)
  const change = (...args) => spawnSync(process.execPath, ['scripts/ci/verify-change.mjs', '--run', '--base', f.contract.base_ref, ...args], { cwd: f.root, encoding: 'utf8' })
  let result = change()
  assert.equal(result.status, 0, result.stderr)
  result = f.run()
  assert.equal(result.status, 0, result.stderr)
  assert.equal(f.runs(), 1, 'verify-plan must reuse the verify-change run')
  assert.ok(f.evidence().gates['fixture-demo'].reused_from.invocation.includes('scripts/ci/verify-change.mjs'))
  f.write('node_modules/gate-fail', '')
  assert.equal(change('--no-reuse').status, 1)
  rmSync(join(f.root, 'node_modules/gate-fail'))
  assert.equal(f.run().status, 0)
  assert.equal(f.runs(), 3, 'a forced failure invalidates the earlier pass')
})

test('a single repo-fast gate shares its receipt with verify-change and force executes the worker', (t) => {
  const f = createReuseFixture(t, { gate: 'repo-fast', migrationBase: true })
  rmSync(join(f.root, 'docs/plan'), { recursive: true }) // this standalone run enrolls no plans
  // The public verify command builds the Go workspace directly. Exercise the
  // receipt owner here without requiring a Go checkout in the harness fixture.
  f.write('scripts/ci/single-gate.mjs', `
    import { loadPlanGateRegistry, runGates } from './plan-harness-lib.mjs'
    const root = process.cwd()
    const force = process.argv.includes('--force')
    const results = await runGates(root, ['repo-fast'], loadPlanGateRegistry(root), {
      enabled: !force, forceRepoSteps: force, origin: 'pnpm verify', invocation: process.argv,
    }, 'HEAD')
    if (results['repo-fast'].status !== 'passed') process.exitCode = 1
  `)
  const path = 'packages/contracts/verification/plan-gates.json', reg = loadPlanGateRegistry(f.root)
  reg.gates['repo-fast'].command = ['pnpm','verify']
  f.write(path, JSON.stringify(reg))
  f.git('add', 'scripts/ci')
  f.write('node_modules/bin/pnpm', `#!/bin/sh
if [ "$1" = --version ]; then echo 1; exit; fi
[ "$1" = verify ] && [ -n "$PLAN_GATE_REPO_FAST_WORKER" ] || exit 1
[ -z "$PW_THEME_DEMO_CONFIG$PW_CART_HTTP_TEST$WP_CLI_CONTAINER$MERQA_V2_JOBS_SMOKE$MOLLIE_WIRE_UPDATE" ] || exit 13
echo "$PLAN_GATE_REPO_FAST_WORKER" >> node_modules/workers
echo 'fixture step output'
exec node tests/gate.mjs`)
  execFileSync('chmod', ['+x', join(f.root, 'node_modules/bin/pnpm')])
  const env = { ...process.env, PW_THEME_DEMO_CONFIG: 'unused-fixture', PW_CART_HTTP_TEST: '1', WP_CLI_CONTAINER: 'sentinel', MERQA_V2_JOBS_SMOKE: '1', MOLLIE_WIRE_UPDATE: '1', PATH: join(f.root, 'node_modules/bin') + ':' + process.env.PATH }
  const run = (file, ...args) => spawnSync(process.execPath, [`scripts/ci/${file}.mjs`, ...args], { cwd: f.root, encoding: 'utf8', env })
  const standalone = run('single-gate')
  assert.equal(standalone.status, 0, standalone.stderr)
  assert.match(standalone.stdout, /fixture step output/)
  const hit = run('verify-change', '--run', '--base', f.contract.base_ref)
  assert.equal(hit.status, 0, hit.stderr)
  assert.match(hit.stdout, /repo-fast: reused/)
  assert.equal(run('single-gate', '--force').status, 0)
  assert.equal(readFileSync(join(f.root, 'node_modules/workers'), 'utf8'), 'run\nforce\n')
})

test('disjoint changes need no receipt; a tracked edit during the run earns none', (t) => {
  const f = createReuseFixture(t, { gate: 'bridge-woo' })
  const path = 'packages/contracts/verification/plan-gates.json'
  const reg = loadPlanGateRegistry(f.root)
  reg.gates['bridge-woo'].disjoint_paths = ['docs/plan/**', 'apps/bridge/v2/includes/*.php']
  reg.change_classes.v2 = { paths: ['apps/bridge/v2/**'], gates: [] }
  reg.change_classes.v1 = { paths: ['apps/bridge/scripts/**'], gates: ['bridge-woo'] }
  f.write(path, JSON.stringify(reg))
  f.write('.gitignore', 'node_modules/\ntmp/\n__pycache__/\n')
  f.write('apps/bridge/v2/includes/Stock.php', '<?php')
  f.write('apps/bridge/scripts/matrix_target.py', 'site = "s1"\n')
  const gate = 'tests/gate.mjs'
  f.write(gate, `import {writeFileSync} from 'node:fs';
    mkdirSync('apps/bridge/scripts/__pycache__',{recursive:true});
    writeFileSync('apps/bridge/scripts/__pycache__/ignored.log','ignored output');
    if (existsSync('node_modules/mutate')) appendFileSync('apps/bridge/scripts/matrix_target.py','# changed\\n');\n` + readFileSync(join(f.root, gate), 'utf8'))
  f.git('add', path, '.gitignore', gate, 'apps/bridge'); f.git('commit', '-qm', 'register sources')
  const change = (...args) => spawnSync(process.execPath, ['scripts/ci/verify-change.mjs', '--run', '--base', 'HEAD', ...args], { cwd: f.root, encoding: 'utf8' })
  f.write('apps/bridge/v2/includes/Stock.php', '<?php // changed')
  assert.match(change('--no-reuse').stdout, /bridge-woo: not applicable/)
  assert.equal(f.runs(), 0)
  f.write('apps/bridge/scripts/matrix_target.py', 'site = "min"\n')
  assert.equal(change().status, 0)
  assert.equal(f.runs(), 1)
  assert.equal(f.stored().length, 1, 'new ignored output must not invalidate a pass')
  assert.equal(change().status, 0)
  assert.equal(f.runs(), 1, 'the same source reuses the pass')
  f.git('add', 'apps/bridge/scripts/matrix_target.py'); f.git('commit', '-qm', 'fixture edit')
  assert.match(change().stdout, /bridge-woo: not applicable/)
  assert.equal(f.runs(), 1)
  f.write('apps/bridge/scripts/matrix_target.py', 'site = "demo"\n')
  f.write('node_modules/mutate', '')
  const mutated = change()
  assert.equal(mutated.status, 0, mutated.stderr)
  assert.equal(f.runs(), 2)
  assert.match(mutated.stdout, /pass not stored/)
  assert.equal(f.stored().length, 1, 'mid-run tracked edit must not earn a receipt')
})

test('verify-plan --run reruns a gate after a source change', (t) => {
  const fixture = createReuseFixture(t)
  assert.equal(fixture.run().status, 0)
  fixture.write('src/a.txt', 'changed after the pass\n')
  const result = fixture.run()
  assert.equal(result.status, 0, result.stderr)
  assert.equal(fixture.runs(), 2)
  assert.doesNotMatch(result.stdout, /fixture-demo: reused/)
  assert.equal(fixture.evidence().gates['fixture-demo'].reused, false)
})

test('verify-plan --run never stores a failed gate', (t) => {
  const fixture = createReuseFixture(t)
  fixture.write('node_modules/gate-fail', '')
  assert.equal(fixture.run().status, 1)
  assert.equal(fixture.runs(), 1)
  assert.deepEqual(fixture.stored(), [])
  rmSync(join(fixture.root, 'node_modules/gate-fail'))
  const retry = fixture.run()
  assert.equal(retry.status, 0, retry.stderr)
  assert.equal(fixture.runs(), 2, 'the same key runs again after a failure')
  assert.equal(fixture.run().status, 0)
  assert.equal(fixture.runs(), 2, 'the later pass was stored')
})

test('a corrupt receipt cannot authorize a pass', (t) => {
  const f = createReuseFixture(t)
  const run = () => { const r = f.run(); assert.equal(r.status, 0, r.stderr) }
  run()
  const [path] = f.stored()
  const record = JSON.parse(readFileSync(path, 'utf8'))
  record.git_head = 'f'.repeat(40)
  writeFileSync(path, JSON.stringify(record))
  run()
  assert.equal(f.runs(), 2)
  run()
  assert.equal(f.runs(), 2, 'the fresh pass replaced the corrupt receipt')
})

test('verify-plan --run reruns an expired gate pass', (t) => {
  const fixture = createReuseFixture(t)
  assert.equal(fixture.run().status, 0)
  const [file] = fixture.stored()
  const store = openGateStore(fixture.root)
  const record = store.read(JSON.parse(readFileSync(file, 'utf8')).key)
  record.completed_at = new Date(Date.now() - 13 * 3600 * 1000).toISOString()
  record.started_at = record.completed_at
  store.store(record.key, record)
  const result = fixture.run()
  assert.equal(result.status, 0, result.stderr)
  assert.equal(fixture.runs(), 2, 'a 13-hour-old pass of a demo-class gate is not reused')
  assert.match(result.stdout, /fixture-demo: running \(stored pass expired/)
})

test('verify-plan --run --no-reuse always runs gates', (t) => {
  const fixture = createReuseFixture(t)
  assert.equal(fixture.run().status, 0)
  assert.equal(fixture.run(['--no-reuse']).status, 0)
  assert.equal(fixture.runs(), 2)
  assert.equal(fixture.run([], { PLAN_GATES_NO_REUSE: '1' }).status, 0)
  assert.equal(fixture.runs(), 3)
  assert.equal(fixture.run().status, 0)
  assert.equal(fixture.runs(), 3, 'without the switch the fresh pass is reused')
})

test('reused repo-fast reruns the plan metadata check', (t) => {
  const fixture = createReuseFixture(t, { gate: 'repo-fast' })
  fixture.git('add', 'docs/plan')
  fixture.git('commit', '-qm', 'enroll both plans')
  assert.equal(fixture.run().status, 0)
  const reused = fixture.run()
  assert.equal(reused.status, 0, reused.stderr)
  assert.equal(fixture.runs(), 1)
  assert.match(reused.stdout, /repo-fast: reused/)
  assert.match(readFileSync(reused.stdout.match(/; log: (.+\.log)/)[1], 'utf8'), /validated 2 enrolled plan contracts/)

  fixture.git('add', 'docs/plan')
  fixture.git('commit', '-qm', 'pin both enrollment snapshots')
  const recheck = () => spawnSync(process.execPath, ['scripts/ci/verify-plans.mjs'], { cwd: fixture.root, encoding: 'utf8' })
  assert.equal(recheck().status, 0) // newly written plan evidence is a new input
  fixture.git('update-ref', 'refs/remotes/origin/unrelated-push', 'HEAD')
  const again = recheck()
  assert.match(again.stdout, /2 unchanged enrollment inputs/)

  fixture.writeOtherPlan(['repo-fast', 'missing-gate'])
  const broken = fixture.run()
  assert.equal(broken.status, 1)
  assert.equal(fixture.runs(), 1)
  assert.match(broken.stderr, /verification gate failed: repo-fast/)
  const gate = fixture.evidence().gates['repo-fast']
  assert.equal(gate.status, 'failed')
  assert.equal(gate.reused, true)
  assert.deepEqual(gate.recheck.command, ['node', 'scripts/ci/verify-plans.mjs'])
  assert.notEqual(gate.recheck.exit_code, 0)
})

test('plan receipts survive a main advance but recheck the plan owning changed scope', t => {
  const fixture = createReuseFixture(t, { gate: 'repo-fast' })
  const other = 'docs/plan/other.md', markdown = readFileSync(join(fixture.root, other), 'utf8')
  fixture.write(other, markdown.replace('"base_ref": "HEAD"', '"base_ref": "origin/main"'))
  fixture.git('update-ref', 'refs/remotes/origin/main', 'HEAD^')
  fixture.git('add', 'docs/plan'); fixture.git('commit', '-qm', 'enroll two disjoint scopes')
  const recheck = () => execFileSync(process.execPath, ['scripts/ci/verify-plans.mjs'], { cwd: fixture.root, encoding: 'utf8' })
  assert.match(recheck(), /0 unchanged enrollment inputs/)
  // Fetch a newer remote main without changing either enrollment's inputs.
  fixture.git('update-ref', 'refs/remotes/origin/main', 'HEAD')
  assert.match(recheck(), /2 unchanged enrollment inputs/)
  fixture.write('src/new.txt', 'new file under the first plan scope\n')
  assert.match(recheck(), /1 unchanged enrollment inputs/)
  fixture.git('add', 'src/new.txt'); fixture.git('commit', '-qm', 'change scoped source')
  fixture.git('update-ref', 'refs/remotes/origin/main', 'HEAD')
  fixture.write('src/new.txt', 'different bytes at the same path\n')
  assert.match(recheck(), /1 unchanged enrollment inputs/)
  assert.match(recheck(), /2 unchanged enrollment inputs/)
  // The active main-relative plan must also see a *relevant* base change,
  // even when the checked-out tree didn't move during the fetch.
  fixture.git('switch', '-qc', 'upstream')
  fixture.write('other/new.txt', 'remote scope change\n')
  fixture.git('add', 'other/new.txt'); fixture.git('commit', '-qm', 'change remote comparison base')
  fixture.git('switch', '-q', 'main')
  fixture.git('update-ref', 'refs/remotes/origin/main', 'upstream')
  assert.match(recheck(), /1 unchanged enrollment inputs/)
})

test('completed plan accepts reused gate evidence that records its original run', () => {
  const contract = baseContract()
  contract.closure_review = { status: 'passed', reviewer: 'closure-reviewer', notes: 'Reviewed.', source_fingerprint: 'fresh' }
  const reusedFrom = {
    plan: 'docs/plan/earlier.md',
    plan_id: 'earlier',
    invocation: ['node', 'scripts/ci/verify-plan.mjs', 'docs/plan/earlier.md', '--run'],
    git_head: 'b'.repeat(40),
    started_at: '2026-11-28T01:00:00.000Z',
    completed_at: '2026-11-28T01:40:00.000Z',
  }
  const evidence = {
    schema_version: 2,
    plan_id: contract.plan_id,
    base_ref: 'HEAD',
    base_commit: 'a'.repeat(40),
    source_fingerprint: 'fresh',
    source_files: ['AGENTS.md'],
    out_of_scope_files: [],
    gates: {
      'plan-harness': { status: 'passed', command: ['node', '--test', 'scripts/ci/plan-harness.test.mjs'] },
      'repo-fast': {
        status: 'passed',
        command: ['pnpm', 'verify'],
        started_at: reusedFrom.started_at,
        completed_at: reusedFrom.completed_at,
        exit_code: 0,
        reused: true,
        reuse_key: `sha256:${'c'.repeat(64)}`,
        reused_at: '2026-11-28T02:00:00.000Z',
        reused_from: reusedFrom,
      },
    },
    acceptance_cases: fixtureAcceptanceEvidence(contract),
  }
  const validate = () => validatePlan({
    markdown: planMarkdown(contract),
    contract,
    registry,
    changedFiles: ['AGENTS.md'],
    evidence,
    currentFingerprint: { fingerprint: 'fresh', files: ['AGENTS.md'] },
  })
  assert.deepEqual(validate(), [])

  delete evidence.gates['repo-fast'].reused_from
  assert.match(validate().join('\n'), /completion evidence reused gate repo-fast must record its original run/)
  evidence.gates['repo-fast'].reused_from = { ...reusedFrom, completed_at: '' }
  assert.match(validate().join('\n'), /completion evidence reused gate repo-fast must record its original run/)
  evidence.gates['repo-fast'].reused_from = reusedFrom
  evidence.gates['repo-fast'].reuse_key = ''
  assert.match(validate().join('\n'), /completion evidence reused gate repo-fast must record its original run/)
})


test('a P4 closure recorded before the single-store pivot refuses a v1 command and a reused formal matrix', () => {
  const reg=structuredClone(registry), contract=baseContract()
  // The gates as registries before the pivot declared them; plans closed then are still validated against those.
  const former={
    'jobs-woo':{sites:['s1'],command:['pnpm','test:jobs'],p4_command:['node','p4.mjs','jobs-woo'],evidence_paths:['tests/**']},
    'storefront-cart-woo':{command:['node','cart.mjs'],p4_command:['node','p4.mjs','storefront-cart-woo'],evidence_paths:['tests/**']},
    'bridge-v2-woo':{sites:['min','demo','s1'],command:['node','bridge.mjs'],p4_command:['node','bridge.mjs','--p4'],evidence_paths:['tests/**']},
    'payments-local':{command:['node','--version'],evidence_paths:['tests/**']},
  }
  const ids=Object.keys(former)
  const gates={}
  for (const id of [...contract.required_gates,...ids]) {
    if (ids.includes(id)) reg.gates[id]=former[id]
    gates[id]={status:'passed',command:reg.gates[id].p4_command ?? reg.gates[id].command}
  }
  contract.required_gates.push(...ids)
  contract.closure_review={status:'passed',reviewer:'reviewer',notes:'Reviewed.',source_fingerprint:'fresh'}
  const evidence={schema_version:2,plan_id:contract.plan_id,base_ref:'HEAD',base_commit:'a'.repeat(40),source_fingerprint:'fresh',
    source_files:['AGENTS.md'],out_of_scope_files:[],acceptance_cases:fixtureAcceptanceEvidence(contract),gates}
  const check=()=>validatePlan({markdown:planMarkdown(contract),contract,registry:reg,changedFiles:['AGENTS.md'],evidence,currentFingerprint:{fingerprint:'fresh',files:['AGENTS.md']}})
  assert.deepEqual(check(),[])
  for (const id of ids.filter(id=>id!=='payments-local')) {
    gates[id].command=former[id].command
    assert.match(check().join('\n'),new RegExp(`command is stale for gate ${id}`)); gates[id].command=former[id].p4_command
  }
  gates['bridge-v2-woo'].reused=true
  assert.match(check().join('\n'),/requires a fresh isolated run/)
})

// A repository with the real verifier scripts, a gate that counts its runs in an
// ignored file and fails while node_modules/gate-fail exists, and a plan whose
// implementation is committed on main, ready for --run.
function createReuseFixture(t, { gate = 'fixture-demo', migrationBase = false } = {}) {
  const root = mkdtempSync(join(tmpdir(), 'projectw-gate-reuse-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
  const write = (path, content) => {
    mkdirSync(dirname(join(root, path)), { recursive: true })
    writeFileSync(join(root, path), content)
  }
  git('init', '-q', '-b', 'main')
  git('config', 'user.name', 'Plan Harness Test')
  git('config', 'user.email', 'plan-harness@example.invalid')
  write('.gitignore', 'node_modules/\ntmp/\n')
  write('pnpm-workspace.yaml', 'packages:\n')
  for (const file of ['plan-harness-lib.mjs', 'plan-harness-gate-worker.mjs', 'verify-change.mjs', 'verify-plan.mjs', 'verify-plans.mjs', 'verify-cache.mjs', 'plan-gate-reuse.mjs']) {
    write(`scripts/ci/${file}`, '')
    copyFileSync(join(repoRoot, 'scripts/ci', file), join(root, 'scripts/ci', file))
  }
  write('packages/contracts/verification/plan-gates.json', `${JSON.stringify({
    schema_version: 1,
    always_gates: [],
    gates: {
      'bridge-woo': { sites: historicalSites, command: ['node', 'tests/gate.mjs'], evidence_paths: ['tests/**'] },
      'fixture-demo': { command: ['node', 'tests/gate.mjs'], evidence_paths: ['tests/**'] },
      'repo-fast': { command: ['node', 'tests/gate.mjs'], evidence_paths: ['tests/**'] },
    },
    change_classes: {
      source: { paths: ['src/**'], gates: [gate] },
      other: { paths: ['other/**'], gates: [] },
      tooling: { paths: ['.gitignore', '*.yaml', 'README.md', 'docs/**', 'packages/**', 'scripts/**', 'tests/**'], gates: [] },
    },
  }, null, 2)}\n`)
  write('tests/gate.mjs', [
    "import { appendFileSync, existsSync, mkdirSync } from 'node:fs'",
    "mkdirSync('node_modules', { recursive: true })",
    "appendFileSync('node_modules/gate-runs', 'run\\n')",
    "process.exit(existsSync('node_modules/gate-fail') ? 1 : 0)",
    '',
  ].join('\n'))
  write('tests/fixture.test.mjs', "test('fixture acceptance test', () => {})\n")
  write('src/a.txt', 'base\n')
  const contractFor = (planId, scope, changeClass, gates) => {
    const contract = baseContract()
    contract.plan_id = planId
    contract.change_classes = [changeClass]
    contract.scope_paths = [scope]
    contract.required_gates = gates
    contract.acceptance_cases[0].gate = gate
    contract.acceptance_cases[0].tests = [{ file: 'tests/fixture.test.mjs', name: 'fixture acceptance test' }]
    contract.evidence_path = `docs/plan/evidence/${planId}-verification.json`
    return contract
  }
  const writeOtherPlan = (gates, extra = '') => write('docs/plan/other.md', `${planMarkdown(contractFor('other', 'other/**', 'other', gates), 'idle')}${extra}`)
  writeOtherPlan([gate])
  if (migrationBase) {
    copyFileSync(join(repoRoot, 'scripts/ci/check-migrations.mjs'), join(root, 'scripts/ci/check-migrations.mjs'))
    write('db/migrations/000001_initial.up.sql', 'SELECT 1;')
    write('db/migrations/000001_initial.down.sql', 'SELECT 1;')
    write('services/db-migrator/internal/bootstrap/reversibility.json', JSON.stringify({1: {down: true}}))
    write('db/migrations.sum', '')
  }
  git('add', '-A')
  git('commit', '-qm', 'plan base')
  const base = git('rev-parse', 'HEAD')
  if (migrationBase) git('update-ref', 'refs/remotes/origin/main', base)
  write('src/a.txt', 'implementation\n')
  git('add', '-A')
  git('commit', '-qm', 'implementation')
  // Another plan's file, edited and excluded, so that breaking it later leaves this plan valid.
  writeOtherPlan([gate], '\nEdited in the same batch.\n')
  const contract = contractFor('fixture-plan', 'src/**', 'source', [gate])
  contract.base_ref = base
  contract.excluded_paths = [{ path: 'docs/plan/other.md', reason: 'Another plan closed in the same batch.' }]
  const writePlan = (value, status, extra = '') => write('docs/plan/fixture-plan.md', `${planMarkdown(value, status)}${extra}`)
  writePlan(contract, 'verification_complete')
  const cacheDir = gateCacheDirectory(root)
  return {
    root,
    git,
    write,
    contract,
    writePlan,
    writeOtherPlan,
    run: (args = [], env = {}) => spawnSync(
      process.execPath,
      ['scripts/ci/verify-plan.mjs', 'docs/plan/fixture-plan.md', '--run', ...args],
      { cwd: root, encoding: 'utf8', env: { ...process.env, PLAN_GATES_NO_REUSE: '', ...env } },
    ),
    runs: () => {
      const file = join(root, 'node_modules/gate-runs')
      return existsSync(file) ? readFileSync(file, 'utf8').split('\n').filter(Boolean).length : 0
    },
    stored: () => existsSync(cacheDir) ? readdirSync(cacheDir).filter((name) => name.endsWith('.json')).map((name) => join(cacheDir, name)) : [],
    evidence: () => JSON.parse(readFileSync(join(root, contract.evidence_path), 'utf8')),
  }
}

test('a plugin file replaced by a symlink remains in the gate delta', (t) => {
  const root = mkdtempSync(join(tmpdir(), 'projectw-bridge-type-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const file = 'apps/bridge/v2/includes/Unknown.php'
  mkdirSync(dirname(join(root, file)), { recursive: true })
  writeFileSync(join(root, file), '<?php')
  const git = (...args) => execFileSync('git', args, { cwd: root })
  git('init', '-q')
  git('add', '.')
  git('-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', 'commit', '-qm', 'base')
  rmSync(join(root, file))
  symlinkSync('Elsewhere.php', join(root, file))
  assert.deepEqual(collectChangedFiles(root, 'HEAD'), [file])
})
