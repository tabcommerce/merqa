// Applies db/migrations to the development database (POSTGRES_DSN) and the
// test database (PROJECTW_TEST_DSN, else the worktree's embedded server;
// scripts/db/postgres.mjs, pnpm test:db): pnpm db:migrate.
// The demo server's database (projectw_edge) migrates with releases only
// (docs/ops/live-environment.md).
import { spawnSync } from 'node:child_process'

import { database, dsn, testDatabase } from './postgres.mjs'

// The test database is this worktree's embedded server (pnpm test:db) unless
// PROJECTW_TEST_DSN names another one.
const targets = [[database, 'POSTGRES_DSN'], ...(process.env.PROJECTW_TEST_DSN ? [[testDatabase, 'PROJECTW_TEST_DSN']] : [])]
for (const [label, key] of targets) {
  console.log(`migrating ${label}`)
  const result = spawnSync('go', ['run', './cmd', 'up'], { cwd: 'services/db-migrator', env: { ...process.env, POSTGRES_DSN: dsn(key) }, stdio: 'inherit' })
  if (result.status !== 0) process.exit(result.status ?? 1)
}
if (!process.env.PROJECTW_TEST_DSN) {
  console.log(`migrating ${testDatabase} (embedded, pnpm test:db)`)
  const result = spawnSync('go', ['run', './services/db-migrator/cmd/testdb', 'up'], { stdio: 'inherit' })
  if (result.status !== 0) process.exit(result.status ?? 1)
}
