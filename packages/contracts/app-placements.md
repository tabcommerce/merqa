# External app placements

Installation alone changes no page. The owner places files from a local,
approved [app release](app-extensions.md). No render or preview calls an app.
Placements refer to an installation UUID and a release-relative path. They
follow updates and rollbacks of that release. They never change a theme file,
static checkout content or app data.

## Theme settings

A theme owns the enabled state, settings, order and location of its app
embeds and blocks. Saving these settings updates that theme only. On an
unpublished theme this prepares the theme for publication without affecting
the current storefront. Switching themes selects the destination's settings.
A disabled embed retains its values. The checkout slot is independent.

The owner API stages a draft and commits it with the current theme revision.
Only changes to the committed configuration create a new theme revision.
A copy or theme update inherits that configuration, including disabled
instances, with independent history. Restoring a saved revision uses its
configuration. Older revisions without a snapshot have no inferred settings.
An unpublished edit, a rollback point and request receipts never transfer.
Installation references are local to the store. They are not accepted from
theme uploads or exposed in downloadable theme files.

## Owner API

All routes below require an active owner session and return private,
non-cacheable data. The base is `/api/v1/external-apps`. A slot is an existing
theme's canonical UUID or the literal `checkout` for hosted checkout.

- `GET /extensions` returns a catalog ordered by installation and path.
  Each entry gives `installation_id`, `version`, `sequence`, `path`, and
  eligible `targets`. A block may include a companion `schema` from
  `schema/<name>.json`. Filter by `target` and optionally `template`.
- `GET /placements/{slot}` returns `revision`, `draft`, `published` and
  `can_rollback`. The initial revision is zero and both arrays are empty.
- `POST /placements/{slot}` accepts `expected_revision`, `idempotency_key`
  (1–128 printable ASCII characters without spaces) and `action`.
  For `save`, include the complete ordered `draft` array, using `[]` to clear.
  For `publish` or `rollback`, omit the array. Publishing promotes the saved
  draft and keeps one previous publication. Rollback restores that publication
  to both arrays and consumes it. The response matches GET. A successful
  mutation increments the revision and records a content-free audit event.
  Retrying the latest identical request returns its result. Reusing its key
  with a different request, a stale revision or a missing rollback point
  gives 409. Older retries cannot overwrite a newer revision.
- `POST /placements/{slot}/preview` accepts `target`, optional `template`
  and optional `draft` (otherwise the saved draft). It returns an ordered
  array of matching `placement` records and, for checkout only, `text`.
  It exposes no Liquid or live order data. It makes no writes and starts
  no checkout or payment. No storefront parameter grants draft access.

Example theme save request

```json
{
  "action": "save",
  "expected_revision": 0,
  "idempotency_key": "edit-42",
  "draft": [{
    "id": "product-help",
    "installation_id": "9c972c2d-02e4-4ba3-bec8-b758fa15dba5",
    "path": "blocks/help.liquid",
    "target": "theme.block",
    "template": "product",
    "section": "main",
    "index": 2,
    "settings": {"labels": ["Contact us"], "visible": true}
  }]
}
```

The slot holds up to 32 instances with unique IDs. Set `disabled` to retain
settings while hiding an instance. Array order resolves ties. Request bodies
are limited to 64 KiB. Theme settings accept arbitrary JSON properties up to
8 KiB per instance. A theme block uses any public template name, an optional
section ID and a zero-based insertion index. Without a section it sits at the
template level. A `theme.embed` takes no template, section or index and uses
`position` of `head` or `body_end`. Both targets use `blocks/*.liquid`.
Hosted checkout accepts `checkout.summary`, `checkout.shipping` and
`checkout.thank_you` for `checkout/*.txt` only, with no template, settings
or position fields. Incompatible targets and unavailable files fail validation
(422). A missing theme returns 404. An absent or non-owner identity returns
401 or 403 respectively.

## Rendering

A renderer advertises `app_extensions_version: 1` or `2` in its startup description.
Only then may a public page or section render request carry `app_extensions`.
It is a request-scoped batch of ordered `placements` and a `packages` map
keyed by installation ID. A package carries a release sequence, version,
asset URL and theme files. Resolve files only inside the current package.
The batch is independent of the reusable theme snapshot and never part of
public API output. Older workers receive unchanged requests. Private pages,
checkout and preview URLs cannot request this batch.

For version 2, a completed page may return `rendered_packages`, a list of
up to 32 distinct installation IDs whose placements produced nonblank
output retained in the page. Omit failed or skipped placements. Never keep
this list with a reusable snapshot. Sections cannot change the document CSP.
Version 1 renders markup without adding script sources.

For each reported ID, the host requires a matching enabled placement and
package from the same request. It resolves the [signed asset directory](app-extensions.md)
locally and adds it to that public HTML response’s `script-src`. The worker
cannot supply URLs. Unreported packages, previews and pages retried without
extensions add no sources. Duplicate directories count once. In published
placement order, skip directories that would exceed the 4096-byte budget
for additional sources including separators.

`GET /api/storefront/v1/checkout/notices?target=checkout.shipping` returns
only the ordered plain-text notices for that location. Render them as text.
There are no order, identity, payment or pricing inputs.

Resolution rechecks the active grant and release against published
placements. A missing file or unavailable installation hides its instances.
Reinstallation has a fresh UUID. Old references remain visible to the owner
for cleanup and never bind to the new installation. Theme deletion removes
its placement history. Treat lookup failures as an empty extension area and
preserve native page and checkout behavior.
