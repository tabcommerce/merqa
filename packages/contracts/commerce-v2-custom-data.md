# Custom data persistence

[Custom data](custom-data.md) belongs to the store. Native owner keys identify
resources in the same database. The authenticated instance supplies store identity.
Use the [Admin API](custom-data-admin.md) for editing and the [storefront projection](custom-data-storefront.md)
for public reads.

## Transaction boundary

Create definitions and their field snapshots atomically. A schema change increments
the store schema revision once. Content changes only advance the document revision.
Merge explicit set and unset operations under the expected document and definition
revisions. An active entry must satisfy all required fields.

Bind each operation and idempotency key to the request digest. Check replay before
revision checks. Persist writes, usage changes and original response receipts
together. Replays never charge twice. Reject unsupported options explicitly.

## References and indexes

Store ordered references to native entry identities. Validate the target definition
against the field allowlist. Support cycles and shared targets through bounded
paths. Reject deletion while another live entry points to the target. Delete
outgoing edges, indexes and content together. Preserve identity, deletion time
and final revision as a tombstone.

Enforce bytewise uniqueness of `id` within the field. Enable exact single-line
text matching only for explicitly filterable fields. Keep internal keyset positions
separate from public cursors.

## Public reads

The storefront database role reads projections. Raw `values_json` stays private.
Only active entries of readable definitions contribute allowlisted public values.
Exclude unknown keys, incompatible types and inaccessible references. Check
source, field and target at every hop. Hide target identities and compact lists.
Withdrawal takes effect on the next read.

A public mixed reference requires an `on_type` selection. Resolve the root page,
optional count and selected graph in one snapshot. Bind cursors to the visible
target projection. Restart pagination when that projection changes.

## Customer data and recovery

Customer visibility grants access only to the authenticated customer in their
own account. Recheck current session identity before reading. Admin GET and PATCH
return an `edit_token` bound to the customer and document identity, including
absence. Supply the token and version on PATCH. A missing or stale token returns
409. Erasure invalidates replay and retains only a refusal marker for the original
receipt lifetime, without content, document identity or request digest.

The [migration bundle](merchant-admin.md) preserves allowed targets, index
declarations, entries and tombstones. Restore reconstructs ordered edges, exact
indexes and usage for live records. The storefront role cannot export the store.
