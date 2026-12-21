import test from 'node:test'
import assert from 'node:assert/strict'
import { violations } from './check-no-woo-runtime.mjs'

test('rejects a bridge package, woo client or mirror table', () => {
  for (const path of ['apps/bridge/plugin.php', 'packages/go/domain/commerce/bridge/client.go', 'services/api/internal/integrations/woo/client.go']) {
    assert.deepEqual(violations([path], ''), [path])
  }
  assert.deepEqual(violations([], 'CREATE VIEW "commerce"."analytics_order_receipts" AS SELECT 1'), ['"commerce"."analytics_order_receipts"'])
  for (const table of ['commerce.mirror_rows', 'public.woo_connections', 'commerce.review_native_outbox', 'public.speed_comparison_budget', 'public.billing_limits', 'public.billing_plan_limits', 'public.billing_plans']) {
    assert.deepEqual(violations([], `CREATE TABLE ${table} (`), [table])
  }
})

test('rejects the retired migrator plugin', () => {
  assert.deepEqual(violations(['apps/merqa-migrator/merqa-migrator.php'], ''), ['apps/merqa-migrator/merqa-migrator.php'])
})

test('rejects retired projections in PostgreSQL table and view forms', () => {
  for (const [kind, name] of [
    ['UNLOGGED TABLE', 'mirror_rows'],
    ['MATERIALIZED VIEW', 'mirror_catalog'],
    ['VIEW', 'shadow_coupon_source'],
    ['VIEW', 'shadow_tax_source'],
  ]) {
    assert.deepEqual(violations([], `CREATE ${kind} commerce.${name} (id bigint)`), [`commerce.${name}`])
  }
})

test('rejects outbound legacy endpoints in renamed Go packages', () => {
  const file = 'services/api/internal/modules/catalog/remote.go'
  for (const route of ['"/merqa/" + "v1/orders"', '"https://shop.example/wp-json/wc/v3/orders"']) {
    assert.deepEqual(violations([file], '', () => `client.Get(${route})`), [file])
  }
  for (const source of ['mux.Handle("/wc/v3/orders", orders)', '// client.Get("/merqa/v1/orders")']) {
    assert.deepEqual(violations([file], '', () => source), [])
  }
})

test('only the migration reader may issue a GET to native Woo REST', () => {
  const reader = 'services/api/internal/modules/imports/woo.go'
  const read = 'http.NewRequestWithContext(ctx, http.MethodGet, base + "/wp-json/wc/v3/orders", nil)'
  assert.deepEqual(violations([reader], '', () => read), [])
  for (const code of [
    read.replace('MethodGet', 'MethodPut'), read.replace('wc/v3', 'merqa-migrator/v1'),
    read + '\nreq.Method = "POST"', read + '\nclient.Post(url, "", nil)',
  ]) assert.deepEqual(violations([reader], '', () => code), [reader])
  const runtime = 'services/api/internal/modules/orders/woo.go'
  assert.deepEqual(violations([runtime], '', () => read), [runtime])
})
