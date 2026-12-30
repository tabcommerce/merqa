---
name: correct
description: Investigate repeated Merqa engineering mistakes or regressions that escaped existing checks and select a durable, proportionate prevention measure.
---

# Prevent a repeat

Use relevant feedback, commits, tests and authorized review notes. Compare
triggering conditions, expected behavior and the check that missed each case.
Distinguish a shared cause from similar symptoms or a changed requirement.
Handle a single ordinary defect with a focused regression test.

## Choose where to catch it

First determine why an existing check missed the case. Look for a shared
domain decision when entry points disagree. Consider a type or database
constraint when an invalid state can be ruled out at construction. Use a
static check for a stable cross-file rule, or a behavioral test when the
failure depends on event order, persistence or interaction with a provider.
Reserve written guidance for decisions that still require judgment.

For example, if new tables repeatedly miss the store export inventory, inspect
`scripts/ci/check-store-export.mjs`, its fixtures and its invocation in
`scripts/ci/verify.mjs`. Determine whether the check missed a schema form or
never ran before adding another rule.

## Verify the remedy

In a retrospective, recommend the narrowest effective change and explain its
cost and likely false positives. When implementation is requested, reproduce
the old failure first. For a new automated check keep a rejected example and
a neighboring valid example, then verify that the regular suite runs it.
Report the cause, enforcement point, results and any judgment still needed.
Keep sensitive incident details out of public artifacts.
