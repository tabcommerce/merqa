# REST Response Format

适用于 `services/api` 的全部 REST 接口。共享实现：`packages/go/platform/http`。

成功：

```json
{ "data": { } }
```

游标分页列表：

```json
{ "data": { "nodes": [], "page_info": { "has_next_page": false, "has_previous_page": false, "start_cursor": "", "end_cursor": "" } } }
```

按页取数的来源（经 Bridge 的 Woo 列表）用页码作游标：`start_cursor` 是当前页，`end_cursor` 是下一页（没有下一页时为空），并附 `total_count`（匹配总数）。订单列表只数到当前页之后 10,000 条（按 10,000 取整）：匹配数超过这个上限时 `total_count` 是上限，并带 `total_count_more: true`；`has_next_page` 与 `end_cursor` 不受影响。

错误：

```json
{ "error": { "code": "service_unavailable", "message": "database unreachable", "details": [{ "field": "body.name", "message": "expected string" }], "request_id": "..." } }
```

- `code` 默认是 HTTP 状态文本的 snake_case；业务错误可用更具体的码。
- 5xx 的内部错误原因只写日志，不进入 `details`。
- 响应体不带 Huma 默认的 `$schema` 字段。

Bridge 返回 `rest_no_route` 时，后台返回 503 `bridge_endpoint_unavailable`，提示检查并更新商家 WordPress 的 Merqa Bridge。缺失某个接口不代表店铺未连接，不映射为 `woo_not_connected`；连接身份/签名失败仍使用原连接错误码。

The checked-in error catalog is an array of `{code,status,service}` entries
(`api` or `storefront`). Woo input refusals use 422 with `details[].field`
such as `body.sku` or `body.variations[1].sku`. Parameter failures use
`unprocessable_entity`, SKU collisions use `sku_taken`, and invalid Bridge
input uses `invalid_request`. The original refusal is available in the detail
message and its code in `details[].details.woo_code`. A 429 carries a retry
interval in seconds in `details[].details.retry_after`. Version conflicts may
include `current_version` in the same metadata.
