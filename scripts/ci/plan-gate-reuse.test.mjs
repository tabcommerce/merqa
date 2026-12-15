import assert from 'node:assert/strict'
import test from 'node:test'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { delimiter, join } from 'node:path'
import { gateCacheDirectory, gateReuseKey, gateReusePolicy, openGateStore, readGateInputs } from './plan-gate-reuse.mjs'

test('local gates keep a pass for a week; a gate without a policy for twelve hours, per command', () => {
  const inputs = { source: 'tree', common: 'environment', diffBases: { main: 'base' } }
  assert.equal(gateReusePolicy('repo-fast').max_age_hours, 168)
  assert.equal(gateReusePolicy('openapi').max_age_hours, 168)
  assert.equal(gateReusePolicy('unregistered').max_age_hours, 12)
  assert.deepEqual(gateReusePolicy('repo-fast').recheck, ['node', 'scripts/ci/verify-plans.mjs'])
  assert.notEqual(gateReuseKey(inputs, 'openapi', ['pnpm', 'openapi:check']), gateReuseKey(inputs, 'openapi', ['pnpm', 'openapi:export']))
  assert.notEqual(gateReuseKey(inputs, 'openapi', ['pnpm', 'verify']), gateReuseKey(inputs, 'repo-fast', ['pnpm', 'verify']))
})

test('linked worktrees share signed receipts only for the same source and toolchain', t => {
  const temp = mkdtempSync(join(tmpdir(), 'merqa-worktree-receipt-'))
  t.after(() => rmSync(temp, { recursive: true, force: true }))
  const root = join(temp, 'repo'), sibling = join(temp, 'sibling')
  mkdirSync(root)
  const git = (cwd, ...args) => execFileSync('git', args, { cwd, stdio: 'pipe' })
  git(root, 'init', '-q')
  writeFileSync(join(root, 'pnpm-workspace.yaml'), 'packages: []\n')
  writeFileSync(join(root, 'go.work'), 'go 1.26.0\n')
  git(root, 'add', '.')
  git(root, '-c', 'user.name=Test', '-c', 'user.email=test@example.com', 'commit', '-qm', 'fixture')
  git(root, 'worktree', 'add', '-q', '--detach', sibling)
  git(root, 'config', 'extensions.worktreeConfig', 'true')
  git(sibling, 'config', '--worktree', 'user.email', 'worktree@example.com')
  const command = ['pnpm', 'verify']
  const key = (tree, env = {}) => gateReuseKey(readGateInputs(tree, {
    ...process.env,
    PATH: [join(tree, 'node_modules/.bin'), process.env.PATH].join(delimiter),
    ...env,
  }), 'repo-fast', command)
  const first = key(root)
  assert.equal(first, key(sibling))
  assert.equal(gateCacheDirectory(root), gateCacheDirectory(sibling))
  const record = { gate: 'repo-fast', status: 'passed' }
  const store = openGateStore(root)
  t.after(() => store.invalidate(first))
  store.store(first, record)
  assert.deepEqual(openGateStore(sibling).read(first), record)
  assert.equal(openGateStore(sibling).read(key(sibling, { GOFLAGS: '-trimpath -tags=test' })), undefined)
  writeFileSync(join(sibling, 'go.work'), 'go 1.26.0\n// updated\n')
  assert.equal(openGateStore(sibling).read(key(sibling)), undefined)
})
