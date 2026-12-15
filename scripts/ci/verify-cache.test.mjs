import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { chmodSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import test from 'node:test'

import { fixtureContext, openCache, packageKey, readInputs, treeKey } from './verify-cache.mjs'

// A workspace with two apps, a shared web package, Go and shared files, and a
// UI library linked from outside the repository whose build output git ignores.
function fixture(t) {
  const base = mkdtempSync(join(tmpdir(), 'verify-cache-'))
  t.after(() => rmSync(base, { recursive: true, force: true }))
  const root = join(base, 'repo')
  const lib = join(base, 'ui-lib')
  const write = (dir, path, body) => {
    mkdirSync(dirname(join(dir, path)), { recursive: true })
    writeFileSync(join(dir, path), body)
  }
  const git = (dir, ...args) => execFileSync('git', args, { cwd: dir, stdio: 'pipe' })
  for (const [path, body] of Object.entries({
    'package.json': '{"name":"ui-lib","main":"./dist/index.js"}',
    '.gitignore': 'dist/\nnode_modules/\n',
    'src/index.ts': 'export const a = 1',
    'dist/index.js': 'exports.a = 1',
    'node_modules/dep/index.js': 'ignored',
  })) write(lib, path, body)
  for (const [path, body] of Object.entries({
    'pnpm-workspace.yaml': 'packages:\n  - "apps/dashboard"\n  - "apps/shop/web"\n  - "packages/web/*"\n',
    'package.json': '{"name":"root","scripts":{"test":"pnpm -r test"}}',
    '.gitignore': 'node_modules/\ndist/\n',
    'node_modules/.pnpm/lock.yaml': 'installed: 1',
    'apps/dashboard/package.json': '{"name":"admin","scripts":{"test":"vitest run","build":"vite build"},"dependencies":{"ui-lib":"link:../../../ui-lib"}}',
    'apps/dashboard/src/app.ts': 'admin',
    'apps/dashboard/dist/app.js': 'ignored build output',
    'apps/shop/web/package.json': '{"name":"shop-ui","scripts":{"test":"vitest run"}}',
    'apps/shop/web/src/app.ts': 'shop',
    'apps/shop/internal/ui/app.js': 'the bundle the shop test compares',
    'apps/shop/internal/handler.go': 'package shop',
    'packages/web/editor/package.json': '{"name":"editor","scripts":{"test":"vitest run"}}',
    'packages/web/editor/src/editor.ts': 'editor',
    'services/api/main.go': 'package main',
    'services/api/go.mod': 'module api',
    'db/migrations/1.up.sql': 'CREATE TABLE a ()',
    'docs/plan/a.md': 'a plan',
    'docs/theme-development/README.md': 'imported by admin',
  })) write(root, path, body)
  for (const dir of [root, lib]) {
    git(dir, 'init', '-q')
    git(dir, 'add', '.')
    git(dir, '-c', 'user.name=t', '-c', 'user.email=t@example.com', 'commit', '-qm', 'first')
  }
  const keys = () => {
    const inputs = readInputs(root, {})
    return {
      admin: packageKey(inputs, 'admin', 'test'),
      shop: packageKey(inputs, 'shop-ui', 'test'),
      editor: packageKey(inputs, 'editor', 'test'),
      tree: treeKey(inputs, 'check'),
      history: treeKey(inputs, 'check', { history: true }),
    }
  }
  return { root, lib, write, git, keys }
}

// changed names the keys that differ after change() from before it.
function changed(f, change) {
  const before = f.keys()
  change()
  const after = f.keys()
  return Object.keys(before).filter((name) => before[name] !== after[name])
}

test('the same inputs give the same keys, and each step its own', (t) => {
  const f = fixture(t)
  assert.deepEqual(changed(f, () => {}), [])
  const inputs = readInputs(f.root, {})
  assert.notEqual(packageKey(inputs, 'admin', 'test'), packageKey(inputs, 'admin', 'build'))
  assert.notEqual(treeKey(inputs, 'a'), treeKey(inputs, 'b'))
})

test('a package reruns for its own files, tracked or not, and no other app does', (t) => {
  const f = fixture(t)
  assert.deepEqual(changed(f, () => f.write(f.root, 'apps/dashboard/src/app.ts', 'edited')), ['admin', 'tree', 'history'])
  assert.deepEqual(changed(f, () => f.write(f.root, 'apps/dashboard/src/new.ts', 'untracked')), ['admin', 'tree', 'history'])
  assert.deepEqual(changed(f, () => rmSync(join(f.root, 'apps/dashboard/src/new.ts'))), ['admin', 'tree', 'history'])
  assert.deepEqual(changed(f, () => f.write(f.root, 'apps/shop/web/src/app.ts', 'edited')), ['shop', 'tree', 'history'])
})

test('every package reruns for a shared web package or any file outside the packages', (t) => {
  const f = fixture(t)
  const all = ['admin', 'shop', 'editor', 'tree', 'history']
  assert.deepEqual(changed(f, () => f.write(f.root, 'packages/web/editor/src/editor.ts', 'edited')), all)
  assert.deepEqual(changed(f, () => f.write(f.root, 'apps/shop/internal/ui/app.js', 'a bundle beside Go code')), all)
  assert.deepEqual(changed(f, () => f.write(f.root, 'docs/theme-development/README.md', 'edited')), all)
  assert.deepEqual(changed(f, () => f.write(f.root, 'apps/bridge/v2/includes/Gateway.php', '<?php')), ['tree', 'history'], 'v2 runtime changes are covered by the Bridge gate')
  assert.deepEqual(changed(f, () => f.write(f.root, 'package.json', '{"name":"root"}')), all)
})

test('Go sources, migrations and plans rerun only the steps that read the whole tree', (t) => {
  const f = fixture(t)
  for (const [path, body] of [
    ['services/api/main.go', 'package main // edited'],
    ['apps/shop/internal/handler.go', 'package shop // edited'],
    ['services/api/go.mod', 'module api2'],
    ['db/migrations/2.up.sql', 'CREATE TABLE b ()'],
    ['docs/plan/a.md', 'edited'],
    ['apps/bridge/v2/includes/Stock.php', '<?php // standalone v2 module'],
  ]) {
    assert.deepEqual(changed(f, () => f.write(f.root, path, body)), ['tree', 'history'], path)
  }
})

test('a change in the linked library reruns every web package', (t) => {
  const f = fixture(t)
  const web = ['admin', 'shop', 'editor', 'tree', 'history']
  assert.deepEqual(changed(f, () => f.write(f.lib, 'src/index.ts', 'export const a = 2')), web, 'its source')
  assert.deepEqual(changed(f, () => f.write(f.lib, 'dist/index.js', 'exports.a = 2')), web, 'its ignored build output')
  assert.deepEqual(changed(f, () => f.write(f.lib, 'dist/extra.js', 'new')), web, 'a new built file')
  assert.deepEqual(changed(f, () => f.write(f.lib, 'node_modules/dep/index.js', 'reinstalled')), [], 'its dependencies are covered by lockfiles')
})

test('installed dependencies, the runtime environment and build output', (t) => {
  const f = fixture(t)
  const all = ['admin', 'shop', 'editor', 'tree', 'history']
  assert.deepEqual(changed(f, () => f.write(f.root, 'node_modules/.pnpm/lock.yaml', 'installed: 2')), all)
  assert.deepEqual(changed(f, () => f.write(f.root, 'apps/dashboard/dist/app.js', 'rebuilt')), [], 'ignored output is not an input')
  const key = (env) => packageKey(readInputs(f.root, env), 'admin', 'build')
  assert.notEqual(key({}), key({ VITE_API_BASE: '/api' }))
  assert.notEqual(key({}), key({ NODE_ENV: 'production' }))
  assert.equal(key({}), key({ HOME: '/elsewhere', PATH: '/bin' }))
})

test('what git tracks and the commit matter where a step reads them', (t) => {
  const f = fixture(t)
  f.write(f.root, 'services/api/new.go', 'package main')
  assert.deepEqual(changed(f, () => f.git(f.root, 'add', '-N', 'services/api/new.go')), ['tree', 'history'])
  assert.deepEqual(changed(f, () => f.git(f.root, '-c', 'user.name=t', '-c', 'user.email=t@example.com', 'commit', '-qam', 'second')), ['history'])
})

test('changing only the execute bits invalidates a stored verdict', (t) => {
  const f = fixture(t)
  f.write(f.root, 'scripts/test.sh', '#!/bin/sh\n')
  assert.deepEqual(changed(f, () => chmodSync(join(f.root, 'scripts/test.sh'), 0o755)), ['admin', 'shop', 'editor', 'tree', 'history'])
})

test('fixture verdicts distinguish the index, tool environment and ignored Bridge inputs', (t) => {
  const f = fixture(t)
  const context = (env = process.env) => fixtureContext(f.root, env)
  const original = context()
  assert.equal(context(), original)
  assert.notEqual(context({ ...process.env, PW_FIXTURE_SELECTOR: 'different' }), original)
  f.write(f.root, 'apps/dashboard/src/app.ts', 'staged')
  f.git(f.root, 'add', 'apps/dashboard/src/app.ts')
  f.write(f.root, 'apps/dashboard/src/app.ts', 'admin')
  const staged = context()
  assert.notEqual(staged, original)
  f.write(f.root, 'apps/bridge/v2/tools/vendor/bin/phpstan', 'tool')
  assert.notEqual(context(), staged)
})

test('only a stored pass is a hit, and a forced run ignores hits but still stores', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'verify-cache-store-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const cache = openCache(dir)
  assert.equal(cache.has('k1'), false)
  cache.store('k1', 'step one')
  assert.equal(cache.has('k1'), true)
  assert.equal(cache.has('k2'), false)
  const forced = openCache(dir, { force: true })
  assert.equal(forced.has('k1'), false)
  forced.invalidate('k1') // A forced attempt must not leave a prior pass if it fails or is interrupted.
  assert.equal(cache.has('k1'), false)
  forced.store('k2', 'step two')
  assert.equal(openCache(dir).has('k2'), true)
})
