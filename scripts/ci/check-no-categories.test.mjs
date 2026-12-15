import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, mkdir, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { spawnSync } from 'node:child_process'
import { ALLOWED_COLUMNS, SCOPE, violations } from './check-no-categories.mjs'

const file = 'db/schema.sql'
const lines = source => violations(file, source).map(v => Number(v.split(':')[1]))

test('rejects a product category table or column', () => {
  // The two deleted tables, under either spelling of the schema.
  assert.deepEqual(lines('CREATE TABLE commerce.product_categories (\n    store_id uuid NOT NULL,\n    id bigint NOT NULL\n);'), [1])
  assert.deepEqual(lines('CREATE TABLE product_category_links (store_id uuid, product_id bigint, category_id bigint);'), [1])
  assert.deepEqual(lines('CREATE TABLE IF NOT EXISTS commerce.categories (store_id uuid NOT NULL, id bigint);'), [1])
  // A category column on a product, collection or rule table.
  assert.deepEqual(lines('CREATE TABLE commerce.products (\n    store_id uuid NOT NULL,\n    taxonomy_category_id text,\n    title text\n);'), [3])
  assert.deepEqual(lines('CREATE TABLE commerce.products (\n    store_id uuid NOT NULL,\n    title text DEFAULT (\'a,b\'),\n    category_ids bigint[] DEFAULT \'{}\'::bigint[] NOT NULL\n);'), [4])
  assert.deepEqual(lines('CREATE TABLE commerce.collections (store_id uuid NOT NULL, "category" text);'), [1])
  assert.deepEqual(lines('ALTER TABLE commerce.products ADD COLUMN category_id bigint;'), [1])
  assert.deepEqual(lines('ALTER TABLE ONLY commerce.collections\n    ADD COLUMN IF NOT EXISTS categories jsonb;'), [1])
  // Grants, sequences, constraints and queries that still name the tables.
  for (const sql of [
    'GRANT SELECT, INSERT ON commerce.product_categories TO merqa_api;',
    'GRANT USAGE ON SEQUENCE commerce.product_categories_id_seq TO merqa_api;',
    'ALTER TABLE ONLY commerce.product_category_links\n    ADD CONSTRAINT product_category_links_pkey PRIMARY KEY (store_id, product_id, category_id);',
    '-- name: ReadProductCategories :many\nSELECT c.id FROM commerce.product_categories c WHERE c.store_id = $1;',
    'SELECT p.id FROM commerce.products p JOIN product_category_links l ON l.product_id = p.id WHERE p.store_id = $1;',
    'UPDATE commerce.products SET taxonomy_category_id = $2 WHERE store_id = $1;',
  ]) assert.ok(violations('services/api/internal/persistence/postgres/queries/x.sql', sql).length > 0, sql)
  // Each violation names its file and line once.
  assert.deepEqual(violations(file, 'SELECT 1;\nSELECT * FROM commerce.product_categories c JOIN commerce.product_categories p ON true;'),
    [`${file}:2: product_categories names a product category table or column`])
})

test('allows the font category column', () => {
  assert.deepEqual(violations(file, `CREATE TABLE public.font_families (
    id uuid NOT NULL,
    category text NOT NULL,
    CONSTRAINT font_families_category_check CHECK ((category = ANY (ARRAY['sans_serif'::text, 'serif'::text])))
);
CREATE INDEX font_families_listing ON public.font_families USING btree (category, name) WHERE (status = 'active'::text);
SELECT t.id, t.category FROM font_families t WHERE (sqlc.arg(category)::text='' OR category=sqlc.arg(category));`), [])
  // The same column name anywhere else is a category column.
  assert.deepEqual(lines('CREATE TABLE public.font_families_v2 (\n    category text NOT NULL\n);'), [2])
})

test('allows the source category ID of the mapping and comments about categories', () => {
  assert.deepEqual(violations(file, `CREATE TABLE commerce.conversion_receipts (
    store_id uuid NOT NULL,
    source_id uuid NOT NULL,
    category_id bigint NOT NULL,
    collection_id bigint NOT NULL,
    CONSTRAINT conversion_receipts_category_id_check CHECK ((category_id > 0))
);
ALTER TABLE ONLY commerce.conversion_receipts
    ADD CONSTRAINT conversion_receipts_pkey PRIMARY KEY (store_id, source_id, category_id);
-- commerce.product_categories is gone: a converted source category is a collection.
/* product_category_links too */
SELECT collection_id FROM commerce.conversion_receipts WHERE store_id=$1 AND source_id=$2 AND category_id=$3;
SELECT 1 WHERE $1 = ANY (ARRAY['product_categories'::text, 'exclude_product_categories'::text]);`), [])
  // The allowance is the exact column, not the table.
  assert.deepEqual(lines('CREATE TABLE commerce.conversion_receipts (\n    category_id bigint,\n    category_slug text\n);'), [3])
  assert.ok([...ALLOWED_COLUMNS.values()].every(reason => reason.length > 10))
})

test('the scoped command fails on a planted category table and passes without it', async t => {
  const dir = await mkdtemp(join(tmpdir(), 'no-categories-'))
  t.after(() => rm(dir, {recursive: true, force: true}))
  const cli = new URL('./check-no-categories.mjs', import.meta.url).pathname
  const run = () => spawnSync(process.execPath, [cli, '--scope', dir], {encoding: 'utf8'})
  await mkdir(join(dir, 'queries'))
  await writeFile(join(dir, 'schema.sql'), 'CREATE TABLE commerce.collections (store_id uuid NOT NULL, id bigint NOT NULL);\n')
  await writeFile(join(dir, 'queries', 'catalog.sql'), '-- name: ReadCollections :many\nSELECT id FROM commerce.collections WHERE store_id = $1;\n')
  // A down migration may still name what it drops.
  await writeFile(join(dir, '000001_x.down.sql'), 'DROP TABLE IF EXISTS commerce.product_categories;\n')
  assert.equal(run().status, 0)
  await writeFile(join(dir, 'queries', 'catalog.sql'), '-- name: ReadCategories :many\nSELECT id FROM commerce.product_categories WHERE store_id = $1;\n')
  const failed = run()
  assert.equal(failed.status, 1)
  assert.ok(failed.stderr.includes(join(dir, 'queries', 'catalog.sql') + ':2'), failed.stderr)
})

test('the repository has no product category table, column, grant or query', async () => {
  const cli = new URL('./check-no-categories.mjs', import.meta.url).pathname
  const root = new URL('../..', import.meta.url).pathname
  const run = spawnSync(process.execPath, [cli], {encoding: 'utf8', cwd: root})
  assert.equal(run.status, 0, run.stderr)
  // The scan really covers the schema and the grants.
  assert.ok(SCOPE.includes('db/schema.sql') && SCOPE.includes('db/roles'))
  const schema = await readFile(join(root, 'db/schema.sql'), 'utf8')
  assert.ok(schema.includes('CREATE TABLE commerce.collections ('))
})
