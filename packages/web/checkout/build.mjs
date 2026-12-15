// Builds the platform checkout page (src/page/main.tsx) and the <merqa-payment> element
// (src/element/main.tsx) into the Storefront's embedded directory,
// packages/go/domain/storefront/checkout/dist: one script and one stylesheet per entry with fixed
// names (the Go shell links them under a content version). The Go build never runs Node; `--check`
// rebuilds into a temporary directory and fails when the committed files differ (pnpm verify), and
// bundle.test.mjs holds the size budget.
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'

const here = fileURLToPath(new URL('.', import.meta.url))
export const OUT = resolve(here, '../../go/domain/storefront/checkout/dist')
const ENTRIES = { receipt: 'src/receipt/main.tsx', checkout: 'src/page/main.tsx', 'checkout-payment': 'src/element/main.tsx' }

export async function bundle(outDir) {
  let first = true
  for (const [name, entry] of Object.entries(ENTRIES)) {
    await build({
      configFile: false,
      root: here,
      logLevel: 'warn',
      esbuild: { jsx: 'automatic', jsxImportSource: 'preact', legalComments: 'none' },
      define: { 'process.env.NODE_ENV': '"production"' },
      build: {
        outDir,
        emptyOutDir: first,
        copyPublicDir: false,
        sourcemap: false,
        cssCodeSplit: false,
        target: 'es2020',
        // No inlined assets: every byte is in the two files, so their versions cover everything.
        assetsInlineLimit: 0,
        rollupOptions: {
          input: resolve(here, entry),
          output: {
            format: 'iife',
            inlineDynamicImports: true,
            entryFileNames: name + '.js',
            assetFileNames: (asset) => (asset.names?.some((n) => n.endsWith('.css')) ? name + '.css' : 'assets/[name]-[hash][extname]'),
          },
        },
      },
    })
    first = false
  }
}

export function listFiles(dir) {
  const out = []
  const walk = (d) => {
    for (const name of readdirSync(d).sort()) {
      const p = join(d, name)
      if (statSync(p).isDirectory()) walk(p)
      else out.push(relative(dir, p))
    }
  }
  walk(dir)
  return out
}

export function differences(expected, actual) {
  const a = listFiles(expected)
  const b = listFiles(actual)
  const problems = []
  for (const f of new Set([...a, ...b])) {
    if (!a.includes(f)) problems.push(`${f}: not committed`)
    else if (!b.includes(f)) problems.push(`${f}: no longer built`)
    else if (!readFileSync(join(expected, f)).equals(readFileSync(join(actual, f)))) problems.push(`${f}: differs from its sources`)
  }
  return problems
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  if (process.argv.includes('--check')) {
    const temp = mkdtempSync(join(tmpdir(), 'merqa-checkout-'))
    try {
      await bundle(temp)
      const problems = differences(OUT, temp)
      if (problems.length) {
        console.error(`The embedded checkout is out of date (run pnpm --filter @project-w/checkout build):\n  ${problems.join('\n  ')}`)
        process.exit(1)
      }
      console.log('checkout bundles match their sources')
    } finally {
      rmSync(temp, { recursive: true, force: true })
    }
  } else {
    await bundle(OUT)
    const files = listFiles(OUT)
    console.log(`built ${files.map((f) => `${f} ${(statSync(join(OUT, f)).size / 1024).toFixed(0)} KiB`).join(', ')} into ${relative(process.cwd(), OUT)}`)
  }
}
