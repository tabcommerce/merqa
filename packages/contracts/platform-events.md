# Platform business events

Merqa records native business events in the store database. Jobs consumes them through Watermill SQL PostgreSQL and schedules delivery through River. For owner webhooks, see [application-events.md](application-events.md).

Event bodies carry the store identity, event ID, timestamp, topic and affected resource identifiers. Notification context and payment credentials stay out of event payloads.

Watermill messages are removed only after every registered consumer group has advanced past them and the diagnostic retention has elapsed. River uses its own completed/discarded job cleanup. Dedup receipts are separate from those expiring job rows.

A consenting platform checkout order records `order.conversion` once at its first paid transition.
Only its order reference enters the bus. The `channels` group checks store conversion enablement
at intake and creates its receipt, delivery reference and job in one transaction.

## Withdrawal event

See [Withdrawal from a distance contract](withdrawal.md) for the market setting, request and response fields, storage and delivery rules.
