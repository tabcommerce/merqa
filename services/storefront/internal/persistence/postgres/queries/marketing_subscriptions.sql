-- name: LockNewsletterRequests :exec
SELECT pg_advisory_xact_lock(hashtextextended('newsletter-requests',0));

-- name: RequestMarketingConfirmation :execrows
-- An address gets at most one confirm mail per ten minutes; cap the entire shop at 60 per hour.
INSERT INTO marketing_subscriptions(email,confirmation_digest,unsubscribe_digest)
SELECT sqlc.arg(email)::text,sqlc.arg(confirm_digest)::bytea,sqlc.arg(leave_digest)::bytea
WHERE (SELECT count(*) FROM marketing_subscriptions WHERE requested_at>now()-interval '1 hour')<60
ON CONFLICT(email) DO UPDATE SET requested_at=now(),confirmation_digest=excluded.confirmation_digest,unsubscribe_digest=excluded.unsubscribe_digest
WHERE marketing_subscriptions.confirmed_at IS NULL AND marketing_subscriptions.requested_at<now()-interval '10 minutes';

-- name: ConfirmMarketingSubscription :one
UPDATE marketing_subscriptions m SET confirmed_at=now(),confirmation_digest=NULL,browser_digest=sqlc.arg(browser)::bytea,
 customer_id=(SELECT c.id FROM commerce.customers c WHERE lower(btrim(c.email))=m.email ORDER BY c.id LIMIT 1)
WHERE m.confirmation_digest=sqlc.arg(confirmation)::bytea AND m.confirmed_at IS NULL AND m.requested_at>now()-interval '24 hours'
RETURNING m.id;

-- name: WithdrawMarketingSubscription :exec
WITH revoked AS (DELETE FROM marketing_subscriptions WHERE unsubscribe_digest=$1 RETURNING customer_id)
UPDATE commerce.customers c SET accepts_marketing=false,version=version+1,updated_at=now()
FROM revoked r WHERE r.customer_id=c.id AND c.accepts_marketing;

-- name: ConfirmedSubscriptionByEmail :one
SELECT id FROM marketing_subscriptions WHERE email=$1 AND confirmed_at IS NOT NULL;

-- name: BrowserMarketingSubscription :one
SELECT id FROM marketing_subscriptions WHERE browser_digest=$1 AND confirmed_at IS NOT NULL;

-- name: LockNewsletterWithdrawal :exec
SELECT pg_advisory_xact_lock(hashtextextended('klaviyo_settings',0));

-- name: PrunePendingSubscriptions :exec
DELETE FROM marketing_subscriptions WHERE id IN (SELECT id FROM marketing_subscriptions
 WHERE confirmed_at IS NULL AND requested_at<now()-interval '24 hours' ORDER BY requested_at LIMIT 100);
