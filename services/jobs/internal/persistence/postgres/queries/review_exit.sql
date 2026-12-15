-- name: ReviewExitConsistentSnapshot :one
SELECT current_setting('transaction_isolation') IN ('repeatable read','serializable') AS consistent;

-- name: PinReviewExitObjects :exec
-- Last statement of the live repeatable-read snapshot. A conflicting update
-- to a snapshotted upload causes serialization failure rather than a stale pin.
UPDATE commerce.review_media_uploads u
SET gc_after=greatest(u.gc_after,statement_timestamp()+sqlc.arg(hold_seconds)::integer * interval '1 second')
FROM commerce.review_records r
WHERE u.state='ready'
  AND (r.source_id,r.id)=(u.source_id,u.review_id) AND r.draft_expires_at IS NULL;

-- name: ExitReviewSourcesPage :many
-- Derive source identities independently from the review records.
SELECT DISTINCT r.source_id FROM commerce.review_records r
WHERE r.draft_expires_at IS NULL AND r.source_id > @after_source::uuid
ORDER BY source_id LIMIT 256;

-- name: ReviewExitPage :many
-- Only named domain fields enter the archive. In particular, adding columns to
-- the operational tables cannot implicitly add credentials or capabilities.
WITH facts AS (
    SELECT 'records' AS section,r.source_id,r.id AS ordinal,'' AS suffix,
        jsonb_build_object('source_id',r.source_id,'id',r.id,
            'product_id',r.product_id,'parent_id',r.parent_id,'purchase_binding',r.purchase_binding,'import_key',r.import_key,
            'rating',r.rating,'body',r.body,'title',r.title,'author',r.author,'author_email',r.author_email,'verified',r.verified,
            'created_at',to_char(r.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
            'status',r.status,'version',r.version,'merchant_reply',r.merchant_reply) AS payload
    FROM commerce.review_records r WHERE r.draft_expires_at IS NULL
    UNION ALL
    SELECT 'receipts',p.source_id,p.review_id,p.operation_key,
        jsonb_build_object('source_id',p.source_id,'review_id',p.review_id,'operation_key',p.operation_key,
            'fingerprint',encode(p.fingerprint,'hex'),'result',p.result)
    FROM commerce.review_moderation_receipts p JOIN commerce.review_records r ON (r.source_id,r.id)=(p.source_id,p.review_id)
    WHERE r.draft_expires_at IS NULL
    UNION ALL
    SELECT 'media',u.source_id,u.media_id,'',jsonb_build_object('source_id',u.source_id,'review_id',u.review_id,
        'id',u.id,'media_id',u.media_id,
        'content_type',u.content_type,'actual_bytes',u.actual_bytes,'actual_sha256',encode(u.actual_sha256,'hex'),'approved_version',u.approved_version)
    FROM commerce.review_media_uploads u JOIN commerce.review_records r ON (r.source_id,r.id)=(u.source_id,u.review_id)
    WHERE u.state='ready' AND r.draft_expires_at IS NULL
)
SELECT source_id,ordinal,suffix::text,payload::jsonb FROM facts
WHERE section=sqlc.arg(section)::text AND (NOT sqlc.arg(has_cursor)::boolean OR
    (source_id,ordinal,suffix COLLATE "C") > (sqlc.arg(after_source)::uuid,sqlc.arg(after_ordinal)::bigint,sqlc.arg(after_suffix)::text COLLATE "C"))
ORDER BY source_id,ordinal,suffix COLLATE "C" LIMIT 128;
