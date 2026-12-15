# Translating a customer order email

[The English catalog](en.go) lists every phrase once, with its ID, source text and a context note. Subjects, inbox preview text, buttons, totals, payment instructions, withdrawal fields and footers all use this list. Several subjects and paragraphs have variants for a paid invoice, bank transfer, partial refund or partial shipment. See the condition around the phrase ID in `../templates/emails/` for the exact branch. Merchant policy text, notes, carrier and payment details come from the order.

Copy `en.go` to `<language>.go` in this directory. Keep `package catalog`, rename the array (for example `French`), and retain its inferred length, every ID and each named placeholder. Edit only the text, then add the base language and array to `Shipped` in `catalog.go`. The Go compiler checks the length. The catalog tests check the IDs, the placeholder names and counts, and render every supported email. The synthetic catalog under `testcatalog/qps.go` is used in tests only.

```go
{ID: "invoice.subject", Text: "Invoice for order #{number}"},
```

Placeholders can move within a phrase. The templates supply the raw order number in subjects (`{number}`), the escaped number in the body (`{order_number}`), the escaped first name or translated greeting fallback (`{first_name}`), formatted amounts (`{amount}`, `{refund}`, `{emphasized_refund}`, `{discount}`) and the escaped bank reference (`{reference}`). Use plain text and typographic quotation marks. Keep subjects on one line. The English newlines preserve the source layout and can be reflowed in another language. The saved merchant template remains a complete, editable Liquid email.

From the repository root run:

```sh
go build ./packages/go/domain/notifications/...
go test ./packages/go/domain/notifications/... ./services/jobs/internal/modules/notifications -run 'TestOrder(Catalog|Language|Customization)'
```

Before changing the English built-ins, keep the outgoing subject/body pair's SHA-256 (subject, one NUL byte, HTML) in `../historical.go` under its template key. This preserves switch-only saves from older versions.
