---
name: verify-before-complete
description: Select and run applicable Merqa checks before reporting code or documentation changes complete, and explain gaps in evidence.
---

# Match evidence to the checkout

Read [the verification prerequisites](../../../README.md#verify-a-checkout).
Check the diff against the intended base, including staged and new files.
Use test credentials and a disposable PostgreSQL instance. Run database suites
one at a time in this checkout and clean up with `pnpm test:db down` even on failure.

1. Run the smallest reproduction and the affected suite. Check the original
   user-visible behavior after the final edit. Record the actual result.
2. Inspect applicable checks with `node scripts/ci/verify-change.mjs --base origin/main`,
   substituting the task's real base. Resolve unclassified paths. Check the
   selected commands in `packages/contracts/verification/plan-gates.json`.
3. For a public source checkout, run `pnpm verify:source` and relevant focused
   checks. This covers only a subset of Go tests. Explicitly identify any
   selected checks that require unavailable components.
4. For full verification with matching compiled components, run the selected
   gates with `node scripts/ci/verify-change.mjs --base origin/main --run`
   or the configured full verification wrapper. This includes `pnpm verify`.
   If a full run is required, a source-only pass leaves that requirement open.

Check exit status and the first actionable failure for each command. If the
candidate changed, rerun the affected checks. For UI, migrations and external
integrations, distinguish automated coverage from actual interaction, upgrade
or sandbox evidence. Report the revision or diff checked, commands, outcomes,
remaining risks and pending decisions. For a read-only review, report evidence
supporting the findings without claiming implementation or release readiness.
