import test from 'node:test'
import assert from 'node:assert/strict'
import { retiredColumns } from './single-store-schema.mjs'

test('business columns are rejected independently of identity and wire fields', () => {
  const sql = `CREATE TABLE public.store_identity (
    store_id uuid NOT NULL
);
CREATE TABLE commerce.products (
    id bigint,
    store_id uuid,
    origin_key bytea,
    payload jsonb DEFAULT '{"store_id":null}'
);
CREATE TABLE commerce.store_identity (
    store_id uuid
);`
  assert.deepEqual(retiredColumns(sql), ['commerce.products.store_id', 'commerce.products.origin_key', 'commerce.store_identity.store_id'])
})
