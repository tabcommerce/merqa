// Functions were removed (roadmap §7A, G2): the executor child process, its runtime and ABI,
// artifact upload and publication, the executor's database role and its tables. This gate refuses
// them coming back in the three places they lived: the schema, the role directory and the Go tree.
//
// node scripts/ci/check-no-functions.mjs   checks the tree
//
// ponytail: lexical. It reads db/schema.sql, the names and text of db/roles/*.sql, tracked paths
// and the text of tracked product files. Documents (*.md) and the lockfile are not product code:
// they may name what was removed.
import { execFileSync } from 'node:child_process'
import { readFileSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

export const TABLES = ['app_function_artifacts', 'app_publications', 'function_caller_epochs', 'function_executor_status']
export const ROUTINES = ['function_executor_owns_lock', 'function_executor_role_is_restricted']
export const COLUMNS = ['functions_state', 'functions_reason', 'functions_changed_at']

// Directories and files that held Functions. A path under one of them is a finding.
export const PATHS = [
  'packages/go/platform/appfunctions/',
  'packages/go/platform/wasm/',
  'packages/go/domain/commerce/pricing/functions.go',
  'services/api/cmd/functions/',
  'services/api/cmd/functionsbench/',
  'services/api/internal/bootstrap/functions/',
  'services/api/internal/http/routes/functions/',
  'services/api/internal/modules/functions/',
  'db/roles/functions-executor.sql',
]

// The removal's acceptance search over product code.
const TEXT = /functions-executor|appfunctions|wasm/i
const SELF = /^scripts\/ci\/check-no-functions(\.test)?\.mjs$/
const notProduct = (path) => path.endsWith('.md') || path.startsWith('docs/plan/evidence/') || path === 'pnpm-lock.yaml' || SELF.test(path)

/** schemaProblems reads a pg_dump schema for the removed tables, routines and columns. */
export function schemaProblems(sql) {
  const problems = []
  for (const table of TABLES) {
    if (new RegExp(`^CREATE TABLE (?:\\w+\\.)?${table} \\(`, 'm').test(sql)) problems.push(`db/schema.sql creates the Functions table ${table}`)
  }
  for (const routine of ROUTINES) {
    if (new RegExp(`^CREATE (?:OR REPLACE )?FUNCTION (?:\\w+\\.)?${routine}\\(`, 'm').test(sql)) problems.push(`db/schema.sql creates the Functions routine ${routine}`)
  }
  for (const column of COLUMNS) {
    if (new RegExp(`^\\s+${column} `, 'm').test(sql)) problems.push(`db/schema.sql has the Functions column ${column}`)
  }
  return problems
}

/** roleProblems reads the role directory: {name: text} of its *.sql files. */
export function roleProblems(roles) {
  const problems = []
  for (const [name, text] of Object.entries(roles)) {
    if (/function/i.test(name)) problems.push(`db/roles/${name} is a Functions role file`)
    for (const object of [...TABLES, ...ROUTINES, ...COLUMNS]) {
      if (new RegExp(`\\b${object}\\b`).test(text)) problems.push(`db/roles/${name} grants on the Functions object ${object}`)
    }
  }
  return problems
}

/** treeProblems reads tracked paths and, through read(path), the text of product files. */
export function treeProblems(paths, read) {
  const problems = []
  for (const path of paths) {
    const home = PATHS.find((prefix) => path === prefix || (prefix.endsWith('/') && path.startsWith(prefix)))
    if (home) {
      problems.push(`${path} is in the removed Functions tree ${home}`)
      continue
    }
    if (notProduct(path)) continue
    if (TEXT.test(path)) {
      problems.push(`${path} is named after Functions`)
      continue
    }
    const line = read(path).split('\n').findIndex((text) => TEXT.test(text))
    if (line >= 0) problems.push(`${path}:${line + 1} names Functions (functions-executor, appfunctions or wasm)`)
  }
  return problems
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const roles = Object.fromEntries(readdirSync('db/roles').filter((name) => name.endsWith('.sql')).map((name) => [name, readFileSync(`db/roles/${name}`, 'utf8')]))
  // Text files only: -I leaves binaries out, and a deleted but still indexed path has no text.
  const tracked = execFileSync('git', ['grep', '-I', '-l', '-z', '--cached', '-e', ''], { encoding: 'utf8', maxBuffer: 64 << 20 }).split('\0').filter(Boolean)
  const read = (path) => {
    try {
      return readFileSync(path, 'utf8')
    } catch {
      return ''
    }
  }
  const all = execFileSync('git', ['ls-files', '-z'], { encoding: 'utf8', maxBuffer: 64 << 20 }).split('\0').filter(Boolean)
  const present = new Set(tracked)
  const problems = [
    ...schemaProblems(readFileSync('db/schema.sql', 'utf8')),
    ...roleProblems(roles),
    ...treeProblems(all, (path) => (present.has(path) ? read(path) : '')),
  ]
  if (problems.length) {
    console.error(`check-no-functions: Functions were removed and must not come back\n  ${problems.join('\n  ')}`)
    process.exit(1)
  }
  console.log('check-no-functions: ok')
}
