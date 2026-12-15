# Catalog collections: the only product grouping

> **Status (2026-12-10): rewritten for the standalone baseline.** Owner decision of 2026-12-10: the product model has no categories; products are grouped by collections. This contract is the target and the description of the running code. Baseline rules: [README.md](README.md) "Standalone baseline".

## 1 Model

- A product is grouped by **collections**, **brands** and **tags**, and by nothing else. There is no category entity, no category hierarchy, no per-product category list and no default category.
- A collection is flat. It has a title, a handle, a description, an image, search listing fields, a template suffix, storefront visibility, a sort order and its members ([admin-content.md](admin-content.md), [product-editing.md](product-editing.md)). Hierarchy is expressed by **menus**: a menu item links a collection, and nesting menu items is the only way to nest collections.
- Members come from explicit product selections, from automated rules, or both. Rule fields are `product_type`, `vendor`, `tag`, `brand`, `title`, `price`, `on_sale`, `stock_status` and `metafield`. `category`, `category_tree` and `taxonomy_category_id` are not rule fields; a rule that names one is refused with `rules_invalid`.
- The Shopify standard product taxonomy is not part of the product. There is no editable standard-category field, search endpoint, list filter or CSV column. A sales channel that needs an external category code (a product feed, for example) owns that as a channel mapping; the engine stores no such code on the product.
- A font family's `category` (serif, sans serif, …) and a theme preset's `category` (the group in the section picker) are unrelated to this contract and unchanged.

### What no longer exists

| Surface | Removed |
|---|---|
| Tables | `commerce.product_categories`, `commerce.product_category_links` and the `product_categories_id_seq` sequence |
| Translation fields | object type `product_cat`. A translated collection is `merqa_collection` |
| Admin API | `/api/v1/product-categories*`, `POST /api/v1/products/bulk-categories`, `GET /api/v1/product-taxonomy`; product fields `categories`, `category_ids`, `taxonomy_category_id`, `taxonomy_category_name`; list parameters `category`, `taxonomy_category_id`; resource kind `category`; activity `resource_type=category` |
| Discounts (Admin and public API) | `product_categories`, `excluded_product_categories`, condition scope `categories`, error `category_eligibility_refused`. Scopes are `all`, `products`, `collections`, `eligible`. A request that still sends a category field is refused with 422; no stored rule carries one |
| Storefront | route kind `category`, listing input `category`, the `standard:category` facet, `product.categories`, theme setting types `category` and `category_list`, theme resource kind `category` |
| Store migration bundle | the `product_categories` and `product_category_links` sections of `native-commerce.json` |

When creating a collection without a handle, the admin uses its normalized title and the first free suffix `-2`, `-3`, … if needed. An explicitly occupied handle returns 422 with field `body.entry.slug`.

`product.collections` (the visible collections a product belongs to: `id`, `handle`, `title`, `url`) replaces `product.categories` in the theme data.

## 2 Source category to collection mapping

Migration in ([imports.md](imports.md)) converts each category of the source store into one collection. The rule was fixed by the owner on 2026-12-10 and is not a merchant setting.

### 2.1 The mapping record

`commerce.conversion_receipts` is the mapping. It is business data, a member of the store migration bundle (`conversion-receipts.json`), and it is the only place a source category ID is kept. Its structure is unchanged.

| Column | Meaning |
|---|---|
| `source_id` | The import source's identity (a UUID fixed for one source store). The same numeric category ID in another source has no claim on a receipt |
| `category_id` | The category's ID **in the source store**. It is a foreign system's identifier, never a native ID |
| `collection_id` | The collection the category became. Never rewritten |
| `original_path` | The category's public path in the source store, for example `/product-category/furniture/chairs/` |

Keys: `(source_id, category_id)` is the identity. `(source_id, collection_id)` and `(source_id, original_path)` are unique, so within one source a collection stands for exactly one category and a path for exactly one category.

A receipt is written in the same transaction as the collection it names. A receipt is never updated and is deleted only with the store. Deleting, hiding or renaming the collection does not touch it.

### 2.2 Conversion rules

One conversion run takes a source identity and the source's original-language categories: ID, parent ID, name, slug, description, image, search listing fields, original public path and the native IDs of the products directly assigned.

1. **One collection per category.** Every category becomes exactly one collection with explicit product selections and no rules, including a category with no products. A parent and its children are separate collections.
2. **Parents contain their descendants.** A collection's members are the products assigned to its category or to any descendant of it. The hierarchy itself is not stored; nested menu items carry it ([§5](#5-breadcrumbs)).
3. **The mapping is stable.** A category that already has a receipt keeps its collection ID on every later run. The run does not create a second collection, does not change the existing collection's title, handle, description, image, visibility or rules, and does not recreate a collection the merchant deleted.
4. **Runs add members, never remove them.** A later run (a resumed batch, or products imported after the categories) adds the source's memberships that are missing. It removes nothing and changes no merchant edit other than re-adding a product the source still assigns.
5. **An existing collection is never taken over.** A new collection's handle is the source slug in handle form; a slug with no letter or digit gives `collection`. When that handle is the reserved `all`, or is already used by any collection (the merchant's own, or a category converted earlier, such as a parent whose child has the same slug), the handle gets the first free suffix `-2`, `-3`, …. A collection with the same title or handle is never reused, merged into or overwritten.
6. **The order is fixed.** Categories are processed parents first, then by source ID. With a parent and a child of the same slug the parent gets the plain handle. The result does not depend on the order of the input.
7. **A conflicting replay is refused.** The same `(source_id, category_id)` with a different original path, or an original path already recorded for another category of the source, fails with `conversion_conflict` and changes nothing.
8. A category whose parent is missing from the input is converted as a top-level category. A cycle among parents, a repeated ID, an unknown product or an invalid path refuses the whole run.
9. **A translated term is not a category.** In a multilingual source, a term that translates another category creates no collection and no receipt. Its name, description and slug are the mapped collection's translation in that language ([§2.4](#24-translations)); its old URL is an ordinary redirect row of kind `merqa_collection` ([storefront-urls.md](storefront-urls.md) "URL redirects").

A category that appears under several parents in the source's navigation is still one category and one collection: navigation is a menu, and a menu may link the same collection from several places.

### 2.3 Replay sample

Source `S`, categories given as `id (parent) slug: direct products`:

```text
10 (0)  furniture: 1
11 (10) chairs:    2
12 (11) chairs:    3      child with its parent's slug
13 (0)  sale:      2, 4
```

The store already has a merchant collection with the handle `sale`.

| Source category | Collection handle | Members | Original path |
|---|---|---|---|
| 10 | `furniture` | 1, 2, 3 | `/product-category/furniture/` |
| 11 | `chairs` | 2, 3 | `/product-category/furniture/chairs/` |
| 12 | `chairs-2` | 3 | `/product-category/furniture/chairs/chairs/` |
| 13 | `sale-2` | 2, 4 | `/product-category/sale/` |

The merchant's `sale` collection is untouched. Running the same input again creates nothing and returns the same four collection IDs. Running it again after product 5 was assigned to category 12 adds product 5 to the collections of 12, 11 and 10 and changes nothing else.

### 2.4 Translations

`translation_fields` has no `product_cat` object type. A translation of a source category's name, description or slug is written as the `title`, `description` or `slug` of object type `merqa_collection` with the mapped collection's ID. The translation module resolves the collection through the receipt; a category without a receipt has no destination and its fields are reported, not stored.

### 2.5 Reading the mapping

Other modules ask for the collection of a source category by `(source_id, category_id)`. An unknown pair has no collection; nothing falls back to a slug or a title.

| Consumer | Use |
|---|---|
| Translation write side | §2.4 |
| Discount and rule import | A source rule that names a category is written against the mapped collection (`collection_ids`), never against a category ID |
| ERP-compatible interface | A product's `categories` field is a projection of its collections (§4) |

## 3 Old category URLs

A conversion receipt records the source identity for imports. It does not register a URL. A category path returns 404 unless there is an explicit [URL redirect](storefront-urls.md). Collection links use `/collections/<handle>`.

## 4 Projections for external consumers

The engine has no category to return. An interface that has to show a `categories` field (the WooCommerce REST v3 compatible interface) projects the product's collections: `id` is the collection ID, `name` its title, `slug` its handle. It must not return an empty array for a product that belongs to collections, and it must not invent a hierarchy. The products module's category projection is the one reader for that field.

A product feed's product-type attribute is the product's `product_type`; a feed has no category path.

## 5 Breadcrumbs

Breadcrumbs follow the menu path, not a category:

- Collection page: the path of the main menu's item that links the collection, then the collection. A collection that is not in the menu has only Home before it.
- Product page: the first of the product's collections that the main menu links, with that item's menu path; otherwise the product's first collection; otherwise all products.

## 6 Invariants

- No table, column, constraint, role grant, rule, discount, translation row or API field holds a native category ID or a category fact. The only category identifier in the store is `conversion_receipts.category_id`, a foreign system's ID. `scripts/ci/check-no-categories.mjs` refuses a product category table or column in the schema, the migrations, the role grants and the service queries.
- The pricing package still declares category inputs that nothing fills; they are removed with the discount model (unified plan, D1). Until then every caller passes none.

## 7 Product metafield conditions

A condition with `field=metafield` identifies a product definition by `metafield_key` (its exact `namespace.key`). Its operand is a string. Saving resolves the definition and checks the operand and operator against its type.

| Product definition | Operators |
|---|---|
| Single-line text | `eq`, `neq`, `starts_with`, `contains` |
| Integer, decimal | `eq`, `neq`, `gt`, `gte`, `lt`, `lte` |
| Boolean | `eq` |
| Date | `before`, `after` |
| List of single-line text | `contains` (whole element) |

Text comparisons are case-sensitive. Numeric comparisons use exact decimal values. Dates use YYYY-MM-DD. A missing assignment fails every comparison, including inequality. Deleted definitions leave a disabled condition in the editor. Membership ignores disabled conditions, and an empty set of active conditions contributes no automatic members. Rule saves recompute the collection. Product assignment changes evaluate only that product in collections referencing its changed keys, in the writing transaction. A product write (save, batch edit, CSV import, variant change) evaluates the products it wrote against every collection, in the writing transaction; other products keep their rows. A stock adjustment that leaves the stock status unchanged evaluates nothing, because rules read the status and never the quantity. Renaming or deleting a tag or brand evaluates the products that carry it against the collections with a rule on its name; creating one evaluates nothing. A finished, stopped or failed store import evaluates the products it wrote once, against every collection.
