# Metafields and metaobjects

A metafield attaches a typed value to a resource. A metaobject is a reusable
entry with a definition, handle, lifecycle and typed fields. References store
identity, so changing a shared entry updates every reader. The store's PostgreSQL
database owns definitions, values, references and indexes.

## Current capabilities

Consult `GET /api/v1/custom-data/types` for supported combinations. The wider type
and query vocabulary below describes semantics where enabled. Reject unsupported
operations explicitly. The [Admin API](custom-data-admin.md), [public rendering](custom-data-storefront.md)
and [filter contract](custom-data-filters.md) describe the available surfaces.

- Native owners are `product`, `variant`, `collection`, `customer`, `order`,
  `draft_order`, `company`, `company_location`, `location`, `transfer`, `page`,
  `blog`, `article`, `market`, `shop` and `file`. Pass the native ID as a string.
  Use the stable key for markets, `0` for the shop and positive decimal strings
  for numbered records. Customers always expose `metafield_owner_id`, independent
  of sign-in. Echo the edit token for customers and markets.
- Native owners use a shared type catalog. Validate choices against the definition,
  enforce unique IDs within the definition, and constrain references to existing
  records of the permitted types. Mixed references use the allowed set of
  metaobject definition IDs. Customer, company and order references are private.
  App-owned fields retain the narrower app contract.
- Namespace and key each match `^[a-z][a-z0-9_]{0,63}$`. The `app_` prefix belongs
  to [external apps](external-apps.md#9-app-metafields). App fields are private,
  excluded from translation, filtering, specifications and collection rules.
- Product and variant definitions support `public`, `filterable` and nullable
  `position` (0–65535). Omitted position on update preserves it. Null removes it.
  Zero is a real position. Metaobject fields follow definition order.
- Only the authenticated customer can see their enabled single-line text fields.
  Order fields remain private. Removing the order, customer association or billing
  email clears corresponding order documents, invalidates receipts and releases
  usage. Customer erasure includes associated order fields.

## Persistence and edits

`commerce.metaobject_definitions`, `commerce.custom_field_definitions` and
`commerce.metaobject_entries` hold object schemas and entries. Native definitions
in `commerce.native_field_definitions` are unique by owner type, namespace and key.
`commerce.native_metafield_documents` holds one document per owner, keyed by
namespace then field. Entry `values_json` uses field keys directly.
`commerce.custom_data_commands` holds idempotent receipts. Public projections
are rebuildable. See [storage and recovery](commerce-v2-custom-data.md) and
`custom-data.json` in the [store bundle](merchant-admin.md).

A reference stores only the target kind and ID. An entry can reference several
ingredients without duplicating them.

```json
{
  "name": "Soothing formula",
  "ingredients": [
    {"kind":"metaobject","id":"201"},
    {"kind":"metaobject","id":"202"}
  ]
}
```

Use `set` with namespace, key and value or `unset` with namespace and key.
Entry fields have an empty namespace. Omission preserves a field. Empty strings,
zero, false, empty arrays and JSON null are distinct from removal. Reject duplicate
operations and unknown fields. Lock the document, check revisions, merge operations,
validate the entire result and persist once. Return 409 on conflict.

An absent owner document starts at revision zero. Enforce uniqueness on creation
and retain an empty document with a new revision when cleared. Draft entries can
lack required fields. Supplied values must always be valid. Active entries must
satisfy every required field.

## Type vocabulary

| Type | Encoding and checks | List |
|---|---|---|
| `single_line_text_field` | Escaped text without line breaks, up to 255 characters | Yes |
| `multi_line_text_field` | Plain text with line breaks | No |
| `rich_text_field` | Structured JSON with allowlisted nodes, marks and attributes. Render sanitized HTML only. | No |
| `number_integer` | Signed 64-bit decimal integer string | Yes |
| `number_decimal` | Decimal string, up to 26 integer and 12 fractional digits, no implicit rounding | Yes |
| `boolean` | JSON boolean | No |
| `date` | Valid calendar date in YYYY-MM-DD format, no timezone conversion | Yes |
| `date_time` | RFC 3339 with timezone, normalized to UTC | Yes |
| `color` | Hex RGB expanded to `#rrggbb` | Yes |
| `url` | Context-validated HTTP, HTTPS, mailto, tel or sms URL | Yes |
| `link` | Text and URL in `{text,url}` | Yes |
| `money` | `{amount,currency_code}` with decimal string at currency precision | No |
| `rating` | Decimal strings `{value,scale_min,scale_max}` within scale | Yes |
| `id` | Unique bytewise per field, single line up to 255 characters | No |
| `json` | Valid JSON including null, without implicit reference or HTML interpretation | No |
| `language` | Supported store locale | No |

Count Unicode code points and UTF-8 bytes. Defaults are 64 KiB for text, 2,048
bytes for URLs and 128 KiB for rich text or JSON. Reject duplicate keys and
nonstandard numbers. Canonical serialization preserves array order. Render rich
text through controlled formatting only. Reject executable markup and arbitrary
embeds.

Measurements use `{"value":"2.5","unit":"kilograms"}` with decimal precision.
Only accept units from the type catalog. Keep the original unit and use normalized
values for comparisons. Measurement families support lists where enabled.

- area, dimension, distance, duration, volume
- weight, mass_flow_rate, volumetric_flow_rate
- speed, rotational_speed, temperature, pressure, concentration
- voltage, electric_current, electrical_resistance, capacitance, inductance
- energy, power, thermal_power, battery_charge_capacity, battery_energy_capacity
- illuminance, luminous_flux, sound_level
- antenna_gain, frequency, data_storage_capacity, data_transfer_rate, display_density, resolution

### References

Validate the target in this database and verify kind, owner visibility and any
parent product. File references must satisfy the permitted media types. Customer
and order references are private. A `metaobject_reference` allows exactly one
definition. A `mixed_reference` allows 1–16 definitions and requires an `on_type`
branch for each selection. Lists preserve order and reject duplicate targets.
Company and taxonomy-value references are unsupported.

Allow self-references and cycles but traverse only declared paths. Before deletion
recheck incoming edges under lock. Other live entries must release references
first. Self-reference alone does not block deletion. Keep tombstones and never
reuse IDs. Missing theme targets resolve empty.

### Definition changes

Keys, namespace, owner scope, type and cardinality are immutable. Labels, descriptions
and ordering can change. Validate existing values before tightening rules, requiring
fields or narrowing targets. Reject deletion while entries, values or definitions
still depend on a field or type. Enforce ID uniqueness through a ready unique index.
Persist content, derived names, affected indexes and edges in the same transaction.

## Queries and pagination

Admin searches one definition by display name or handle prefix and optional status.
Normalize search keys with NFC and case folding and break sort ties by ID. Only
enabled and ready fields can filter. The public API never exposes arbitrary JSON
paths, joins or Admin search privileges.

- Text, ID, color and language support `eq` and `in`. Numeric and temporal values
  add `gt`, `gte`, `lt` and `lte`. Booleans use `eq`. Use `exists` to distinguish
  absent fields from explicit false, zero and empty strings.
- Use `eq_ref` for one reference and `contains_ref`, `contains_any_ref` or
  `contains_all_ref` for lists. Scalar lists use `contains_any` and `contains_all`.
  One element must satisfy every bound in a range. Reject empty conditions.
- Bound `all` and `any` trees to four levels and 20 leaves. Ordinary filters
  stay on the owner. Declared multi-hop filters allow at most two visible,
  indexed hops. Apply filters and deduplicate owners before pagination.
- Query visible projections only. Enforce access on each hop before sorting,
  counting or filtering. Hidden scalar targets become null. Omit hidden list
  elements while preserving order. A missing or inaccessible root returns 404.
- Default `first` to 24 and cap it at 50. Request exact totals with `include_total`.
  Read nodes and counts from one snapshot. Bind cursors to sort key, ID, filter,
  schema, index and context. Restart after `cursor_invalid`. Use a complete previous
  index generation or return `index_not_ready` while rebuilding.

## Rendering and localization

Use bounded selections for current resources, explicit entries and queries.
Batch reads by kind and depth and reuse shared targets without expanding cycles.
Liquid receives preloaded values and `system` properties such as ID, type, handle
and URL. Declare dynamic keys and list windows ahead of time. Never issue a network
request from a template getter. For example, given a matching data declaration,

```liquid
{% assign formula = product.metafields.custom.formula.value %}
{% if formula %}
  <h2>{{ formula.name.value | escape }}</h2>
  {% for ingredient in formula.ingredients.value %}
    {{ ingredient.name.value | escape }}
    {{ ingredient.supplier.value.name.value | escape }}
  {% endfor %}
{% endif %}
```

Store sparse overrides for eligible fields. Apply base, market, global language
and market language in order. Translate whole field values and lists. Keep source
digests and mark stale translations without discarding valid text. Unsetting an
override restores inheritance. Market overrides never change product prices.

Public active entries with online pages can resolve at `/pages/<type>/<handle>`
with market prefixes. Check path conflicts, templates, redirects, canonical URLs,
hreflang and sitemap membership. Unpublish with a 404 and invalidate cached pages.
Use `no-store` for declared dynamic plans, including hidden roots, and `noindex`
for previews. Bind preview access to the store, theme, scope and expiry.
See [native field caching](custom-data-storefront.md) for automatic projections.

## Limits and errors

| Resource | Upper bound |
|---|---|
| Fields per definition or elements per list | 100 |
| Entry or owner document | 256 KiB |
| PATCH | 100 operations and 256 KiB |
| Page | 50 entries |
| Graph | 5 hops, 500 distinct resources, 2,000 selected fields |
| Query plan | 8 roots, 2 MiB response, 2 seconds within the request deadline |

Report `invalid_query` (400), authentication and permission errors (401/403),
`not_found` (404), `edit_conflict`, `schema_changed`, `reference_in_use` or
`cursor_invalid` (409), `invalid_field`, `unsupported_type`, `unsupported_operation`
or `query_budget_exceeded` (422), `index_not_ready` (503) and `source_timeout`
(504). Never expose private identifiers or content in public errors.

## Draft orders and company purchases

Set `copy_to_order` on an order or draft order definition to pair it with the same namespace and key on the other resource. The server creates a missing counterpart and checks the type, list setting, choices and reference targets of an existing one. Both definitions report the setting. A mismatch aborts the entire write. Turning it off keeps the definitions. Only future conversions are affected.

When an approved draft becomes an order, the transaction transfers opted-in values, retires draft receipts and releases unused storage. An incompatible unique ID blocks conversion. Cancelling or retrying a request cannot publish a second order.

A company location can assign customer profiles to ordering or location administration. Purchases require a signed-in buyer with a current assignment. The account history lists a buyer's own orders and orders at locations they administer. Payment links and cancellations remain restricted to the original buyer.

The location policy holds the catalog, net days, review requirement and shipping destination. A zero term takes payment at checkout unless review is required. A positive term creates an unpaid order. Review creates an unpaid draft without decrementing stock. The purchase retains the location, company name, catalog, terms and purchase order number. Changing the location policy does not rewrite existing orders.
