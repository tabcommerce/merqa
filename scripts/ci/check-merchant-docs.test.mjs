import assert from 'node:assert/strict'
import { test } from 'node:test'

import {
  INDEX, REQUIRED, appProblems, cdnProblems, check, custodyProblems, envNames, linkProblems, pageProblems, positioningProblems,
  privateRepoProblems, refProblems, slugs, subcommandNames,
} from './check-merchant-docs.mjs'

// A minimal merchant doc set that passes every rule. Each test breaks one thing.
const applies = (who) => `Applies to: ${who}\n`
const page = (title, who, body = '') => `# ${title}\n\n${applies(who)}\n${body}\n`
const KEYS = 'Keep `SEALING_KEY` and `PAYMENTS_SEALING_KEY` off the server, in a password manager.\n'
const CDN = 'Merqa Host serves your store through Merqa CDN by default. A self-hosted store does not need a CDN.\n'
const APPS = `Stores and apps on a private network are not supported. Events go to a public HTTPS address.
Do not poll. Do not refresh tokens to keep them alive. Call \`/identity\` at once.
After a \`401\`, stop until the owner authorizes the app again.
A second port is a weaker separation. Merqa never checks whether an app is paid for.
The owner can read everything in your fields, so keep tokens out. A \`409\` means something changed: read it again.
The store keeps your data for 30 days after an uninstall, unless the owner chooses to delete it at once.
When a buyer is erased, the store clears your fields on them. Do not write them back.
`
function fixture() {
  const docs = {}
  for (const path of REQUIRED) docs[path] = page(path, 'Both')
  const links = REQUIRED.filter((p) => p !== INDEX).map((p) => `- [${p}](${relative(INDEX, p)})`).join('\n')
  docs[INDEX] = page('Self-hosting', 'Both', `${CDN}\n${links}\n`)
  docs['docs/self-hosting/install.md'] = page('Install', 'Self-hosted', `## Keys\n\n${KEYS}\n\`\`\`sh\nmerqa-server migrate up\nmerqa-server store init --id <uuid>\nmerqa-server serve\n\`\`\`\n\n\`\`\`ini\nMERQA_STOREFRONT_HOSTS=shop.example.com\n\`\`\`\n`)
  docs['docs/self-hosting/backup-and-restore.md'] = page('Backup', 'Self-hosted', KEYS)
  docs['docs/self-hosting/upgrade.md'] = page('Upgrade', 'Self-hosted', '## Steps\n\n1. Back up the database first.\n2. Stop the store.\n\nSee [keys](backup-and-restore.md#backup).\n')
  docs['docs/self-hosting/cdn-and-caching.md'] = page('CDN', 'Both', `${CDN}\n## Your own CDN\n\nDo not cache HTML.\n`)
  docs['docs/api/external-apps.md'] = page('Apps', 'Both', APPS)
  return docs
}
function relative(from, to) {
  const a = from.split('/').slice(0, -1)
  const b = to.split('/')
  let i = 0
  while (i < a.length && a[i] === b[i]) i++
  return [...a.slice(i).map(() => '..'), ...b.slice(i)].join('/')
}
const exists = (docs) => (path) => path in docs || path === 'packages/contracts/README.md'
const registry = { top: new Set(['serve', 'migrate', 'store', 'payments', 'healthcheck']), store: new Set(['init', 'rekey', 'export', 'restore']), migrate: new Set(['up', 'roles', 'version', 'down', 'force']) }
const engine = new Set(['MERQA_STOREFRONT_HOSTS', 'MERQA_ADMIN_HOSTS', 'SEALING_KEY', 'PAYMENTS_SEALING_KEY', 'ADMIN_SETUP_TOKEN'])
const all = (docs) => check(docs, { exists: exists(docs), registry, engine })

test('the fixture passes every rule', () => {
  assert.deepEqual(all(fixture()), [])
})

test('every required merchant page exists and is reachable from the index', () => {
  const missing = fixture()
  delete missing['docs/self-hosting/troubleshooting.md']
  assert.deepEqual(pageProblems(missing), ['docs/self-hosting/troubleshooting.md is a required merchant page and is missing'])

  const unlinked = fixture()
  unlinked[INDEX] = unlinked[INDEX].replace(/^- \[docs\/guides\/connect-an-erp\.md\].*$/m, '')
  assert.deepEqual(pageProblems(unlinked), ['docs/guides/connect-an-erp.md is not reachable from docs/self-hosting/README.md'])

  // Reachable through another page counts.
  const chained = fixture()
  chained[INDEX] = chained[INDEX].replace(/^- \[docs\/guides\/connect-an-erp\.md\].*$/m, '')
  chained['docs/guides/import-from-woocommerce.md'] += '\nNext: [connect an ERP](connect-an-erp.md).\n'
  assert.deepEqual(pageProblems(chained), [])

  const noApplies = fixture()
  noApplies['docs/self-hosting/upgrade.md'] = noApplies['docs/self-hosting/upgrade.md'].replace('Applies to: Self-hosted', 'For: everyone')
  assert.deepEqual(pageProblems(noApplies), ['docs/self-hosting/upgrade.md has no "Applies to: Self-hosted | Merqa Host | Both" line'])

  // A page that is not required (an extra page in docs/self-hosting) must be reachable and carry the line too.
  const extra = fixture()
  extra['docs/self-hosting/extra.md'] = '# Extra\n'
  assert.deepEqual(pageProblems(extra), [
    'docs/self-hosting/extra.md has no "Applies to: Self-hosted | Merqa Host | Both" line',
    'docs/self-hosting/extra.md is not reachable from docs/self-hosting/README.md',
  ])
})

test('relative links and anchors in merchant docs resolve', () => {
  assert.deepEqual(slugs('# Back up\n\n## Keys and `.env`\n\n## Keys and `.env`\n\n```sh\n# not a heading\n```\n'), new Set(['back-up', 'keys-and-env', 'keys-and-env-1']))

  const broken = fixture()
  broken['docs/self-hosting/upgrade.md'] += '\n[gone](missing.md) and [anchor](backup-and-restore.md#nowhere) and [here](#steps) and [bad](#nope).\n'
  broken['docs/self-hosting/upgrade.md'] += '[contracts](../../packages/contracts/README.md) [web](https://example.com/x) [mail](mailto:a@b.c)\n'
  assert.deepEqual(linkProblems(broken, exists(broken)), [
    'docs/self-hosting/upgrade.md links to missing file docs/self-hosting/missing.md',
    'docs/self-hosting/upgrade.md links to missing anchor docs/self-hosting/backup-and-restore.md#nowhere',
    'docs/self-hosting/upgrade.md links to missing anchor docs/self-hosting/upgrade.md#nope',
  ])
})

test('install, backup and upgrade pages keep the key custody and backup-first steps', () => {
  const noPayments = fixture()
  noPayments['docs/self-hosting/install.md'] = noPayments['docs/self-hosting/install.md'].replace(' and `PAYMENTS_SEALING_KEY`', '')
  assert.deepEqual(custodyProblems(noPayments), ['docs/self-hosting/install.md does not tell the owner to keep PAYMENTS_SEALING_KEY off the server'])

  const onServer = fixture()
  onServer['docs/self-hosting/backup-and-restore.md'] = onServer['docs/self-hosting/backup-and-restore.md'].replace('off the server', 'in the .env file')
  assert.deepEqual(custodyProblems(onServer), [
    'docs/self-hosting/backup-and-restore.md does not tell the owner to keep SEALING_KEY off the server',
    'docs/self-hosting/backup-and-restore.md does not tell the owner to keep PAYMENTS_SEALING_KEY off the server',
  ])

  const stopFirst = fixture()
  stopFirst['docs/self-hosting/upgrade.md'] = stopFirst['docs/self-hosting/upgrade.md'].replace('1. Back up the database first.\n2. Stop the store.', '1. Stop the store.\n2. Back up the database.')
  assert.deepEqual(custodyProblems(stopFirst), ['docs/self-hosting/upgrade.md: the first step is not a backup'])
})

test('documented merqa-server subcommands exist in the binary', () => {
  const docs = fixture()
  docs['docs/self-hosting/move-your-store.md'] += '\n```sh\nmerqa-server store open\nmerqa-server stor export --out x.zip\nmerqa-server migrate up\n```\n\nRun `merqa-server store import --in x.zip`. The `merqa-server` binary is one file.\n'
  assert.deepEqual(refProblems(docs, registry, engine), [
    'docs/self-hosting/move-your-store.md: `merqa-server store open` is not a registered subcommand',
    'docs/self-hosting/move-your-store.md: `merqa-server stor` is not a registered subcommand',
    'docs/self-hosting/move-your-store.md: `merqa-server store import` is not a registered subcommand',
  ])

  // Down and force migrations exist but are not taught: they lose or hide data on a live store.
  const down = fixture()
  down['docs/self-hosting/upgrade.md'] += '\n```sh\nmerqa-server migrate down 1\n```\n'
  assert.deepEqual(refProblems(down, registry, engine), ['docs/self-hosting/upgrade.md: `merqa-server migrate down` is not taught to merchants (restore the backup instead)'])

  assert.deepEqual(subcommandNames({
    'services/server/cmd/merqa-server/main.go': 'if len(os.Args) > 1 && os.Args[1] == "store" {',
    'services/server/cmd/merqa-server/store.go': 'commands := map[string]storeCommand{"init": configureStore, "rekey": rekeyStore}',
    'services/server/cmd/merqa-server/store_archive.go': 'commands["export"] = archiveCommand("out", storearchive.Export)\n\tcommands["restore"] = x',
    'services/server/internal/bootstrap/app.go': 'case "payments":\n\t\tcase "migrate":\n\t\tcase "serve":\n\tif len(args) > 0 && args[0] == "healthcheck" {',
    'services/db-migrator/internal/bootstrap/run.go': 'const usage = "usage: db-migrator up | roles | down <n> | force <version> | version"',
  }), registry)
})

test('documented environment variables are read by the engine', () => {
  const docs = fixture()
  docs['docs/self-hosting/configuration.md'] += '\n```ini\nMERQA_STORFRONT_HOSTS=shop.example.com\nSEALING_KEY=...\n# A comment about OLD_NAME=1\n```\n\n```sh\nSTORE_ID=$(uuidgen)\n```\n\nSet `MERQA_ADMIN_HOST` and `ADMIN_SETUP_TOKEN`. Your shell may `export MERQA_API_TOKEN=...` and use `$MERQA_ORIGIN`.\n'
  assert.deepEqual(refProblems(docs, registry, engine), [
    'docs/self-hosting/configuration.md: MERQA_STORFRONT_HOSTS is not read by the engine',
    'docs/self-hosting/configuration.md: MERQA_ADMIN_HOST is not read by the engine',
  ])

  assert.deepEqual(envNames({
    'packages/go/platform/config/env.go': 'v := os.Getenv("APP_ENV")\n',
    'services/api/internal/svc/config.go': 'x := platformconfig.String("PREVIEW_ORIGIN", "")\nrequired := map[string]*string{\n\t\t"ASSETS_DIR": &cfg.AssetsDir,\n',
    'services/server/internal/bootstrap/hosts.go': 'stores, err := hostList("MERQA_STOREFRONT_HOSTS", storeDefault)\n',
    'services/api/internal/svc/config_test.go': 't.Setenv("ONLY_IN_TESTS", "1")\n',
    'apps/merqa-migrator/merqa-migrator.php': "defined('MERQA_MIGRATOR_PUBLIC_KEY')\n",
    'packaging/compose/compose.yaml': '      POSTGRES_DSN: postgres://mq_runtime:${RUNTIME_PASSWORD:?}@postgres/merqa\n',
  }), new Set(['APP_ENV', 'PREVIEW_ORIGIN', 'ASSETS_DIR', 'MERQA_STOREFRONT_HOSTS', 'MERQA_MIGRATOR_PUBLIC_KEY', 'POSTGRES_DSN', 'RUNTIME_PASSWORD']))
})

test('merchant docs do not address agencies or gate markets and languages', () => {
  const docs = fixture()
  docs['docs/self-hosting/README.md'] += '\nAgencies can manage multiple stores from one dashboard. White-label it for your client stores.\n'
  docs['docs/self-hosting/merqa-host-and-self-hosting.md'] += '\nMarkets and translations are only available on Merqa Host. Multi-currency requires a paid plan.\n'
  docs['docs/self-hosting/install.md'] += '\nMarkets, languages and currencies work the same everywhere; no plan or edition turns them on or off.\n'
  assert.deepEqual(positioningProblems(docs), [
    'docs/self-hosting/README.md addresses agencies or several stores: "Agencies"',
    'docs/self-hosting/README.md addresses agencies or several stores: "manage multiple stores"',
    'docs/self-hosting/README.md addresses agencies or several stores: "White-label"',
    'docs/self-hosting/README.md addresses agencies or several stores: "client stores"',
    'docs/self-hosting/merqa-host-and-self-hosting.md gates Markets, languages or currencies: "Markets and translations are only available on Merqa Host."',
    'docs/self-hosting/merqa-host-and-self-hosting.md gates Markets, languages or currencies: "Multi-currency requires a paid plan."',
  ])
})

test('merchant docs do not link to the private host repository', () => {
  const docs = fixture()
  docs['docs/self-hosting/merqa-host-and-self-hosting.md'] += '\nSee [the runbook](https://github.com/example/merqa-host/blob/main/runbook.md) and `merqa-host/ops`.\n'
  assert.deepEqual(privateRepoProblems(docs), [
    'docs/self-hosting/merqa-host-and-self-hosting.md names the private Host repository: "example/merqa-host"',
    'docs/self-hosting/merqa-host-and-self-hosting.md names the private Host repository: "merqa-host/"',
  ])
})

test('merqa cdn is the host default and self-hosting works without a cdn', () => {
  const noDefault = fixture()
  noDefault[INDEX] = noDefault[INDEX].replace('Merqa Host serves your store through Merqa CDN by default. ', '')
  assert.deepEqual(cdnProblems(noDefault), ['docs/self-hosting/README.md does not say that Merqa Host uses Merqa CDN by default'])

  const needsCdn = fixture()
  needsCdn['docs/self-hosting/cdn-and-caching.md'] = needsCdn['docs/self-hosting/cdn-and-caching.md'].replace('A self-hosted store does not need a CDN.', 'Self-hosted stores should add a CDN.')
  assert.deepEqual(cdnProblems(needsCdn), ['docs/self-hosting/cdn-and-caching.md does not say that a self-hosted store works without a CDN'])

  const cachesHtml = fixture()
  cachesHtml['docs/self-hosting/cdn-and-caching.md'] = cachesHtml['docs/self-hosting/cdn-and-caching.md'].replace('Do not cache HTML.', 'Cache everything for an hour.')
  assert.deepEqual(cdnProblems(cachesHtml), ['docs/self-hosting/cdn-and-caching.md does not tell an owner with their own CDN to leave HTML uncached'])
})

test('external apps guide states its limits', () => {
  const path = 'docs/api/external-apps.md'
  const broken = (from, to) => {
    const docs = fixture()
    assert.ok(docs[path].includes(from), from)
    docs[path] = docs[path].replace(from, to)
    return appProblems(docs)
  }
  assert.deepEqual(appProblems(fixture()), [])
  assert.deepEqual(broken('are not supported', 'work too'), [`${path} does not say that stores and apps on a private network are not supported`])
  assert.deepEqual(broken('a public HTTPS address', 'any address'), [`${path} does not say that events are delivered to public addresses only`])
  assert.deepEqual(broken('Do not poll.', 'Poll every minute.'), [`${path} does not say not to poll`])
  assert.deepEqual(broken('Do not refresh tokens to keep them alive.', 'Refresh every hour.'), [`${path} does not say not to refresh tokens to keep them alive`])
  assert.deepEqual(broken('Call `/identity` at once.', ''), [`${path} does not say to call /identity as soon as the tokens arrive`])
  assert.deepEqual(broken('stop until the owner authorizes the app again', 'try again'), [`${path} does not say to stop on a 401 until the owner authorizes the app again`])
  assert.deepEqual(broken('is a weaker separation', 'is fine'), [`${path} does not say that a second port separates the Admin less than its own domain`])
  assert.deepEqual(broken('never checks whether an app is paid for', 'bills for apps'), [`${path} does not say that Merqa does not check whether an app is paid for`])
  assert.deepEqual(broken('can read everything in your fields, so keep tokens out', 'cannot see your fields'), [`${path} does not say that the store owner can read what an app stores in the store`])
  assert.deepEqual(broken('read it again', 'send it once more'), [`${path} does not say to read again and decide again after a 409`])
  assert.deepEqual(broken('for 30 days', 'for good'), [`${path} does not say that the data of an uninstalled app is kept for 30 days at most, or deleted at once`])
  assert.deepEqual(broken('Do not write them back.', ''), [`${path} does not say that a privacy erasure clears the app's fields, and not to write them back`])
})
