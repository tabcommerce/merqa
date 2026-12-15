import { createHash } from 'node:crypto'
import { appendFileSync, chmodSync, createReadStream, existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, statSync, writeFileSync } from 'node:fs'
import { join, resolve, sep } from 'node:path'
import { spawn, spawnSync } from 'node:child_process'
import { availableParallelism } from 'node:os'
import { pipeline } from 'node:stream/promises'
import { isDeepStrictEqual } from 'node:util'
import { Worker } from 'node:worker_threads'

import { offlineEnvironment } from './verify-cache.mjs'
import { findReusablePass, gateReuseKey, gateReusePolicy, gateTarget, openGateStore, readGateInputs } from './plan-gate-reuse.mjs'

const planContractOpening = /```json[ \t]+plan-contract[ \t]*\r?\n/
const allowedPlanStatuses = new Set([
  'idle',
  'implementing',
  'implementation_complete',
  'verification_complete',
  'closure_review',
  'completed',
  'blocked',
])

const allowedInvariantTypes = new Set(['safety', 'correctness', 'liveness'])
const allowedRiskStatuses = new Set(['open', 'mitigated', 'accepted'])
const allowedStateClasses = new Set(['terminal', 'transient', 'blocked'])
const allowedResolverModes = new Set(['automatic', 'manual'])

export function loadPlanGateRegistry(repoRoot, sourceRef = '') {
  const path = 'packages/contracts/verification/plan-gates.json'
  const source = sourceRef
    ? readRepositoryFileAtRef(repoRoot, sourceRef, path)
    : readFileSync(resolve(repoRoot, path), 'utf8')
  if (source == null) throw new Error(`missing verification registry at ${sourceRef || 'working tree'}`)
  return JSON.parse(source)
}

export function parsePlanContract(markdown) {
  const matches = [...markdown.matchAll(/```json[ \t]+plan-contract[ \t]*\r?\n([\s\S]*?)\r?\n```/g)]
  if (matches.length !== 1) {
    throw new Error(`executable plan must contain exactly one fenced \`json plan-contract\` block; found ${matches.length}`)
  }

  try {
    return JSON.parse(matches[0][1])
  } catch (error) {
    throw new Error(`invalid plan-contract JSON: ${error.message}`)
  }
}

export function parseExecutionStatus(markdown) {
  const match = markdown.match(/^\*\*Execution Status:\*\*[ \t]*([^\r\n]+)$/m)
  if (!match) throw new Error('plan is missing **Execution Status:**')
  return match[1].trim()
}

export function parseTaskStatuses(markdown) {
  const tasks = []
  const headings = [...markdown.matchAll(/^### Task\s+([^\r\n]+)$/gm)]
  for (let index = 0; index < headings.length; index += 1) {
    const start = headings[index].index + headings[index][0].length
    const end = headings[index + 1]?.index ?? markdown.length
    const body = markdown.slice(start, end)
    const status = body.match(/^\*\*Status:\*\*[ \t]*([^\r\n]+)$/m)?.[1]?.trim()
    tasks.push({ task: headings[index][1].trim(), status: status ?? '' })
  }
  return tasks
}

export function validateRegistry(registry) {
  const failures = []
  if (registry?.schema_version !== 1) failures.push('verification registry schema_version must be 1')
  if (!isObject(registry?.gates) || Object.keys(registry.gates).length === 0) {
    failures.push('verification registry must declare gates')
  }
  if (!isObject(registry?.change_classes) || Object.keys(registry.change_classes).length === 0) {
    failures.push('verification registry must declare change_classes')
  }

  const gateIds = new Set(Object.keys(registry?.gates ?? {}))
  for (const gate of registry?.always_gates ?? []) {
    if (!gateIds.has(gate)) failures.push(`always gate ${gate} is not registered`)
  }
  for (const [id, gate] of Object.entries(registry?.gates ?? {})) {
    if (!Array.isArray(gate.command) || gate.command.length === 0 || gate.command.some((part) => typeof part !== 'string')) {
      failures.push(`gate ${id} must declare a non-empty string command array`)
    }
    if (!nonEmptyStrings(gate.evidence_paths)) failures.push(`gate ${id} must declare evidence_paths`)
    if (gate.trigger_paths !== undefined && (id !== 'bridge-woo' || !nonEmptyStrings(gate.trigger_paths))) {
      failures.push(`gate ${id} has invalid frozen v1 trigger_paths`)
    }
    // Registries from before the single-store pivot named the Woo matrix sites a gate reserved.
    if (gate.sites !== undefined && (!nonEmptyStrings(gate.sites) || new Set(gate.sites).size !== gate.sites.length)) {
      failures.push(`gate ${id} sites must be distinct names`)
    }
  }
  for (const [id, changeClass] of Object.entries(registry?.change_classes ?? {})) {
    if (!nonEmptyStrings(changeClass.paths)) failures.push(`change class ${id} must declare path patterns`)
    if (!Array.isArray(changeClass.gates)) failures.push(`change class ${id} must declare gates`)
    for (const gate of changeClass.gates ?? []) {
      if (!gateIds.has(gate)) failures.push(`change class ${id} references unknown gate ${gate}`)
    }
  }
  return failures
}

function matchesChangeClass(file, rule) {
  return !rule.exclude_files?.includes(file) && rule.paths.some(pattern => matchGlob(file, pattern))
}

export function classifyChangedFiles(files, registry) {
  const normalizedFiles = [...new Set(files.map(normalizePath))].sort()
  const filesByClass = {}
  const matchedFiles = new Set()
  const gates = new Set(registry.always_gates ?? [])
  const frozen = registry.gates['bridge-woo']

  for (const [classId, changeClass] of Object.entries(registry.change_classes ?? {})) {
    const matching = normalizedFiles.filter(file => matchesChangeClass(file, changeClass))
    if (matching.length === 0) continue
    filesByClass[classId] = matching
    matching.forEach((file) => matchedFiles.add(file))
    for (const gate of changeClass.gates) gates.add(gate)
  }
  // Keep the conservative rule for enrollment snapshots written before
  // the frozen matrix had an explicit trigger list. Receipt fingerprints
  // still cover shared inputs even when those inputs alone select no v1 run.
  if (frozen?.trigger_paths) {
    if (normalizedFiles.some(file => frozen.trigger_paths.some(path => matchGlob(file, path)))) gates.add('bridge-woo')
    else gates.delete('bridge-woo')
  } else if (frozen?.disjoint_paths &&
      normalizedFiles.some(file => !isFrozenV1DisjointPath(file, registry))) gates.add('bridge-woo')

  return {
    change_classes: Object.keys(filesByClass).sort(),
    gates: [...gates].sort(),
    files_by_class: sortObject(filesByClass),
    unmatched_files: normalizedFiles.filter((file) => !matchedFiles.has(file)),
  }
}

// This is a repository-source boundary only, not a decision about a live
// environment or a receipt. Positive v1 rules always beat a disjoint path.
export function isFrozenV1DisjointPath(file, registry) {
  const disjoint = registry.gates['bridge-woo']?.disjoint_paths ?? []
  return disjoint.some(pattern => matchGlob(file, pattern)) &&
    !Object.values(registry.change_classes).some(rule => rule.gates.includes('bridge-woo') &&
      matchesChangeClass(file, rule))
}

// Applicability is a property of the complete source delta and plan. Only an
// applicable gate needs the live matrix generation and a reusable receipt.
export function selectApplicableGates(files, registry, { contract } = {}) {
  const impact = classifyChangedFiles(files, registry)
  const gates = new Set([...(contract?.required_gates ?? []),
    ...(contract?.acceptance_cases ?? []).map(c => c.gate).filter(Boolean), ...impact.gates])
  const notApplicable = {}
  const frozen = registry.gates['bridge-woo']
  if ((frozen?.trigger_paths || frozen?.disjoint_paths) && !gates.has('bridge-woo')) {
    if (frozen.trigger_paths || !impact.unmatched_files.length) {
      notApplicable['bridge-woo'] = 'No changed v1 inputs or explicit v1 requirement'
    } else gates.add('bridge-woo')
  }
  return { ...impact, gates: [...gates], not_applicable: notApplicable }
}

// Only frozen v1 can impose an obligation outside the plan's declared scope.
// Older registries selected plan gates by scoped inputs alone.
export function selectPlanGates({ allChangedFiles, landedChangedFiles }, registry, contract, recordedExclusions = []) {
  const gates = [...(contract.required_gates ?? [])]
  const frozen = registry.gates['bridge-woo']
  if (!frozen?.trigger_paths && !frozen?.disjoint_paths) return { gates, not_applicable: {} }
  const files = [...allChangedFiles, ...(landedChangedFiles ?? []), ...recordedExclusions]
  const selected = selectApplicableGates(files, registry, { contract })
  if (selected.gates.includes('bridge-woo') && !gates.includes('bridge-woo')) gates.push('bridge-woo')
  return { gates, not_applicable: selected.not_applicable }
}

export function inspectAcceptanceTests(repoRoot, acceptanceCases, registry, options = {}) {
  const failures = []
  const proofFiles = new Set()
  const bindings = {}
  // Test files at the source ref, read in one batch.
  const atRef = new Map()
  if (options.source_ref) {
    const files = [...new Set((acceptanceCases ?? [])
      .filter((acceptanceCase) => acceptanceCase?.kind === 'automated' && Array.isArray(acceptanceCase.tests))
      .flatMap((acceptanceCase) => acceptanceCase.tests.map((reference) => normalizePath(reference?.file ?? '')))
      .filter(Boolean))]
    readRepositoryFilesAtRef(repoRoot, options.source_ref, files).forEach((content, index) => atRef.set(files[index], content == null ? null : content.toString('utf8')))
  }

  for (const acceptanceCase of acceptanceCases ?? []) {
    if (acceptanceCase?.kind !== 'automated') continue
    const tests = Array.isArray(acceptanceCase.tests) ? acceptanceCase.tests : []
    const gate = registry?.gates?.[acceptanceCase.gate]
    const evidencePaths = Array.isArray(gate?.evidence_paths) ? gate.evidence_paths : []
    const caseBindings = []
    for (const reference of tests) {
      const file = normalizePath(reference?.file ?? '')
      const name = typeof reference?.name === 'string' ? reference.name.trim() : ''
      if (!file || !name) continue
      if (!evidencePaths.some((pattern) => matchGlob(file, pattern))) {
        failures.push(`automated acceptance case ${acceptanceCase.id} test ${file} is not covered by gate ${acceptanceCase.gate} evidence_paths`)
        continue
      }
      proofFiles.add(file)
      const source = options.source_ref ? atRef.get(file) : readWorkingTreeFile(repoRoot, file)
      if (source == null) {
        if (options.require_declarations) failures.push(`automated acceptance case ${acceptanceCase.id} references missing test file ${file}`)
        continue
      }
      if (!sourceDeclaresTest(source, name)) {
        if (options.require_declarations) failures.push(`automated acceptance case ${acceptanceCase.id} references missing test ${file}#${name}`)
        continue
      }
      caseBindings.push({ file, name })
    }
    bindings[acceptanceCase.id] = {
      gate: acceptanceCase.gate,
      tests: caseBindings,
    }
  }

  return {
    failures: [...new Set(failures)],
    proof_files: [...proofFiles].sort(),
    bindings: sortObject(bindings),
  }
}

export function filterScopedFiles(files, scopePaths) {
  return [...new Set(files.map(normalizePath))]
    .filter((file) => scopePaths.some((pattern) => matchGlob(file, pattern)))
    .sort()
}

export function matchGlob(file, pattern) {
  const normalizedFile = normalizePath(file)
  const normalizedPattern = normalizePath(pattern)
  let expression = '^'
  for (let index = 0; index < normalizedPattern.length; index += 1) {
    const character = normalizedPattern[index]
    if (character === '*') {
      if (normalizedPattern[index + 1] === '*') {
        expression += '.*'
        index += 1
      } else {
        expression += '[^/]*'
      }
    } else if (character === '?') {
      expression += '[^/]'
    } else {
      expression += escapeRegExp(character)
    }
  }
  expression += '$'
  return new RegExp(expression).test(normalizedFile)
}

const uiDirectory = /^(?:apps\/[^/]+\/web\/src\/|apps\/admin\/src\/(?:app|locales)\/|packages\/web\/)/
const renderFile = /\.(?:tsx|jsx|svelte|vue|css|scss)$/
const localeFile = /^apps\/[^/]+\/(?:web\/)?src\/locales\/|(?:^|\/)internal\/app\/ui\/locales\//
const generatedFrontend = [
  'apps/admin/' + 'src/shared/api/generated/**', // apps/admin api:generate
  'apps/admin/' + 'src/ops/generated/ops-api.ts',
  'apps/forms/internal/app/ui/app.css', // apps/<app>/web/build.mjs
  'apps/klaviyo/internal/app/ui/app.css',
  'apps/migration/internal/app/ui/app.css',
  'apps/reviews/internal/app/ui/app.css',
  'apps/shippo/internal/app/ui/app.css',
  'packages/go/domain/storefront/account/dist/account.css', // packages/web builds
  'packages/go/domain/storefront/checkout/dist/checkout.css',
  'packages/go/domain/storefront/checkout/dist/checkout-payment.css',
  'packages/go/starter/theme/assets/theme.css',
  'services/cli/internal/http/routes/editor/dist/editor.css',
  'services/cli/internal/modules/appext/sample/reviews/assets/reviews.css', // byte-checked copy of the app extension
  'services/discount-app/internal/app/ui/loom.css', // packages/web/app-ui/build.mjs
]

function isHandwrittenFrontend(path, scope = false) {
  const normalized = normalizePath(path)
  return (renderFile.test(normalized) || localeFile.test(normalized) ||
    (scope && uiDirectory.test(normalized) && /[?*]/.test(normalized))) &&
    !generatedFrontend.some(pattern => matchGlob(path, pattern))
}

const uiExemptionPath = 'packages/contracts/verification/ui-plan-exemptions.json'
const uiExemptionSeed = 'sha256:9c78e5667fca9d12f9ddd5990679c0f6940125f71d3db4de004bb5e26d7fbdaa'
const contractDigest = value => 'sha256:' + createHash('sha256').update(JSON.stringify(value)).digest('hex')

export function validatePlanUI(contract, status, changes, { exemption, edited = false } = {}) {
  if (status === 'completed' && !edited) return []
  if (contract.ui_plan !== undefined && typeof contract.ui_plan !== 'boolean') {
    return [`${contract.plan_id}: plan-contract ui_plan must be a boolean when declared`]
  }
  const scope = nonEmptyStrings(contract.scope_paths) ? contract.scope_paths : []
  // A scope glob is a declaration, not evidence that any file it covers changed.
  const scopeHits = scope.filter(path => isHandwrittenFrontend(path, true)).map(pattern => `scope_paths: ${pattern}`)
  const implementation = changes.landedChangedFiles ?? changes.scopedChangedFiles
  const changeHits = implementation.filter(path => isHandwrittenFrontend(path))
  if (!scopeHits.length && !changeHits.length) return []
  if (exemption && !edited && exemption === contractDigest(contract)) return []
  if (!exemption && contract.ui_plan === true) return []
  const action = contract.ui_plan === true ? 'keep "ui_plan": true' : 'declare "ui_plan": true or remove those paths and changes'
  const retirement = exemption ? ` and remove the old exemption from ${uiExemptionPath}` : ''
  return [`plan ${contract.plan_id} includes handwritten frontend (${[...scopeHits, ...changeHits].join(', ')}); ${action}${retirement}`]
}

export function inspectPlanPolicies(repoRoot, plans, { repositoryWide = false } = {}) {
  const manifest = readWorkingTreeFile(repoRoot, uiExemptionPath)
  const exemptions = manifest === null ? {} : parseUIExemptions(manifest)
  const editedPlans = new Set()
  const failures = []
  const upstream = spawnSync('git', ['rev-parse', '--verify', '--quiet', 'refs/remotes/origin/main^{commit}'], { cwd: repoRoot, encoding: 'utf8' })
  if (upstream.status !== 0) {
    if (manifest !== null || runGit(repoRoot, ['remote']).split('\n').includes('origin')) {
      failures.push('origin/main is unavailable; fetch origin main before validating sealed plans and UI exemptions')
    }
    return { failures, exemptions, editedPlans }
  }
  const ref = upstream.stdout.trim()
  const fork = runGit(repoRoot, ['merge-base', ref, 'HEAD']).trim()
  if (repositoryWide) {
    // Discovery only sees contracts that still exist in the checkout.
    const changedDocs = gitPaths(repoRoot, ['diff', '--name-only', '--no-ext-diff', '--no-renames', '-z', fork, '--', 'docs/plan'])
    plans = [...new Set([...plans, ...changedDocs.filter(path => path.endsWith('.md'))])]
  }
  const [priorManifest, ...previous] = readRepositoryFilesAtRef(repoRoot, ref, [uiExemptionPath, ...plans])
  const forkPlans = fork === ref ? previous : readRepositoryFilesAtRef(repoRoot, fork, plans)
  if (priorManifest) {
    const priorExemptions = parseUIExemptions(priorManifest.toString('utf8'))
    if (manifest === null) failures.push(`${uiExemptionPath}: keep the manifest with an empty plans object after retiring all entries`)
    for (const [path, fingerprint] of Object.entries(exemptions)) {
      if (!Object.hasOwn(priorExemptions, path)) failures.push(`${uiExemptionPath}: cannot add a UI exemption for ${path}`)
      else if (priorExemptions[path] !== fingerprint) failures.push(`${uiExemptionPath}: cannot change the UI exemption fingerprint for ${path}`)
    }
  } else if (manifest !== null && contractDigest(sortObject(exemptions)) !== uiExemptionSeed) {
    // Only the original migration may introduce a manifest against an older main.
    failures.push(`${uiExemptionPath}: cannot add entries outside the one-time migration seed`)
  }

  const candidateChanges = new Map()
  const physicalRoot = realpathSync(repoRoot)
  for (const [index, plan] of plans.entries()) {
    const baseline = previous[index]?.toString('utf8')
    // Match plan discovery: a symlink is not an enrolled Markdown file.
    const absolute = safeRepoPath(physicalRoot, plan)
    const markdown = lstatSync(absolute, { throwIfNoEntry: false })?.isFile() && realpathSync(absolute) === absolute
      ? readFileSync(absolute, 'utf8') : null
    if (markdown === (baseline ?? null)) continue
    editedPlans.add(plan)
    const current = markdown && planContractOpening.test(markdown) ? parsePlanContract(markdown) : null
    const status = current ? parseExecutionStatus(markdown) : ''
    if (repositoryWide && current && !current.landed_commit) {
      // Historical proof uses the enrollment snapshot, not later candidate commits.
      // Stacked plans start at their own base, not the branch's merge base.
      const path = current.evidence_path
      const evidence = typeof path === 'string' && /^docs\/plan\/[\w./-]+\.json$/.test(path) && !path.split('/').includes('..')
        ? readWorkingTreeFile(repoRoot, path) : null
      const base = (evidence && JSON.parse(evidence).base_commit) || resolveGitRef(repoRoot, current.base_ref)
      if (!candidateChanges.has(base)) candidateChanges.set(base, collectChangedFiles(repoRoot, base))
      const scopedChangedFiles = filterScopedFiles(candidateChanges.get(base), current.scope_paths ?? [])
      failures.push(...validatePlanUI(current, status, { scopedChangedFiles }, { edited: true, exemption: exemptions[plan] }))
    }
    // A fetch may advance the baseline without this branch editing the plan.
    if (markdown === (forkPlans[index]?.toString('utf8') ?? null) || !baseline || !planContractOpening.test(baseline)) continue
    const prior = parsePlanContract(baseline)
    if (parseExecutionStatus(baseline) !== 'completed' && prior.closure_review?.status !== 'passed') continue
    if (!current) {
      // The standalone reset retired the sealed plans in this exact upstream snapshot.
      if (ref === '5f18601922abf36582ae5ebc9aa81fe3f3eb072e' && !lstatSync(absolute, { throwIfNoEntry: false })) continue
      failures.push(`${plan}: cannot remove a sealed plan contract; reopen it as implementing with a reason before deleting or moving it`)
      continue
    }

    const review = current.closure_review
    const sealed = status === 'completed' || review?.status === 'passed'
    const reopened = status === 'implementing' && review?.status === 'pending' &&
      typeof review.notes === 'string' && review.notes.trim() && review.notes.trim() !== prior.closure_review?.notes?.trim()
    const edited = ['scope_paths', 'acceptance_cases'].filter(field => !isDeepStrictEqual(prior[field], current[field]))
    if (reopened || (sealed && edited.length === 0)) continue
    const detail = edited.length ? `changed frozen ${edited.join(' and ')}` : 'reopened without recording a reason'
    failures.push(`${plan}: ${detail} relative to origin/main; set Execution Status to implementing, reset closure_review.status to pending, and explain why in closure_review.notes`)
  }
  return { failures, exemptions, editedPlans }
}

function parseUIExemptions(text) {
  const { plans } = JSON.parse(text)
  if (!isObject(plans)) throw new Error(`${uiExemptionPath}: expected an object of plan paths and fingerprints`)
  return plans
}

export function validatePlan({
  markdown,
  contract,
  registry,
  changedFiles = [],
  allChangedFiles = changedFiles,
  landedChangedFiles,
  evidence,
  currentFingerprint,
}) {
  const failures = [...validateRegistry(registry)]
  let status = ''
  try {
    status = parseExecutionStatus(markdown)
  } catch (error) {
    failures.push(error.message)
  }

  if (status && !allowedPlanStatuses.has(status)) failures.push(`unknown execution status ${status}`)
  if (contract?.schema_version !== 2) failures.push('plan-contract schema_version must be 2')
  requireString(contract, 'plan_id', failures)
  requireString(contract, 'base_ref', failures)
  requireStrings(contract, 'change_classes', failures)
  requireStrings(contract, 'scope_paths', failures)
  requireStrings(contract, 'owned_resources', failures)
  requireStrings(contract, 'entry_points', failures)
  requireStrings(contract, 'required_gates', failures)
  requireString(contract, 'evidence_path', failures)
  if (
    typeof contract?.evidence_path === 'string' &&
    (!contract.evidence_path.startsWith('docs/plan/evidence/') || !contract.evidence_path.endsWith('-verification.json'))
  ) {
    failures.push('plan-contract evidence_path must be a docs/plan/evidence/*-verification.json file')
  }

  const knownClasses = new Set(Object.keys(registry.change_classes ?? {}))
  for (const changeClass of contract?.change_classes ?? []) {
    if (!knownClasses.has(changeClass)) failures.push(`unknown change class ${changeClass}`)
  }
  const knownGates = new Set(Object.keys(registry.gates ?? {}))
  const requiredGates = new Set(contract?.required_gates ?? [])
  for (const gate of contract?.required_gates ?? []) {
    if (!knownGates.has(gate)) failures.push(`unknown required gate ${gate}`)
  }

  const cases = Array.isArray(contract?.acceptance_cases) ? contract.acceptance_cases : []
  if (cases.length === 0) failures.push('plan-contract must declare acceptance_cases')
  const casesById = uniqueObjectsById(cases, 'acceptance case', failures)
  for (const acceptanceCase of cases) {
    requireString(acceptanceCase, 'description', failures, `acceptance case ${acceptanceCase.id ?? '<missing>'}`)
    if (!['automated', 'manual'].includes(acceptanceCase.kind)) {
      failures.push(`acceptance case ${acceptanceCase.id ?? '<missing>'} has invalid kind ${acceptanceCase.kind}`)
    }
    if (acceptanceCase.kind === 'automated') {
      if (!acceptanceCase.gate) failures.push(`automated acceptance case ${acceptanceCase.id ?? '<missing>'} must declare a gate`)
      else if (!knownGates.has(acceptanceCase.gate)) {
        failures.push(`acceptance case ${acceptanceCase.id} references unknown gate ${acceptanceCase.gate}`)
      } else if (!requiredGates.has(acceptanceCase.gate)) {
        failures.push(`automated acceptance case ${acceptanceCase.id} gate ${acceptanceCase.gate} is missing from required_gates`)
      }
      if (!Array.isArray(acceptanceCase.tests) || acceptanceCase.tests.length === 0) {
        failures.push(`automated acceptance case ${acceptanceCase.id ?? '<missing>'} must declare non-empty tests`)
      } else {
        const seenTests = new Set()
        for (const reference of acceptanceCase.tests) {
          requireString(reference, 'file', failures, `automated acceptance case ${acceptanceCase.id ?? '<missing>'} test`)
          requireString(reference, 'name', failures, `automated acceptance case ${acceptanceCase.id ?? '<missing>'} test`)
          const key = `${reference?.file ?? ''}#${reference?.name ?? ''}`
          if (seenTests.has(key)) failures.push(`automated acceptance case ${acceptanceCase.id ?? '<missing>'} repeats test ${key}`)
          seenTests.add(key)
        }
      }
    }
  }

  const invariants = Array.isArray(contract?.invariants) ? contract.invariants : []
  if (invariants.length === 0) failures.push('plan-contract must declare invariants')
  uniqueObjectsById(invariants, 'invariant', failures)
  for (const invariant of invariants) {
    requireString(invariant, 'description', failures, `invariant ${invariant.id ?? '<missing>'}`)
    if (!allowedInvariantTypes.has(invariant.type)) {
      failures.push(`invariant ${invariant.id ?? '<missing>'} has invalid type ${invariant.type}`)
    }
    if (!nonEmptyStrings(invariant.evidence)) {
      failures.push(`invariant ${invariant.id ?? '<missing>'} must reference acceptance evidence`)
    }
    for (const caseId of invariant.evidence ?? []) {
      if (!casesById.has(caseId)) failures.push(`${invariant.id} references unknown acceptance case ${caseId}`)
    }
  }

  const stateModels = Array.isArray(contract?.state_models) ? contract.state_models : []
  if (invariants.some((invariant) => invariant.type === 'liveness') && stateModels.length === 0) {
    failures.push('liveness invariants require non-empty state_models')
  }
  uniqueObjectsById(stateModels, 'state model', failures)
  const entryPoints = new Set((contract?.entry_points ?? []).filter((entryPoint) => typeof entryPoint === 'string'))
  for (const model of stateModels) {
    const modelLabel = model?.id ?? '<missing>'
    requireString(model, 'resource', failures, `state model ${modelLabel}`)
    if (!nonEmptyStrings(model?.source_paths)) failures.push(`state model ${modelLabel} must declare non-empty source_paths`)
    if (!Array.isArray(model?.states) || model.states.length === 0) {
      failures.push(`state model ${modelLabel} must declare non-empty states`)
      continue
    }
    const seenStates = new Set()
    const statesByName = new Map()
    let terminalStates = 0
    for (const state of model.states) {
      const stateName = typeof state?.name === 'string' ? state.name.trim() : ''
      const stateLabel = `${modelLabel}/${stateName || '<missing>'}`
      if (!stateName) failures.push(`state model ${modelLabel} state is missing name`)
      else if (seenStates.has(stateName)) failures.push(`state model ${modelLabel} repeats state ${stateName}`)
      seenStates.add(stateName)
      if (stateName) statesByName.set(stateName, state)
      if (!allowedStateClasses.has(state?.class)) failures.push(`state ${stateLabel} has invalid class ${state?.class}`)
      if (state?.class === 'terminal') terminalStates += 1
      if (!nonEmptyStrings(state?.evidence)) {
        failures.push(`state ${stateLabel} must reference acceptance evidence`)
      }
      const stateCases = []
      for (const caseId of state?.evidence ?? []) {
        if (!casesById.has(caseId)) failures.push(`state ${stateLabel} references unknown acceptance case ${caseId}`)
        else stateCases.push(casesById.get(caseId))
      }
      if (state?.class !== 'terminal') {
        if (!isObject(state?.resolver)) {
          failures.push(`state ${stateLabel} must declare resolver`)
          continue
        }
        if (!allowedResolverModes.has(state.resolver.mode)) failures.push(`state ${stateLabel} has invalid resolver mode ${state.resolver.mode}`)
        if (!entryPoints.has(state.resolver.entry_point)) {
          failures.push(`state ${stateLabel} resolver references unknown entry point ${state.resolver.entry_point ?? '<missing>'}`)
        }
        if (state.resolver.mode === 'automatic' && !stateCases.some((candidate) => candidate.kind === 'automated')) {
          failures.push(`state ${stateLabel} automatic resolver requires automated acceptance evidence`)
        }
        if (state.resolver.mode === 'manual' && !stateCases.some((candidate) => candidate.kind === 'manual')) {
          failures.push(`state ${stateLabel} manual resolver requires manual acceptance evidence`)
        }
      }
    }
    if (terminalStates === 0) failures.push(`state model ${modelLabel} must declare at least one terminal state`)

    const transitions = Array.isArray(model?.transitions) ? model.transitions : []
    if (transitions.length === 0) {
      failures.push(`state model ${modelLabel} must declare non-empty transitions`)
    }
    const seenTransitions = new Set()
    const outgoingCases = new Map()
    const evidencedTransitionEdges = []
    for (const transition of transitions) {
      requireString(transition, 'from', failures, `state model ${modelLabel} transition`)
      requireString(transition, 'event', failures, `state model ${modelLabel} transition`)
      requireString(transition, 'to', failures, `state model ${modelLabel} transition`)
      const transitionLabel = `${transition?.from ?? '<missing>'} --${transition?.event ?? '<missing>'}--> ${transition?.to ?? '<missing>'}`
      const transitionKey = `${transition?.from ?? ''}\u0000${transition?.event ?? ''}\u0000${transition?.to ?? ''}`
      if (seenTransitions.has(transitionKey)) failures.push(`state model ${modelLabel} repeats transition ${transitionLabel}`)
      seenTransitions.add(transitionKey)
      if (transition?.from && !statesByName.has(transition.from)) {
        failures.push(`state model ${modelLabel} transition ${transitionLabel} references unknown from state`)
      }
      if (transition?.to && !statesByName.has(transition.to)) {
        failures.push(`state model ${modelLabel} transition ${transitionLabel} references unknown to state`)
      }
      if (!nonEmptyStrings(transition?.evidence)) {
        failures.push(`state model ${modelLabel} transition ${transitionLabel} must reference acceptance evidence`)
      }
      const transitionCases = []
      for (const caseId of transition?.evidence ?? []) {
        if (!casesById.has(caseId)) failures.push(`state model ${modelLabel} transition ${transitionLabel} references unknown acceptance case ${caseId}`)
        else transitionCases.push(casesById.get(caseId))
      }
      if (transition?.from && statesByName.has(transition.from)) {
        const current = outgoingCases.get(transition.from) ?? []
        current.push(...transitionCases)
        outgoingCases.set(transition.from, current)
      }
      if (transitionCases.length > 0 && statesByName.has(transition?.from) && statesByName.has(transition?.to)) {
        const sourceState = statesByName.get(transition.from)
        const requiredKind = sourceState?.resolver?.mode === 'automatic'
          ? 'automated'
          : sourceState?.resolver?.mode === 'manual'
            ? 'manual'
            : null
        if (requiredKind && transitionCases.some((candidate) => candidate.kind === requiredKind)) {
          evidencedTransitionEdges.push([transition.from, transition.to])
        }
      }
    }
    for (const [stateName, state] of statesByName) {
      if (state.class === 'terminal') continue
      const evidencedCases = outgoingCases.get(stateName) ?? []
      if (evidencedCases.length === 0) {
        failures.push(`state ${modelLabel}/${stateName} has no evidenced outgoing transition`)
      } else if (state.resolver?.mode === 'automatic' && !evidencedCases.some((candidate) => candidate.kind === 'automated')) {
        failures.push(`state ${modelLabel}/${stateName} automatic resolver requires an automated outgoing transition`)
      } else if (state.resolver?.mode === 'manual' && !evidencedCases.some((candidate) => candidate.kind === 'manual')) {
        failures.push(`state ${modelLabel}/${stateName} manual resolver requires a manual outgoing transition`)
      }
    }

    const terminalReachable = new Set(
      [...statesByName]
        .filter(([, state]) => state.class === 'terminal')
        .map(([stateName]) => stateName),
    )
    const predecessors = new Map()
    for (const [from, to] of evidencedTransitionEdges) {
      const current = predecessors.get(to) ?? []
      current.push(from)
      predecessors.set(to, current)
    }
    const frontier = [...terminalReachable]
    while (frontier.length > 0) {
      const stateName = frontier.pop()
      for (const predecessor of predecessors.get(stateName) ?? []) {
        if (terminalReachable.has(predecessor)) continue
        terminalReachable.add(predecessor)
        frontier.push(predecessor)
      }
    }
    for (const [stateName, state] of statesByName) {
      if (state.class !== 'terminal' && !terminalReachable.has(stateName)) {
        failures.push(`state ${modelLabel}/${stateName} cannot reach a terminal state`)
      }
    }
  }

  const risks = Array.isArray(contract?.risks) ? contract.risks : []
  if (!Array.isArray(contract?.risks)) failures.push('plan-contract must declare risks, using an empty array when none remain')
  uniqueObjectsById(risks, 'risk', failures)
  for (const risk of risks) {
    requireString(risk, 'description', failures, `risk ${risk.id ?? '<missing>'}`)
    if (!allowedRiskStatuses.has(risk.status)) failures.push(`risk ${risk.id ?? '<missing>'} has invalid status ${risk.status}`)
    if (risk.status !== 'open') requireString(risk, 'mitigation', failures, `risk ${risk.id ?? '<missing>'}`)
  }

  const impact = classifyChangedFiles(changedFiles, registry)
  const exclusions = Array.isArray(contract?.excluded_paths) ? contract.excluded_paths : []
  const exclusionPatterns = []
  for (const exclusion of exclusions) {
    requireString(exclusion, 'path', failures, 'excluded path')
    requireString(exclusion, 'reason', failures, `excluded path ${exclusion?.path ?? '<missing>'}`)
    if (isSemanticWholeRepositoryExclusion(exclusion?.path)) failures.push(`excluded path ${exclusion.path} is too broad`)
    if (exclusion?.path) exclusionPatterns.push(exclusion.path)
  }
  // A landed plan always audits the frozen range. Only an explicit binding
  // also uses that tree for source proof.
  const landed = contract?.landed_commit !== undefined
  const binding = contract?.evidence_binding
  if (binding !== undefined && binding !== 'landed_tree') {
    failures.push('plan-contract evidence_binding must be landed_tree when declared')
  }
  if (binding === 'landed_tree') {
    if (!landed) failures.push('plan-contract landed_tree evidence requires landed_commit')
    if (evidence && evidence.git_head !== contract.landed_commit) {
      failures.push('landed_tree evidence git_head must match landed_commit')
    }
  }
  let outOfScopeFiles
  if (landed) {
    if (typeof contract.landed_commit !== 'string' || !/^[0-9a-f]{40}$/.test(contract.landed_commit)) {
      failures.push('plan-contract landed_commit must be a full 40-character lowercase commit SHA')
    }
    if (status === 'idle') failures.push('plan-contract landed_commit cannot be set while the plan is idle')
    const scopePaths = Array.isArray(contract.scope_paths) ? contract.scope_paths : []
    const rangeFiles = [...new Set((landedChangedFiles ?? []).map(normalizePath))].sort()
    if (landedChangedFiles === undefined) {
      failures.push('plan-contract landed_commit range base..landed_commit was not resolved')
    } else if (!rangeFiles.some((file) => scopePaths.some((pattern) => matchGlob(file, pattern)))) {
      failures.push(`plan-contract landed_commit ${contract.landed_commit} range contains no in-scope change since the plan base`)
    }
    outOfScopeFiles = rangeFiles.filter((file) => !scopePaths.some((pattern) => matchGlob(file, pattern)))
  } else {
    const scopedSet = new Set(changedFiles)
    outOfScopeFiles = [...new Set(allChangedFiles.map(normalizePath))].filter((file) => !scopedSet.has(file)).sort()
  }
  const recordedOutOfScopeFiles = Array.isArray(evidence?.out_of_scope_files)
    ? [...new Set(evidence.out_of_scope_files.map(normalizePath))].sort()
    : []
  const exclusionMatchFiles = status === 'completed'
    ? [...new Set([...outOfScopeFiles, ...recordedOutOfScopeFiles])]
    : outOfScopeFiles
  // An idle plan has no implementation yet: the diff since its base belongs to
  // other work, so only its structure is checked. Scoped changes still infer
  // classes and gates below, so work that started under an idle plan fails.
  const diffBound = status !== 'idle'
  const unexplainedFiles = outOfScopeFiles.filter(
    (file) => !exclusionPatterns.some((pattern) => matchGlob(file, pattern)),
  )
  if (diffBound && unexplainedFiles.length > 0) {
    const range = landed ? ` in base..landed_commit ${contract.landed_commit}` : ''
    failures.push(`changed files${range} fall outside plan scope without an exclusion reason: ${unexplainedFiles.join(', ')}`)
  }
  for (const pattern of diffBound ? exclusionPatterns : []) {
    if (!exclusionMatchFiles.some((file) => matchGlob(file, pattern))) {
      failures.push(`excluded path ${pattern} matches no out-of-scope changed file`)
    }
  }
  const declaredClasses = new Set(contract?.change_classes ?? [])
  for (const changeClass of impact.change_classes) {
    if (!declaredClasses.has(changeClass)) failures.push(`scoped changes infer undeclared change class ${changeClass}`)
  }
  for (const changeClass of diffBound ? declaredClasses : []) {
    if (knownClasses.has(changeClass) && !impact.change_classes.includes(changeClass)) {
      failures.push(`declared change class ${changeClass} has no matching scoped changed file`)
    }
  }
  for (const gate of impact.gates) {
    if (!requiredGates.has(gate)) failures.push(`plan is missing inferred gate ${gate}`)
  }
  if (impact.unmatched_files.length > 0) {
    failures.push(`scoped changed files have no registered change class: ${impact.unmatched_files.join(', ')}`)
  }

  if (status === 'completed') {
    for (const task of parseTaskStatuses(markdown)) {
      if (task.status !== 'completed') failures.push(`completed plan has non-completed Task ${task.task}: ${task.status || '<missing>'}`)
    }
    for (const risk of risks) {
      if (risk.status === 'open') failures.push(`completed plan has open risk ${risk.id}`)
    }
    for (const acceptanceCase of cases.filter((candidate) => candidate.kind === 'manual')) {
      if (acceptanceCase.status !== 'passed') failures.push(`manual acceptance ${acceptanceCase.id} is not passed`)
      if (!acceptanceCase.evidence?.trim()) failures.push(`manual acceptance ${acceptanceCase.id} is missing evidence`)
    }
    const review = contract?.closure_review
    if (review?.status !== 'passed') failures.push('closure review must be passed before completion')
    if (!review?.reviewer?.trim()) failures.push('closure review must name a reviewer before completion')
    if (!review?.notes?.trim()) failures.push('closure review must record notes before completion')
    if (currentFingerprint && review?.source_fingerprint !== currentFingerprint.fingerprint) {
      failures.push('closure review source fingerprint is stale')
    }

    if (!evidence) {
      failures.push('completion evidence is required')
    } else {
      if (evidence.schema_version !== 2) failures.push('completion evidence schema_version must be 2')
      if (evidence.plan_id !== contract.plan_id) failures.push('completion evidence plan_id does not match the plan')
      if (evidence.base_ref !== contract.base_ref) failures.push('completion evidence base_ref does not match the plan')
      if ((evidence.landed_commit ?? null) !== (contract.landed_commit ?? null)) {
        failures.push('completion evidence landed_commit does not match the plan')
      }
      if (typeof evidence.base_commit !== 'string' || !/^[0-9a-f]{40}$/.test(evidence.base_commit)) {
        failures.push('completion evidence must bind an immutable base_commit')
      }
      // Recorded exclusions can include transient files gone by the closure commit.
      const selected = selectPlanGates({ allChangedFiles, landedChangedFiles }, registry, contract, recordedOutOfScopeFiles)
      for (const gate of selected.gates) {
        if (evidence.gates?.[gate]?.status !== 'passed') failures.push(`completion evidence is missing passed gate ${gate}`)
        const command = selectedCommand(registry, selected.gates, gate)
        if (!sameOrderedStrings(evidence.gates?.[gate]?.command, command)) {
          failures.push(`completion evidence command is stale for gate ${gate}`)
        }
        // A reused pass names the run it came from (plan-gate-reuse.mjs).
        const result = evidence.gates?.[gate]
        if (result?.reused === true) {
          if (gate === 'payments-sandbox' || command === registry.gates[gate]?.p4_command) failures.push(`P4 gate ${gate} requires a fresh isolated run`)
          const from = result.reused_from
          const recorded = typeof result.reuse_key === 'string' && /^sha256:[0-9a-f]{64}$/.test(result.reuse_key) &&
            isObject(from) && ['plan', 'started_at', 'completed_at'].every((field) => typeof from[field] === 'string' && from[field].trim() !== '')
          if (!recorded) failures.push(`completion evidence reused gate ${gate} must record its original run (reuse_key, reused_from.plan, started_at, completed_at)`)
        }
      }
      for (const acceptanceCase of cases.filter((candidate) => candidate.kind === 'automated')) {
        const recorded = evidence.acceptance_cases?.[acceptanceCase.id]
        if (!recorded) {
          failures.push(`completion evidence is missing automated acceptance case ${acceptanceCase.id}`)
          continue
        }
        if (recorded.gate !== acceptanceCase.gate || !sameTestReferences(recorded.tests, acceptanceCase.tests)) {
          failures.push(`completion evidence is stale for automated acceptance case ${acceptanceCase.id}`)
        }
      }
      if (!currentFingerprint) {
        failures.push('current source fingerprint is required to validate completion evidence')
      } else {
        if (evidence.source_fingerprint !== currentFingerprint.fingerprint) {
          failures.push('completion evidence source fingerprint is stale')
        }
        if (!sameStrings(evidence.source_files, currentFingerprint.files)) {
          failures.push('completion evidence source file set is stale')
        }
        const currentOutOfScopeSet = new Set(outOfScopeFiles)
        const recordedOutOfScopeSet = new Set(recordedOutOfScopeFiles)
        const recordedExtras = recordedOutOfScopeFiles.filter((file) => !currentOutOfScopeSet.has(file))
        const outOfScopeEvidenceMatches = outOfScopeFiles.every((file) => recordedOutOfScopeSet.has(file))
          && recordedExtras.every((file) => exclusionPatterns.some((pattern) => matchGlob(file, pattern)))
        if (!outOfScopeEvidenceMatches) {
          failures.push('completion evidence out-of-scope file set is stale')
        }
      }
    }
  }

  return [...new Set(failures)]
}

export function fingerprintFiles(repoRoot, files, sourceRef = '') {
  const normalizedFiles = [...new Set(files.map(normalizePath))].sort()
  const hash = createHash('sha256')
  const atRef = sourceRef ? readRepositoryFilesAtRef(repoRoot, sourceRef, normalizedFiles) : []
  for (const [index, file] of normalizedFiles.entries()) {
    hash.update(file)
    hash.update('\0')
    const source = sourceRef ? atRef[index] : readWorkingTreeFile(repoRoot, file, true)
    hash.update(source ?? '<deleted>')
    hash.update('\0')
  }
  return { fingerprint: `sha256:${hash.digest('hex')}`, files: normalizedFiles }
}

export function collectChangedFiles(repoRoot, baseRef, sourceRef = '') {
  const base = resolveGitRef(repoRoot, baseRef)
  const head = resolveGitRef(repoRoot, sourceRef || 'HEAD')
  const diff = (...refs) => gitPaths(repoRoot, ['diff', '--name-only', '--no-ext-diff', '--no-renames', '--ignore-submodules=none', '-z', ...refs, '--'])
  const files = diff(base, head)
  if (!sourceRef) {
    if (!isAncestor(repoRoot, base, head)) throw new Error(`base ${base} is not an ancestor of candidate ${head}`)
    if (runGit(repoRoot, ['ls-files', '-u', '-z'])) throw new Error('cannot classify an unmerged index')
    files.push(...diff('--cached', head), ...diff(), ...gitPaths(repoRoot, ['ls-files', '-z', '--others', '--exclude-standard']))
  }
  return [...new Set(files)].sort()
}

// Landing always freezes the scope audit, but only evidence bound to the
// landed tree freezes the fingerprint inputs there as well.
export function collectPlanChangeSets(repoRoot, { contract, baseCommit, baseLabel = '', sourceRef = '', frozenLanded = false, metadataPaths = [] }) {
  const metadata = new Set([uiExemptionPath, ...metadataPaths.map(normalizePath)])
  const withoutMetadata = (files) => files.filter((file) => !metadata.has(file))
  const landedCommit = contract?.landed_commit
  const failures = landedCommit === undefined ? [] : validateLandedCommit(repoRoot, {
    landedCommit,
    baseCommit,
    baseLabel,
    sourceRef,
  })
  if (failures.length > 0) return { failures }

  const scope = contract?.scope_paths ?? []
  const landedChangedFiles = landedCommit && withoutMetadata(collectChangedFiles(repoRoot, baseCommit, landedCommit))
  const allChangedFiles = frozenLanded ? landedChangedFiles : withoutMetadata(collectChangedFiles(repoRoot, baseCommit, sourceRef))
  const postLandingChangedFiles = frozenLanded ? withoutMetadata(collectChangedFiles(repoRoot, landedCommit, sourceRef)) : []
  return {
    allChangedFiles,
    scopedChangedFiles: filterScopedFiles(allChangedFiles, scope),
    landedChangedFiles,
    postLandingChangedFiles,
    postLandingScopedChangedFiles: filterScopedFiles(postLandingChangedFiles, scope),
    failures,
  }
}

export function validateLandedCommit(repoRoot, { landedCommit, baseCommit, baseLabel = '', sourceRef = '' }) {
  if (typeof landedCommit !== 'string' || !/^[0-9a-f]{40}$/.test(landedCommit)) {
    return ['plan-contract landed_commit must be a full 40-character lowercase commit SHA']
  }
  const object = spawnSync('git', ['cat-file', '-e', `${landedCommit}^{commit}`], { cwd: repoRoot })
  if (object.status !== 0) return [`plan-contract landed_commit ${landedCommit} is not a commit in this repository`]
  const failures = []
  if (!isAncestor(repoRoot, landedCommit, sourceRef || 'HEAD')) {
    failures.push(`plan-contract landed_commit ${landedCommit} is not an ancestor of ${sourceRef ? `the verified source ${sourceRef}` : 'HEAD'}`)
  }
  if (!isAncestor(repoRoot, baseCommit, landedCommit)) {
    failures.push(
      `plan-contract landed_commit ${landedCommit} does not descend from the plan base ${baseCommit}` +
        `${baseLabel ? ` (${baseLabel})` : ''}; it must be the commit where this plan's implementation landed on top of that base`,
    )
  }
  return failures
}

// A completed plan freezes proof at its evidence commit. An unfinished plan
// may update test bindings in either its contract or its evidence.
export function committedPlanSource(repoRoot, plan, evidencePath, status, head = 'HEAD') {
  const paths = status === 'completed' ? [evidencePath] : [plan, evidencePath]
  return runGit(repoRoot, ['log', '-1', '--format=%H', head, '--', ...paths.map(normalizePath)]).trim()
}

export function completionSourceRef(repoRoot, plan, evidencePath, status) {
  if (status !== 'completed') return ''
  const paths = [normalizePath(plan), normalizePath(evidencePath)]
  const tracked = spawnSync('git', ['ls-files', '--error-unmatch', '--', ...paths], {
    cwd: repoRoot,
    encoding: 'utf8',
  })
  if (tracked.status !== 0) return ''
  if (runGit(repoRoot, ['status', '--porcelain', '--', ...paths]).trim()) return ''
  // The evidence records the verified source. A later committed plan-only edit
  // must not move that source to a commit containing unrelated work. The caller
  // still validates the current contract, test bindings and fingerprint against
  // this revision; dirty plan/evidence files above use the working tree.
  return committedPlanSource(repoRoot, plan, evidencePath, status)
}

function enrolledSourceRef(repoRoot, plan, evidencePath, status) {
  if (status === 'completed') return completionSourceRef(repoRoot, plan, evidencePath, status)
  const paths = [normalizePath(plan), normalizePath(evidencePath)]
  const trackedPlan = spawnSync('git', ['ls-files', '--error-unmatch', '--', paths[0]], {
    cwd: repoRoot, encoding: 'utf8',
  })
  if (trackedPlan.status !== 0) return ''
  if (runGit(repoRoot, ['status', '--porcelain', '--', ...paths]).trim()) return ''
  // An unfinished plan can update proof bindings after its earlier evidence.
  // Pin that latest enrollment snapshot; completed plans keep their evidence pin.
  return committedPlanSource(repoRoot, plan, evidencePath, status)
}

export function collectRepositoryFiles(repoRoot) {
  return [...new Set(gitPaths(repoRoot, ['ls-files', '-z', '--cached', '--others', '--exclude-standard']))].sort()
}

export function discoverPlanContracts(repoRoot) {
  const plansRoot = resolve(repoRoot, 'docs/plan')
  if (!existsSync(plansRoot)) return []
  const discovered = []
  const visit = (directory) => {
    for (const entry of readdirSync(directory, { withFileTypes: true })) {
      const absolute = resolve(directory, entry.name)
      if (entry.isDirectory()) visit(absolute)
      else if (entry.isFile() && entry.name.endsWith('.md')) {
        const markdown = readFileSync(absolute, 'utf8')
        if (planContractOpening.test(markdown)) {
          discovered.push(normalizePath(absolute.slice(resolve(repoRoot).length + 1)))
        }
      }
    }
  }
  visit(plansRoot)
  return discovered.sort()
}

// Validates each enrolled plan in its own verifier process, several at a time
// (the plans are independent); failures and diagnostics keep plan order.
export async function verifyPlanContracts(repoRoot, plans, verifierPath, concurrency = Math.max(1, Math.min(availableParallelism(), 8))) {
  const results = new Array(plans.length)
  let next = 0
  const worker = async () => {
    while (next < plans.length) {
      const index = next++
      const plan = plans[index]
      const markdown = readFileSync(resolve(repoRoot, plan), 'utf8')
      const contract = parsePlanContract(markdown)
      const sourceRef = enrolledSourceRef(repoRoot, plan, contract.evidence_path, parseExecutionStatus(markdown))
      const args = [verifierPath, plan, '--json']
      if (sourceRef) args.push('--source-ref', sourceRef)
      results[index] = await runNode(repoRoot, args)
    }
  }
  await Promise.all(Array.from({ length: Math.min(concurrency, plans.length) }, worker))
  const failures = []
  let diagnostics = ''
  for (const [index, result] of results.entries()) {
    if (result.status === 0) continue
    failures.push(plans[index])
    diagnostics += result.stderr
    diagnostics += result.stdout
    if (result.error) diagnostics += `${result.error.message}\n`
  }
  return { failures, diagnostics }
}

function runNode(cwd, args) {
  return new Promise((resolvePromise) => {
    const child = spawn(process.execPath, args, { cwd })
    let stdout = ''
    let stderr = ''
    child.stdout.setEncoding('utf8').on('data', (chunk) => { stdout += chunk })
    child.stderr.setEncoding('utf8').on('data', (chunk) => { stderr += chunk })
    child.on('error', (error) => resolvePromise({ status: null, stdout, stderr, error }))
    child.on('close', (status) => resolvePromise({ status, stdout, stderr }))
  })
}

export function gitHead(repoRoot) {
  return runGit(repoRoot, ['rev-parse', 'HEAD']).trim()
}

export function resolveGitRef(repoRoot, ref) {
  return runGit(repoRoot, ['rev-parse', '--verify', '--end-of-options', `${ref}^{commit}`]).trim()
}

// Gates that only read this checkout run side by side; any other gate runs alone.
const localGates = new Set(['repo-fast', 'plan-harness', 'openapi'])

function gateSites(id) {
  return localGates.has(id) ? [] : null
}

function conflict(a, b) {
  return !a || !b || a.some(site => b.includes(site))
}

export function runGates(repoRoot, gateIds, registry, reuse, changeBase) {
  for (const id of gateIds) if (!Object.hasOwn(registry.gates, id)) throw new Error(`unregistered gate ${id}`)
  const gates = { ...registry.gates }
  for (const id of gateIds) gates[id] = { ...gates[id], command: selectedCommand(registry, gateIds, id) }
  return scheduleGates(repoRoot, [...new Set(gateIds)], { ...registry, gates }, reuse, changeBase)
}

// Evidence recorded under a registry from before the single-store pivot ran the isolated (P4) command
// of its Woo gates whenever the plan also selected payments-local. No current gate has one.
function selectedCommand(registry, ids, id) {
  const gate = registry.gates[id]
  if (!ids.includes('payments-local')) return gate?.command
  if (['bridge-demo','bridge-v2-daily','payments-sandbox','stripe-test-mode'].includes(id)) throw new Error(`${id} is not a P4 gate`)
  if (['bridge-v2-woo','jobs-woo','storefront-cart-woo'].includes(id)) {
    if (!nonEmptyStrings(gate?.p4_command) || sameOrderedStrings(gate.p4_command,gate.command)) throw new Error(`missing P4 command for ${id}`)
    return gate.p4_command
  }
  return gate?.command
}

async function scheduleGates(repoRoot, ids, registry, reuse, changeBase) {
  // A clean root checkout must let the embedded PostgreSQL user traverse tmp.
  const tmp = resolve(repoRoot, 'tmp')
  if (mkdirSync(tmp, { recursive: true, mode: 0o711 })) chmodSync(tmp, 0o711)
  const dir = resolve(repoRoot, 'tmp/plan-gates')
  mkdirSync(dir, { recursive: true, mode: 0o700 })
  const run = mkdtempSync(`${dir}/run-`)
  const stopped = new Int32Array(new SharedArrayBuffer(4))
  const pending = [...ids], active = new Map(), results = new Map()
  const sites = new Map(ids.map(id => [id, gateSites(id)]))
  const log = reuse?.log ?? console.log
  const name = id => `gate-${encodeURIComponent(id)}`
  const pathFor = id => `${run}/${name(id)}.log`
  for (const id of ids) writeFileSync(pathFor(id), '', { flag: 'wx', mode: 0o600 })
  const report = (id, message) => {
    appendFileSync(pathFor(id), `${message}\n`)
    log(`Plan gate ${id}: ${message}; log: ${pathFor(id)}`)
  }
  const launch = async id => {
    const path = pathFor(id)
    const started = Date.now()
    let result
    try {
      log(`Plan gate ${id}: scheduled at ${new Date(started).toISOString()}; log: ${path}`)
      await new Promise((ok, fail) => {
        const worker = new Worker(new URL('./plan-harness-gate-worker.mjs', import.meta.url), { workerData: {
          repoRoot, id, registry, reuse: reuse && { ...reuse, log: undefined },
          changeBase, path, lock: `${dir}/${name(id)}.lock`, stopped,
        } })
        let error
        worker.on('message', msg => { if (msg.log) log(msg.log); else result = msg.result })
        worker.on('error', cause => { error = cause })
        worker.on('exit', code => code === 0 && result ? ok() : fail(error ?? new Error(`gate worker exited ${code} without a verdict`)))
      })
      // Standalone pnpm verify still shows its step output, without buffering
      // a full build log in memory or mixing raw output from concurrent gates.
      if (ids.length === 1 && id === 'repo-fast' && reuse?.origin === 'pnpm verify') {
        await pipeline(createReadStream(path), process.stdout, { end: false })
      }
      const code = result.recheck ? result.recheck.exit_code : result.exit_code
      const exit = result.status === 'failed' ? ` (exit ${code ?? 'unavailable'})` : ''
      report(id, `${result.status}${exit} in ${Date.now() - started} ms`)
    } catch (error) {
      // A worker or log I/O failure is also a failed gate. Resolve normally
      // so the scheduler still waits for the other workers' cleanup.
      result = { command: registry.gates[id].command, status: 'failed', exit_code: null }
      log(`Plan gate ${id}: failed (${error.message}) in ${Date.now() - started} ms; log: ${path}`)
    }
    if (result.status !== 'passed') Atomics.store(stopped, 0, 1)
    results.set(id, result)
  }
  while (pending.length || active.size) {
    for (const id of [...pending]) {
      if (Atomics.load(stopped, 0)) break
      // Do not overtake a waiting conflict (in particular an unknown barrier).
      const index = pending.indexOf(id)
      if ([...active.keys(), ...pending.slice(0, index)].some(other => conflict(sites.get(id), sites.get(other)))) continue
      pending.splice(index, 1)
      active.set(id, launch(id).finally(() => active.delete(id)))
    }
    if (!active.size) break
    await Promise.race(active.values())
  }
  for (const id of pending) {
    report(id, 'not started after failure (0 ms)')
    results.set(id, { command: registry.gates[id].command, status: 'not started', exit_code: null })
  }
  return Object.fromEntries(ids.map(id => [id, results.get(id)]))
}

// The gate worker owns its inputs and receipt decision from lock acquisition
// through recheck or final fingerprint. Never share a mutable input snapshot.
export function executeGate(repoRoot, gateId, registry, reuse, changeBase, stdio, log) {
  const store = reuse ? openGateStore(repoRoot) : undefined
  const gate = registry.gates[gateId]
  const inherited = gateSites(gateId)?.length === 0 ? offlineEnvironment(process.env) : { ...process.env }
  const read = () => readGateInputs(repoRoot, inherited)
  const inputs = reuse ? read() : undefined
  const env = gateId === 'repo-fast' ? { ...inherited, PLAN_GATE_REPO_FAST_WORKER: reuse?.forceRepoSteps ? 'force' : 'run' } : inherited
  const run = ([command, ...args]) => {
    const child = spawnSync(command, args, { cwd: repoRoot, stdio, env })
    if (child.error || child.signal) log(`Plan gate ${gateId}: ${child.error?.code ?? child.signal}`)
    return child.status
  }
  const target = reuse && gateTarget(gateId)
  const key = reuse && gateReuseKey(inputs, gateId, gate.command, target)
  const policy = gateReusePolicy(gateId)
  const reusable = inputs?.cacheableFor(gateId) && target !== undefined && (!policy.diff_base || inputs.diffBases[policy.diff_base])
  let reason = ''
  if (reuse) {
    const found = !reusable ? { reason: 'incomplete inputs or target not ready' } :
      reuse.enabled === false ? { reason: 'reuse disabled' } : findReusablePass(store, key, { gateId, command: gate.command })
    if (found.record) {
      const record = found.record
      log(`Plan gate ${gateId}: reused pass from ${record.completed_at} (${found.age_hours.toFixed(1)} h old, ${record.plan}, key ${key})`)
      const verdict = {
        status: 'passed',
        command: gate.command,
        started_at: record.started_at,
        completed_at: record.completed_at,
        exit_code: 0,
        reused: true,
        reuse_key: key,
        reused_at: new Date().toISOString(),
        reused_from: {
          plan: record.plan,
          plan_id: record.plan_id,
          invocation: record.invocation,
          git_head: record.git_head,
          source_fingerprint: record.source_fingerprint,
          coverage: record.coverage,
          started_at: record.started_at,
          completed_at: record.completed_at,
        },
      }
      if (policy.recheck) {
        log(`Plan gate ${gateId}: rerunning ${policy.recheck.join(' ')}, the part of the gate that reads plan files`)
        verdict.recheck = { command: policy.recheck, exit_code: run(policy.recheck) }
        if (verdict.recheck.exit_code !== 0) {
          verdict.status = 'failed'
          store.invalidate(key)
        }
      }
      return verdict
    }
    reason = ` (${found.reason})`
    // A failed or interrupted forced run must not resurrect the old receipt.
    if (reusable) store.invalidate(key)
    else if (!sameOrderedStrings(gate.command, gate.p4_command)) store.invalidateGate(gateId)
  }
  const startedAt = new Date().toISOString()
  log(`Plan gate ${gateId}: running${reason} at ${startedAt} (runner pid ${process.pid})`)
  const status = run(gate.command)
  const verdict = {
    status: status === 0 ? 'passed' : 'failed',
    command: gate.command,
    started_at: startedAt,
    completed_at: new Date().toISOString(),
    exit_code: status,
    ...(reuse ? { reused: false, reuse_key: key } : {}),
  }
  if (status !== 0 || !reusable) return verdict
  const after = read()
  if (!after.cacheableFor(gateId)) return verdict
  const afterTarget = gateTarget(gateId)
  if (afterTarget !== target || gateReuseKey(after, gateId, gate.command, afterTarget) !== key) {
    log(`Plan gate ${gateId}: ${afterTarget === undefined ? 'target no longer verifiable' : afterTarget !== target ? 'target generation changed' : 'source or tool inputs changed'} while it ran; pass not stored for reuse`)
    return verdict
  }
  store.store(key, {
    schema_version: 2,
    gate: gateId,
    command: gate.command,
    key,
    status: 'passed',
    started_at: startedAt,
    completed_at: verdict.completed_at,
    exit_code: 0,
    plan: reuse.plan ?? reuse.origin,
    source_fingerprint: reuse.source_fingerprint ?? `sha256:${after.source}`,
    coverage: { command: gate.command, evidence_paths: gate.evidence_paths, target },
    plan_id: reuse.plan_id,
    invocation: reuse.invocation,
    git_head: gitHead(repoRoot),
  })
  return verdict
}

function runGit(repoRoot, args) {
  const result = spawnSync('git', ['-c', 'core.quotepath=false', ...args], { cwd: repoRoot, encoding: 'utf8' })
  if (result.status !== 0) throw new Error(`git ${args.join(' ')} failed: ${result.stderr.trim()}`)
  return result.stdout
}

function isAncestor(repoRoot, ancestor, descendant) {
  const result = spawnSync('git', ['merge-base', '--is-ancestor', ancestor, descendant], { cwd: repoRoot, encoding: 'utf8' })
  if (result.status === 0) return true
  if (result.status === 1) return false
  throw new Error(`git merge-base --is-ancestor ${ancestor} ${descendant} failed: ${result.stderr.trim()}`)
}

function gitPaths(repoRoot, args) {
  const files = runGit(repoRoot, args).split('\0').filter(Boolean)
  // normalizePath treats backslash as a directory separator; never let a
  // literal Git filename alias a registered path. cat-file cannot bind LF.
  if (files.some(file => /[\\\r\n\uFFFD]/u.test(file))) throw new Error('unsupported Git pathname in verification inputs')
  return files
}

function safeRepoPath(repoRoot, path) {
  if (path.startsWith('/') || path.split('/').includes('..')) throw new Error(`unsafe repository path ${path}`)
  const root = resolve(repoRoot)
  const absolute = resolve(root, path)
  if (absolute !== root && !absolute.startsWith(`${root}${sep}`)) throw new Error(`path escapes repository root: ${path}`)
  return absolute
}

function readWorkingTreeFile(repoRoot, path, binary = false) {
  const absolute = safeRepoPath(repoRoot, path)
  if (!existsSync(absolute)) return null
  if (!statSync(absolute).isFile()) throw new Error(`cannot read non-file repository path ${path}`)
  return readFileSync(absolute, binary ? undefined : 'utf8')
}

function readRepositoryFileAtRef(repoRoot, sourceRef, path, binary = false) {
  const [content] = readRepositoryFilesAtRef(repoRoot, sourceRef, [path])
  return content == null || binary ? content : content.toString('utf8')
}

// Reads many files at a ref with one `git cat-file --batch` (one process per
// file made enrolled plan checks spend minutes starting git). Each entry is a
// Buffer, or null when the path is not a file at the ref.
function readRepositoryFilesAtRef(repoRoot, sourceRef, paths) {
  if (paths.length === 0) return []
  const objects = paths.map((path) => `${sourceRef}:${normalizePath(path)}`)
  if (objects.some((object) => /[\r\n]/.test(object))) throw new Error('repository paths cannot contain line breaks')
  const result = spawnSync('git', ['cat-file', '--batch'], { cwd: repoRoot, input: objects.join('\n') + '\n', maxBuffer: 1024 * 1024 * 1024 })
  if (result.error) throw result.error
  if (result.status !== 0) throw new Error(`git cat-file --batch failed: ${result.stderr.toString().trim()}`)
  const out = result.stdout
  const contents = []
  let offset = 0
  for (const object of objects) {
    const end = out.indexOf(0x0a, offset)
    if (end < 0) throw new Error(`truncated git cat-file output at ${object}`)
    const header = out.subarray(offset, end).toString('utf8')
    offset = end + 1
    if (header.endsWith(' missing') || header.endsWith(' ambiguous')) {
      contents.push(null)
      continue
    }
    const [, type, size] = header.split(' ')
    const length = Number(size)
    if (!Number.isSafeInteger(length)) throw new Error(`unexpected git cat-file header for ${object}: ${header}`)
    contents.push(type === 'blob' ? out.subarray(offset, offset + length) : null)
    offset += length + 1
  }
  return contents
}

function uniqueObjectsById(items, label, failures) {
  const values = new Map()
  for (const item of items) {
    if (!item?.id?.trim()) {
      failures.push(`${label} is missing id`)
      continue
    }
    if (values.has(item.id)) failures.push(`duplicate ${label} id ${item.id}`)
    values.set(item.id, item)
  }
  return values
}

function requireString(value, field, failures, label = 'plan-contract') {
  if (typeof value?.[field] !== 'string' || value[field].trim() === '') failures.push(`${label} must declare ${field}`)
}

function requireStrings(value, field, failures) {
  if (!nonEmptyStrings(value?.[field])) failures.push(`plan-contract must declare non-empty ${field}`)
}

function nonEmptyStrings(value) {
  return Array.isArray(value) && value.length > 0 && value.every((item) => typeof item === 'string' && item.trim() !== '')
}

function sameStrings(left, right) {
  if (!Array.isArray(left) || !Array.isArray(right)) return false
  return [...left].sort().join('\0') === [...right].sort().join('\0')
}

function sameOrderedStrings(left, right) {
  if (!Array.isArray(left) || !Array.isArray(right) || left.length !== right.length) return false
  return left.every((value, index) => value === right[index])
}

function sameTestReferences(left, right) {
  if (!Array.isArray(left) || !Array.isArray(right) || left.length !== right.length) return false
  const normalize = (items) => items.map((item) => `${normalizePath(item?.file ?? '')}#${item?.name ?? ''}`).sort()
  return normalize(left).join('\0') === normalize(right).join('\0')
}

export function normalizePath(path) {
  return path.replaceAll('\\', '/').replace(/^\.\//, '')
}

function isSemanticWholeRepositoryExclusion(path) {
  if (typeof path !== 'string') return false
  const segments = normalizePath(path)
    .split('/')
    .filter((segment) => segment && segment !== '.')
  return segments.length > 0 && segments.every((segment) => /^[*?]+$/.test(segment))
}

function escapeRegExp(value) {
  return value.replace(/[|\\{}()[\]^$+?.]/g, '\\$&')
}

function sourceDeclaresTest(source, name) {
  const escaped = escapeRegExp(name)
  if (new RegExp(`\\bfunc\\s+${escaped}\\s*\\(`).test(source)) return true
  // Bridge acceptance scripts (apps/bridge/scripts/test-*.php) name each case
  // with $check('<name>', ...); dynamic names cannot be bound and do not match.
  if (new RegExp(`\\$check\\s*\\(\\s*(?:\\x22|\\x27)${escaped}(?:\\x22|\\x27)\\s*,`).test(source)) return true
  return new RegExp(`\\b(?:test|it)\\s*\\(\\s*(?:\\x22|\\x27|\\x60)${escaped}(?:\\x22|\\x27|\\x60)`).test(source)
}

function sortObject(value) {
  return Object.fromEntries(Object.entries(value).sort(([left], [right]) => left.localeCompare(right)))
}

function isObject(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}
