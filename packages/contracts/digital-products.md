# Digital products

A physical item may include files. A virtual service may have none. Only explicit
file assignments deliver content. The legacy downloadable bit grants nothing.
A product assignment applies to all variants unless the variant replaces it.
An additive variant shares the default files and adds its own, once per file.
An assignment with `variant_id` zero is the product default. A positive
ID must resolve to a current variant of that product. The assignment binds
to its sale item UUID. Deleting the variant removes the override, including
its ordered file links. Reusing its number cannot restore the override.
Changing product kind clears the default. Supply a new default explicitly
for the new structure. Neither change affects existing grants.

Each assignment links up to 20 distinct ready files. The store archive
preserves file order and sale item identities. Upgrades stop for missing
variants, mismatched owners or unavailable files so a merchant can repair
the original assignments before retrying.

A zero limit or lifetime means unrestricted. Expiry runs from payment.

## Merchant

Product writers upload a ZIP or PDF with POST /api/v1/products/digital-files
(multipart field file, UUID header X-Merqa-Idempotency-Key, 32 MiB per file). A file has an immutable id,
digest and byte length. PostgreSQL holds metadata, delivery policies and audit history. Files are staged
and atomically installed under `<ASSETS_DIR>.private/downloads` with mode 0600.
All processes serving a store share that private volume. Only verified, ready
objects can be assigned. Downloads verify the opened file and stream from
the same descriptor. The store archive contains these objects under
`private/downloads/`. Restore verifies each digest before opening the store. Private files have no media URL. The product editor
submits assignments with the product write. An explicit historical replacement
updates only grants for that product and old file, preserving usage and expiry.
Order readers see delivery state and transfer history. Order writers may reset,
extend or revoke a grant. Revocation survives both replacement and reset.

## Buyer

At order creation each matching line freezes its file ids and limits. Order
reads expose file names, sizes, limits and status. Payment is authoritative,
not a redirect, event or mail receipt. A full refund, cancellation, dispute
hold or fully refunded line prevents further transfers. A line loses access
when all units have been returned or its positive price including tax has
been fully refunded. The same eligibility test runs after locking the grant
and order for both a new transfer and a retry. Partial monetary refunds
leave unrelated lines available. A receipt or authenticated
customer must own the order. Guests can also use a single-use code sent to their billing email without registering. Proofs expire after 15 minutes. Transfer requires an explicit same-origin POST.
A retry id belongs to one file and grant for a short window. Viewing mail,
listing files and probing an address never consume a download. Count only one
reservation per transfer and keep failures distinct from completed streams.
Responses are private attachments. Do not cache or log credentials.

## Checkout and retention

A file-only product or variant defaults to one unit per order, including
manual orders and drafts. A draft cannot split a restricted item across lines. Opting into multiple
quantities still delivers one set per line. Mixed orders keep physical shipping
and full billing. For free and store-settled file-only purchases the buyer can
omit name and street. Country and regional fields still follow tax rules.

An optional merchant acknowledgement appears only for affected lines. Equal
texts are combined. Submission checks a digest of the current wording and
records the accepted text on the grant. A changed notice requires confirmation
again before placing the order. Manual orders do not claim buyer acceptance.

Signed-in purchases and guest recovery show the latest 500 grants. The order
report pages through all events in groups of 100, newest first. Each list is subject to the same access
rules. A guest receipt uses the existing order key window of 24 hours. Email
links take the customer to that receipt, never straight to a file. A five-minute
retry window only applies to the same completed attempt, grant and version.
A second request cannot duplicate an in-progress transfer.

The retention worker releases interrupted reservations over an hour old and
prunes unreferenced uploads older than seven days in batches of four. A file
referenced by a draft, sale or transfer event survives pruning. Subject erasure
clears network addresses and user agents without removing delivery history.
