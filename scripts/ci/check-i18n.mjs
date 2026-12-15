import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { resolve } from 'node:path'

export const LOCALES = ['es', 'fr', 'de', 'zh-CN']

export const SURFACES = [
  {
    name: 'errors',
    roots: ['packages/web/errors/src/'],
    exclude: [/\/generated\//, /\.(test|spec)\.tsx?$/, /\.d\.ts$/],
  },
]

const SOURCE = /\.tsx?$/

// Props whose string value is shown to people. Object properties use the narrower list: names like
// error or text also carry codes in data.
export const TEXT_PROPS = new Set([
  'label', 'title', 'placeholder', 'helpText', 'content', 'message', 'description', 'heading',
  'subtitle', 'subheading', 'caption', 'summary', 'tooltip', 'emptyText', 'emptyTitle',
  'emptyDescription', 'emptyStateTitle', 'emptyStateDescription', 'aria-label', 'ariaLabel',
  'accessibilityLabel', 'alt', 'confirmLabel', 'cancelLabel', 'primaryLabel', 'secondaryLabel',
  'actionLabel', 'loadingLabel', 'searchPlaceholder', 'queryPlaceholder', 'badge', 'hint', 'error',
  'text', 'body', 'detail', 'prefixLabel', 'suffixLabel', 'labelAction',
])
export const OBJECT_TEXT_PROPS = new Set([
  'label', 'title', 'placeholder', 'helpText', 'content', 'message', 'description', 'heading',
  'subtitle', 'caption', 'tooltip', 'emptyText', 'emptyTitle', 'emptyDescription', 'aria-label',
  'ariaLabel', 'accessibilityLabel', 'confirmLabel', 'cancelLabel', 'actionLabel', 'hint',
])
// A lowercase word or code ("draft", "not_found") in data is an identifier, not text.
const IDENTIFIER = /^[a-z0-9_.:/-]+$/

// Names that read the same in every language.
export const UNTRANSLATED = new Set([
  'Merqa', 'WooCommerce', 'WordPress', 'Woo', 'Stripe', 'PayPal', 'Shippo', 'Klaviyo', 'Google',
  'Meta', 'Facebook', 'Instagram', 'TikTok', 'Pinterest', 'Cloudflare', 'GA4', 'Google Analytics',
  'Google Tag Manager', 'Merchant Center', 'Liquid', 'JSON', 'CSV', 'HTML', 'CSS', 'API', 'URL',
  'SKU', 'GTIN', 'MPN', 'SEO', 'ID', 'DNS', 'HTTPS', 'SSL', 'PDF', 'Gmail', 'Apple Pay', 'Google Pay',
])

const LETTERS = /\p{L}{2}/u
const PLACEHOLDER = /\{(\w+)\}/g
const IGNORE = 'i18n-ignore'

let tsModule
function typescript() {
  // The repository root has no dependencies; the Admin's TypeScript is the one the code compiles with.
  tsModule ??= createRequire(resolve('packages/web/errors/package.json'))('typescript')
  return tsModule
}

export function contextKey(source, context) {
  return context ? `${source}@@${context}` : source
}

export function placeholders(text) {
  return new Set(Array.from(text.matchAll(PLACEHOLDER), (m) => m[1]))
}

function literalText(node, ts) {
  if (!node) return undefined
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text
  return undefined
}

function optionContext(node, ts) {
  if (!node || !ts.isObjectLiteralExpression(node)) return undefined
  for (const prop of node.properties) {
    if (ts.isPropertyAssignment(prop) && prop.name.getText() === 'context') return literalText(prop.initializer, ts)
  }
  return undefined
}

function propName(name, ts) {
  if (ts.isIdentifier(name) || ts.isStringLiteral(name)) return name.text
  if (ts.isJsxNamespacedName?.(name)) return `${name.namespace.text}:${name.name.text}`
  return name.getText()
}

function translationCallName(node, ts) {
  if (!ts.isCallExpression(node)) return ''
  const callee = node.expression
  if (ts.isIdentifier(callee)) return callee.text
  if (ts.isPropertyAccessExpression(callee) && ts.isIdentifier(callee.expression)) {
    return `${callee.expression.text}.${callee.name.text}`
  }
  return ''
}

function isTranslationCallee(name) {
  return name === 't' || name === 'msg' || name === 'rich' || name === 't.plural'
}

function unwrapParens(node, ts) {
  let cur = node
  while (cur && ts.isParenthesizedExpression(cur)) cur = cur.expression
  return cur
}

function containsTranslationCall(node, ts) {
  if (!node) return false
  let found = false
  const walk = (n) => {
    if (found) return
    if (isTranslationCallee(translationCallName(n, ts))) {
      found = true
      return
    }
    ts.forEachChild(n, walk)
  }
  walk(node)
  return found
}

function helpTextStrings(expr, ts, out = []) {
  const cur = unwrapParens(expr, ts)
  if (!cur) return out
  if (ts.isJsxExpression(cur)) return helpTextStrings(cur.expression, ts, out)
  const lit = literalText(cur, ts)
  if (lit !== undefined) {
    out.push(lit)
    return out
  }
  if (ts.isTemplateExpression(cur)) {
    const parts = [cur.head.text, ...cur.templateSpans.map((s) => s.literal.text)]
    out.push(parts.join(' ').trim())
    return out
  }
  const callee = translationCallName(cur, ts)
  if (callee === 't' || callee === 'msg' || callee === 'rich') return helpTextStrings(cur.arguments[0], ts, out)
  if (callee === 't.plural') {
    helpTextStrings(cur.arguments[0], ts, out)
    helpTextStrings(cur.arguments[1], ts, out)
    return out
  }
  if (ts.isConditionalExpression(cur)) {
    helpTextStrings(cur.whenTrue, ts, out)
    helpTextStrings(cur.whenFalse, ts, out)
    return out
  }
  if (ts.isBinaryExpression(cur) && (cur.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken || cur.operatorToken.kind === ts.SyntaxKind.BarBarToken)) {
    helpTextStrings(cur.left, ts, out)
    helpTextStrings(cur.right, ts, out)
  }
  return out
}

function wordCount(text) {
  const trimmed = text.trim()
  return trimmed ? trimmed.split(/\s+/).length : 0
}

/** True when simplified Chinese omits a CJK–Latin/digit space or puts a space before %. */
export function hasZhSpacingProblem(text) {
  if (/(\d|\})\s+%/.test(text)) return true
  const stripped = text.replace(/\{[a-zA-Z0-9_]+\}/g, ' ')
  return /[\u4e00-\u9fff][A-Za-z0-9]|[A-Za-z0-9][\u4e00-\u9fff]/.test(stripped)
}

/** The messages a file passes to the translation functions, and its untranslated interface text. */
export function extract(path, source, ts = typescript()) {
  const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest, true, path.endsWith('x') ? ts.ScriptKind.TSX : ts.ScriptKind.TS)
  const lines = source.split('\n')
  const messages = []
  const literals = []
  const helpTexts = []
  const compositions = []
  const formatCalls = []
  // The line where the text itself starts (JSX text begins with the whitespace before it).
  const lineOf = (node) => {
    const start = node.getStart(file)
    const lead = node.getText(file).search(/\S/)
    return file.getLineAndCharacterOfPosition(start + Math.max(lead, 0)).line
  }
  const startLineOf = (node) => file.getLineAndCharacterOfPosition(node.getStart(file)).line
  const ignored = (line) => lines[line]?.includes(IGNORE) || (line > 0 && lines[line - 1]?.includes(IGNORE))
  const report = (node, text) => {
    const trimmed = text.replace(/\s+/g, ' ').trim()
    const line = lineOf(node)
    if (!LETTERS.test(trimmed) || UNTRANSLATED.has(trimmed) || ignored(line)) return
    literals.push({ line: line + 1, text: trimmed })
  }
  const recordHelpText = (node, init) => {
    const line = startLineOf(node)
    if (ignored(line)) return
    for (const text of helpTextStrings(init, ts)) {
      const words = wordCount(text)
      if (words > 0) helpTexts.push({ line: line + 1, words, text })
    }
  }
  const visit = (node) => {
    if (ts.isCallExpression(node)) {
      const name = translationCallName(node, ts)
      const [a0, a1, a2, , a4] = node.arguments
      if (name === 't' || name === 'msg' || name === 'rich') {
        const text = literalText(a0, ts)
        if (text !== undefined) messages.push({ key: contextKey(text, optionContext(a2, ts)), kind: 'text', source: text })
        const line = startLineOf(node)
        const arg0 = unwrapParens(a0, ts)
        if (arg0 && !ignored(line)) {
          if (ts.isTemplateExpression(arg0)) compositions.push({ line: line + 1, reason: `computed ${name}() with template literal` })
          else if (ts.isBinaryExpression(arg0) && arg0.operatorToken.kind === ts.SyntaxKind.PlusToken) compositions.push({ line: line + 1, reason: `computed ${name}() with '+'` })
          else if (ts.isCallExpression(arg0)) compositions.push({ line: line + 1, reason: `computed ${name}() with call expression` })
        }
      } else if (name === 't.plural') {
        const one = literalText(a0, ts)
        const other = literalText(a1, ts)
        if (one !== undefined && other !== undefined) messages.push({ key: contextKey(other, optionContext(a4, ts)), kind: 'plural', source: other, one })
      } else if (ts.isPropertyAccessExpression(node.expression) && ['toLocaleString', 'toLocaleDateString', 'toLocaleTimeString'].includes(node.expression.name.text)) {
        const line = startLineOf(node)
        if (!ignored(line)) formatCalls.push({ line: line + 1, reason: `${node.expression.name.text}() outside shared/format` })
      }
    } else if (ts.isPropertyAccessExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'Intl') {
      const line = startLineOf(node)
      if (!ignored(line)) formatCalls.push({ line: line + 1, reason: `Intl.${node.name.text} outside shared/format` })
    } else if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
      const line = startLineOf(node)
      if (!ignored(line) && (containsTranslationCall(node.left, ts) || containsTranslationCall(node.right, ts))) {
        compositions.push({ line: line + 1, reason: "concatenating translation with '+'" })
      }
    } else if (ts.isTemplateExpression(node)) {
      const line = startLineOf(node)
      if (!ignored(line) && node.templateSpans.some((span) => containsTranslationCall(span.expression, ts))) {
        compositions.push({ line: line + 1, reason: 'interpolating translation inside template literal' })
      }
    } else if (ts.isJsxText(node)) {
      report(node, node.text)
    } else if (ts.isJsxAttribute(node)) {
      const prop = propName(node.name, ts)
      if (prop === 'helpText' && node.initializer) recordHelpText(node, node.initializer)
      if (TEXT_PROPS.has(prop)) {
        const init = node.initializer
        const text = init && (literalText(init, ts) ?? (ts.isJsxExpression(init) ? literalText(init.expression, ts) : undefined))
        if (text !== undefined) report(node, text)
      }
    } else if (ts.isPropertyAssignment(node)) {
      const prop = propName(node.name, ts)
      if (prop === 'helpText') recordHelpText(node, node.initializer)
      if (OBJECT_TEXT_PROPS.has(prop)) {
        const text = literalText(node.initializer, ts)
        if (text !== undefined && !IDENTIFIER.test(text)) report(node, text)
      }
    } else if (ts.isJsxExpression(node) && node.parent && (ts.isJsxElement(node.parent) || ts.isJsxFragment(node.parent))) {
      const text = literalText(node.expression, ts)
      if (text !== undefined) report(node, text)
    }
    ts.forEachChild(node, visit)
  }
  visit(file)
  return { messages, literals, helpTexts, compositions, formatCalls }
}

function setEqual(a, b) {
  return a.size === b.size && [...a].every((x) => b.has(x))
}

/** Problems of one locale's catalog against the messages the code uses. */
export function checkCatalog(locale, messages, catalog) {
  const problems = []
  const required = new Intl.PluralRules(locale).resolvedOptions().pluralCategories.filter((c) => c !== 'many')
  for (const [key, message] of messages) {
    const entry = catalog[key]
    if (entry === undefined) {
      problems.push(`missing: ${JSON.stringify(key)}`)
      continue
    }
    if (message.kind === 'text') {
      if (typeof entry !== 'string') problems.push(`not plural, needs a string: ${JSON.stringify(key)}`)
      else {
        if (!setEqual(placeholders(entry), placeholders(message.source))) problems.push(`placeholders differ: ${JSON.stringify(key)}`)
        if (locale === 'zh-CN' && hasZhSpacingProblem(entry)) problems.push(`zh-CN spacing: ${JSON.stringify(key)}`)
      }
      continue
    }
    if (typeof entry !== 'object' || entry === null || Array.isArray(entry)) {
      problems.push(`plural, needs forms ${required.join('/')}: ${JSON.stringify(key)}`)
      continue
    }
    const allowed = new Set([...placeholders(message.source), ...placeholders(message.one)])
    for (const category of required) if (typeof entry[category] !== 'string') problems.push(`plural form ${category} missing: ${JSON.stringify(key)}`)
    for (const [category, text] of Object.entries(entry)) {
      if (typeof text !== 'string' || ![...placeholders(text)].every((p) => allowed.has(p))) problems.push(`plural form ${category} has unknown placeholders: ${JSON.stringify(key)}`)
      else if (locale === 'zh-CN' && hasZhSpacingProblem(text)) problems.push(`zh-CN spacing: ${JSON.stringify(key)}`)
    }
  }
  for (const key of Object.keys(catalog)) if (!messages.has(key)) problems.push(`stale: ${JSON.stringify(key)}`)
  return problems.map((p) => `${locale}: ${p}`)
}

/** Every message of a surface by key; a key used both as text and as a plural is a problem. */
export function collect(files) {
  const messages = new Map()
  const problems = []
  for (const { path, messages: found } of files) {
    for (const message of found) {
      const seen = messages.get(message.key)
      if (seen && seen.kind !== message.kind) problems.push(`${path}: ${JSON.stringify(message.key)} is used both as text and as a plural`)
      else if (!seen) messages.set(message.key, message)
    }
  }
  return { messages, problems }
}

/** Untranslated text outside the baseline, and baseline entries with nothing left to translate. */
export function checkLiterals(files, baseline) {
  const problems = []
  const listed = new Set(baseline)
  const withText = new Set()
  for (const { path, literals } of files) {
    if (literals.length === 0) continue
    withText.add(path)
    if (listed.has(path)) continue
    for (const { line, text } of literals) problems.push(`${path}:${line}: untranslated ${JSON.stringify(text.length > 60 ? `${text.slice(0, 57)}...` : text)}`)
  }
  for (const path of baseline) if (!withText.has(path)) problems.push(`${path}: in the i18n baseline without untranslated text; remove it from scripts/ci/i18n-baseline.json`)
  return problems
}

export function surfaceFiles(surface, paths) {
  return paths.filter((path) => SOURCE.test(path) && surface.roots.some((root) => path.startsWith(root)) && !surface.exclude.some((pattern) => pattern.test(path)))
}

function readJson(path) {
  return existsSync(path) ? JSON.parse(readFileSync(path, 'utf8')) : {}
}

export function formatCatalog(catalog) {
  const sorted = Object.fromEntries(Object.keys(catalog).sort().map((key) => [key, catalog[key]]))
  return `${JSON.stringify(sorted, null, 2)}\n`
}

function trackedPaths() {
  return execFileSync('git', ['ls-files', '--cached', '--others', '--exclude-standard'], { encoding: 'utf8', maxBuffer: 64 << 20 })
    .split('\n').filter((path) => path && existsSync(path))
}

/** helpText copy longer than maxWords (merchant Admin, apps and shared app-ui). */
export function checkHelpText(files, maxWords = 12) {
  const problems = []
  for (const { path, helpTexts } of files) {
    for (const { line, words } of helpTexts) {
      if (words > maxWords) problems.push(`${path}:${line}: helpText has ${words} words (max ${maxWords})`)
    }
  }
  return problems
}

/** Direct Intl / toLocale* calls. */
export function checkFormatCalls(files) {
  const problems = []
  for (const { path, formatCalls } of files) {
    for (const { line, reason } of formatCalls) problems.push(`${path}:${line}: ${reason}`)
  }
  return problems
}

function scanSurface(surface, paths) {
  return surfaceFiles(surface, paths).map((path) => ({ path, ...extract(path, readFileSync(path, 'utf8')) }))
}

export function run(paths = trackedPaths(), baselineFile = 'scripts/ci/i18n-baseline.json') {
  const baseline = readJson(baselineFile)
  const problems = []
  for (const surface of SURFACES) {
    const files = scanSurface(surface, paths)
    problems.push(...collect(files).problems, ...checkLiterals(files, baseline[surface.name] ?? []))
  }
  for (const name of Object.keys(baseline)) if (!SURFACES.some((s) => s.name === name)) problems.push(`i18n baseline names unknown surface ${name}`)
  return problems
}

if (import.meta.main) {
  const problems = run()
  if (problems.length) {
    console.error(problems.join('\n'))
    process.exitCode = 1
  }
}

/** String concatenation or dynamic template composition around translation calls. */
export function checkComposition(files) {
  const problems = []
  for (const { path, compositions } of files) {
    for (const { line, reason } of compositions) problems.push(`${path}:${line}: ${reason}`)
  }
  return problems
}
