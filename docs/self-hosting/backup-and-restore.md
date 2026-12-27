# Backup and restore

Applies to: Self-hosted

## Native install

```sh
sudo merqa backup /root/shop-backup
sudo merqa status
```

Choose a new directory each time. This stops the store during export, then starts it again. Encrypt and copy the entire directory off the machine. Its `store.zip` and `keys.json` together give access to private customer data and credentials. Protect them like the original server.

On a compatible native installation, run `sudo merqa restore /root/shop-backup` and check `sudo merqa status`. Stop the source before opening the same identity elsewhere. Restore backs up the destination, creates a fresh database, loads the archive, verifies and opens it, then starts the store. It keeps the destination database credentials and uses the source store identity and sealing keys. Pending mail and webhooks are discarded. Keep a separate physical backup if you need exact recovery of queued work.

## Docker Compose

On a self-hosted store you are responsible for backups. How much you can lose is decided by how often you back up: a nightly backup means up to a day of orders, customers and edits. On Merqa Host, backups and point-in-time recovery are done for you ([Merqa Host and self-hosting](merqa-host-and-self-hosting.md)).

## What to back up

| What | Where | How often |
|---|---|---|
| The database | The `postgres` container | At least daily, and before every upgrade |
| Media, themes, private downloads and local support attachments | The `assets` volume | With every database backup |
| `.env` (and `local.yaml` if you have one) | The installation directory | After every change |
| `SEALING_KEY` and `PAYMENTS_SEALING_KEY` | Inside `.env`; a copy in your password manager, **off the server** | Once, and again if you ever replace them |

Keep `SEALING_KEY` and `PAYMENTS_SEALING_KEY` off the server, separately from the database backups: keep a copy of the whole `.env` in your password manager. A database backup holds your payment credentials, email provider keys and webhook secrets only in encrypted form; without the two keys a restored store cannot open them. And a backup that sits next to its keys is only as safe as the place it sits in.

Keep at least one backup copy on another machine or in other storage. A backup on the same disk does not survive the disk.

Back up any external media or support attachment buckets separately with your storage provider's tools. The volume archive contains only files on this server.

An update from Settings creates `backups/<timestamp>/database.dump`, `assets.tar` and `.env` in the installation directory. Use those files in place of the corresponding manual backups below. The automatic archive includes `assets` and, when present, `assets.private` with downloads and local support attachments. Protect the entire directory, including the hidden file.

## Make a backup

Run these from the installation directory. They work while the store is running.

```sh
umask 077
mkdir -p backups
stamp=$(date -u +%Y%m%dT%H%M%SZ)

# The database, in PostgreSQL's custom format (compressed, restorable with pg_restore).
docker compose exec -T postgres pg_dump -U postgres -Fc merqa > "backups/merqa-$stamp.dump"

# Include private downloads and support attachments in the volume backup.
docker compose run --rm -T --entrypoint tar maintenance -C /var/lib/merqa -cf - . > "backups/assets-$stamp.tar"

# The configuration.
cp .env "backups/env-$stamp"
```

Then copy the `backups/` files off the server (for example with `rsync` or your storage provider's client) and delete old ones on your schedule. Run the commands from a daily timer: a cron job or a systemd timer.

`.env` contains both sealing keys and the database passwords. Store its copies with the same care as the keys themselves.

## Restore

Restore when the database is lost or damaged, or to go back after a failed upgrade. Restoring replaces the store with the backup: **everything after the backup is gone**, including orders that were paid. Before you restore a store that was taking orders, export the recent orders from your payment provider's dashboard so that you can find and handle the payments the backup does not have.

From the installation directory, with the `.env` the backup was made with and, after a failed upgrade, `MERQA_IMAGE` set back to the image you ran then:

```sh
# Stop the store.
docker compose stop merqa

# Recreate the database and load the backup.
docker compose exec -T postgres psql -U postgres -v ON_ERROR_STOP=1 -c 'DROP DATABASE merqa' -c 'CREATE DATABASE merqa'
docker compose exec -T postgres pg_restore --exit-on-error -U postgres -d merqa < backups/merqa-<stamp>.dump

# Put the media back.
docker compose run --rm -T --entrypoint sh maintenance -c 'find /var/lib/merqa -mindepth 1 -delete'
docker compose run --rm -T --entrypoint tar maintenance -C /var/lib/merqa -xf - < backups/assets-<stamp>.tar

# Reapply grants and verify referenced objects while the store is offline.
docker compose run --rm maintenance migrate roles
docker compose run --rm -T --entrypoint sh maintenance -ec '
  tmp=$(mktemp -d)
  trap "rm -rf \"$tmp\"" EXIT
  merqa-server store export --out "$tmp/verify.zip"
'

# Start only after verification succeeds.
docker compose up -d --wait merqa
./smoke.sh
```

Restore as `postgres`, as shown, and without `--no-owner`, so that every table and function keeps its owner. The store checks that the function it uses to stop an earlier copy of itself belongs to `merqa_runtime_fencer`; a restore with `--no-owner` gives it to another login, and the store then refuses to start with `runtime fencing unavailable`.

A hot backup includes the running store’s lease. If the lease is still valid, the restored container logs `waiting for runtime lease` and automatically starts serving after the lease expires (up to two minutes). Compose reports the store as not yet healthy during this wait, so `docker compose up -d --wait merqa` can take up to three minutes to return. If the smoke check reports 503, run `./smoke.sh` again after the wait.

On a new server, set up the installation directory with your `.env` as in [Install](install.md) steps 1 and 2, keeping your `.env` instead of generating one, and start only PostgreSQL first (`docker compose up -d --wait postgres`): it creates the logins from the passwords in `.env`. Then load the backup as above, without the `DROP DATABASE`.

## Practise it

A backup you have never restored is a guess. Once after installing, and then every few months, restore the latest backup into a second installation: copy the installation directory with your `.env`, set another `COMPOSE_PROJECT_NAME` and `SHOP_PORT` in the copy, and follow the steps for a new server above. Check products, orders and settings. Test a private download and open a support attachment with an authorized account. Then remove the copy with `docker compose down -v` in its directory. Do not connect the copy to real payment accounts or your email provider: it would act as your store.

## Backup or export?

A **backup** is for getting the same store back on the same kind of setup: it is fast, complete and restores with PostgreSQL's own tools. A **store export** (`merqa-server store export`) is a self-contained file for moving the store to another server or between self-hosting and Merqa Host: see [Move your store](move-your-store.md). Make backups regularly; export when you move.
