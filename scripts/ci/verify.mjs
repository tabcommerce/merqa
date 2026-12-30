// Both verification modes check the contributor workflow from this checkout.
import { execFileSync, spawn } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { createInterface } from 'node:readline'
import { once } from 'node:events'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const sourceOnly = process.argv[2] === '--source-only'
if (process.argv.length > (sourceOnly ? 3 : 2)) throw new Error('usage: verify.mjs [--source-only]')

const run = (tool, ...args) => {
  console.log('$', tool, ...args)
  execFileSync(tool, args, { stdio: 'inherit' })
}
process.env.GOFLAGS ||= '-trimpath'
const modules = [...readFileSync('go.work', 'utf8').matchAll(/^\s+(\.\/\S+)$/gm)].map(m => m[1] + '/...')
if (!modules.length) throw new Error('empty Go workspace')
const temp = mkdtempSync(join(tmpdir(), 'merqa-public-'))
try {
  run('go', 'build', '-trimpath', '-buildvcs=false', '-o', join(temp, 'merqa-server'), './services/server/cmd/merqa-server')
} finally {
  rmSync(temp, { recursive: true, force: true })
}
for (const name of ['workflow-files', 'public-docs', 'doc-tables',
  'licenses', 'no-engine', 'no-woo-runtime', 'no-functions', 'no-app-platform',
  'go-sql', 'store-scope', 'store-export', 'go-modules', 'merchant-docs', 'i18n', 'error-ui']) {
  run('node', 'scripts/ci/check-' + name + '.mjs')
}
run('node', '--test', 'packaging/fetch-artifacts.test.mjs', 'packaging/preview.test.mjs',
  'scripts/ci/check-packaging.test.mjs', 'scripts/ci/check-licenses.test.mjs',
  'scripts/ci/check-public-docs.test.mjs', 'scripts/ci/check-skills.test.mjs', 'scripts/ci/check-doc-pools.test.mjs',
  'scripts/ci/check-doc-tables.test.mjs', 'scripts/ci/check-merchant-docs.test.mjs', 'scripts/openapi/check-refs.test.mjs')
run('node', '--test', 'scripts/ci/commerce-boundaries.test.mjs')
run('node', 'scripts/ci/commerce-boundaries.mjs')
run('pnpm', 'openapi:check')
run('pnpm', '-r', 'test')
run('go', 'vet', ...modules)
if (!process.env.PROJECTW_TEST_DSN) {
  console.log('$ starting the isolated PostgreSQL test database')
  process.env.PROJECTW_TEST_DSN = execFileSync('go', ['run', './services/db-migrator/cmd/testdb', 'up'], {
    encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'],
  }).trim().split('\n').pop()
}
// These suites run without downloading or executing the proprietary renderer.
// The full check always runs the entire workspace and fails on missing artifacts.
const critical = {
  'platform/exportzip': ['VerifyPagedArchive', 'PageBoundariesAndClosure', 'HistoricalArchiveVerification', 'ExportRootLimits'],
  'platform/supportfiles': ['InterruptedAttachmentPublication', 'CrashedAttachmentCleanup'],
  'platform/wake': ['IdleStoreIssuesOnlySafetySweeps'],
  'jobs/internal/modules/paymentoutbox': ['AbandonUnattemptedProviderOrders', 'CheckoutExpiryBoundary',
    'ReconcileRestockWithoutRefundReplay', 'LockedInventoryDefersConfirmedRefundUntilUnlock', 'RuntimeRestockAfterLostHint', 'RestockPastContendedBalances', 'JobEventsRequireCurrentChange'],
  'jobs/internal/modules/schedule': ['DurableDeadlinesWhileMaintenanceIsBusy', 'IdleRuntimeProcessesExternalRiverInsert',
    'DirectDeadlineSources', 'OneClickRepublishesAfterIdleFailure', 'DirectDeadlineBackoffSurvivesHints', 'DirectDeadlineTurnsDuringLongArchive', 'SplitWorkerWakesOwnerRequests'],
  'jobs/internal/modules/storeexit': ['StdoutCarriesOnlyZipAndManifestIsComplete', 'ExportRestoreExportIsStable',
    'OwnerArchiveRequestPublishesRestorableGeneration', 'ArchiveRefusesIncompleteMedia', 'ArchiveRequiresEveryReceipt', 'ArchiveRetryKeepsFormat', 'ArchiveBoundsRemoteReads', 'PortableOwnerRestoreCLI',
    'RetryInstallingSupportAttachment',
    'ExpiredArchiveLeaseIsRebuiltAndFenced', 'ExpiredArchiveExhaustsBudget', 'ErasureWithdrawsGeneratedAndRestartsBuildingArchives',
    'ArchiveCleanupKeepsReceiptsUntilDeletionIsConfirmed', 'FailedArchiveBuildsBackOffThenEndTheRequest'],
  'jobs/internal/bootstrap': ['ScheduledExitArchiveAndErasureUsePrivateBucket'],
  'jobs/internal/persistence/postgres': ['JobsRoleRunsEveryQueryAndNothingElse'],
  'jobs/storearchive': ['IndexedStoreArchiveLargeLibrary'],
  'api/internal/modules/media': ['DurableObjectCleanup', 'CleanupRetryExhaustion', 'CleanupWakesAtPersistedDeadline', 'LibraryCleanupWakesAfterOwnerRetry'],
  'api/internal/modules/orders': ['CompetingRefundRestockDecisions', 'ResolveRefundRestockAfterWarehouseRepair', 'WriteOffRefundRestockWithoutInventingStock'],
  'api/internal/http/routes/stores': ['OwnerExitArchiveRequestStatusAndDownload', 'LegacyArchiveCannotReuseMissingMedia', 'LegacyArchiveNeedsCompatibleReader'],
  'api/internal/http/routes/publicapi': ['MCPChallenge', 'MCPScopeLifecycle'],
  'storefront/internal/modules/cart': ['ManualOrderCardPayment', 'CompanyCardInstalments'],
  'server/cmd/merqa-server': ['MigrateExportRestoreNeedNoClosedComponents', 'StoreArchiveRoundTrip',
    'RestoreOpenWithSealedConnectionsAndReceipts', 'ArchiveCheckIsDisposable', 'MoveArchiveChallenge'],
  'server/internal/bootstrap': ['InstalledAppAddsNoIdleQueries'],
  'db-migrator/internal/bootstrap': ['DurableWorkMigrationRoundTrip'],
}
const required = new Set(Object.entries(critical).flatMap(([pkg, tests]) => tests.map(name => 'tabcommerce.io/' + pkg + '#Test' + name)))
const missing = new Set(required)
const skipped = new Set()

// Check actual package-qualified completions. A matching parent cannot hide
// a skipped subtest. Keep output bounded to the last lines per failing package.
async function goTests(args) {
  const command = ['test', '-json', '-p', process.env.PW_VERIFY_GO_P || '4', ...args]
  console.log('$ go', ...command)
  const child = spawn('go', command, { stdio: ['ignore', 'pipe', 'inherit'] })
  const exit = once(child, 'close')
  const recent = new Map()
  for await (const line of createInterface({ input: child.stdout })) {
    const event = JSON.parse(line)
    const pkg = event.Package || event.ImportPath
    if (event.Output) recent.set(pkg, ((recent.get(pkg) || '') + event.Output).slice(-16384))
    if (event.Test) {
      const key = pkg + '#' + event.Test.split('/')[0]
      if (event.Action === 'skip' && required.has(key)) skipped.add(pkg + '#' + event.Test)
      if (event.Action === 'pass' && missing.delete(pkg + '#' + event.Test)) console.log('PASS', pkg, event.Test)
    } else if (event.Action === 'fail' || event.Action === 'build-fail') {
      console.error(recent.get(pkg) || line)
    } else if (event.Action === 'pass' || event.Action === 'skip') {
      console.log(event.Output || event.Action, pkg, event.Elapsed)
      recent.delete(pkg)
    }
  }
  if ((await exit)[0] !== 0) throw new Error('Go test suite failed')
}

if (sourceOnly) {
  const suites = ['jobs/internal/modules/paymentoutbox', 'jobs/internal/modules/schedule', 'jobs/internal/modules/storeexit']
  await goTests(['-count=1', './packages/go/domain/commerce/...', './packages/go/offline/cel/...', './packages/go/platform/...',
    ...suites.map(pkg => './services/' + pkg)])
  const selected = Object.keys(critical).filter(pkg => !pkg.startsWith('platform/') && !suites.includes(pkg))
  const names = selected.flatMap(pkg => critical[pkg])
  await goTests(['-count=1', '-run', '^Test(' + names.join('|') + ')$', ...selected.map(pkg => './services/' + pkg)])
} else {
  await goTests(modules)
}
if (missing.size || skipped.size) throw new Error('Missing or skipped regressions: ' + [...new Set([...missing, ...skipped])].join(', '))
