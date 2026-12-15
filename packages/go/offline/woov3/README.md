# Woo wire and import projections

Use encoding/json with the exported types. IDs in imported JSON are source IDs. The writer resolves references against receipts for that source before persistence. For export, the caller supplies native numeric IDs and the order's Woo-compatible status. Decimal strings preserve source precision until MinorUnits converts them using the source currency's minor unit exponent.

| Resource | Woo field | Go projection and import meaning |
| --- | --- | --- |
| Order | id, number, status, currency, customer_id, total | ID, display number, source status, ISO currency, customer reference (0 for guest), gross total |
| Order line | line_items[].id, product_id, variation_id, name, quantity, total | Line reference, product and optional variant references, purchased title, unit count, line total after discounts excluding tax |
| Product | id, name, slug, type, sku, price, stock_quantity | Product reference, title, handle, source product type, SKU, price in source store currency, nullable managed stock |
| Product grouping | categories[].id, name, slug | On export use the projected collection ID, title and handle. On import match the source term ID to its collection receipt. |
| Customer | id, first_name, last_name, email | Source customer reference, given name, family name, email |
| Shipment Tracking write | tracking_provider, tracking_number, date_shipped | Carrier, opaque tracking string, shipment date in YYYY-MM-DD. Order reference comes from the calling endpoint. |
| Category snapshot | term ID, parent term ID, name, slug, canonical path, direct product references | Collections returns one collection intent per term and the deduplicated descendant membership. Allocate native IDs in the writer, retaining the source term ID as receipt key. Each original path maps to a 301 target. |

The category planner accepts original-language source paths and preexisting handle reservations for a fresh import. Replay against the same snapshot produces identical intents. Existing receipts and translated routes belong to the importing writer.

Field references are the [Woo REST API v3](https://woocommerce.github.io/woocommerce-rest-api-docs/) and the [Woo Shipment Tracking extension](https://woocommerce.com/document/shipment-tracking/).
