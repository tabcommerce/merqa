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
hints without business data. Combined mode receives hints on the writing connection.
The payment child signals through an inherited pipe. A split worker listens on its
own database and rereads durable state after reconnecting. River stops listening
after the queue drains and its idle timeout expires.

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
