# Shipping labels

Shippo is the only shipping integration offered at launch. New quotes and purchases accept only Shippo and address delivery. Reject other providers before external calls, including purchases with previously issued quotes. The merchant uses their own account. The owner connects or disconnects it under shipping settings. Label reads, rate requests and document downloads require `orders.read`. Purchases and cancellations require `orders.write`.

| Admin operation | Request and result |
| --- | --- |
| GET /api/v1/shipping/providers | Returns Shippo with its connection state, mode, verification time and no carrier pickup support. |
| PUT /api/v1/shipping/providers/{provider} | Only `shippo` is accepted. Send `credentials.api_key`. Verify before persisting. A rejected key returns 422 `invalid_api_key`, an unreachable carrier 502 `carrier_unavailable`. Shippo derives mode from the key. |
| DELETE /api/v1/shipping/providers/{provider} | Removes the sealed connection. A pending purchase or cancellation blocks changes until resolved. Historical receipts remain in the order. Keep the original credential to print or void an existing label. Disconnecting a historical Sendcloud account removes access to its documents and cancellations because reconnection is unavailable. |
| GET /api/v1/orders/{order_id}/shipping-labels | Lists receipts newest first. Label IDs are decimal strings. The optional fulfillment ID is the numeric ID shown in the order's shipments. |
| POST /api/v1/orders/{order_id}/shipping-labels/rates | Send provider, nullable fulfillment ID, parcel weight in grams and dimensions in millimetres. International shipments include customs. Returns carrier rates in currency minor units. Each opaque rate ID binds the store, order revision, fulfillment, connection revision, parcel, price, attempt and ten-minute expiry. |
| POST /api/v1/orders/{order_id}/shipping-labels | Submit the quoted input, chosen rate ID and client idempotency key after confirming the cost. A replay returns the original receipt. |
| POST /api/v1/shipping-labels/{label_id}/void | Requests cancellation. A refusal restores purchased with the carrier refusal recorded. |
| GET /api/v1/shipping-labels/{label_id}/document | Fetches the label PDF on demand. A document the provider has removed returns 410 `label_document_expired`. |

A committed `requested` row claims a fulfillment attempt before the carrier receives its request. The row and delayed River job commit together. The provider call runs after commit. A second transaction records its result. An uncertain purchase is recovered using Shippo transaction metadata or the Sendcloud external reference. An explicit provider rejection records `failed`. A confirmed purchase records `purchased`. Voiding commits `void_requested` and a recovery job before contacting the provider. Confirmed cancellation records `voided`.

The Sendcloud adapter remains available for existing label documents, cancellations and reconciliation. Historical pickup addresses and label receipts remain readable. Never redirect a pickup order to a residential shipping service. The offline shipping members preserve the attempt, receipt, connection mode and sealing key ID. The destination may retain the source sealing key or use the offline restore's source keyring and destination public key to reseal credentials.

## Customs quantities

Whole-order customs declarations use the unshipped physical quantities on each order line after posted refunds and received returns. A returned unit already accounted for in a shipment is counted once. A declaration for a specific fulfillment uses its recorded shipment lines. Later refunds leave that shipment's historical quantities intact.
