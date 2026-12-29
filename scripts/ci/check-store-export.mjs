import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { schemaTables } from './check-doc-tables.mjs'

export function splitQueries(text) {
  const lines = text.split('\n')
  const out = []
  for (let i = 0; i < lines.length; i++) {
    const m = /^--\s*name:\s*(\w+)/.exec(lines[i])
    if (m) out.push({ name: m[1], line: i + 1, sql: [] })
    else if (out.length) out.at(-1).sql.push(lines[i])
  }
  return out.map((q) => ({ ...q, sql: q.sql.join('\n') }))
}

const schema = 'db/schema.sql'
const contract = 'packages/contracts/merchant-admin.md'
const reasons = new Set(['secret or credential', 'operational/ephemeral', 'derived and rebuildable', "another party's data", "already in the merchant's WooCommerce"])

export function compare(markdown, sql) {
  const section = markdown.match(/<!-- store-export:start -->([\s\S]*?)<!-- store-export:end -->/)
  if (!section) return [`Missing store-export inventory markers in ${contract}`]
  const relations = new Set(schemaTables(sql))
  for (const [, name] of sql.matchAll(/^CREATE VIEW ((?:public|commerce)\.\w+) /gm)) relations.add(name.replace(/^public\./, ''))
  const seen = new Set()
  const problems = []
  for (const line of section[1].trim().split('\n')) {
    const cells = /^\|\s*`((?:commerce\.)?[a-z0-9_]+)`\s*\|([^|]*)\|([^|]*)\|(?:[^|]*\|)?$/.exec(line.trim())
    if (!cells) {
      if (!/^\| (Relation |---)/.test(line)) problems.push(`Invalid inventory row: ${line}`)
      continue
    }
    const [, table, decision, detail] = cells
    if (!relations.has(table)) problems.push(`Unexpected relation ${table}`)
    if (seen.has(table)) problems.push(`Duplicate decision for ${table}`)
    if (!/^`[a-z][a-z0-9-]*\.(json|zip)`$/.test(decision.trim()) && !reasons.has(decision.trim())) problems.push(`Invalid decision for ${table}: use an archive member or a documented exclusion reason`)
    if (!detail.trim()) problems.push(`Missing shape or rationale for ${table}`)
    seen.add(table)
  }
  for (const table of [...relations].sort()) {
    if (!seen.has(table)) problems.push(`In ${contract}, add | \`${table}\` | <\`file.json\` or exclusion reason> | <shape or rationale> |`)
  }
  return problems
}

// The exact nonportable commerce relations in the current inventory.
// New relations do not inherit an exclusion by prefix or by prose rationale.
const auxiliaryDecisions = new Map([
  ...['inventory_operation_receipts', 'order_operation_receipts'].map(name => [name, 'operational/ephemeral']),
  ['analytics_pending_sessions', 'operational/ephemeral'], ['analytics_conversions', 'operational/ephemeral'],
  ['cdn_purge_outbox', 'operational/ephemeral'],
  ['company_catalog_assignments', 'derived and rebuildable'],
  ['metafield_filter_values', 'derived and rebuildable'],
  ['theme_media', 'derived and rebuildable'],
  ['store_brand_media', 'derived and rebuildable'],
  ['metafield_media', 'derived and rebuildable'], ['swatch_media', 'derived and rebuildable'],
  ['media_cleanup', 'operational/ephemeral'],
  ['discount_code_batches', 'operational/ephemeral'],
  ['payment_reconciliation_runs', 'operational/ephemeral'],
  ['payment_outbox', 'operational/ephemeral'], ['payment_outbox_receipts', 'operational/ephemeral'],
  ['payment_hold_work', 'operational/ephemeral'], ['payment_refund_work', 'operational/ephemeral'],
  ['payment_grants', 'secret or credential'],
  ['support_duty_tokens', 'operational/ephemeral'],
  ['support_waiting', 'operational/ephemeral'],
  ['support_duty_receipts', 'operational/ephemeral'],
  ['support_capacity_receipts', 'operational/ephemeral'],
  ['support_usage', 'operational/ephemeral'],
  ['support_wake', 'secret or credential'],
  ['support_settings_receipts', 'operational/ephemeral'],
  ['purchase_settings', 'operational/ephemeral'],
  ['recurring_bindings', 'secret or credential'],
  ['purchase_attempts', 'secret or credential'],
  ...['digital_assignments', 'digital_delivery', 'catalog_price_values', 'sale_inventory', 'shared_attachments', 'disputed_orders', 'download_access', 'order_line_sales', 'order_line_fulfillment', 'order_line_shipping', 'order_shipping_sales', 'refund_review', 'payment_drain_status', 'jobs_payment_refund_history',
    'payment_grant_status', 'payment_receipt_pairings', 'checkout_review_context', 'checkout_policy_witnesses', 'checkout_recovery_suppressions', 'checkout_recovery_entries', 'checkout_marketing_facts'].map(name => [name, 'derived and rebuildable']),
].map(([name, reason]) => [`commerce.${name}`, reason]))

const nonportable = new Set([
  'translation_search_texts',
  'public_metaobjects', 'public_metaobject_types', 'option_swatches', 'public_metaobject_fields', 'public_metaobject_edges', 'custom_reference_edges', 'custom_text_index',
  'review_public_records', 'review_public_media',
  'recovery_sessions', 'storefront_redirect_receipts', 'extension_usage', 'exit_archives', 'exit_archive_objects', 'privacy_erasures'].map(name => `commerce.${name}`))

// All currently registered commerce relations are required, with or without --require-complete.
export function checkCodecs(markdown, source, domains = {}, themeSQL = {}) {
  const problems = []
  const codecs = new Map()
  // These relational codecs call their generated, store-scoped queries. A
  // named no-op is not a reader/writer. Round-trip tests prove the mapping.
  const functions = new Map()
  for (const [pkg, text] of Object.entries({ '': source, ...domains })) {
    for (const [, name, body] of text.matchAll(/^func (\w+)\([^\n]*\{\n([\s\S]*?)^\}/gm)) {
      functions.set(pkg ? `${pkg}.${name}` : name, body)
    }
  }
  // Discount members share a paged reader and a section-checked batch writer.
  const callsQuery = name => {
    const body = functions.get(name) ?? ''
    if (/\bq\.\w+\(ctx(?:,|\))/.test(body)) return true
    const helper = /return (writeDiscountSection|restoreDiscountSection)\(ctx, q,/.exec(body)?.[1]
    return helper && /\bq\.\w+\(ctx(?:,|\))/.test(functions.get(helper))
  }
  const registry = source.match(/^var bundleCodecs = \[\]bundleCodec\{\n([\s\S]*?)^\}/m)?.[1] ?? ''
  for (const [, member, tables, write, read] of registry.matchAll(/^\s*\{"([\w.-]+)", "([\w.,]+)", ([\w.]+), ([\w.]+)\},$/gm)) {
    if ([write, read].every(callsQuery)) for (const table of tables.split(',')) codecs.set(table, member)
  }
  // Reviews have a transactional metadata phase and a separate private-bytes phase on each side.
  const phases = [
    ['writeBundleProfile', 'StageExit', 'q.ReviewExitPage('],
    ['writeBundleProfile', 'MaterializeExit', 'visitExitMedia('],
    ['RestoreBundle', 'PrepareExitRestore', 'visitExitMedia('],
    ['RestoreBundle', 'RestoreExit', 'tx.Exec(ctx, restoreReviewApply)'],
  ]
  const reviewName = source.match(/^const reviewName = "([^"\n]+)"$/m)?.[1]
  const relations = source.match(/^const reviewRelations = "([\w.,]+)"$/m)?.[1]
  if (reviewName && relations && phases.every(([caller, method, operation]) =>
    functions.get(caller)?.includes(`reviews.${method}(`) && functions.get(`reviews.${method}`)?.includes(operation))) {
    for (const table of relations.split(',')) codecs.set(table, reviewName)
  }
  const themeRelations = new Map([
    ['themes', ['library', 'Library']], ['theme_files', ['current-files', 'CurrentFiles']], ['theme_revisions', ['revisions', 'Revisions']],
    ['theme_revision_files', ['revision-files', 'RevisionFiles']], ['theme_origins', ['origins', 'Origins']], ['theme_publication_pins', ['publication-slots', 'PublicationSlots']],
  ])
  const themeName = source.match(/^const savedThemesName = "([^"\n]+)"$/m)?.[1]
  const declaredThemeRelations = source.match(/^const savedThemesRelations = "([\w.,]+)"$/m)?.[1]
  const themePhases = [
    ['writeBundleProfile', 'stageExitThemes', 'stageThemeSection('],
    ['writeBundleProfile', 'holdExitThemes', 'q.HoldExitThemeGenerations('],
    ['writeBundleProfile', 'materializeExitThemes', 'writeExitThemeZIP('],
    ['materializeExitThemes', 'writeExitThemeZIP', 'source.Objects.ReadGeneration('],
    ['RestoreBundle', 'prepareExitThemes', 'storage.Objects.Put('],
  ]
  if (themeName && declaredThemeRelations === [...themeRelations.keys()].join(',') && functions.get('stageThemeSection')?.includes('q.ExitThemeFacts(') && themePhases.every(([caller, method, operation]) =>
    functions.get(caller)?.includes(`${method}(`) && functions.get(method)?.includes(operation))) {
    const facts = splitQueries(themeSQL.snapshot ?? '').find(q => q.name === 'ExitThemeFacts')?.sql ?? ''
    const inserts = new Map(splitQueries(themeSQL.restore ?? '').map(q => [q.name, q.sql]))
    const sections = source.match(/^var themeSections = \[\]string\{([^\n]*)\}$/m)?.[1] ?? ''
    // Provenance shares the existing v10 member; it is not a new manifest slot.
    for (const [table, [section, suffix]] of [...themeRelations, ['theme_exit_provenance', ['provenance', 'Provenance']]]) {
      const insert = `RestoreExitTheme${suffix}`
      const restore = functions.get('restoreExitThemes') ?? ''
      if (!sections.includes(`"${section}"`) || !functions.get('RestoreBundle')?.includes('restoreExitThemes(') ||
        !new RegExp(`"${section}": func[^\\n]+\\n\\s*return q\\.${insert}\\(`).test(restore)) continue
      if (table === 'theme_origins' && !/FROM theme_origins\b[^\n]*@section::text\s*=\s*'origins'/i.test(facts)) continue
      if (table === 'theme_exit_provenance' && !/JOIN theme_exit_provenance\b[^\n]*\n[^\n]*@section::text\s*=\s*'provenance'/i.test(facts)) continue
      if (['theme_origins', 'theme_exit_provenance'].includes(table) && !new RegExp(`^INSERT INTO ${table}\\b`, 'im').test(inserts.get(insert) ?? '')) continue
      codecs.set(table, themeName)
    }
  }
  const inventory = markdown.split('<!-- store-export:start -->')[1]?.split('<!-- store-export:end -->')[0] ?? ''
  for (const [, table, decision] of inventory.matchAll(/^\s*\|\s*`([\w.]+)`\s*\|\s*([^|]+?)\s*\|/gm)) {
    if (!table.startsWith('commerce.') && !themeRelations.has(table) && !['exit_payment_facts', 'store_payment_connections', 'theme_exit_provenance', 'customer_account_bindings', 'consent_daily', 'session_drops',
      'feed_id_rules', 'google_tag_containers', 'site_verification_tags', 'meta_conversion_settings'].includes(table)) continue
    if (auxiliaryDecisions.has(table)) {
      if (decision !== auxiliaryDecisions.get(table)) problems.push(`${table}: expected ${auxiliaryDecisions.get(table)}`)
      continue
    }
    if (nonportable.has(table) && reasons.has(decision)) continue
    if (!decision.startsWith('`')) problems.push(`${table}: persistent business rows require a member`)
    else if (decision !== '`' + codecs.get(table) + '`') problems.push(`${table}: ${decision} needs its Jobs writer and reader`)
  }
  return problems
}

// Native facts ordinarily preserve the source column under the same name.
// Exceptions are per column so that adding a column requires a new decision.
const nativeExceptions = new Map([
  ['store_settings.singleton', 'rebuilt: the only valid singleton key is true'],
  ['store_settings.support_installation_id', 'excluded: installation identity belongs to the original store'],
  ['support_capacity.singleton', 'rebuilt: update the existing singleton'],
  ['support_duty.singleton', 'rebuilt: update the existing singleton'],
  ['support_conversations.visitor_hash', 'rebuilt: invalidate visitor access with a fresh hash'],
  ['support_conversations.last_seq', 'rebuilt: generated from version'],
  ['support_files.retry_at', 'excluded: source storage retry schedule'],
  ['digital_files.storage_state', 'rebuilt: only ready objects are portable'],
  ['digital_product_files.storage_state', 'rebuilt: generated ready reference'],
  ['digital_item_files.storage_state', 'rebuilt: generated ready reference'],
  ...['intent', 'lease_id', 'lease_until', 'next_check_at', 'notice_receipt'].map(key =>
    ['purchase_cycles.' + key, 'excluded: source payment and notice work']),
  ...['mail_done_at', 'mail_lease_until'].map(key =>
    ['purchase_events.' + key, 'excluded: source mail delivery state']),
])

export function checkNativeColumns(tables, schema, snapshot, restore) {
  const problems = []
  const definitions = new Map([...schema.matchAll(/^CREATE TABLE (commerce\.\w+) \(\n([\s\S]*?)^\);/gm)]
    .map(([, table, body]) => [table, body.split('\n    CONSTRAINT ')[0]]))
  const reads = new Map()
  for (const page of snapshot.split(/\bUNION ALL\b/i)) {
    const row = /SELECT\s+jsonb_build_array\([^)]+\)(?: AS row_key)?,\s*([\s\S]*?)\s+FROM (commerce\.\w+) (\w+)/i.exec(page)
    if (row) reads.set(row[2], { projection: row[1], alias: row[3] })
  }
  const writes = new Map()
  for (const [, table, columns, values] of restore.matchAll(/(?:INSERT INTO|UPDATE) (commerce\.\w+)\s*(?:SET )?\(([^)]+)\)\s*(?:SELECT|=)([\s\S]*?)\s+FROM records\b/gi)) {
    writes.set(table, { targets: new Set(columns.split(',').map(c => c.trim())), sources: new Set([...values.matchAll(/\bv\.(\w+)/g)].map(m => m[1])) })
  }
  for (const table of tables) {
    const write = writes.get(table)
    const read = reads.get(table)
    const columns = [...(definitions.get(table) ?? '').matchAll(/^    "?([a-z][a-z0-9_]*)"? /gm)]
    if (!read || !write || !columns.length) {
      problems.push(table + ': missing native schema, snapshot or restore mapping')
      continue
    }
    const { projection, alias } = read
    const whole = projection.startsWith('to_jsonb(' + alias + ')')
    const removed = new Set([...projection.matchAll(/'(\w+)'/g)].map(m => m[1]))
    for (const [, column] of columns) {
      const key = table + '.' + column
      if (nativeExceptions.has(key.slice('commerce.'.length))) continue
      const exported = whole
        ? !(projection.includes('-') && removed.has(column))
        : new RegExp("'" + column + "',\\s*" + alias + '\\.' + column + '\\b').test(projection)
      if (!exported || !write.targets.has(column) || !write.sources.has(column)) {
        problems.push(key + ': native column requires a snapshot and restore mapping or a specific exclusion')
      }
    }
  }
  return problems
}

// Keep owner-only, full-fidelity relations distinct from the merchant projection.
export function checkInstance(markdown, implementation, portableCodecs) {
  const source = implementation.match(/var instanceTables = \[\]string\{([\s\S]*?)\n\}/)?.[1] ?? ''
  const tables = new Set([...source.matchAll(/"((?:public|commerce)\.\w+)"/g)].map(match => match[1]))
  const required = new Set(['commerce.payment_grants', 'public.notification_settings', 'public.users',
    'commerce.order_operation_receipts', 'commerce.inventory_operation_receipts'])
  const codecs = new Map()
  if (portableCodecs) {
    for (const [, member, relations] of portableCodecs.matchAll(/^\s*\{"([\w.-]+)", "([\w.,]+)",/gm)) {
      for (const rel of relations.split(',')) codecs.set(rel, member)
    }
    for (const rel of ['theme_blobs','theme_content_objects','themes','theme_files','theme_revisions','theme_revision_files','theme_origins','theme_publication_pins','theme_exit_provenance']) codecs.set(rel, 'saved-themes.zip')
    for (const rel of ['commerce.review_records','commerce.review_moderation_receipts','commerce.review_media_uploads']) codecs.set(rel, 'reviews.zip')
    codecs.set('store_identity','manifest.json')
  }
  const problems = []
  const section = markdown.split('<!-- store-export:start -->')[1]?.split('<!-- store-export:end -->')[0] ?? ''
  for (const line of section.split('\n')) {
    if (!line.startsWith('| `')) continue
    const [name, portable, , instance] = line.split('|').slice(1).map(cell => cell.trim())
    const bare = name.slice(1, -1)
    const table = bare.includes('.') ? bare : 'public.' + bare
    const member = '`instance-' + table.replace('.', '-') + '.json`'
    if (instance === member) {
      if (!tables.delete(table)) problems.push(table + ': missing registered instance member')
      required.delete(table)
    } else if (!reasons.has(instance) && (instance !== portable || portableCodecs && instance !== "`" + codecs.get(bare) + "`")) {
      problems.push(table + ': invalid instance member')
    }
    if ((bare.endsWith('_sessions') || ['customer_signin_codes','developer_attempts','developer_grants','developer_refresh_history','oneclick_unsubscribes'].includes(bare)) && !reasons.has(instance)) {
      problems.push(table + ': source session or ephemeral credential included in instance')
    }
  }
  for (const table of [...tables, ...required]) problems.push(table + ': missing inventory decision for required instance member')
  return problems
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const markdown = readFileSync(contract, 'utf8')
  const moduleFiles = (module, files) => files.map(name => readFileSync(`services/jobs/internal/modules/${module}/${name}.go`, 'utf8')).join('\n')
  const codecs = moduleFiles('storeexit', ['bundle', 'bundle_members', 'bundle_commerce', 'bundle_discounts', 'bundle_analytics', 'bundle_redirects', 'bundle_reviews', 'bundle_translations', 'bundle_custom_data', 'bundle_themes', 'bundle_themes_restore'])
  const reviews = moduleFiles('reviews', ['exit_stage', 'exit_materialize', 'exit_prepare', 'exit_restore'])
  const queryRoot = 'services/jobs/internal/persistence/postgres'
  const themeSQL = { snapshot: readFileSync(`${queryRoot}/queries/exit_themes.sql`, 'utf8'), restore: readFileSync(`${queryRoot}/exitrestore/queries/themes.sql`, 'utf8') }
  const problems = [...checkInstance(markdown, moduleFiles('storeexit', ['instance']), codecs), ...compare(markdown, readFileSync(schema, 'utf8')), ...checkCodecs(markdown, codecs, { reviews }, themeSQL)]
  const native = codecs.match(/"native-commerce\.json", "([\w.,]+)"/)?.[1]?.split(',') ?? []
  if (!native.length) problems.push('missing native commerce registry')
  const snapshot = splitQueries(readFileSync(queryRoot + '/queries/merchant_exit.sql', 'utf8')).find(q => q.name === 'ExitNativeCommercePage')
  const restore = readFileSync(queryRoot + '/exitrestore/queries/native_commerce.sql', 'utf8')
  problems.push(...checkNativeColumns(native, readFileSync(schema, 'utf8'), snapshot?.sql ?? '', restore))
  if (problems.length) {
    console.error(problems.join('\n'))
    process.exitCode = 1
  } else console.log('check-store-export: ok')
}
