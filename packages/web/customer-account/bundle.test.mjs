import assert from 'node:assert/strict'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { gzipSync } from 'node:zlib'

import { OUT, bundle, differences, listFiles, packWords } from './build.mjs'
import allWords from './src/words.ts'

// The gate, not a goal. React 19 is most of account.js. Measured 2026-12-18 with the
// pages' own kit (@project-w/storefront-ui), its calendar and the subscription pages:
// 140.4 KiB and 18.2 KiB gzip.
// account.js 148K -> 153K (2026-12-29, +4K gzip, mostly words in 16 languages): a company buyer's locations, terms and
// partly paid orders. No theme release has these words, so the bundle carries them for every theme,
// packed by build.mjs. Measured with the gate's Node 26: 151.9K (Node versions compress up to 0.6K apart).
// account.js 153K -> 163K (2026-12-29, +9.3K gzip, about two thirds of it words in 16 languages): what an order row says of its
// approval, payment and fulfillment, company instalments with their day, why files wait, and buying again for a chosen
// buyer with its price changes. Measured with the gate's Node 26: 161.3K.
const BUDGET = { 'account.js': 163 * 1024, 'account.css': 20 * 1024 }

test('bundle is fresh and within budget', async () => {
  const temp = mkdtempSync(join(tmpdir(), 'merqa-account-test-'))
  try {
    await bundle(temp)
    assert.deepEqual(differences(OUT, temp), [])
    assert.deepEqual(listFiles(temp), ['account.css', 'account.js'], 'two files, no extra assets (fonts come from the theme stack)')
    for (const [file, limit] of Object.entries(BUDGET)) {
      const size = gzipSync(readFileSync(join(temp, file))).length
      assert.ok(size <= limit, `${file} is ${(size / 1024).toFixed(1)}K gzip, over ${limit / 1024}K`)
    }
  } finally {
    rmSync(temp, { recursive: true, force: true })
  }
})

// In an editor preview the account center talks to the editor only through the editor bridge's
// port (protocol 3); it never reads or posts editor messages on the window, which any script could forge.
test('bundle carries no window messaging with the editor', () => {
  const source = readFileSync(join(OUT, 'account.js'), 'utf8')
  for (const banned of ['merqa-editor', 'merqa-preview', 'parent.postMessage']) assert.ok(!source.includes(banned), `account.js contains ${banned}`)
})

test('packed words are the words of their JSON', async () => {
  for (const file of ['../deposit-words.json', 'src/company-words.json', 'src/account-words.json']) {
    const words = JSON.parse(readFileSync(new URL(file, import.meta.url), 'utf8'))
    const packed = await import('data:text/javascript,' + encodeURIComponent(packWords(words)))
    assert.deepEqual(packed.default, words)
    // The one list per language the bundle packs has every word of each file.
    for (const [lang, own] of Object.entries(words)) for (const [key, text] of Object.entries(own)) assert.equal(allWords[lang][key], text)
  }
  assert.throws(() => packWords({ en: { a: 'A', b: 'B' }, de: { a: 'A' } }))
  assert.throws(() => packWords({ en: { a: 'A|B' } }))
})
