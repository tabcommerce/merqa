# Custom data Admin API

Use an authenticated Admin session with permission for the owner resource.
The [generated API](openapi/admin-api.openapi.yaml) defines DTOs. The instance
and path determine resource identity. Responses use the [REST envelope](openapi/response-format.md)
and `no-store`. Keep IDs and revisions as strings and retain JSON value types.

| Admin REST | Operation |
|---|---|
| GET /api/v1/custom-data/types | types |
| GET/POST /api/v1/metaobject-definitions | definitions/list, create |
| GET/PATCH/DELETE /api/v1/metaobject-definitions/{id} | definitions/get, update, delete |
| GET/POST /api/v1/metafield-definitions | fields/list, create |
| GET/PATCH/DELETE /api/v1/metafield-definitions/{id} | fields/get, update, delete |
| GET/POST /api/v1/metaobjects | entries/list, create |
| GET/PATCH/DELETE /api/v1/metaobjects/{id} | entries/get, update, delete |
| GET/PATCH /api/v1/metafields/{owner_type}/{owner_id} | metafields/get, patch |
| GET /api/v1/custom-data/references | references |

For metaobject fields use `owner_type=metaobject` with `owner_definition_id`.
Native fields use resource type and namespace. Page with `first` and `after`.
Search entry handle or display name by prefix and filter by status. Changing
definitions resets query, status and cursor.

## Editing

Send `idempotency_key` and `expected_schema_revision` on writes and
`expected_revision` on updates and deletes. Retry uncertain results with the
identical command. Preserve field paths and `merqa_custom_data_*` errors.
Audit operation, identity, modified field keys, versions and outcome only.
Exclude values, labels, descriptions and free-form error contents.

Manage definitions under **Settings → Custom data** and entries under
**Content → Metaobjects**. Select references by name within the allowed definitions.
Creating a draft target leaves the source edit pending. Store references by identity.
Keep lists ordered, preserve exact JSON numbers and distinguish null, empty arrays,
empty objects, false and removal. Reject duplicate keys and malformed JSON.
Keep rich text as structured content.

Isolate drafts by owner type and ID. Create a native owner before attaching fields.
A new field definition takes effect immediately. Accept the refreshed schema only
if the owner revision still matches. Preserve pending edits on conflict. For multi-step
saves retain confirmed versions and retry only incomplete commands. File metadata
edits do not load a metafield form.

## Atomic definition saves

An optional `fields` snapshot has 0–100 fields. Omission preserves existing fields.
Include key, name, value type and editable options. Existing fields also require
ID and expected revision. Derive ownership and namespace from the parent and order
from array position. Existing key, type and cardinality are immutable. Reject
removal of a field with any stored value, including JSON null.

`display_name_field_key` requires a snapshot and excludes `display_name_field_id`.
It can select a new single-line or ID field. An empty key selects the handle.
Validate the final set before saving targets, fields, display name and definition
together. Advance the schema and record one definition change. Return the complete
snapshot. Tightening constraints has a synchronous limit of 1,000 documents.

## Context documents

`GET/PATCH /api/v1/custom-data/contexts/{owner_type}/{owner_id}` reads or updates
an independent sparse override document. GET query and PATCH body select `market`
and `locale` (empty market = global language; empty locale = market override;
at least one required).
Read returns revision, schema_revision, source_revision, values, effective,
fields and source_digests/outdated. A write supplies the ordinary idempotency,
schema and document revisions plus expected_source_revision and set/unset
operations. Source changes conflict before writing. Null/empty values remain
explicit values; unset restores inheritance. Definition and type capabilities
govern eligibility. Base → market → global language → market language is the
resolution order. Language digests use the effective market source; stale
translations remain visible with an outdated marker. Private references never
become public through an overlay. Context reference edges use their document ID.

## Smart collection conditions

A definition has no switch for this: a collection's conditions offer every product metafield of a type the engine compares (text, text list, integer, decimal, true/false, date). Rules: [custom-data-filters.md](custom-data-filters.md#smart-collection-conditions).

## Product and variant discovery

Creation and update capabilities include `public`, `filterable` and `position`.
Use schema and field revisions even when changing only one option. Discovery state
is `private`, `disabled` or `ready`. Add only ready filters. Keep or remove existing
unavailable filters without blocking unrelated saves. Deleted definitions disappear
from `available_filters` while saved keys and labels remain in `filters`.

Specification positions range from 0 to 65535. Omitted or null on create means
unlisted. On PATCH omission preserves, null removes and zero selects the first
position. Discovery order is independent. Metaobject fields follow definition order.

## Product option references

When `GET /api/v1/custom-data/types` returns `product_option_references: true`,
each product option value can reference one active metaobject entry. Product
create and update accept `metaobject_id` as a decimal ID string. An empty
string disconnects it. Omitting it preserves a retained value's reference.
The product read returns the ID for linked values. Variants share the link
through their selected value ID. Renaming or reordering values preserves it.
New links to missing, deleted or draft entries fail the product write with
422. The link carries no entry fields and grants no storefront access.

An option value can instead send a built-in `standard_color` key. The first
use creates a private `merqa_color` definition with label and hex text fields
and materializes only the selected colors in the same transaction as the
product. Further uses share active entries by handle. No product label is
overwritten. Removing a link keeps the entry. Entries referenced by options
cannot be deleted until disconnected.
