-- name: RuntimeDeadlines :many
SELECT name::text AS name,due::timestamptz AS due_at FROM (VALUES
 ('support_wake',(SELECT min(least(due_at,expires_at)) FROM commerce.support_wake)),
 ('support_duty',least(
    (SELECT min(since)+interval '15 minutes' FROM commerce.support_waiting WHERE alerted_at IS NULL),
    (SELECT min(least(
        CASE WHEN t.expires_at>now() AND d.offline_at IS NULL AND NOT s.paused
             THEN coalesce(d.last_sync_at,d.started_at)+interval '15 minutes' END,
        CASE WHEN t.expires_at>now() AND d.warned_expiry IS DISTINCT FROM t.expires_at
             THEN t.expires_at-interval '10 minutes' END,
        CASE WHEN d.expired_at IS DISTINCT FROM t.expires_at THEN t.expires_at END))
     FROM commerce.support_duty_tokens d JOIN integration_tokens t ON d.token_id=t.id
     CROSS JOIN commerce.support_duty s
     WHERE t.revoked_at IS NULL AND t.deleted_at IS NULL AND ARRAY['support.read','support.reply'] <@ t.scopes))),
 ('support_cleanup',date_trunc('minute',least(
    (SELECT (min(day)::timestamp+interval '13 months') AT TIME ZONE 'UTC' FROM commerce.support_daily),
    (SELECT (greatest(
        (SELECT max(day)+1 FROM commerce.support_daily),
        (SELECT (min(created_at) AT TIME ZONE 'UTC')::date FROM commerce.support_messages WHERE created_at>(SELECT commerce.support_cutoff(now())::timestamptz)),
        (commerce.support_cutoff(now()) AT TIME ZONE 'UTC')::date+1
       )+1)::timestamp AT TIME ZONE 'UTC'
       WHERE EXISTS (SELECT FROM commerce.support_messages WHERE created_at>(SELECT commerce.support_cutoff(now())::timestamptz))),
    (SELECT min(greatest(expires_at,retry_at)) FROM commerce.support_files),
    (SELECT CASE WHEN oldest<=retained_after THEN now() ELSE oldest+retention_days*interval '24 hours' END
       FROM commerce.support_capacity,
         (SELECT least((SELECT min(created_at) FROM commerce.support_messages),
                       (SELECT min(last_at) FROM commerce.support_conversations)) AS oldest) AS history),
    (SELECT (coalesce((SELECT max(day)+1 FROM commerce.support_usage WHERE sampled_at IS NOT NULL),
                       (now() AT TIME ZONE 'UTC')::date)::timestamp AT TIME ZONE 'UTC')
       WHERE EXISTS (SELECT FROM commerce.support_messages))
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
    (SELECT candidate.created_at FROM (
        SELECT p.order_id,p.command_id,r.created_at
        FROM commerce.stock_restock_pending p
        JOIN commerce.order_refunds r ON r.order_id=p.order_id AND r.ledger_refund_id=p.command_id
        LEFT JOIN commerce.stock_balances b ON b.owner_id=p.owner_id AND b.location_id=p.location_id
        WHERE r.restocked IS FALSE AND NOT EXISTS (SELECT FROM commerce.store_settings WHERE inventory_locked)
        GROUP BY p.order_id,p.command_id,r.created_at HAVING bool_and(b.owner_id IS NOT NULL)
        ORDER BY r.created_at OFFSET 0
    ) candidate WHERE commerce.restock_ready(candidate.order_id,candidate.command_id)
    ORDER BY candidate.created_at LIMIT 1),
    (SELECT min(o.created_at)+interval '1 hour' FROM commerce.orders o WHERE o.source='storefront' AND o.checkout_id IS NOT NULL AND o.payment_method IN ('merqa_stripe','merqa_paypal')
 AND NOT (o.business_purchase ? 'deposit_amount')
 AND o.order_state='pending' AND o.funds_state='unpaid' AND o.stock_state='none'
 AND NOT EXISTS (SELECT FROM commerce.checkout_attempts a WHERE a.checkout_id=o.checkout_id::text)),
    (SELECT due_at FROM commerce.payment_outbox WHERE state IN ('queued','working','ready') ORDER BY (state IN ('queued','working')) DESC,due_at,created_at,event_id LIMIT 1),
    (SELECT min(abandon_at) FROM commerce.checkout_cart_commits c WHERE c.recovery_id IS NOT NULL AND c.announced_change IS DISTINCT FROM c.change_id))),
 ('application_events',(SELECT min(CASE WHEN state='sending' THEN lease_until ELSE next_attempt_at END) FROM app_event_deliveries WHERE application_id IS NOT NULL AND state IN ('sending','pending','retry')))
 ) AS tasks(name,due) WHERE due IS NOT NULL;

-- name: NextExitArchiveDeadline :one
-- Held generations are protected even if gc_after is already in the past.
SELECT due_at::timestamptz FROM (
 SELECT least(
   (SELECT CASE state WHEN 'requested' THEN retry_at WHEN 'building' THEN lease_until
      WHEN 'ready' THEN expires_at END FROM commerce.exit_archives),
   (SELECT min(o.gc_after) FROM commerce.exit_archive_objects o
      WHERE NOT EXISTS (SELECT FROM commerce.exit_archives a WHERE a.generation=o.generation))
 ) AS due_at
) earliest WHERE due_at IS NOT NULL;

-- name: NextPrivacyErasureDeadline :one
SELECT greatest(retry_at,lease_until)::timestamptz AS due_at
FROM commerce.privacy_erasures WHERE state<>'completed'
ORDER BY greatest(retry_at,lease_until) LIMIT 1;

-- name: NextFeedDeadline :one
-- Match ListDueFeedConnections on failures. A new link with no job history is due immediately.
SELECT due_at::timestamptz FROM (
 SELECT least(
   (SELECT min(attempted_at) FROM product_feed_reclaims),
   (SELECT coalesce((SELECT s.last_run_at + least(15,power(2,least(s.consecutive_failures,4))) * interval '1 minute'
      FROM store_job_status s WHERE s.job='product_feeds'), 'epoch'::timestamptz)
    WHERE EXISTS (SELECT FROM product_feed_links))
 ) AS due_at
) earliest WHERE due_at IS NOT NULL;

-- name: NextUnsubscribeDeadline :one
-- Include the store cooldown from ClaimOneClickUnsubscribes, and prune even a quiet store.
SELECT due_at::timestamptz FROM (
 SELECT least(
   (SELECT min(created_at) + interval '130 days' FROM oneclick_unsubscribes),
   (SELECT min(greatest(o.next_attempt_at,
      CASE WHEN b.consecutive_failures>0 AND (b.last_error IN ('unreachable','no_connection') OR b.last_error ~ '^bridge_[0-9]+$')
      THEN b.last_run_at + make_interval(secs=>least(300,10*power(2,least(b.consecutive_failures-1,5)))::integer) END))
    FROM oneclick_unsubscribes o LEFT JOIN store_job_status b ON b.job='oneclick_unsubscribes'
    WHERE o.state IN ('pending','failed'))
 ) AS due_at
) earliest WHERE due_at IS NOT NULL;
