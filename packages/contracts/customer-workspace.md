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
for the shipping address). These are administrative details and do not grant
a tax exemption or change existing order addresses.

Send `delete: true` with the record's name, parent, ID and expected revisions
to delete it. Deleting a company removes its locations. An order or draft
referencing any affected location blocks the whole deletion. Customer profiles
are retained. Repeating the same command key never repeats a write.
A create or edit retry reads the current company or location, returning 409 if
it was deleted. Command receipts do not cache the contact directory.
