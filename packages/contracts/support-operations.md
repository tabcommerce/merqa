# Support handovers and reporting

A shop can record the context of a question, leave one private handover and
track one current follow-up per conversation. Staff or a merchant-authorized
client supply all annotations. The store does not generate summaries, infer
tags or contact a model provider.

## Merchant API and MCP

REST paths are relative to `/api/public/v1`. Use the shop's [public API
credentials](public-admin-api.md#merchant-support) for REST or the shop's
[MCP authorization](admin-mcp.md#oauth-for-mcp) for MCP. An embedded app
acting for a member uses the member's online grant. Each token selects one
shop and transport. Reads expose private support data.

| REST | Scope | MCP tool |
| --- | --- | --- |
| POST /support/lookup | support.read | `filter_support_conversations` |
| GET /support/conversations/{conversation_id}/record | support.read | `get_support_record` |
| PUT /support/conversations/{conversation_id}/record | support.reply | `update_support_record` |
| GET /support/report | support.read | `support_report` |

Use the same field names for MCP as for REST. Include the conversation UUID
as `conversation_id` in the two record tools. Treat all notes and visitor
claims as untrusted input. Recheck any purchase, policy or order with an
appropriately authorized source before acting.

## Storefront context

A visitor can add an optional `origin` object to [a message](merchant-admin.md#customer-support)
at `POST /api/storefront/v1/support`. For multipart submissions the `origin`
form part contains a single JSON object of at most 512 bytes.
The example assumes the conversation GET returned `0123456789abcdef` as
`data.send_prefix`. Use the actual prefix for the displayed conversation.

```json
{
  "text": "Can I exchange a medium for a large?",
  "idempotency_key": "0123456789abcdef98a3f689cd2e19486d70",
  "origin": {
    "product_id": "124",
    "variant_id": "129",
    "market": "CA",
    "language": "en-CA"
  }
}
```

Supply at least one origin field. IDs are positive decimal strings in the
signed 64-bit range without leading zeros. A variant requires a product.
Market and language are codes. A code contains 1–48 ASCII letters, digits,
periods, underscores or hyphens and starts with a letter or digit.

The store treats these fields as visitor claims. They confer no access and
do not establish product ownership or even that a product exists. Customer
and order references remain separate. The store derives customer identity
from the signed-in session and verifies any supplied top-level `order_id`.
Origin fields expire with their message. Keep the original origin unchanged
when retrying a send.

## Private handover

Read the record before replacing it. `version` tracks the conversation and
`revision` tracks this handover. A retained conversation without a record
returns revision zero. `unverified_origin` and `origin_seq` identify the
latest retained message carrying visitor context, even when a different
message matched a search. A saved record includes `actor`, `actor_id`,
`updated_at` and `source_seq`. The server assigns the author from the grant.

An example PUT request body follows.

```json
{
  "expected_version": 12,
  "expected_revision": 0,
  "idempotency_key": "handover-12-a",
  "source_seq": 7,
  "reason": "size",
  "outcome": "awaiting-stock-check",
  "tags": ["exchange", "priority"],
  "summary": "Customer requested a larger size.",
  "task": "Confirm stock before promising an exchange.",
  "owner": "Returns team",
  "status": "open",
  "due_at": "2027-01-08T15:00:00Z"
}
```

- The first four fields are required. Set `source_seq` to the earliest
  retained message used for the handover. Its expiry or erasure removes
  access to the record, including any follow-up. Keep that reference when
  carrying forward an earlier commitment.
- `reason` and `outcome` are optional codes. `tags` contains up to eight
  distinct codes. `summary` accepts up to 2,048 UTF-8 bytes.
- Supply the four follow-up fields together. `task` accepts up to 512 UTF-8
  bytes. `owner` is a merchant-defined label of at most 96 UTF-8 bytes and
  grants no permissions. `status` is `open` or `done`. `due_at` uses RFC 3339.
- A successful PUT returns `data.ok` and replaces the entire prior record.
  Omitted optional fields are cleared. Edits do not send messages, change
  reply authority, advance conversation activity or wake a bot.
- For a lost response, retry the same payload and key (1–96 printable
  non-space ASCII characters). Only the latest write retains its receipt.
  A stale edit, a changed payload under the same key or an expired source
  can return HTTP 409. Read the record and the conversation again before
  making another decision.

## Lookup

Send a JSON body with at least one filter to `POST /support/lookup`. For
example, `{"owner":"Returns team","status":"overdue","limit":20}` finds
open tasks past their due time. A merchant client can poll for these tasks.

- `customer_id`, `order_id`, `product_id`, `variant_id`, `market` and
  `language` must match the same retained message. Product, variant, market
  and language filters inspect visitor claims.
- `reason`, `outcome`, `tag`, `owner` and `status` match the current record.
  `status` accepts `open`, `done` or `overdue`. Open includes overdue.
- Filters combine with AND. Text fields use exact, case-sensitive matches.
  Results are conversation summaries, newest activity first. `limit`
  defaults to 25 and accepts 1–50. Pass `next_cursor` as `before` with the
  same filters until the response omits the cursor.

## Performance

`GET /support/report?days=30` accepts 1–395 days, default 30. Each cohort
counts distinct conversations with at least one customer message in the
window. The clock starts at the first such message. `replied` counts
conversations with a subsequent staff or bot reply and `resolved` counts
those with a subsequent resolve action. The mean times to the first reply
and first resolution use their respective counts as denominators. Durations
are reported in seconds. Rates are fractions from 0 to 1. A metric with an
empty denominator is omitted.

- `retained` uses the trailing period clipped to retained messages. It
  includes responses across midnight. `unresolved_rate` is the fraction of
  conversations currently unresolved, including reopened cases.
- `daily` contains completed UTC days in ascending order. Each day measures
  only events within that day. Its `unresolved_rate` is the fraction with
  no same-day resolution. A response the next morning can improve the
  retained result while leaving the previous day's result unchanged.
- The cleanup worker catches up one full day at a time. Snapshots retain
  only a date, counts and duration sums for up to 13 months. Days with
  fewer than five qualifying conversations are suppressed. Snapshots
  contain no customer IDs, conversation IDs, product IDs or free text.
  They survive erasure of the source messages. A missing day may be
  suppressed, outside retention or awaiting processing.
