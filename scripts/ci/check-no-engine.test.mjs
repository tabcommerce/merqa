import assert from 'node:assert/strict'
import test from 'node:test'
import { REGISTERED_EXCEPTIONS, engineProblems, repositoryProblems } from './check-no-engine.mjs'

const engine = 'tabcommerce.io/' + 'engine'

test('an engine import in any open module is refused', () => {
  for (const alias of ['', 'liquid ', '. ', '_ ']) {
    for (const path of ['main.go', 'services/jobs/mail_test.go', 'services/client/main.go', 'services/server/cmd/merqa-renderer/main.go']) {
      const body = `package fixture\nimport (\n  ${alias}"${engine}/liquid"\n)`
      assert.deepEqual(engineProblems(path, body), [`${path}:3`])
    }
  }
  assert.deepEqual(engineProblems('main.go', 'import "tabcommerce.io/themeproto"'), [])
})

test('go.mod and go.work references to the engine are refused', () => {
  for (const line of [`require ${engine} v0.0.0`, `replace ${engine} => ../engine`, `replace example.org/theme => ${engine} v0.0.0`]) {
    assert.deepEqual(engineProblems('services/jobs/go.mod', line), ['services/jobs/go.mod:1'])
  }
  assert.deepEqual(engineProblems('packages/go/starter/go.mod', 'replace example.org/local => ../engine'), ['packages/go/starter/go.mod:1'])
  assert.deepEqual(engineProblems('packages/go/go.work', 'use ./engine'), ['packages/go/go.work:1'])
  const work = 'use (\n ./packages/go/engine\n)'
  assert.deepEqual(engineProblems('go.work', work), ['go.work:2'])
  assert.deepEqual(engineProblems('other/go.work', 'use ../packages/go/engine'), ['other/go.work:1'])
  assert.deepEqual(engineProblems('go.work', `replace ${engine} => ./packages/go/engine`), ['go.work:1'])
})

test('no former closed path is exempt', () => {
  assert.deepEqual(REGISTERED_EXCEPTIONS, [])
  for (const path of ['packages/go/engine/a.go','services/server/cmd/merqa-render/main.go','services/cli/go.mod','services/server/go.mod']) {
    assert.deepEqual(engineProblems(path, engine), [path + ':1'])
  }
})

test('the repository has no engine reference outside the registered exceptions', () => {
  assert.deepEqual(repositoryProblems(), [])
})
