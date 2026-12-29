// Builds the platform account center (src/main.tsx) into the Storefront's
// embedded directory, packages/go/domain/storefront/account/dist: one script
// and one stylesheet with fixed names (the shell links them under a content
// version). The Go build never runs Node; `--check` rebuilds into a temporary
// directory and fails when the committed files differ (pnpm verify), and
// bundle.test.mjs holds the size budget.
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import react from '@vitejs/plugin-react'
import { build } from 'vite'

const here = fileURLToPath(new URL('.', import.meta.url))
export const OUT = resolve(here, '../../go/domain/storefront/account/dist')

/**
 * The platform's words in 16 languages name every key once instead of once per language: the module is the same
 * object as its JSON (`{ [language]: { [key]: text } }`), about 1K smaller in gzip.
 */
export function packWords(words) {
  const keys = Object.keys(words.en)
  const texts = Object.fromEntries(Object.entries(words).map(([lang, own]) => {
    const list = keys.map((key) => own[key])
    if (Object.keys(own).length !== keys.length || list.some((text) => typeof text !== 'string' || text.includes('|'))) throw new Error(`${lang}: words do not match English, or hold the separator`)
    return [lang, list.join('|')]
  }))
  return `const keys = ${JSON.stringify(keys.join('|'))}.split('|')
export default Object.fromEntries(Object.entries(${JSON.stringify(texts)}).map(([lang, texts]) => [lang, Object.fromEntries(texts.split('|').map((text, i) => [keys[i], text]))]))`
}

const WORDS = /(?:deposit|company)-words\.json$/
const packedWords = {
  name: 'merqa-packed-words',
  enforce: 'pre',
  // An id of its own, so Vite's JSON plugin leaves it alone.
  resolveId: (source, importer) => (WORDS.test(source) && importer ? '\0' + resolve(dirname(importer), source) + '.packed' : null),
  load: (id) => (id.startsWith('\0') && id.endsWith('.packed') ? packWords(JSON.parse(readFileSync(id.slice(1, -7), 'utf8'))) : null),
}

export async function bundle(outDir) {
  await build({
    configFile: false,
    root: here,
    logLevel: 'warn',
    plugins: [packedWords, react()],
    resolve: { dedupe: ['react', 'react-dom'] },
    define: { 'process.env.NODE_ENV': '"production"' },
    build: {
      outDir,
      emptyOutDir: true,
      copyPublicDir: false,
      sourcemap: false,
      cssCodeSplit: false,
      // No inlined assets: every byte is in the two files, so their versions cover everything.
      assetsInlineLimit: 0,
      chunkSizeWarningLimit: 1024,
      rollupOptions: {
        input: resolve(here, 'src/main.tsx'),
        output: {
          format: 'es',
          inlineDynamicImports: true,
          entryFileNames: 'account.js',
          assetFileNames: (asset) => (asset.names?.some((n) => n.endsWith('.css')) ? 'account.css' : 'assets/[name]-[hash][extname]'),
        },
      },
    },
  })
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
    const temp = mkdtempSync(join(tmpdir(), 'merqa-account-'))
    try {
      await bundle(temp)
      const problems = differences(OUT, temp)
      if (problems.length) {
        console.error(`The embedded account center is out of date (run pnpm --filter @project-w/customer-account build):\n  ${problems.join('\n  ')}`)
        process.exit(1)
      }
      console.log('account center bundle matches its sources')
    } finally {
      rmSync(temp, { recursive: true, force: true })
    }
  } else {
    await bundle(OUT)
    const files = listFiles(OUT)
    console.log(`built ${files.map((f) => `${f} ${(statSync(join(OUT, f)).size / 1024).toFixed(0)} KiB`).join(', ')} into ${relative(process.cwd(), OUT)}`)
  }
}
