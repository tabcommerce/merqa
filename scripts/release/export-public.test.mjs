import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync, mkdirSync, mkdtempSync, writeFileSync, rmSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { tmpdir } from 'node:os'
import { exportPublic, checkPublicFile } from './export-public.mjs'

const git = (cwd, ...args) => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim()

function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), 'export-test-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const src = join(root, 'source')
  const target = join(root, 'public')
  git(root, 'init', '-q', src)
  function commit(files) {
    for (const [file, text] of Object.entries(files)) {
      mkdirSync(dirname(join(src, file)), { recursive: true })
      writeFileSync(join(src, file), text)
    }
    git(src, 'add', '-f', '.')
    git(src, '-c', 'user.name=Test', '-c', 'user.email=test@example.org', 'commit', '-qm', 'private')
  }
  commit({ 'README.md': 'old', ['docs/ops' + '/host.md']: 'private note', 'output/a': 'internal' })
  return { src, target, commit }
}

test('only allowlisted paths are exported into one root commit', t => {
  const { src, target, commit } = fixture(t)
  const main = 'package main\nfunc main() {}\n'
  commit({ 'README.md': 'current', 'scripts/release/public/README.md': 'public guide',
    'scripts/release/public/CONTRIBUTING.md': 'contributing',
    'scripts/release/public/SECURITY.md': 'security',
    'scripts/release/public/bug_report.yml': 'bug',
    'scripts/release/public/feature_request.yml': 'feature',
    'scripts/release/public/verify.yml': 'name: verify',
    'scripts/ci/verify.mjs': 'internal', 'scripts/release/public/verify.mjs': 'public checks',
    'ARCHITECTURE.md': '[license](LICENSE)',
    'package.json': JSON.stringify({scripts: {verify: 'node scripts/ci/verify.mjs', 'verify:plan': 'internal'}}), 'go.mod': 'module example.org/test\n\ngo 1.22\n',
    'services/server/cmd/merqa-server/main.go': main, 'packaging/native/merqa': 'ops',
    'services/cli/cmd/merqa/main.go': 'private', 'scripts/release/theme-cli/build.mjs': 'private' })
  writeFileSync(join(src, 'README.md'), 'uncommitted')
  const before = git(src, 'rev-parse', 'HEAD')
  exportPublic(src, target)
  assert.equal(git(target, 'rev-list', '--all', '--count'), '1')
  assert.equal(git(target, 'show', 'HEAD:README.md'), 'public guide')
  assert.equal(git(target, 'show', 'HEAD:CONTRIBUTING.md'), 'contributing')
  assert.equal(git(target, 'show', 'HEAD:SECURITY.md'), 'security')
  assert.equal(git(target, 'show', 'HEAD:.github/ISSUE_TEMPLATE/bug_report.yml'), 'bug')
  assert.equal(git(target, 'show', 'HEAD:.github/ISSUE_TEMPLATE/feature_request.yml'), 'feature')
  assert.equal(git(target, 'show', 'HEAD:scripts/ci/verify.mjs'), 'public checks')
  assert.equal(git(target, 'show', 'HEAD:.github/workflows/verify.yml'), 'name: verify')
  assert.equal(git(target, 'show', 'HEAD:ARCHITECTURE.md'), '[license](LICENSE)')
  assert.deepEqual(JSON.parse(git(target, 'show', 'HEAD:package.json')).scripts, {
    verify: 'node scripts/ci/verify.mjs', 'verify:source': 'node scripts/ci/verify.mjs --source-only',
  })
  assert.equal(git(target, 'show', 'HEAD:packaging/native/merqa'), 'ops')
  assert.equal(git(target, 'remote'), '')
  assert.equal(git(target, 'ls-files', 'docs', 'output', 'services/cli', 'scripts/release/theme-cli'), '')
  assert.equal(git(src, 'rev-parse', 'HEAD'), before)
  assert.throws(() => exportPublic(src, target), /exists/)
})

test('closed sources operations notes and secrets stop the export', t => {
  const { src, target, commit } = fixture(t)
  for (const path of ['docs/ops' + '/a', 'docs/audit/a', 'docs/plan/a', 'output/log', 'apps/admin/a.ts',
    'services/server/cmd/merqa-render/main.go', 'packages/go/engine/a', 'packages/web/theme-editor/a',
    'services/cli/cmd/merqa/main.go', 'scripts/release/theme-cli/build.mjs',
    'scripts/release/admin-artifacts/build.mjs', '.github/workflows/internal.yml', '.github/ISSUE_TEMPLATE/extra.yml',
    'services/cli/internal/http/routes/editor/dist/x', 'unreviewed/file', 'services/api/.env']) {
    assert.throws(() => checkPublicFile(path, Buffer.alloc(0)), /forbidden/)
  }
  assert.throws(() => checkPublicFile('ARCHITECTURE.md', Buffer.from('[plan](docs/plan/internal.md)')), /private/)
  assert.throws(() => checkPublicFile('ARCHITECTURE.md', Buffer.from('\u5185\u90e8')), /English/)
  for (const text of ['https://build.' + 'internal', 'ghp_' + 'a'.repeat(36), 'tabcommerce.io/' + 'engine/theme',
    '/Users/' + 'train/tool', 'example/' + 'merqa-host']) {
    commit({ 'README.md': text })
    assert.throws(() => exportPublic(src, target), /private|closed/)
    assert.equal(existsSync(target), false)
  }
  commit({ 'new-component/notes': 'new' })
  assert.throws(() => exportPublic(src, target), /forbidden/)
})

test('fixture review is bound to the exact file and matching lines', () => {
  const path = 'packages/go/platform/assetstore/r2_presign_test.go'
  const source = readFileSync(new URL('../../' + path, import.meta.url))
  checkPublicFile(path, source)
  assert.throws(() => checkPublicFile('README.md', source), /private/)
  for (const extra of ['https://10.' + '0.0.2', 'ghp_' + 'b'.repeat(36), 'https://other.' + 'internal']) {
    assert.throws(() => checkPublicFile(path, Buffer.concat([source, Buffer.from(extra)])), /private/)
  }
})
