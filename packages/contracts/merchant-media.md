# Merchant media

## Native file identity and deletion

The library owns each file's URL and default alt text. Gallery positions belong to the product. A variant can select an image only from its own product's gallery. Clearing a gallery association clears the variant selection and leaves the file intact.

Deleting a library file requires its current version. Active product, collection, brand, store branding, content, theme, swatch and file-metafield references block deletion with HTTP 409. The response omits private record identifiers. A private reference or a theme reference can appear as an anonymous indicator. Only the current theme settings, sections and templates use library image IDs. Theme assets, historical revisions and external links do not confer storage ownership.

The delete transaction saves both the command receipt and an operation for the immutable storage key. Key reuse must wait for the prior generation to finish. The API performs storage operations outside the transaction and rechecks shared references, backend identity and storage revision. Local absence or an object-store 404 counts as a successful unlink. The API polls unfinished work every minute. Failed operations back off separately. Expired leases can be reclaimed after five minutes. A repeated delete for the same file version resumes only that generation. Storage identity mismatches require operator reconciliation before retry.

### Cleanup review

An identity mismatch or a tenth failed attempt pauses automatic cleanup and keeps the key reserved. Ordinary file-delete retries cannot override a paused operation.

With `settings.manage`, call `GET /api/v1/media-settings/cleanup` to list up to 100 paused operations. Continue with `?after=<last generation>`. Match the storage revision, backend and SHA-256 of the exact UTF-8 storage key to the original storage records. Responses exclude names, local paths and credentials.

A store user with the same permission can send `review_token` and one `decision` to `POST /api/v1/media-settings/cleanup/{generation}`.

- `retry_verified` queues a new attempt only when the original backend and revision match again. The worker repeats the verification and checks references before unlinking.
- `retain_obsolete_backend` and `retain_manually_managed` release the reservation while leaving the physical object untouched. Use the former when the old backend has been retired and the latter when an operator takes over retention.

Success returns 204 and commits the actor, generation and decision in the audit log. A stale review token or a retry against different storage returns 409. Reload the list before deciding again. Never change the key, revision or backend on an outstanding operation.

## Settings and storage

The deployment supplies the default storage backend. A merchant can configure a verified S3 destination when deployment policy allows it. File identities and references remain in the store database across storage changes. The cleanup worker checks the backend and revision recorded for each deletion before issuing any storage operation.

## Standalone merchant S3

The deployment's local volume or configured R2 and Merqa CDN serves media until a merchant destination finishes copying. The operator supplies a public HTTPS S3 endpoint, signing region, bucket, addressing mode and public HTTPS base mapped to the bucket root. Access key and secret are write-only. The API seals both with the instance sealing key. The server derives the library prefix `media/<verified store UUID>/`; request bodies cannot override it.

Before saving, the server writes fresh random challenges under `.merqa-probe/<nonce>/{private,public}` inside the library prefix. The private challenge must be inaccessible anonymously through both the S3 endpoint and public base. The public base must return the exact public challenge. Every attempted write has a corresponding delete, including writes with ambiguous responses. A cleanup error prevents persistence. Signed requests and anonymous checks require pinned public HTTPS destinations and reject redirects.

Both test and save return HTTP 422 with a stable probe error code. A failed signed write or failure to verify the private write returns `media_probe_write_failed`. A successful anonymous read of the private file returns `media_probe_private_readable`. Failure to retrieve the public challenge bytes returns `media_probe_public_unreadable`. If any attempted delete fails, `media_probe_cleanup_failed` takes precedence so the merchant can check delete permissions and remove leftover probe objects. An inconclusive private access check still refuses the configuration.

Example anonymous read resources for a policy-based bucket, with `BUCKET` and `UUID` replaced by the operator:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":[
      "arn:aws:s3:::BUCKET/media/UUID/????????????????????????????????????????????????????????????????/*",
      "arn:aws:s3:::BUCKET/media/UUID/.merqa-probe/*/public"
    ]}
  ]
}
```

The public delivery endpoint must independently enforce the private challenge restriction if it reads with its own identity. The signing principal needs GetObject, PutObject and DeleteObject on the store prefix. No object ACL or bucket listing is required.

Saving a verified destination commits its revision and the copy job together. The original backend remains authoritative during copying and after terminal failure. A checkpoint advances after checking both source and destination against the library's stored length and SHA-256. Upload publication carries the active revision; a concurrent insert can rewind the checkpoint. Final activation and library URL updates share a transaction. The migration bundle carries current and previous sealed credentials in `media-storage.json`. Restoring with a different sealing key requires re-sealing both envelopes before activation.

Admin uses `GET /api/v1/media-settings` and `POST /api/v1/media-settings/{test,save}` with `settings.manage`. Requests carry the last returned `expected_version`; `path_style` defaults to true. To restore the deployment backend, submit `mode=default` to save with empty endpoint, region, bucket, public base, prefix and CDN base, path-style enabled and no signing credentials. During the copy the old merchant credentials remain sealed in the previous profile. Successful activation clears the previous profile and leaves no merchant credentials. `backfill.scanned` counts verified distinct object keys through the durable checkpoint, and `backfill.queued` counts distinct library object keys.

## Deployment ownership

GET /api/v1/media-settings reports storage_managed when MERQA_MANAGED_MEDIA=1 and cdn_managed when the deployment provides MERQA_HOST_PURGE_URL. Absent flags mean false. These are independent of the current storage mode. Managed storage rejects both test and save with 403 before probing credentials. Existing objects and in-progress copies are preserved. The deployment must complete any migration separately before retiring an old bucket.
