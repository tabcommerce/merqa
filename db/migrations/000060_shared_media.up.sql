-- previous-release: 6817078b57a033aa1adc27e1341b7ceb18100d75
-- Resolve old snapshots before removing them. Never download an external URL
-- or treat it as an object owned by this store.
CREATE TEMP TABLE old_images ON COMMIT DROP AS
WITH refs(kind,owner,product_id,pos,img) AS (
    SELECT 'product',p.id,p.id,i.pos,i.img FROM commerce.products p
    CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(p.images)='array' THEN p.images END)
        WITH ORDINALITY i(img,pos)
    UNION ALL SELECT 'variant',id,product_id,position,image FROM commerce.product_variants WHERE image IS NOT NULL
    UNION ALL SELECT 'brand',id,NULL,NULL,image FROM commerce.product_brands WHERE image IS NOT NULL
    UNION ALL SELECT 'collection',id,NULL,NULL,image FROM commerce.collections WHERE image IS NOT NULL
    UNION ALL SELECT 'entry',id,NULL,NULL,image FROM commerce.content_entries WHERE image IS NOT NULL
)
SELECT r.*,f.id AS media_id,coalesce(nullif(img->>'src',''),nullif(img->>'url','')) AS url
FROM refs r
CROSS JOIN LATERAL (SELECT CASE WHEN jsonb_typeof(img)='object' THEN img->>'id' ELSE img#>>'{}' END AS raw_id) ids
LEFT JOIN commerce.media_files f ON f.id=CASE WHEN pg_input_is_valid(raw_id,'bigint') THEN raw_id::bigint END;

-- A unique image URL is safe to reuse. Two uploads may share bytes and URL
-- yet intentionally have different descriptions, so never guess between them.
WITH matches AS (
    SELECT f.url,min(f.id) AS id FROM commerce.media_files f
    JOIN (SELECT DISTINCT url FROM old_images WHERE media_id IS NULL AND url IS NOT NULL) o ON o.url=f.url
    WHERE f.mime_type LIKE 'image/%' GROUP BY f.url HAVING count(*)=1
)
UPDATE old_images o SET media_id=m.id FROM matches m WHERE o.media_id IS NULL AND o.url=m.url;

-- Imports can assign explicit IDs past the sequence. Avoid collisions.
SELECT setval('commerce.media_files_id_seq', greatest(max(id),
    pg_sequence_last_value('commerce.media_files_id_seq'::regclass)))
FROM commerce.media_files HAVING max(id) IS NOT NULL;

WITH missing AS (
    SELECT DISTINCT ON (url) url,img FROM old_images WHERE media_id IS NULL AND url IS NOT NULL
    ORDER BY url, (nullif(img->>'alt','') IS NOT NULL) DESC, kind, owner, pos
), registered AS (
    INSERT INTO commerce.media_files(name,filename,url,mime_type,alt_text,width,height)
    SELECT coalesce(nullif(filename,''),'Imported image'),filename,url,
        CASE lower(substring(filename FROM '\.([^.]+)$'))
            WHEN 'jpg' THEN 'image/jpeg' WHEN 'jpeg' THEN 'image/jpeg' WHEN 'webp' THEN 'image/webp'
            WHEN 'gif' THEN 'image/gif' WHEN 'png' THEN 'image/png' ELSE 'image/unknown' END,
        img->>'alt',CASE WHEN pg_input_is_valid(img->>'width','integer') THEN (img->>'width')::integer END,
        CASE WHEN pg_input_is_valid(img->>'height','integer') THEN (img->>'height')::integer END
    FROM missing CROSS JOIN LATERAL (SELECT regexp_replace(split_part(url,'?',1),'^.*/','') AS filename) n
    RETURNING id,url
)
UPDATE old_images o SET media_id=r.id FROM registered r WHERE o.url=r.url AND o.media_id IS NULL;

CREATE TABLE commerce.product_media (
    product_id bigint NOT NULL REFERENCES commerce.products(id) ON DELETE CASCADE,
    media_id bigint NOT NULL REFERENCES commerce.media_files(id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position > 0),
    PRIMARY KEY (product_id,media_id),
    UNIQUE (product_id,position) DEFERRABLE INITIALLY IMMEDIATE
);
CREATE INDEX product_media_file ON commerce.product_media(media_id,product_id);

WITH ranked AS (
    SELECT DISTINCT ON (product_id,media_id) product_id,media_id,kind,pos,owner
    FROM old_images WHERE product_id IS NOT NULL AND media_id IS NOT NULL
    ORDER BY product_id,media_id,kind,pos,owner
)
INSERT INTO commerce.product_media(product_id,media_id,position)
SELECT product_id,media_id,row_number() OVER (PARTITION BY product_id ORDER BY kind,pos,owner)
FROM ranked;

ALTER TABLE commerce.product_variants ADD COLUMN image_id bigint,
    ADD FOREIGN KEY (product_id,image_id) REFERENCES commerce.product_media(product_id,media_id)
    ON DELETE SET NULL (image_id);
ALTER TABLE commerce.product_brands ADD COLUMN image_id bigint REFERENCES commerce.media_files(id) ON DELETE SET NULL;
ALTER TABLE commerce.collections ADD COLUMN image_id bigint REFERENCES commerce.media_files(id) ON DELETE SET NULL;
ALTER TABLE commerce.content_entries ADD COLUMN image_id bigint REFERENCES commerce.media_files(id) ON DELETE SET NULL;

UPDATE commerce.product_variants v SET image_id=o.media_id FROM old_images o WHERE o.kind='variant' AND o.owner=v.id;
UPDATE commerce.product_brands b SET image_id=o.media_id FROM old_images o WHERE o.kind='brand' AND o.owner=b.id;
UPDATE commerce.collections c SET image_id=o.media_id FROM old_images o WHERE o.kind='collection' AND o.owner=c.id;
UPDATE commerce.content_entries e SET image_id=o.media_id FROM old_images o WHERE o.kind='entry' AND o.owner=e.id;

CREATE INDEX variant_media ON commerce.product_variants(product_id,image_id) WHERE image_id IS NOT NULL;
CREATE INDEX brand_media ON commerce.product_brands(image_id) WHERE image_id IS NOT NULL;
CREATE INDEX collection_media ON commerce.collections(image_id) WHERE image_id IS NOT NULL;
CREATE INDEX entry_media ON commerce.content_entries(image_id) WHERE image_id IS NOT NULL;
ALTER TABLE commerce.products DROP COLUMN images;
ALTER TABLE commerce.product_variants DROP COLUMN image;
ALTER TABLE commerce.product_brands DROP COLUMN image;
ALTER TABLE commerce.collections DROP COLUMN image;
ALTER TABLE commerce.content_entries DROP COLUMN image;

CREATE FUNCTION commerce.media_image(file_id bigint) RETURNS jsonb
LANGUAGE sql STABLE STRICT AS $$
    SELECT jsonb_build_object('id',id,'src',url,'alt',alt_text,'width',width,'height',height)
    FROM commerce.media_files WHERE id=file_id
$$;
CREATE FUNCTION commerce.product_images(owner_id bigint) RETURNS jsonb
LANGUAGE sql STABLE STRICT AS $$
    SELECT coalesce(jsonb_agg(jsonb_build_object('id',f.id,'src',f.url,'alt',f.alt_text,
        'width',f.width,'height',f.height) ORDER BY m.position),'[]'::jsonb)
    FROM commerce.product_media m JOIN commerce.media_files f ON f.id=m.media_id
    WHERE m.product_id=owner_id
$$;
CREATE FUNCTION commerce.product_cover_url(owner_id bigint) RETURNS text
LANGUAGE sql STABLE STRICT AS $$
    SELECT f.url FROM commerce.product_media m JOIN commerce.media_files f ON f.id=m.media_id
    WHERE m.product_id=owner_id ORDER BY m.position LIMIT 1
$$;
REVOKE ALL ON FUNCTION commerce.media_image(bigint), commerce.product_images(bigint), commerce.product_cover_url(bigint) FROM PUBLIC;
CREATE TRIGGER cdn_purge AFTER INSERT OR DELETE OR UPDATE ON commerce.product_media
    FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
