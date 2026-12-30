---
name: write-plan
description: Plan a multi-step Merqa change, cross-service handoff or migration with explicit scope, observable acceptance cases and a verification path.
---

# Plan around an observable store outcome

Start with what a shopper, merchant or integration will see. Name the baseline
revision, affected contracts, owned paths and exclusions. Use the requested
destination for the plan. When none is specified, present it in the conversation.
Keep operational details and internal planning records outside public source.

1. Trace the resource from entry to durable state. Include other writers,
   consumers, worker retries and manual recovery where they affect the outcome.
   Identify the owner of shared migrations, generated files and registration.
2. Pair each invariant with a named acceptance case. Specify the fixture, action,
   observable result, test location and command. Include the smallest counterexample
   that would invalidate a proposed design. For a retryable operation list each
   nonterminal state, who resumes it, the durable evidence it reads and its exits.
3. Sequence the work in independently checkable changes. Put contract decisions
   and a failing end-to-end example before new behavior. Identify dependencies,
   upgrade and recovery steps, remaining risks and decisions that require approval.
4. Compare expected checks with [the verification registry](../../../packages/contracts/verification/README.md)
   once the diff exists. Revisit the scope if actual consumers differ. Keep
   code completion, test evidence and outstanding acceptance decisions separate.

If a task already uses a machine-readable plan contract, preserve its format.
Bind each case to a real test and a check that executes it. Record the source
revision and evidence for the final reviewed diff. A changed implementation or
unresolved acceptance case requires another review before closing the plan.
