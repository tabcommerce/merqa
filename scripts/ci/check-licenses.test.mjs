import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { checkCoreLicense, checkLicenses, checkManifest, licenseFor } from './check-licenses.mjs'

test('every module and package has a licence', () => {
  checkLicenses()
  assert.equal(licenseFor('packages/go/starter/theme/layout/theme.liquid'), 'packages/go/starter/LICENSE')
  assert.equal(licenseFor('apps/merqa-migrator/includes/a.php'), 'apps/merqa-migrator/LICENSE')
  for (const form of ['bug_report', 'feature_request']) {
    assert.equal(licenseFor(`.github/ISSUE_TEMPLATE/${form}.yml`), 'LICENSE')
  }
  for (const path of ['.github/ISSUE_TEMPLATE/extra.yml', '.github/workflows/other.yml', 'unknown/readme', 'services/new/go.mod', 'packages/web/new/package.json']) {
    assert.throws(() => licenseFor(path), /unmapped/)
  }
})

test('a package without its licence files is refused', () => {
  const files = ['LICENSE', 'LICENSE-BINARIES', 'THIRD_PARTY_NOTICES.md']
  checkManifest(files)
  for (const file of files) {
    assert.throws(() => checkManifest(files.map(name => file === name ? 'nested/' + name : name)), /missing/)
  }
})

test('the core uses the complete, unconditional Apache 2.0 terms', () => {
  const apache = readFileSync('LICENSE', 'utf8')
  assert.match(apache, /^\s*Apache License\s+Version 2\.0, January 2004/)
  assert.doesNotThrow(() => checkCoreLicense(apache.replace(/\r?\n/g, '\r\n')))
  for (const invalid of ['Additional restrictions\n' + apache, apache.slice(0, 500), apache + 'Additional terms']) {
    assert.throws(() => checkCoreLicense(invalid), /invalid licence in LICENSE/)
  }
})
