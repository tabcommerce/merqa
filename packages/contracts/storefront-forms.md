# Native storefront submissions

An active built-in form exposes its public fields and positive integer `revision` at `GET /api/storefront/v1/forms/{id}`.
Submit same-origin JSON to `POST /api/storefront/v1/forms/{id}/submissions` with
the displayed `revision`, `values` (an object keyed by field ID), `proof` (a storefront challenge for action
`form`), optional `website` (honeypot, must be empty), optional `locale`, and an optional `idempotency_key` for retries. After abuse checks, the store first checks for a receipt matching the form, key, revision, locale and values. A matching replay succeeds without another notification, even after the definition changes. Changed intent under an existing key returns 409. A new submission with a stale revision also returns 409 and requires a refresh.
The maximum request body is 64 KiB. Preview hosts cannot submit. Success returns
`{data:{state:"received"}}` after the submission, identity-only event and mail
job commit. Only configured merchant recipients can receive a notification.

The Starter contact section fetches the definition at `GET /api/storefront/v1/forms/contact` before submission. It posts `form_id`, `revision`, name, email, text, custom fields by key and an idempotency key to `POST /api/storefront/v1/forms/contact`. It uses the active form with handle `contact`, whose field keys must match those three fixed inputs. Each custom field label must map to exactly one key in the displayed definition. The storefront challenge middleware verifies its proof header.

The Admin collection is `/api/v1/forms` (GET, POST), and the resource is
`/api/v1/forms/{form_id}` (GET, PUT, DELETE). Definitions have `handle`, `title`,
`fields`, `status` (active or archived), `notify_emails`, and `success_message`.
Create takes an `idempotency_key`. Update and delete check `expected_updated_at`
against the current definition. Each field has `key`, `label`, `type`, `required`,
optional `help` and `placeholder`, and `options` for choice fields. Field types are
text, textarea, phone, email, select, radio, checkbox and consent. Checkbox
answers are arrays of choices. Consent is boolean.

Both the collection and `/{form_id}/submissions` accept `page`, `per_page`
(default 25, maximum 100) and `q`. Lists return items, page, pages and total.
The definition list also accepts status. The submission list accepts submission_id
and returns field columns keyed by revision and field key. Each submission includes
the original title, fields, options, consent text, locale and revision. For known
definitions, `definition_digest` is the lowercase SHA-256 of the UTF-8 PostgreSQL
JSONB representation of the array containing the frozen title and ordered fields.
The form has one question set. The answer records the shopper's locale. Choice
strings serve as both labels and submitted values. Revision zero and
`definition_unknown: true` identify answers collected before version capture.
These rows omit the digest. Display their raw keys. Never substitute today's
field labels. CSV includes the digest (blank for unknown definitions), locale and
revision, and keeps
columns from different revisions separate. Download the entire form as CSV
from `/{form_id}/submissions/export`. Deleting a form deletes its submissions.
Owner-created public API credentials with forms.read can read
`/api/public/v1/forms/{id}/submissions` with an exclusive before_id cursor.

## Article comments

`POST /forms/comments` lists approved native comments for a published, unprotected
article, 20 per page (page 1–10000), with `comments_open`, `items`, `page`, `pages`,
and `total`. Items contain only `id`, `author`, plain `text`, and `created_at`.
Emails, IPs, pending comments and product reviews are never public. Existing approved
comments remain readable after comments close. Product IDs and private articles fail.

`POST /forms/comment` accepts `article_id`, `name` (1–100), `email` (max 254),
`text` (1–5000) and `idempotency_key` (16–100 URL-safe characters). Comments belong
to native article comments, not product reviews. New submissions require open comments;
native login-required policy is respected (anonymous submission is refused), as are
native spam/flood checks. New comments await moderation. No purchase or star rating
is required. A durable native comment receipt makes retries return the same `id`
and current `state` (`pending`, `published`, `removed`). Changed intent with the same
key is a 409. Merchant moderation continues to use native comment state.

### Newsletter consent

`POST /forms/subscribe` accepts `email`, `consent:true` and `idempotency_key`.
The server supplies the verified storefront origin for email links. Private native
`merqa_subscription` records store normalized email, consent time, state and hashed
capabilities. This never creates a customer account. Successful public response always says
`confirmation_required`, including existing subscribers, avoiding address disclosure.
At most one accepted confirmation attempt per address per hour; transport retries never
resend an unknown operation. An explicitly rejected mail attempt returns 503 and permits
an explicit retry with the same intent/key, subject to the existing rate limit. Only a
known rejection bypasses the email cooldown; an accepted or unknown attempt does not. New pending consent expires after 48 hours. Confirmed consent
is required before a subscriber can be treated as subscribed. Email sending for
marketing campaigns is not implemented by this endpoint.

Confirmation and unsubscribe links open `/subscriptions/` with a 256-bit capability
in the fragment. GET only shows a confirmation screen; an explicit same-origin JSON
POST to `/forms/subscription` with `action:confirm|unsubscribe` and `token` changes
state. Confirm is idempotent and cannot reactivate unsubscribed consent. A new opt-in
requires a new confirmation. Unsubscribe is idempotent and also cancels pending consent.
The capability authorizes confirmation and withdrawal in either storefront proof mode.
When storefront proof is enabled, a new opt-in requires a fresh proof.
The token is never written to URLs/query strings, logs, analytics or browser storage.

## Two-step withdrawal

See [Withdrawal from a distance contract](withdrawal.md) for the market setting, request and response fields, storage and delivery rules.
