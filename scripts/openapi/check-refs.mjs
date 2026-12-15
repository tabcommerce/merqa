import { readFileSync, readdirSync } from 'node:fs'
import { resolve, dirname } from 'node:path'
import { CORE_SCHEMA, load } from 'js-yaml'

// Resolve JSON References relative to their containing document. Inspect each
// document once so recursive schemas and cross-document cycles terminate.
export function checkRefs(directory) {
  const documents = new Map()
  const failures = []
  function document(file) {
    if (!documents.has(file)) {
      documents.set(file, load(readFileSync(file, 'utf8'), { schema: CORE_SCHEMA }))
    }
    return documents.get(file)
  }
  function visit(file, node) {
    if (!node || typeof node !== 'object') return
    if (Object.hasOwn(node, '$ref')) {
      const ref = node.$ref
      try {
        if (typeof ref !== 'string' || /^(?:[a-z][a-z\d+.-]*:|\/)/i.test(ref)) throw Error('expected a local contract reference')
        const [name, fragment = ''] = ref.split('#')
        let target = document(name ? resolve(dirname(file), decodeURIComponent(name)) : file)
        const pointer = decodeURIComponent(fragment)
        if (pointer && !pointer.startsWith('/')) throw Error('expected a JSON Pointer')
        for (const token of pointer.split('/').slice(1)) {
          const key = token.replaceAll('~1', '/').replaceAll('~0', '~')
          if (target == null || !Object.hasOwn(target, key)) throw Error('missing pointer target')
          target = target[key]
        }
      } catch (error) {
        failures.push(`${file}: ${ref}: ${error.message}`)
      }
    }
    for (const child of Object.values(node)) visit(file, child)
  }
  for (const name of readdirSync(directory).filter(name => /\.(?:ya?ml|json)$/.test(name))) document(resolve(directory, name))
  for (const [file, root] of documents) visit(file, root)
  return failures
}
