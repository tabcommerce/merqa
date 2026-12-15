# Engine runtime metrics

Disabled by default. Only the parent process listens. Set `METRICS_ADDR` to
a literal IP or hostname and a nonzero numeric port. Use `127.0.0.1:9091`
for local access, `fly-local-6pn:9091` on Fly, or the container's own
hostname on Docker (for example `merqa:9091` if its hostname is `merqa`).

The engine resolves a name once at startup. Every address must be loopback,
RFC 1918 or IPv6 ULA. A failed or empty lookup, a wildcard, or even one
disallowed address stops startup. The listener binds only the first returned
IP. Restart to pick up address changes. Keep the port off public ingress,
including port forwarding. Use a trusted encrypted network or tunnel between
hosts. Invalid configuration, missing token or bind failure stops startup.

Send `GET /metrics` with exactly one `Authorization: Bearer <MERQA_HOST_EDGE_TOKEN>`
using that store's secret. No cookies or query credentials. Expect 401 on
authentication failure. A 200 response is uncached Prometheus text 0.0.4,
one gauge per line. Only build information has labels. The main HTTP servers
and the payment child's HTTP server do not expose these metrics.

| Gauge | Meaning |
| --- | --- |
| `merqa_build_info{engine="...",postgres="...",schema="..."}` | 1. Go module version or VCS revision, then a numeric release tag (v1.2.3 or YYYY-MM-DD) or SHA-256 digest from `ENGINE_IMAGE`, dev if unavailable. PostgreSQL server version and verified migration number at startup. |
| `merqa_lease_held` | 0 waiting for ownership, 1 acquired for the process role. Local lifecycle, no live database check. Loss ends the process. |
| `merqa_lease_updated_timestamp_seconds` | Time of the last local state change. |
| `merqa_db_last_success_timestamp_seconds` | Last successful statement on the parent's startup or core pool. |
| `merqa_db_last_success_age_seconds` | Seconds since that success. Idle stores can have long gaps. |
| `merqa_media_bytes` | Recorded media object bytes for this store across storage backends, including merchant-owned S3. |
| `merqa_media_updated_timestamp_seconds` | Last successful media inventory measurement (all or worker). |
| `merqa_queue_updated_timestamp_seconds` | Last successful River inspection (all or worker). |
| `merqa_queue_oldest_age_seconds` | Seconds since earliest scheduled time among due available, running, scheduled or retryable jobs. Omitted on observed empty queue. |
| `merqa_payment_updated_timestamp_seconds` | Last successful payment inspection (all or web). |
| `merqa_payment_pending` | Checkout attempts whose funds are unpaid, processing or requires_action. |
| `merqa_payment_pending_oldest_age_seconds` | Seconds since creation of oldest such attempt. Omitted when none. |
| `merqa_payment_reconciliation_findings` | Cumulative findings including acknowledged, auto-closed and run_failed. Alert on increases. |

Times are Unix seconds. Ages are nonnegative whole seconds at scrape time
based on the last observed record. A missing group timestamp means unknown.
Failed inspections retain the previous sample and timestamp. Treat media, queue and
payment samples older than 20 minutes as stale (normal safety interval 15
minutes). Never infer recovery from absent or stale samples. Lease state
changes and build information do not expire on that schedule. Scraping
only reads memory and never schedules work. A restart clears samples.

## Media inventory

With metrics enabled, Jobs samples PostgreSQL at startup and on its normal
safety interval. Commit hints can refresh the sample at most once every five
minutes. Scrapes never query PostgreSQL or list a bucket.

Count each nonempty library storage key once, including ready merchant
publications that also have a library row. Add the actual output bytes of
ready review attachments and store-uploaded fonts once per font digest.
The same rules apply to local storage, deployment buckets and merchant S3.
A backend copy in progress counts once. Other objects in the merchant's
bucket are outside the measurement.

The library records stored originals. A derived size counts if recorded
under its own key. There is no separate inventory of generated sizes.
Preview URLs, external links, upload reservations, staging data, theme
packages and untracked copies add no bytes. This measures logical storage
and can differ from a provider invoice.

A successful empty inventory reports zero. Missing, nonpositive or conflicting
sizes for a stored object fail the inspection. Until the first successful
measurement both gauges are absent. Later failures leave the last successful
value and timestamp unchanged.
