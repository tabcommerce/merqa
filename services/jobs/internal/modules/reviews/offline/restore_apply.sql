-- Offline only. Serialize the empty-target check and identity allocation with
-- concurrent inserts. Don't rewind shared sequences or advance them on rollback.
LOCK TABLE commerce.review_records, commerce.review_moderation_receipts,
           commerce.review_media_uploads IN SHARE ROW EXCLUSIVE MODE;

DO $restore$
DECLARE
    max_review bigint;
    max_media bigint;
BEGIN
    IF EXISTS (SELECT FROM commerce.review_records)
       OR EXISTS (SELECT FROM commerce.review_media_uploads)
       OR EXISTS (SELECT FROM commerce.review_moderation_receipts) THEN
        RAISE EXCEPTION 'review restore: target not empty';
    END IF;

    -- A single INSERT checks the parent FK at statement end, independent of
    -- the order of parents and children in the member. No conflict is ignored.
    INSERT INTO commerce.review_records (source_id,id,product_id,parent_id,purchase_binding,import_key,
            rating,body,title,author,author_email,verified,created_at,status,version,merchant_reply)
    SELECT r.source_id,r.id,r.product_id,r.parent_id,r.purchase_binding,r.import_key,
           r.rating,r.body,r.title,r.author,r.author_email,r.verified,r.created_at,r.status,r.version,r.merchant_reply
      FROM pg_temp.review_exit_rows s, jsonb_populate_record(NULL::commerce.review_records,s.payload::jsonb) r
     WHERE s.section='records';

    INSERT INTO commerce.review_moderation_receipts (source_id,review_id,operation_key,fingerprint,result)
    SELECT r.source_id,r.review_id,r.operation_key,decode(s.payload::jsonb->>'fingerprint','hex'),r.result
      FROM pg_temp.review_exit_rows s, jsonb_populate_record(NULL::commerce.review_moderation_receipts,s.payload::jsonb) r
     WHERE s.section='receipts';

    INSERT INTO commerce.review_media_uploads (source_id,review_id,id,
            request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,staging_cleaned,
            media_id,actual_bytes,actual_sha256,approved_version)
    SELECT r.source_id,r.review_id,r.id,
           gen_random_uuid(),r.content_type,r.actual_bytes,decode(s.payload::jsonb->>'actual_sha256','hex'),
           timestamptz '2000-01-01 00:00Z',timestamptz '2000-01-01 00:01Z','ready',true,
           r.media_id,r.actual_bytes,decode(s.payload::jsonb->>'actual_sha256','hex'),r.approved_version
      FROM pg_temp.review_exit_rows s, jsonb_populate_record(NULL::commerce.review_media_uploads,s.payload::jsonb) r
     WHERE s.section='media';

    IF EXISTS (SELECT FROM commerce.review_records c JOIN commerce.review_records p
                   ON (p.source_id,p.id)=(c.source_id,c.parent_id)
                WHERE p.parent_id IS NOT NULL)
       OR EXISTS (SELECT FROM commerce.review_moderation_receipts m JOIN commerce.review_records r
                     ON (r.source_id,r.id)=(m.source_id,m.review_id)
                   WHERE r.parent_id IS NOT NULL)
       OR EXISTS (SELECT FROM commerce.review_media_uploads u JOIN commerce.review_records r
                     ON (r.source_id,r.id)=(u.source_id,u.review_id)
                   WHERE (r.parent_id IS NOT NULL OR u.approved_version>r.version))
       OR EXISTS (SELECT FROM commerce.review_media_uploads u GROUP BY source_id,review_id
                  HAVING count(*) FILTER (WHERE content_type LIKE 'image/%')>5 OR count(*) FILTER (WHERE content_type LIKE 'video/%')>1) THEN
        RAISE EXCEPTION 'review restore: inconsistent relationship';
    END IF;

    -- media.json owns the shared quota ledger. Actual bytes above are C's
    -- inputs for the caller's reconciliation after all domains are restored.
    SELECT max(id) INTO max_review FROM commerce.review_records;
    IF max_review >= (SELECT last_value FROM commerce.review_records_id_seq) THEN
        EXECUTE format('ALTER SEQUENCE commerce.review_records_id_seq RESTART WITH %s',max_review+1);
    END IF;
    SELECT max(media_id) INTO max_media FROM commerce.review_media_uploads;
    IF max_media >= (SELECT last_value FROM commerce.review_media_uploads_media_id_seq) THEN
        EXECUTE format('ALTER SEQUENCE commerce.review_media_uploads_media_id_seq RESTART WITH %s',max_media+1);
    END IF;
END
$restore$;
