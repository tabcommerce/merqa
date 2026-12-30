# Whole-instance migration archive

Run the offline commands as the database owner against a stopped or read-only store. The owner-facing portable export and the instance migration archive have separate column decisions in the merchant-admin inventory. The instance ZIP contains password hashes, sealed credentials, customer data and media. Keep it in owner-private storage.

```sh
merqa-server store export --check [--format 2|3 | --auto-format]
merqa-server store export --job JOB --stdout [--slug SHOP] [--format 2|3] > store.zip
merqa-server store verify --in store.zip [--format 2|3]
merqa-server store restore --in store.zip [--new-identity] \
    [--previous-sealing-key-file FILE] [--previous-payments-sealing-key-file FILE]
merqa-server store open
```

- Supply `POSTGRES_DSN`, the deployed sealing keys and asset configuration. `MERQA_STORE_ID` pins the identity. Host supplies `ENGINE_IMAGE` and a stable job ID. A keyed export caches its completed, immutable ZIP under the store UUID, format and schema version in the owner's OS cache directory (`XDG_CACHE_HOME` on Linux). Keep this private directory across retries, including ephemeral command containers. Remove a cached archive when its job retention expires. Unkeyed local exports can use `--out PATH`. Existing output paths are protected.
- The UTF-8 `manifest.json` identifies `merqa/store-export` version 2. Its `store_id`, optional `shop` label, `job`, `engine_version`, `engine_image`, clean integer `schema_version` and UTC PostgreSQL `snapshot_at` identify the snapshot. `sealing.fingerprints` contains SHA-256 digests of the available raw public sealing keys. `sealing.fields` identifies each sealed member, column and recipient. `media` lists library objects, published uploads and font bodies with keys, sizes and SHA-256. Review and saved-theme streams bind their object receipts inside their respective ZIP members.
- `sha256` maps every physical ZIP entry except the manifest itself to its lowercase hexadecimal digest. `bundle.json` also records logical member counts, relations, sequence positions, ordered volume sizes and digests. `manifest.mac` authenticates the exact bytes of `bundle.json` using HMAC-SHA-256 with the encoded source sealing key and the domain prefix `merqa/store-export/v2\0`. The top-level manifest is deterministically derived from those authenticated descriptors. Standard output contains only ZIP bytes.
- Offline receivers use `tabcommerce.io/platform/exportzip.Verify` and match the authenticated store ID, shop, job and image to their request. Historical v1 (schemas 1–73) and v2 (schemas 83–93) are verified with the signed source version, including private entries under `private/downloads/` and `private/support/<store UUID>/`. Never publish this tree as public media. Restore with the source engine at its exact schema before upgrading. Version 2 remains the default at the current schema.
- Restore validates the authenticated member set and referenced media before applying records. The target must have schema migrations and can have the matching identity. Merchant data or a pending identity change prevents restore. A successful restore records the source job, hash, identity mode, object generation, pending mail and webhook counts, and quarantine status in the transaction that publishes the data. A retry of the same archive returns the recorded outcome. On success the command writes that outcome to standard output as one JSON line: `job`, `manifest_sha256`, `source_store_id`, `identity` (`keep` or `new`), `quarantined`, `requires_reauthorization`, `discarded_mail`, `discarded_webhooks`, `media_files` and `rebuilt_payment_tasks`. Product feed links (`product_feed_links`) are bearer secrets and are not in the archive: the owner creates new links on the destination, and the feed ID rules and claims that did travel keep item IDs stable. Restore writes the private object generation beside the input ZIP. Mount that directory read-write and preserve it through opening the store.
- Supply old private key files only for the keys being changed. A restored instance keeps its authorization tombstones. A new identity requires `MERQA_STORE_ID`, re-prefixes store-owned objects, drops live payment authority, and retires external registrations. New review keys use the destination `STOREFRONT_SEALING_PUBLIC_KEY`. Keeping the identity preserves unexpired staff invitations. Restoring to a new identity revokes outstanding invitations and keeps their audit history. Customers and staff log in again. Terminal mail history survives and pending deliveries are discarded.
- Open checks the migrated schema, instance identity, dedicated `PAYMENTS_POSTGRES_DSN` and `PAYMENTS_DB_ROLE`, and the restored media against runtime storage. A failed check leaves the store closed. Web and worker startup and the separate payment process consult the same PostgreSQL fence. With `MERQA_HOST_PURGE_URL`, opening commits one store-wide purge and its River wake together, including on an otherwise idle store. Subsequent opens preserve the original timestamp and queue entries.

Exit code 0 denotes success. Invalid command arguments return 2, mismatched identities return 3, occupied targets return 4 and unauthenticated or invalid bundles return 5. Storage, connectivity and other operational errors return 1.

Schema 30 stores ordered product options, option values, variants and their selected value IDs in separate sections of `native-commerce.json`. Restore preserves those IDs and advances the option-value sequence. The custom-data member includes each native definition’s filterability and specification position. After restoring products, variants and documents, the restore transaction rebuilds `commerce.metafield_filter_values` from their facts.

Restore accepts versions 2 and 3 at the current schema version. Restore older archives with their matching engine in isolation, reconcile missing facts against verified source records, and upgrade that copy before exporting again. A previous format cannot establish that missing order annotations were empty.

In `native-commerce.json` an order carries every column of `commerce.orders`, including nullable keys with explicit nulls. Its row key is the one-element array containing its original ID. The archive preserves the merchant's `archived` flag, ordered `tags`, `guest_checkout` flag and original `business_purchase` object independently of order status. A missing column, invalid type or mismatched key invalidates the restore. The native member's restore column lists and the named exceptions in `scripts/ci/check-store-export.mjs` classify the portable columns and the values rebuilt or omitted on restore.

## Indexed transfer (version 3)

Only a disposable check accepts `--auto-format`. It tries version 2 first
and retries with version 3 only for an oversized manifest. Pin the returned
format for the stopped backup, verification and post-migration check.
The native updater enables this only if both installed and signed candidate
packages list version 3 in `archive-formats.json`. Each listed version
supports export, verification and restore at the package's own schema.
An absent file means version 2 only. Retain the original release for restore.

Before stopping the source, run `store export --check` using the intended
format. This performs a read-only snapshot, writes and authenticates a
temporary ZIP and removes it without creating a cached job. The JSON
result includes the size in bytes, store ID, format, schema and digest.
Objects are unpinned during this check. A concurrent change can require
a new check. This measurement does not replace the stopped backup.

Keep version 2 as the default for receivers that only understand an inline
inventory. Use `store export --format 3` explicitly when both ends support
indexed transfers. The cache key includes the selected version. Retrying
without the same format selects a different job namespace. Use
`store verify --in store.zip --format 3` with the source sealing key and
expected store UUID to verify the offline transfer. Check the reported job,
schema, image, format and bundle digest before restoring on an empty,
isolated target. This check cannot establish that another engine can load
the business records. Verify a real restore before retiring the source.

Version 3 keeps the 4 MiB bundle and 8 MiB outer manifest limits. The
source version selects the HMAC domain, now `merqa/store-export/v3\0`.
The bundle keeps the snapshot, sealing fields, logical member names,
byte counts and digests. Inline media and parts are null. Both manifests
carry the same `index` with `pages`, `parts`, `media` counts and the
SHA-256 of page zero. The outer digest map has only the bundle and MAC.
Each page is a regular stored ZIP entry named `index-000000.json`,
`index-000001.json`, and so on. Its JSON fields are `page` (zero based),
`next_sha256` (empty on the final page) and either `parts` or `media`.
Pages contain 256 entries except the last of each kind and are limited to
1 MiB. The combined maximum is 65,536 entries. The writer emits part
descriptors in member, instance and volume order, then the SQL snapshot's
ordered media descriptors. Names, lengths and digests follow version 2.
Verify this chain and the exact physical inventory irrespective of ZIP order.
The portable owner export uses the same index with a trusted external
receipt and flat, 8 MiB library volumes. It omits instance-only records,
the ZIP envelope and the instance key.

Current restore accepts version 2 or 3 only at the exact current schema.
Version 3 starts at schema 92. Keep a matching engine and keys with every
export. An older engine cannot load a version 3 archive. If an installed
updater cannot make its preliminary version 2 backup, leave that update
pending until an export and test restore using a compatible source-schema
tool have succeeded. Never bypass either backup.

## Final move and owner recovery

A native final move supplies `store export --out FILE --move-challenge HASH`.
The lowercase SHA-256 challenge is authenticated in `bundle.json` and also
appears as `move_challenge` in `store verify` output. Use a fresh challenge
and an unkeyed file for every move. Ordinary restore rejects a marked ZIP,
even if the sidecar was lost. Only the closed-target restore path supplies
`store restore --in FILE --move-challenge HASH` and it requires an exact
match before committing any store records. The hash identifies the handoff.
It is public and cannot authorize opening the target. Keep the source
stopped and follow the separate native handoff procedure.

For an [owner archive](merchant-admin.md#store-exit-archive), save all
downloaded files together in a private directory. Independently record the
trusted `manifest_sha256` from the authenticated owner response and the
source store UUID. A digest computed from the received files alone cannot
authenticate them. Keep the archive and its parent outside web roots.
Use an offline, empty database migrated to the exact matching schema,
without workers, active outbound delivery or live storage credentials.

```sh
merqa-server store restore-portable --in /private/download \
    --manifest-sha256 "$TRUSTED_MANIFEST_SHA256"
```

Supply the database owner's `POSTGRES_DSN`, expected `MERQA_STORE_ID` and
target `SEALING_KEY`. If sealed fields use a different source key, supply
`--previous-sealing-key-file FILE` separately. Never place the key inside
the download directory. This command accepts only the portable profile,
with the original identity. It neither consumes an instance ZIP nor
imports an instance's account and payment authority. Keep the adjacent
private object directory. Check the restore receipt and media in isolation.
The target stays quarantined. Reconfigure missing accounts and connections
and confirm exclusive write ownership before a separate `store open`.
