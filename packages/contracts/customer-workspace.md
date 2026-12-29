# Customer operations workspace

The store owns customer profiles in `commerce.customers`. A profile exists independently of a login, consent or a saved address.

## Identity and profile writes

A placed guest order with a valid billing email creates or reuses a customer in the same transaction. Active checkout recovery, confirmed subscriptions and account sign-in also establish profiles. The normalized email identifies the profile within the store. Orders keep a separate `guest_checkout` flag for receipt access. A profile association never authenticates the shopper. The directory reads profiles and groups orders by customer ID. The `registered` flag reflects an account binding.

A profile’s [discount subject](discounts.md#usage-limits) is internal and remains stable across changes to contact details. Discount matching never creates a session, grants access to an address book or order, or authorizes purchases for a company.

Customer URLs use an opaque identifier derived from the normalized email. Use the required `metafield_owner_id` string from the customer summary or detail to read and write fields, including before first login. Profile writes never change historical order addresses, totals or associations.

`GET/PUT /api/v1/customers/{customer_id}/profile` reads or conditionally replaces first_name, last_name, phone, billing and shipping addresses with expected_version. Version covers only the editable profile. Identical desired intent is replayable; different stale writes return 409. Inputs are bounded, country codes validated, and account roles/credentials/email are never accepted as writable fields. Authorization requires customers.read or customers.write.

Consent is read from native `marketing_subscriptions` records: not_subscribed, pending, subscribed, unsubscribed, with recorded timestamps. Profile changes, segment changes and tags cannot grant consent. Confirmation and unsubscribe continue through the existing storefront subscription flow. The new checkout opt-in from main reuses this flow.

## Segmentation and bulk work

`GET /api/v1/customers/workspace` accepts q, page/per_page, country, registered, consent, tag, min_orders, min_spent, last_order_before. All predicates combine with AND before counting and pagination. Monetary thresholds use store-currency decimals, not browser floating-point arithmetic. Stable order is latest_order descending, email ascending. Native data is reread on each request.

`GET/PUT /api/v1/customers/segments` manages at most 20 shared named UUID filter definitions in the store under an expected version. No membership snapshot is saved. A segment automatically reflects later orders, profile or consent changes.

`POST /api/v1/customers/bulk-tags` accepts at most 100 explicit customer identities with their annotation versions and a bounded set of tags to add/remove. Each item returns applied/conflict/not_found/rejected/unknown. Retries of an already satisfied add/remove intent are idempotent. Other tags and notes are preserved; there is no claim of an all-or-nothing batch. Single-customer annotation writes use the same conditional/version rules.

`POST /api/v1/customers/export` exports at most 100 explicit selected customers, including native consent status. CSV cells are escaped and formula-leading values are neutralized. No external contact import or campaign send occurs as an implicit export side effect. Marketing engagement will use the separately authorized Klaviyo integration and its explicit consent checks.

## Acceptance

Database fixtures prove registered and guest edits, unchanged historical orders, stale-write rejection, native consent visibility without opt-in by profile edit, segment filters before totals, immediate changes after native order edits, per-item bulk conflicts and cleanup. API tests prove tenant identity and validation; pure tests cover URL/filter transitions and CSV formula neutralization. Local desktop/mobile browser acceptance covers editing, saved segments, bulk results and export.

`GET /api/v1/customers/by-review/{review_id}` (`customers.read`) answers `{id}`, the customer id of a product review's author, or 404 when the review has no author email (product-reviews.md). The Admin route `/customers/by-review/:reviewId` resolves it and replaces itself with the customer page.

## Purchasing for a company

Use `GET /api/v1/custom-data/companies?buyer={profile_id}` to list a customer's locations. A location's `purchasing.buyers` maps profile identifiers to `ordering` or `admin`. Changing the email or deleting a profile revokes its assignments. Saving a manual order with a location requires an assigned customer. A draft retains its company selection and purchase order number when reopened.

An authenticated checkout offers `company_locations`. Select one by sending `company_location_id` with the checkout customer update, or the empty string for a personal order. Submit the selected ID and `company_revision` with the current quote. A client can also include `purchase_order`. The server checks membership, price, destination and revision again at submission. Only an eligible company checkout offers `company_terms`.

## Company directory

`GET /api/v1/custom-data/companies` requires `customers.read`. With no filters it lists
companies. Use `parent` for locations, `id` for a single record, and `buyer` for
purchasing assignments. Search with `q` by name, external ID or primary contact.
Results are ordered by ID. When `has_more` is true, pass the last of the 50 IDs
as `after`. Company counts include distinct location buyers and the main contact.
A main contact alone has no purchasing rights. Only a customer's current profile
ID can be assigned. Contact names and emails come from the customer directory.
`ordering_approved` means at least one buyer can order at the location or one
of the company's locations.

Only readers with `orders.read` receive `order_summary`. Orders belong to the
location recorded at purchase, even after contact changes. `total_orders`
excludes drafts, which are counted in `draft_orders`. `total_sales` is the
decimal sum of paid orders less refunds in the shop's `currency`. An empty
string means that a historical shop amount cannot be determined.

`POST /api/v1/custom-data/companies` requires `customers.write`, an idempotency key,
the expected schema revision and the record revision (ID and revision "0" for
creation). Set parent "0" for a company. A company may include an
`initial_location` with its own name and purchasing policy on creation.
Both records commit together. An existing company can also have no locations.
Companies and locations each have a separate, case-insensitive external ID
namespace. Each accepts a private note. Omit optional profile fields on edit
to preserve them. Use an empty string to clear a text field or main contact.
A location can record a tax ID and a separate billing address (empty object
for the shipping address). These settings apply to future purchases. Existing
orders retain their original addresses and tax amounts.

Send `delete: true` with the record's name, parent, ID and expected revisions
to delete it. Deleting a company removes its locations. An order or draft
referencing any affected location blocks the whole deletion. Customer profiles
are retained. Repeating the same command key never repeats a write.
A create or edit retry reads the current company or location, returning 409 if
it was deleted. Command receipts do not cache the contact directory.

### Location catalog assignments

Assign catalogs to locations. Each location accepts up to 25 distinct catalog IDs.
Send the full list in `purchasing.catalog_ids` and its first ID in `catalog`
(or an empty string for no assignment). An explicit empty list clears the
assignment. Omitting the list and echoing the existing first ID preserves the
other IDs for older clients. Changing assignments in the company editor
requires `markets.read` in addition to the company write permission.

From a catalog, use `GET /api/v1/catalogs/{catalog_id}/company-locations`
with `markets.read` and `customers.read`. Search names and external IDs with
`q`, optionally filter to `assigned_only=true`, and pass the last location ID
as `after` while `has_more` is true. The response includes the catalog settings
`version`, the unfiltered `total_assigned` and each location's `revision` and
`catalog_ids`. Catalog list entries include a read-only `company_location_count`
for customer readers. Omit that field when replacing catalog definitions.

To assign or remove this catalog across companies, send a PUT to the same
path with `expected_version` and 1–200 `changes`. Each change contains a
location `id`, its `revision` and a boolean `assigned`. Both read and write
permissions for customers and markets are required. The batch commits
atomically. A stale revision or version returns 409. Unchanged memberships
leave the revision unchanged. The result counts changed locations in `updated`.
The operation preserves every other catalog and purchasing setting.
Remove all assignments before deleting a catalog.

### Location tax and payment settings

New locations default to a fixed shipping address. A location without one
must submit orders for review unless one-time shipping is enabled. Its
separate billing address supplies the billing destination without replacing
the signed-in buyer's email. Selecting a personal order clears company terms.

An administrator with `customers.write` can preview a VAT check with
`POST /api/v1/custom-data/companies/validate-vat` using `country` and `tax_id`.
Saving the location independently verifies the number. A location can return
`vat_status` and `vat_checked_at`. Neither is writable. A tax ID by itself
does not remove tax. A merchant can select either `purchasing.tax_exempt`
or `purchasing.reverse_charge`. Reverse charge requires verified registration
in the delivery country, an EU fulfillment origin and a different EU or UK
destination. Unknown or mixed origins keep the standard tax rules. Exempt
locations pay the listed price with no additional merchandise or shipping tax.

Fixed shipping addresses and separate billing addresses must pass checkout's
country-specific destination checks when saved. A 422 response identifies the
field, such as `body.initial_location.billing_address.postcode`. Buyers with
a legacy incomplete fixed address see `company_address_invalid` and can
choose another location or ask the store to correct it. Removing buyers alone
remains possible while the address needs correction. A one-time destination
can be completed at checkout. If supplied, its starting address needs a street,
country and a city where the country requires one.

A location with net terms can require an integer `purchasing.deposit_percent`
from 1 through 99. Zero disables collection. The server rounds once to the
currency's minor unit, using the order total for automatic checkout and
the discounted merchandise subtotal before tax and shipping for drafts.
An amount rounding to zero or the full order cannot be split. A review
draft shows the proposed amounts and takes no payment. The final order
freezes the deposit and balance in its currency. The full order total
remains unchanged. See [recording offline payments](company-deposits.md).
Saving or approving a storefront company draft preserves its original currency,
exchange rate, charges, discounts, deposit, line IDs and customization. The store
checks current purchasing access and effective terms. A private location note
or a product price change alone does not invalidate the quote. The merchant can
edit the PO and order note, and can correct the street for a one-time delivery
within the same city, region, country and postal code. Changes requiring a new
quote, including switching to personal shopping, are declined without changing
the draft or inventory. Create a separate order for those changes.
When quoting shipping for a company in the order editor, include the decimal
strings `customer_id` and `company_location_id` together. The server checks
the buyer's assignment and applies the location's tax treatment.
See [VAT configuration](company-vat.md) for registry requirements.

Order lists accept positive decimal string `company_id` and
`company_location_id` filters, including draft orders. Both require
`customers.read` and `orders.read`. The intersection is applied before
counting and paging, using the location on the order.

### Theme carts and shared checkout

A cart can return a signed-in buyer's `company_locations` and
`company_location_id` even before the first item is added. Offer a personal
option alongside authorized locations. A location-only update starts a cart
for browsing the [combined catalog selection](catalog-pricing.md#choosing-an-offer). Removing the last item keeps the location until
the buyer switches, the cart expires or the buyer loses access.
Use the opaque decimal string IDs without converting them to JavaScript numbers.
Send `PUT /api/storefront/v1/checkout/customer` with
`{"company_location_id":"71"}` or an empty string to switch to personal shopping.
Use the same market, locale, cookies and write queue as the cart. Redraw from
the returned checkout's `cart`. The server decides which products and prices
apply. Do not persist the directory or calculate company prices in a theme.

When the market cannot use all assigned catalogs, cart and checkout reads
return a retail preview with `company_catalog_unavailable`. The original cart
is preserved. Return to the original market, switch to a compatible location
or select personal shopping before editing or submitting the cart.
An expired quote clears the company selection and its addresses on refresh
or the next cart edit. Reload before reselecting a location or checking out.

The shared checkout reads the selected location and revision again. Submit
`company_location_id`, `company_revision` and any `purchase_order` with the
confirmed total. Use `company_terms` for payment terms or draft review.
The [shared account center](customer-account-pages.md#company-purchases)
and receipt use the order snapshot. Older themes can still select a company
at checkout without adding a company control to their cart.
