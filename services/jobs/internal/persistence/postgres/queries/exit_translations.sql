-- name: ExitTranslationFieldGroups :many
-- The (source, object type) groups in the member's order: bytewise, whatever the database's collation.
SELECT source_id,object_type FROM commerce.translation_fields GROUP BY source_id,object_type
ORDER BY source_id,object_type COLLATE "C";

-- name: ExitTranslationFieldsPage :many
-- No expiry or time history: the bundle's repeatable-read snapshot is the cutoff.
-- One page of a group, after the given key. The equalities and the object_id bound walk the primary key in
-- object_id order, so a page costs its own rows; the bytewise order within an object is a sort of that
-- object's few rows. (A row comparison over COLLATE "C" columns alone cannot use the index and re-sorted the
-- table for every page.) A page ends after 1000 rows or once it holds 4 MiB of values, whichever is first.
SELECT p.source_id,p.object_type,p.object_id,p.market_id,p.locale,p.field,p.value,p.source_digest,p.revision FROM (
 SELECT t.source_id,t.object_type,t.object_id,t.market_id,t.locale,t.field,t.value,t.source_digest,t.revision,
  (sum(octet_length(t.value)) OVER (ORDER BY t.object_id,t.market_id COLLATE "C",t.locale COLLATE "C",t.field COLLATE "C" ROWS UNBOUNDED PRECEDING)
   - octet_length(t.value))::bigint AS preceding
 FROM commerce.translation_fields t
 WHERE t.source_id = @source_id::uuid AND t.object_type = @object_type::text AND t.object_id >= @after_id::bigint
  AND (t.object_id,t.market_id COLLATE "C",t.locale COLLATE "C",t.field COLLATE "C") > (@after_id::bigint,@after_market::text,@after_locale::text,@after_field::text)
 ORDER BY t.object_id,t.market_id COLLATE "C",t.locale COLLATE "C",t.field COLLATE "C" LIMIT 1000) p
WHERE p.preceding < 4194304
ORDER BY p.object_id,p.market_id COLLATE "C",p.locale COLLATE "C",p.field COLLATE "C";
