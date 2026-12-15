// Every go.work module must build on its own (GOWORK=off), so its go.mod requires every module
// it imports and replaces every workspace (tabcommerce.io/...) module with its local path.
// The workspace hides a missing require: go.work resolves the import from another module.
//
// Lexical scan of import declarations, not the go tool: go mod tidy -diff would need the network
// or a complete module cache for every platform's dependencies.
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

const SKIP = new Set(['node_modules', 'vendor', 'testdata', 'dist'])

export function workspaceModules(root) {
  return [...readFileSync(join(root, 'go.work'), 'utf8').matchAll(/^\s+\.\/(\S+)$/gm)].map((m) => join(root, m[1]))
}

function goFiles(dir, top = true) {
  if (!top && existsSync(join(dir, 'go.mod'))) return []
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    if (entry.name.startsWith('.') || entry.name.startsWith('_')) return []
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return SKIP.has(entry.name) ? [] : goFiles(path, false)
    return entry.name.endsWith('.go') ? [path] : []
  })
}

function imports(source) {
  if (/^\/\/go:build ignore$/m.test(source)) return []
  const out = []
  for (const m of source.matchAll(/^import\s*\(([\s\S]*?)^\)/gm)) {
    for (const line of m[1].split('\n')) {
      const spec = /^\s*(?:[\w.]+\s+)?"([^"]+)"/.exec(line)
      if (spec) out.push(spec[1])
    }
  }
  for (const m of source.matchAll(/^import\s+(?:[\w.]+\s+)?"([^"]+)"/gm)) out.push(m[1])
  return out
}

function parseMod(text) {
  const module = /^module\s+(\S+)/m.exec(text)?.[1] ?? ''
  const requires = new Set()
  const replaces = new Set()
  const block = (word, into) => {
    for (const m of text.matchAll(new RegExp(`^${word}\\s*\\(([\\s\\S]*?)^\\)`, 'gm'))) {
      for (const line of m[1].split('\n')) {
        const path = /^\s*(\S+)\s/.exec(line)?.[1]
        if (path && !path.startsWith('//')) into.add(path)
      }
    }
    for (const m of text.matchAll(new RegExp(`^${word}\\s+([^\\s(]+)`, 'gm'))) into.add(m[1])
  }
  block('require', requires)
  block('replace', replaces)
  return { module, requires, replaces }
}

const owner = (path, modules) => [...modules].filter((m) => path === m || path.startsWith(m + '/')).sort((a, b) => b.length - a.length)[0]

/** checkModule returns one message per import the module's go.mod does not cover. */
export function checkModule(dir) {
  const { module, requires, replaces } = parseMod(readFileSync(join(dir, 'go.mod'), 'utf8'))
  const errors = new Set()
  for (const file of goFiles(dir)) {
    for (const path of imports(readFileSync(file, 'utf8'))) {
      if (!path.split('/')[0].includes('.')) continue
      if (path === module || path.startsWith(module + '/')) continue
      const required = owner(path, requires)
      if (!required) {
        errors.add(`${path} is imported but go.mod does not require it`)
        if (path.startsWith('tabcommerce.io/')) errors.add(`${path} needs a replace directive for its workspace module`)
        continue
      }
      if (required.startsWith('tabcommerce.io/') && !replaces.has(required)) errors.add(`${required} needs a replace directive for its workspace module`)
    }
  }
  return [...errors]
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const errors = workspaceModules('.').flatMap((dir) => checkModule(dir).map((e) => `${dir}: ${e}`))
  if (errors.length) {
    for (const e of errors) console.error(`check-go-modules: ${e}`)
    process.exit(1)
  }
  console.log('check-go-modules: ok')
}
