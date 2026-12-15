import assert from 'node:assert/strict'
import test from 'node:test'

import { check, inScope, scan } from './check-error-ui.mjs'

const page = 'packages/web/checkout/src/app/routes/example/Example.tsx'

test('flags a rendered error message', () => {
  assert.equal(scan(page, `<Banner>{error.message}</Banner>`).length, 1)
  assert.equal(scan(page, `<Banner title={save.error?.message} />`).length, 1)
  assert.equal(scan(page, `toast.show({ content: err.message })`).length, 1)
  assert.equal(scan(page, `setError(error.message)`).length, 1)
  assert.equal(scan(page, `t('Something went wrong')`).length, 1)

  assert.deepEqual(scan(page, `<Banner>{errorText(err, t)}</Banner>`), [])
  assert.deepEqual(scan(page, `setError(err)`), [])
  assert.equal(inScope(page), true)
  assert.equal(inScope('packages/web/checkout/src/app/routes/example/example.test.tsx'), false)
})

test('a stale allowlist entry fails', () => {
  const allowlist = { [page]: { count: 1, reason: 'legacy' } }
  assert.equal(check([{ path: page, findings: [] }], allowlist).length > 0, true)
  assert.equal(check([{ path: 'packages/web/checkout/src/Missing.tsx', findings: [] }], { 'packages/web/checkout/src/Missing.tsx': { count: 1, reason: 'removed' } }).length > 0, true)
  assert.equal(check([{ path: page, findings: [{ line: 1, rule: 'r', text: 'a' }, { line: 2, rule: 'r', text: 'b' }] }], allowlist).length > 0, true)
  assert.equal(check([{ path: page, findings: [{ line: 1, rule: 'r', text: 't' }] }], allowlist).length, 0)
  assert.equal(check([{ path: page, findings: [{ line: 1, rule: 'r', text: 't' }] }], {}).length > 0, true)
})
