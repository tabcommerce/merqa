# Move your store

Applies to: Both

## Native install

During a maintenance window, block new orders and run `sudo merqa backup /root/move` followed by `sudo merqa stop`. Transfer the complete private directory securely. On the destination use the same release and domain configuration, then run `sudo merqa restore /root/move`. Restore opens the destination automatically. Keep the old instance stopped. Check readiness, staff login, product media and an order before resuming traffic. See [Backup and restore](backup-and-restore.md) for what the export includes.

## Docker Compose

Use a whole-instance export to move a store to another installation. The v1 ZIP contains your catalog, stock, orders, payment history, customers, staff accounts, settings, media and sealed provider credentials. Treat the archive and the source keys as private backups.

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

The engine uses the same v1 archive for self-hosting and Merqa Host. The hosted transfer flow is awaiting verification with the Host adapter. Keep your own offline copy of the archive and keys. Your payment accounts remain with your payment providers.
