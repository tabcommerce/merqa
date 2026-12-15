-- name: SearchFontFamilies :many
-- Active platform fonts and the store's own, the store's first, by name.
SELECT * FROM font_families
WHERE status='active'
 AND (sqlc.arg(category)::text='' OR category=sqlc.arg(category))
 AND (sqlc.arg(q)::text='' OR name ILIKE '%' || sqlc.arg(q) || '%' OR handle ILIKE '%' || sqlc.arg(q) || '%')
ORDER BY (scope='platform'), lower(name), id
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- name: LookupFontFamilies :many
-- Saved handles resolve whatever their status: retired fonts keep rendering.
SELECT * FROM font_families
WHERE handle = ANY(sqlc.arg(handles)::text[]);

-- name: ListFontFaces :many
SELECT * FROM font_faces WHERE family_id = ANY(sqlc.arg(family_ids)::uuid[]) ORDER BY family_id, style, weight, subset;

-- name: GetPlatformFontFamily :one
SELECT * FROM font_families WHERE scope='platform' AND handle=$1;

-- name: GetStoreFontFamily :one
SELECT * FROM font_families WHERE scope='store' AND handle=$1;

-- name: CreateFontFamily :one
INSERT INTO font_families(id,scope,handle,name,category,fallback,license,source)
VALUES($1,@scope,$2,$3,$4,$5,$6,$7) RETURNING *;

-- name: CreateFontFaces :exec
-- All of a family's new files in one statement.
INSERT INTO font_faces(family_id,style,weight,subset,unicode_range,sha256,size,format)
SELECT sqlc.arg(family_id)::uuid, x.style, x.weight, x.subset, x.unicode_range, decode(x.sha256,'hex'), x.size, x.format
FROM jsonb_to_recordset(sqlc.arg(faces)::jsonb) AS x(style text, weight int, subset text, unicode_range text, sha256 text, size int, format text);

-- name: SetPlatformFontStatus :one
UPDATE font_families SET status=$2, updated_at=now() WHERE scope='platform' AND handle=$1 RETURNING *;

-- name: ListPlatformFontFamilies :many
-- Every platform font for the ops console, retired included.
SELECT f.*, (SELECT count(*) FROM font_faces x WHERE x.family_id=f.id)::int AS faces,
 (SELECT coalesce(sum(size),0) FROM font_faces x WHERE x.family_id=f.id)::bigint AS bytes
FROM font_families f WHERE f.scope='platform'
 AND (sqlc.arg(q)::text='' OR f.name ILIKE '%' || sqlc.arg(q) || '%' OR f.handle ILIKE '%' || sqlc.arg(q) || '%')
ORDER BY lower(f.name), f.id;

-- name: StoreFontUsage :one
-- A store's uploaded families and the bytes of their files.
SELECT count(DISTINCT f.id)::int AS families, COALESCE(sum(x.size),0)::bigint AS bytes
FROM font_families f LEFT JOIN font_faces x ON x.family_id=f.id
WHERE f.scope='store';
