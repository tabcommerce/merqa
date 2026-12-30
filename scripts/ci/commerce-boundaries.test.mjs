import { test } from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { readFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { priceIssues, stockIssues, transactionIssues } from './commerce-boundaries.mjs'

test('stock lock rejects order save', () => {
  const lock = `$wpdb->query('START TRANSACTION');\n$row = $wpdb->get_row('SELECT id FROM stock FOR UPDATE');\nif (!$row) throw new RuntimeException();\n`
  const commit = `$wpdb->query('COMMIT');`
  for (const forbidden of ['$order->save();', "do_action('stock');", "wp_remote_post($url);"]) {
    assert.notDeepEqual(stockIssues(lock + forbidden + commit), [])
  }
  assert.deepEqual(stockIssues(lock + commit + '$order->save();'), [])
  assert.notDeepEqual(stockIssues("$wpdb->get_var('SELECT GET_LOCK(1,1)'); $wpdb->get_var('SELECT RELEASE_LOCK(1)');"), [])
  assert.deepEqual(stockIssues(`try { $row = self::select($db, "SELECT id FROM {$p}posts WHERE ID=$id FOR UPDATE"); if (!$row) throw new DomainException(); ${commit} }`), [])
  assert.notDeepEqual(stockIssues(lock + 'if ($other) { ' + commit + ' } $order->save();'), [])
  assert.notDeepEqual(stockIssues(lock + 'self::notify($order);' + commit + 'private static function notify($order) { $order->save(); }'), [])
})

test('purchase serialization permits native projection but never inside a stock transaction', () => {
  const acquire = `$lock=$db->query("SELECT GET_LOCK('$name',2)"); if (!$lock) throw new RuntimeException(); `
  const run = 'return $run();'
  assert.deepEqual(stockIssues(acquire + run, 'LedgerJournal'), [])
  assert.notDeepEqual(stockIssues(acquire + run, 'Stock'), [])
  assert.notDeepEqual(stockIssues(acquire + `$db->query('START TRANSACTION'); ` + run, 'LedgerJournal'), [])
})

test('locking metadata read allows empty results, not unchecked SQL or a discarded acquisition', () => {
  const rows = `private function rows(string $sql): array { $r=$this->db->query($sql); if (!$r instanceof \\mysqli_result) throw new \\RuntimeException(); return $r->fetch_all(MYSQLI_ASSOC); }`
  const read = `$rows=$this->rows('SELECT meta_value FROM postmeta FOR UPDATE'); foreach ($rows as $row) {}`
  assert.deepEqual(stockIssues(rows + read), [])
  assert.notDeepEqual(stockIssues(rows.replace('throw new \\RuntimeException()', 'return []') + read), [])
  assert.notDeepEqual(stockIssues(rows + read.replace('$rows=', '')), [])
  assert.notDeepEqual(stockIssues(rows + read.replace('foreach ($rows', 'foreach ($other')), [])
})

test('transaction rejects external IO', () => {
  const start = 'tx, err := db.Begin(ctx)\nif err != nil { return err }\ndefer tx.Rollback(ctx)\n'
  const io = 's.Bridge.ReadSnapshot(ctx, store)'
  assert.notDeepEqual(transactionIssues(start + io + '\nreturn tx.Commit(ctx)'), [])
  assert.notDeepEqual(transactionIssues('db.WithTx(ctx, func(tx pgx.Tx) error { return ' + io + ' })'), [])
  assert.deepEqual(transactionIssues(io + '\n' + start + 'return tx.Commit(ctx)'), [])
})

test('v2 rejects price math outside Go', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'commerce-boundaries-'))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  function write(path, source) {
    mkdirSync(join(cwd, dirname(path)), { recursive: true })
    writeFileSync(join(cwd, path), source)
  }
  const check = () => spawnSync(process.execPath, [fileURLToPath(new URL('./commerce-boundaries.mjs', import.meta.url))], { cwd, encoding: 'utf8' })
  const php = 'apps/bridge/v2/includes/ShippingQuote.php'
  const theme = 'packages/go/starter/theme/snippets/summary.liquid'
  const client = 'packages/web/checkout/src/page/Summary.tsx'
  const cart = 'packages/go/starter/theme/assets/cart.js'
  const frozen = 'const grand = Math.max(0, data.subtotal - data.discount_total);'
  write(cart, frozen)
  write(php, `<?php return ['amount' => $certified_rate->get_cost()];`)
  write(theme, `{{ cart.total_price | money }} {{ cart.items.size | plus: 1 }}`)
  write(client, `export const Summary = ({quote}) => <b>{new Intl.NumberFormat().format(quote.total / 100)}</b>`)
  const clean = check()
  assert.equal(clean.status, 0, clean.stderr)

  const bad = {
    [php]: `<?php return $certified_rate->get_cost() + $line['tax'];`,
    [theme]: `{{ product.price\n | times: line.quantity | money }}`,
    [client]: `export const Summary = ({line}) => <b>{formatMoney(line.quantity * line.unitPriceMinor)}</b>`,
    [cart]: `cart.discount_total += coupon.amount;\n${frozen}\n${frozen}`,
    'apps/bridge/v2/includes/Order.php': `<?php $order->calculate_totals();`,
    'apps/bridge/v2/includes/Line.php': `<?php return $line['regular_price'] * $qty;`,
    'packages/web/checkout/src/summary.ts': `export const orderTotal = count * unit;`,
    'packages/go/starter/theme/sections/totals.liquid': `<script>show(line.price * qty)</script>`,
    'packages/web/checkout/src/totals.ts': `export const label = line => formatMoney(Number(line.price) * 2)`,
  }
  for (const [path, source] of Object.entries(bad)) write(path, source)
  const rejected = check()
  assert.equal(rejected.status, 1, `accepted ${Object.keys(bad).join(', ')}: ${rejected.stdout}`)
  for (const path of Object.keys(bad)) assert.ok(rejected.stderr.includes(`${path}: line 1:`), rejected.stderr)
  assert.ok(rejected.stderr.includes(`${cart}: line 3:`), 'duplicating grandfathered v1 arithmetic is new arithmetic')
})

test('payment process links the direct-key Stripe adapter and no platform relay', t => {
  const dir = mkdtempSync(join(tmpdir(), 'p4-payments-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const binary = join(dir, 'payments')
  execFileSync('go', ['build', '-trimpath', '-gcflags=tabcommerce.io/platform/payments=-l', '-o', binary, './services/api/cmd/payments'])
  const symbols = execFileSync('go', ['tool', 'nm', binary], { encoding: 'utf8', maxBuffer: 32 << 20 })
  const linked = name => symbols.includes(` T tabcommerce.io/platform/payments.${name}\n`)
  assert.equal(linked('NewStripeRestricted'), true)
  assert.equal(linked('NewStripeConnect'), false)
})

test('payment entry points cannot wait on providers or invoke hooks under stock locks', t => {
  const cwd=mkdtempSync(join(tmpdir(),'p4-locks-')); t.after(()=>rmSync(cwd,{recursive:true,force:true}))
  const checker=resolve('scripts/ci/commerce-boundaries.mjs')
  execFileSync(process.execPath,[checker],{cwd})
  const go = 'func pay() { tx, _ := db.Begin(ctx); defer tx.Rollback(ctx); gateway.LookupRefund(ctx); tx.Commit(ctx) }'
  for (const [file,body] of [['services/api/internal/modules/paymentledger/checkout.go',go],['services/api/cmd/payments/main.go',go],
    ['packages/go/platform/payments/stripe.go',go],['services/jobs/internal/modules/paymentoutbox/drain.go',go],
    ['apps/bridge/v2/includes/LedgerPrepareStock.php',`$db->query('START TRANSACTION'); do_action('stock'); $db->query('COMMIT');`]]) {
    mkdirSync(join(cwd,dirname(file)),{recursive:true}); writeFileSync(join(cwd,file),body)
    const r=spawnSync(process.execPath,[checker],{cwd,encoding:'utf8'})
    assert.equal(r.status,1,file); assert.ok(r.stderr.includes(file),file); rmSync(join(cwd,file))
  }
})

test('only the native identity mapping is pure inside a transaction', () => {
  const source = 'import "tabcommerce.io/domain/commerce/nativesource"\nfunc save(tx pgx.Tx) { nativesource.ID(store) }'
  assert.deepEqual(transactionIssues(source), [])
  for (const changed of [source.replace('.ID', '.Open'), source.replace('tabcommerce.io', 'other.test'),
    source.replace('nativesource.ID', 'remote.ID'), source.replace('store)', 'gateway.Read())')]) {
    assert.notDeepEqual(transactionIssues(changed), [])
  }
})

test('reviewed money displays cannot authorize additional arithmetic', () => {
  for (const [file, anchor] of [
    ['packages/go/starter/theme/assets/product.js', 'variant.price * count'],
    ['packages/web/checkout/src/receipt/model.ts', 'total - refunded'],
    ['packages/web/customer-account/src/buy-again.ts', 'now.subtotal / now.quantity'],
  ]) {
    const line = readFileSync(file, 'utf8').split('\n').find(text => text.includes(anchor))
    assert.ok(line)
    assert.deepEqual(priceIssues(file, line), [])
    for (const changed of [line + '\n' + line, line.replace(anchor, anchor + ' + tax')]) {
      assert.notDeepEqual(priceIssues(file, changed), [])
    }
    assert.notDeepEqual(priceIssues('charge.ts', line), [])
  }
  assert.match(readFileSync('packages/go/domain/commerce/nativesource/nativesource.go', 'utf8'),
    /^func ID\(store uuid\.UUID\) uuid\.UUID \{ return store \}$/m)
})
