-- name: LockExitTranslationFields :exec
-- Share the API writer's store-wide lock, including for a pristine target.
SELECT pg_advisory_xact_lock(hashtextextended(CAST(sqlc.arg(store_id)::uuid AS text), 1967));

-- name: ExitTranslationTargetPristine :one
SELECT (EXISTS (SELECT FROM stores WHERE singleton)
    AND NOT EXISTS (SELECT FROM commerce.translation_fields))::boolean;

-- name: RestoreExitTranslationFields :exec
INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
SELECT r.source_id,r.object_type,r.object_id,r.market_id,r.locale,r.field,r.value,r.source_digest,r.revision
FROM jsonb_to_recordset(@entries::jsonb) r(source_id uuid,object_type text,object_id bigint,market_id text,locale text,field text,value text,source_digest text,revision uuid);

-- name: ExitTranslationSlugsOverlap :one
SELECT EXISTS (SELECT 1 FROM commerce.translation_fields a JOIN commerce.translation_fields b
  ON a.source_id=b.source_id AND a.object_type=b.object_type AND a.value=b.value AND a.object_id < b.object_id
  AND (a.market_id='' OR b.market_id='' OR a.market_id=b.market_id) AND (a.locale='' OR b.locale='' OR a.locale=b.locale)
  WHERE a.field='slug' AND b.field='slug' AND a.value<>'')::boolean;
