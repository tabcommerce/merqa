# Liquid email notifications

## Native order mail

A committed store event identifies the order and determines the recipient and template.

| Event | Template | Recipient and timing |
| --- | --- | --- |
| `order.created` | `new_order` | Active store owner when the order is placed |
| `order.paid` | `customer_processing_order` | Buyer when payment is confirmed |
| `shipment.created` | `customer_fulfillment_created` | Buyer when staff creates a package with **Email the shipment to the customer** selected, including partial shipments |
| `order.refunded` | `customer_refunded_order` | Buyer for the specific refund recorded against the order |

PostgreSQL supplies the recipient, order lines, addresses, totals, package tracking and refund details. The package UUID identifies the shipment event. A refund delivery retains both order and refund IDs for retries. Event payloads and River job arguments contain references. The notifications consumer commits its event receipt, delivery row and job together. Redelivery of an event reuses the event identity and leaves the original job and delivery intact. Each distinct partial shipment or refund can generate its own email.

Store owners can enable or disable each template in Settings › Notifications. All four switches default to enabled. Jobs checks the current switch before sending. The thank-you page confirms email only after the provider has accepted the buyer confirmation for that order. With no accepted confirmation the page shows the order status and number.

## Template languages

A customer's order email is written in the language the order was placed in (`orders.locale`): the confirmation, shipment and refund messages and every other one. Without a saved text or a built-in for that language, or when the order records none, it is written in the primary market's first language, then English. Emails to the store's team (`new_order`, `cancelled_order`, `failed_order`) always use the primary market's first language. Product and variant names follow the letter's language while the order line still carries the product's current name; a product renamed since keeps the name it was ordered under. Preview, test send, the invoice preview and a retried delivery follow the same rule for the order they show. Merchant-saved Liquid text takes precedence over the built-in text for that language. The built-ins include English, German, French, Spanish and Simplified Chinese. Numeric display uses the order locale, currency and stored precision. Shipping and billing addresses follow the destination country's ordering. The template switch is shared across languages. Settings, preview and test send use the same Liquid renderer. A preview or test of a real order prints its amounts as its delivery does; without an order, the sample's amounts use the primary market's currency, precision and first language.

The customer sign-in code (`customer_code`) is a localized key too, subject included. It is written in the language the shopper browses the storefront in, which Storefront sends with the letter (`/zh/` reads Chinese in a German store). Without that language, or when neither a saved text nor a built-in exists for it, the default language applies, then English.

The template list reports `by_language` for localized keys. Under `/api/v1/notifications/templates/{key}/languages`, GET returns the common enabled switch, revision, default language and an ordered list: default first, active market languages in document order, then remaining saved languages for this key. Each entry gives its base language, default/built-in/customized flags, fallback language (or null) and the resolved editor template. Without a markets document the default is null and the list empty. Preview and test take that template, including unsaved edits. All routes require settings.manage.

PUT to `.../languages/{language}` takes the revision and a changed switch and/or both subject and HTML. POST to `.../languages/{language}/restore` takes the revision and deletes that language's row. Both return the refreshed document. Writes require a listed language and the common live revision, shared with the original template PUT. For a customer order email the legacy list and PUT use the default language’s saved pair when it exists and otherwise use the live pair. A switch-only legacy PUT leaves the text untouched. Replacing or restoring the default text neutralizes the old edited pair in the same transaction. Changing only the switch preserves every text. Switching the default market language before replacing the legacy pair moves it with the default.

## Provider and deliveries

The store configures one provider, SMTP with TLS or Resend over HTTPS. Credentials are sealed and omitted on reads. A successful test send verifies the current provider configuration revision. A configuration change requires a new successful test. A delivery without a verified provider records a retryable failure with reason `no_provider`.

Jobs records the provider and claims the pending delivery before the external call. A confirmed temporary rejection returns to pending until the attempt limit. Resend uses the event UUID as its idempotency key and SMTP derives a stable Message-ID. Ambiguous outcomes remain unknown for explicit resolution. Replaying a completed job leaves its state intact.

The deliveries list shows up to 100 failed or unknown non-test deliveries in descending time order. Test renders go only to the merchant-supplied recipient. A test delivery remains distinct from order mail and cannot cause an order receipt to claim that confirmation was sent.

## Test emails and preview

`POST /api/v1/notifications/preview` renders the draft subject, HTML and derived plain text. `POST /api/v1/notifications/test` sends the draft with a `[Test]` subject prefix to the single address entered by the operator. Test records are marked separately from transactional mail. A provider configuration is verified only for its current revision.

## Plain-text part

The transport derives the plain-text part from rendered HTML and sends both parts.

- Hidden elements (`display:none`, `visibility:hidden`, `hidden`), `head`, `style`, `script` and comments are dropped: the preheader is not repeated and nothing invisible in the HTML appears in the text.
- `h1` is underlined with `=`, other headings with `-`; paragraphs, headings, tables and lists are separated by a blank line.
- A link reads `label (address)`, or the address alone when the label is the address; `mailto:` shows the address. A button (a padded or inline-block link) is its own line `label: address`. Only `http`, `https` and `mailto` addresses are shown.
- Images show their `alt` text; images without it and 1×1 tracking pixels show nothing.
- A table row of one-line cells is one line with the table's columns aligned; a row with multi-line cells stacks them, its one-line cells joining the first line. Lists use `- ` and `1. `.
- Lines wrap at 78 columns at spaces and between CJK characters; a word, address, code, reference or IBAN group is never broken. Entities are decoded.

SMTP messages carry `Date`, a `Message-ID` derived from the delivery key at the From domain (the same on a retry of the same delivery), RFC 2047 encoded and folded `Subject` and display names, and both parts as UTF-8 quoted-printable, so no line exceeds 78 octets except an unbreakable header token. Resend receives `html` and `text` and sets its own `Date` and `Message-ID`. Only `review_invitation`, `review_reminder` and `subscription_confirmation` carry unsubscribe headers ("One-click unsubscribe"); every other template (order emails, codes, withdrawal, contact, account emails), Admin test sends and platform mail carry neither, whatever their context holds.

## One-click unsubscribe

Review invitations and reminders support RFC 8058. Subscription confirmation carries its page link without a one-click POST. Transactional order messages carry neither unsubscribe header. The public unsubscribe endpoint and review-token rules are defined in the storefront API and review contracts.

## Order email deliverability

`GET /api/v1/notifications/order-email-deliverability` uses the session’s selected store and the same `settings.manage` permission as notification settings. No request body. The private, no-store response is wrapped in `data` and contains:

- `deliverable` and `reason`. Only `ready` is true. An accepted test verified this exact configuration revision. `no_provider` means there is no usable SMTP or Resend configuration. `provider_unverified` means a usable configuration still needs an accepted test at this revision. `provider_state_unknown` means the service could not read or decrypt the settings. The service makes no external calls and has no independent sender-domain or current provider-wide rejection signal.
- `failed_last_7_days` counts distinct non-test order deliveries with a confirmed failure in the rolling seven days, including those later retried or resolved. `awaiting_retry` counts all retained non-test order deliveries currently failed. Both cover merchant and customer order templates. An ambiguous send alone contributes to neither count.
- `last_delivered_at` is the UTC time of the most recent confirmed provider acceptance for an order, or null. Manual resolution cannot advance it. Historical acceptances are included when a provider receipt proves the outcome. Inbox arrival is outside the platform’s observations. An unavailable statistics read returns 503.
- Explicitly retry a failed event from the existing deliveries list with `POST /api/v1/notifications/deliveries/{id}/resolve` and `{"state":"pending"}`. Use `GET /api/v1/notifications/deliveries?retryable_order_emails=true` to see up to 100 unresolved failed order emails, even when newer unknown or unrelated deliveries fill the default list. Refreshing after retries exposes the next batch. Each successful resolve to pending submits one job atomically. The worker checks the current verified revision before sending. The backend does not schedule a bulk resend on verification.

A new delivery that fails before sending because the store lacks a verified provider exposes `failure_reason: "no_provider"` in the existing deliveries list. Older failures keep their original evidence.

The notification summary supplies Home and the setup checklist. The `order_email` launch check uses the same readiness decision. A warning has a stable `reason`; acknowledge that exact value with `acknowledged_order_email_reason` when opening the storefront or activating a domain.

## Bounces and complaints

The store's Resend account reports what happened to a message after it accepted it. `POST /api/hooks/resend` on the Admin host receives these reports. The route has no session, because the signature is the credential. Admin's Settings › Notifications shows the endpoint as `<Admin origin>/api/hooks/resend` and takes the webhook's signing secret (`whsec_…`).

- **Verification.** Resend signs events the Svix way: `svix-id`, `svix-timestamp` and `svix-signature` (`v1,<base64 HMAC-SHA256 over id.timestamp.body>`, possibly several, space-separated). The key is the secret's base64 part. A timestamp more than 5 minutes off is refused. With no secret saved the endpoint answers 404. With a bad signature it answers 401. With a malformed body it answers 400. When the secret cannot be opened or the database fails it answers 503, and Resend retries. The body is limited to 64 KiB. A verified event is answered 204. The secret is sealed with the store's sealing key, never returned, and travels in the exit archive as a sealed field.
- **What is listed.** `email.bounced` with `bounce.type` `Permanent` lists each recipient as `bounced`, with `Permanent/<subType>` as its detail. `email.complained` lists each recipient as `complained`. Temporary bounces and every other event are acknowledged and change nothing. Addresses are kept as the bare address in lower case (`public.email_suppressions`). A bounce outranks a complaint: a later complaint does not weaken a listed bounce. A replayed event changes nothing but its time. The delivery that carried the message (`provider_id` = the event's `email_id`) gets `feedback: "bounced" | "complained"` in the deliveries list.
- **Policy.** The policy follows common practice for transactional senders (and the providers' own suppression lists).
  - A permanent bounce stops every email to the address: the mailbox does not exist, and further sends only harm the sender's reputation.
  - A complaint stops only email the recipient did not need to complete something: review invitations and reminders, and subscription confirmations.
  - Mail that completes the recipient's own purchase or request still goes after a complaint: order, shipping, refund and withdrawal emails, sign-in codes, and mail to the store's own team.
  - Order emails and sign-in codes to a bounced address fail visibly with `failure_reason: "recipient_suppressed"`, so the merchant sees them and can send again once the address is removed.
  - Review invitations end as `suppressed`, the same terminal state as an unsubscribe.
  - A suppressed address asking for a newsletter gets no confirmation. The form answers as it does for anyone, so it does not reveal the list.
  - Form-submission notices leave out bounced team addresses.
  - Test sends are not filtered: the merchant typed the address.
- **Admin.** These routes use the `settings.manage` permission, with private, no-store responses wrapped in `data`.
  - `GET /api/v1/notifications/email-feedback?search=` returns `webhook_configured`, `webhook_path`, `last_event_at`, up to 200 `suppressions` (most recently reported first) and `total`.
  - `PUT /api/v1/notifications/email-feedback/webhook` with `{"secret"}` saves the secret. An empty secret removes it. An invalid one answers 422 `email_feedback_secret_invalid`.
  - `POST /api/v1/notifications/email-feedback/suppressions/remove` with `{"address"}` lets the store send to the address again. An address that is not listed answers 404 `email_suppression_not_found`. Removing an address does not resend what the list stopped. An order email that failed with `recipient_suppressed` can then be retried from the unsent list. A review invitation stopped by a complaint stays ended, as after an unsubscribe.
- **Export and erasure.** Both tables are in the owner export (`notifications.json`, `email_feedback` without the secret, and `suppressions`) and in the exit archive. A customer erasure does not remove a listed address: the list exists to keep mail from going to it.

## Withdrawal acknowledgement and merchant notice

See [Withdrawal from a distance contract](withdrawal.md) for the market setting, request and response fields, storage and delivery rules. These deliveries resolve the withdrawal receipt by its customer or merchant event ID.

## Deployment-managed delivery

With MERQA_HOST_MAIL_URL set, the server reports config.provider = managed, config.from = the deployment's sender (empty until ready), verified = sender ready. Provider and webhook changes return 403. Historical local suppressions remain visible and removable. Hosted blocks require support. Test sends are restricted to the authenticated staff email. Readiness is managed_pending while no sender is bound. A managed launch check reads the remote state before the password transaction. Saved credentials remain dormant. Unset restores local settings. Only the engine contacts the HTTPS URL with its MERQA_HOST_EDGE_TOKEN bearer. GET returns {"from":"hello@example.org","custom_domain":"example.org"} or an empty from when pending. POST carries key, from, to, optional sender_name, optional bcc, subject, html, text, optional reply_to, list_unsubscribe and list_unsubscribe_post. The relay enforces sender ownership and suppression at send time. It returns status accepted with id, failed or unknown. HTTP 429 means retry before acceptance. Dial failures and explicit pre-acceptance throttling can be retried. Ambiguous responses do not authorize automatic replay. Transactional order, login and staff form emails set transactional to true. A permanent bounce stops all sends, a complaint stops non-transactional ones. Suppressed deliveries return status suppressed.

Managed notification settings include a sender profile (name, reply_to, local_part, domain), default_name and default_reply_to. Blank overrides inherit the store name, contact email and deployment address. An empty domain locks the entire address. A custom domain permits a local part only on that exact domain, defaulting to hello. A domain change deactivates the old local part. PUT accepts the existing managed provider and effective address, sender profile and current revision only. Credentials, transport and domain changes are forbidden. Store settings hold only the profile and revision, separately from provider credentials. API and Jobs re-read current defaults on send.
