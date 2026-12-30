# Working on Merqa

Read [Contributing](CONTRIBUTING.md) and the relevant part of the
[architecture](ARCHITECTURE.md) before editing. Start with the
[engine contracts](packages/contracts/README.md) for behavior shared by
the API, storefront, workers and integrations. Use paths relative to the
checkout root when following a skill.

## Choose the relevant skills

Read the linked instructions when a task matches. An agent that supports
repository skills can also discover them directly under `.agents/skills/`.

| When | Skill |
| --- | --- |
| Planning work across several changes or handoffs | [Write a plan](.agents/skills/write-plan/SKILL.md) |
| Changing a shared contract, stored data or behavior across modules | [Trace downstream effects](.agents/skills/blast-radius/SKILL.md) |
| Before planning and when reviewing changes to access, money, files, apps or external services | [Review trust boundaries](.agents/skills/security-boundary-review/SKILL.md) |
| Working in Go, including queries and migrations | [Go development](.agents/skills/go-development/SKILL.md) |
| Implementing behavior, fixing a bug or refactoring logic | [Test-driven development](.agents/skills/test-driven-development/SKILL.md) |
| Checking event orderings that example tests struggle to cover | [Formal verification](.agents/skills/formal-verification/SKILL.md) |
| Reviewing high-impact changes such as payments, orders, stock or migrations | [Challenge a change](.agents/skills/interrogate/SKILL.md) |
| Investigating a recurring mistake or an escaped regression | [Prevent recurrence](.agents/skills/correct/SKILL.md) |
| Reporting an implementation or documentation change as complete | [Verify the result](.agents/skills/verify-before-complete/SKILL.md) |

## Delegation and high-risk work

- When delegating, point the subagent to this guide and state its scope.
  Before starting, each subagent must read the skills that match its assignment
  and name them in its first update or handoff. Flag any skill it could not read.
- When closing high-risk work, including reviews of payments, orders, inventory
  or migrations, list each applicable skill with the evidence for its result
  and any unfinished checks. Include findings from delegated work. If formal
  verification applies, report the property, bounds, states explored, stopping
  reason and negative control result. Mark missing evidence explicitly.

## Keep changes reviewable

- Describe the effect on a running store. Start interface changes in the
  relevant contract and update architecture documentation when ownership changes.
- Use one disposable store database for development tests. Keep merchant
  records, credentials, operational notes and compiled components out of Git.
- Respect the scope of the request. Reviews and plans alone authorize no
  product changes. Keep publishing, deployment and live store operations
  separate from local verification.
- Follow [the checkout guide](README.md#verify-a-checkout) for prerequisites.
  Public CI runs `pnpm verify:source`. Preserve any required full checks.
  State what ran and what remains unverified.
