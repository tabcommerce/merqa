-- name: ListVerificationTags :many
SELECT id, name, content FROM site_verification_tags  ORDER BY name, content;

-- name: AddVerificationTags :many
INSERT INTO site_verification_tags(name,content)
SELECT x.name, x.content
FROM jsonb_to_recordset(sqlc.arg(tags)::jsonb) AS x(name text,content text)
RETURNING id, name, content;

-- name: RemoveVerificationTag :execrows
DELETE FROM site_verification_tags WHERE id=$1;

-- name: InvalidateVerificationPages :exec
INSERT INTO edge_cache_state(generation) VALUES(1)
ON CONFLICT(singleton) DO UPDATE SET generation=edge_cache_state.generation+1,retry_at=now(),attempts=0;
