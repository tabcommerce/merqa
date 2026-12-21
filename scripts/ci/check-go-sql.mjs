// Go persistence rules from docs/ai/coding-rules.md:
// - business code does not run inline SQL; SQLc owns queries;
// - no SQL inside item loops (range loops, or three-clause loops with a
//   condition); multi-row work is one set-based query per logical batch.
//
// ponytail: lexical scan, not a Go parser. It recognises the SQLc handles this
// repository uses (`q`, `sqlc.New(...)`) and driver calls that take ctx, and
// treats bare `for {}`, condition-only and `for i := 1; ; i++` loops as
// lifecycle/pagination/retry loops. Upgrade path: go/analysis on typed
// *sqlc.Queries and pgx receivers if a violation slips past these shapes.
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join, relative, sep } from 'node:path'

const SKIP_DIRS = ['/internal/persistence/postgres/sqlc/']

// Exact lines allowed to run SQL outside SQLc, each with its reason.
export const INLINE_SQL_ALLOWLIST = [
  {
    path: 'services/storefront/internal/modules/themecache/cache.go',
    pattern: /conn\.Exec\(ctx, "LISTEN theme_changed"\)/,
    reason: 'LISTEN is a connection command for theme change notification, not a query SQLc can represent.',
  },
  {
    path: 'services/jobs/internal/modules/storeexit/instance.go',
    pattern: /^\s*rows, err := tx\.Query\(ctx, "SELECT to_jsonb\(t\) FROM "\+table\+" t"\+where\+" ORDER BY to_jsonb\(t\)"\)$/,
    reason: 'Canonical JSON rows stream from the current compiled instanceTables relation, using its fixed filter.',
  },
  {
    path: 'services/jobs/internal/modules/storeexit/instance.go',
    pattern: /^\s*if _, err := tx\.Exec\(ctx, "ALTER TABLE "\+table\+" DISABLE TRIGGER USER"\); err != nil \{$/,
    reason: 'The offline loader disables user triggers for the current compiled relation while keeping FK triggers active.',
  },
  {
    path: 'services/jobs/internal/modules/storeexit/instance.go',
    pattern: /^\s*if _, err = tx\.Exec\(ctx, "ALTER TABLE "\+table\+" ENABLE TRIGGER USER"\); err != nil \{$/,
    reason: 'Restore the current compiled relation’s user triggers before verifying its rows.',
  },
  {
    path: 'services/jobs/internal/modules/storeexit/sequences.go',
    pattern: /^\s*if err := tx\.QueryRow\(ctx, "SELECT ARRAY\["\+strings\.Join\(maxima, ","\)\+"\]"\)\.Scan\(&high\); err != nil \{$/,
    reason: 'Read all allocator high-water marks together. Only SQL-quoted relation and column names from pg_catalog enter the array query.',
  },
]

const INLINE_SQL = /\.(?:Query|QueryRow|Exec)\s*\(\s*\w+\s*,\s*["`]/
const SQLC_CALL = /\bq\.[A-Z]\w*\s*\(|\bsqlc\.New\((?:[^()]|\([^()]*\))*\)\.[A-Z]\w*\s*\(/
const DRIVER_CALL = /\.(?:Begin|BeginTx|Commit|Rollback|Query|QueryRow|Exec|SendBatch)\s*\(\s*ctx\b/

export function scanSource(path, source) {
  const findings = []
  if (/^\/\/ Code generated .* DO NOT EDIT\.$/m.test(source.split('\n', 5).join('\n'))) return findings
  const stack = []
  let pending = null
  let blockComment = false
  source.split(/\r?\n/).forEach((original, index) => {
    const stripped = stripGoLine(original, blockComment)
    blockComment = stripped.blockComment
    const line = stripped.line
    const where = `${path}:${index + 1}`

    if (INLINE_SQL.test(original) && !INLINE_SQL_ALLOWLIST.some((entry) => entry.path === path && entry.pattern.test(original))) {
      findings.push(`${where}: inline SQL outside SQLc: ${original.trim()}`)
    }
    // Batching this read would let a disconnected collector delete using an obsolete snapshot.
    const liveFeedCheck = path === 'services/jobs/internal/modules/feeds/reclaim.go' &&
      line.trim() === 'referenced, err := q.FeedReclaimReferenced(ctx, sqlc.FeedReclaimReferencedParams{Ticket: row.Ticket, ObjectID: row.ObjectID})'
    if (!liveFeedCheck && stack.some((frame) => frame === 'item') && (SQLC_CALL.test(line) || DRIVER_CALL.test(line))) {
      findings.push(`${where}: SQL inside an item loop: ${original.trim()}`)
    }

    const loop = /\bfor\b(.*)$/.exec(line)
    if (loop) pending = loopKind(loop[1])
    for (const char of line) {
      if (char === '{') {
        stack.push(pending ?? 'block')
        pending = null
      } else if (char === '}') {
        stack.pop()
      }
    }
  })
  return findings
}

function loopKind(header) {
  const clause = header.split('{')[0]
  if (/\brange\b/.test(clause)) return 'item'
  const parts = clause.split(';')
  if (parts.length === 3 && parts[1].trim() !== '') return 'item'
  return 'lifecycle'
}

function stripGoLine(line, inBlockComment) {
  let result = ''
  let blockComment = inBlockComment
  let quote = null
  let escaped = false
  for (let i = 0; i < line.length; i += 1) {
    const char = line[i]
    const next = line[i + 1]
    if (blockComment) {
      if (char === '*' && next === '/') {
        blockComment = false
        i += 1
      }
      continue
    }
    if (quote) {
      if (quote !== '`' && escaped) {
        escaped = false
        continue
      }
      if (quote !== '`' && char === '\\') {
        escaped = true
        continue
      }
      if (char === quote) {
        quote = null
        result += char
      }
      continue
    }
    if (char === '/' && next === '/') break
    if (char === '/' && next === '*') {
      blockComment = true
      i += 1
      continue
    }
    if (char === '"' || char === "'" || char === '`') quote = char
    result += char
  }
  return { line: result, blockComment }
}

function goFiles(dir) {
  if (!existsSync(dir)) return []
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return goFiles(path)
    return entry.name.endsWith('.go') && !entry.name.endsWith('_test.go') ? [path] : []
  })
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const root = process.cwd()
  const findings = ['services', 'apps']
    .filter((group) => group !== 'apps' || existsSync(join(root, group)))
    .flatMap((group) => readdirSync(join(root, group))
      .flatMap((name) => goFiles(join(root, group, name, 'internal'))))
    .map((file) => relative(root, file).split(sep).join('/'))
    .filter((file) => !SKIP_DIRS.some((dir) => file.includes(dir)))
    .flatMap((file) => scanSource(file, readFileSync(join(root, file), 'utf8')))
  if (findings.length > 0) {
    findings.forEach((finding) => console.error(finding))
    console.error('Use SQLc queries, and batch multi-row work into one set-based query (docs/ai/coding-rules.md).')
    process.exit(1)
  }
  console.log('go sql checks passed')
}
