-- name: UpdateImportedBrand :one
UPDATE commerce.product_brands SET name = @name::text,slug = @slug::text,description = @description::text, version=version+1,updated_at=now() WHERE id = @id RETURNING id;

-- name: UpdateImportedTag :one
UPDATE commerce.product_tags SET name = @name::text,slug = @slug::text,description = @description::text, version=version+1,updated_at=now() WHERE id = @id RETURNING id;

-- name: SetImportedTagLinks :exec
WITH removed AS (
  DELETE FROM commerce.product_tag_links WHERE product_id = @product_id AND NOT(tag_id=ANY(@ids::bigint[]))
)
INSERT INTO commerce.product_tag_links(product_id,tag_id) SELECT @product_id,unnest(@ids::bigint[]) ON CONFLICT DO NOTHING;

-- name: RefreshImportedCollections :exec
UPDATE commerce.collections c
SET title=r.title, description=r.description, version=c.version+1, updated_at=now()
FROM jsonb_to_recordset(@entries::jsonb) AS r(id bigint,title text,description text)
WHERE c.id=r.id AND (c.title,c.description) IS DISTINCT FROM (r.title,r.description);
