// node packaging/fetch-artifacts.mjs <lock key> <new directory>
// Offline mirrors use the original URL basename. Producers use gzip + POSIX
// ustar, regular files and directories only (no PAX overrides or GNU links).
import { createHash, randomUUID } from 'node:crypto'
import { constants, createReadStream, existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs'
import { basename, dirname, join } from 'node:path'
import { homedir } from 'node:os'
import { gunzipSync } from 'node:zlib'

const keys = ['admin-dist', 'theme-editor-local', ...['linux', 'darwin'].flatMap(os =>
  ['amd64', 'arm64'].map(arch => `merqa-render-${os}-${arch}`))]
const sha256 = bytes => createHash('sha256').update(bytes).digest('hex')
const digest = /^[a-f0-9]{64}$/

function protocol() {
  const file = new URL('../packages/go/themeproto/protocol.go', import.meta.url)
  const match = existsSync(file) && readFileSync(file, 'utf8')
    .match(/^[ \t]*(?:const[ \t]+)?WorkerProtocol[ \t]*=[ \t]*(\d+)[ \t]*(?:\/\/.*)?$/m)
  if (!match) throw new Error('merqa-render protocol_version unavailable: expected themeproto.WorkerProtocol')
  return Number(match[1])
}

function validate(name, entry) {
  if (!keys.includes(name) || !entry) throw new Error('unknown artifact ' + name)
  if (name.startsWith('merqa-render-')) {
    if (!Number.isSafeInteger(entry.protocol_version) || entry.protocol_version < 1 ||
        entry.protocol_version !== protocol()) throw new Error('upgrade merqa-render: protocol_version mismatch')
  } else {
    const api = readFileSync(new URL('../packages/contracts/openapi/admin-api.openapi.yaml', import.meta.url))
    if (entry.openapi_sha256 !== sha256(api)) throw new Error(`upgrade ${name}: openapi_sha256 mismatch`)
  }
  if (entry.state !== undefined || typeof entry.url !== 'string' || typeof entry.version !== 'string' || !/^[\w][\w.+-]*$/.test(entry.version) ||
      !Number.isSafeInteger(entry.size) || entry.size <= 0 || entry.size > (256 << 20) ||
      typeof entry.sha256 !== 'string' || !digest.test(entry.sha256)) throw new Error('invalid pins for ' + name)
  const url = new URL(entry.url)
  if (url.protocol !== 'https:' || url.username || url.password || !/^[\w.-]+\.tar\.gz$/.test(basename(url.pathname))) {
    throw new Error('expected HTTPS tar.gz URL without credentials')
  }
  return url
}

export function loadLock() {
  const lock = JSON.parse(readFileSync(new URL('artifacts.lock.json', import.meta.url)))
  if (lock.schema_version !== 1 || Object.keys(lock.artifacts).length !== keys.length) throw new Error('invalid artifact lock')
  for (const key of keys) validate(key, lock.artifacts[key])
  return lock.artifacts
}

async function download(url, request) {
  const signal = AbortSignal.timeout(120000)
  for (let hop = 0; hop <= 5; hop++) {
    const response = await request(url, { redirect: 'manual', signal, headers: { 'accept-encoding': 'identity' } })
    if (response.status === 200 && response.body) return response.body
    await response.body?.cancel()
    if (![301, 302, 303, 307, 308].includes(response.status) || !response.headers.get('location')) {
      throw new Error('artifact HTTP ' + response.status)
    }
    const next = new URL(response.headers.get('location'), url)
    if (next.origin !== url.origin || next.username || next.password) throw new Error('unsafe redirect')
    url = next
  }
  throw new Error('too many redirects')
}

async function verified(stream, entry) {
  const chunks = []
  let length = 0
  for await (const chunk of stream) {
    length += chunk.length
    if (length > entry.size) throw new Error('artifact exceeds locked size')
    chunks.push(chunk)
  }
  if (length !== entry.size) throw new Error('artifact size mismatch')
  const data = Buffer.concat(chunks)
  if (sha256(data) !== entry.sha256) throw new Error('artifact SHA-256 mismatch')
  return data
}

const credential = /-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----|(?:gh[pousr]_|github_pat_|sk_(?:live|test)_|rk_live_|sk-proj-|mq_api_|xox[baprs]-|AKIA|ASIA)[\w-]{12,}|https?:\/\/[^/\s]+:[^/\s]+@/i
const assigned = /(?:password|api[_-]?key|secret|token)\s*["']?\s*[:=]\s*["']([\w+./=-]{16,})["']/gi
// Source export reviews precise test vectors separately from the artifact policy.
export const secret = new RegExp(`${credential.source}|${assigned.source}`, 'i')
export const internal = /\b[\w.-]+\.(?:internal|corp|local|lan|private)\b|(?:https?:\/\/|\bssh\s+)(?:localhost|127\.0\.0\.1|10\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+)\b/i

// For the built admin and editor. Minified libraries read properties named "local" and "internal", use
// localhost as a placeholder origin and (prettier) label modules "src/main/core.js". So here an internal
// address must be a URL that names another machine, and a bare src/ path must be TypeScript, as ours are.
const built = {
  'a source map': /sourceMappingURL/i,
  'a source path': /github\.com[/:][\w.-]+\/(?:merqa-admin|loom-ui)\b|(?:apps\/admin|packages\/web\/[\w-]+|loom-ui)\/src\/|(?:^|[/"'` ])src\/[\w./-]+\.tsx?\b/im,
  'a path of the build machine': /\/home\/|\/Users\/|\/workspace\/|[a-z]:\\+Users\\|webpack:\/\/|file:\/\//i,
  'an internal address': /(?:\b[a-z][a-z+]*:\/\/(?:[^\s/"'`@]*@)?|\bssh\s+(?:[\w.-]+@)?)(?:[\w.-]+\.(?:internal|corp|local|lan|private)|10\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+)\b/i,
  'a credential': credential,
  'a URL with a password': /\b[a-z][a-z+]*:\/\/[^/\s"'`:]+:[^/\s"'`@]+@/i,
}
// "current-password", "PayPal-Client-Secret": autocomplete values and interface text, not keys.
const word = '(?:[A-Z]?[a-z]{2,}(?:[A-Z][a-z]{2,})?|[A-Z]{2,5})'
const words = new RegExp(`^${word}(?:[-_./]${word})*$`)

/**
 * Why a file of the admin or editor archive may not ship, or undefined. The packager
 * (scripts/release/admin-artifacts) applies the same rules, and adds its own machine's `roots`.
 */
export function unsafe(path, data, roots = []) {
  if (/\.map$/i.test(path)) return 'a source map'
  const text = (path + '\n' + data.toString('utf8')).replaceAll('\\/', '/')
  for (const [what, pattern] of Object.entries(built)) if (pattern.test(text)) return what
  for (const [, value] of text.matchAll(assigned)) if (!words.test(value)) return 'a credential'
  if (roots.some(root => text.includes(root))) return 'a path of the build machine'
}

function octal(bytes) {
  const value = bytes.toString('latin1').replace(/[\0 ]+$/, '').trim()
  if (!/^[0-7]+$/.test(value)) throw new Error('unsafe archive number')
  return parseInt(value, 8)
}

// Parse once. The bytes validated here are exactly those written later.
function entries(data, render) {
  const tar = gunzipSync(data, { maxOutputLength: 512 << 20 })
  const files = new Map()
  const field = buf => new TextDecoder('utf-8', { fatal: true }).decode(buf).split('\0')[0]
  for (let pos = 0; pos + 512 <= tar.length;) {
    const h = tar.subarray(pos, pos + 512)
    if (h.every(n => n === 0)) {
      if (![...files.values()].some(Boolean) || tar.length - pos < 1024 || !tar.subarray(pos).every(n => n === 0)) break
      for (const path of files.keys()) {
        for (let parent = dirname(path); parent !== '.'; parent = dirname(parent)) {
          if (files.get(parent)) throw new Error('unsafe archive file used as directory')
        }
      }
      return files
    }
    const sum = h.reduce((n, b, i) => n + (i >= 148 && i < 156 ? 32 : b), 0)
    if (octal(h.subarray(148, 156)) !== sum || h.toString('latin1', 257, 262) !== 'ustar') break
    const prefix = field(h.subarray(345, 500))
    let path = (prefix ? prefix + '/' : '') + field(h.subarray(0, 100))
    const directory = h[156] === 53
    const size = octal(h.subarray(124, 136))
    pos += 512
    if (directory) path = path.replace(/\/$/, '')
    if (directory && path === '.' && size === 0) continue
    path = path.replace(/^\.\//, '')
    if (![0, 48, 53].includes(h[156]) || (directory && size) || pos + size > tar.length ||
        /[\\:\x00-\x1f]/.test(path) || path.split('/').some(s => !s || s === '.' || s === '..') ||
        files.has(path) || files.size >= 50000) break
    const body = tar.subarray(pos, pos + size)
    const why = !render && unsafe(path, body)
    if (why) throw new Error(`unsafe admin content in ${path}: ${why}`)
    files.set(path, directory ? null : body)
    pos += Math.ceil(size / 512) * 512
  }
  throw new Error('unsafe archive entry or invalid tar')
}

export async function fetchArtifact(name, entry, dest, {
  offline = process.env.MERQA_ARTIFACTS_DIR, cache = join(homedir(), '.cache/merqa/artifacts'), request = fetch,
} = {}) {
  const url = validate(name, entry)
  const cached = join(cache, entry.sha256)
  const local = offline ? join(offline, basename(url.pathname)) : existsSync(cached) ? cached : null
  const stream = local ? createReadStream(local, { flags: constants.O_RDONLY | constants.O_NOFOLLOW }) : await download(url, request)
  const data = await verified(stream, entry)
  const files = entries(data, name.startsWith('merqa-render-'))
  if (!local) {
    mkdirSync(cache, { recursive: true, mode: 0o700 })
    const tmp = cached + '.' + randomUUID()
    writeFileSync(tmp, data, { flag: 'wx', mode: 0o600 })
    renameSync(tmp, cached)
  }
  mkdirSync(dest)
  for (const [path, body] of files) {
    const target = join(dest, path)
    mkdirSync(body ? dirname(target) : target, { recursive: true })
    if (body) writeFileSync(target, body, { flag: 'wx', mode: path === 'merqa-render' ? 0o755 : 0o644 })
  }
}

if (import.meta.main) {
  const [name, dest] = process.argv.slice(2)
  if (!dest) throw new Error('expected <lock key> <new directory>')
  await fetchArtifact(name, loadLock()[name], dest)
}
