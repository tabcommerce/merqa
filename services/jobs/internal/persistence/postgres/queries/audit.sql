-- Audit log retention (audit R8 K-06): the platform keeps 365 days of audit rows, and rows
-- written before audit summaries are rewritten into them.

-- name: DeleteExpiredAuditEvents :execrows
-- One bounded batch, oldest first (audit_events_created_idx).
DELETE FROM audit_events WHERE id IN (
 SELECT id FROM audit_events WHERE created_at < sqlc.arg(cutoff)::timestamptz ORDER BY created_at LIMIT sqlc.arg(max_rows)::int
);

-- name: ScrubLegacyAuditEvents :execrows
-- One bounded batch of rows written before audit summaries (audit_events_unminimized_idx). Values
-- become "h:" and 12 hex digits of their SHA-256, as audit.Record writes them; numbers, booleans
-- and null stay. Legacy customer ids (base64 of the email) are redacted, failure text is cut.
WITH picked AS (
 SELECT id FROM audit_events WHERE NOT minimized ORDER BY id LIMIT sqlc.arg(max_rows)::int FOR UPDATE SKIP LOCKED
)
UPDATE audit_events e SET
 changes = jsonb_build_object('v', 2)
  || COALESCE((
   SELECT jsonb_object_agg(part, (
    SELECT COALESCE(jsonb_object_agg(f.key, CASE WHEN jsonb_typeof(f.value) IN ('number', 'boolean', 'null') THEN f.value
     ELSE to_jsonb('h:' || left(encode(sha256(convert_to(f.value::text, 'UTF8')), 'hex'), 12)) END), '{}'::jsonb)
    FROM jsonb_each(CASE WHEN jsonb_typeof(e.changes -> part) = 'object' THEN e.changes -> part ELSE jsonb_build_object('_', e.changes -> part) END) f))
   FROM unnest(ARRAY['request', 'before', 'after']) part
   WHERE e.changes ? part AND jsonb_typeof(e.changes -> part) IS DISTINCT FROM 'null'), '{}'::jsonb)
  || CASE WHEN e.changes ? 'integration_id' THEN jsonb_build_object('integration_id', e.changes -> 'integration_id') ELSE '{}'::jsonb END,
 resource_id = CASE WHEN e.resource_type = 'customer' AND e.resource_id <> '' AND e.resource_id NOT LIKE 'c1.%' THEN 'redacted' ELSE e.resource_id END,
 error = CASE WHEN char_length(e.error) > 300 THEN left(e.error, 300) || '…' ELSE e.error END,
 minimized = true
FROM picked WHERE e.id = picked.id;
