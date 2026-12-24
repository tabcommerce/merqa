-- name: RuntimeDeadlines :many
SELECT name::text AS name,due::timestamptz AS due_at FROM (VALUES
 ('support_wake',(SELECT min(least(due_at,expires_at)) FROM commerce.support_wake)),
 ('support_cleanup',date_trunc('minute',least(
    (SELECT min(greatest(expires_at,retry_at)) FROM commerce.support_files),
    (SELECT min(created_at)+interval '90 days' FROM commerce.support_messages),
    (SELECT min(last_at)+interval '90 days' FROM commerce.support_conversations)
 ))+interval '1 minute'),
 ('purchase_renewal',least(
   (SELECT min(y.next_check_at) FROM commerce.purchase_cycles y,commerce.purchase_settings s WHERE NOT s.quarantined
     AND y.status IN ('scheduled','notified','paid','blocked','pending') AND y.next_check_at IS NOT NULL),
   (SELECT min(c.next_due_at)-interval '96 hours' FROM commerce.purchase_contracts c
    JOIN commerce.purchase_plans p ON p.id=c.plan_id CROSS JOIN commerce.purchase_settings s
    WHERE c.status='active' AND c.block_reason='' AND s.notices AND NOT s.quarantined AND NOT p.frozen
     AND NOT EXISTS(SELECT FROM commerce.purchase_cycles y WHERE y.contract_id=c.id AND y.status IN ('scheduled','notified','blocked','pending','admitted','processing'))))),
 ('purchase_mail',(SELECT min(coalesce(e.mail_lease_until,e.created_at)) FROM commerce.purchase_events e,commerce.purchase_settings s
    WHERE s.notices AND NOT s.quarantined AND e.mail_done_at IS NULL)),
 ('purchase_events',(SELECT min(e.created_at) FROM commerce.purchase_events e,commerce.purchase_settings s
    WHERE s.extensions AND NOT s.quarantined AND e.published_at IS NULL)),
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
