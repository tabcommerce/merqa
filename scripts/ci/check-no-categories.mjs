// Products have no categories (packages/contracts/catalog-collections.md §6).
// This gate refuses a product category table or column in the schema, the
// migrations, the role grants and the service queries.
import { readdir, readFile } from 'node:fs/promises'
import path from 'node:path'
import { parseArgs } from 'node:util'
import { pathToFileURL } from 'node:url'

// Columns that are not a product category. Each entry is `table.column`
// without the schema name.
export const ALLOWED_COLUMNS = new Map([
  ['font_families.category', 'a typeface classification (serif, display, …)'],
  ['conversion_receipts.category_id', "the category's ID in the import source, the key of the source category to collection mapping"],
  ['mirror_products.category_ids', 'the WooCommerce mirror, removed with the mirror tables'],
])

const CATEGORY = /categor(?:y|ies)|taxonom(?:y|ies)/
const RELATION = /\b(?:\w+\.)?(product_categor(?:y|ies)\w*|taxonomy_category\w*)\b/g
const NOT_A_COLUMN = /^(?:constraint|primary|unique|check|foreign|exclude|like|partition)$/

const bare = name => name.replaceAll('"', '').split('.').pop()
const lineOf = (text, index) => text.slice(0, index).split('\n').length

// Blank out comments and string literals, keeping every line break and offset.
function code(source) {
  return source.replace(/--[^\n]*|\/\*[\s\S]*?\*\/|'(?:[^']|'')*'/g, token => token.replace(/[^\n]/g, ' '))
}

export function violations(file, source) {
  const sql = code(source).toLowerCase()
  const found = new Map()
  const report = (index, message) => {
    const line = lineOf(sql, index)
    if (!found.has(line)) found.set(line, `${file}:${line}: ${message}`)
  }
  for (const table of sql.matchAll(/\bcreate\s+(?:unlogged\s+)?table\s+(?:if\s+not\s+exists\s+)?([\w."]+)\s*\(/g)) {
    const name = bare(table[1])
    if (CATEGORY.test(name)) report(table.index, `table ${name} is a category table`)
    const start = table.index + table[0].length
    let depth = 1, end = start
    while (end < sql.length && depth > 0) {
      if (sql[end] === '(') depth++
      if (sql[end] === ')') depth--
      end++
    }
    // Column definitions are the top-level, comma-separated items of the body.
    let item = start
    depth = 0
    for (let i = start; i < end; i++) {
      if (sql[i] === '(') depth++
      if (sql[i] === ')') depth--
      if ((sql[i] === ',' && depth === 0) || i === end - 1) {
        const column = /^\s*("?)(\w+)\1/.exec(sql.slice(item, i))
        if (column && !NOT_A_COLUMN.test(column[2]) && CATEGORY.test(column[2]) && !ALLOWED_COLUMNS.has(`${name}.${column[2]}`)) {
          report(item + column.index + column[0].length - column[2].length, `column ${name}.${column[2]} is a category column`)
        }
        item = i + 1
      }
    }
  }
  for (const added of sql.matchAll(/\balter\s+table\s+(?:only\s+)?(?:if\s+exists\s+)?([\w."]+)[^;]*?\badd\s+(?:column\s+)?(?:if\s+not\s+exists\s+)?("?)(\w+)\2/g)) {
    const name = bare(added[1])
    if (!NOT_A_COLUMN.test(added[3]) && CATEGORY.test(added[3]) && !ALLOWED_COLUMNS.has(`${name}.${added[3]}`)) {
      report(added.index, `column ${name}.${added[3]} is a category column`)
    }
  }
  for (const hit of sql.matchAll(RELATION)) report(hit.index, `${hit[1]} names a product category table or column`)
  return [...found.entries()].sort((a, b) => a[0] - b[0]).map(entry => entry[1])
}

async function sqlFiles(target) {
  if (target.endsWith('.sql')) return [target]
  const out = []
  for (const entry of await readdir(target, {withFileTypes: true}).catch(() => [])) {
    const file = path.join(target, entry.name)
    if (entry.isDirectory() && entry.name !== 'node_modules') out.push(...await sqlFiles(file))
    if (entry.isFile() && file.endsWith('.sql') && !file.endsWith('.down.sql')) out.push(file)
  }
  return out
}

// The schema, the migrations that build it, the role grants and every query a service runs.
export const SCOPE = ['db/schema.sql', 'db/migrations', 'db/roles', 'services/api/internal/persistence', 'services/storefront/internal/persistence', 'services/jobs/internal/persistence', 'services/server/internal/persistence']

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  const {values} = parseArgs({options: {scope: {type: 'string', multiple: true}}})
  const files = (await Promise.all((values.scope ?? SCOPE).map(sqlFiles))).flat()
  const hits = (await Promise.all(files.map(async file => violations(file, await readFile(file, 'utf8'))))).flat()
  if (hits.length) {
    console.error('check-no-categories: products have no categories; use collections (packages/contracts/catalog-collections.md)\n  ' + hits.join('\n  '))
    process.exitCode = 1
  } else console.log(`check-no-categories: ok (${files.length} files)`)
}
