---
name: blast-radius
description: Trace indirect effects of Merqa contract, persistence or cross-module changes, especially when a small diff changes what downstream consumers observe.
---

# Find the assumption that protects a store

Start with the baseline, the candidate including local edits and the observable
difference. State one condition that must hold for the change to be safe. Choose
an input or event order that would expose the costliest mistake.

1. Follow the value from input to stored state and from stored state back to
   each affected consumer. Look past symbol references to wire names, omitted
   values, SQL defaults, existing rows, worker retries and export or restore.
   Identify callers that bypass the main entry point.
2. Check the versions of the contracts and consumers actually available. Mark
   any untested consumer explicitly. Path-based verification selects suites.
   It cannot establish what a downstream caller does with the value.
3. Run the narrowest real check that distinguishes the assumption from its
   counterexample. Vary one condition and compare outcomes. For a fix, observe
   the original failure and rerun against the candidate. Check final state,
   including side effects outside the edited module.

For example, after a primary market changes currency, try removing an old
catalog through both the company and catalog routes. Check that adding it back
is rejected and inspect the resulting quote if another incompatible assignment
remains. See [catalog pricing](../../../packages/contracts/catalog-pricing.md).

Report the path from entry point to store impact, decisive evidence and its
limits. Separate reproduced effects, cases ruled out under stated conditions
and the next check needed for any unresolved risk.
