# Database migrator

The migrator applies [versioned SQL](../../db/migrations/) to `POSTGRES_DSN`
with golang-migrate and pgx v5. From this directory, `go run ./cmd version`
reports the schema version and `go run ./cmd up` applies pending changes.
`MIGRATIONS_DIR` defaults to `../../db/migrations`.

Before rollback use `go run ./cmd check-down 1` to inspect one step without
writing. Each migration needs a reviewed entry in `internal/bootstrap/reversibility.json`.
See the [database guide](../../db/README.md) for `down` and its risks.
Published migration checksums live in `db/migrations.sum`.

`MIGRATE_LOCK_TIMEOUT` defaults to 10s unless the DSN specifies `lock_timeout`.
Concurrent index builds can also time out waiting for older transactions.
Keep each concurrent statement in a separate file to avoid implicit transactions.
After a failed migration on an unmanaged database, inspect and repair the schema,
including any invalid indexes. Only then use `force` with the version that matches
the repaired schema and retry `up`.

## Service roles

`DB_ROLES=storefront=pw_storefront,api=pw_api,jobs=pw_jobs` maps grant files to
existing non-owner login roles. Invalid syntax fails before migration. Unset
`DB_ROLES` leaves grants alone. Privileged roles, members of other roles and
owners of database objects are ineligible.

After application, event and River tables exist, `up` revokes previous table,
view and sequence privileges and applies [role SQL](../../db/roles/) transactionally
per role. Include column, sequence and trigger dependencies with new tables.
`roles` reapplies grants independently. `ROLES_DIR` defaults to the sibling
of the migrations directory. This step also removes invalid `_ccnew` indexes
left by interrupted concurrent rebuilds when no reindex is in progress.

## Disposable test database

From the repository root use `pnpm test:db up`, `pnpm test:db status` and
`pnpm test:db down`. Each checkout gets a loopback PostgreSQL 18 instance
under `tmp/pgtest`. Its DSN and log are in `dsn` and `postgres.log` there.
The test server disables durability features. Use it only for disposable data.

Stopping keeps the data directory. Startup rebuilds `projectw_test` when the
schema version or migration digest differs or the database is dirty.
An explicit `PROJECTW_TEST_DSN` is managed separately. When invoked as root the
helper drops privileges. The working directory must be traversable and migration
files readable by the unprivileged owner.
