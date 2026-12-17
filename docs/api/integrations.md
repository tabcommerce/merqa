# Connect a server integration

Applies to: Both

An integration lets one of your own systems, or a service you use, work with your store: it gets an API key with the permissions (scopes) you choose, and as many webhooks as it needs to hear about changes. You create and control integrations yourself, as the store's owner. An integration is a key you hand to a server, with nothing to install. If you are building a service that many stores can connect to, [build an external app](external-apps.md) instead: the store's owner approves it in the Admin, and it never sees a key.

The key belongs on a server. Never put it in a storefront theme or script, a browser, a URL, a spreadsheet or version control.

## Create an integration

1. In the Admin, open Settings › Integrations › Add integration and give it a name, for example `Order sync`.
2. Choose the scopes it needs, and nothing more. Each request and each webhook event needs a scope; the table below and the API reference list which.
3. Choose an expiry. Every key expires, between one day and ten years from now. For a long-running connection, choose a far date and [rotate](#rotate-a-key) before it.
4. Save and copy the key: it is shown this once and never again. It starts with `mq_api_`. Store it in your server's secret manager.

At most 50 integrations can be active at once.

| Scope | Allows |
|---|---|
| `products.read`, `products.write` | Read products and variations; create and change them |
| `inventory.read`, `inventory.write` | Read stock per stock-keeping item; change stock and stock settings |
| `collections.read`, `collections.write` | Read and change collections and which products are in them |
| `discounts.read`, `discounts.write` | Read and manage discounts |
| `markets.read` | Read your markets, their currencies and languages |
| `orders.read`, `orders.write` | Read orders, tax lines and refunds; change their status and add notes |
| `shipments.write` | Ship order lines with tracking numbers |
| `customers.read`, `customers.write` | List customers and read saved addresses; change customer tags |
| `recoveries.read`, `recoveries.write` | Read and manage abandoned checkouts |
| `subscriptions.read` | Read newsletter subscriptions |
| `purchase_contracts.read` | Read recurring physical purchase contracts while store extensions are enabled |
| `reviews.read`, `reviews.write`, `reviews.settings` | Read and moderate product reviews; change review settings |

## Call the API

The API is on your Admin's address, under `/api/public/v1`. It is not on your storefront's domain. Send the key as a bearer token. Read it into your shell without echoing it, so that it does not end up in your shell history:

```sh
read -rs MERQA_API_TOKEN && export MERQA_API_TOKEN
export MERQA_ORIGIN='https://admin.shop.example.com'

curl --fail-with-body -sS -H "Authorization: Bearer $MERQA_API_TOKEN" "$MERQA_ORIGIN/api/public/v1/identity"
```

`/identity` answers with the integration's ID, your store's ID, the key's scopes and its expiry. The key alone decides which store a request is for: there is no store header or store parameter, and cookies are ignored.

The full reference, with every request and response, is at `https://admin.shop.example.com/api/public/docs` (and as OpenAPI at `/api/public/openapi.yaml`). A few examples:

```sh
# Products, 25 a page. Requires products.read.
curl --fail-with-body -sS -H "Authorization: Bearer $MERQA_API_TOKEN" "$MERQA_ORIGIN/api/public/v1/products?per_page=25&page=1"

# Create a product. Requires products.write, and inventory.write for the stock fields.
curl --fail-with-body -sS -H "Authorization: Bearer $MERQA_API_TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"Linen Shirt","status":"publish","regular_price":"49.00","sku":"LIN-001","manage_stock":true,"stock_quantity":10}' \
  "$MERQA_ORIGIN/api/public/v1/products"

# Rename it. Only the fields you send change. Requires products.write.
curl --fail-with-body -sS -X PATCH -H "Authorization: Bearer $MERQA_API_TOKEN" -H 'Content-Type: application/json' \
  -d '{"product":{"name":"Linen Shirt, washed"}}' "$MERQA_ORIGIN/api/public/v1/products/1"
```

Writing safely:

- **Stock.** Read the item's current quantity, then `POST /inventory/{id}` with `{"expected_quantity": 12, "quantity": 15}`. A `409` means the quantity changed in the meantime (a sale, another system): read it again and decide again. Never retry blindly with a fresh quantity.
- **Creating products.** A timeout does not tell you whether the product was created. Give each product your own unique SKU and look it up before you create it again.
- **Collections.** Creating one takes an `idempotency_key`: repeat the same request with the same key after a timeout. Changing one takes the `expected_version` you read; a `409` means someone else changed it.

Each key may make 120 requests a minute and two at a time (your whole store: 300 a minute, four at a time). Over the limit you get `429` with `Retry-After`.

## Rotate a key

Rotate a key before it expires, when someone who knew it leaves, or whenever you think it may have leaked: Settings › Integrations › the integration › Rotate key. You get a new key, shown once, and a new expiry.

The old key stops working the moment you rotate; the new one works at once. The integration keeps its name, scopes, webhooks and request history. So:

1. Rotate in the Admin and copy the new key.
2. Put the new key into your system's secret manager and restart or reload the system.
3. Check that its next request succeeds. Requests made with the old key in between get `401`.

An expired key is refused (`401`) until you rotate it; its webhooks keep delivering in the meantime.

**Revoke** an integration you no longer use (Settings › Integrations › the integration › Revoke integration). Revoking is final: the key is refused at once and every webhook of the integration is removed. A revoked or expired integration can then be deleted.

## Sync orders and customers

Start with `GET /api/public/v1/orders?updated_after=2026-01-01T00:00:00Z`. Save each order by ID. While `data.page_info.has_next_page` is true, repeat the request with its `end_cursor` as the URL-encoded `cursor`. On the last page save `end_cursor` as the next `updated_after`, even for an empty page. Open transactions can hold back that time. Retry a 503 without advancing. If a cursor expires after a restart, replay from the saved timestamp. Changes during a sync can appear in the next sync.

Read tax lines on `GET /api/public/v1/orders/{order_id}`. List posted refunds at `GET /api/public/v1/orders/{order_id}/refunds` and saved customer profiles at `GET /api/public/v1/customers`. Both lists take the same cursor while more pages remain. Set `per_page` to 1–100 (default 25). Read saved postal addresses at `GET /api/public/v1/customers/{customer_id}`.

## Webhooks

A webhook sends a short notice to your server when something changes in your store: an order was placed or paid, a product changed, stock changed. Add one to an integration in Settings › Integrations › the integration › Add webhook:

- **Events.** The topics to receive. Each needs a scope on the integration:

  | Events | Scope |
  |---|---|
  | `product.changed`, `product.deleted` | `products.read` |
  | `inventory.changed` | `inventory.read` |
  | `collection.changed`, `collection.deleted` | `collections.read` |
  | `discount.changed`, `discount.deleted` | `discounts.read` |
  | `order.created`, `order.paid`, `order.fulfilled`, `order.cancelled`, `order.refunded`, `withdrawal.received` | `orders.read` |
  | `checkout.abandoned` | `recoveries.read` |
  | `purchase_contract.activated`, `purchase_contract.renewed`, `purchase_contract.attention`, `purchase_contract.skipped`, `purchase_contract.paused`, `purchase_contract.cancelled` | `purchase_contracts.read` |
  | `subscription.changed`, `product.viewed`, `cart.added` | `subscriptions.read` |

  Every webhook also receives `catalog.sync_required` when the store could not record some changes: read again what you care about.

- **Endpoint URL.** An `https://` address on the default port, reachable from the internet. Addresses in private networks, redirects and other ports are refused.
- **Signing secret.** 32 to 256 letters, digits, hyphens or underscores. Generate one (`openssl rand -hex 32`), save it in your endpoint's configuration, then save the webhook: it is not shown again.

### What arrives

Each event is a `POST` with a JSON body that names what changed, not the data itself:

```json
{"id":"f5d2c3f0-…","version":1,"type":"order.paid","store_id":"47354c52-…","time":"2026-12-10T18:00:00Z","resource":{"id":1042}}
```

| Header | Meaning |
|---|---|
| `X-Merqa-Event-ID` | The event. The same event can arrive more than once: deduplicate on this. |
| `X-Merqa-Delivery-ID` | This delivery to this webhook. |
| `X-Merqa-Topic` | The event's topic. |
| `X-Merqa-Signature` | `t=<unix seconds>,v1=<hex>`: an HMAC-SHA256 with your signing secret over the timestamp, a dot, and the exact body. |

Then read the current state through the API with the integration's key. Events can arrive late, twice or out of order: a webhook says that something changed, the API says what it is now. Order events also carry a short `discount_allocations` summary of the discounts applied.

### Verify the signature

Verify every request before you act on it, using the raw body exactly as received (not a re-encoded copy of the parsed JSON):

```js
import { createHmac, timingSafeEqual } from 'node:crypto'

// header: the X-Merqa-Signature value; body: the raw request body as a Buffer or string.
export function verifyMerqaSignature(secret, header, body, now = Date.now()) {
  const parts = Object.fromEntries(header.split(',').map((part) => part.split('=', 2)))
  const t = Number(parts.t)
  if (!Number.isInteger(t) || Math.abs(now / 1000 - t) > 300) return false // older than five minutes
  const expected = createHmac('sha256', secret).update(`${parts.t}.`).update(body).digest()
  const given = Buffer.from(parts.v1 ?? '', 'hex')
  return given.length === expected.length && timingSafeEqual(given, expected)
}
```

Answer with a `2xx` status quickly, then do the work: a `2xx` means "received", and a slow answer counts as no answer.

### Retries

No answer, `408`, `429` and `5xx` are retried after 1 minute, 5 minutes, 30 minutes, 2 hours and 6 hours. After six attempts, or 24 hours, the delivery is marked failed. Any other answer, a redirect included, fails the delivery at once.

Settings › Integrations › the integration › the webhook lists every delivery with its state, attempts, the last HTTP status and the reason. From there you can **Send again** a failed delivery (within 30 days, with the same event ID and body), **Send now** one that is waiting for its next attempt, and **Send test** to check your endpoint with an `app.test` event.

Pausing, changing or removing a webhook cancels what it had queued. Its key is not affected: pausing a webhook does not stop the integration's API access.

## Troubleshooting

| What you see | Cause | What to do |
|---|---|---|
| `401` `integration credential is invalid, expired or revoked` | The key is mistyped, was rotated, expired or was revoked. | Check the key in your secret manager; rotate it in the Admin if it expired. |
| `403` `integration credential does not grant this operation` | The key lacks the scope this request needs. | Add the scope to the integration (Change scopes), or use another integration. |
| `404` on every request | The request went to the storefront's domain. | Use the Admin's address. |
| `422` `application_scope` when saving a webhook | One of its events needs a scope the integration does not have. | Add the scope first, or drop the event. |
| `429` | Over the request limit. | Wait for `Retry-After`; spread requests out. |
| Deliveries fail with `endpoint_rejected` and an HTTP status | Your endpoint answered with something other than `2xx`, `408`, `429` or `5xx`, for example `404`, `405` or a redirect. | Check the endpoint URL and that it accepts `POST`; answer `2xx` once the request is verified. Then **Send again**. |
| Deliveries fail with `destination_refused` | The endpoint's address is not a public HTTPS address on the default port, or its name resolves to a private network. | Use a public HTTPS address; correct the webhook's URL, then **Send again**. |
| Your signature check fails | The secret differs from the webhook's (it was replaced when the webhook was edited with a new secret), the body was parsed and re-encoded before checking, or your server's clock is more than five minutes off. | Compare with the secret you saved last; verify against the raw body; sync the clock (NTP). |
| No deliveries at all | The webhook is paused, has no endpoint yet (`setup_required`), or does not hold the event's topic. | Open the webhook: finish its setup, resume it or add the event. Use **Send test**. |
