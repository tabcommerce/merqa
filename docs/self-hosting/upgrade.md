# Upgrade

Applies to: Self-hosted

## From Settings

For a signed Linux server installation, sign in as the store owner. Open **Settings → System updates**. The home page also shows an available release. **Remind me later** hides that version on this device for 24 hours.

1. Keep an up-to-date [backup](backup-and-restore.md) off the server. Review the version and release notes. Choose **Update now** or **Schedule update** for a quiet time in the displayed time zone, up to 366 days ahead. Cancel a schedule before changing it. The server starts on the first timer tick after the selected time, normally within about a minute.
2. Confirm the short interruption. Merqa verifies the release and checks space before stopping the store. It makes a local backup, migrates a database copy and checks that the new store starts. During maintenance the storefront and Admin may be unreachable. You can leave this page and return later.
3. When the store is back, reload Admin. Recent updates shows the last 20 attempts. If recovery fails, contact your server administrator before retrying.

Automatic checks run about twice a day. They send no store details. You can turn them off and still check manually. Automatic installation is **off by default**. Turning it on allows signed security releases to interrupt service at the next background check. Other releases still need your approval. If you need a specific time, leave automatic installation off and schedule the update yourself. A failed security release is not retried automatically.

Merqa Host handles its own upgrades. Local trials, unsigned builds, custom installations without the maintenance worker and unsupported Docker setups keep the manual options below. The server installer enables the worker on signed builds. For an older native install, first move to a signed build with the CLI, then run `sudo merqa enable-updates` once. For Compose, run the new installer once in the existing project with an explicit signed image. Automatic setup requires root on Linux with systemd, Python 3.10+, curl, OpenSSL and a root-controlled project directory (including its parents). Do not move the project or run a separate CLI upgrade during maintenance.

## Recovering a managed update

Before opening the new store, the updater runs a temporary export against the migrated database to check the schema, store identity and referenced files. It then saves the selected database and version to disk before starting the store or its background jobs. Allow space for this extra export during maintenance.

If a check fails before selection, recovery can return to the previous database and release. After selection, recovery keeps the new database even if the health check timed out. A checkout, payment or job may already have written to it. Keep both databases and all backups until you have checked recent orders and payments. If an older updater left an interrupted operation without a recorded decision, reconcile both databases before choosing one.

If automatic recovery fails, fix the reported problem first. Then run `sudo merqa update-recover` on a native install or `sudo python3 -I update_compose.py recover` from the Compose installation directory. The timer leaves a failed recovery for the administrator. Keep the recovery marker in place.

## Native install

A native upgrade replaces a [self-built server](build-from-source.md) with the official executable. Save your changes first.

Schedule downtime and make an off-machine [backup](backup-and-restore.md). Run `sudo merqa upgrade` for the latest native release, or append its exact version. Allow disk space for a backup, a database clone and the new release.

Merqa stops the server, exports a private backup under `/opt/merqa/backups`, verifies the release SHA-256 and migrates a clone of the database. The same database selection rules apply to manual upgrades and restores. After an interruption, run `sudo merqa start` to resume the selected store. Check `sudo merqa status` and `sudo merqa logs`. Old databases, releases and backups remain on disk. Check the active database in the protected settings before retiring old copies.

## Docker Compose

Use an explicit image tag or digest for each upgrade. Existing installations retain their .env and Compose project name. After backing up, you can run the [one-command installer](install.md) in the existing directory with MERQA_IMAGE set to the new version and no domain arguments. It refreshes the packaged files, applies migrations and starts the store without importing samples. The manual steps below are useful for staged upgrades.

On Merqa Host, upgrades are done for you.

## Steps

Run these from the installation directory.

1. **Back up first.** Stop the store, so that the backup is the last state before the upgrade, then make a backup of the database, the media and `.env` as in [Backup and restore](backup-and-restore.md#make-a-backup), and copy it off the server. Do not skip this: it is the only way back once the new version has changed the database. Note the image you are running (`MERQA_IMAGE` in `.env`, `merqa:local` if unset).

   ```sh
   docker compose stop merqa
   ```

   Shoppers get an error page from your proxy until step 4; plan the upgrade for a quiet hour.

2. **Put the new version in place.** Replace `compose.yaml`, `port.yaml`, `roles.sql`, `install.sh` and `smoke.sh` with the new version's, and keep your `.env` and `local.yaml`. Give the new image a tag of its own (for example `merqa:2026-12-10`) and set `MERQA_IMAGE` in `.env` to it, so that the old image stays available under its own tag.
3. **Migrate.**

   ```sh
   docker compose run --rm maintenance migrate up
   docker compose run --rm maintenance migrate roles
   ```

   `migrate up` prints `migrations applied` or `no change`. `docker compose run --rm maintenance migrate version` then shows the new version with `dirty=false`.
4. **Start the new version** and check it:

   ```sh
   docker compose up -d --wait merqa
   ./smoke.sh
   ```

   Open the storefront and the Admin, and look at one recent order.

The store checks the database's schema version when it starts and refuses to run on any other version than its own. If the new version starts before `migrate up`, it exits with `database schema 1, server expects 2: run migrate up before starting the server` (with your version numbers) and changes nothing.

You can skip versions: `migrate up` applies every migration between your version and the new one in order.

Database schema 30 turns product attributes into options and specifications. If your version is older, read [what changes for your products](../guides/options-specifications-and-filters.md#if-you-upgraded-from-a-version-with-attributes) before you open the store again.

## If something goes wrong

**`migrate up` fails.** Do not start the new version, and keep the error message. Each migration runs in one transaction, so a failed one usually leaves the database as it was: if `migrate version` shows the old version with `dirty=false`, set `MERQA_IMAGE` back to the old image and run `docker compose up -d --wait merqa` and `./smoke.sh`. If the error says `migration outcome needs recovery`, or `migrate version` shows `dirty=true`, the database may be left halfway: restore the backup from step 1 with the old image ([Restore](backup-and-restore.md#restore)). Neither version of the store starts on a database left halfway.

**The manual migration succeeded but the new version does not work.** If you have never started the new store, you can restore the backup from step 1 with the old image. Once startup has been attempted, stop the store, preserve the new database and diagnose the failure. Even an unsuccessful readiness check may follow a payment or order. Repair the new version in place whenever possible. Before replacing the active database, reconcile every subsequent write with your other records, including your payment provider’s dashboard.

Do not try to undo a migration by hand or to edit the migration table: on a live store that loses data or hides an inconsistency until much later. The backup is the way back.

## Automatic migrations

The store never migrates its database by itself, not even with `AUTO_MIGRATE=true` (that setting only reapplies the logins' grants): `migrate up` is always a step you run, right after your backup.
