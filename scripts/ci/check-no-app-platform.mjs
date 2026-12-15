// The standalone engine supports owner credentials and custom webhooks. Reject
// the former marketplace in the schema, source tree, workspace and API routes.
//
// External apps (packages/contracts/external-apps.md: approved 2026-12-11, not
// implemented, not scheduled) are a different thing and need no exception
// here. They run outside the store; the engine keeps an installation record
// and tokens. Their reserved names were chosen not to collide with anything
// below: tables external_apps and external_app_codes, the Admin route
// /api/v1/external-apps, the token routes /api/oauth/*, and the Go packages
// modules/externalapps and platform/externalapp. What this gate rejects stays
// rejected when that lane starts: app_* tables, /api/apps and /api/v1/apps,
// modules/apps, platform/app*, the first-party app processes. Do not loosen a
// pattern to let an app feature in; give it a name that is not the removed
// platform's.
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const removedTree = /^(?:apps\/(?:forms|klaviyo|migration|reviews|shippo)|services\/discount-app|services\/(?:api|jobs)\/internal\/modules\/apps|services\/api\/internal\/http\/routes\/apps|services\/cli\/internal\/modules\/(?:appext|apprelease)|packages\/go\/(?:platform\/app[a-z]*|domain\/appcollections)|packages\/web\/app-ui)\//
const removedTable = /\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:\w+\.)?(apps|app_(?:publishers|releases|installations|grants|pins|deploy_devices|authorization_codes|refresh_history|theme_extension_blobs|data_\w+)|form_(?:intake_budgets|mailbox_codes))\b/ig
const workspaceMember = /(?:^|\s)\.\/(?:apps\/(?:forms|reviews|klaviyo|migration|shippo)|services\/discount-app)(?:\s|$)/m
const webMember = /^\s*-\s*['"]?(?:apps\/(?:forms|klaviyo|migration|reviews|shippo)(?:\/(?:web|\*))?|packages\/web\/app-ui)['"]?\s*$/m
const route = /["`](?:\/api\/apps(?:\/|["`])|\/api\/(?:admin\/)?v1\/(?:apps|app-publishers)(?:\/|["`]))/

export function problems(path, contents) {
  if (removedTree.test(path)) return [`${path}: removed App platform directory`]
  if ((path === 'go.work' && workspaceMember.test(contents)) || (path === 'pnpm-workspace.yaml' && webMember.test(contents))) return [`${path}: removed App workspace member`]
  if (path === 'db/schema.sql' || /^db\/migrations\/.*\.up\.sql$/.test(path))
    return [...contents.matchAll(removedTable)].map(match => `${path}: removed table ${match[1]}`)
  if (/^services\/api\/internal\/http\/routes\/.*\.go$/.test(path) && !path.endsWith('_test.go') && route.test(contents))
    return [`${path}: removed App route`]
  return []
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const paths = execFileSync('git', ['ls-files', '-co', '--exclude-standard', '-z'], {encoding: 'utf8', maxBuffer: 32 << 20}).split('\0').filter(Boolean)
  const errors = []
  for (const path of paths) {
    if (!existsSync(path)) continue
    const inspect = path === 'go.work' || path === 'pnpm-workspace.yaml' || path === 'db/schema.sql' || /^db\/migrations\/.*\.up\.sql$|^services\/api\/internal\/http\/routes\/.*\.go$/.test(path)
    errors.push(...problems(path, inspect ? readFileSync(path, 'utf8') : ''))
  }
  for (const error of errors) console.error(error)
  if (errors.length) process.exitCode = 1
}
