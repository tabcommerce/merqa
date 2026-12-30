import { readFileSync } from 'node:fs'
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkDocument } from './check-public-docs.mjs'

test('public docs reject Han text even inside a code fence and report line numbers', () => {
  assert.deepEqual(checkDocument('guide.MDX', '# Guide\n~~~\n\u5185\u90e8\n~~~'), ['guide.MDX:3: use English prose'])
})

test('only the translation column of the interface glossary accepts Chinese', () => {
  const path = 'packages/web/i18n/GLOSSARY.md'
  const row = '| shop | Shop | boutique | tienda | \u5e97\u94fa |'
  assert.deepEqual(checkDocument(path, row), [])
  for (const line of [row + ' more', row.replace('shop', '\u5e97'), '# \u5e97', row.replace('shop', 'docs/plan/x.md')]) {
    assert.equal(checkDocument(path, line).length, 1)
  }
  assert.equal(checkDocument('README.md', row).length, 1)
})

test('private document names and references fail even in English', () => {
  for (const path of ['docs/ops' + '/run.md', 'Project_W_PRD.md', 'docs/plan/sample.md', 'docs/ai/tools.md']) {
    assert.ok(checkDocument(path, 'Guide').length)
    assert.ok(checkDocument('README.md', '[Guide](../' + path + ')').length)
  }
})

test('Admin MCP entry points document owner keys and discovered OAuth grants', () => {
  const read = file => readFileSync(new URL('../../' + file, import.meta.url), 'utf8')
  for (const file of ['README.md', 'docs/self-hosting/admin-mcp.md', 'packages/contracts/admin-mcp.md']) {
    const doc = read(file)
    for (const term of ['/mcp', 'CIMD', 'PKCE', 'resource', 'scope', 'owner', 'OAuth']) {
      assert.ok(doc.includes(term), file + ' omits ' + term)
    }
    assert.doesNotMatch(doc, /require OAuth[^.]*cannot connect/i)
  }
  const domain = read('packages/go/domain/README.md')
  assert.match(domain, /PostgreSQL/)
  assert.doesNotMatch(domain, /SaaS-only|Cloud origin handoff|WordPress's place/)
})
