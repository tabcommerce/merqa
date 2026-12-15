# @project-w/errors

One error catalog for every surface (plan `docs/plan/2026-12-01-unified-error-system.md`, standard
`docs/design/ux-standard.md` errors section).

- `normalizeError(error)` reads any failure (Admin `ApiError`, app `Problem`, customer-account `ApiError`, a raw
  body via `normalizeBody`, a fetch `TypeError`) into one shape.
- `classify(n, { write, idempotent })`: exact code → code family → HTTP status → default. Classes:
  `field` (E1), `refused`/`permission` (E2), `failed`/`rate_limited` (E3), `unconfirmed` (E4), `conflict` (E5),
  `blocked`/`plan` (E6), `missing` (E7), plus `session` and `aborted`.
- `describeError(error, { subject, verb, write, fieldMap, labels, known })` words it with `t()`: title, body,
  Woo `quote`, `actions` (Try again, Check now, Get latest, Go to WooCommerce connection, View plans, Sign in),
  `fieldErrors`/`unmatched` from 422 details, and `details` for the Admin/Ops "Details for support" line.
  `errorText()` is the one-line form.
- `@project-w/errors/core` has no interface text: checkout and the customer account map classes to their own
  shopper string tables.

Server messages are never shown as a title or body. `check-i18n` scans `src/` as part of the Admin and each
app surface, so every catalog carries these strings. `src/coverage.test.ts` checks every code in
`packages/contracts/errors/codes.json` resolves to a class by code or family.
