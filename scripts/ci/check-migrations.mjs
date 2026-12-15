// Migration history rules (db/README.md "Released migrations"):
// - every migration has an up and a down file, named NNNNNN_<name>.(up|down).sql;
// - a released migration never changes: db/migrations.sum freezes its files' SHA-256;
// - a new migration is numbered above the frozen head, without gaps, so a database that already
//   passed a version never silently skips a late, lower-numbered file (golang-migrate only
//   records the newest version).
//
// node scripts/ci/check-migrations.mjs           checks the tree
// node scripts/ci/check-migrations.mjs --freeze VERSION  freezes through the applied version
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const DIR = 'db/migrations'
const SUM = 'db/migrations.sum'
const FILE = /^(\d{6})_([a-z0-9_]+)\.(up|down)\.sql$/

export function digest(content) {
  return createHash('sha256').update(content).digest('hex')
}

/** freeze lists every migration file with its digest, one "<sha256>  <file>" line each. */
export function freeze(files) {
  return [...files.keys()].filter((name) => FILE.test(name)).sort()
    .map((name) => `${digest(files.get(name))}  ${name}`).join('\n') + '\n'
}

function parseSum(sum) {
  const frozen = new Map()
  for (const line of sum.split('\n')) {
    const m = /^([0-9a-f]{64}) {2}(\S+)$/.exec(line.trim())
    if (m) frozen.set(m[2], m[1])
  }
  return frozen
}

// ponytail: scan top-level PostgreSQL DDL only. Quoted bodies (including DO) are data here.
// Review procedural/dynamic SQL, name resolution and type/constraint semantics separately.
// Routine ownership uses simple signatures; overloads with complex parameters need review.
// If migrations need those forms routinely, replace this scanner with a PostgreSQL grammar.
function* sqlTokens(sql) {
  const token = /\s+|--[^\r\n]*|\/\*|\$(?:[a-z_]\w*)?\$|[eE]'(?:\\[\s\S]|''|[^'\\])*'|'(?:''|[^'])*'|"(?:""|[^"])*"|[a-z_\u0080-\uFFFF][\w$\u0080-\uFFFF]*|[\s\S]/giy
  let match
  while ((match = token.exec(sql))) {
    const word = match[0]
    if (word === '/*') {
      const boundary = /\/\*|\*\//g
      boundary.lastIndex = token.lastIndex
      let depth = 1
      while (depth && (match = boundary.exec(sql))) depth += match[0] === '/*' ? 1 : -1
      token.lastIndex = depth ? sql.length : boundary.lastIndex
    } else if (word.startsWith('$') && word.endsWith('$') && word.length >= 2) {
      const end = sql.indexOf(word, token.lastIndex)
      token.lastIndex = end < 0 ? sql.length : end + word.length
      yield "''"
    } else if (!/^\s/.test(word)) {
      yield /^e?'/i.test(word) ? "''" : word
    }
  }
}

const ID = String.raw`(?:"(?:""|[^"])*"|[a-z_\u0080-\uFFFF][\w$\u0080-\uFFFF]*)`
const TABLE = `(${ID}(?: \\. ${ID})?)`
const revokeTables = new RegExp(`^REVOKE .+? ON (?:TABLE )?(${TABLE}(?:, ${TABLE})*) FROM `, 'is')
const relation = '(?:TABLE|(?:MATERIALIZED )?VIEW)'
const routine = '(?:FUNCTION|PROCEDURE|ROUTINE)'
const createRelation = new RegExp(`^CREATE (?:(?:TEMP|TEMPORARY|UNLOGGED|RECURSIVE) )?${relation} (?!IF NOT EXISTS )${TABLE}`, 'i')
const dropObject = new RegExp(`^DROP (${relation}|${routine}) (?:IF EXISTS )?(.+)$`, 'is')
const createRoutine = new RegExp(`^CREATE (?:FUNCTION|PROCEDURE) (${TABLE} \\( [^()]*\\))`, 'i')
const renameRoutine = new RegExp(`^ALTER ${routine} (.+) RENAME TO (${ID})$`, 'is')
const alterRelation = new RegExp(`^ALTER ${relation} (?:IF EXISTS )?(?:ONLY )?${TABLE} (?:\\* )?(.*)$`, 'is')
const addColumn = new RegExp(`^ADD (?:COLUMN )?(?!(?:COLUMN|IF NOT EXISTS|CONSTRAINT|PRIMARY|CHECK|FOREIGN|UNIQUE|EXCLUDE) )(${ID}) `, 'i')
const dropColumn = new RegExp(`^DROP (?!CONSTRAINT )(?:COLUMN )?(?:IF EXISTS )?(${ID})(?: |$)`, 'i')
const renameColumn = new RegExp(`^RENAME (?:COLUMN )?(${ID}) TO (${ID})$`, 'i')
const notNull = new RegExp(`^ALTER (?:COLUMN )?(${ID}) SET NOT NULL$`, 'i')

// Normalize quoted/unquoted spelling while preserving case and schema boundaries.
function identifierKey(name) {
  return JSON.stringify(name.match(new RegExp(ID, 'gi')).map((id) =>
    id.startsWith('"') ? id.slice(1, -1).replaceAll('""', '"') : id.toLowerCase()))
}

// Overloads with the same name are independent dependencies. Only infer ownership of
// simple signatures. A named argument with a built-in type has the same identity as its type.
function routineKey(target) {
  const match = new RegExp(`^${TABLE} \\( ([^()]*)\\)$`, 'i').exec(target)
  if (!match) return undefined
  const types = match[2].trim().split(' , ').map((arg) => {
    const simple = /^(?!(?:OUT|INOUT|VARIADIC) )(?:IN )?(?:[a-z_][\w$]* )?(smallint|integer|bigint|boolean|uuid|text|jsonb|timestamptz)$/i.exec(arg)
    return simple ? simple[1].toLowerCase() : arg
  })
  return JSON.stringify([identifierKey(match[1]), types])
}

function destructiveStatements(sql) {
  const findings = []
  const relations = new Set()
  const routines = new Set()
  const columns = new Map()
  let parts = [''], depth = 0, header = true
  function inspect([first, ...rest]) {
    // An unqualified name may now resolve to another schema or role's table.
    if (/^(?:(?:SET|RESET) (?:LOCAL |SESSION )?(?:SEARCH_PATH|SCHEMA|ROLE|AUTHORIZATION|ALL)\b|DISCARD (?:TEMP|ALL)\b|ROLLBACK\b)/i.test(first)) {
      relations.clear()
      routines.clear()
      columns.clear()
    }
    const created = createRelation.exec(first)
    if (created) relations.add(identifierKey(created[1]))
    const createdRoutine = createRoutine.exec(first)
    if (createdRoutine) routines.add(routineKey(createdRoutine[1]))
    const renamed = renameRoutine.exec(first)
    if (renamed) {
      if (!routines.delete(routineKey(renamed[1]))) findings.push(first)
      else {
        const next = renamed[1].replace(new RegExp(`${ID}(?= \\()`, 'i'), () => renamed[2])
        routines.add(routineKey(next))
      }
      return
    }
    const drop = dropObject.exec(first)
    if (drop) {
      const isRoutine = /^(FUNCTION|PROCEDURE|ROUTINE)$/i.test(drop[1])
      for (const target of [drop[2], ...rest]) {
        const name = target.replace(/ (CASCADE|RESTRICT)$/i, '')
        const owned = isRoutine ? routines.delete(routineKey(name)) : relations.delete(identifierKey(name))
        if (!owned) findings.push(`DROP ${drop[1]} ${name}`)
        if (!isRoutine) columns.delete(identifierKey(name))
      }
      return
    }
    if (/^REVOKE /i.test(first)) {
      const statement = [first, ...rest].join(', ')
      const targets = revokeTables.exec(statement)?.[1]
      if (targets) {
        const names = targets.match(new RegExp(TABLE, 'gi'))
        if (names.some((name) => !relations.has(identifierKey(name)))) findings.push(statement)
      } else if (/ ON ALL TABLES IN SCHEMA /i.test(statement)) findings.push(statement)
      return
    }
    const alter = alterRelation.exec(first)
    if (!alter) return
    const table = identifierKey(alter[1])
    const added = columns.get(table) ?? new Set()
    columns.set(table, added)
    for (const action of [alter[2], ...rest]) {
      const add = addColumn.exec(action)
      const drop = dropColumn.exec(action)
      const rename = renameColumn.exec(action)
      const required = notNull.exec(action)
      if (add) added.add(identifierKey(add[1]))
      if (drop || rename || required) {
        const column = identifierKey((drop || rename || required)[1])
        if (!relations.has(table) && !added.has(column)) findings.push(first.slice(0, first.length - alter[2].length) + action)
        if (drop || rename) {
          const owned = added.delete(column)
          if (owned && rename) added.add(identifierKey(rename[2]))
        }
      } else if (/^RENAME TO /i.test(action)) {
        if (!relations.delete(table)) findings.push(first.slice(0, first.length - alter[2].length) + action)
        else {
          const qualified = alter[1].replace(new RegExp(`${ID}$`, 'i'), () => action.slice(10))
          relations.add(identifierKey(qualified))
        }
      }
    }
  }
  for (const word of sqlTokens(sql)) {
    if (word.startsWith('--')) {
      if (header && isPrerequisite(word)) return []
      continue
    }
    header = false
    if (word === ';') {
      inspect(parts)
      parts = ['']
    } else if (word === ',' && depth === 0) {
      parts.push('')
    } else {
      if (word === '(') depth++
      if (word === ')') depth--
      parts[parts.length - 1] += (parts.at(-1) ? ' ' : '') + word
    }
  }
  inspect(parts)
  return findings
}

function isPrerequisite(comment) {
  const ref = /^-- previous-release: (\S+)\s*$/.exec(comment)?.[1]
  return ref && (/^[a-f\d]{40}$/.test(ref) ||
    (/^docs\/plan\/[\w-]+\.md$/.test(ref) && statSync(ref, { throwIfNoEntry: false })?.isFile()))
}

export function frozenHead(sum) {
  const versions = [...parseSum(sum).keys()].filter((name) => FILE.test(name) && name.endsWith('.up.sql'))
  return versions.length ? Number(versions.sort().at(-1).slice(0, 6)) : 0
}

/** checkMigrations returns one message per broken rule; files maps file name to content. */
export function checkMigrations(files, sum) {
  const errors = []
  const frozen = parseSum(sum)
  const versions = new Map()
  for (const name of [...files.keys()].sort()) {
    const m = FILE.exec(name)
    if (!m) {
      errors.push(`${name} is not a migration file (NNNNNN_<name>.up.sql or .down.sql)`)
      continue
    }
    if (m[3] === 'up' && !frozen.has(name)) {
      const sql = files.get(name).toString()
      for (const statement of destructiveStatements(sql)) {
        errors.push(`${name}: ${statement} needs a compatible previous release; add "-- previous-release: <40-hex commit or existing docs/plan/file.md>" at the top`)
      }
    }
    const key = `${m[1]}_${m[2]}`
    const entry = versions.get(m[1]) ?? { names: new Set(), kinds: new Set() }
    entry.names.add(key)
    entry.kinds.add(m[3])
    versions.set(m[1], entry)
  }
  for (const [name, hash] of frozen) {
    if (!files.has(name)) errors.push(`${name} was released and is missing`)
    else if (digest(files.get(name)) !== hash) errors.push(`${name} changed after it was released; add a new migration instead`)
  }
  const head = String(frozenHead(sum)).padStart(6, '0')
  let previous = head
  for (const version of [...versions.keys()].sort()) {
    const { names, kinds } = versions.get(version)
    for (const key of names) {
      if (!kinds.has('up')) errors.push(`${key} has no up migration`)
      if (!kinds.has('down')) errors.push(`${key} has no down migration`)
    }
    if (names.size > 1) errors.push(`${version} is used by more than one migration: ${[...names].join(', ')}`)
    const released = [...names].every((key) => frozen.has(`${key}.up.sql`))
    if (released) continue
    if (version <= head) {
      for (const key of names) errors.push(`${key} is at or below the frozen head ${head}; number it after the newest migration`)
      continue
    }
    if (Number(version) !== Number(previous) + 1) {
      errors.push(`${version} leaves a gap after ${previous}`)
    }
    previous = version
  }
  return errors
}

const MARKER = 'db/migrations.frozen.json'

function releaseChecks(files, sum, ref) {
  const git = (...args) => execFileSync('git', args, {encoding: 'utf8'}).trimEnd()
  let base
  try {
    base = git('merge-base', 'HEAD', ref)
  } catch {
    return [`cannot resolve merge base with ${ref}; git fetch the base and its history`]
  }
  const wasFrozen = Boolean(git('ls-tree', '--name-only', base, '--', MARKER))
  if (!statSync(MARKER, {throwIfNoEntry: false})) return wasFrozen ? ['freeze marker was removed'] : []
  const errors = []
  if (freeze(files) !== sum) errors.push('db/migrations.sum must list every released file with its current digest')
  const headSource = readFileSync('packages/go/platform/schemaversion/check.go', 'utf8')
  if (Number(/^const Head = (\d+)$/m.exec(headSource)?.[1]) !== frozenHead(sum)) errors.push('schema Head must equal the newest migration')
  if (!wasFrozen) return errors
  const previous = git('show', base + ':' + SUM)
  if (!sum.startsWith(previous + '\n')) errors.push('released migrations.sum lines must be preserved')
  errors.push(...checkMigrations(files, previous))
  const old = parseSum(previous)
  for (const [name, bytes] of files) {
    if (!name.endsWith('.up.sql') || old.has(name)) continue
    let words = []
    for (const word of [...sqlTokens(bytes.toString()), ';']) {
      if (word.startsWith('--')) continue
      if (word !== ';') {
        words.push(word.startsWith('"') ? 'identifier' : word)
        continue
      }
      const stmt = words.join(' ')
      words = []
      if (/^(?:BEGIN|COMMIT|END|ABORT|ROLLBACK|VACUUM|START TRANSACTION|PREPARE TRANSACTION|ALTER SYSTEM)\b|^ALTER TYPE .* ADD VALUE\b|^(?:CREATE|DROP|REINDEX) .*\bCONCURRENTLY\b/i.test(stmt)) {
        errors.push(`${name}: migration must run in a single transaction: ${stmt}`)
      }
    }
  }
  return errors
}

function readTree() {
  return new Map(readdirSync(DIR).map((name) => [name, readFileSync(join(DIR, name))]))
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const files = readTree()
  const sum = readFileSync(SUM, 'utf8')
  const args = process.argv.slice(2)
  let selected = files
  if (args[0] === '--freeze') {
    const [flag, bound] = args
    if (args.length !== 2 || flag !== '--freeze' || !/^\d{1,6}$/.test(bound)) {
      console.error('usage: node scripts/ci/check-migrations.mjs [--freeze <applied schema version>]')
      process.exit(1)
    }
    const version = Number(bound)
    selected = new Map([...files].filter(([name]) => Number(name.slice(0, 6)) <= version))
    const head = frozenHead(sum)
    const hasBound = [...selected.keys()].some((name) => FILE.exec(name)?.[1] === String(version).padStart(6, '0') && name.endsWith('.up.sql'))
    if (version < head || !hasBound) {
      console.error(`cannot freeze through ${bound}: use an existing migration at or above frozen head ${head}`)
      process.exit(1)
    }
  }
  const errors = checkMigrations(selected, sum)
  if (args[0] !== '--freeze') {
    if (args.length && (args.length !== 2 || args[0] !== '--base')) throw new Error('expected --base REF or --freeze VERSION')
    const declarations = JSON.parse(readFileSync('services/db-migrator/internal/bootstrap/reversibility.json', 'utf8'))
    for (const name of files.keys()) {
      const match = FILE.exec(name)
      if (match?.[3] !== 'up') continue
      const version = Number(match[1])
      if (typeof declarations[version]?.down !== 'boolean') errors.push(`reversibility.json needs an explicit down declaration for migration ${version}`)
    }
    errors.push(...releaseChecks(files, sum, args[1] ?? 'origin/main'))
  }
  if (errors.length) {
    for (const e of errors) console.error(`check-migrations: ${e}`)
    process.exit(1)
  }
  if (args[0] === '--freeze') {
    writeFileSync(SUM, freeze(selected))
    console.log(`froze ${selected.size} migration files through ${args[1]} in ${SUM}`)
  } else console.log('check-migrations: ok')
}
