---
name: test-driven-development
description: Add or change Merqa behavior, reproduce a defect, or protect an existing contract during a refactor.
---

# Exercise the failing behavior

Pick one outcome and the smallest test that can observe it. For a change spanning
services, establish a failing acceptance case at the outer boundary first.
For a bug, reproduce the reported path using synthetic store data.

1. Run the focused test before changing the implementation. Check that it fails
   for the intended reason. A missing database or fixture is a setup failure.
2. Make the smallest change that meets the contract. Rerun the same test with
   the same inputs. Check both the response and any committed effects.
3. Refactor with the test passing, then run the affected package or route suite.
   Keep the counterexample as a regression test.

## Pick a test boundary

| Behavior | Evidence |
| --- | --- |
| Pricing, validation, state transitions | Table-driven cases with explicit units, rounding and edge values |
| Routing, decoding, permissions, response shape | Request through the registered route stack with both allowed and denied contexts |
| Constraints, concurrency, roles, retries | Real PostgreSQL via `packages/go/platform/pgtest`. Coordinate workers explicitly and inspect receipts and final rows |
| A provider accepts a request but the reply is lost | Controlled provider response, recorded outbound command, recovery and final business effect |
| Checkout or account interaction | Exercise the user action in the owning web package. Assert state, accessibility or submitted data. Review visual layout separately |

Control time and randomness. Avoid timing sleeps, live charges and snapshots
that freeze incidental markup. For a behavior-preserving refactor, establish
a passing baseline first and add characterization cases only for uncovered
behavior. Documentation, formatting and purely visual changes can use existing
checks and a direct review of the result.
