import assert from 'node:assert/strict'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { checkRefs } from './check-refs.mjs'

test('resolves cross-file and escaped pointers and reports missing contracts and targets', t => {
  const dir = mkdtempSync(join(tmpdir(), 'openapi-refs-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  writeFileSync(join(dir, 'api.yaml'), "schema: {$ref: './types.yaml#/a~1b/~0c'}\n")
  writeFileSync(join(dir, 'types.yaml'), "'a/b': {'~c': {$ref: './api.yaml#/schema'}}\n")
  assert.deepEqual(checkRefs(dir), [])
  writeFileSync(join(dir, 'types.yaml'), "broken: {$ref: './retired.yaml#/x'}\n")
  const errors = checkRefs(dir)
  assert.equal(errors.length, 2)
  assert.ok(errors.some(message => message.includes('missing pointer target')))
  assert.ok(errors.some(message => message.includes('retired.yaml')))
})
