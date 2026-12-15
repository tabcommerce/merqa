import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'

import { checkModule, workspaceModules } from './check-go-modules.mjs'

function module(files) {
  const root = mkdtempSync(join(tmpdir(), 'go-modules-'))
  for (const [path, content] of Object.entries(files)) {
    mkdirSync(join(root, path, '..'), { recursive: true })
    writeFileSync(join(root, path), content)
  }
  return root
}

test('an import missing from go.mod is refused', () => {
  const root = module({
    'go.mod': 'module example.test/jobs\n\ngo 1.26.0\n\nrequire (\n\tgithub.com/go-chi/chi/v5 v5.5.0\n\ttabcommerce.io/platform v0.0.0\n)\n\nreplace tabcommerce.io/platform => ../platform\n',
    'main.go': 'package main\n\nimport (\n\t"fmt"\n\tchi "github.com/go-chi/chi/v5"\n\t"github.com/riverqueue/river"\n\t"tabcommerce.io/platform/config"\n\t"tabcommerce.io/domain/storefront"\n\t"example.test/jobs/internal/app"\n)\n',
    'internal/app/app.go': 'package app\n\nimport "github.com/google/uuid"\n',
    'nested/go.mod': 'module example.test/nested\n',
    'nested/x.go': 'package x\n\nimport "github.com/ignored/nested"\n',
    'tools.go': '//go:build ignore\n\npackage main\n\nimport "github.com/ignored/tool"\n',
  })
  try {
    assert.deepEqual(checkModule(root).sort(), [
      'github.com/google/uuid is imported but go.mod does not require it',
      'github.com/riverqueue/river is imported but go.mod does not require it',
      'tabcommerce.io/domain/storefront is imported but go.mod does not require it',
      'tabcommerce.io/domain/storefront needs a replace directive for its workspace module',
    ])
  } finally {
    rmSync(root, { recursive: true, force: true })
  }
})

test('every workspace module requires what it imports', () => {
  const errors = workspaceModules('.').flatMap((dir) => checkModule(dir).map((e) => `${dir}: ${e}`))
  assert.deepEqual(errors, [])
})
