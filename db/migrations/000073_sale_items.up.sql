-- previous-release: d5f11b2047af2d60c1a3b6ce2adac963f38e3dbc
-- Products and variants share a public number sequence. An active offer has
-- a separate lifetime: recycling a public number must never revive its prices.
ALTER TABLE commerce.products ADD CONSTRAINT products_id_kind UNIQUE(id,product_kind);
ALTER TABLE commerce.product_variants ADD CONSTRAINT variants_parent_id UNIQUE(product_id,id);

CREATE TABLE commerce.sale_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    product_id bigint NOT NULL,
    variant_id bigint,
    product_kind text GENERATED ALWAYS AS
        (CASE WHEN variant_id IS NULL THEN 'simple' ELSE 'variable' END) STORED,
    UNIQUE NULLS NOT DISTINCT (product_id,variant_id),
    FOREIGN KEY (product_id,product_kind) REFERENCES commerce.products(id,product_kind)
        ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    FOREIGN KEY (product_id,variant_id) REFERENCES commerce.product_variants(product_id,id)
        ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
);
CREATE UNIQUE INDEX sale_items_resource ON commerce.sale_items ((coalesce(variant_id,product_id)));

INSERT INTO commerce.sale_items(product_id,variant_id)
SELECT id,NULL::bigint FROM commerce.products WHERE product_kind='simple'
UNION ALL SELECT product_id,id FROM commerce.product_variants;

-- The offline restore loads identities before their owners. Only the exact
-- same owner pair can keep a restored UUID. API and worker roles cannot
-- write the mapping directly.
CREATE FUNCTION commerce.create_sale_item() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF TG_TABLE_NAME = 'products' THEN
        IF TG_OP = 'UPDATE' AND NEW.product_kind = OLD.product_kind THEN
            RETURN NEW;
        END IF;
        IF NEW.product_kind = 'simple' THEN
            INSERT INTO commerce.sale_items(product_id) VALUES (NEW.id)
            ON CONFLICT (product_id,variant_id) DO NOTHING;
        ELSIF TG_OP = 'UPDATE' THEN
            DELETE FROM commerce.sale_items WHERE product_id=NEW.id AND variant_id IS NULL;
        END IF;
    ELSE
        INSERT INTO commerce.sale_items(product_id,variant_id) VALUES (NEW.product_id,NEW.id)
        ON CONFLICT (product_id,variant_id) DO NOTHING;
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.create_sale_item() FROM PUBLIC;
CREATE TRIGGER create_sale_item AFTER INSERT OR UPDATE OF product_kind ON commerce.products
    FOR EACH ROW EXECUTE FUNCTION commerce.create_sale_item();
CREATE TRIGGER create_sale_item AFTER INSERT ON commerce.product_variants
    FOR EACH ROW EXECUTE FUNCTION commerce.create_sale_item();

ALTER TABLE commerce.catalog_prices ADD COLUMN sale_item_id uuid;
UPDATE commerce.catalog_prices p SET sale_item_id=s.id
FROM commerce.sale_items s WHERE coalesce(s.variant_id,s.product_id)=p.concrete_id;
DO $$
BEGIN
    IF EXISTS (SELECT FROM commerce.catalog_prices WHERE sale_item_id IS NULL) THEN
        RAISE EXCEPTION 'unresolved catalog price: reconcile missing items before upgrading';
    END IF;
END $$;
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE commerce.catalog_prices
    DROP COLUMN concrete_id,
    ALTER COLUMN sale_item_id SET NOT NULL,
    ADD PRIMARY KEY (catalog_id,sale_item_id),
    ADD FOREIGN KEY (sale_item_id) REFERENCES commerce.sale_items(id) ON DELETE CASCADE;
CREATE INDEX catalog_prices_item ON commerce.catalog_prices(sale_item_id);
