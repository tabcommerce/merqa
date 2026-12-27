-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- Only the ordering and revision of a complete catalog edit are store-wide.
CREATE TABLE commerce.catalogs (
 catalog_id text PRIMARY KEY CHECK (catalog_id ~ '^[a-z][a-z0-9-]{0,47}$'),
 currency text NOT NULL CHECK(currency ~ '^[A-Z]{3}$'),
 currency_decimals integer NOT NULL CHECK(currency_decimals BETWEEN 0 AND 4),
 position integer NOT NULL CHECK(position BETWEEN 1 AND 100),
 properties jsonb NOT NULL CHECK(jsonb_typeof(properties)='object' AND
   NOT properties ?| ARRAY['id','currency','currency_decimals','product_ids','market_ids','excluded_variants']),
 UNIQUE(position) DEFERRABLE INITIALLY DEFERRED
);
CREATE TABLE commerce.catalog_products (
 catalog_id text NOT NULL REFERENCES commerce.catalogs ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
 product_id bigint NOT NULL REFERENCES commerce.products ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
 position integer NOT NULL CHECK(position>0),
 PRIMARY KEY(catalog_id,product_id), UNIQUE(catalog_id,position)
);
CREATE INDEX catalog_products_by_product ON commerce.catalog_products(product_id);
CREATE TABLE commerce.catalog_exclusions (
 catalog_id text NOT NULL REFERENCES commerce.catalogs ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
 sale_item_id uuid NOT NULL,
 variant_id bigint NOT NULL,
 parent_position integer NOT NULL CHECK(parent_position>0),
 position integer NOT NULL CHECK(position>0),
 PRIMARY KEY(catalog_id,sale_item_id), UNIQUE(catalog_id,parent_position,position),
 FOREIGN KEY(sale_item_id,variant_id) REFERENCES commerce.sale_items(id,variant_id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX catalog_exclusions_by_item ON commerce.catalog_exclusions(sale_item_id);
CREATE TABLE commerce.catalog_markets (
 catalog_id text NOT NULL REFERENCES commerce.catalogs ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
 market_id text PRIMARY KEY,
 position integer NOT NULL CHECK(position>0),
 UNIQUE(catalog_id,position)
);
CREATE FUNCTION commerce.fixed_catalog_currency() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (NEW.currency,NEW.currency_decimals) IS DISTINCT FROM (OLD.currency,OLD.currency_decimals) THEN
   RAISE EXCEPTION 'catalog currency is immutable' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER fixed_catalog_currency BEFORE UPDATE ON commerce.catalogs
 FOR EACH ROW EXECUTE FUNCTION commerce.fixed_catalog_currency();

CREATE FUNCTION commerce.replace_catalogs(defs jsonb) RETURNS void LANGUAGE plpgsql
 SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF defs IS NULL OR jsonb_typeof(defs)<>'array' THEN RAISE EXCEPTION 'expected catalogs'; END IF;
 DELETE FROM commerce.catalogs c WHERE NOT EXISTS(SELECT FROM jsonb_array_elements(defs) d WHERE d->>'id'=c.catalog_id);
 INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties)
 SELECT d->>'id',d->>'currency',(d->>'currency_decimals')::int,n,
        d-ARRAY['id','currency','currency_decimals','product_ids','market_ids','excluded_variants']
 FROM jsonb_array_elements(defs) WITH ORDINALITY a(d,n)
 ON CONFLICT(catalog_id) DO UPDATE SET currency=excluded.currency,currency_decimals=excluded.currency_decimals,
 position=excluded.position,properties=excluded.properties;
 DELETE FROM commerce.catalog_products;
 INSERT INTO commerce.catalog_products(catalog_id,product_id,position)
 SELECT d->>'id',v::bigint,n FROM jsonb_array_elements(defs) d
 CROSS JOIN LATERAL jsonb_array_elements_text(d->'product_ids') WITH ORDINALITY a(v,n);
 DELETE FROM commerce.catalog_markets;
 INSERT INTO commerce.catalog_markets(catalog_id,market_id,position)
 SELECT d->>'id',v,n FROM jsonb_array_elements(defs) d
 CROSS JOIN LATERAL jsonb_array_elements_text(d->'market_ids') WITH ORDINALITY a(v,n);
 DELETE FROM commerce.catalog_exclusions;
 INSERT INTO commerce.catalog_exclusions(catalog_id,sale_item_id,variant_id,parent_position,position)
 SELECT d->>'id',i.id,i.variant_id,p,n FROM jsonb_array_elements(defs) d
 CROSS JOIN LATERAL jsonb_array_elements(d->'excluded_variants') WITH ORDINALITY x(e,p)
 CROSS JOIN LATERAL jsonb_array_elements_text(e->'variant_ids') WITH ORDINALITY a(v,n)
 LEFT JOIN commerce.sale_items i ON i.product_id=(e->>'product_id')::bigint AND i.variant_id=v::bigint;
END $$;
REVOKE ALL ON FUNCTION commerce.replace_catalogs(jsonb) FROM PUBLIC;
SELECT commerce.replace_catalogs(catalogs) FROM commerce.catalog_settings;
ALTER TABLE commerce.catalog_settings DROP COLUMN catalogs;

CREATE FUNCTION commerce.catalog_document() RETURNS jsonb LANGUAGE sql STABLE
 SET search_path=pg_catalog,pg_temp AS $$
 SELECT coalesce(jsonb_agg(c.properties || jsonb_build_object(
 'id',c.catalog_id,'currency',c.currency,'currency_decimals',c.currency_decimals,
 'product_ids',coalesce((SELECT jsonb_agg(p.product_id ORDER BY p.position) FROM commerce.catalog_products p WHERE p.catalog_id=c.catalog_id),'[]'),
 'market_ids',coalesce((SELECT jsonb_agg(m.market_id ORDER BY m.position) FROM commerce.catalog_markets m WHERE m.catalog_id=c.catalog_id),'[]'))
 || coalesce((SELECT jsonb_build_object('excluded_variants',jsonb_agg(jsonb_build_object('product_id',x.product_id,'variant_ids',x.ids) ORDER BY x.parent_position))
 FROM (SELECT i.product_id,e.parent_position,jsonb_agg(i.variant_id ORDER BY e.position) AS ids
 FROM commerce.catalog_exclusions e JOIN commerce.sale_items i ON i.id=e.sale_item_id
 WHERE e.catalog_id=c.catalog_id GROUP BY i.product_id,e.parent_position) x HAVING count(*)>0),'{}')
 ORDER BY c.position),'[]') FROM commerce.catalogs c
$$;

CREATE FUNCTION commerce.catalog_minor(amount text, decimals integer) RETURNS bigint
 LANGUAGE plpgsql IMMUTABLE STRICT AS $$
BEGIN
 IF amount !~ '^[0-9]{1,12}(\.[0-9]{1,4})?$' OR scale(amount::numeric)>decimals THEN
   RAISE EXCEPTION 'invalid catalog precision' USING ERRCODE='23514';
 END IF;
 RETURN (amount::numeric*power(10::numeric,decimals))::bigint;
END $$;

ALTER TABLE commerce.catalog_prices DROP COLUMN singleton,
 ADD COLUMN price_minor bigint CHECK(price_minor>=0),
 ADD COLUMN compare_at_minor bigint CHECK(compare_at_minor>=0),
 ADD FOREIGN KEY(catalog_id) REFERENCES commerce.catalogs ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;
UPDATE commerce.catalog_prices p SET price_minor=commerce.catalog_minor(p.price,c.currency_decimals),
 compare_at_minor=commerce.catalog_minor(p.compare_at_price,c.currency_decimals)
 FROM commerce.catalogs c WHERE p.catalog_id=c.catalog_id;
CREATE TABLE commerce.catalog_price_tiers (
 catalog_id text NOT NULL, sale_item_id uuid NOT NULL,
 minimum_quantity integer NOT NULL CHECK(minimum_quantity BETWEEN 2 AND 999),
 price_minor bigint NOT NULL CHECK(price_minor>=0),
 PRIMARY KEY(catalog_id,sale_item_id,minimum_quantity),
 FOREIGN KEY (catalog_id,sale_item_id) REFERENCES commerce.catalog_prices ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
);
CREATE FUNCTION commerce.check_catalog_tiers() RETURNS trigger LANGUAGE plpgsql
 SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF EXISTS (
 SELECT FROM (
  SELECT t.price_minor,lag(t.price_minor,1,p.price_minor) OVER (ORDER BY minimum_quantity) AS prior,
    row_number() OVER (ORDER BY minimum_quantity) AS n
  FROM commerce.catalog_price_tiers t JOIN commerce.catalog_prices p USING(catalog_id,sale_item_id)
  WHERE t.catalog_id=NEW.catalog_id AND t.sale_item_id=NEW.sale_item_id
 ) seq WHERE seq.price_minor>seq.prior OR seq.n>20
 ) THEN RAISE EXCEPTION 'invalid quantity break' USING ERRCODE='23514'; END IF;
 RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER check_catalog_tiers AFTER INSERT OR UPDATE ON commerce.catalog_price_tiers
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION commerce.check_catalog_tiers();
CREATE CONSTRAINT TRIGGER check_catalog_price AFTER INSERT OR UPDATE ON commerce.catalog_prices
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION commerce.check_catalog_tiers();
INSERT INTO commerce.catalog_price_tiers
 SELECT p.catalog_id,p.sale_item_id,(t->>'minimum_quantity')::integer,commerce.catalog_minor(t->>'price',c.currency_decimals)
 FROM commerce.catalog_prices p JOIN commerce.catalogs c USING(catalog_id)
 CROSS JOIN LATERAL jsonb_array_elements(p.quantity_prices) t;
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE commerce.catalog_prices DROP COLUMN price,DROP COLUMN compare_at_price,DROP COLUMN quantity_prices;
CREATE VIEW commerce.catalog_price_values AS
 SELECT p.catalog_id,p.sale_item_id,p.price_version,
 round(p.price_minor/power(10::numeric,c.currency_decimals),c.currency_decimals)::text AS price,
 round(p.compare_at_minor/power(10::numeric,c.currency_decimals),c.currency_decimals)::text AS compare_at_price,
 coalesce((SELECT jsonb_agg(jsonb_build_object('minimum_quantity',t.minimum_quantity,
   'price', round(t.price_minor/power(10::numeric,c.currency_decimals),c.currency_decimals)::text) ORDER BY t.minimum_quantity)
   FROM commerce.catalog_price_tiers t WHERE t.catalog_id=p.catalog_id AND t.sale_item_id=p.sale_item_id),'[]'::jsonb) AS quantity_prices
 FROM commerce.catalog_prices p JOIN commerce.catalogs c USING(catalog_id);


-- Keep the purchasing policy as the only writable representation. Locations
-- are loaded before catalogs during a restore, hence the deferred check.
ALTER TABLE commerce.company_records
 ADD COLUMN purchasing_catalog text GENERATED ALWAYS AS (nullif(purchasing->>'catalog','')) STORED,
 ADD CONSTRAINT location_catalog FOREIGN KEY(purchasing_catalog)
 REFERENCES commerce.catalogs(catalog_id) DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX company_catalog ON commerce.company_records(purchasing_catalog) WHERE purchasing_catalog IS NOT NULL;

-- Cascades may retire a sale item when its owner goes away. Deleting just
-- the mapping would orphan an active product and silently erase its prices.
CREATE FUNCTION commerce.keep_sale_item() RETURNS trigger LANGUAGE plpgsql
 SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF ((OLD.variant_id IS NULL AND EXISTS (SELECT FROM commerce.products
       WHERE id=OLD.product_id AND product_kind='simple'))
     OR (OLD.variant_id IS NOT NULL AND EXISTS (SELECT FROM commerce.product_variants
       WHERE id=OLD.variant_id AND product_id=OLD.product_id)))
    AND NOT EXISTS (SELECT FROM commerce.sale_items WHERE product_id=OLD.product_id
                    AND variant_id IS NOT DISTINCT FROM OLD.variant_id) THEN
   RAISE EXCEPTION 'sale item is required by its owner' USING ERRCODE='23503';
 END IF;
 RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION commerce.keep_sale_item() FROM PUBLIC;
CREATE CONSTRAINT TRIGGER keep_sale_item AFTER DELETE OR UPDATE ON commerce.sale_items
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION commerce.keep_sale_item();
