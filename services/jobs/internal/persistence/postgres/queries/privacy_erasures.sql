-- name: ClaimPrivacyErasure :one
-- The longest-waiting open request of any store. A worker that died leaves
-- its request due again when the lease ends; the cursor it committed stays.
WITH due AS (
    SELECT e.id FROM commerce.privacy_erasures e
    WHERE e.state<>'completed' AND e.retry_at<=now() AND (e.lease_until IS NULL OR e.lease_until<=now())
    ORDER BY e.retry_at,e.id FOR UPDATE SKIP LOCKED LIMIT 1
)
UPDATE commerce.privacy_erasures e SET lease_token=sqlc.arg(token)::uuid,
    lease_until=clock_timestamp()+sqlc.arg(lease_seconds)::integer*interval '1 second'
FROM due WHERE e.id=due.id
RETURNING (SELECT store_id FROM public.store_identity) AS store_id, e.id,e.attempts;

-- name: LockPrivacyErasure :one
-- First statement of every step's transaction: only the unexpired holder of
-- the lease reads the subject and the cursor, and holds them until commit.
SELECT e.state,e.email,e.customer_source_id,coalesce(e.customer_id,0)::bigint AS customer_id,
    e.review_source,e.review_after
FROM commerce.privacy_erasures e
WHERE e.id=sqlc.arg(id) AND e.lease_token=sqlc.arg(token)::uuid AND e.lease_until>clock_timestamp()
FOR UPDATE;

-- name: AdvancePrivacyErasure :exec
-- Commits with the window it describes. Entering purging stamps scanned_at
-- after this transaction took the store's archive slot.
UPDATE commerce.privacy_erasures SET state=sqlc.arg(state)::text,
    review_source=sqlc.arg(review_source)::uuid,review_after=sqlc.arg(review_after)::bigint,
    scanned_at=CASE WHEN sqlc.arg(state)::text='purging' THEN clock_timestamp() ELSE scanned_at END,
    lease_until=clock_timestamp()+sqlc.arg(lease_seconds)::integer*interval '1 second'
WHERE id=sqlc.arg(id) AND lease_token=sqlc.arg(token)::uuid;

-- name: CompletePrivacyErasure :execrows
-- Rows are gone since scanned_at; this confirms the private copies are too:
-- no archive volume recorded up to then is left to delete, and no review
-- blanked by then still waits for its media to be removed. The request then
-- forgets its own subject.
UPDATE commerce.privacy_erasures e SET state='completed',completed_at=clock_timestamp(),
    email='',customer_source_id=NULL,customer_id=NULL,lease_token=NULL,lease_until=NULL,attempts=0
WHERE e.id=sqlc.arg(id) AND e.lease_token=sqlc.arg(token)::uuid AND e.state='purging'
  AND NOT EXISTS (SELECT FROM commerce.exit_archive_objects o WHERE o.recorded_at<=e.scanned_at)
  AND NOT EXISTS (SELECT FROM commerce.review_records r WHERE r.draft_expires_at<=e.scanned_at);

-- name: ReleasePrivacyErasure :exec
-- Returns the request to the queue. A failed step backs off and is counted;
-- a step that made progress or only waits clears the count.
UPDATE commerce.privacy_erasures SET lease_token=NULL,lease_until=NULL,
    attempts=CASE WHEN sqlc.arg(failed)::boolean THEN attempts+1 ELSE 0 END,
    retry_at=clock_timestamp()+sqlc.arg(retry_seconds)::integer*interval '1 second'
WHERE id=sqlc.arg(id) AND lease_token=sqlc.arg(token)::uuid AND state<>'completed';

-- name: ErasePrivacyReviewWindow :one
-- One bounded window of the store's reviews in key order. A submitted review
-- written under the subject's email loses its text, author, native identity,
-- replies, moderation receipts and pending Woo projection here, and becomes an
-- expired private draft: the review media cleanup then releases its storage,
-- deletes its private objects and removes the row once they are confirmed gone.
-- A reply the subject wrote under someone else's review is deleted outright.
WITH page AS MATERIALIZED (
    SELECT r.source_id,r.id,
        r.parent_id IS NOT NULL AS reply,
        (r.draft_expires_at IS NULL AND r.author_email<>'' AND lower(btrim(r.author_email))=sqlc.arg(email)::text) AS hit
    FROM commerce.review_records r
    WHERE (r.source_id,r.id)>(sqlc.arg(after_source)::uuid,sqlc.arg(after_id)::bigint)
    ORDER BY r.source_id,r.id LIMIT 256
), roots AS MATERIALIZED (
    SELECT r.source_id,r.id FROM commerce.review_records r JOIN page p ON (p.source_id,p.id)=(r.source_id,r.id)
    WHERE p.hit AND NOT p.reply AND r.draft_expires_at IS NULL ORDER BY r.source_id,r.id FOR UPDATE OF r
), own_replies AS (
    DELETE FROM commerce.review_records c USING page p
    WHERE (c.source_id,c.id)=(p.source_id,p.id) AND p.hit AND p.reply RETURNING c.id
), replies AS (
    DELETE FROM commerce.review_records c USING roots p
    WHERE c.source_id=p.source_id AND c.parent_id=p.id RETURNING c.id
), receipts AS (
    DELETE FROM commerce.review_moderation_receipts m USING roots p
    WHERE (m.source_id,m.review_id)=(p.source_id,p.id) RETURNING m.review_id
), blanked AS (
    UPDATE commerce.review_records r SET status='unapproved',import_key=NULL,purchase_binding=NULL,rating=0,
        body='',title='',author='',author_email='',verified=false,version=r.version+1,draft_expires_at=now()
    FROM roots p WHERE (r.source_id,r.id)=(p.source_id,p.id) RETURNING r.id
)
SELECT (SELECT count(*) FROM page)::integer AS scanned,
    (SELECT count(*) FROM blanked)::integer+(SELECT count(*) FROM own_replies)::integer AS erased,
    (SELECT count(*) FROM replies)::integer+(SELECT count(*) FROM receipts)::integer AS dependents,
    coalesce((SELECT p.source_id FROM page p ORDER BY p.source_id DESC,p.id DESC LIMIT 1),sqlc.arg(after_source)::uuid)::uuid AS last_source,
    coalesce((SELECT p.id FROM page p ORDER BY p.source_id DESC,p.id DESC LIMIT 1),sqlc.arg(after_id)::bigint)::bigint AS last_id;

-- name: ErasePrivacyAccount :one
-- The customer's account on this store under the Woo source that confirmed
-- the ID: the binding with its wishlist, every session of it (cascade) and the
-- sign-in codes issued to that customer. Addresses in these tables are keyed
-- hashes Jobs holds no key for, so an email alone names no account.
WITH binding AS (
    DELETE FROM customer_account_bindings b
    WHERE b.source_id=sqlc.arg(source_id)::uuid AND b.customer_id=sqlc.arg(customer_id)::bigint RETURNING b.customer_id
), codes AS (
    DELETE FROM customer_signin_codes c
    WHERE c.source_id=sqlc.arg(source_id)::uuid AND c.customer_id=sqlc.arg(customer_id)::bigint RETURNING c.customer_id
)
SELECT (SELECT count(*) FROM binding)::integer+(SELECT count(*) FROM codes)::integer AS erased;

-- name: ErasePrivacyCustomerMetafields :one
-- The narrow command locks the store's Custom Data graph before deleting the
-- exact customer document and its patch receipts. NULL means no document.
SELECT commerce.erase_customer_custom_data(sqlc.arg(source_id)::uuid,sqlc.arg(customer_id)::bigint)::jsonb AS erased_values;

-- name: ErasePrivacyRecoveryWindow :one
-- One bounded window of the checkout recoveries captured under the subject's
-- email, open or finished. Recheck the current email when deleting: capture
-- can refresh a selected generation while this statement waits for its row.
-- Count candidates, not deletions, so a full window still continues past rows
-- that no longer match.
WITH hit AS MATERIALIZED (
    SELECT g.source_id,g.id FROM commerce.recovery_generations g
    WHERE lower(btrim(g.email))=sqlc.arg(email)::text
    ORDER BY g.source_id,g.id LIMIT sqlc.arg(page_size)::integer
), gone AS (
    DELETE FROM commerce.recovery_generations g USING hit h
    WHERE lower(btrim(g.email))=sqlc.arg(email)::text
      AND (g.source_id,g.id)=(h.source_id,h.id)
)
SELECT count(*)::integer AS considered FROM hit;

-- name: ErasePrivacyOrderMetafields :exec
SELECT commerce.erase_customer_order_fields(sqlc.arg(source_id)::uuid,sqlc.arg(customer_id)::bigint);

-- name: ErasePrivacyGuestOrderMetafields :exec
SELECT commerce.erase_guest_order_fields(sqlc.arg(request_id)::uuid,sqlc.arg(token)::uuid);

-- name: EraseDownloadNetworkDetails :exec
-- Keep the order's counters and delivery state, not identifying network data.
UPDATE commerce.download_events e SET ip='',agent=''
FROM commerce.download_access a JOIN commerce.orders o ON o.id=a.order_id
WHERE a.id=e.grant_id AND (e.ip<>'' OR e.agent<>'') AND
 ((@customer::bigint>0 AND o.customer_id= @customer AND @source::uuid=(SELECT store_id FROM public.store_identity))
  OR (coalesce(o.customer_id,0)=0 AND @email::text<>'' AND lower(btrim(o.billing_address->>'email'))= @email));
