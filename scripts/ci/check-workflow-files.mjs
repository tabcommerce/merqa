// Workflow files the agent guide routes through must exist, and implementation
// work must be routed through the repo-local TDD skill.
import { existsSync, readFileSync } from 'node:fs'

const requiredPaths = [
  'AGENTS.md',
  'CLAUDE.md',
  'README.md',
  'Project_W_PRD.md',
  'Project_W_ARCHITECTURE.md',
  'docs/ai/repo-map.md',
  'docs/ai/coding-rules.md',
  'docs/ai/test-harness.md',
  'packages/contracts/README.md',
  'packages/contracts/verification/README.md',
  'packages/contracts/verification/plan-gates.json',
  'skills/README.md',
  'skills/go/project-w-go-defaults/SKILL.md',
  'skills/process/test-driven-development/SKILL.md',
  'skills/process/verify-before-complete/SKILL.md',
  'skills/process/write-plan/SKILL.md',
  'scripts/ci/plan-harness-lib.mjs',
  'scripts/ci/verify-change.mjs',
  'scripts/ci/verify-plan.mjs',
  'scripts/ci/verify-plans.mjs',
]

const failures = requiredPaths.filter((path) => !existsSync(path)).map((path) => `missing required path: ${path}`)
for (const path of ['AGENTS.md', 'skills/README.md']) {
  if (existsSync(path) && !readFileSync(path, 'utf8').includes('skills/process/test-driven-development/SKILL.md')) {
    failures.push(`${path} must route implementation work through skills/process/test-driven-development/SKILL.md`)
  }
}
if (failures.length > 0) {
  failures.forEach((failure) => console.error(failure))
  process.exit(1)
}
console.log('workflow file verification passed')
