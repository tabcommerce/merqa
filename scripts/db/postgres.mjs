// Development and test databases: each from its own environment variable,
// POSTGRES_DSN (development, projectw) and PROJECTW_TEST_DSN (tests,
// projectw_test), defaulting to the local shared PostgreSQL 18 (pg18 on
// 127.0.0.1:5432, AGENTS.md). Client tools (psql, pg_dump) run from PATH and
// must match the server's major version.
import { execFileSync } from 'node:child_process'

export const database = 'projectw'
export const testDatabase = 'projectw_test'

const defaults = {
  POSTGRES_DSN: `postgres://postgres:postgres@127.0.0.1:5432/${database}?sslmode=disable`,
  PROJECTW_TEST_DSN: `postgres://postgres:postgres@127.0.0.1:5432/${testDatabase}?sslmode=disable`,
}

// A database's connection string: its environment variable, else the local default.
export function dsn(key) {
  return process.env[key] || defaults[key]
}

// Runs a PostgreSQL client tool against the test database's server (the
// development database lives on the same one); args name the database (-d).
export function pg(tool, args, options = {}) {
  const url = new URL(dsn('PROJECTW_TEST_DSN'))
  const env = {
    ...process.env,
    PGHOST: url.hostname,
    PGPORT: url.port || '5432',
    PGUSER: decodeURIComponent(url.username),
    PGPASSWORD: decodeURIComponent(url.password),
    // UTC, so timestamp defaults print the same as on any other server.
    PGTZ: 'UTC',
  }
  return execFileSync(tool, args, { encoding: 'utf8', maxBuffer: 64 << 20, env, ...options })
}
