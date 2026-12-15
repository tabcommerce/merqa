import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { checkCleanRoom, scanFile } from './check-clean-room.mjs'

test('merqa-server and merqa build from a clean export', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'clean-test-'))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', args, { cwd })
  git('init', '-q')
  writeFileSync(join(cwd, 'go.mod'), 'module example.org/test\n\ngo 1.22\n')
  const server = join(cwd, 'services/server/cmd/merqa-server')
  mkdirSync(server, { recursive: true })
  writeFileSync(join(server, 'main.go'), 'package main\nfunc main() {}\n')
  // The open merqa command is the operations wrapper. There is no Go Theme CLI.
  mkdirSync(join(cwd, 'packaging/native'), { recursive: true })
  writeFileSync(join(cwd, 'packaging/native/merqa'), '#!/bin/sh\nexit 0\n', { mode: 0o755 })
  git('add', '.')
  git('-c', 'user.name=Test', '-c', 'user.email=test@example.org', 'commit', '-qm', 'clean')
  writeFileSync(join(server, 'main.go'), 'uncommitted')
  checkCleanRoom(cwd)
})

test('closed source in the tree or a binary is refused', () => {
  for (const path of ['apps/admin/' + 'src/main.ts', 'packages/go/engine/theme/x.go',
    'services/server/cmd/merqa-render/main.go', 'packages/web/theme-editor/index.ts',
    'services/cli/cmd/merqa/main.go', 'scripts/release/theme-cli/build.mjs',
    'scripts/release/admin-artifacts/build.mjs', 'packages/web/loom-ui.commit',
    'services/cli/internal/http/routes/editor/dist/' + 'editor.js']) {
    assert.throws(() => scanFile(path, Buffer.alloc(0)), /closed/)
  }
  for (const marker of ['tabcommerce.io/' + 'engine/theme', 'tabcommerce.io/' + 'cli/internal', 'https://github.com/example/' + 'merqa-admin.git',
    'admin' + '/dist/assets/index.js', 'apps/' + 'admin/src/App.tsx']) {
    for (const binary of [true, false]) {
      assert.throws(() => scanFile(binary ? 'merqa' : 'go.mod', Buffer.from('\0' + marker)), /closed/)
    }
  }
  assert.throws(() => scanFile('public/admin/' + 'dist/index.html', Buffer.alloc(0)), /closed/)
})
