-- previous-release: docs/plan/2026-12-11-options-metafields-plan.md
DROP TRIGGER remove_option_value_translations ON commerce.product_options;
ALTER TABLE commerce.translation_fields DROP CONSTRAINT translation_fields_check1;

-- Older products can have only the embedded attributes, without an option row.
INSERT INTO commerce.product_options(product_id,name,position,values)
SELECT p.id,a.item->>'name',a.ord,a.item->'options' FROM commerce.products p
CROSS JOIN LATERAL jsonb_array_elements(nullif(p.attributes,'null')) WITH ORDINALITY a(item,ord)
WHERE NOT EXISTS(SELECT FROM commerce.product_options o WHERE o.product_id=p.id AND lower(o.name)=lower(a.item->>'name'));

CREATE TEMP TABLE unnamed_options ON COMMIT DROP AS
 SELECT id FROM commerce.product_options WHERE nullif(trim(name),'') IS NULL;

WITH ranked AS (SELECT id,row_number() OVER(PARTITION BY product_id ORDER BY position NULLS LAST,id) AS pos FROM commerce.product_options)
UPDATE commerce.product_options o SET position=coalesce(o.position,r.pos), name=coalesce(nullif(trim(o.name),''),'Option '||coalesce(o.position,r.pos))
FROM ranked r WHERE o.id=r.id;

CREATE TEMP TABLE selections ON COMMIT DROP AS
SELECT v.id AS variant_id,v.product_id,a.ord,
 lower(coalesce(nullif(trim(a.item->>'name'),''),
   CASE WHEN a.item ? 'name' THEN (SELECT min(u.name) FROM commerce.product_options u
     JOIN unnamed_options n ON n.id=u.id WHERE u.product_id=p.id HAVING count(*)=1) END,o.name)) AS option_name,
 nullif(coalesce(a.item->>'option',a.item->>'value',CASE WHEN jsonb_typeof(a.item)='string' THEN a.item#>>'{}' END),'') AS value
FROM commerce.product_variants v JOIN commerce.products p ON p.id=v.product_id AND p.product_kind='variable'
CROSS JOIN LATERAL jsonb_array_elements(CASE jsonb_typeof(v.option_values)
 WHEN 'array' THEN v.option_values WHEN 'object' THEN
   (SELECT jsonb_agg(jsonb_build_object('name',k,'value',val)) FROM jsonb_each_text(v.option_values) pairs(k,val))
 ELSE '[]' END) WITH ORDINALITY a(item,ord)
LEFT JOIN LATERAL (SELECT name FROM commerce.product_options WHERE product_id=p.id ORDER BY position,id OFFSET a.ord-1 LIMIT 1) o ON true;

CREATE INDEX ON selections(product_id,option_name,variant_id);
CREATE TEMP TABLE old_options ON COMMIT DROP AS
SELECT o.*,first_value(o.id) OVER(PARTITION BY o.product_id,lower(o.name) ORDER BY o.position,o.id) AS canonical,
 EXISTS(SELECT FROM selections s WHERE s.product_id=o.product_id AND s.option_name=lower(o.name)) AS variant_axis,
 coalesce((SELECT (a->>'visible')::bool FROM jsonb_array_elements(nullif(p.attributes,'null')) a WHERE lower(a->>'name')=lower(o.name) LIMIT 1),true) AS visible
FROM commerce.product_options o JOIN commerce.products p ON p.id=o.product_id;
CREATE TEMP TABLE old_terms ON COMMIT DROP AS
 SELECT o.id,o.canonical,o.product_id,o.name,o.variant_axis,o.position,t.value,t.ord,commerce.translation_child_id(o.id,t.value) AS old_id
 FROM old_options o CROSS JOIN LATERAL jsonb_array_elements_text(nullif(o.values,'null')) WITH ORDINALITY t(value,ord);

WITH candidates AS (
 SELECT canonical AS option_id,value,0 AS priority,position AS pos,id AS source,ord FROM old_terms WHERE variant_axis
 UNION ALL SELECT o.id,s.value,1,0,s.variant_id,0 FROM old_options o JOIN selections s ON s.product_id=o.product_id AND s.option_name=lower(o.name)
 WHERE o.canonical=o.id
), distinct_values AS (
 SELECT DISTINCT ON(option_id,lower(value)) * FROM candidates WHERE nullif(value,'') IS NOT NULL
 ORDER BY option_id,lower(value),priority,pos,source,ord
)
INSERT INTO commerce.product_option_values(option_id,name,position)
SELECT option_id,value,row_number() OVER(PARTITION BY option_id ORDER BY priority,pos,source,ord,value) FROM distinct_values;

CREATE TEMP TABLE choices ON COMMIT DROP AS
 SELECT DISTINCT ON (v.id,o.id) v.id AS variant_id,o.id AS option_id,s.value FROM old_options o JOIN commerce.product_variants v ON v.product_id=o.product_id
 LEFT JOIN selections s ON s.variant_id=v.id AND s.option_name=lower(o.name)
 WHERE o.variant_axis AND o.id=o.canonical ORDER BY v.id,o.id,s.value IS NULL,s.ord;
INSERT INTO commerce.product_option_values(option_id,name,position)
SELECT c.option_id,'—',coalesce(max(x.position),0)+1 FROM (SELECT DISTINCT option_id FROM choices WHERE value IS NULL) c
LEFT JOIN commerce.product_option_values x ON x.option_id=c.option_id GROUP BY c.option_id ON CONFLICT DO NOTHING;
UPDATE commerce.product_variants SET status='private' WHERE id IN (SELECT variant_id FROM choices WHERE value IS NULL);
INSERT INTO commerce.variant_option_values(variant_id,option_id,option_value_id)
 SELECT DISTINCT c.variant_id,c.option_id,x.id FROM choices c JOIN commerce.product_option_values x
 ON x.option_id=c.option_id AND lower(x.name)=lower(coalesce(c.value,'—'));

CREATE TEMP TABLE attr_definitions(name text PRIMARY KEY,definition_id bigint,key text) ON COMMIT DROP;
DO $$
DECLARE a record; target_key text; def_id bigint; collision integer; ord integer:=0;
BEGIN
 FOR a IN SELECT lower(name) AS folded, mode() WITHIN GROUP(ORDER BY name) AS label,bool_or(visible) AS visible
 FROM old_options WHERE NOT variant_axis GROUP BY lower(name) ORDER BY min(id) LOOP
   ord:=ord+1;
   target_key:=trim(both '_' FROM regexp_replace(a.folded,'[^a-z0-9]+','_','g'));
   IF target_key<>'' AND target_key !~ '^[a-z]' THEN target_key:='a_'||target_key; END IF;
   target_key:=left(target_key,64);
   SELECT id INTO def_id FROM commerce.native_field_definitions WHERE owner_type='product' AND namespace='custom'
     AND key=target_key AND lower(name)=a.folded AND value_type='single_line_text_field' AND is_list
     AND NOT EXISTS (SELECT FROM attr_definitions m WHERE m.key=target_key);
   IF FOUND THEN
     INSERT INTO attr_definitions VALUES(a.folded,def_id,target_key);
     CONTINUE;
   END IF;
   collision:=0;
   WHILE target_key='' OR EXISTS(SELECT FROM commerce.native_field_definitions WHERE owner_type='product' AND namespace='custom' AND key=target_key) LOOP
     target_key:='attr_'||left(encode(sha256(convert_to(a.folded||CASE WHEN collision=0 THEN '' ELSE collision::text END,'UTF8')),'hex'),8);
     collision:=collision+1;
   END LOOP;
   INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,position)
   VALUES ('product','custom',target_key,left(a.label,160),'single_line_text_field',true,a.visible,ord) RETURNING id INTO def_id;
   INSERT INTO attr_definitions VALUES(a.folded,def_id,target_key);
 END LOOP;
END $$;

DO $$
DECLARE a record; source uuid; doc jsonb; revised jsonb; skipped integer:=0; was_new boolean;
BEGIN
 SELECT store_id INTO source FROM public.store_identity;
 FOR a IN SELECT o.product_id,d.key,coalesce(jsonb_agg(t.value ORDER BY o.position,o.id,t.ord) FILTER(WHERE t.value IS NOT NULL),'[]') AS vals
 FROM old_options o JOIN attr_definitions d ON d.name=lower(o.name) LEFT JOIN old_terms t ON t.id=o.id
 WHERE NOT o.variant_axis GROUP BY o.product_id,d.key LOOP
   SELECT values_json INTO doc FROM commerce.native_metafield_documents WHERE source_id=source AND owner_type='product' AND owner_id=a.product_id;
   was_new:=NOT FOUND;
   IF doc->'custom' ? a.key THEN skipped:=skipped+1; CONTINUE; END IF;
   revised:=coalesce(doc,'{}')||jsonb_build_object('custom',coalesce(doc->'custom','{}')||jsonb_build_object(a.key,a.vals));
   INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
   VALUES(source,'product',a.product_id,revised) ON CONFLICT(source_id,owner_type,owner_id) DO UPDATE SET values_json=excluded.values_json,revision=commerce.native_metafield_documents.revision+1,updated_at=now();
   INSERT INTO commerce.extension_usage AS u(used_rows,used_bytes) VALUES(was_new::int,commerce.custom_values_bytes(revised)-coalesce(commerce.custom_values_bytes(doc),0))
   ON CONFLICT(singleton) DO UPDATE SET used_rows=u.used_rows+excluded.used_rows,used_bytes=u.used_bytes+excluded.used_bytes;
 END LOOP;
 RAISE NOTICE 'Existing metafield values skipped: %, hidden attribute flags: %',skipped,(SELECT count(*) FROM old_options WHERE NOT variant_axis AND NOT visible);
 RAISE NOTICE 'Products with wildcard variants: %',(SELECT array_agg(DISTINCT v.product_id) FROM choices c JOIN commerce.product_variants v ON v.id=c.variant_id WHERE c.value IS NULL);
 RAISE NOTICE 'Products above three options: %',(SELECT array_agg(product_id) FROM (SELECT product_id FROM old_options WHERE variant_axis AND canonical=id GROUP BY product_id HAVING count(*)>3) too_many);
END $$;

CREATE TEMP TABLE translated_terms ON COMMIT DROP AS
 SELECT t.*,CASE WHEN o.variant_axis THEN 'product_option_value' ELSE 'metafield_value' END AS kind,
 CASE WHEN o.variant_axis THEN x.id ELSE commerce.translation_child_id(d.definition_id,o.value) END AS target,
 CASE WHEN o.variant_axis THEN 'name' ELSE 'label' END AS target_field
 FROM commerce.translation_fields t JOIN old_terms o ON o.old_id=t.object_id
 LEFT JOIN commerce.product_option_values x ON x.option_id=o.canonical AND lower(x.name)=lower(o.value)
 LEFT JOIN attr_definitions d ON d.name=lower(o.name) WHERE t.object_type='attribute_term';
INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
SELECT DISTINCT ON(source_id,kind,target,market_id,locale) source_id,kind,target,market_id,locale,target_field,value,source_digest,revision
FROM translated_terms WHERE target IS NOT NULL ORDER BY source_id,kind,target,market_id,locale,revision DESC,object_id;
DO $$ BEGIN
 RAISE NOTICE 'Merged duplicate translations: %',(SELECT count(*)-count(DISTINCT (source_id,kind,target,market_id,locale)) FROM translated_terms WHERE target IS NOT NULL);
END $$;
DELETE FROM commerce.translation_fields WHERE object_type='attribute_term';
DELETE FROM commerce.product_options WHERE id IN(SELECT id FROM old_options WHERE NOT variant_axis OR canonical<>id);
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE commerce.product_options ALTER COLUMN name SET NOT NULL, ALTER COLUMN position SET NOT NULL, DROP COLUMN values;
CREATE UNIQUE INDEX product_options_name ON commerce.product_options(product_id,lower(name));
CREATE INDEX product_options_filter ON commerce.product_options(lower(name));
ALTER TABLE commerce.product_variants DROP COLUMN option_values;
ALTER TABLE commerce.products DROP COLUMN attributes;
SET CONSTRAINTS ALL DEFERRED;
CREATE TRIGGER remove_option_translations AFTER DELETE ON commerce.product_options FOR EACH ROW EXECUTE FUNCTION commerce.delete_object_translations('product_option');
CREATE TRIGGER remove_option_value_translations AFTER DELETE ON commerce.product_option_values FOR EACH ROW EXECUTE FUNCTION commerce.delete_object_translations('product_option_value');

-- Check the final state, including variants affected by adding an option.
CREATE FUNCTION commerce.validate_variant_options() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $$
DECLARE owners bigint[]; variants bigint[];
BEGIN
 IF TG_TABLE_NAME='product_options' THEN
   owners:=ARRAY[NEW.product_id,OLD.product_id];
 ELSIF TG_TABLE_NAME='product_variants' THEN
   variants:=ARRAY[NEW.id];
 ELSE
   variants:=ARRAY[NEW.variant_id,OLD.variant_id];
 END IF;
 PERFORM p.id FROM commerce.products p WHERE p.id=ANY(owners)
   OR p.id IN (SELECT v.product_id FROM commerce.product_variants v WHERE v.id=ANY(variants))
   ORDER BY p.id FOR NO KEY UPDATE;
 IF EXISTS(SELECT FROM commerce.product_variants v WHERE (v.product_id=ANY(owners) OR v.id=ANY(variants)) AND (
   EXISTS(SELECT FROM commerce.product_options o WHERE o.product_id=v.product_id AND NOT EXISTS
    (SELECT FROM commerce.variant_option_values s WHERE s.variant_id=v.id AND s.option_id=o.id))
   OR EXISTS(SELECT FROM commerce.variant_option_values s JOIN commerce.product_options o ON o.id=s.option_id
    WHERE s.variant_id=v.id AND o.product_id<>v.product_id))) THEN
   RAISE EXCEPTION 'Variant must select exactly one value for each of its product options' USING ERRCODE='23514';
 END IF;
 RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER validate_variant_options AFTER INSERT OR UPDATE OF product_id ON commerce.product_variants DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION commerce.validate_variant_options();
CREATE CONSTRAINT TRIGGER validate_option_variants AFTER INSERT OR UPDATE OF product_id ON commerce.product_options DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION commerce.validate_variant_options();
CREATE CONSTRAINT TRIGGER validate_selected_values AFTER INSERT OR UPDATE OR DELETE ON commerce.variant_option_values DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION commerce.validate_variant_options();

UPDATE commerce.store_settings s SET checkout_settings=jsonb_set(s.checkout_settings,'{discovery,filters}',(
 SELECT coalesce(jsonb_agg(f.item||jsonb_build_object('key',m.key) ORDER BY f.ord) FILTER(WHERE m.key IS NOT NULL),'[]')
 FROM jsonb_array_elements(s.checkout_settings#>'{discovery,filters}') WITH ORDINALITY f(item,ord)
 CROSS JOIN LATERAL (SELECT CASE WHEN f.item->>'key' IN ('standard:price','standard:availability','standard:brand','standard:tag')
 THEN substr(f.item->>'key',10) WHEN f.item->>'key' LIKE 'attribute:%' THEN
 (SELECT 'option:'||lower(o.name) FROM commerce.product_options o WHERE f.item->>'key'='attribute:pa_'||trim(both '-' FROM regexp_replace(lower(o.name),'[^a-z0-9]+','-','g')) ORDER BY o.id LIMIT 1)
 WHEN f.item->>'key' LIKE 'metafield:%' THEN f.item->>'key' END AS key) m))
WHERE jsonb_typeof(checkout_settings#>'{discovery,filters}')='array';
UPDATE public.migrator_runs SET state='expired',sealed_key=NULL,source_url='',cursor='{}',error_class='restart_required',revision=revision+1,updated_at=now()
WHERE state='connected' AND cursor->>'state' IN ('queued','running','stopped','failed');
ALTER TABLE commerce.translation_fields ADD CONSTRAINT translation_fields_check1 CHECK (
CASE object_type
    WHEN 'product'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'short_description'::text, 'slug'::text, 'seo_title'::text, 'seo_description'::text]))
    WHEN 'product_variant'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text]))
    WHEN 'merqa_collection'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'slug'::text]))
    WHEN 'page'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'slug'::text]))
    WHEN 'post'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'excerpt'::text, 'slug'::text]))
    WHEN 'menu_item'::text THEN (field = 'title'::text)
    WHEN 'product_option' THEN field='name' WHEN 'product_option_value' THEN field='name' WHEN 'metafield_value' THEN field='label'
    WHEN 'image'::text THEN (field = 'alt'::text)
    ELSE false
END);
CREATE OR REPLACE FUNCTION commerce.cleanup_child_translations() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog'
    AS $$
BEGIN
   DELETE FROM commerce.translation_fields t WHERE t.object_type='menu_item' AND t.object_id IN (
     SELECT commerce.translation_child_id(OLD.id,removed.child_key) FROM (
       SELECT i->>'key' AS child_key FROM commerce.translation_menu_items(OLD.items) i
       EXCEPT SELECT i->>'key' FROM commerce.translation_menu_items(NEW.items) i
     ) removed);

 RETURN NULL;
END;
$$;

-- Product writes hold the catalog write lock. Keep value IDs for retained names.
CREATE FUNCTION commerce.replace_product_options(product bigint, attrs jsonb) RETURNS void
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
DECLARE a record; opt bigint;
BEGIN
 IF jsonb_array_length(attrs)>3 OR EXISTS(SELECT FROM jsonb_array_elements(attrs) item WHERE jsonb_array_length(item->'options')>100) THEN
   RAISE EXCEPTION 'Product option limit exceeded' USING ERRCODE='23514';
 END IF;
 DELETE FROM commerce.product_options o WHERE o.product_id=product AND NOT EXISTS
  (SELECT FROM jsonb_array_elements(attrs) item WHERE (item->>'id')::bigint=o.id);
 FOR a IN SELECT item,ord FROM jsonb_array_elements(attrs) WITH ORDINALITY t(item,ord) LOOP
   UPDATE commerce.product_options SET name=a.item->>'name',position=a.ord
    WHERE product_id=product AND id=(a.item->>'id')::bigint RETURNING id INTO opt;
   IF NOT FOUND THEN
     INSERT INTO commerce.product_options(product_id,name,position) VALUES(product,a.item->>'name',a.ord) RETURNING id INTO opt;
   END IF;
   DELETE FROM commerce.product_option_values x WHERE x.option_id=opt AND NOT EXISTS
    (SELECT FROM jsonb_array_elements_text(a.item->'options') v WHERE lower(v)=lower(x.name));
   INSERT INTO commerce.product_option_values(option_id,name,position)
   SELECT opt,name,ord FROM jsonb_array_elements_text(a.item->'options') WITH ORDINALITY t(name,ord)
   ON CONFLICT(option_id,lower(name)) DO UPDATE SET position=excluded.position,name=excluded.name;
 END LOOP;
END $$;
