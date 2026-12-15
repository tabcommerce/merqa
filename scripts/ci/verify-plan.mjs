import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import {
  classifyChangedFiles,
  collectChangedFiles,
  collectPlanChangeSets,
  filterScopedFiles,
  fingerprintFiles,
  gitHead,
  inspectAcceptanceTests,
  inspectPlanPolicies,
  loadPlanGateRegistry,
  parseExecutionStatus,
  parsePlanContract,
  resolveGitRef,
  runGates,
  selectApplicableGates,
  selectPlanGates,
  validatePlan,
  validatePlanUI,
} from './plan-harness-lib.mjs'
import { reuseOptions } from './plan-gate-reuse.mjs'

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const options = parseArgs(process.argv.slice(2))
const planPath = safePath(options.plan)
const markdown = readFileSync(planPath, 'utf8')
const contract = parsePlanContract(markdown)
if (options.bindHead) {
  if (!options.run || contract.landed_commit !== undefined || contract.evidence_binding !== undefined) {
    fail(['--bind-head requires --run on a plan without an existing landing'])
  }
  contract.landed_commit = gitHead(repoRoot)
  contract.evidence_binding = 'landed_tree'
}
const sourceRef = options.sourceRef ? resolveGitRef(repoRoot, options.sourceRef) : ''
if (sourceRef && options.run) fail(['--source-ref cannot be combined with --run'])
// A landed_tree proof is frozen at landing, and so is the registry that classified it: a change
// class or gate registered later could only be satisfied by a run at HEAD == landed_commit.
const frozenRegistryRef = contract.evidence_binding === 'landed_tree' && !options.bindHead &&
  typeof contract.landed_commit === 'string' && /^[0-9a-f]{40}$/.test(contract.landed_commit) ? contract.landed_commit : ''
const registry = loadPlanGateRegistry(repoRoot, frozenRegistryRef || sourceRef)
const executionStatus = parseExecutionStatus(markdown)
const requireTestDeclarations = ['implementation_complete', 'verification_complete', 'closure_review', 'completed'].includes(executionStatus)
const evidencePath = safePath(contract.evidence_path)
const evidence = existsSync(evidencePath) ? JSON.parse(readFileSync(evidencePath, 'utf8')) : undefined
const baseCommit = evidence?.base_commit ?? resolveGitRef(repoRoot, contract.base_ref)
const baseLabel = evidence?.base_commit ? `evidence base_commit of ${contract.evidence_path}` : `base_ref ${contract.base_ref}`
const planRelativePath = relative(repoRoot, planPath)
const evidenceRelativePath = relative(repoRoot, evidencePath)
const metadataPaths = [planRelativePath, evidenceRelativePath]
const policies = inspectPlanPolicies(repoRoot, [planRelativePath])
if (policies.failures.length > 0) fail(policies.failures)
const uiPolicy = { exemption: policies.exemptions[planRelativePath], edited: policies.editedPlans.has(planRelativePath) }
const frozenLanded = contract.evidence_binding === 'landed_tree'
if (frozenLanded && !contract.landed_commit) fail(['plan-contract landed_tree evidence requires landed_commit'])
if (frozenLanded && options.run && gitHead(repoRoot) !== contract.landed_commit) {
  fail(['--run requires HEAD to match landed_commit for landed_tree evidence'])
}
const changeOptions = { contract, baseCommit, baseLabel, sourceRef, frozenLanded, metadataPaths }
const changeSets = collectPlanChangeSets(repoRoot, changeOptions)
if (changeSets.failures.length > 0) fail(changeSets.failures)
const proofRef = frozenLanded ? contract.landed_commit : sourceRef
const acceptanceInspection = inspectAcceptanceTests(repoRoot, contract.acceptance_cases, registry, {
  require_declarations: requireTestDeclarations,
  source_ref: proofRef,
})
const scopedChangedFiles = changeSets.scopedChangedFiles
const currentFingerprint = fingerprintFiles(repoRoot, [...scopedChangedFiles, ...acceptanceInspection.proof_files], proofRef)
const uiFailures = validatePlanUI(contract, executionStatus, changeSets, uiPolicy)
const failures = [...new Set([...uiFailures, ...acceptanceInspection.failures, ...validatePlan({
  markdown,
  contract,
  registry,
  changedFiles: scopedChangedFiles,
  allChangedFiles: changeSets.allChangedFiles,
  landedChangedFiles: changeSets.landedChangedFiles,
  evidence,
  currentFingerprint,
})])]

if (failures.length > 0) fail(failures)

const impact = classifyChangedFiles(scopedChangedFiles, registry)
const selected = selectPlanGates(changeSets, registry, contract, executionStatus === 'completed' ? evidence?.out_of_scope_files : [])
const report = {
  plan: relative(repoRoot, planPath),
  plan_id: contract.plan_id,
  execution_status: parseExecutionStatus(markdown),
  base_ref: contract.base_ref,
  base_commit: baseCommit,
  ...(contract.landed_commit ? { landed_commit: contract.landed_commit } : {}),
  ...(frozenLanded ? { post_landing_scoped_changed_files: changeSets.postLandingScopedChangedFiles } : {}),
  scoped_changed_files: scopedChangedFiles,
  source_fingerprint: currentFingerprint.fingerprint,
  change_classes: impact.change_classes,
  required_gates: selected.gates,
  evidence_path: relative(repoRoot, evidencePath),
}

if (!options.run) {
  if (options.json) console.log(JSON.stringify(report, null, 2))
  else printReport(report)
  process.exit(0)
}

if (executionStatus !== 'verification_complete') {
  fail([`--run requires **Execution Status:** verification_complete; found ${executionStatus}`])
}

requireLandedWorktree(changeSets)
const reuse = {
  ...reuseOptions('verify-plan', options.noReuse),
  plan: planRelativePath,
  plan_id: contract.plan_id,
  source_fingerprint: currentFingerprint.fingerprint,
}
const supplementalV1 = selected.gates.includes('bridge-woo') && !contract.required_gates.includes('bridge-woo')
// Legacy landings record exclusions only from base..landed. A later sibling
// input can disappear without changing either the fingerprint or those exclusions.
if (supplementalV1 && contract.landed_commit && !frozenLanded &&
    !selectPlanGates({ allChangedFiles: changeSets.landedChangedFiles }, registry, contract).gates.includes('bridge-woo')) {
  fail(['supplemental gate depends on unbound post-landing inputs; verify in a matching checkout or declare bridge-woo'])
}
for (const [id, reason] of Object.entries(selected.not_applicable)) console.log(`${id}: not applicable (${reason})`)
const gateResults = await runGates(repoRoot, selected.gates, registry, reuse, supplementalV1 ? baseCommit : undefined)
if (!existsSync(planPath) || readFileSync(planPath, 'utf8') !== markdown) fail(['plan file changed during verification; rerun on a stable tree'])
const finalPolicies = inspectPlanPolicies(repoRoot, [planRelativePath])
if (finalPolicies.failures.length > 0) fail(finalPolicies.failures)
const finalHead = gitHead(repoRoot)
if (frozenLanded && finalHead !== contract.landed_commit) fail(['HEAD changed while verifying a landed plan'])
const finalChangeSets = collectPlanChangeSets(repoRoot, changeOptions)
if (finalChangeSets.failures.length > 0) fail(finalChangeSets.failures)
const finalUIFailures = validatePlanUI(contract, executionStatus, finalChangeSets, {
  exemption: finalPolicies.exemptions[planRelativePath], edited: finalPolicies.editedPlans.has(planRelativePath),
})
if (finalUIFailures.length > 0) fail(finalUIFailures)
requireLandedWorktree(finalChangeSets)
const finalSelection = selectPlanGates(finalChangeSets, registry, contract)
if (JSON.stringify(selected.gates) !== JSON.stringify(finalSelection.gates)) {
  fail(['plan gate selection changed during verification; rerun on a stable tree'])
}
const finalChangedFiles = finalChangeSets.scopedChangedFiles
const finalScopeRangeFiles = finalChangeSets.landedChangedFiles ?? finalChangeSets.allChangedFiles
const finalScopeRangeScoped = new Set(filterScopedFiles(finalScopeRangeFiles, contract.scope_paths ?? []))
const finalOutOfScopeFiles = finalScopeRangeFiles.filter((file) => !finalScopeRangeScoped.has(file))
const finalAcceptanceInspection = inspectAcceptanceTests(repoRoot, contract.acceptance_cases, registry, {
  require_declarations: true,
  source_ref: proofRef,
})
if (finalAcceptanceInspection.failures.length > 0) fail(finalAcceptanceInspection.failures)
const finalFingerprint = fingerprintFiles(repoRoot, [...finalChangedFiles, ...finalAcceptanceInspection.proof_files], proofRef)
if (currentFingerprint.fingerprint !== finalFingerprint.fingerprint) fail(['plan inputs changed during verification; rerun on a stable tree'])
const finalImpact = classifyChangedFiles(finalChangedFiles, registry)
const generatedEvidence = {
  schema_version: 2,
  plan_id: contract.plan_id,
  git_head: finalHead,
  generated_at: new Date().toISOString(),
  base_ref: contract.base_ref,
  base_commit: baseCommit,
  ...(contract.landed_commit ? { landed_commit: contract.landed_commit } : {}),
  changed_files: finalChangedFiles,
  source_files: finalFingerprint.files,
  source_fingerprint: finalFingerprint.fingerprint,
  out_of_scope_files: finalOutOfScopeFiles,
  change_classes: finalImpact.change_classes,
  gates: gateResults,
  not_applicable: selected.not_applicable,
  acceptance_cases: finalAcceptanceInspection.bindings,
}
mkdirSync(dirname(evidencePath), { recursive: true })
writeFileSync(evidencePath, `${JSON.stringify(generatedEvidence, null, 2)}\n`)

const failedGates = Object.entries(gateResults).filter(([, result]) => result.status !== 'passed')
if (failedGates.length > 0) fail(failedGates.map(([gate]) => `verification gate failed: ${gate}`))

const reusedGates = Object.entries(gateResults).filter(([, result]) => result.reused)
if (reusedGates.length > 0) {
  console.log(`Reused gates: ${reusedGates.map(([gate, result]) => `${gate} (passed ${result.reused_from.completed_at} for ${result.reused_from.plan})`).join(', ')}; --no-reuse runs them again`)
}
console.log(`Plan verification evidence written to ${relative(repoRoot, evidencePath)}`)

function parseArgs(args) {
  const options = { plan: '', json: false, run: false, sourceRef: '', noReuse: false }
  for (let index = 0; index < args.length; index += 1) {
    const argument = args[index]
    if (argument === '--') continue
    if (argument === '--json') options.json = true
    else if (argument === '--run') options.run = true
    else if (argument === '--bind-head') options.bindHead = true
    else if (argument === '--no-reuse') options.noReuse = true
    else if (argument === '--source-ref') {
      options.sourceRef = args[index + 1] ?? ''
      index += 1
      if (!options.sourceRef) fail(['--source-ref requires a git ref'])
    }
    else if (!options.plan) options.plan = argument
    else fail([`unknown argument ${argument}`])
  }
  if (!options.plan) fail(['usage: verify-plan.mjs <docs/plan/plan.md> [--json] [--run [--no-reuse] [--bind-head]] [--source-ref <ref>]'])
  return options
}

function safePath(path) {
  if (!path || path.startsWith('/') || path.split('/').includes('..')) fail([`unsafe repository-relative path ${path}`])
  const absolute = resolve(repoRoot, path)
  if (absolute !== repoRoot && !absolute.startsWith(`${repoRoot}/`)) fail([`path escapes repository root: ${path}`])
  return absolute
}

function printReport(report) {
  console.log(`Plan: ${report.plan_id} (${report.execution_status})`)
  if (report.landed_commit) {
    console.log(`Landed commit: ${report.landed_commit} (${frozenLanded ? 'proof frozen at landing' : 'scope checked against base..landed_commit'})`)
    for (const file of report.post_landing_scoped_changed_files ?? []) console.log(`Post-landing scope change (informational): ${file}`)
  }
  console.log(`Scoped changed files: ${report.scoped_changed_files.length}`)
  console.log(`Change classes: ${report.change_classes.join(', ')}`)
  console.log(`Required gates: ${report.required_gates.join(', ')}`)
  console.log(`Source fingerprint: ${report.source_fingerprint}`)
  console.log(`Evidence: ${report.evidence_path}`)
}

function requireLandedWorktree(changes) {
  if (!frozenLanded) return
  if (options.bindHead && collectChangedFiles(repoRoot, contract.landed_commit).length) {
    fail(['--bind-head requires a clean candidate, including plan metadata'])
  }
  // Gates execute in the worktree, so do not attribute newer source or tests to the landed tree.
  if (changes.postLandingScopedChangedFiles.length > 0 ||
      fingerprintFiles(repoRoot, currentFingerprint.files).fingerprint !== currentFingerprint.fingerprint) {
    fail([`--run requires the landed scope and proof files to match ${proofRef}; run from a matching checkout`])
  }
  const dirty = changes.postLandingChangedFiles
  if (dirty.length && registry.gates['bridge-woo']?.disjoint_paths && selectApplicableGates(dirty, registry).gates.includes('bridge-woo')) {
    fail([`--run requires v1 inputs to match the landed tree; dirty files: ${dirty.join(', ')}`])
  }
}

function fail(messages) {
  for (const message of messages) console.error(`Plan Harness: ${message}`)
  process.exit(1)
}
