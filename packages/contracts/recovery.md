# Offline recovery evidence v1

Use a read-only, repeatable-read snapshot of each stopped store after aligning
its schema. Compare the complete multiset of rows in each commerce table listed
by RecoveryTables in the schema version package. In UTC, hash each PostgreSQL
JSONB row representation with SHA-256, sort the binary hashes and stream them
into a per-table SHA-256 digest. Include table presence and row count. Any
difference in either direction requires reconciliation before cutover. This
includes previously completed commands that could otherwise run again.

Keep row values and individual hashes private. An operator preview may expose
table counts and bind the aggregate to the selected restore point, database
identity and operator. Recompute before switching. This check supplements
independent media verification and provider reconciliation.

## Logical instance archives

An instance export commits to transient dispatch state in the authenticated
bundle manifest. In the same UTC repeatable-read snapshot, left join
`commerce.payment_outbox` to its single optional consumer receipt by event ID.
In ascending event ID order, stream the binary SHA-256 of each UTF-8 PostgreSQL
`jsonb_build_array(outbox_row, receipt_row)::text` into SHA-256. Store the
lowercase hex result in `payment_dispatch_sha256`. Offline round-trip checks
retain the original commitment. No event bodies or runnable jobs are exported.

At cutover compare this commitment to the stopped source. Compare portable
ledger records directly. Require exactly the outstanding refund and dispute
rechecks implied by those records, keyed by business identity, with no
completed tasks replayed or receipts synthesized. Block unrepresentable work.
Never relax physical comparisons or infer an empty queue from missing evidence.
