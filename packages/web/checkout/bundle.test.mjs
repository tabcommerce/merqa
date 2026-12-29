import assert from 'node:assert/strict'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { gzipSync } from 'node:zlib'

import { OUT, bundle, differences, listFiles } from './build.mjs'

// The hand-written checkout was ~24K gzip for model, engine and page; Preact and Signals add ~10K; the pickup point
// picker (its rules, list and words in English and German) ~6.5K, 2026-11-29.
// ponytail: the budget is the gate, not a goal. checkout.js 40K -> 41K (2026-11-30): every fixed Bridge payment refusal
// in the shopper's language, English and German built in (docs/plan/2026-11-29-stripe-local-methods-2.md, Task 13);
// with the picker 41K -> 48K.
// ponytail: checkout-payment.js 30K -> 31K (2026-12-01): shownMessage and validator-text suppression
// (+0.3K gzip, docs/plan/2026-12-01-unified-error-system.md).
// ponytail: checkout.js 48K -> 49K (2026-12-01): F5 variant whole-value rule, offline CTA, coupon copy, named field errors, early stop-sales and saved-country handling (+0.4K gzip, docs/plan/2026-12-01-f5-storefront-checkout-account-editor.md).
// checkout.js 49K -> 54K: isolated purchase checkout, card authentication and recurring terms in English and German.
// checkout.js 54K -> 58K (2026-12-18, +3.1K gzip): the subscription checkout's real saving, old-and-new quote review, exact
// declined-payment exit, sign-in summary and outcome guidance, with their words in English and German (+1.3K of it).
// checkout.js 58K -> 59K (2026-12-19, +1.5K gzip): the country and state list as a touch sheet, best-match search, and placement that stays in the window.
// checkout.js 59K -> 60K (2026-12-20, +1K gzip): a sample store's subscription on the shared test fields, with its own
// session and retryable refusals; the one agreement in the theme's 16 languages.
// checkout.js 60K -> 52K and checkout-payment.js 31K -> 26K (2026-12-20): the words come from the server, in the page's language only.
// checkout.js 52K -> 53K and receipt.js 20K -> 21K (2026-12-29, +1.2K and +0.5K gzip): a company order's own billing address,
// one-time delivery for review, tax status, and its deposit and balance on both pages.
// checkout.js 53K -> 54K (2026-12-29, +0.7K gzip): the pay page's amount due, agreement, refusals and customized lines.
// checkout.js 54K -> 55K (2026-12-29, +0.4K gzip): a company order's deposit and balance by card, each its own amount.
// checkout-payment.js 26K -> 27K (2026-12-29, +0.2K gzip): the payment connection's generation and safe file names.
const BUDGET = { 'receipt.js': 21 * 1024, 'checkout.js': 55 * 1024, 'checkout.css': 12 * 1024, 'checkout-payment.js': 27 * 1024, 'checkout-payment.css': 12 * 1024 }

test('bundles are fresh and within budget', async () => {
  const temp = mkdtempSync(join(tmpdir(), 'merqa-checkout-test-'))
  try {
    await bundle(temp)
    assert.deepEqual(differences(OUT, temp), [])
    assert.deepEqual(listFiles(temp), Object.keys(BUDGET).sort(), 'one script and one stylesheet per entry, no extra assets')
    for (const [file, limit] of Object.entries(BUDGET)) {
      const size = gzipSync(readFileSync(join(temp, file))).length
      assert.ok(size <= limit, `${file} is ${(size / 1024).toFixed(1)}K gzip, over ${limit / 1024}K`)
    }
  } finally {
    rmSync(temp, { recursive: true, force: true })
  }
})

// In an editor preview the shell talks to the editor only through the editor bridge's port
// (protocol 3); it never reads or posts editor messages on the window, which any script could forge.
test('bundles carry no window messaging with the editor', () => {
  for (const file of ['checkout.js', 'receipt.js']) {
    const source = readFileSync(join(OUT, file), 'utf8')
    for (const banned of ['merqa-editor', 'merqa-preview', 'postMessage', 'addEventListener("message"']) assert.ok(!source.includes(banned), `${file} contains ${banned}`)
  }
})

test('checkout uses consistent separators and neutral control edges', () => {
  const css = readFileSync(new URL('./src/page/checkout.css', import.meta.url), 'utf8')
  const rule = (selector) => css.split('\n' + selector + ' {')[1]?.split('}')[0] ?? ''
  for (const selector of ['.merqa-co-totals', '.merqa-co-grand']) {
    assert.match(rule(selector), /border-block-start: 1px solid var\(--co-line\)/)
  }
  for (const selector of ['.merqa-co-tiles > *', '.merqa-co-tiles--single > :has(.merqa-co-tile__input:checked)', '.merqa-co-coupon-button']) {
    assert.match(rule(selector), /var\(--co-field-line\)/)
  }
  assert.doesNotMatch(rule('.merqa-co-coupon-button:disabled'), /opacity:/)
})
