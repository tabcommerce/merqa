#!/usr/bin/env node
// S0a: census of store_id in SQLc queries and in the schema, sorted into what
// a script can delete and what a person has to decide. It rewrites nothing:
// the rewrite itself is S0b's, and its output is not committed.
//
//   node packages/go/platform/pgtest/s0a/sql-census.mjs [--queries] [repo root]
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'

const args = process.argv.slice(2)
const listQueries = args.includes('--queries')
const root = args.find((a) => !a.startsWith('--')) ?? '.'

function walk(dir, out = []) {
  for (const name of readdirSync(dir)) {
    if (['node_modules', '.git', 'tmp', 'dist'].includes(name)) continue
    const path = join(dir, name)
    if (statSync(path).isDirectory()) walk(path, out)
    else if (name.endsWith('.sql')) out.push(path)
  }
  return out
}

const PARAM = String.raw`(?:sqlc\.n?arg\(\s*'?\w+'?\s*\)|@\w+|\$\d+)(?:::\w+)?`
const COL = String.raw`(?:\w+\.)?store_id`
// Each class: [name, mechanical?, regex over the query with the occurrence marked as \u0001].
const MARK = '\u0001'
const classes = [
  ['predicate = parameter', true, new RegExp(String.raw`(?:\w+\.)?${MARK}(?:::\w+)?\s*=\s*${PARAM}|${PARAM}\s*=\s*(?:\w+\.)?${MARK}`, 'i')],
  ['join on two store_id columns', true, new RegExp(String.raw`(?:\w+\.)?${MARK}\s*=\s*\w+\.store_id\b|\w+\.store_id\s*=\s*(?:\w+\.)?${MARK}`, 'i')],
  ['join stores.id', true, new RegExp(String.raw`(?:\w+\.)?${MARK}\s*=\s*\w+\.id\b|\w+\.id\s*=\s*(?:\w+\.)?${MARK}`, 'i')],
  ['parameter name only', true, new RegExp(String.raw`(?:sqlc\.n?arg\(\s*'?|@)${MARK}`, 'i')],
  ['INSERT column list', true, new RegExp(String.raw`INSERT\s+INTO\s+[\w.]+\s*(?:AS\s+\w+\s*)?\([^()]*${MARK}[^()]*\)`, 'i')],
  ['ON CONFLICT target', true, new RegExp(String.raw`ON\s+CONFLICT\s*\([^()]*${MARK}[^()]*\)`, 'i')],
  ['EXCLUDED / SET assignment', false, new RegExp(String.raw`EXCLUDED\.${MARK}|${MARK}\s*=\s*EXCLUDED`, 'i')],
  ['comparison other than = (keyset, IN, <>)', false, new RegExp(String.raw`(?:\w+\.)?${MARK}(?:::\w+)?\s*(?:<>|!=|<|>|IN\b|IS\b|=\s*ANY)`, 'i')],
  ['string literal or JSON key', false, new RegExp(String.raw`'[^'\n]*${MARK}[^'\n]*'`, 'i')],
  ['GROUP / ORDER / PARTITION BY', false, new RegExp(String.raw`(?:GROUP|ORDER|PARTITION)\s+BY[^;()]*${MARK}`, 'i')],
]

function classify(query, index) {
  const marked = query.slice(0, index) + MARK + query.slice(index + 'store_id'.length)
  for (const [name, mechanical, re] of classes) if (re.test(marked)) return [name, mechanical]
  return ['select list, RETURNING or other expression', false]
}

const stripComments = (sql) => sql.replace(/--(?! name:).*$/gm, '')
const files = walk(root)
const queryFiles = files.filter((f) => /-- name: \w+ :/.test(readFileSync(f, 'utf8')))
const tally = new Map()
let queries = 0, keyed = 0, auto = 0, manual = 0, positional = 0, keyedFiles = 0, autoFiles = 0
const manualQueries = []
for (const file of queryFiles) {
  const blocks = readFileSync(file, 'utf8').split(/^(?=-- name: )/m).filter((b) => b.startsWith('-- name: '))
  let fileKeyed = false, fileManual = false
  for (const block of blocks) {
    queries += 1
    const name = block.match(/-- name: (\w+)/)[1]
    const sql = stripComments(block.slice(block.indexOf('\n') + 1))
    const hits = [...sql.matchAll(/\bstore_id\b/g)]
    if (hits.length === 0) continue
    keyed += 1
    fileKeyed = true
    let needsPerson = false
    for (const hit of hits) {
      const [cls, mechanical] = classify(sql, hit.index)
      const row = tally.get(cls) ?? { mechanical, count: 0 }
      row.count += 1
      tally.set(cls, row)
      if (!mechanical) needsPerson = true
    }
    if (/\$\d+/.test(sql)) positional += 1
    if (needsPerson) {
      manual += 1
      fileManual = true
      manualQueries.push(`${relative(root, file)}: ${name}`)
    } else auto += 1
  }
  if (fileKeyed) keyedFiles += 1
  if (fileKeyed && !fileManual) autoFiles += 1
}

console.log(`SQLc query files: ${queryFiles.length}; naming store_id: ${keyedFiles}; of those fully mechanical: ${autoFiles}`)
console.log(`queries: ${queries}; naming store_id: ${keyed}; fully mechanical: ${auto}; need a person: ${manual}; keyed queries with positional $N (renumber after deleting): ${positional}`)
console.log('\nstore_id occurrences in queries by class')
for (const [name, row] of [...tally].sort((a, b) => b[1].count - a[1].count)) {
  console.log(`  ${String(row.count).padStart(5)}  ${row.mechanical ? 'mechanical' : 'manual    '}  ${name}`)
}

// The schema: one pg_dump statement per blank-line-separated block.
const schemaPath = join(root, 'db/schema.sql')
const ddl = new Map()
const bump = (name) => ddl.set(name, (ddl.get(name) ?? 0) + 1)
let soleKey = []
// statements splits on semicolons outside dollar-quoted function bodies.
function statements(sql) {
  const out = []
  let start = 0, tag = null
  const re = /\$[A-Za-z_]*\$|;/g
  for (let m; (m = re.exec(sql)); ) {
    if (m[0] === ';') {
      if (tag === null) { out.push(sql.slice(start, m.index)); start = m.index + 1 }
    } else if (tag === null) tag = m[0]
    else if (tag === m[0]) tag = null
  }
  out.push(sql.slice(start))
  return out
}
for (const statement of statements(readFileSync(schemaPath, 'utf8'))) {
  if (!/\bstore_id\b/.test(statement)) continue
  const head = statement.replace(/^(\s*--.*\n|\s*\n)+/, '')
  if (/^CREATE TABLE/i.test(head)) {
    const table = head.match(/CREATE TABLE (\S+)/i)[1]
    for (const line of head.split('\n')) {
      if (!/\bstore_id\b/.test(line)) continue
      if (/^\s*"?store_id"?\s+uuid/i.test(line)) bump('column definition')
      else if (/CONSTRAINT.*CHECK/i.test(line)) bump('CHECK naming store_id (manual)')
      else bump(`other line in CREATE TABLE (manual)`)
    }
    void table
  } else if (/^CREATE (UNIQUE )?INDEX/i.test(head)) {
    const cols = head.match(/USING \w+ \((.*)\)/is)?.[1] ?? ''
    const unique = /^CREATE UNIQUE/i.test(head)
    if (/^\s*store_id\s*$/.test(cols)) {
      bump(unique ? 'UNIQUE index on store_id alone: singleton table (manual)' : 'index on store_id alone: drop')
      if (unique) soleKey.push(head.match(/ON (\S+)/i)[1])
    } else bump(unique ? 'UNIQUE index with other columns: drop the column' : 'index with other columns: drop the column')
  } else if (/ADD CONSTRAINT/i.test(head)) {
    const table = head.match(/ALTER TABLE (?:ONLY )?(\S+)/i)[1]
    if (/FOREIGN KEY/i.test(head)) {
      const cols = head.match(/FOREIGN KEY \(([^)]*)\)/i)[1]
      if (/^\s*store_id\s*$/.test(cols)) bump('FOREIGN KEY (store_id) to stores: drop')
      else bump('composite FOREIGN KEY with store_id: drop the column on both sides')
    } else if (/PRIMARY KEY|UNIQUE/i.test(head)) {
      const cols = head.match(/(?:PRIMARY KEY|UNIQUE)[^(]*\(([^)]*)\)/i)[1]
      if (/^\s*store_id\s*$/.test(cols)) {
        bump('PRIMARY KEY / UNIQUE on store_id alone: singleton table (manual)')
        soleKey.push(table)
      } else bump('PRIMARY KEY / UNIQUE with other columns: drop the column')
    } else bump('other constraint (manual)')
  } else if (/^CREATE (OR REPLACE )?FUNCTION/i.test(head)) bump('function body (manual)')
  else if (/^CREATE (OR REPLACE )?VIEW/i.test(head)) bump('view (manual)')
  else if (/^CREATE TRIGGER/i.test(head)) bump('trigger definition (manual)')
  else if (/^CREATE POLICY/i.test(head)) bump('row security policy (manual)')
  else if (/^COMMENT/i.test(head)) bump('comment')
  else bump('other statement (manual)')
}
console.log('\ndb/schema.sql statements naming store_id')
for (const [name, count] of [...ddl].sort((a, b) => b[1] - a[1])) console.log(`  ${String(count).padStart(5)}  ${name}`)
console.log(`\ntables keyed by store_id alone (become single-row tables): ${[...new Set(soleKey)].sort().join(', ')}`)
if (listQueries) console.log(`\nqueries that need a person:\n  ${manualQueries.join('\n  ')}`)
