import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compare, checkCodecs, checkInstance, checkNativeColumns } from './check-store-export.mjs'

const sql = `CREATE TABLE public.settings (store_id uuid);
CREATE TABLE public.users (id uuid);
CREATE VIEW public.setting_names AS SELECT s.store_id FROM settings s;`
const contract = (...rows) => ['<!-- store-export:start -->', ...rows, '<!-- store-export:end -->'].join('\n')
const row = '| `settings` | `store.json` | Store preferences |'
const view = '| `setting_names` | derived and rebuildable | Projection |'

test('requires one decision for each table and view', () => {
  assert.deepEqual(compare(contract(row, view, row.replace('settings', 'users')), sql), [])
  assert.match(compare(contract(view), sql).join('\n'), /add.*\| `settings` \|/i)
  assert.match(compare(contract(row, row, view), sql).join('\n'), /duplicate.*settings/i)
  assert.match(compare(contract(row, view, row.replace('settings', 'absent')), sql).join('\n'), /unexpected.*absent/i)
  assert.match(compare(contract(row.replace('`store.json`', 'misc'), view), sql).join('\n'), /invalid.*settings/i)
  assert.match(compare(contract(row.replace('Store preferences', ''), view), sql).join('\n'), /shape or rationale/i)
})

test('commerce business rows require restorable members', () => {
  const decision = '| `commerce.conversion_receipts` | `conversion-receipts.json` | Persistent conversion identity |'
  const codec = '{"conversion-receipts.json", "commerce.conversion_receipts", writeConversions, restoreConversions},'
  const source = `var bundleCodecs = []bundleCodec{\n\t${codec}\n}\nfunc writeConversions(ctx context.Context) error {\n return q.Export(ctx, store)\n}\nfunc restoreConversions(ctx context.Context) error {\n return q.Restore(ctx, rows)\n}`
  assert.deepEqual(checkCodecs(contract(decision), source), [])
  assert.deepEqual(checkCodecs(contract(decision), source.replace("q.Export(ctx, store)", "q.Export(ctx)")), [])
  for (const bad of ['', source.replace('func restoreConversions', 'func other'), source.replace('writeConversions,', 'nil,'), source.replace('q.Restore(ctx, rows)', 'nil')]) {
    assert.match(checkCodecs(contract(decision), bad).join(' '), /conversion_receipts.*writer and reader/)
  }
  assert.match(checkCodecs(contract(decision.replace('`conversion-receipts.json`', 'derived and rebuildable')), source).join(' '), /conversion_receipts.*persistent/)
  assert.match(checkCodecs(contract(decision.replaceAll('conversion_receipts', 'new_business_rows')), '').join(' '), /new_business_rows.*writer and reader/)
  assert.match(checkCodecs(contract('| `site_verification_tags` | `domains.json` | Informational owner export |'), '').join(' '), /site_verification_tags.*writer and reader/)
})

test('payment grants and dispatch work retain their exact exclusions', () => {
  for (const [table, reason] of [['payment_grants', 'secret or credential'], ['payment_outbox', 'operational/ephemeral']]) {
    const row = `| \`commerce.${table}\` | ${reason} | private authority |`
    assert.deepEqual(checkCodecs(contract(row), ''), [])
    for (const changed of ['`payments.json`', 'derived and rebuildable']) {
      assert.match(checkCodecs(contract(row.replace(reason, changed)), '').join(' '), /expected/)
    }
  }
})

test('checkout policy witnesses remain a computed view over the original order and current policy', () => {
  const schema = readFileSync(new URL('../../db/schema.sql', import.meta.url), 'utf8')
  assert.ok(schema.includes("CREATE VIEW commerce.checkout_policy_witnesses WITH (security_barrier='true') AS"))
  const row = '| `commerce.checkout_policy_witnesses` | derived and rebuildable | Per-attempt policy revision comparison |'
  assert.deepEqual(checkCodecs(contract(row), ''), [])
  assert.match(checkCodecs(contract(row.replace('derived and rebuildable', 'operational/ephemeral')), '').join(' '), /expected/)
})


test('review rows need both metadata and private object stages wired in Jobs', () => {
  const read = name => readFileSync(new URL(`../../services/jobs/internal/modules/${name}.go`, import.meta.url), 'utf8')
  const source = read('storeexit/bundle') + '\n' + read('storeexit/bundle_reviews')
  const reviews = ['stage', 'materialize', 'prepare', 'restore'].map(name => read(`reviews/exit_${name}`)).join('\n')
  const inventory = contract('| `commerce.review_records` | `reviews.zip` | Submitted facts |')
  assert.deepEqual(checkCodecs(inventory, source, { reviews }), [])
  for (const name of ['StageExit', 'MaterializeExit', 'PrepareExitRestore', 'RestoreExit']) {
    const missing = source.replaceAll(`reviews.${name}(`, 'disconnected(')
    assert.match(checkCodecs(inventory, missing, { reviews }).join(' '), /review_records.*writer and reader/)
    assert.match(checkCodecs(inventory, source, { reviews: reviews.replace(`func ${name}(`, 'func disconnected(') }).join(' '), /review_records.*writer and reader/)
  }
})

test('saved theme inventory requires Jobs snapshot, pin, bytes and offline inserts', () => {
  const source = ['bundle', 'bundle_themes', 'bundle_themes_restore'].map(name =>
    readFileSync(new URL(`../../services/jobs/internal/modules/storeexit/${name}.go`, import.meta.url), 'utf8')).join('\n')
  const inventory = contract('| `theme_revision_files` | `saved-themes.zip` | Retained revision files |')
  assert.deepEqual(checkCodecs(inventory, source), [])
  for (const name of ['stageExitThemes', 'holdExitThemes', 'materializeExitThemes', 'prepareExitThemes', 'q.RestoreExitThemeRevisionFiles']) {
    assert.match(checkCodecs(inventory, source.replaceAll(`${name}(`, 'disconnected(')).join(' '), /theme_revision_files.*writer and reader/, name)
  }
  assert.match(checkCodecs(inventory, source.replace(',theme_revision_files,', ',')).join(' '), /theme_revision_files.*writer and reader/)
  assert.match(checkCodecs(inventory.replace('saved-themes.zip', 'theme-history.json'), source).join(' '), /theme_revision_files.*writer and reader/)
})

test('copy origins require the actual writer to select origins and the offline reader to insert them', () => {
  const read = name => readFileSync(new URL(`../../services/jobs/internal/${name}`, import.meta.url), 'utf8')
  const source = ['bundle', 'bundle_themes', 'bundle_themes_restore'].map(name => read(`modules/storeexit/${name}.go`)).join('\n')
  const snapshot = read('persistence/postgres/queries/exit_themes.sql')
  const restore = read('persistence/postgres/exitrestore/queries/themes.sql')
  const inventory = contract('| `theme_origins` | `saved-themes.zip` | Copy origin IDs |')
  assert.deepEqual(checkCodecs(inventory, source, {}, { snapshot, restore }), [])
  for (const bad of [
    { snapshot: snapshot.replace("='origins'", "='unused'"), restore },
    { snapshot, restore: restore.replace('INSERT INTO theme_origins', 'INSERT INTO other_table') },
  ]) {
    assert.match(checkCodecs(inventory, source, {}, bad).join(' '), /theme_origins.*writer and reader/)
  }
})

test('every table is a member or has a registered exclusion', () => {
  const inventory = readFileSync(new URL('../../packages/contracts/merchant-admin.md', import.meta.url), 'utf8')
  const schema = readFileSync(new URL('../../db/schema.sql', import.meta.url), 'utf8')
  assert.deepEqual(compare(inventory, schema), [])
  assert.match(compare(inventory, schema + '\nCREATE TABLE public.undeclared_member (id bigint);').join('\n'), /undeclared_member/)
  assert.match(inventory, /\| `store_restore_state` \| operational\/ephemeral \|/)
})

test('instance credentials require their registered restore members', () => {
  const inventory = readFileSync(new URL('../../packages/contracts/merchant-admin.md', import.meta.url), 'utf8')
  const instance = readFileSync(new URL('../../services/jobs/internal/modules/storeexit/instance.go', import.meta.url), 'utf8')
  assert.deepEqual(checkInstance(inventory, instance), [])
  for (const table of ['commerce.payment_grants', 'public.notification_settings', 'public.users', 'commerce.order_operation_receipts', 'commerce.inventory_operation_receipts']) {
    assert.match(checkInstance(inventory, instance.replace('"' + table + '",', '')).join('\n'), /registered instance member/)
  }
  assert.match(checkInstance(inventory.replace('instance-commerce-payment_grants.json', 'payments.json'), instance).join('\n'), /instance member/)
})

test('native facts need both a snapshot and a restore mapping for each column', () => {
  const schema = 'CREATE TABLE commerce.orders (\n    id bigint NOT NULL,\n    tags text[]\n);'
  const tables = ['commerce.orders']
  const snapshot = 'SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact FROM commerce.orders t'
  const restore = 'INSERT INTO commerce.orders(id, tags) SELECT v.id, v.tags FROM records r'
  assert.deepEqual(checkNativeColumns(tables, schema, snapshot, restore), [])
  for (const [structure, read, write, missing] of [
    [schema.replace('    tags', '    archived boolean,\n    tags'), snapshot, restore, 'archived'],
    [schema, snapshot, restore.replace(', tags', ''), 'tags'],
    [schema, snapshot, restore.replace('v.tags', 'NULL'), 'tags'],
    [schema, snapshot.replace('to_jsonb(t)', "to_jsonb(t) - 'tags'"), restore, 'tags'],
    [schema, snapshot.replace('to_jsonb(t)', "jsonb_build_object('id',t.id)"), restore, 'tags'],
  ]) {
    assert.match(checkNativeColumns(tables, structure, read, write).join(' '), new RegExp('commerce.orders.' + missing))
  }
})
