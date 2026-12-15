// The merchant documentation (docs/self-hosting, the import and ERP guides, docs/api/integrations.md) is
// written for one owner running one store. This gate checks what can be checked mechanically: the
// pages exist and are reachable from the index, each says whom it applies to, relative links and
// anchors resolve, every documented `merqa-server` subcommand is registered in the binary, every
// documented environment variable is read by the engine, the key custody and backup-first steps are
// there, the CDN sentences are there, the external apps guide states its limits, and nothing addresses agencies, gates Markets or languages
// behind a plan, or names the private Host repository. Whether a page can be followed is proven by
// walking it, not here (docs/plan/2026-12-10-s5-merchant-docs.md).
//
// node scripts/ci/check-merchant-docs.mjs   checks the tree
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { posix } from 'node:path'
import { fileURLToPath } from 'node:url'

export const INDEX = 'docs/self-hosting/README.md'
const APPS = 'docs/api/external-apps.md'
export const REQUIRED = [
  INDEX,
  'docs/self-hosting/build-from-source.md',
  'docs/self-hosting/install.md',
  'docs/self-hosting/configuration.md',
  'docs/self-hosting/upgrade.md',
  'docs/self-hosting/backup-and-restore.md',
  'docs/self-hosting/move-your-store.md',
  'docs/self-hosting/cdn-and-caching.md',
  'docs/self-hosting/merqa-host-and-self-hosting.md',
  'docs/self-hosting/troubleshooting.md',
  'docs/guides/import-from-woocommerce.md',
  'docs/guides/options-specifications-and-filters.md',
  'docs/guides/connect-an-erp.md',
  'docs/api/integrations.md',
  APPS,
]
const MERCHANT = (path) => path.startsWith('docs/self-hosting/') || REQUIRED.includes(path)

const APPLIES = /^Applies to: (Self-hosted|Merqa Host|Both)\s*$/m

/** lines yields [text, fenced, language] for each line, fenced meaning inside a ``` block of that language. */
function lines(text) {
  let fenced = false
  let language = ''
  const out = []
  for (const line of text.split('\n')) {
    const fence = /^\s*```\s*([\w-]*)/.exec(line)
    if (fence) {
      fenced = !fenced
      language = fenced ? fence[1].toLowerCase() : ''
      continue
    }
    out.push([line, fenced, language])
  }
  return out
}

// Fenced blocks whose NAME=value lines are the store's configuration. Shell blocks assign shell variables.
const CONFIG_BLOCKS = new Set(['', 'ini', 'env', 'dotenv'])

/** prose is the text outside fenced blocks and inline code. */
const prose = (text) => lines(text).filter(([, fenced]) => !fenced).map(([line]) => line.replace(/`[^`\n]*`/g, ' ')).join('\n')

/** code is every fenced line and inline code span. */
function code(text) {
  const out = []
  for (const [line, fenced] of lines(text)) {
    if (fenced) out.push(line)
    else for (const m of line.matchAll(/`([^`\n]+)`/g)) out.push(m[1])
  }
  return out
}

/** links are the targets of [text](target) outside code. */
const links = (text) => [...prose(text).matchAll(/\]\(([^)\s]+)(?:\s+"[^"]*")?\)/g)].map((m) => m[1])

/** slugs are the GitHub anchors of a page's headings. */
export function slugs(text) {
  const seen = new Map()
  const out = new Set()
  for (const [line, fenced] of lines(text)) {
    const m = !fenced && /^#{1,6}\s+(.*?)\s*#*\s*$/.exec(line)
    if (!m) continue
    const base = m[1].toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, '').trim().replace(/\s/g, '-')
    const n = seen.get(base) ?? 0
    seen.set(base, n + 1)
    out.add(n ? `${base}-${n}` : base)
  }
  return out
}

const resolve = (from, target) => posix.normalize(posix.join(posix.dirname(from), target))
const external = (target) => /^[a-z][a-z0-9+.-]*:/i.test(target)

/** pageProblems: required pages exist, every merchant page has its Applies-to line and is reachable from the index. */
export function pageProblems(docs) {
  const problems = []
  for (const path of REQUIRED) if (!(path in docs)) problems.push(`${path} is a required merchant page and is missing`)
  const pages = Object.keys(docs).filter(MERCHANT).sort()
  for (const path of pages) if (!APPLIES.test(docs[path])) problems.push(`${path} has no "Applies to: Self-hosted | Merqa Host | Both" line`)
  if (!(INDEX in docs)) return problems
  const reached = new Set([INDEX])
  const queue = [INDEX]
  while (queue.length) {
    const from = queue.shift()
    for (const target of links(docs[from])) {
      if (external(target)) continue
      const path = resolve(from, target.split('#')[0] || posix.basename(from))
      if (path in docs && MERCHANT(path) && !reached.has(path)) {
        reached.add(path)
        queue.push(path)
      }
    }
  }
  for (const path of pages) if (!reached.has(path)) problems.push(`${path} is not reachable from ${INDEX}`)
  return problems
}

/** linkProblems: relative links name files that exist and anchors that a merchant page has. */
export function linkProblems(docs, exists) {
  const problems = []
  for (const from of Object.keys(docs).filter(MERCHANT).sort()) {
    for (const target of links(docs[from])) {
      if (external(target)) continue
      const [file, anchor] = target.split('#')
      const path = file ? resolve(from, file) : from
      if (!(path in docs) && !exists(path)) {
        problems.push(`${from} links to missing file ${path}`)
        continue
      }
      if (anchor !== undefined && path.endsWith('.md') && path in docs && !slugs(docs[path]).has(anchor)) {
        problems.push(`${from} links to missing anchor ${path}#${anchor}`)
      }
    }
  }
  return problems
}

/** custodyProblems: install and backup keep both sealing keys off the server; upgrade starts with a backup. */
export function custodyProblems(docs) {
  const problems = []
  for (const path of ['docs/self-hosting/install.md', 'docs/self-hosting/backup-and-restore.md']) {
    const text = docs[path] ?? ''
    const offServer = /off the server/i.test(text)
    for (const key of ['SEALING_KEY', 'PAYMENTS_SEALING_KEY']) {
      if (!offServer || !new RegExp(`(?<![A-Z_])${key}(?![A-Z_])`).test(text)) problems.push(`${path} does not tell the owner to keep ${key} off the server`)
    }
  }
  const upgrade = docs['docs/self-hosting/upgrade.md'] ?? ''
  const first = /^1\.\s+(.*)$/m.exec(prose(upgrade))
  if (!first || !/\bback(?:\s|-)?up\b/i.test(first[1])) problems.push('docs/self-hosting/upgrade.md: the first step is not a backup')
  return problems
}

// Subcommands that exist but are not taught: a down migration or a forced version on a live store
// loses data or hides an inconsistency. Restoring the backup is the documented way back.
const NOT_TAUGHT = new Set(['migrate down', 'migrate force'])
// Variables of other software that the pages may name: the official PostgreSQL image.
// Docker Compose's own settings and the PostgreSQL image's: documented, never read by the engine.
// SSL_CERT_FILE and SSL_CERT_DIR are read by Go's crypto/x509, not by engine code; the bootstrap
// only passes them on to the payment process (services/server/internal/bootstrap/child.go).
const NOT_ENGINE = new Set(['POSTGRES_PASSWORD', 'POSTGRES_USER', 'POSTGRES_DB', 'COMPOSE_PROJECT_NAME', 'COMPOSE_FILE', 'SSL_CERT_FILE', 'SSL_CERT_DIR'])

/** refProblems: documented subcommands are registered, documented variables are read. */
export function refProblems(docs, registry, engine) {
  const problems = []
  for (const path of Object.keys(docs).filter(MERCHANT).sort()) {
    const seen = new Set()
    const report = (problem) => {
      if (!seen.has(problem)) problems.push(problem)
      seen.add(problem)
    }
    const chunks = code(docs[path])
    for (const chunk of chunks) {
      for (const m of chunk.matchAll(/\bmerqa-server((?:\s+[a-z][a-z-]*)*)/g)) {
        const words = m[1].trim().split(/\s+/).filter(Boolean)
        if (!words.length) continue
        const [top, sub] = words
        if (!registry.top.has(top)) {
          report(`${path}: \`merqa-server ${top}\` is not a registered subcommand`)
          continue
        }
        const subs = registry[top]
        if (!subs) continue
        const name = `${top} ${sub ?? ''}`.trim()
        if (!sub || !subs.has(sub)) report(`${path}: \`merqa-server ${name}\` is not a registered subcommand`)
        else if (NOT_TAUGHT.has(name)) report(`${path}: \`merqa-server ${name}\` is not taught to merchants (restore the backup instead)`)
      }
    }
    const names = []
    for (const [line, fenced, language] of lines(docs[path])) {
      if (fenced) {
        const m = CONFIG_BLOCKS.has(language) && /^\s*([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)=/.exec(line)
        if (m) names.push(m[1])
        continue
      }
      for (const span of line.matchAll(/`([^`\n]+)`/g)) {
        const m = /^([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)(?:=.*)?$/.exec(span[1])
        if (m) names.push(m[1])
      }
    }
    for (const name of names) if (!engine.has(name) && !NOT_ENGINE.has(name)) report(`${path}: ${name} is not read by the engine`)
  }
  return problems
}

const AUDIENCE = [/\bagenc(?:y|ies)\b/gi, /\breseller?s?\b/gi, /\bwhite[- ]label(?:ed|ing)?\b/gi, /\bmanage (?:multiple|several|many|all your) stores\b/gi, /\bclient(?:s'|'s)? stores?\b/gi, /\bstores? for (?:your )?clients\b/gi]
const GATED = /\b(?:markets?|translations?|languages?|multi-?currency|multiple currencies|currencies)\b/i
const GATE = /\b(?:only (?:(?:available|offered|included|enabled) )?(?:on|in|with|for)|available only|exclusive to|requires? (?:a |the )?(?:paid|higher|pro|business|host)|(?:paid|pro|business|premium|enterprise) (?:plan|edition|tier)|upgrade (?:your|to) (?:a |the )?(?:plan|edition|tier)|not (?:available|included) (?:on|in|when) self-host)/i

/** positioningProblems: no agency, reseller or multi-store audience; no plan or Host gate on Markets and languages. */
export function positioningProblems(docs) {
  const problems = []
  for (const path of Object.keys(docs).filter(MERCHANT).sort()) {
    const text = prose(docs[path])
    const hits = []
    for (const pattern of AUDIENCE) for (const m of text.matchAll(pattern)) hits.push([m.index, m[0]])
    for (const [, word] of hits.sort((a, b) => a[0] - b[0])) problems.push(`${path} addresses agencies or several stores: "${word}"`)
    for (const sentence of text.replace(/\n(?!\n)/g, ' ').split(/(?<=[.!?])\s+|\n+/)) {
      const s = sentence.trim()
      if (GATED.test(s) && GATE.test(s)) problems.push(`${path} gates Markets, languages or currencies: "${s}"`)
    }
  }
  return problems
}

/** privateRepoProblems: the Host control plane's private repository is not named or linked. */
export function privateRepoProblems(docs) {
  const problems = []
  for (const path of Object.keys(docs).filter(MERCHANT).sort()) {
    for (const m of docs[path].matchAll(/[\w-]+\/merqa-host\b(?!-)|\bmerqa-host\//gi)) problems.push(`${path} names the private Host repository: "${m[0]}"`)
  }
  return problems
}

const HOST_CDN = /Merqa Host[^.\n]*Merqa CDN[^.\n]*by default|by default[^.\n]*Merqa Host[^.\n]*Merqa CDN/i
const NO_CDN = /self-hosted store (?:does not|doesn't) need a CDN|self-host[^.\n]*without a CDN/i
const NO_HTML = /(?:do not|don't|never) cache (?:the )?HTML/i

/** cdnProblems: the index and the CDN page say Merqa CDN is the Host default and self-hosting needs none. */
export function cdnProblems(docs) {
  const problems = []
  for (const path of [INDEX, 'docs/self-hosting/cdn-and-caching.md']) {
    const text = prose(docs[path] ?? '').replace(/\n(?!\n)/g, ' ')
    if (!HOST_CDN.test(text)) problems.push(`${path} does not say that Merqa Host uses Merqa CDN by default`)
    if (!NO_CDN.test(text)) problems.push(`${path} does not say that a self-hosted store works without a CDN`)
  }
  const cdn = prose(docs['docs/self-hosting/cdn-and-caching.md'] ?? '').replace(/\n(?!\n)/g, ' ')
  if (!NO_HTML.test(cdn)) problems.push('docs/self-hosting/cdn-and-caching.md does not tell an owner with their own CDN to leave HTML uncached')
  return problems
}

// What an app developer has to know before building, each as the fewest words that still say it.
const APP_LIMITS = [
  ['that stores and apps on a private network are not supported', /private network[^.]*not supported/i],
  ['that events are delivered to public addresses only', /events[^.]*public HTTPS address/i],
  ['not to poll', /do not poll/i],
  ['not to refresh tokens to keep them alive', /do not refresh[^.]*keep/i],
  ['to call /identity as soon as the tokens arrive', /call `?\/identity`? (?:once, )?(?:at once|immediately|right away)/i],
  ['to stop on a 401 until the owner authorizes the app again', /`?401`?[^.]*\bstop\b[^.]*authoriz/i],
  ['that a second port separates the Admin less than its own domain', /second port[^.]*(?:weaker|less)/i],
  ['that Merqa does not check whether an app is paid for', /(?:never|does not) checks? whether[^.]*paid/i],
  ['that the store owner can read what an app stores in the store', /owner can read[^.]*(?:secrets?|tokens?)/i],
  ['to read again and decide again after a 409', /`?409`?[^.]*read[^.]*again/i],
  ['that the data of an uninstalled app is kept for 30 days at most, or deleted at once', /keeps? your data for 30 days[^.]*delete/i],
  ['that a privacy erasure clears the app\'s fields, and not to write them back', /erase[sd]?[^.]*your fields[^.]*\. Do not write them back/i],
]

/** appProblems: the external apps guide states the limits an app has to be built around. */
export function appProblems(docs) {
  const text = (docs[APPS] ?? '').replace(/\n(?!\n)/g, ' ')
  return APP_LIMITS.filter(([, pattern]) => !pattern.test(text)).map(([what]) => `${APPS} does not say ${what}`)
}

/** check runs every rule. */
export function check(docs, { exists, registry, engine }) {
  return [
    ...pageProblems(docs), ...linkProblems(docs, exists), ...custodyProblems(docs), ...refProblems(docs, registry, engine),
    ...positioningProblems(docs), ...privateRepoProblems(docs), ...cdnProblems(docs), ...appProblems(docs),
  ]
}

/** subcommandNames reads the binary's registrations from {path: source}. */
export function subcommandNames(sources) {
  const top = new Set()
  const store = new Set()
  const migrate = new Set()
  for (const [path, text] of Object.entries(sources)) {
    if (path.startsWith('services/server/cmd/merqa-server/')) {
      for (const m of text.matchAll(/os\.Args\[1\] == "([a-z-]+)"/g)) top.add(m[1])
      for (const m of text.matchAll(/map\[string\]storeCommand\{([^}]*)\}/g)) for (const k of m[1].matchAll(/"([a-z-]+)":/g)) store.add(k[1])
      for (const m of text.matchAll(/commands\["([a-z-]+)"\]\s*=/g)) store.add(m[1])
    }
    if (path === 'services/server/internal/bootstrap/app.go') {
      for (const m of text.matchAll(/case "([a-z-]+)":/g)) top.add(m[1])
      // healthcheck is dispatched after .env loads: `args[0] == "healthcheck"`.
      for (const m of text.matchAll(/args\[0\] == "([a-z-]+)"/g)) top.add(m[1])
    }
    if (path === 'services/db-migrator/internal/bootstrap/run.go') {
      const usage = /const usage = "usage: db-migrator ([^"]+)"/.exec(text)
      for (const part of usage?.[1].split('|') ?? []) migrate.add(part.trim().split(/\s+/)[0])
    }
  }
  return { top, store, migrate }
}

const ENV_LINE = /Getenv|LookupEnv|getenv\(|config\.|platformconfig\.|Required\(|\b(?:String|Bool|Int|Duration)\(|hostList\(|probeChild\(|\benv\(|\{"[A-Z][A-Z0-9_]+", &|map\[string\]\*string/
/** envNames reads the variables the engine reads from {path: source}: Go outside tests, the source reader plugin's constants,
 * and the variables the packaged Compose files and image build define or pass on. */
export function envNames(sources) {
  const names = new Set()
  for (const [path, text] of Object.entries(sources)) {
    if (path.endsWith('.go') && !path.endsWith('_test.go')) {
      let block = false
      for (const line of text.split('\n')) {
        if (/map\[string\]\*string\{/.test(line)) block = true
        if (block || ENV_LINE.test(line)) for (const m of line.matchAll(/"([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)"/g)) names.add(m[1])
        if (block && /^\s*\}/.test(line)) block = false
      }
    }
    if (path.startsWith('apps/merqa-migrator/') && path.endsWith('.php')) for (const m of text.matchAll(/'(MERQA_MIGRATOR_[A-Z0-9_]+)'/g)) names.add(m[1])
    if (path.startsWith('packaging/compose/') || path.startsWith('packaging/docker/')) for (const m of text.matchAll(/\b([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)\b/g)) names.add(m[1])
  }
  return names
}

function tracked(root, ...pathspecs) {
  return execFileSync('git', ['ls-files', '-z', '--', ...pathspecs], { cwd: root, encoding: 'utf8' }).split('\0').filter(Boolean)
}

function read(root, paths) {
  return Object.fromEntries(paths.map((path) => [path, readFileSync(`${root}/${path}`, 'utf8')]))
}

/** repository reads the merchant pages and the engine sources of a checkout (tracked files plus new merchant pages). */
export function repository(root) {
  const pages = new Set(tracked(root, 'docs/self-hosting', ...REQUIRED.slice(9)).filter((p) => p.endsWith('.md')))
  for (const path of REQUIRED) if (existsSync(`${root}/${path}`)) pages.add(path)
  const untracked = execFileSync('git', ['ls-files', '-z', '--others', '--exclude-standard', '--', 'docs/self-hosting'], { cwd: root, encoding: 'utf8' })
  for (const path of untracked.split('\0').filter((p) => p.endsWith('.md'))) pages.add(path)
  const docs = read(root, [...pages].filter((p) => existsSync(`${root}/${p}`)))
  const commands = read(root, [
    ...tracked(root, 'services/server/cmd/merqa-server').filter((p) => p.endsWith('.go') && !p.endsWith('_test.go')),
    'services/server/internal/bootstrap/app.go', 'services/db-migrator/internal/bootstrap/run.go',
  ])
  const sources = read(root, [
    ...tracked(root, 'services', 'packages/go', 'apps/merqa-migrator').filter((p) => (p.endsWith('.go') && !p.endsWith('_test.go')) || (p.startsWith('apps/merqa-migrator/') && p.endsWith('.php'))),
    ...tracked(root, 'packaging/compose', 'packaging/docker'),
  ])
  return { docs, registry: subcommandNames(commands), engine: envNames(sources), exists: (path) => existsSync(`${root}/${path}`) }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const root = execFileSync('git', ['rev-parse', '--show-toplevel'], { encoding: 'utf8' }).trim()
  const { docs, ...context } = repository(root)
  const problems = check(docs, context)
  if (problems.length) {
    console.error(`merchant docs: ${problems.length} problem(s)`)
    for (const problem of problems) console.error(`  ${problem}`)
    process.exit(1)
  }
  console.log(`merchant docs: ${Object.keys(docs).length} pages checked`)
}
