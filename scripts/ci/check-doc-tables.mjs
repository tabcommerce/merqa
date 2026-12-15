// The architecture document's platform storage section must name exactly the
// tables db/schema.sql has: a table the document lists but the schema lacks is
// a design that was never built or was removed, and a table the schema has but
// the document lacks is storage nobody placed in a family. Both have misled
// work that read the document as the system boundary (AGENTS.md).
//
// The section is the text between the two markers below. Every backticked
// lower_snake_case name inside it is read as a table name.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

export const START = '<!-- platform-tables:start -->'
export const END = '<!-- platform-tables:end -->'

// pg_dump creates each child first and attaches it to its parent separately.
export function attachedPartitions(sql) {
  return new Set([...sql.matchAll(/^ALTER TABLE (?:ONLY )?[\w".]+\s+ATTACH PARTITION ([\w".]+)\s+(?:FOR VALUES|DEFAULT)\b/gim)]
    .map(([, child]) => child.replace(/"/g, '').toLowerCase().replace(/^public\./, '')))
}

export function schemaTables(sql) {
  const partitions = attachedPartitions(sql)
  return [...sql.matchAll(/^CREATE TABLE ((?:public|commerce)\.[a-z0-9_]+) \(/gm)]
    .map((m) => m[1].replace(/^public\./, '')).filter((name) => !partitions.has(name))
}

export function documentedTables(markdown) {
  const start = markdown.indexOf(START)
  const end = markdown.indexOf(END)
  if (start < 0 || end < start) return null
  return [...markdown.slice(start + START.length, end).matchAll(/`((?:commerce\.)?[a-z][a-z0-9_]*)`/g)].map((m) => m[1])
}

// compare returns one message per difference; none means the two agree.
export function compare(markdown, sql) {
  const documented = documentedTables(markdown)
  if (documented === null) return [`the platform storage section is not marked with ${START} … ${END}`]
  const existing = new Set(schemaTables(sql))
  const seen = new Set()
  const problems = []
  // pg_dump emits foreign keys after tables. Only mirror tables can depend on
  // other mirror tables: GC must never cascade into financial or SaaS data.
  for (const [, source, target] of sql.matchAll(/^ALTER TABLE (?:ONLY )?([\w.]+)\s+ADD CONSTRAINT \w+ FOREIGN KEY [^;]*? REFERENCES (commerce\.mirror_\w+)\(/gm)) {
    if (!source.startsWith('commerce.mirror_')) problems.push(`${source} must not reference rebuildable ${target}`)
  }
  for (const name of documented) {
    if (seen.has(name)) problems.push(`\`${name}\` is listed twice: a table belongs to one family`)
    seen.add(name)
    if (!existing.has(name)) problems.push(`\`${name}\` is documented but db/schema.sql has no such table`)
  }
  for (const name of [...existing].sort()) {
    if (!seen.has(name)) problems.push(`\`${name}\` exists in db/schema.sql but no family in the document lists it`)
  }
  return problems
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const problems = compare(readFileSync('Project_W_ARCHITECTURE.md', 'utf8'), readFileSync('db/schema.sql', 'utf8'))
  if (problems.length) {
    console.error(`check-doc-tables: Project_W_ARCHITECTURE.md §3 and db/schema.sql disagree\n  ${problems.join('\n  ')}`)
    process.exit(1)
  }
  console.log('check-doc-tables: ok')
}
