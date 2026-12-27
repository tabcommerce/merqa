# Woo REST v3 for ERP connectors

Use the admin HTTPS origin and the prefix `/wp-json/wc/v3/`. Present the owner credential as Basic username `ck_<credential UUID>` and password `cs_<mq_api_ token suffix>`. The same pair is accepted as consumer_key and consumer_secret query parameters over TLS. Expiry, revocation, rate limits and auditing follow the integration credential. Mount only on the admin listener. Reverse proxies must protect query strings in their logs.

| Resource | Method | Projection or command |
|---|---|---|
| orders | GET | Orders with billing, shipping, lines, totals and UTC timestamps. Filter by status and exclusive modified_after. |
| orders/{id} | GET, PUT | Read an order or set its status. Completing a shippable order creates a fulfillment for remaining units. |
| orders/{id}/notes | POST | Add a note with optional customer visibility. |
| orders/{id}/shipment-trackings | GET, POST | Read tracking records or attach a tracking number and carrier to a fulfillment. |
| products | GET | Products with prices, stock and read-only attributes plus categories projected from collection IDs, names and slugs. |
| products/{id} | GET, PUT | Read product with read-only attributes, change regular_price and/or sale_price, or set stock_quantity. |
| products/{id}/variations | GET | Variations of the named parent with read-only attributes. |
| products/{id}/variations/{vid} | PUT | Change prices or stock of one variation of that parent. |

Lists accept page and per_page (1–100, default 10). Responses carry X-WP-Total, X-WP-TotalPages and navigation Link headers. Errors contain code, message and data.status. Unlisted routes return 404. Generated links omit credentials.

Order reads require orders.read. Writing status or notes requires orders.write. Completing an order or posting tracking also requires shipments.write. Writes returning an order require orders.read. Product reads require products.read. Product writes return the current product and require products.read plus products.write for prices or inventory.write for quantities. Submit inventory and price updates separately so each write commits atomically. Inventory adjustments leave a stock movement and operation receipt. Variations sharing parent stock read and update the same owner total through their existing variation endpoints. The quantity reports the recorded total across locations. Active holds and warehouse eligibility are applied separately when checking availability.

Merchant archive and tag edits advance the modification time without changing the sale status. Archive flags, tags, guest checkout flags and company purchase snapshots stay private to Merqa. Order pages sort by modification time and ID descending. Follow the next Link with its cursor to continue from the last row despite newer arrivals. Each page reads its totals, orders and lines in one database snapshot. After completion, filling tracking on the single untracked shipment also requires orders.write. A different existing number returns 409. Replaying a note with the same Idempotency-Key, order and credential returns the original note ID. Changing its text or customer visibility under that key returns 409. An Idempotency-Key on stock writes binds the credential, endpoint and requested quantity to one receipt.

Product attributes contain only product options in order as `{id:0,name,position,visible:true,variation:true,options:[value names]}` with zero-based positions. Variation attributes are `{id:0,name,option}` per selection. Empty arrays are explicit. Specification metafields stay private to this interface. PUT ignores attributes. No global attribute routes are exposed.
