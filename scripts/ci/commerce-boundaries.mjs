// Narrow static tripwires for P2/P3. They do not prove safety of callees; independently
// review the lock/transaction bodies (including helpers and injected interfaces).
import { readdirSync, readFileSync, existsSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { basename, join } from 'node:path'

// Remove comments, retaining positions and SQL strings. In Go also mask string
// bodies so an example in a log/SQL literal cannot invent a begin or commit.
function code(source, strings) {
  return source.replace(/"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`[^`]*`|\/\*[\s\S]*?\*\/|\/\/[^\n]*/g,
    token => token.startsWith('/') || strings ? token.replace(/[^\n]/g, ' ') : token)
}

export function stockIssues(source, owner) {
  const text = code(source, false)
  const structural = code(source, true)
  const issues = []
  const forbidden = /(?:->|::)\s*(?:save|payment_complete)\s*\(|\b(?:do_action\w*|apply_filters\w*|call_user_func\w*|wp_(?:safe_)?remote_\w+|curl_exec|file_get_contents|wc_update_product_stock|wp_update_post|update_post_meta)\s*\(|\$\w+\s*\(/i
  const helpers = new Map()
  for (const m of structural.matchAll(/\bfunction\s+(\w+)\s*\([^{}]*\)[^{;]*\{/g)) {
    let i = m.index + m[0].length, braces = 1
    const start = i
    while (i < structural.length && braces) { if (structural[i] === '{') braces++; if (structural[i++] === '}') braces-- }
    helpers.set(m[1], structural.slice(start, i - 1))
  }
  // A locking SELECT may legitimately match no coupon metadata. The rows()
  // reader throws on SQL failure before it returns even an empty result set.
  const checkedRows = /^\s*(\$\w+)\s*=\s*\$this->db->query\(\$sql\);\s*if\s*\(!\1 instanceof \\mysqli_result\)\s*throw new \\RuntimeException\([^;]*\);\s*return \1->fetch_all\(MYSQLI_ASSOC\);\s*$/.test(helpers.get('rows') ?? '')
  function unsafeHelper(name, seen = new Set()) {
    if (seen.has(name)) return false
    seen.add(name)
    const body = helpers.get(name) ?? ''
    return forbidden.test(body) || [...body.matchAll(/\bself::(\w+)\s*\(/g)].some(m => unsafeHelper(m[1], seen))
  }
  let rowDepth = null, namedDepth = null, depth = 0
  const tokens = new RegExp(`\\b(?:START\\s+TRANSACTION|FOR\\s+UPDATE|LOCK\\s+IN\\s+SHARE\\s+MODE|GET_LOCK|COMMIT|ROLLBACK|RELEASE_LOCK)\\b|[{}]|self::(\\w+)\\s*\\(|${forbidden.source}`, 'gi')
  for (const m of text.matchAll(tokens)) {
    const token = m[0].toUpperCase().replace(/\s+/g, ' ')
    if (token === '{') { if (structural[m.index] === '{') depth++; continue }
    if (token === '}') { if (structural[m.index] === '}') depth--; continue }
    const rowLock = token === 'FOR UPDATE' || token === 'LOCK IN SHARE MODE'
    if (token === 'START TRANSACTION' || rowLock) rowDepth ??= depth
    else if (token === 'GET_LOCK') namedDepth ??= depth
    else if (token === 'COMMIT' || token === 'ROLLBACK') {
      if (rowDepth !== null && depth <= rowDepth && /(?:query|execute)\s*\([^;]*["']$/i.test(text.slice(text.lastIndexOf(';', m.index) + 1, m.index))) rowDepth = null
    }
    else if (token === 'RELEASE_LOCK') namedDepth = null
    else if ((rowDepth !== null || namedDepth !== null) && structural[m.index] !== ' ' && (!m[1] || unsafeHelper(m[1]))) {
      // Journal serializes purchase/command IDs, not stock. Its native projection
      // runs under that named lock, but never under a transaction or row lock.
      if (!(owner === 'LedgerJournal' && rowDepth === null && m[0] === '$run(')) issues.push(`line ${text.slice(0, m.index).split('\n').length}: callback or external I/O under stock lock: ${m[0]}`)
    }
    if (token !== 'GET_LOCK' && !rowLock) continue
    // Naked acquisition or a discarded SELECT result fails. Accept an inline
    // condition or an assignment followed by a guard that tests that value.
    const prefix = structural.slice(structural.lastIndexOf(';', m.index) + 1, m.index)
    const end = text.indexOf(';', m.index)
    const assigned = prefix.match(/(\$\w+)\s*=\s*[^;=]*$/)?.[1]
    if (rowLock && assigned && checkedRows && /\$\w+\s*=\s*\$this->rows\(\s*$/.test(prefix) &&
        new RegExp(`^\\s*foreach\\s*\\(\\s*\\${assigned}\\s+as\\b`).test(structural.slice(end + 1))) continue
    if (!/\bif\s*\([^;{}]*$/.test(prefix) && !(assigned && new RegExp(`^\\s*if\\s*\\([^;{}]*\\${assigned}\\b`).test(structural.slice(end + 1)))) {
      issues.push(`line ${text.slice(0, m.index).split('\n').length}: unchecked ${token} acquisition`)
    }
  }
  return issues
}

export function transactionIssues(source) {
  const text = code(source, true)
  const issues = []
  let depth = 0, tx = null, callback = null
  const tokens = /[{}]|\bfunc\s+(?=[(\w])|\.(?:BeginTxFunc|BeginFunc|WithTx|InTx|WithTransaction|BeginTx|Begin|Commit|Rollback)\s*\(|\bpgx\.Tx\b|\b(?:[\w]*(?:bridge|client|provider|payments|gateway|objectstore|assetstore|remote|transport|upstream|source)|http)\s*\.\s*\w+\s*\(|\.\s*(?:Do|DoRequest|RoundTrip|ReadSnapshot|FetchPage|PutObject|GetObject|LookupCapture|LookupRefund|RecoverRefund)\s*\(/gi
  for (const m of text.matchAll(tokens)) {
    const token = m[0].trim()
    if (token === 'func' && depth === 0) { tx = null; callback = null }
    else if (token === '{') depth++
    else if (token === '}') {
      depth--
      if (callback !== null && depth <= callback) callback = null
      if (tx !== null && depth < tx) tx = null
    } else if (/^\.(?:BeginTxFunc|BeginFunc|WithTx|InTx|WithTransaction)\s*\($/.test(token)) callback = depth
    else if (/^\.Begin(?:Tx)?\s*\($/.test(token)) tx = depth
    else if (token === 'pgx.Tx') { if (callback === null) callback = depth }
    else if (/^\.(Commit|Rollback)\s*\($/.test(token)) {
      // A defer, including defer func(){...}, and an early return on an error
      // branch do not end the live interval on the successful path.
      const before = text.slice(0, m.index).split(/[;\n]/).pop()
      if (tx !== null && depth <= tx && !/\bdefer\b/.test(before)) tx = null
    } else if (token !== 'func' && (tx !== null || callback !== null)) {
      // The domain helper is the identity function. Match only its imported
      // selector, never another source method or a call nested in its arguments.
      if (token === 'nativesource.ID(' &&
          /^\s*(?:import\s+)?"tabcommerce\.io\/domain\/commerce\/nativesource"\s*$/m.test(code(source, false)) &&
          !/\bnativesource\s*(?::=|=|,|\s+\w+)/.test(text)) continue
      issues.push(`line ${text.slice(0, m.index).split('\n').length}: external I/O in transaction: ${token}`)
    }
  }
  return issues
}

// Direct, named money operands only. This is not data-flow analysis: aliases,
// dynamic keys/dispatch, dependencies and merchant-supplied themes need review.
// Reading a rate is not evidence that its plugin/version is certified (T8).
function moneyName(ref = '') {
  const name = ref.replace(/\((?:['"]edit['"])?\)$/, '').match(/(\w+)(?:['"]\])?$/)?.[1] ?? ''
  return /(?:^|_)(?:price|amount|subtotal|total|tax|taxes|discount|shipping|cost|fee|savings|cents|minor)(?:_(?:minor|cents|min|max))?$/.test(name.replace(/([a-z])([A-Z])/g, '$1_$2').toLowerCase())
}

// Frozen P3 entry baseline (fc8eeff3): merchant order/refund previews, v1 cart
// and receipt displays, count/scale conversions and analytics. One occurrence
// of each exact trimmed line, in its original file, NOT a file-wide exemption.
// No Git history or v1 plugin installation required on the offline Runner.
const legacyLines = {
  'packages/go/starter/theme/assets/cart.js': '3cd0b1207b7e8fcd f56f214d5d864865 3cc383c51d1c3f75 7dff4debfdc4bc8b c114e29c8b50977e',
  'packages/go/starter/theme/assets/product.js': '355b8cf3bea09ea8',
  'packages/web/checkout/src/model.ts': 'ade31f0fbc65e801 64d8a9299a29f61d c50e26a979ccd91a 5e8f1fe291b5967b c60b5fffc28eafce 706179ab689ed9e0 2acdc77e00bb9e0c',
  'packages/web/checkout/src/receipt/model.ts': 'b8e33cb4a8ff68fa 4bfbd277419d1488 9c0a91c506c5ab6d cac27fa069d7e8b2',
  'packages/web/customer-account/src/format.ts': '8d6b2ad7ba14afa9',
  'packages/web/customer-account/src/order-state.ts': '3040712e431a9f11',
  'packages/web/customer-account/src/sample.ts': '2b210e21a4c29ca5 6d16e80017756de3',
  'packages/web/customer-account/src/ui.tsx': '634a3d53a2acb8ab',
  'packages/web/customer-account/src/views/Order.tsx': 'e85a4fc5c93b86e4 a1c94f81e060279e',
  'services/storefront/internal/http/routes/storefront/google-tag.js': '366a10072f535e95',
  'services/storefront/internal/http/routes/storefront/meta-ids.js': 'c5255ae69f5fd218 4310decf1f505968',
}

// The add-button label, the receipt summary and the repeat-order comparison
// consume server prices. None supplies a price to checkout. Authorize one
// exact occurrence per file, including both operands of the comparison.
const displays = {
  'packages/go/starter/theme/assets/product.js': "const text = plain ? window.MerqaShopping.money(variant.price * count, money.currency, Number(money.currencyDecimals || 2), document.documentElement.lang) : '';",
  'packages/web/checkout/src/receipt/model.ts': "return refunded ? { kind: 'net_payment', amount: total - refunded } : { kind: 'total', amount: total }",
  'packages/web/customer-account/src/buy-again.ts': 'const [before, after] = [Math.round(l.subtotal / l.quantity), Math.round(now.subtotal / now.quantity)]',
}

export function priceIssues(path, source) {
  let display = displays[path]
  const issues = []
  const remaining = new Set(legacyLines[path]?.split(' '))
  const permittedLines = new Set()
  function reject(index, expression) {
    const line = source.slice(0, index).split('\n').length
    if (permittedLines.has(line)) return
    if (display && source.split('\n')[line - 1].trim() === display) {
      display = null
      permittedLines.add(line)
      return
    }
    if (remaining.size) {
      const text = source.split('\n')[line - 1].trim()
      if (remaining.delete(createHash('sha256').update(text).digest('hex').slice(0, 16))) {
        permittedLines.add(line)
        return
      }
    }
    issues.push(`line ${line}: price math outside Go: ${expression}`)
  }
  if (path.endsWith('.liquid')) {
    const tags = /\{%-?\s*(comment|raw)\s*-?%\}[\s\S]*?\{%-?\s*end\1\s*-?%\}|\{\{([\s\S]*?)\}\}|\{%([\s\S]*?)%\}/g
    for (const m of source.matchAll(tags)) {
      if (m[1]) continue
      const body = m[2] ?? m[3]
      for (const statement of /^-?\s*liquid\b/.test(body) ? body.split('\n') : [body]) {
        if (/^\s*-?\s*#/.test(statement)) continue
        const text = code(statement, true)
        if (/\|\s*(?:plus|minus|times|divided_by|modulo|round|ceil|floor|abs|at_least|at_most)\b/.test(text) && text.match(/[\w.]+/g)?.some(moneyName)) reject(m.index, statement.trim())
      }
    }
    for (const m of source.matchAll(/\{%-?\s*comment\s*-?%\}[\s\S]*?\{%-?\s*endcomment\s*-?%\}|<!--[\s\S]*?-->|<script\b[^>]*>([\s\S]*?)<\/script\s*>/gid)) {
      if (m[1]) scriptPriceMath(m[1], false, (i, expr) => reject(m.indices[1][0] + i, expr))
    }
  } else scriptPriceMath(source, path.endsWith('.php'), reject)
  return issues
}

function scriptPriceMath(source, php, reject) {
  if (php) {
    for (const m of code(source, true).matchAll(/(?:->\s*(?:calculate_totals|calculate_taxes)|WC_Tax\s*::\s*calc_(?:shipping_)?tax)\s*\(/gi)) reject(m.index, m[0])
  }
  // Read identifiers with simple member/key access as one token. Keep literals
  // distinct from code: concatenating rendered text isn't adding two amounts.
  const lexer = /\/\*[\s\S]*?\*\/|\/\/[^\n]*|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`(?:\\.|[^`\\])*`|\$?[A-Za-z_]\w*(?:(?:\?\.|\.|->)\w+|\[['"]\w+['"]\])*(?:\((?:['"]edit['"])?\))?|\d+(?:\.\d+)?|=>|->|\+\+|--|\*\*|[-+*/%]=|\S/g
  const tokens = [...source.matchAll(lexer)].filter(m => !m[0].startsWith('//') && !m[0].startsWith('/*'))
  for (let i = 1; i + 1 < tokens.length; i++) {
    const op = tokens[i][0], left = tokens[i - 1][0], right = tokens[i + 1][0]
    if (!/^[-+*/%]=?$/.test(op)) continue
    if (/^[(:,=]$/.test(left) && (op === '-' || op === '+')) continue // unary sign, e.g. money(-discount)
    if (!php && op === '+' && (/^['"`]/.test(left) || /^['"`]/.test(right))) continue
    const assignedMoney = ['=', ':', '=>'].includes(tokens[i - 2]?.[0]) && moneyName(tokens[i - 3]?.[0])
    const cast = /^(?:Number|parseFloat|parseInt|floatval|intval)$/
    const castLeft = left === ')' && tokens[i - 3]?.[0] === '(' && cast.test(tokens[i - 4]?.[0]) && moneyName(tokens[i - 2]?.[0])
    const castRight = cast.test(right) && tokens[i + 2]?.[0] === '(' && moneyName(tokens[i + 3]?.[0])
    if (!moneyName(left) && !moneyName(right) && !assignedMoney && !castLeft && !castRight) continue
    // JSX end tags and self-closing tags are not divisions.
    if (op === '/' && (left === '<' || right === '>')) continue
    // Minor-to-major conversion directly inside a formatter, not a blanket
    // exemption for division or arithmetic anywhere inside formatMoney(...).
    if (op === '/' && tokens[i - 2]?.[0] === '(' && /(?:^|\.)format$/.test(tokens[i - 3]?.[0]) &&
      /^\/\s*(?:100|1000|scale|10\s*\*\*\s*(?:digits|decimals))\s*\)/.test(source.slice(tokens[i].index))) continue
    const expression = `${left} ${op} ${right}`
    reject(tokens[i].index, expression)
  }
}

// Production transaction surfaces, not all PHP/JS in the monorepo: exclude
// frozen Bridge v1, test oracles, generated bundles and unrelated SaaS billing.
// Extend this inventory alongside any new transaction entry point.
const priceRoots = ['apps/bridge/v2',
  'packages/go/starter/theme', 'packages/web/checkout/src', 'packages/web/customer-account/src',
  'packages/go/domain/storefront/runtime', 'services/storefront/internal/http/routes']

function files(dir, skip = []) {
  if (!existsSync(dir)) return []
  return readdirSync(dir, { withFileTypes: true }).flatMap(e => {
    const path = join(dir, e.name)
    if (e.isDirectory()) return skip.includes(e.name) ? [] : files(path, skip)
    return [path]
  })
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const php = files('apps/bridge/v2/includes').filter(f => /\/(Stock|Ledger\w*|Gateway\w*)\.php$/.test(f))
  const targets = [...php, ...['packages/go/domain/commerce','packages/go/domain/payments','packages/go/platform/payments','services/api/cmd/payments','services/jobs/internal', 'services/api/internal', 'services/storefront/internal'].flatMap(root => files(root))
    .filter(f => f.endsWith('.go') && !f.endsWith('_test.go') && !f.includes('/sqlc/'))
    .filter(f => /commerce|paymentledger|paymentoutbox|\/payments\/|\/cart\/payment/i.test(f) || /"tabcommerce\.io\/[^"\n]*\/(?:commerce(?:sync|preview)?|payments|paymentledger|paymentoutbox)(?:\/|")/.test(readFileSync(f, 'utf8')))]
  const issues = targets.flatMap(f => (f.endsWith('.php') ? stockIssues : transactionIssues)(readFileSync(f, 'utf8'),basename(f,'.php')).map(issue => `${f}: ${issue}`))
  const priceFiles = priceRoots.flatMap(root => files(root, ['tests', 'testdata', 'tools', 'dist', 'node_modules']))
    .filter(f => /\.(?:php|liquid|[cm]?jsx?|tsx?)$/.test(f) && !/\.(?:d|test|spec)\.[^.]+$/.test(f))
  for (const f of priceFiles) issues.push(...priceIssues(f, readFileSync(f, 'utf8')).map(issue => `${f}: ${issue}`))
  if (issues.length) { console.error(issues.join('\n')); process.exitCode = 1 }
  else console.log(`commerce boundaries: ${targets.length} lock/transaction files, ${priceFiles.length} pricing files checked`)
}
