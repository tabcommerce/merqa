-- name: RuntimeDeadlines :many
SELECT name::text AS name,due::timestamptz AS due_at FROM (VALUES
 ('theme_publication',(SELECT min(run_at) FROM theme_schedules WHERE state='pending')),
 ('theme_snapshots',(SELECT min(next_attempt_at) FROM theme_snapshots WHERE state='pending')),
 ('merchant_media_publish',(SELECT min(validation_due_at) FROM merchant_media_uploads WHERE state IN ('queued','publishing'))),
 ('review_media_validate',(SELECT min(CASE WHEN state='validating' THEN lease_until ELSE retry_at END) FROM commerce.review_media_uploads WHERE state IN ('queued','validating'))),
 ('meta_funnel',(SELECT min(least(due_at,expires_at)) FROM meta_funnel_events)),
 ('payment_outbox',least(
    (SELECT min(o.created_at)+interval '1 hour' FROM commerce.orders o WHERE o.checkout_id IS NOT NULL AND o.payment_method IN ('merqa_stripe','merqa_paypal')
 AND o.order_state='pending' AND o.funds_state='unpaid' AND o.stock_state='none'
 AND NOT EXISTS (SELECT FROM commerce.checkout_attempts a WHERE a.checkout_id=o.checkout_id::text)),
    (SELECT due_at FROM commerce.payment_outbox WHERE state IN ('queued','working','ready') ORDER BY (state IN ('queued','working')) DESC,due_at,created_at,event_id LIMIT 1),
    (SELECT min(abandon_at) FROM commerce.checkout_cart_commits c WHERE c.recovery_id IS NOT NULL AND c.announced_change IS DISTINCT FROM c.change_id))),
 ('application_events',(SELECT min(CASE WHEN state='sending' THEN lease_until ELSE next_attempt_at END) FROM app_event_deliveries WHERE application_id IS NOT NULL AND state IN ('sending','pending','retry')))
 ) AS tasks(name,due) WHERE due IS NOT NULL;
