import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { compare as docs, START, END } from './check-doc-tables.mjs'
import { compare as inventory } from './check-store-export.mjs'
import { schemaTables } from './check-doc-tables.mjs'
import { dumpSchema } from '../db/dump-schema.mjs'

const fixture = 'CREATE TABLE public.items (id bigint);\nCREATE TABLE commerce.items (store_id uuid, id bigint);'
test('commerce schema obligations', () => {
  const run = (tool, args) => tool === 'psql' ? '' : fixture.split('\n').filter(line => args.includes(`--schema=${line.split(' ')[2].split('.')[0]}`)).join('\n')
  assert.equal(dumpSchema(run), fixture)
  assert.throws(() => dumpSchema((tool, args) => run(tool, args.filter(arg => arg !== '--schema=commerce'))), /no commerce tables/)
  const section = `${START}\n\`items\`\n${END}`
  assert.match(docs(section, fixture).join(' '), /commerce\.items exists|commerce\.items` exists/)
  const complete = section.replace(END, `\`commerce.items\`\n${END}`)
  assert.deepEqual(docs(complete, fixture), [])
  assert.ok(docs(complete, fixture.split('\n')[0]).length)
  const empty = '<!-- store-export:start -->\n<!-- store-export:end -->'
  assert.match(inventory(empty, fixture).join(' '), /commerce\.items/)
  const exported = empty.replace('<!-- store-export:end', '| `commerce.items` | derived and rebuildable | Woo |\n<!-- store-export:end')
  assert.match(inventory(exported, fixture).join(' '), /add.*`items`/)
  const dump = readFileSync('db/schema.sql', 'utf8')
  assert.ok(schemaTables(dump).includes('commerce.orders'), 'db:schema omitted the native orders table')
})

test('nonmirror reference refused', () => {
  const sql = 'ALTER TABLE ONLY public.orders\n    ADD CONSTRAINT order_item FOREIGN KEY (item_id) REFERENCES commerce.mirror_rows(entity_id);'
  assert.match(docs(`${START}\n${END}`, sql).join(' '), /public.orders.*commerce.mirror_rows/)
})

test('attached partitions inherit inventory coverage without exempting standalone tables', () => {
  const sql = `CREATE TABLE commerce.items (store_id uuid, id bigint) PARTITION BY HASH (store_id);
CREATE TABLE commerce.items_p00 (store_id uuid, id bigint);
CREATE TABLE commerce.items_p01 (store_id uuid, id bigint);
ALTER TABLE ONLY commerce.items ATTACH PARTITION commerce.items_p00 FOR VALUES WITH (MODULUS 2, REMAINDER 0);`
  const section = `${START}\n\`commerce.items\`\n${END}`
  assert.deepEqual(docs(section, sql), ['`commerce.items_p01` exists in db/schema.sql but no family in the document lists it'])
  const exportSection = '<!-- store-export:start -->\n| `commerce.items` | derived and rebuildable | Woo |\n<!-- store-export:end -->'
  const problems = inventory(exportSection, sql).join(' ')
  assert.match(problems, /commerce\.items_p01/)
  assert.doesNotMatch(problems, /commerce\.items_p00/)
})
