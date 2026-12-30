---
name: formal-verification
description: Model a Merqa invariant when concurrency, retries, recovery or event ordering leave gaps in example tests. Check assumptions, bounds and a failing control.
---

# Check one property

Write a property that can fail. For example, a single confirmed refund command
produces at most one committed posting. Eventual posting is a separate property
that depends on worker scheduling and provider recovery.

1. **Map the implementation.** Record revision, symbols, initial states,
   persistent and volatile data, actors, action guards and effects. Match atomic
   steps to real transactions. Allow interruption between external calls and
   commits. For a hypothetical system, cite the supplied rules and explicitly
   limit conclusions to that design.
2. **Choose a method.** Reuse a suitable existing model. Small finite systems
   can use an explicit state traversal. For more involved interleavings, use an
   available model checker such as TLC. Generated inputs to real functions
   complement model checks. Distinguish sampling from exhaustive exploration.
3. **Declare limits before running.** Specify actors, commands, retries, depth
   and excluded events. For a finite safety check, explore all enabled actions
   from each reachable state, including every initial state. Preserve every
   field affecting future transitions or the property in the visited key.
   Record predecessors to reconstruct a shortest failing path with breadth-first
   search. For liveness, check for non-progress cycles under stated fairness
   assumptions. A finite prefix alone cannot establish eventual progress.
4. **Test the check.** In a disposable model variant remove a relevant safeguard
   or reorder two steps. Require the expected counterexample under the same
   bounds. If it never appears, check reachability, state merging and the
   property itself. Restore the safeguard and rerun. Map any remaining failure
   back to a reachable implementation path and seek a real regression test.

Report the model or reconstructible action definitions, tool version, command,
coverage, stopping reason, control result and uncovered cases. Distinguish
exhaustion from truncation or interruption. Revisit the mapping after changes
to transaction or retry semantics. Retain the real integration tests.
