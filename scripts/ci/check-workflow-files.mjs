// A public checkout must contain the contributor guides and their verification tools.
import { existsSync } from 'node:fs'

const requiredPaths = [
  'README.md',
  'CONTRIBUTING.md',
  'SECURITY.md',
  'ARCHITECTURE.md',
  'docs/self-hosting/build-from-source.md',
  'packages/contracts/README.md',
  'packages/contracts/verification/README.md',
  'packages/contracts/verification/plan-gates.json',
  'scripts/ci/verify.mjs',
  'scripts/ci/check-public-docs.mjs',
  'scripts/ci/plan-harness-lib.mjs',
  'scripts/ci/verify-change.mjs',
  'scripts/ci/verify-plan.mjs',
  'scripts/ci/verify-plans.mjs',
]

const failures = requiredPaths.filter((path) => !existsSync(path)).map((path) => `missing required path: ${path}`)
if (failures.length > 0) {
  failures.forEach((failure) => console.error(failure))
  process.exit(1)
}
console.log('workflow file verification passed')
