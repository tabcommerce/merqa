import assert from 'node:assert/strict'
import { test } from 'node:test'

import { compare, END, START } from './check-doc-tables.mjs'

// This is the schema self-test entry in repo-fast. Exercise the cross-tool
// contract alongside the document-only fixtures.
import './commerce-schema.test.mjs'

const sql = 'CREATE TABLE public.stores (\n id uuid\n);\nCREATE TABLE public.theme_files (\n id uuid\n);\nCREATE VIEW public.theme_body_references AS SELECT 1;\n'
const section = (body) => `intro mentions \`promo_versions\` outside the section\n${START}\n${body}\n${END}\ntail`

test('a storage section naming exactly the schema tables passes', () => {
  assert.deepEqual(compare(section('| 店铺 | `stores` |\n| 主题 | `theme_files`（`config/checkout.JSON` 不是表名） |'), sql), [])
})

test('a documented table missing from the schema is reported', () => {
  assert.deepEqual(compare(section('`stores`、`theme_files`、`promo_versions`'), sql), ['`promo_versions` is documented but db/schema.sql has no such table'])
})

test('a schema table no family lists is reported', () => {
  assert.deepEqual(compare(section('`stores`'), sql), ['`theme_files` exists in db/schema.sql but no family in the document lists it'])
})

test('a table listed in two families is reported', () => {
  assert.deepEqual(compare(section('`stores`、`theme_files`\n`stores`'), sql), ['`stores` is listed twice: a table belongs to one family'])
})

test('a document without the marked section is reported', () => {
  assert.equal(compare('`stores` `theme_files`', sql).length, 1)
})
