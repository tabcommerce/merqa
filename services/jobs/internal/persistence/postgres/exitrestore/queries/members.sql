-- name: RestoreExitStore :execrows
WITH identity AS (
 INSERT INTO public.store_identity (store_id)
 SELECT sqlc.arg(store_id)::uuid WHERE NOT EXISTS (SELECT FROM stores) AND NOT EXISTS (SELECT FROM public.store_identity)
 RETURNING singleton
)
INSERT INTO stores(name) SELECT sqlc.arg(name)::text FROM identity;

-- name: RestoreExitFeedClaims :exec
INSERT INTO commerce.product_feed_id_claims(source_id,rule_key,claim_kind,owner_id,preferred,offer_id)
SELECT v.source_id,v.rule_key,v.claim_kind,v.owner_id,v.preferred,v.offer_id
FROM jsonb_to_recordset(@entries::jsonb) AS v(source_id uuid,rule_key text,claim_kind text,owner_id bigint,preferred text,offer_id text);

-- name: RestoreExitFeedRules :exec
INSERT INTO feed_id_rules(destination,base,prefix,suffix,meta_key,inherit,fallback_prefix,plugin,evidence,choice,merchant_selected,revision,applied_at,imported_rule,imported_plugin)
SELECT v.destination,v.base,v.prefix,v.suffix,v.meta_key,v.inherit,v.fallback_prefix,v.plugin,v.evidence,v.choice,v.merchant_selected,v.revision,v.applied_at,v.imported_rule,v.imported_plugin
FROM jsonb_to_recordset(@entries::jsonb) AS v(destination text,base text,prefix text,suffix text,meta_key text,inherit boolean,fallback_prefix text,plugin text,evidence text,choice text,merchant_selected boolean,revision bigint,applied_at timestamptz,imported_rule jsonb,imported_plugin text);

-- name: RestoreExitTrackingSettings :exec
WITH records AS (
  SELECT (v.entry->>'kind')::text AS kind, (v.entry->>'name')::text AS name,
         (v.entry->>'value')::text AS value, (v.entry->>'id')::uuid AS id, v.entry->'funnel_events' AS events
  FROM jsonb_array_elements(@entries::jsonb) AS v(entry)
), containers AS (
  INSERT INTO google_tag_containers(container_id)
  SELECT value FROM records WHERE kind='container'
), pixels AS (
  INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,state,last_error,funnel_events)
  SELECT value,''::bytea,false,'needs_token','missing_token',
    CASE WHEN jsonb_typeof(events)='array' THEN ARRAY(SELECT jsonb_array_elements_text(records.events)) END
  FROM records WHERE kind='meta'
)
INSERT INTO site_verification_tags(id,name,content)
SELECT id,name,value FROM records WHERE kind='verification';

-- name: RestoreExitConversions :exec
INSERT INTO commerce.conversion_receipts(source_id,category_id,collection_id,original_path)
SELECT v.source_id,v.category_id,v.collection_id,v.original_path
FROM jsonb_to_recordset(@entries::jsonb) AS v(source_id uuid,category_id bigint,collection_id bigint,original_path text);

-- name: RestoreExitReadyMediaUsage :execrows
-- One insert after every member has restored its facts in the same transaction.
INSERT INTO merchant_media_usage (allocated_bytes)
SELECT (
    COALESCE((SELECT sum(body_bytes) FROM merchant_media_uploads WHERE state='ready'),0) +
    COALESCE((SELECT sum(actual_bytes) FROM commerce.review_media_uploads WHERE state='ready'),0)
)::bigint;
