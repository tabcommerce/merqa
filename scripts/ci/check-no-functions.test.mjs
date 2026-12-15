import assert from 'node:assert/strict'
import { test } from 'node:test'

import { roleProblems, schemaProblems, treeProblems } from './check-no-functions.mjs'

const schema = 'CREATE TABLE apps (\n    id uuid NOT NULL,\n    generation bigint DEFAULT 0 NOT NULL\n);\nCREATE FUNCTION touch_updated_at() RETURNS trigger\n'
const roles = { 'api.sql': 'GRANT SELECT ON :"schema".apps TO :"role";\n', 'jobs.sql': 'GRANT SELECT(id, generation) ON :"schema".apps TO :"role";\n' }
const files = {
  'services/api/internal/modules/apps/catalog.go': 'package apps\n',
  'packages/go/domain/commerce/pricing/promotions.go': 'package pricing\n',
  'packages/contracts/functions.md': 'The executor ran Wasm through packages/go/platform/appfunctions.\n',
  'docs/plan/evidence/removal.json': JSON.stringify({ changed_files: ['db/roles/functions-executor.sql'] }),
  'pnpm-lock.yaml': '@rollup/wasm-node\n',
}
const tree = (extra = {}) => {
  const all = { ...files, ...extra }
  return treeProblems(Object.keys(all), (path) => all[path])
}

test('passes on a tree without functions', () => {
  assert.deepEqual(schemaProblems(schema), [])
  assert.deepEqual(roleProblems(roles), [])
  assert.deepEqual(tree(), [])
})

test('rejects a functions table, role or package', () => {
  assert.deepEqual(schemaProblems(`${schema}CREATE TABLE public.function_executor_status (\n    id uuid NOT NULL\n);\n`),
    ['db/schema.sql creates the Functions table function_executor_status'])
  assert.deepEqual(roleProblems({ ...roles, 'functions-executor.sql': 'GRANT USAGE ON SCHEMA :"schema" TO :"role";\n' }),
    ['db/roles/functions-executor.sql is a Functions role file'])
  assert.deepEqual(tree({ 'packages/go/platform/appfunctions/abi.go': 'package appfunctions\n' }),
    ['packages/go/platform/appfunctions/abi.go is in the removed Functions tree packages/go/platform/appfunctions/'])
})

test('rejects the other schema objects Functions owned', () => {
  assert.deepEqual(schemaProblems(`${schema}CREATE TABLE app_function_artifacts (\n    app_id uuid\n);\nCREATE TABLE app_publications (\n    id uuid\n);\nCREATE TABLE function_caller_epochs (\n    store_id uuid\n);\n`),
    ['db/schema.sql creates the Functions table app_function_artifacts', 'db/schema.sql creates the Functions table app_publications', 'db/schema.sql creates the Functions table function_caller_epochs'])
  assert.deepEqual(schemaProblems(`${schema}CREATE FUNCTION public.function_executor_role_is_restricted() RETURNS boolean\n`),
    ['db/schema.sql creates the Functions routine function_executor_role_is_restricted'])
  assert.deepEqual(schemaProblems(schema.replace('    generation', "    functions_state text DEFAULT 'running'::text NOT NULL,\n    generation")),
    ['db/schema.sql has the Functions column functions_state'])
})

test('rejects a grant on a removed object in a kept role file', () => {
  assert.deepEqual(roleProblems({ 'jobs.sql': 'GRANT SELECT, DELETE ON :"schema".function_executor_status TO :"role";\n' }),
    ['db/roles/jobs.sql grants on the Functions object function_executor_status'])
  assert.deepEqual(roleProblems({ 'jobs.sql': 'GRANT SELECT(id, functions_state) ON :"schema".apps TO :"role";\n' }),
    ['db/roles/jobs.sql grants on the Functions object functions_state'])
})

test('rejects the executor entry, the pricing call path and product text that names them', () => {
  assert.deepEqual(tree({ 'services/api/cmd/functions/main.go': 'package main\n' }),
    ['services/api/cmd/functions/main.go is in the removed Functions tree services/api/cmd/functions/'])
  assert.deepEqual(tree({ 'packages/go/domain/commerce/pricing/functions.go': 'package pricing\n' }),
    ['packages/go/domain/commerce/pricing/functions.go is in the removed Functions tree packages/go/domain/commerce/pricing/functions.go'])
  assert.deepEqual(tree({ 'services/api/internal/modules/apps/manifest.go': 'package apps\n\nimport "tabcommerce.io/platform/appfunctions"\n' }),
    ['services/api/internal/modules/apps/manifest.go:3 names Functions (functions-executor, appfunctions or wasm)'])
  assert.deepEqual(tree({ 'services/db-migrator/.env.example': '# DB_ROLES=api=merqa_api,functions-executor=merqa_executor\n' }),
    ['services/db-migrator/.env.example:1 names Functions (functions-executor, appfunctions or wasm)'])
  assert.deepEqual(tree({ 'packages/go/platform/guest/probe.wasm.go': 'package guest\n' }),
    ['packages/go/platform/guest/probe.wasm.go is named after Functions'])
})
