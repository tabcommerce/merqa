---
name: interrogate
description: Cross-check a high-impact Merqa change or disputed design involving orders, payments, stock or migration against its intended effects and recovery paths.
---

# Review a candidate from two directions

Record the intended outcome, base, candidate and relevant local edits. Use the
same scope for each pass. Keep review-only tasks read-only.

1. **Work backward from the store.** Derive expected outcomes from the contract
   without relying on the proposed implementation. For a partial refund followed
   by a duplicate receipt, predict the order state, ledger entries and remaining
   refundable amount.
2. **Work forward from execution.** Trace the actual checks, durable writes,
   external calls and recovery steps. Interrupt the sequence at a commit
   boundary or replay it with stale state. For migrations, reconcile records
   and permissions before export and after restore.

Use two passes in the current session by default. If independent reviewers are
explicitly authorized and available, give them the same revision, scope and
question without suggesting a verdict. Preserve data access limits. Disclose
whether the review was independent.

## Resolve disagreements

For each material concern, identify the smallest triggering case, expected
result, observed result and code location. Check the side effects of proposed
reproductions before running them in isolation. Compare with the base to
distinguish a regression from an existing problem. Resolve disagreement
through evidence and group findings by root cause.

Lead with verified problems, impact and reproduction steps. List credible
unresolved risks separately with the missing evidence and consequences for
acceptance. Mark model-only results as such. Recheck the relevant paths after
a fix. A clean review covers only the paths examined.
