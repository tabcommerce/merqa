# Inventory workspace

Products → Inventory lists and adjusts stock. Stock quantities are owned by the engine's PostgreSQL ([inventory-operations.md](inventory-operations.md)); this contract covers the listing and the single-item adjustment. Baseline rules: [README.md](README.md) "Standalone baseline".

## Listing

`GET /api/v1/inventory` reads from the engine's own tables in one bounded query. Reads are private and `no-store`. It requires `products.read`.

Inputs:

- `page` ≥ 1 (maximum 100000), `per_page` 1–100 (default 25).
- `q`, at most 200 characters: a literal substring of product title, variant title or SKU.
- `view`: `all` | `tracked` | `untracked` | `outofstock` | `low` (default `all`).
- `sort`: `title_asc` | `title_desc` | `sku_asc` | `quantity_asc` | `quantity_desc` (default `title_asc`).
- `location_id` (optional): `-1` for all locations (the total), `0` for Unassigned, `≥ 1` for a named location. Per-location quantity, low-stock and out-of-stock filtering are computed before pagination.

Invalid inputs fail explicitly. Filtering happens before counting and pagination; sort ties use the stock owner id. A page beyond the end returns an empty list with the true total.

`low` means a tracked quantity at or below the item's low-stock threshold, including zero and negative values. A missing quantity is not zero.

## Rows are stock owners

A row represents a stock owner, not a product summary:

- a simple product;
- a variable product that tracks one shared quantity for all its variants (the shared pool appears once, and search matches the SKUs and names of the variants that inherit it);
- a variant that tracks its own quantity.

Untracked simple products, and variants with no shared parent stock, stay visible with a null quantity. Deleted products and orphaned variants are excluded.

Each node carries: `id` (the unique stock owner), `product_id` (the parent for a variant), `variation_id` (0 otherwise), `name`, `variant` (empty for a parent or simple product), `sku`, `image_url`, `kind` (`simple` | `shared` | `variation`), `manage_stock`, `quantity` (integer or null), `stock_status` and `low_stock_threshold`. The response is `{data: {nodes, page_info}}`.

## Adjusting a quantity

`POST /api/v1/products/{product_id}/inventory` takes the expected quantity and the absolute target, and requires `products.write`.

- The Set and Add controls snapshot the displayed quantity. Add is converted to an absolute target against that snapshot.
- The write is a compare-and-set in one transaction: if the current quantity differs from the expected one, nothing is written and the answer is 409 `inventory_changed` with the current value. The UI then shows the new value and requires a fresh, explicit confirmation, keeping what the merchant entered.
- An adjustment made here, without a location, changes the Unassigned balance. Location-level changes use the allocation and count commands of [inventory-operations.md](inventory-operations.md).
- A stock owner whose tracking was just enabled has no quantity yet. Its first adjustment compares against "no quantity" exactly and starts from zero; a concurrent sale or write still fails the comparison. A failed read, or the null quantity of an untracked item, is never treated as available stock.
- An unknown write outcome is not retried automatically: the UI rereads stock and reopens the adjustment.
- When the store's inventory read-only setting is on, editing is disabled in the UI and the server refuses the write with 409 `inventory_locked`.

After a confirmed write the listing is refreshed; a filter can remove a row that no longer matches. A stock read failure is an error, never an empty or zero success.

## Out of scope here

The editable value is the available quantity. Incoming, committed and on-hand quantities, transfers, locations, history and documents are defined in [inventory-operations.md](inventory-operations.md). Inventory CSV is a separate contract.

## Implementation status

In Wave 1 code the listing is forwarded as one signed Bridge call and quantities live in the merchant's WooCommerce; the low-stock threshold and the global "manage stock" switch are read from Woo. Wave 2 replaces the Bridge call with a native query and makes the engine's location balances the only quantity. The inputs, row model, response shape and compare-and-set behaviour above do not change.
