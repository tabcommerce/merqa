# Scheduling and runtime leases

## Durable work

Before calling `Run(ctx)` once, register each task with
`(*wake.Scheduler).Register(name string, turn func(context.Context) (time.Time, error)) error`.
Names must be unique. `wake.New(0)` sets a 15-minute safety sweep. Tasks run at startup
and on that sweep even when notifications are lost. A task runs serially with
itself and may overlap other tasks.

Read durable state, do one bounded turn, honor cancellation and return the next
absolute deadline. Zero waits for a notification or sweep. A future deadline arms
a local timer. An overdue deadline yields briefly before continuing. Errors trigger
bounded retries. Make network calls outside transactions.

Producers call `Notify()` after commit. Hints can coalesce. Inserts for payments,
events, webhook deliveries, reconciliation mail and River queues emit transactional
hints without business data. So do refund restock and balance inserts, inventory
unlock, archive and erasure requests, new feed links and reclamation tickets, and
unsubscribe requests. Combined mode receives hints on the writing connection.
The payment child signals through an inherited pipe. A split worker listens on its
own database and rereads durable state after reconnecting. River stops listening
after the queue drains and its idle timeout expires.

## Work and wake-up policy

The Web process owns library cleanup, including its volume, bucket configuration
and reference checks. In combined mode it registers before Jobs starts the shared
scheduler. A split Web process and a standalone API each install a scheduler before opening the writer pool. A split worker never
claims a library cleanup. The writing pool signals local commits, including owner
retries. Every start and safety sweep also reads durable state.

Other jobs run in the worker or combined process unless marked Web. A due time is
the first eligible dispatch time. It does not guarantee completion by that time.
A missed hint costs at most one safety interval before the next scan when the
process is healthy and the task is free. Execution also needs a working database,
an available lease and sufficient resources. `Every` is a throttle for an unchanged
deadline or a minimum interval for housekeeping. It does not arm an idle poll.

| Work | Dispatch and bounds |
|---|---|
| Web library cleanup | Earliest of the per-generation maxima of lease and retry times, excluding manual review. Up to ten claims, two minutes of storage I/O per claim. A fresh delete delays automatic recovery by 5 s while the request can unlink immediately. Verify the original storage and references again. On storage change or ten failed attempts, pause for the owner's decision in storage settings. |
| Web extension updates | Check approved local snapshots at startup, on a release hint and every six hours. Retry a failed scan after a minute. Each update has 15 s and keeps the last working release on failure. |
| Payments and application events | Unique River sweep per name. Read the earliest actionable payment fact, eligible storefront checkout, recovery notification or complete refund restock, and the next delivery retry or sending lease. Recheck unchanged timestamps after 5 s and 15 s respectively. Sweep budgets are 20 s and 4 min. One payment turn allows 16 restocks in 3 s, 64 checkout cancellations and 64 dispatches. A balance lock wait is limited to 250 ms. The next sweep resumes after the last attempted command ID and wraps around. A delivery round claims two per target for up to 45 s. Inventory resolution is also available from the order. |
| Purchase renewal, mail and events | Next cycle check, reminder, mail lease or unpublished event. Unique River sweeps with 5 s throttle and 1 min budget. |
| Support wake, duty and cleanup | Pending receiver, duty threshold, retention or reporting boundary. Unique River sweeps with 1 s, 1 min and 1 min throttles, each bounded to 1 min. |
| Theme publication and snapshots | Pending schedule or retry time, each throttled at 15 s. Budgets of 1 and 3 min. |
| Merchant media publication, review validation and Meta funnel events | Validation due time, validation lease or retry, and earliest send or expiry respectively. River throttles unchanged deadlines at 5 s. Budgets of 270, 120 and 90 s. |
| Exit archive | Separate serial turn, 55 min budget, 48 MiB admission. Request retry, expired build lease, ready expiry or unheld generation cleanup. Up to 64 cleanup batches of 64 receipts. Failed deletes retain their claim for two minutes. Owners can request a new snapshot after terminal failure. |
| Privacy erasure | Separate serial turn, 5 min budget. Wait for both retry and lease, excluding completed requests. Advance in 20 s slices. Purge waits one minute and failed steps back off from 30 s. |
| Feed generation and reclamation | Separate serial turn, 12 min budget, 48 MiB admission. One local catalog visit after a minute on success or 2, 4, 8 and then 15 min on consecutive failures. Reclamation also wakes on its own tickets, up to 64 per lane. Keep a minute between combined feed turns. |
| One-click unsubscribe | Publish sealing keys at startup and refresh after 15 minutes even without requests. Honor request deadlines and provider cooldown. At most five requests per turn, at least 10 s between turns, with a 1 min budget. |
| Short housekeeping | Best effort at startup, on local hints and safety scans. Enrollment and media control wait 15 s between passes (1 and 2 min budgets). Exit, review media cleanup, theme GC and event cleanup wait 1 min (1 min, 1 min, 30 s and 30 s budgets). Session delivery waits 5 min (4 min budget). |
| Retention and refresh | Review invitations, exchange rates, event quarantine and purchase retention wait one hour (10, 10, 1 and 1 min budgets respectively). Audit and data retention wait six hours, each with a 10 min budget. For all housekeeping and retention allow one additional safety interval and the running maintenance pass after the minimum gap. |

Direct deadline readers recheck the database after work. A busy archive cannot
occupy a River worker or block another reader. When nothing is eligible, return
zero unless key publication needs a refresh. Keep failures isolated by task and wait before retrying an unchanged overdue
item. After a restart discard local timers and rebuild them from persisted state.

## Ownership and readiness

`runtime_lease` has `web` and `worker` slots. Combined mode acquires both atomically.
Leases last two minutes. Renewal preserves the epoch and a new holder increments it.
Core connections declare owned slots at startup (for example `merqa:web:5,worker:3`).
The payment child declares only web. Verify the holder and epoch after connecting.
Loss of ownership cancels the service context.

Readiness checks the payment child where applicable and the actual database.
Probe only connected pools when any are active. With all pools empty, share one
in-flight short-lived connection from the startup budget to read every applicable
slot and close it immediately. Never cache results, renew leases from a probe or
populate an idle pool. Takeover and a read-only database fail readiness. An expired
lease without a successor can renew on demand. Expiry-only updates leave the data
revision and pending work unchanged.

Transaction-scoped shared and exclusive advisory locks serialize admission and
takeover. Recheck the epoch with a fresh snapshot after waiting. Acquire slots,
terminate old sessions in this database for those slots and wait for exit before
committing the new epoch. Previously committed writes stand. Failure to verify
privileges or terminate sessions aborts fencing and rolls back the lease.

The restricted SECURITY DEFINER function must belong to the non-superuser NOLOGIN
role `merqa_runtime_fencer` with effective `pg_read_all_stats`, `pg_signal_backend`
and termination privileges. A superuser migration can create it. Otherwise a DBA
creates the role and temporarily grants it to the trusted migration login with
`WITH INHERIT FALSE, SET TRUE` for ownership transfer. Revoke membership before
startup. Runtime roles use ordinary logins. Payments can only read fencing state.
The cluster role survives a database rollback.

## Early release

Physical copies and point-in-time restores can retain active leases. Wait for
expiry unless the original host can prove shutdown. `merqa-server store release-lease`
requires `MERQA_STORE_ID`, `POSTGRES_DSN` and the original `MERQA_LEASE_DIR`.
Under the exclusive admission lock, require no runtime sessions and an exclusive
lock on each unexpired holder's witness on the original kernel, device and inode.
An idle server can have zero sessions, so absence of sessions alone is insufficient.

Release moves expiry into the past, preserves the epoch and signals
`merqa_runtime_release`. The next holder increments the epoch. Repetition leaves
expired rows unchanged. Output is one JSON line, for example
`{"released":[{"slot":"web","holder":"example","epoch":7,"proof":"witness"}],"changed":true}`.

| Exit | Meaning |
|---|---|
| 0 | Released or already expired (`"changed":false`) |
| 1 | Other error |
| 2 | Invalid arguments or absent store ID |
| 3 | Store identity mismatch |
| 10 | `lease_held`, insufficient proof, no changes |
| 11 | `instance_running`, active session or locked witness, no changes |

Logical `store restore` requires an empty target and excludes runtime leases.
