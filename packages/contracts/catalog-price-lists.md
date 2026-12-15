# Catalog price lists

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

A catalog's fixed prices, compare-at prices and quantity (tier) prices live in the merchant's Woo as post meta on simple products and variations (`Catalogs.php`, `CatalogTiers.php`). The platform stores none of them. A **price list** is how Admin changes many of them at once. CSV and Excel (.xlsx) import and the product bulk sheet's catalog price columns build the same price list and go through the same validation, preview and apply in the API markets module (`services/api/internal/ee/modules/markets/pricelist*.go`). Catalogs are a paid-edition feature (EE).

On markets with lowest-prior-price disclosure enabled, the entered compare-at amount requests a comparison. Shoppers see a strike only against the qualifying historical amount. Bulk removal of an unassigned catalog’s price metadata can make earlier FX intervals unverifiable. The Bridge then suppresses affected-window comparisons in non-primary markets. [Catalog pricing](catalog-pricing.md)

## Shape

```json
{
  "fields": ["price", "compare_at_price", "quantity_prices"],
  "rows": [
    { "product_id": 123, "sku": "", "price": "18.00", "compare_at_price": null,
      "quantity_prices": [{ "minimum_quantity": 10, "price": "16.50" }] }
  ]
}
```

- `fields` lists what the price list changes: `price`, `compare_at_price`, `quantity_prices` and `published`. A field not listed keeps its current value for every row. A listed field with `null` (or `[]` for `quantity_prices`) clears that value: no fixed price means the catalog's automatic conversion applies again.
- `published` (with `published` in `fields`) includes (`true`) or excludes (`false`) the row's item in the catalog: a simple product as a whole, a variation only itself. A row without it keeps the item as it is. A product left with no variant is excluded; including a variant of an excluded product brings the product back with its other variants excluded (Bridge `admin/catalogs/availability`).
- A row identifies one priceable item: a simple or external product, or a variation. `product_id` wins; `sku` is used when `product_id` is 0. A SKU names only the item that owns it (a variation without its own SKU is not found by its parent's), compared case-insensitively like Woo's lookup. A variable parent, grouped product or unknown item is a row error.
- At most 5,000 rows.

## Validation (one rule set)

Per row, against the target catalog:

| Rule | Error |
|---|---|
| Amounts are digits with at most the catalog's `currency_decimals` decimals, up to 12 integer digits. No currency symbols, thousands separators or signs. `0` is valid. | yes |
| At most 20 quantity tiers. Each tier has a whole minimum quantity from 2 to 999, strictly increasing, and a unit price that is not higher than the previous tier's. | yes |
| In CSV, each `Quantity Break N` / `Price Break N` pair is filled together or left blank together. | yes |
| A row has an ID or a SKU; the same item appears once. A SKU matching more than one item is ambiguous. A SKU used to identify a row has at most 100 characters (the Bridge lookup bound). | yes |
| The `Catalog Title` cell, when present and not blank, names the target catalog (title or ID). | yes |
| `Published` is `TRUE`, `FALSE` (any case) or blank. | yes |
| The row changes a price and the item is (or ends up) outside the catalog. Prices are kept but customers of the catalog's markets cannot buy it. | warning |
| The compare-at price is not higher than the fixed price. | warning |
| ID and SKU are both given and the SKU differs from Woo's (spreadsheets rewrite SKUs); the ID is used. | warning |

Bridge validates every write again (`prices/save`); the module's rules are the user-facing path.

## Preview and apply

1. `POST /api/v1/catalogs/{catalog_id}/prices/preview` with exactly one of `{ "csv": "…" }`, `{ "xlsx": "<base64 workbook>" }` or `{ "list": { fields, rows } }`. The module reads the catalog, resolves identifiers with one Bridge lookup per 500 identifiers, merges unlisted fields from the current values, and returns each row's `status` (`ready`, `unchanged`, `invalid`), issues, warnings, before and after values, and a `token` covering the catalog version and every row's before/after values. Nothing is written.
2. `POST /api/v1/catalogs/{catalog_id}/prices/apply` with the same body plus `preview_token`. The module re-runs the preview. Any invalid row answers 422; a different token (Woo values or catalog settings changed) answers 409. Both write nothing. Otherwise only rows whose values change are written, ≤100 per Bridge `prices/save` call with the catalog version as `expected_version`, then every inclusion change in one Bridge `availability` call against the same version (price writes do not change it). Each call is atomic; across calls partial success is possible. When a price batch stops, the inclusion changes are not attempted (`skipped`).
3. Row outcomes after apply: `saved` (batch confirmed), `unchanged`, `failed` (batch refused, message given), `unknown` (Woo did not answer, or answered with a gateway or PHP error page instead of a Bridge response; preview again to see), `skipped` (not attempted after an earlier failure). Writes set absolute values, so previewing and applying the same list again is safe and writes only what is still different.

One audit entry `catalog_prices.import` records the source (`csv` or `bulk`), row counts and outcome counts, not the price values.

## CSV file

UTF-8, comma-separated, header row. Exports start with a UTF-8 byte-order mark and the marker line `#merqa-catalog-prices-v1` (a spreadsheet may pad it with commas; that is accepted). At most 2 MiB and 5,000 rows.

| Column | Meaning |
|---|---|
| `Catalog Title` | Optional. When a cell is not blank it must match the target catalog's title or ID. Guards against importing another catalog's file. |
| `ID` | Woo ID of the simple product or variation. |
| `SKU` | Woo SKU. Used when `ID` is blank. |
| `Product`, `Variant` | Informational (export writes the product title and the variation's attributes). Ignored on import. |
| `Published` | `TRUE` includes the item in the catalog, `FALSE` excludes it (a variant row only that variant). Blank keeps it. Export writes every row's current value. Shopify reads this column from a product's first row only; here every row counts, so a Shopify file (value on the first row, others blank) imports the same way for simple products. |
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

## Bulk sheet

Admin edits catalog prices in the product bulk sheet (`docs/plan/2026-11-23-catalog-price-sheet.md`). The catalog page shows prices read-only. There are two ways in:
- "Edit prices" opens the selected products.
- "Edit prices in bulk" opens the current view: Included, Excluded or All, and the search. A view opens at most 250 products.

Both are unavailable while the catalog is new or has unsaved settings.

Each catalog adds a column group to the sheet: Price, Compare-at price and Quantity prices, in the catalog currency.
- **Where the cells apply.** On simple and external products and on variations. A variable product's row writes all of its variants.
- **Empty cells.** An empty fixed price shows the calculated price in grey.
- **Quantity prices.** They read and copy as `10+ 16.50, 20+ 15.00`. A popover editor is also available.
- **Adjust prices.** This toolbar action changes the selected price cells by a percentage. Each cell changes from its own value, or from its calculated price when it is empty, rounded half-up to the catalog's decimals.

Save turns the edited cells into price lists:
1. One list per catalog and per set of edited fields, so each row carries only the fields edited on it. Clearing a cell sends `null`, or `[]` for tiers.
2. Each list is previewed. Rows the preview marks invalid fail with their issues. A row whose `before` differs from the value the sheet loaded, for a field being changed, is a conflict and is not written.
3. The rest is previewed again and applied with that token.

Each row ends with one outcome:
- `saved` or `unchanged`: saved.
- `failed`, `skipped`, a 409 or another 4xx: failed, nothing written.
- `unknown`, a 5xx or a network error: unknown, and the product must be reloaded before it is saved again.

Nothing is retried.
