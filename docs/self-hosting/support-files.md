# Private support attachments

Applies to: Both

Support is disabled by default. Disabling it blocks visitor reads, downloads and new messages. Visitors with their existing cookie can still erase their conversations. To connect a merchant agent, see [Support agents](support-agent.md).

Merqa stores attachment bytes separately from PostgreSQL. The database holds the file ID, ownership, size, type, checksum and expiry. The server checks access before returning a file. Never serve the support directory or bucket through a public static host, a product CDN or an anonymous bucket policy.

## Disk storage

Disk storage uses `<ASSETS_DIR>.private/support/<store UUID>/`. For example, the Docker image uses `/var/lib/merqa/assets.private/support/`. Mount the parent data volume across restarts and allow the store process to create private files. Give the API, storefront, worker and export and restore commands the same settings and access to the same volume. Monitor free disk space.

Leave all five `SUPPORT_S3_*` settings empty. With unmanaged media this selects disk by default. With `MERQA_MANAGED_MEDIA=1`, the default requires the primary private R2 bucket. To keep attachments on a persistent volume instead, set `MERQA_SUPPORT_STORAGE=private-disk` and supply `ASSETS_DIR`. This leaves managed media enabled. Do not combine this setting with a managed primary R2 bucket or any `SUPPORT_S3_*` value. Any other nonempty value of `MERQA_SUPPORT_STORAGE` blocks attachment operations.

## Private object storage

For unmanaged media, leave `MERQA_SUPPORT_STORAGE` unset and set all five variables in the server environment. Docker Compose installations can set them in [the installation environment file](configuration.md#docker-compose) and recreate the store container.

| Variable | Value |
| --- | --- |
| `SUPPORT_S3_ENDPOINT` | HTTPS origin for the S3-compatible service, without the bucket or a path |
| `SUPPORT_S3_REGION` | Signing region, for example `us-east-1` or `auto` for Cloudflare R2 |
| `SUPPORT_S3_BUCKET` | Private bucket with public access disabled |
| `SUPPORT_S3_ACCESS_KEY_ID` | Access key scoped to the store's support prefix |
| `SUPPORT_S3_SECRET_ACCESS_KEY` | Matching secret, available only to the server |

The server signs path-style requests. Grant get, put and delete access to `support/<store UUID>/*`. Keep this prefix separate from public media and staging cleanup rules. Incomplete configuration and remote failures block attachment operations. Merqa never retries those operations on disk.

Changing storage settings alone does not copy files. Before switching, stop writes, copy the store prefix with the same file IDs, verify the files against the database checksums and change all roles together. Back up the private files alongside the matching database. Account for object version history and backup retention when deleting expired files.

## Upload limits

The store shares a 512 MiB daily upload allowance across customers, staff and bots. PostgreSQL tracks it across restarts and replicas. Each reservation counts the larger of the incoming and processed file sizes, including failed storage writes. A completed request retried with the same key and contents does not reserve space again. At the limit, uploads return 429. Text still works. A new allowance starts at midnight UTC.

Owners can check usage and update the limit using the [capacity API](../../packages/contracts/merchant-admin.md#support-retention-and-capacity). The warning starts at 80% of the daily allowance. The 30-day history includes logical message and file sizes sampled by the worker. Allow separate space for database indexes, backups and object versions.

A file must be at most 5 MiB before and after processing. JPEG and PNG images up to 8192 pixels per side and 12,582,912 pixels in total are decoded and re-encoded to remove metadata and trailing data. The server uses qpdf to validate PDF structure and serves files as downloads. Linux requires prlimit and a writable shared memory directory at `/dev/shm`. Encrypted documents, object streams and common active elements are rejected. Treat PDFs as untrusted documents. Format checks cannot detect every malicious file.


## Retention and recovery

Text and control records expire after 90 days by default. Choose 30, 90, 180 or 365 days. Files expire after 30 days. Preview a shorter window before confirming it. Extending the window cannot bring expired messages back. Reads enforce expiry even while the worker is offline. Run the worker to reclaim storage and retry failed deletions. Unattached uploads are reclaimed after an hour. Keep the same storage configuration until existing files have been moved or expired. Updating the environment does not copy existing objects.

A store export carries unexpired messages and referenced attachments. The restore process verifies the file checksum and writes the bytes through the destination's private storage configuration. Restored conversations have fresh visitor credentials and callback subscriptions must be set up again. Protect exports and backups separately, since deleting a conversation cannot modify a previously downloaded copy.
