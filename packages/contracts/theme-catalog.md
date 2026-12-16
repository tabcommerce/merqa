# Theme catalog and storage

## Signed directory

Base ships with the server. Other themes download only on explicit installation
or update. The store reads the [signed directory](external-apps.md#10-signed-directory)
at `MERQA_APP_DIRECTORY_URL`. A version 1 payload may include this member.

```json
{
"themes":[{"id":"uuid","handle":"maison","name":"Maison","description":{"en":"…","zh-CN":"…"},
 "demo_url":"https://…","cover":{"url":"https://…/directory/v1/files/<sha256>","sha256":"…","media_type":"image/jpeg","size":81234},
 "release":{"id":"uuid","sequence":3,"version":"1.2.0","notes":{"en":"…"},"min_schema":45,
 "package":{"url":"https://…/directory/v1/files/<sha256>","sha256":"…","size":1234567}}}]
}
```

Entry UUIDs, handles and release UUIDs are unique. Use HTTPS files and lowercase
hex SHA-256. Optional covers allow PNG, JPEG or WebP up to 4 MiB. Select descriptions,
notes and copy names by staff locale or Accept-Language. Try the full tag, base
language, English and finally the first sorted locale.

`GET /api/v1/theme-catalog` and `GET /api/v1/theme-catalog/{id}` return the
signed sequence as `generation`. If the schema is below `min_schema`, set
`requires_upgrade` and disable writes.

| Failure | Response | Client action |
|---|---|---|
| Incompatible schema | 409 `theme_engine_upgrade_required` | Upgrade Merqa |
| Changed release or generation | 409 `theme_catalog_changed` | Reload |
| Directory unavailable | 503 `theme_catalog_unavailable` | Keep local library usable and offer retry |
| Download, size or digest failure | 503 `theme_download_failed` | Retry download |

The Admin receives same-origin `image_url` values. Serve covers at
`GET /api/v1/theme-catalog/{id}/cover/{sha256}` with an authenticated session
and `themes.read`. Resolve the current signed entry and digest or return 404.
Validate length, hash and image type. Serve original bytes with the signed MIME type,
nosniff, digest ETag and `Cache-Control: private, max-age=31536000, immutable`.
Use a placeholder on failure. Browsing fetches only metadata and requested covers.

## Provenance and writes

- A release has an immutable UUID, sequence and unique version within its entry.
  Track the ZIP hash and size separately from the canonical manifest hash.
  Only verified releases may become current. Delisting disables new installs and
  updates while existing copies keep working.
- Installation creates a new unpublished theme, an immutable revision and a
  release reference. Copies and restores inherit provenance at the sampled
  revision. ZIP imports and CLI creations have no official source. Names, versions
  and matching hashes do not confer provenance.
- Require `themes.read` for browsing and `themes.write` for changes. Devices can
  access only authorized targets. Lock the store before the theme or schedule.
  Limit the library to 20 themes. New stores publish Base.
- `GET /api/v1/themes/capabilities` exposes `development_enabled` for imports and
  uploads and `catalog_enabled` for the directory. A configured directory enables
  the catalog unless `THEME_CATALOG_ENABLED=false`. With no `starter_release` copy,
  the response includes `starter` name and version. `POST /api/v1/themes` with
  `{"source":"starter"}` adds an unpublished Base independently of the directory.
- Bind operation keys to request digests. Replay identical successes and reject
  changed requests with 409. Check listing, release and generation before commit.
  Download only the signed package URL without redirects, verify bytes and digest,
  then validate the ZIP. Keep network and storage calls outside transactions.
- Bound compressed and expanded ZIPs to 64 MiB each. Enforce development manifest
  limits and reject links, special files, traversal, duplicates and case collisions.
  Catalog archives alone may contain one decodable `listing/cover.png`, `.jpg` or
  `.jpeg` up to 4 MiB. Exclude it from files, manifest hash, installation and copies.
- Deletion requires the reviewed version and exact schedule ID. Reject live
  themes. Remove eligible pins and the confirmed schedule while preserving receipts.
  Updates perform a three-way merge of the source release, current edits and a newer
  release of that entry. Return an unpublished copy with conflicts and resets.

## Snapshots

After publication, save, import, install, copy or update, Jobs coalesces
`theme_snapshots` work. Jobs starts local Chromium in an isolated profile with a
short-lived [preview session](admin-host.md) to capture a 1280 × 800 desktop
image outside the transaction. Reject blank or incorrectly sized frames. Store a private JPEG at
`snapshots/<sha256>/<generation>` and remove the temporary session after commit.

In the absence of a configured private backend, API and Jobs share the
`snapshots` directory under `<ASSETS_DIR>.private`, outside the public asset
tree. Local snapshot cleanup can retire only snapshot generations. This does
not change where the store keeps theme source files.

Theme list and detail responses include `catalog_source.image_url`, `demo_url`,
`snapshot_url`, `snapshot_state` and `snapshot_version`. Read private snapshots
via `GET /api/v1/themes/{theme_id}/snapshot` with `themes.read`. Send a private
300-second cache lifetime, nosniff and ETag. Fall back to the catalog or Base
example image, then a placeholder. Stop polling when state is `unavailable`.

## Object lifecycle

PostgreSQL holds manifests and default `theme_blobs`. Public assets use content
hashes under `ASSETS_DIR`. A release may omit `package_object_id` when only the
ZIP digest is retained. Private keys use `objects/<sha256>/<generation>` and
`packages/<sha256>/<generation>`. Verify length and hash by reading back staged
objects. Authorize access by store, revision and path. A valid intent and verified
generation are required to commit.

Serialize collection and reference attachment per generation. Protect active
read leases, current and historical revisions, releases, uploads, previews and
fonts. Reconcile uncertain deletions before retrying. Private preview overlays
carry a PostgreSQL reference, sequence and expiry. Verify backfill before switching
storage. Freeze writes and reconcile newer bodies before rolling back.

### Store theme object writes

Editor saves validate the store, file hashes, proposed content and required capabilities before staging. ZIP imports check library capacity before staging and again at commit. Whole-package imports and CLI commits share two FIFO processing slots, at most one waiting or active request per store. A ZIP waits before its body is read.

Each store may reserve 20,000 new private theme objects and 1 GiB of new content per UTC day across saves, imports, CLI transfers, preview overlays and other store-scoped staging. Existing generations are free. A batch exceeding either limit fails atomically with HTTP 429 `theme_object_write_limit`. `Retry-After` and `error.details[].details.retry_after` contain the seconds until the next UTC day according to PostgreSQL. An admitted new generation consumes budget even if storage subsequently fails.

ZIP imports and CLI commits wait up to 3 seconds for the two shared FIFO slots. On admission timeout ZIP returns HTTP 429 `theme_import_busy`, and CLI commit returns HTTP 429 `theme_upload_busy`. ZIP processing after admission has a 100-second deadline. CLI commit has a 13-second total service deadline within the CLI client’s 15-second HTTP timeout. A processing deadline returns HTTP 503 `theme_storage_unavailable`; retry using the same operation ID.
