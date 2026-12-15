import assert from 'node:assert/strict'
import test from 'node:test'
import { problems } from './check-no-app-platform.mjs'

test('rejects an app platform table, package or route', () => {
  for (const [file, contents] of [
    ['db/schema.sql', 'CREATE TABLE commerce.app_data_rows ('],
    ['db/schema.sql', 'CREATE TABLE public.app_grants ('],
    ['go.work', '\t./apps/reviews'],
    ['pnpm-workspace.yaml', "  - 'apps/forms/web'"],
    ['services/api/internal/http/routes/example.go', 'r.Get("/api/v1/apps/installed", list)'],
    ['apps/shippo/go.mod', ''],
    ['services/api/internal/modules/apps/apps.go', ''],
    ['services/api/internal/http/routes/example.go', 'r.Route("/api/apps/v1", register)'],
  ]) assert.ok(problems(file, contents).length, file)
})

test('allows the integration tables', () => {
  for (const table of ['application_installations', 'app_event_deliveries', 'integration_tokens', 'extension_usage'])
    assert.deepEqual(problems('db/schema.sql', `CREATE TABLE public.${table} (`), [])
})

// external-apps.md reserves these names for the external apps lane (approved, not scheduled). They
// must pass unchanged, and their near neighbours from the removed platform must keep failing.
test('the names reserved for external apps are not the removed platform', () => {
  for (const [file, contents] of [
    ['db/schema.sql', 'CREATE TABLE public.external_apps ('],
    ['db/migrations/000012_external_apps.up.sql', 'CREATE TABLE external_app_codes ('],
    ['services/api/internal/http/routes/externalapps/handler.go', 'Path: "/api/v1/external-apps/{id}/uninstall"'],
    ['services/api/internal/http/routes/oauth/token.go', 'mux.Handle("/api/oauth/token", token)'],
    ['services/api/internal/modules/externalapps/service.go', ''],
    ['packages/go/platform/externalapp/manifest.go', ''],
    ['packages/web/checkout/src/external-apps/index.tsx', ''],
  ]) assert.deepEqual(problems(file, contents), [], file)
  for (const [file, contents] of [
    ['db/migrations/000012_external_apps.up.sql', 'CREATE TABLE app_installations ('],
    ['db/schema.sql', 'CREATE TABLE public.app_authorization_codes ('],
    ['services/api/internal/http/routes/externalapps/handler.go', 'Path: "/api/v1/apps/{id}"'],
    ['packages/go/platform/appmanifest/manifest.go', ''],
    ['services/jobs/internal/modules/apps/apps.go', ''],
  ]) assert.ok(problems(file, contents).length, file)
})
