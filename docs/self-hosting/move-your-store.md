# Move your store

Applies to: Both

## Native install

Use the same release and database schema on both machines. Keep both
installations behind a maintenance page and block direct access to the
destination until you have checked it. Arrange a window without Admin writes,
imports or other processes connecting to the source database. Stop any
separately managed workers and payment processes. The native wrapper controls
its own installation only.

### 1. Check capacity and take the final snapshot

On the source, run the export check before scheduling downtime. It reads the
store and its media, creates and checks a disposable ZIP, then reports the
schema, format and size. Leave room for temporary files, the destination
database and the retained backup. Allow for changes since the check.

```sh
sudo merqa check-backup
```

After blocking new writes and letting current requests finish, choose a new
private directory. With the bundled PostgreSQL cluster the wrapper disables
login for the two service roles, `mq_runtime` and `mq_payments`, until you
cancel the move. After handoff they stay disabled on the source.

If you use an external database, first have its administrator confirm that
both roles are exclusive to this store, stop the runtimes and disable login
for both roles. The wrapper checks their status without changing external
role permissions. If the roles are shared, isolate the installation before
attempting a final export. Keep owner sessions and all other writers away
from the source for the entire move.

Run the final backup.

```sh
sudo merqa backup --leave-stopped /root/move
```

Record the final manifest digest. Transfer the entire directory privately,
including `keys.json`, `store.zip` and `move.json`. The keys can unlock
credentials in the archive. The source stays stopped across restarts, failed
exports and automatic update attempts. The command rejects remaining client
sessions, prepared transactions, live runtime leases and locked lease files.
It retires expired holders and checks again for a change during export and at
handoff. If the check fails, isolate the remaining writer. Before any final
receipt exists you can retry `backup --leave-stopped` with a fresh directory
without restarting the service.

An ordinary `merqa backup` returns the service to its previous state. Native
one-time backups bypass the server's persistent job cache. A retry with an
explicit `--job` in the server CLI still replays that job. Inventory old
cached ZIPs separately and check retention requirements before deleting any.
See [Backup and restore](backup-and-restore.md) for physical backups that
preserve queued work.

### 2. Restore without starting the destination

On an isolated destination with the correct domain and storage configuration,
run the following command. It backs up the installation first, restores into a
fresh database, then leaves it quarantined. The authenticated archive identifies
the move. A normal restore rejects a final ZIP even if `move.json` is missing.
Use the complete set from one backup.

```sh
sudo merqa restore --keep-closed /root/move
```

The destination checks its own backup and free space before stopping.
For an oversized original destination, add `--format 3` to select its
local backup format. This does not change the incoming ZIP. In a local
trial, the backup check and the identity check share one temporary start
of PostgreSQL. If PostgreSQL was stopped, the installer stops it again
before recording the move. If either check fails before a move is recorded,
correct the cause and retry the restore. There is no pending move to cancel.

If the restore fails **before a receiver is recorded**, check
`sudo merqa move-status`. If it reports missing recovery state, keep
the destination isolated and verify the original installation before
retrying `restore --keep-closed`. Older records lack the information
needed to cancel safely. If the status offers cancellation, run the
following command on the destination to return to its original installation.

```sh
sudo merqa abort-restore
```

This checks the original release, settings, database and store identity.
It leaves any unselected copy quarantined and resumes only a previously
running service. If interrupted, repeat the command. It does not cancel
the source hold. Once a receiver exists, keep the destination closed until
handoff. If the source cancels instead, keep that copy isolated. Never
remove the marker or activate it manually.

Compare the printed `manifest_sha256` and source identity with the final
snapshot. Check the media count, payment tasks and the counts of discarded
pending mail and webhooks. Reconcile these against the source and provider
records. Keep the staged files in place until activation succeeds.
If you lose the command output, run `sudo merqa move-status` on either
machine to recover its recorded receipt and receiver ID when available.
The destination reports the last recorded step. The receipt describes
the original restore. Neither proves that the service is currently stopped.

| Destination status | Recovery |
|---|---|
| Restore pending | No receiver is recorded. Check the original installation before retrying the restore or running `abort-restore`. |
| Recovery state missing | Keep the destination isolated. Verify the original installation before retrying `restore --keep-closed`. |
| Held | The restore has a receiver. Check the source decision before handoff. |
| Activation pending | The new installation may be running. Check `sudo merqa status` and repeat `open-move` with the same handoff file. Keep the source offline. |
| Cancellation pending | The original installation may be running. Check `sudo merqa status` and repeat `abort-restore`. |
| State uncertain | Keep the source offline. Isolate the destination and reconcile its settings and receipts before taking further action. |

### 3. Choose a single writer

On the **source**, replace `DIGEST` with the matching manifest digest and
`RECEIVER` with the receiver ID printed by the quarantined destination.

```sh
sudo merqa handoff DIGEST RECEIVER
```

This permanently disables cancellation before it issues a private handoff
file. If interrupted, repeat the same command with the same receiver ID.
After it reports `Target only`, transfer only that handoff file privately
to `/root/handoff.json` on the chosen destination. Keep the source's internal
state files on the source.

On the **destination**, activate that restore.

```sh
sudo merqa open-move /root/handoff.json
```

The destination checks its identity, payment role and restored objects before
starting. Check `sudo merqa status`, staff login, product media and an order
before moving traffic. Keep the source offline.

If activation fails after handoff, correct the problem on the destination and
retry `open-move` with the same handoff file. If either machine may have accepted
writes, isolate both, reconcile provider receipts and recover forward on the
destination. Never restart the source based on a timeout.

Before handoff, cancel only after proving the destination never opened,
isolating it from future startup and checking outstanding external effects.
For an external database, have the administrator re-enable both source
logins only after these checks. Run this on the source to resume service,
including after a failed final export. If interrupted, repeat the same command.

```sh
sudo merqa cancel-move --target-never-opened --effects-reconciled
```

### Archive formats and upgrades

Version 2 is the default. Automatic native updates check the installed
and signed candidate packages for a shared export, verification and restore
format. With both formats available, the preflight tries version 2 and
switches to version 3 only if the manifest is too large. It uses the same
format for the stopped backup and the migrated copy. If no supported
format fits, the update stops before taking the service offline. Follow
the maintenance procedure below. Keep the original release and keys for
restoring the pre-upgrade backup at its original schema.

For a manual transfer, if the manifest exceeds the limit and both
installations support indexed archives, repeat `check-backup` and `backup`
with `--format 3`. A manual `upgrade --format 3` also requires both the
installed and candidate releases to support this option. The upgrade checks
the installed export before stopping, takes a separate backup while stopped
and checks the migrated copy before selecting it.

Older wrappers, including 0.1.8, back up with the installed server before
deploying the candidate. They cannot use a newer writer for that step. If an
old release reports an oversized manifest, automatic upgrade is unavailable.
Do not retry the same update, skip the backup or truncate the manifest.

#### Offline recovery for an oversized local store

For a self-managed PostgreSQL database and local media, rehearse the following
procedure on an isolated host. Allow room for the dump, all media, two restored
databases, staging space and the new archive. Retain the original installation,
roles, configuration, binaries and keys. An external bucket needs its own
consistent snapshot and independent recovery test.

1. Close traffic, disable automatic restarts and stop every writer, including
   workers. Check database sessions and leases. Keep the source stopped.
2. With a PostgreSQL client compatible with your server, run
   `pg_dump -Fc --file=store.dump "$SOURCE_DSN"`. Copy the complete media
   tree and both sealing keys while writes remain frozen. Protect this set
   together and record file counts, hashes, engine version, store ID and
   schema version. A database dump alone omits media and cluster roles.
3. In an isolated cluster with matching roles and extensions, run
   `pg_restore --exit-on-error --single-transaction --dbname="$EMPTY_DSN" store.dump`.
   Check the original schema is clean, compare store ID and business counts,
   and verify the copied media against their hashes. Keep all workers, outbound
   delivery and public access disabled. Retain this recovery point.
4. Migrate only a disposable copy using the candidate's migrator. Never point
   the new exporter at the unmodified old database. Check the schema again.
   Export with `store export --format 3` and the copied media and keys.
   Verify the archive and restore it into a second empty, migrated database.
   Check the receipt, identity, media and quarantine before considering handoff.
5. If either recovery fails, keep traffic closed. Before any destination has
   been writable, isolate the copies and reconcile external effects before
   resuming the original installation. After handoff, repair the destination
   in place. Never bring both installations online.

## Docker Compose

Use a whole-instance export to move a store to another installation. The ZIP contains your catalog, stock, orders, payment history, customers, staff accounts, settings, media and sealed provider credentials. Treat the archive and the source keys as private backups.

## 1. Export

From the source installation directory, stop the engine so that the last order and its files are included together. Leave PostgreSQL running. Keep the old installation and a copy of its configuration until you have checked the new store.

```sh
umask 077
docker compose stop merqa
docker compose run --rm -T maintenance store export --job final-move --stdout > shop-export.zip
```

The export checks every row the way the restore will. If the store holds a value a restore would refuse, the export stops and names it, for example `the store holds data a restore would refuse: invalid exit bundle: member translations.zip (fields.ndjson) line 3 (product 2, de_DE, field description): the translated value begins or ends with white space`. Open that item in the Admin, save it again, and export with a fresh job ID.

Retry with the same job ID to get the same ZIP from the persistent maintenance cache. Use a fresh job ID for a later snapshot. Transfer the ZIP privately and keep the original sealing keys available offline. See [Backup and restore](backup-and-restore.md) for a database and asset-volume backup.

## 2. Prepare the destination

Use a compatible engine image with the same schema version and a new database and assets volume. Follow the [installation guide](install.md) to prepare the Compose files and configuration. Leave the engine stopped and skip the install script, which creates a store. Start only PostgreSQL, apply migrations, grant the runtime roles, and copy the archive into the private assets volume.

```sh
docker compose up -d --wait postgres
docker compose run --rm maintenance migrate up
docker compose run --rm maintenance migrate roles
docker compose run --rm -T --entrypoint sh maintenance -ec 'umask 077; cat > /var/lib/merqa/shop-export.zip' < shop-export.zip
```

For a move, set the destination `MERQA_STORE_ID` to the source ID. Only one live store should use that identity. For an independent copy, keep the destination's newly generated ID and add `--new-identity` to the restore command below.

## 3. Restore and open

With the original `SEALING_KEY` and `PAYMENTS_SEALING_KEY` configured on the destination, run:

```sh
docker compose run --rm maintenance store restore --in /var/lib/merqa/shop-export.zip
```

To rotate keys during the move, configure the destination with its new key pairs. Place the old encoded private keys into separate files in an owner-protected directory that maintenance UID 10001 can read. Mount the directory read-only for this command:

```sh
docker compose run --rm -v "$PWD/restore-keys:/run/restore-keys:ro" maintenance store restore \
  --in /var/lib/merqa/shop-export.zip \
  --previous-sealing-key-file /run/restore-keys/store.key \
  --previous-payments-sealing-key-file /run/restore-keys/payments.key
```

A successful restore prints one line of JSON: what it recorded about the restore.

```json
{"job":"final-move","manifest_sha256":"…","source_store_id":"…","identity":"keep","quarantined":true,"requires_reauthorization":false,"discarded_mail":2,"discarded_webhooks":1,"media_files":14,"rebuilt_payment_tasks":[]}
```

| Field | Meaning |
|---|---|
| `job`, `manifest_sha256`, `source_store_id` | The export this database now holds. |
| `identity` | `keep` for a move, `new` after `--new-identity`. |
| `quarantined` | Whether the store is still closed: `true` until `store open` succeeds, `false` after. |
| `requires_reauthorization` | `true` with a new identity: reconnect payment providers and issue new API credentials. |
| `discarded_mail`, `discarded_webhooks` | Emails and webhook deliveries that were still waiting to be sent on the source. They are not sent from the destination. |
| `media_files` | Library files, uploads and fonts carried in the archive. |
| `rebuilt_payment_tasks` | Payment checks the destination queued again (a move that keeps the identity). |

Running the same restore again changes nothing and prints the record again. Before `store open` it is the same line. After `store open` only `quarantined` differs: it reads `false`. The record also stays in the database (`public.store_restore_state`).

A successful restore keeps the engine and outgoing deliveries quarantined until you open the store. Retain the archive's writable directory and its staged media through this step. With the destination domain and media backend configured, open the store, start it and check readiness before moving traffic.

```sh
docker compose run --rm maintenance store open
docker compose up -d --wait merqa
./smoke.sh
```

Open verifies the store identity, schema, payment role and restored media. Correct a failed check and run the command again. Repeating a successful open preserves its timestamp and avoids sending a second full-store cache purge. Verify an order, a product image, the store domain, staff login and provider settings before switching DNS or your reverse proxy.

| Exit code | Meaning | Next step |
|---|---|---|
| 3 | Store identity mismatch | Check the destination ID and the selected identity mode. |
| 4 | Target contains data from another store or restore | Use an empty, migrated destination. A retry of the same completed archive is idempotent. |
| 5 | Invalid member, archive or source key | Check the transfer and original sealing keys. When a member is refused, the message names the member, the line in it and the rule that failed, for example `invalid exit bundle: member translations.zip (fields.ndjson) line 3: the translated value begins or ends with white space`. It never prints the line itself. Correct the item on the source and export again. |

Keeping the identity preserves account passwords, unexpired staff invitations and payment idempotency. Users sign in again. With a new identity, outstanding staff invitations and API credentials are revoked, payment authority is removed and old webhook registrations are retired. Reconnect providers and issue new credentials before using the independent copy. The restore output counts the pending mail and webhook deliveries it discarded (`discarded_mail`, `discarded_webhooks`).

## Product feed links

Product feed links do not move. A link is a private address with its own secret, so the archive leaves it out; the destination starts with none. After you open the store, go to Admin › Product feeds, add each link again and give Google or Meta the new address. Your product ID choices and the IDs already assigned to products do move, so the new feed lists the same items under the same IDs. The first feed is built within a few minutes of adding the link.

## Between self-hosting and Merqa Host

Check the archive format and schema accepted by your destination before transferring a store. The hosted transfer flow is awaiting verification with the Host adapter. Keep your own offline copy of the archive and keys. Your payment accounts remain with your payment providers.
