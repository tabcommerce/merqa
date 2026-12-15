import { execFileSync } from 'node:child_process'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import {
  selectApplicableGates,
  collectChangedFiles,
  loadPlanGateRegistry,
  resolveGitRef,
  runGates,
  validateRegistry,
} from './plan-harness-lib.mjs'
import { reuseOptions } from './plan-gate-reuse.mjs'

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const options = parseArgs(process.argv.slice(2))
const registry = loadPlanGateRegistry(repoRoot)
const registryFailures = validateRegistry(registry)
if (registryFailures.length > 0) fail(registryFailures)

const baseCommit = resolveGitRef(repoRoot, options.base)
const files = collectChangedFiles(repoRoot, baseCommit)
if (files.some(file => file.startsWith('db/') || file.startsWith('packages/go/platform/schemaversion/') || file === 'scripts/ci/check-migrations.mjs')) {
  execFileSync(process.execPath, ['scripts/ci/check-migrations.mjs', '--base', baseCommit], {cwd: repoRoot, stdio: ['ignore', 'pipe', 'inherit']})
}
const reuse = reuseOptions('verify-change', options.noReuse)
const impact = selectApplicableGates(files, registry)
const report = { base_ref: options.base, changed_files: files, ...impact }

if (options.json) console.log(JSON.stringify(report, null, 2))
else printReport(report, registry)

if (impact.unmatched_files.length > 0) {
  fail(['changed files have no registered change class; update plan-gates.json before completion'])
}

if (options.run) {
  const results = await runGates(repoRoot, impact.gates, registry, {
    ...reuse,
    origin: `verify:change --base ${baseCommit}`,
  }, baseCommit)
  const failed = Object.entries(results).filter(([, result]) => result.status !== 'passed')
  if (failed.length > 0) fail(failed.map(([gate]) => `verification gate failed: ${gate}`))
}

function parseArgs(args) {
  const options = { base: 'HEAD', json: false, run: false }
  for (let index = 0; index < args.length; index += 1) {
    if (args[index] === '--') continue
    if (args[index] === '--base') {
      options.base = args[index + 1]
      if (!options.base) fail(['--base requires a Git ref'])
      index += 1
    } else if (args[index] === '--json') options.json = true
    else if (args[index] === '--run') options.run = true
    else if (args[index] === '--no-reuse') options.noReuse = true
    else fail([`unknown argument ${args[index]}`])
  }
  return options
}

function printReport(report, registry) {
  console.log(`Changed files: ${report.changed_files.length}`)
  console.log(`Change classes: ${report.change_classes.join(', ') || '<none>'}`)
  console.log('Required gates:')
  for (const gate of report.gates) console.log(`- ${gate}: ${registry.gates[gate].description}`)
  for (const [gate, reason] of Object.entries(report.not_applicable)) console.log(`${gate}: not applicable (${reason})`)
  if (report.unmatched_files.length > 0) {
    console.log('Unmatched files:')
    for (const file of report.unmatched_files) console.log(`- ${file}`)
  }
}

function fail(messages) {
  for (const message of messages) console.error(`Plan Harness: ${message}`)
  process.exit(1)
}
