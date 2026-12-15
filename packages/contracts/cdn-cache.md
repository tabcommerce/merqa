# Storefront caching and whole-store purges

Self-hosted stores can run independently. Without `MERQA_HOST_PURGE_URL`, content
writes create no purge events.

| Response | Cache-Control |
|---|---|
| Anonymous cacheable pages with market and language in the path | `public, max-age=0, s-maxage=3600, stale-while-revalidate=60` |
| Scheduled price change | Shorten shared freshness to the change time without extending the stale window |
| Password protection, preview, account, cart, checkout, session or market cookies, personal content | `private, no-store` |
| Delivery pending over 30 seconds, failed or dead | `public, max-age=0, s-maxage=0, must-revalidate` |

Classify private requests before any edge lookup, including stale hits. Enforce
access restrictions on existing hits and resume shared caching after purging all domains.

## Delivery

Product, variant, price, collection, page, theme publication, market, language,
password, suspension and unlock changes enqueue a shop purge in the same transaction.
Rollback emits nothing. Restore isolation pauses delivery.

POST JSON to the configured HTTPS URL (`/engine/{slug}/purges`) without redirects.

```json
{"event":"product-42-v7","revision":"7","scope":"shop"}
```

Use a stable 1–180 byte event ID, increasing decimal revision string and fixed
`shop` scope. Send `MERQA_HOST_EDGE_TOKEN` as the bearer credential and HMAC-SHA256
key. `X-Merqa-Time` contains decimal Unix seconds. `X-Merqa-Signature` is the
lowercase hex MAC of the timestamp text, ASCII dot and exact JSON bytes. The
receiver allows five minutes of clock skew.

Retry the same event, revision and scope with a fresh timestamp and signature.
A 2xx confirms durable receipt. A 409 means a conflicting revision and marks the
event dead. Network and 5xx errors use exponential backoff with eight attempts.
Deduplicate by store and event across all domains and resources.
