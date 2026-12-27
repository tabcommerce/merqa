# Catalog price lists

## Ownership and write boundaries

PostgreSQL owns catalog prices. Each active price references one catalog and one sale item. The sale item identifies the default offer of a simple product or a particular variant of its parent. A variable parent has no price of its own. A SKU helps locate an item and may change. It cannot carry a price across a deletion or a change of ownership.

The editor, direct patches and batch apply resolve the same active products and published variants. A missing, ambiguous or non-priceable target invalidates the entire write, including clears. An unknown numeric ID cannot reserve a price for a future insert. A price change leaves base prices and historical order lines untouched. Woo REST v3 edits base prices through the product service and has no authority to change a market or company catalog.

The native command boundary for the model cutover requires a catalog ID and settings version, a request key, and one distinct sale item ID per change. Supply a row version for an edit or an explicit expectation of absence for a create. Check the whole batch in one transaction. A stale version or changed intent under the same request key is a conflict. A replay of the same intent returns the recorded outcome. These requirements apply to the editor, API and tools that invoke it. Transport schemas are published in OpenAPI as each endpoint switches.

Read the catalog settings version and look up the items before composing a command. Use the returned `sale_item_id` and `price_version`. A never-priced item takes `"absent"` as its expectation. A cleared item still has a version. See [catalog pricing](catalog-pricing.md).

## Structured preview

```json
{
  "expected_version": "bee89359-93c9-4823-9ab9-636ba19fe8c6",
  "list": {
    "fields": ["price", "compare_at_price", "quantity_prices"],
    "rows": [
      {
        "sale_item_id": "9d2b52c3-cd10-4492-82bb-6669256c1f4b",
        "expected_price_version": "absent",
        "price": "18.00",
        "compare_at_price": null,
        "quantity_prices": [{"minimum_quantity": 10, "price": "16.50"}]
      }
    ]
  }
}
```

Apply submits the same body with the returned `preview_token` and a fresh UUID `request_key` at the top level. Direct updates use `expected_version`, `request_key` and a `prices` array. Both commands require a sale item UUID and its expected version on every row. The server rejects numeric product IDs and SKUs as write keys.

- `fields` lists what the price list changes: `price`, `compare_at_price` and `quantity_prices`. A field not listed keeps its current value for every row. A listed field with `null` (or `[]` for `quantity_prices`) clears that value: no fixed price means the catalog's automatic conversion applies again.
- Catalog inclusion is separate from a price override. An excluded item can keep an override without becoming purchasable.
- Resolve spreadsheet identifiers before writing. A simple product maps to its default item. A variant must belong to the selected parent. Ambiguous matches are row errors.
- At most 5,000 rows.

## Price and spreadsheet validation

Per row, against the target catalog:

| Rule | Error |
|---|---|
| Amounts are digits with at most the catalog's `currency_decimals` decimals, up to 12 integer digits. No currency symbols, thousands separators or signs. `0` is valid. | yes |
| At most 20 quantity tiers. Each tier has a whole minimum quantity from 2 to 999, strictly increasing, and a unit price that is not higher than the previous tier's. | yes |
| In CSV, each `Quantity Break N` / `Price Break N` pair is filled together or left blank together. | yes |
| A row has an ID or a SKU; the same item appears once. A SKU matching more than one item is ambiguous. A SKU used to identify a row has at most 100 characters. | yes |
| The `Catalog Title` cell, when present and not blank, names the target catalog (title or ID). | yes |
| `Published` is `TRUE`, `FALSE` (any case) or blank. | yes |
| The row changes a price and the item is (or ends up) outside the catalog. Prices are kept but customers of the catalog's markets cannot buy it. | warning |
| The compare-at price is not higher than the fixed price. | warning |
| ID and SKU are both given and the SKU differs from the item's (spreadsheets rewrite SKUs); the ID is used. | warning |

Validate the first quantity break against the final fixed price, including any unchanged fields. When the fixed price is cleared, automatic conversion applies and the breaks still have to be nonincreasing.

## Preview and apply

1. Preview resolves the catalog and its items, merges omitted fields and reports each row as ready, unchanged or invalid. It changes no prices.
2. Apply repeats resolution and validation under the catalog lock. The preview belongs to one catalog and its resolved items. A stale preview returns 409. An invalid batch returns 422. Neither case writes a subset.
3. Persist the changed rows together. Clearing every override keeps a new version on an empty row so an earlier create cannot overwrite the clear. Read the committed result through the same item mapping used by checkout and feeds.

## File format

CSV and Excel exports are available on the catalog. The file rules below describe the interchange codecs. The native preview and apply endpoints accept structured lists only. Publication changes belong to catalog membership.

Send one file in a POST to `/api/v1/catalogs/{catalog_id}/prices/resolve`, with `expected_version` and either `csv` (UTF-8 text) or `xlsx` (base64). This read-only import step requires `markets.write` and resolves IDs and SKUs against one snapshot of active sale items. The response contains `preview` with file line numbers and, only for a valid preview, `source` containing a structured list with sale item identities, row versions and the same settings version. Confirm by posting that source with `preview_token` from the preview and a fresh `request_key` to the apply endpoint. Reuse the entire command after a timeout. Apply returns the committed row versions as of that command. A row or settings conflict requires another preview.

## CSV file

UTF-8, comma-separated, header row. Exports start with a UTF-8 byte-order mark and the marker line `#merqa-catalog-prices-v1` (a spreadsheet may pad it with commas; that is accepted). At most 2 MiB and 5,000 rows.

| Column | Meaning |
|---|---|
| `Catalog Title` | Optional. When a cell is not blank it must match the target catalog's title or ID. Guards against importing another catalog's file. |
| `ID` | Resource ID of the simple product or variation. |
| `SKU` | Item SKU. Used when `ID` is blank. |
| `Product`, `Variant` | Informational (export writes the product title and the variation's attributes). Ignored on import. |
| `Published` | Optional check of current catalog membership. A blank value skips the check. TRUE and FALSE must match current membership. Use the catalog editor to change availability. |
| `Fixed Price` | Catalog price in the catalog currency. Blank clears it (automatic conversion). |
| `Compare At` | Compare-at price. Blank clears it. |
| `Quantity Break N`, `Price Break N` (N = 1–20) | Tier N: minimum quantity and unit price. When any break column is present, the row's tiers are replaced by its filled pairs in N order; all blank clears the tiers. |

- Header names are case-insensitive; spaces, `_` and `-` are interchangeable. Aliases: `Catalog` for `Catalog Title`, `Variant SKU` for `SKU`, `Price` for `Fixed Price`, `Compare At Price` for `Compare At`, `Product Title`/`Variant Title` for `Product`/`Variant`.
- Columns present decide `fields`: `Fixed Price` → `price`, `Compare At` → `compare_at_price`, any break column → `quantity_prices`. A file needs at least one of them and one of `ID`/`SKU`.
- Shopify catalog columns this store does not use (`Handle`, `Option1 Name` … `Option3 Value`, `Quantity Increment`, `Minimum Order Quantity`, `Maximum Order Quantity`) are ignored with a file warning. Any other column is refused.
- Text cells that a spreadsheet would read as formulas are written with a leading `'` in exports and restored only when the file carries the marker line.
- Export: `GET /api/v1/catalogs/{catalog_id}/prices/export?scope=all|included|priced&format=csv|xlsx` (default `all`, `csv`; the response carries `format`, `filename`, `rows` and either `csv` or base64 `xlsx`). Like Shopify's All products / Only included products / Only products with fixed prices: `all` lists every priceable item of the store (variable products as their variations), excluded ones with `Published` `FALSE`, ordered by product ID; `included` only what the catalog's markets can buy; `priced` lists only items that have a fixed price, compare-at price or tiers in this catalog (Shopify exports only fixed prices). The export has at least three break pairs and as many as the largest tier list needs. Over 5,000 rows answers 422.

Example:

```csv
#merqa-catalog-prices-v1
Catalog Title,ID,SKU,Product,Variant,Fixed Price,Compare At,Quantity Break 1,Price Break 1,Quantity Break 2,Price Break 2,Quantity Break 3,Price Break 3
Wholesale EU,123,TEE-S,Tee,Size: S,18.00,24.00,10,16.50,50,15.00,,
Wholesale EU,124,TEE-M,Tee,Size: M,,,,,,,,
```

Row 124 clears its fixed price, compare-at price and tiers.

## Excel workbook (.xlsx)

The same price list as the CSV file, in a workbook. Import reads the **first sheet** only; its first row with a value is the header, with exactly the CSV columns, names, aliases, Shopify-ignored columns, blank-versus-missing-column rules, row validation and errors. Data lines are the sheet's row numbers; rows with no value are skipped.

- Cells: text (shared or inline strings), numbers, booleans and cached formula results are read; styles, dates, other sheets and formulas themselves are not. Numbers are written as typed: binary float noise from the spreadsheet (`19.989999999999998`) is rounded to 6 decimals before validation, so it reads `19.99`.
- A value in a column without a header, an empty or repeated header, a cell beyond column 100, a cell longer than 32,767 characters (Excel's cell limit) or more than 32 MiB of cell text in the sheet (shared strings count once per cell that uses them) is refused.
- Limits: the upload is at most 2 MiB (sent base64 in JSON), at most 5,000 data rows and 100 columns, and at most 32 MiB inflated across the parts read (workbook, relationships, shared strings, first sheet), counted while inflating so a compressed bomb is refused before it is read; at most 1,000 zip entries. Anything unreadable is a 422 asking for `.xlsx` or CSV UTF-8.
- Export writes one sheet `Prices` with the CSV header and rows: text as inline strings (so a leading `=` stays text and needs no `'` guard), IDs, amounts and quantities as numbers; the header row is frozen. Importing an unedited export changes nothing.
- The API module reads and writes workbooks itself (`pricelist_xlsx.go`, `archive/zip` and `encoding/xml`), without a spreadsheet library.

## Concurrent editing and retries

Group changes by catalog and field set. Reload the affected rows after a conflict, including their versions, and submit the revised intent under a fresh key. After a timeout retry the exact same command with its original key. Keep the same actor, settings version and preview token. A recorded successful response can be replayed after a subsequent edit. Read again for the current price.
