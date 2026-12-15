# Functions (removed)

> **Status (2026-12-10): removed.** Functions no longer exist in Merqa. The executor child process, its runtime and ABI, artifact upload and publication, the executor's database role and tables, the public `GET /functions` endpoint, `function_extensions` on the public shop facts and the operator endpoints were deleted in roadmap §7A slice G2 ([decision record](../../docs/product/2026-12-10-ghost-form-architecture-decision.md); [README.md](README.md) baseline rule 9).

Core discount rules and custom webhooks cover the use. An app manifest that still declares `functions` is refused as an unknown key.

The previous text of this contract is in git history and on the `archive/woo-saas-v2` branch. Do not restore it: nothing in the engine executes third-party code.
