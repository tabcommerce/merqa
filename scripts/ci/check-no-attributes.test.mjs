import assert from 'node:assert/strict'
import { test } from 'node:test'

import { ALLOWED, unused, violations } from './check-no-attributes.mjs'

const check = files => violations(Object.keys(files), path => files[path])

test('passes options, metafields and what only looks like a Woo name', () => {
  assert.deepEqual(check({
    'services/api/internal/modules/products/discovery.go': 'key := "option:" + name // filter.v.option.size\n',
    'packages/web/checkout/src/product/components/Options.tsx': 'const { attributes, listeners } = useSortable({ id })\nconst spa_mode = 1\n',
    'packages/web/checkout/src/payment/engine.test.ts': "const klarna = 'https://pm-redirects.stripe.com/authorize/acct_1Test/pa_nonce_Test'\n",
  }), [])
})

test('refuses a pa_ option name, filter key or variation key', () => {
  assert.deepEqual(check({
    'services/api/internal/modules/products/discovery.go': 'package products\n\nkey := "attribute:pa_" + slug\n',
    'packages/go/starter/theme/snippets/catalog-filters.liquid': "{% if option.name == 'pa_size' %}\n",
    'services/storefront/internal/modules/commerceread/listing_test.go': 'url := "/collections/all?filter.v.option.pa_color=red"\n',
    'services/api/internal/modules/woocompat/products.go': 'm["attribute_pa_color"] = v\n',
    'docs/guides/filters.md': 'Filter by `PA_Size`.\n',
  }), [
    'services/api/internal/modules/products/discovery.go:3 uses the Woo attribute prefix pa_',
    'packages/go/starter/theme/snippets/catalog-filters.liquid:1 uses the Woo attribute prefix pa_',
    'services/storefront/internal/modules/commerceread/listing_test.go:1 uses the Woo attribute prefix pa_',
    'services/api/internal/modules/woocompat/products.go:1 uses the Woo attribute prefix pa_',
    'docs/guides/filters.md:1 uses the Woo attribute prefix pa_',
  ])
})

test('refuses attribute_term in a contract, the schema, code or a file name', () => {
  assert.deepEqual(check({
    'packages/contracts/openapi/admin-api.openapi.yaml': 'enum:\n  - attribute_term\n',
    'db/schema.sql': "CHECK (object_type IN ('product','attribute_term'))\n",
    'services/api/internal/modules/translations/catalog.go': 'func attributeTerms() {}\n',
    'packages/web/checkout/src/attribute-terms/index.tsx': 'export {}\n',
  }), [
    'packages/contracts/openapi/admin-api.openapi.yaml:2 uses attribute_term',
    'db/schema.sql:1 uses attribute_term',
    'services/api/internal/modules/translations/catalog.go:1 uses attribute_term',
    'packages/web/checkout/src/attribute-terms/index.tsx is named after attribute_term',
  ])
})

test('a Stripe link does not hide an attribute on the same line', () => {
  assert.equal(check({ 'a.ts': "['https://hooks.stripe.com/x/pa_1', 'pa_size']\n" }).length, 1)
})

test('only the importer, the reader, history and archived plans may use the names', () => {
  const files = { 'services/api/internal/modules/imports/options.go': 'strings.HasPrefix(name, "pa_")\n', 'db/migrations/000030_x.up.sql': 'attribute_term\n' }
  assert.deepEqual(check(files), [])
  assert.equal(check({ 'services/api/internal/modules/importsx/options.go': files['services/api/internal/modules/imports/options.go'] }).length, 1)
})

test('an allowed place that no longer uses the names is reported', () => {
  const files = { 'packages/contracts/imports.md': 'Options only.\n' }
  assert.ok(unused(Object.keys(files), path => files[path]).includes('packages/contracts/imports.md'))
  assert.equal(unused([...ALLOWED.keys()].map(home => home.endsWith('/') ? `${home}f` : home), () => 'pa_size').length, 0)
})
