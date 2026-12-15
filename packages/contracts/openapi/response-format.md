# REST response format

The [shared HTTP package](../../go/platform/http/) supplies the standard Admin REST
envelopes. Protocol-specific endpoints such as OAuth have their own error formats.

## Success

```json
{ "data": { } }
```

## Cursor pagination

```json
{ "data": { "nodes": [], "page_info": { "has_next_page": false, "has_previous_page": false, "start_cursor": "", "end_cursor": "" } } }
```

Treat cursors as opaque. For page-number sources `start_cursor` is the current
page and `end_cursor` is the next page or empty. A capped order count carries
`total_count_more: true`. Use `has_next_page` and `end_cursor` for navigation.

## Errors

```json
{ "error": { "code": "service_unavailable", "message": "database unreachable", "details": [{ "field": "body.name", "message": "expected string" }], "request_id": "..." } }
```

The default code is the HTTP status text in snake case. Prefer a more specific
[catalog code](../errors/codes.json) when available. Field errors can identify
paths such as `body.variations[1].sku`. A 429 can carry seconds in
`details[].details.retry_after`. A version conflict can include `current_version`.
Keep internal causes of 5xx failures in logs. Omit Huma's default `$schema` field.
