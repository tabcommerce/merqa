---
name: go-development
description: Work on Merqa Go packages, REST handlers, background workers, PostgreSQL queries and schema migrations.
---

# Place the change at its owner

Use `go.work` and the service README to find the entry point. Run Go commands
from the repository root with `GOFLAGS=-trimpath`. Keep one store per database.
Derive the instance identity from `public.store_identity`. A request can supply a
resource key, never a choice of store.

- **Transport** belongs in the service's HTTP routes. Decode and validate input,
  read authenticated identity and map typed errors to the documented response.
  For Admin and public API changes, update Huma registration and run
  `pnpm openapi:export`. Review both generated specs and the error catalog.
  Edit the Storefront contract in `packages/contracts/openapi` before implementing it.
  Run `pnpm openapi:check`.
- **Use cases** belong in the module owning the write. Let the service wire
  narrow dependencies. Pass the transaction's queries to the operations that
  must commit together. Keep SQL and transaction ownership out of handlers.
- **Shared code** belongs in `packages/go/domain` for reused business rules or
  `packages/go/platform` for infrastructure. Follow the existing service boundary
  when two modules need the same behavior. Pass context and a structured logger.
  Log operation identifiers and outcomes without customer data or secrets.

## Preserve the write contract

Compute amounts and stock decisions in Go. Check expected versions inside the
write transaction. Record the effect and its receipt together. Release database
locks and transactions before contacting object storage or providers. Reconcile
uncertain responses against the original command before retrying.

Write queries in the owning SQLc configuration's source directory. Batch related
reads and writes. Regenerate with `pnpm sqlc` and inspect the diff.

For schema changes, follow [the database guide](../../../db/README.md).
Append a consecutive migration pair, preserve frozen migrations and check
`node scripts/ci/check-migrations.mjs`. Refresh the schema from a migrated
disposable database with `pnpm db:schema`. Review role grants, table inventory,
export membership or exclusions, and restore behavior. Exercise the changed
queries under the runtime role with `packages/go/platform/pgtest`.
