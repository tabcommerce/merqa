# Native translations

A migration page uses a transaction-bound `translations.Writer` from the API translations module. The caller commits translation changes and its checkpoint together and rolls back on error. Keys consist of native object type, native object ID, locale and field. The batch contains source text and translated text. Identical replay preserves the revision. The writer accepts locale-only overrides. Deleting a native object removes all its translations.

Product and variant fields include title and description. Collection translations use the native storage discriminator `merqa_collection`; the import API accepts `collection`. A source category requires a conversion receipt from that source. Unmapped category IDs are returned for reconciliation. Page overrides retain their native page ID. Theme translations retain the theme UUID and the file, section, block and setting coordinates used by theme transfer.

Storefront resolves each nonempty field independently in requested language, market default language and primary market default language order. The native field supplies the final default.

## Import transaction

Construct the writer with `translations.NewWriter(tx)`. Pass native IDs to `Upsert(ctx, fields)` and the source UUID and source category IDs to `UpsertCategories(ctx, source, fields)`. Category reconciliation returns sorted distinct missing IDs. Every translated field carries `ObjectID`, `Locale`, `Field`, `Source` and `Value`. Direct upserts accept `product`, `product_variant`, `collection`, `page`, `post`, `menu_item`, `product_option`, `product_option_value`, `metafield_definition`, `metafield_value` and `image`. A post is a blog article. Images use the uploaded media ID and the alt field. A menu item and a product option value use the opaque numeric ObjectID returned by the translation list. Their IDs are scoped to their menu or option and survive reordering. Parents must already exist in the migration transaction. Use one entry per field key. Option and option value deletion removes their translations. A shared metafield label survives individual document changes. `DeleteObject(ctx, kind, id)` also removes overrides explicitly.

## Admin catalog editor

Product, collection, post, menu item, product option, product option value, metafield definition, metafield value and image list, read and save use the existing translation REST routes. The editor accepts an applied target locale, checks the version of the entire object and saves the submitted fields atomically. A null value clears an override. The saved-themes migration member carries localized theme documents and their revisions. The translation fields member carries all numeric-ID resource types.

Use `product_option/name` and `product_option_value/name` with row IDs. The `metafield_value/label` source ID is commerce.translation_child_id(definition ID, source value), shared by all owners using that definition and value. The editor lists distinct values of public product and variant definitions for single-line text (including lists), numbers and booleans, independently of filter activation.

Product and variant definitions use `metafield_definition/name` with the definition ID. Removing a definition removes its name translations. The storefront only projects names of public definitions. Specifications and filter titles follow the language fallback chain. Option value translations also supply the displayed variant title, cart and checkout choices. Explicit variant title overrides take precedence. The cart, the mini cart, the checkout and the order-received and pay pages name products and choices in the language the page is read in, whichever language they were added in. An order line whose product or choice has been renamed since shows the words the order kept. Order snapshots and outbound catalog integrations retain source selections.

## Admin translation CSV

`GET /api/v1/translations/export` exports one filtered page of up to 50 catalog objects or published page titles for one applied target locale. Both collection names use the same storage and retain the requested name in the file. An empty page returns only the header. Each field carries its original digest and the resource version, including revisions left by explicit clears. Page CSV versions hash the editor token to lowercase SHA-256 hex.

`POST /api/v1/translations/transfer` validates the entire file (up to 1,000 fields, 50 resources and 2 MiB) before processing resources in first-seen order. Preview checks sanitized changes and URL availability without writing. Apply rechecks each resource under the translation lock and commits it independently. Blank sets skip, and only overwrite permits explicit clears or reconfirms outdated values. Changed originals conflict even in fill-missing mode. A retry with no changes skips the version check. Each apply records one audit summary without source or translated text.
