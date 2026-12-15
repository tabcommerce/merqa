// Keep raw errors and generic fallback strings out of storefront interfaces.
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

export const ROOTS = [
  'packages/web/customer-account/src/',
  'packages/web/checkout/src/',
  'packages/web/storefront-ui/src/',
]
const EXCLUDE = [/\/generated\//, /\.(test|spec)\.[cm]?[jt]sx?$/, /\.d\.ts$/]
const SOURCE = /\.[cm]?[jt]sx?$/

const ERRORISH = /^(e|ex|err|error|errors|problem|failure|cause|reason|exception)$|Error$|Problem$|Failure$/
const TEXT_PROPS = new Set(['title', 'content', 'children', 'message', 'body', 'description', 'heading', 'helpText', 'error', 'text', 'label', 'detail', 'subtitle', 'tooltip'])
const SETTER = /^set[A-Z]\w*$/
const GENERIC = /^Something went wrong$/
let tsModule
function typescript() {
  tsModule ??= createRequire(resolve('packages/web/errors/package.json'))('typescript')
  return tsModule
}

/** The name an expression ends in: `save.error` → error, `query.error?.message`'s object → error. */
function tailName(node, ts) {
  if (ts.isIdentifier(node)) return node.text
  if (ts.isPropertyAccessExpression(node)) return node.name.text
  if (ts.isNonNullExpression(node) || ts.isParenthesizedExpression(node)) return tailName(node.expression, ts)
  if (ts.isAsExpression?.(node)) return tailName(node.expression, ts)
  return ''
}

/** `<error-like>.message`, optionally chained. */
function isErrorMessage(node, ts) {
  return ts.isPropertyAccessExpression(node) && node.name.text === 'message' && ERRORISH.test(tailName(node.expression, ts))
}

/** The expressions a value can evaluate to: `a ?? b`, `c ? a : b`, `a || b`, `(a)`, template parts. */
function outcomes(node, ts) {
  if (!node) return []
  if (ts.isParenthesizedExpression(node) || ts.isNonNullExpression(node)) return outcomes(node.expression, ts)
  if (ts.isConditionalExpression(node)) return [...outcomes(node.whenTrue, ts), ...outcomes(node.whenFalse, ts)]
  if (ts.isBinaryExpression(node) && [ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.AmpersandAmpersandToken].includes(node.operatorToken.kind)) {
    return node.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken ? outcomes(node.right, ts) : [...outcomes(node.left, ts), ...outcomes(node.right, ts)]
  }
  if (ts.isTemplateExpression(node)) return node.templateSpans.flatMap((span) => outcomes(span.expression, ts))
  if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'String') return outcomes(node.arguments[0], ts)
  return [node]
}

const rendersMessage = (node, ts) => outcomes(node, ts).some((n) => isErrorMessage(n, ts))

function propName(name, ts) {
  if (ts.isIdentifier(name) || ts.isStringLiteral(name)) return name.text
  return name.getText()
}

export function scan(path, source, ts = typescript()) {
  const kind = path.endsWith('x') ? ts.ScriptKind.TSX : ts.ScriptKind.TS
  const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest, true, kind)
  const findings = []
  const add = (node, rule) => {
    const line = file.getLineAndCharacterOfPosition(node.getStart(file)).line + 1
    findings.push({ line, rule, text: node.getText(file).replace(/\s+/g, ' ').slice(0, 80) })
  }
  const visit = (node) => {
    if (ts.isJsxExpression(node) && node.expression && node.parent && (ts.isJsxElement(node.parent) || ts.isJsxFragment(node.parent))) {
      if (rendersMessage(node.expression, ts)) add(node, 'renders an error message')
    } else if (ts.isJsxAttribute(node) && TEXT_PROPS.has(propName(node.name, ts)) && node.initializer && ts.isJsxExpression(node.initializer)) {
      if (rendersMessage(node.initializer.expression, ts)) add(node, 'passes an error message as text')
    } else if (ts.isPropertyAssignment(node) && TEXT_PROPS.has(propName(node.name, ts))) {
      if (rendersMessage(node.initializer, ts)) add(node, 'passes an error message as text')
    } else if (ts.isCallExpression(node)) {
      const callee = node.expression
      const name = ts.isIdentifier(callee) ? callee.text : ''
      if (SETTER.test(name) && node.arguments.some((a) => rendersMessage(a, ts))) add(node, 'stores an error message for display')
      if ((name === 't' || name === 'msg') && node.arguments[0] && ts.isStringLiteral(node.arguments[0]) && GENERIC.test(node.arguments[0].text)) add(node, '"Something went wrong" as interface text')
    }
    ts.forEachChild(node, visit)
  }
  visit(file)
  return findings
}

export function inScope(path) {
  return SOURCE.test(path) && ROOTS.some((root) => path.startsWith(root)) && !EXCLUDE.some((p) => p.test(path))
}

/** Problems against the allowlist: files over their count, unlisted files with findings, and stale entries. */
export function check(results, allowlist) {
  const problems = []
  const counts = new Map(results.map(({ path, findings }) => [path, findings]))
  for (const [path, findings] of counts) {
    if (findings.length === 0) continue
    const allowed = allowlist[path]?.count ?? 0
    if (findings.length > allowed) {
      for (const f of findings) problems.push(`${path}:${f.line}: ${f.rule}: ${f.text}`)
      if (allowed) problems.push(`${path}: ${findings.length} findings, the allowlist permits ${allowed}`)
    }
  }
  for (const [path, entry] of Object.entries(allowlist)) {
    const now = counts.get(path)?.length ?? 0
    if (now < entry.count) problems.push(`${path}: ${now} findings, the allowlist still permits ${entry.count}; lower it in scripts/ci/error-ui-allowlist.json`)
  }
  return problems
}

function trackedPaths() {
  return execFileSync('git', ['ls-files', '--cached', '--others', '--exclude-standard'], { encoding: 'utf8', maxBuffer: 64 << 20 })
    .split('\n').filter((path) => path && existsSync(path))
}

export function run(paths = trackedPaths(), allowlistFile = 'scripts/ci/error-ui-allowlist.json') {
  const allowlist = existsSync(allowlistFile) ? JSON.parse(readFileSync(allowlistFile, 'utf8')) : {}
  const results = paths.filter(inScope).map((path) => ({ path, findings: scan(path, readFileSync(path, 'utf8')) }))
  return { results, problems: check(results, allowlist) }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const { results, problems } = run()
  if (process.argv[2] === '--list') {
    for (const { path, findings } of results) for (const f of findings) console.log(`${path}:${f.line}: ${f.rule}: ${f.text}`)
  } else if (problems.length > 0) {
    console.error(`Error UI (docs/plan/2026-12-01-unified-error-system.md): word failures with describeError / errorText and show them with FormBanner, LoadState, CardError, PickerError or RefreshNotice; a page whose first load failed shows the LoadState card.\n${problems.join('\n')}`)
    process.exit(1)
  }
}
