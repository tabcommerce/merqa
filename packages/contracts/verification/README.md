# Verification

Use [the checkout instructions](../../../README.md#verify-a-checkout) for prerequisites.
`pnpm verify:source` runs public CI. `pnpm verify` includes the complete Go workspace
and requires matching compiled components. Use a disposable database.

[plan-gates.json](plan-gates.json) maps changed paths to classes and checks.
From the repository root, run `node scripts/ci/verify-change.mjs --base origin/main`
to inspect the selection. Add `--run` to execute it. Unmatched files fail selection.
Register new paths with their applicable checks. Keep gate commands and evidence
paths in sync and run `node --test scripts/ci/plan-harness.test.mjs` after changes.

Both verification modes check English documentation, the architecture inventory
against the schema and the documented connection defaults against the services.
See [contributing](../../../CONTRIBUTING.md) for documentation conventions.

Public CI runs the payment outbox, periodic scheduling and portable export
packages. The source check also selects individual service tests that use
synthetic stores without a renderer, including the 20,000-object restore.
Both modes inspect Go test events and reject missing or skipped critical
cases, including skipped children. The Python wrapper exercises the native
management commands with local test doubles. It does not test a real host
reboot or an upgrade from a released installation.
