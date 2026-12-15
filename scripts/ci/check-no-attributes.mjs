// Product attributes became options and metafields (docs/plan/2026-12-11-options-metafields-plan.md).
// WooCommerce's names for them, the `pa_` prefix and `attribute_term`, stay where a Woo store is
// read: the importer and the PHP reader. This gate refuses them anywhere else, so no option,
// storefront filter or translation is named after a Woo taxonomy again.
//
// node scripts/ci/check-no-attributes.mjs   checks the tree
//
// ponytail: lexical. It reads the paths and the text of tracked files.
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

/** Where Woo's names belong. A directory ends in `/`; anything else is one file. */
export const ALLOWED = new Map([
  ['apps/merqa-migrator/', 'the PHP reader names what it reads in WordPress'],
  ['services/api/internal/modules/imports/', 'the importer turns them into options and metafields'],
  ['packages/contracts/imports.md', 'the contract between the two'],
  ['db/migrations/', 'released migrations do not change'],
  ['services/db-migrator/internal/bootstrap/testdata/upgrade/', 'rows from before the conversion'],
  ['docs/plan/', 'archived plans and their evidence'],
  ['scripts/ci/check-no-attributes.mjs', 'this gate'],
  ['scripts/ci/check-no-attributes.test.mjs', 'its fixtures'],
])

// `pa_` at the start of a word, after `attribute:` or `tax_`, and inside Woo's `attribute_pa_color`.
const NAMES = [
  [/(?<![a-z0-9])pa_/i, 'the Woo attribute prefix pa_'],
  [/attribute[_-]?terms?(?![a-z])/i, 'attribute_term'],
]
// Stripe's one-time payment links hold IDs that start with pa_.
const STRIPE_LINK = /https:\/\/[\w.-]+\.stripe\.com\/[^\s'"`)]*/g

export const allowed = path => [...ALLOWED.keys()].some(home => home.endsWith('/') ? path.startsWith(home) : path === home)

const named = text => NAMES.find(([pattern]) => pattern.test(text.replace(STRIPE_LINK, '')))?.[1]

/** Findings over tracked paths and, through read(path), their text. One per line. */
export function violations(paths, read) {
  return paths.filter(path => !allowed(path)).flatMap(path => {
    const inPath = named(path)
    return [
      ...(inPath ? [`${path} is named after ${inPath}`] : []),
      ...read(path).split('\n').flatMap((line, index) => {
        const name = named(line)
        return name ? [`${path}:${index + 1} uses ${name}`] : []
      }),
    ]
  })
}

/** Allowed entries nothing uses any more: each must still hold one of the names. */
export const unused = (paths, read) => [...ALLOWED.keys()].filter(home =>
  !paths.some(path => (home.endsWith('/') ? path.startsWith(home) : path === home) && (named(path) || read(path).split('\n').some(named))))

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const list = args => execFileSync('git', args, { encoding: 'utf8', maxBuffer: 64 << 20 }).split('\0').filter(Boolean)
  const paths = list(['ls-files', '-z'])
  // -I leaves binaries out; a deleted but still indexed path has no text.
  const text = new Set(list(['grep', '-I', '-l', '-z', '--cached', '-e', '']))
  const read = path => {
    if (!text.has(path)) return ''
    try { return readFileSync(path, 'utf8') } catch { return '' }
  }
  const problems = [...violations(paths, read), ...unused(paths, read).map(home => `${home} no longer needs its place in ALLOWED`)]
  if (problems.length) {
    console.error(`check-no-attributes: products have options and metafields, not Woo attributes\n  ${problems.join('\n  ')}`)
    process.exit(1)
  }
  console.log('check-no-attributes: ok')
}
