# Connect an ERP

Applies to: Both

Many ERP, order management and warehouse systems already have a WooCommerce connector. Merqa answers the part of the WooCommerce REST API (version 3) that these connectors use for orders, shipping and stock, so you can connect them without changing them: the connector reads new orders, marks them shipped with a tracking number, and updates prices and stock.

For your own software, prefer the [Merqa API](../api/integrations.md): it covers more and tells you about changes with webhooks.

## Before you start

- **The address.** The connector talks to your Admin's address, for example `https://admin.shop.example.com`, never to the storefront's. Merqa Host stores are ready as they are.
- **Self-hosted: HTTPS all the way to the store.** The WooCommerce-compatible API only answers when the store itself receives the request over HTTPS, because the connector's secret travels with every request. Give the Admin a listener of its own that speaks HTTPS, with a certificate for the Admin's host name; a certificate your proxy trusts, even a self-signed one, is enough. In the installation directory:

  1. Put the certificate and key in `tls/admin.crt` and `tls/admin.key`. The store runs as user `10001`: make the key readable by it only (`sudo chown 10001:10001 tls/admin.key && sudo chmod 0600 tls/admin.key`).
  2. Add the settings in a `local.yaml` ([Extra settings](../self-hosting/configuration.md#extra-settings)):

     ```yaml
     services:
       merqa:
         environment:
           MERQA_ADMIN_TLS_CERT_FILE: /etc/merqa/tls/admin.crt
           MERQA_ADMIN_TLS_KEY_FILE: /etc/merqa/tls/admin.key
         volumes:
           - ./tls:/etc/merqa/tls:ro
     ```

  3. In `.env`, give the Admin its own listener and load both files: `ADMIN_LISTEN_ADDR=:8443` and `COMPOSE_FILE=compose.yaml:port.yaml:local.yaml`. Then run `docker compose up -d --wait merqa`.

  The Admin now answers only on `127.0.0.1:8443` (`ADMIN_PORT`), over HTTPS; the storefront stays on `127.0.0.1:8080`. Let your proxy connect to the Admin over HTTPS and keep the `Host` header. With Nginx, for the Admin's host name:

  ```nginx
  location / {
      proxy_pass https://127.0.0.1:8443;
      proxy_set_header Host $host;
      proxy_ssl_server_name on;
  }
  ```

  Without its own listener, TLS would apply to the main listener, and the container's health check, which uses plain HTTP, would report the store unhealthy.
- **Keep secrets out of logs.** Some connectors send the key and secret in the address (`?consumer_key=…&consumer_secret=…`). Make sure your proxy does not write query strings to its access log, or choose the connector's "header" or "basic authentication" option if it has one.

## 1. Create the key

1. In the Admin, open Settings › Integrations › Add integration. Name it after the system, for example `Warehouse ERP`.
2. Choose the scopes it needs, and nothing more:

   | The connector… | Scopes |
   |---|---|
   | reads orders | `orders.read` |
   | changes an order's status or adds notes | `orders.write` (and `orders.read`) |
   | marks orders completed or adds tracking numbers | `shipments.write` (and `orders.read`, `orders.write`) |
   | reads products and stock | `products.read` |
   | changes prices | `products.write` (and `products.read`) |
   | changes stock quantities | `inventory.write` (and `products.read`) |

3. Choose an expiry. Every key expires; for a long-running connection pick a far date and note it in your calendar to [rotate](../api/integrations.md#rotate-a-key) before then.
4. Save, and copy the key at once: it is shown only this time. It starts with `mq_api_`. Copy the integration's ID as well (the integration's menu › Copy integration ID).

## 2. Enter it in the connector

WooCommerce connectors ask for a store URL, a consumer key and a consumer secret:

| Connector field | Value |
|---|---|
| Store URL | Your Admin's address: `https://admin.shop.example.com` |
| Consumer key | `ck_` followed by the integration ID: `ck_ce801e55-59d5-4bce-a559-474564670729` |
| Consumer secret | `cs_` followed by the key without its `mq_api_` prefix: for the key `mq_api_5e…`, enter `cs_5e…` |

The connector then calls addresses under `https://admin.shop.example.com/wp-json/wc/v3/`. Check the connection with the connector's own test, or from a terminal (the secret comes from your password manager, not typed into the command):

```sh
curl --fail-with-body -sS -u "ck_<integration ID>:$CONSUMER_SECRET" \
  "https://admin.shop.example.com/wp-json/wc/v3/orders?per_page=5"
```

## What it supports

| Address under `/wp-json/wc/v3/` | Method | What it does |
|---|---|---|
| `orders` | GET | Orders with billing and shipping addresses, lines, totals and UTC times. Filter with `status` and `modified_after`. Newest changes first |
| `orders/{id}` | GET, PUT | Read an order, or set its status. Setting `completed` on an order with items to ship creates a fulfillment for what is left |
| `orders/{id}/notes` | POST | Add a note, optionally visible to the customer |
| `orders/{id}/shipment-trackings` | GET, POST | Read tracking numbers, or add a tracking number and carrier |
| `products` | GET | Products with prices, stock and categories (your collections) |
| `products/{id}` | GET, PUT | Read a product, change `regular_price` or `sale_price`, or set `stock_quantity` |
| `products/{id}/variations` | GET | The product's variations |
| `products/{id}/variations/{vid}` | PUT | Change one variation's prices or stock |

Lists take `page` and `per_page` (1 to 100, default 10) and answer with `X-WP-Total`, `X-WP-TotalPages` and `Link` headers for the next page. Every other WooCommerce or WordPress address answers `404`: there is no access to customers, coupons, settings, webhooks or WordPress itself through this API.

Send a price change and a stock change as two separate requests: each request is saved completely or not at all. Every stock change is recorded as a stock movement you can see in the Admin.

## When something goes wrong

| Answer | Meaning | What to do |
|---|---|---|
| `401` `HTTPS and valid credentials are required.` | The store received the request without HTTPS, or without a key and secret. | Self-hosted: set up HTTPS to the store as in [Before you start](#before-you-start). Check the connector sends both values. |
| `401` `Invalid credentials.` | The key or secret is wrong, the key was rotated or revoked, or it expired. | Check the `ck_`/`cs_` values; rotate the key and enter the new secret. |
| `403` | The key lacks a scope this request needs. | Add the scope in Settings › Integrations (see the table above). |
| `404` `rest_no_route` | The address is not one of the supported ones, the request went to the storefront's domain, or the `Host` header differs from your Admin's address. | Use the Admin's address; make the proxy keep `Host`. |
| `409` | A different tracking number is already on that shipment. | Check the order in the Admin before changing it. |
| `429` | Too many requests: each key may make 120 a minute, two at a time. | Slow the connector's sync interval down; wait for the time in `Retry-After`. |

Every request is listed in Settings › Integrations › the integration › Activity with its time and result, without its content.

## Disconnect

Revoke the integration in Settings › Integrations. The connector's requests are refused from that moment; orders and changes it already made stay.
