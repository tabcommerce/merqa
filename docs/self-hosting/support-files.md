# Private support attachments

Applies to: Both

Support is disabled by default. Disabling it blocks visitor reads, downloads and new messages. Visitors with their existing cookie can still erase their conversations. To connect a merchant agent, see [Support agents](support-agent.md).

Merqa stores attachment bytes separately from PostgreSQL. The database holds the file ID, ownership, size, type, checksum and expiry. The server checks access before returning a file. Never serve the support directory or bucket through a public static host, a product CDN or an anonymous bucket policy.

## Disk storage

Leave all five `SUPPORT_S3_*` settings empty to use the persistent directory `<ASSETS_DIR>.private/support/<store UUID>/`. For example, the Docker image uses `/var/lib/merqa/assets.private/support/`. Mount the parent data volume across restarts and allow the store process to create private files. When running roles separately, give the API, storefront and jobs the same storage settings and access to the same volume. Monitor free disk space.

## Private object storage

Set all five variables in the server environment. Docker Compose installations can set them in [the installation environment file](configuration.md#docker-compose) and recreate the store container.

| Variable | Value |
| --- | --- |
| `SUPPORT_S3_ENDPOINT` | HTTPS origin for the S3-compatible service, without the bucket or a path |
| `SUPPORT_S3_REGION` | Signing region, for example `us-east-1` or `auto` for Cloudflare R2 |
| `SUPPORT_S3_BUCKET` | Private bucket with public access disabled |
| `SUPPORT_S3_ACCESS_KEY_ID` | Access key scoped to the store's support prefix |
| `SUPPORT_S3_SECRET_ACCESS_KEY` | Matching secret, available only to the server |

The server signs path-style requests. Grant get, put and delete access to `support/<store UUID>/*`. Keep this prefix separate from public media and staging cleanup rules. Incomplete configuration and remote failures block attachment operations. Merqa never retries those operations on disk. Managed stores require the private R2 backend.

Changing storage settings alone does not copy files. Before switching, stop writes, copy the store prefix with the same file IDs, verify the files against the database checksums and change all roles together. Back up the private files alongside the matching database. Account for object version history and backup retention when deleting expired files.

## Upload limits

Each storefront process accepts up to 512 MiB of incoming visitor file data per UTC day. Upload retries count toward the limit. The counter resets at midnight UTC or on process restart. Replicas have separate counters. Use a storage provider quota to enforce a hard limit across restarts and replicas. Text remains available when the file budget runs out.

A file must be at most 5 MiB before and after processing. JPEG and PNG images up to 8192 pixels per side and 12,582,912 pixels in total are decoded and re-encoded to remove metadata and trailing data. The server uses qpdf to validate PDF structure and serves files as downloads. Linux requires prlimit and a writable shared memory directory at `/dev/shm`. Encrypted documents, object streams and common active elements are rejected. Treat PDFs as untrusted documents. Format checks cannot detect every malicious file.


## Retention and recovery

Text and control records expire after 90 days and files after 30 days. Reads enforce expiry even while the worker is offline. Run the worker to reclaim storage and retry failed deletions. Unattached uploads are reclaimed after an hour. Keep the same storage configuration until existing files have been moved or expired. Updating the environment does not copy existing objects.

A store export carries unexpired messages and referenced attachments. The restore process verifies the file checksum and writes the bytes through the destination's private storage configuration. Restored conversations have fresh visitor credentials and callback subscriptions must be set up again. Protect exports and backups separately, since deleting a conversation cannot modify a previously downloaded copy.
