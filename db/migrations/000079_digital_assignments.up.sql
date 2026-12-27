-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- A missing variant or file cannot safely be inferred from the remaining
-- catalog. Leave the original assignments intact for reconciliation.
DO $$
BEGIN
    IF EXISTS (
        SELECT FROM commerce.digital_offers o
        WHERE o.variant_id<>0 AND NOT EXISTS (
            SELECT FROM commerce.sale_items s WHERE s.product_id=o.product_id AND s.variant_id=o.variant_id
        )
    ) THEN
        RAISE EXCEPTION 'unresolved digital offer: reconcile missing or mismatched variants before upgrading';
    END IF;
    IF EXISTS (
        SELECT FROM commerce.digital_offers o CROSS JOIN LATERAL unnest(o.files) a(file_id)
        LEFT JOIN commerce.digital_files f ON f.id=a.file_id AND f.storage_state='ready'
        WHERE f.id IS NULL
    ) THEN
        RAISE EXCEPTION 'unresolved digital file: reconcile missing or unavailable files before upgrading';
    END IF;
END $$;

CREATE TABLE commerce.digital_product_offers (
    product_id bigint PRIMARY KEY REFERENCES commerce.products(id) ON DELETE CASCADE,
    override_files boolean NOT NULL DEFAULT false,
    max_downloads integer NOT NULL DEFAULT 0 CHECK(max_downloads>=0),
    lifetime_days integer NOT NULL DEFAULT 0 CHECK(lifetime_days BETWEEN 0 AND 36500),
    multiple boolean NOT NULL DEFAULT false,
    acknowledgement text NOT NULL DEFAULT '' CHECK(length(acknowledgement)<=500)
);

-- A non-null variant paired with the UUID excludes simple items. A simple
-- product has only its product default, never a second hidden override.
ALTER TABLE commerce.sale_items ADD CONSTRAINT sale_items_id_variant UNIQUE(id,variant_id);
CREATE TABLE commerce.digital_item_offers (
    sale_item_id uuid PRIMARY KEY,
    variant_id bigint NOT NULL CHECK(variant_id>0),
    override_files boolean NOT NULL DEFAULT false,
    max_downloads integer NOT NULL DEFAULT 0 CHECK(max_downloads>=0),
    lifetime_days integer NOT NULL DEFAULT 0 CHECK(lifetime_days BETWEEN 0 AND 36500),
    multiple boolean NOT NULL DEFAULT false,
    acknowledgement text NOT NULL DEFAULT '' CHECK(length(acknowledgement)<=500),
    FOREIGN KEY (sale_item_id,variant_id) REFERENCES commerce.sale_items(id,variant_id) ON DELETE CASCADE
);

-- The ready-state reference protects an assignment even while old uploads
-- are being claimed for removal by another transaction.
ALTER TABLE commerce.digital_files ADD CONSTRAINT digital_files_id_state UNIQUE(id,storage_state);
CREATE TABLE commerce.digital_product_files (
    product_id bigint NOT NULL REFERENCES commerce.digital_product_offers(product_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK(position BETWEEN 1 AND 20),
    file_id uuid NOT NULL,
    storage_state text GENERATED ALWAYS AS ('ready'::text) STORED,
    PRIMARY KEY (product_id,position),
    UNIQUE (product_id,file_id),
    FOREIGN KEY (file_id,storage_state) REFERENCES commerce.digital_files(id,storage_state)
);
CREATE INDEX digital_product_files_file ON commerce.digital_product_files(file_id);
CREATE TABLE commerce.digital_item_files (
    sale_item_id uuid NOT NULL REFERENCES commerce.digital_item_offers(sale_item_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK(position BETWEEN 1 AND 20),
    file_id uuid NOT NULL,
    storage_state text GENERATED ALWAYS AS ('ready'::text) STORED,
    PRIMARY KEY (sale_item_id,position),
    UNIQUE (sale_item_id,file_id),
    FOREIGN KEY (file_id,storage_state) REFERENCES commerce.digital_files(id,storage_state)
);
CREATE INDEX digital_item_files_file ON commerce.digital_item_files(file_id);

INSERT INTO commerce.digital_product_offers
SELECT product_id,override_files,max_downloads,lifetime_days,multiple,acknowledgement
FROM commerce.digital_offers WHERE variant_id=0;
INSERT INTO commerce.digital_item_offers
SELECT s.id,o.variant_id,o.override_files,o.max_downloads,o.lifetime_days,o.multiple,o.acknowledgement
FROM commerce.digital_offers o JOIN commerce.sale_items s
ON s.product_id=o.product_id AND s.variant_id=o.variant_id;
INSERT INTO commerce.digital_product_files(product_id,position,file_id)
SELECT o.product_id,a.ord,a.file_id FROM commerce.digital_offers o
CROSS JOIN LATERAL unnest(o.files) WITH ORDINALITY a(file_id,ord) WHERE o.variant_id=0;
INSERT INTO commerce.digital_item_files(sale_item_id,position,file_id)
SELECT s.id,a.ord,a.file_id FROM commerce.digital_offers o
JOIN commerce.sale_items s ON s.product_id=o.product_id AND s.variant_id=o.variant_id
CROSS JOIN LATERAL unnest(o.files) WITH ORDINALITY a(file_id,ord);
DROP TABLE commerce.digital_offers;

-- A kind change ends the previous default. An editor can supply a new one
-- after the change in the same transaction. Sold grants have no such link.
CREATE FUNCTION commerce.clear_digital_default() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    DELETE FROM commerce.digital_product_offers WHERE product_id=OLD.id;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.clear_digital_default() FROM PUBLIC;
CREATE TRIGGER clear_digital_default AFTER UPDATE OF product_kind ON commerce.products
    FOR EACH ROW WHEN (OLD.product_kind IS DISTINCT FROM NEW.product_kind)
    EXECUTE FUNCTION commerce.clear_digital_default();

-- The editor and the public summary need the original ordered assignments.
CREATE VIEW commerce.digital_assignments AS
SELECT p.product_id,0::bigint AS variant_id,p.override_files,p.max_downloads,p.lifetime_days,p.multiple,p.acknowledgement,
    ARRAY(SELECT f.file_id FROM commerce.digital_product_files f WHERE f.product_id=p.product_id ORDER BY f.position) AS files
FROM commerce.digital_product_offers p
UNION ALL
SELECT s.product_id,v.variant_id,v.override_files,v.max_downloads,v.lifetime_days,v.multiple,v.acknowledgement,
    ARRAY(SELECT f.file_id FROM commerce.digital_item_files f WHERE f.sale_item_id=v.sale_item_id ORDER BY f.position)
FROM commerce.digital_item_offers v JOIN commerce.sale_items s ON s.id=v.sale_item_id;

-- Cart, manual order and snapshot all resolve inheritance identically.
CREATE VIEW commerce.digital_delivery AS
SELECT s.id AS sale_item_id,s.product_id,coalesce(s.variant_id,0) AS variant_id,
    coalesce(v.max_downloads,p.max_downloads) AS max_downloads,
    coalesce(v.lifetime_days,p.lifetime_days) AS lifetime_days,
    coalesce(v.multiple,p.multiple) AS multiple,
    coalesce(v.acknowledgement,p.acknowledgement) AS acknowledgement,
    ARRAY(SELECT f.file_id FROM commerce.digital_product_files f
          WHERE f.product_id=s.product_id AND v.override_files IS NOT TRUE
          UNION SELECT f.file_id FROM commerce.digital_item_files f WHERE f.sale_item_id=s.id) AS files
FROM commerce.sale_items s
LEFT JOIN commerce.digital_product_offers p ON p.product_id=s.product_id
LEFT JOIN commerce.digital_item_offers v ON v.sale_item_id=s.id
WHERE p.product_id IS NOT NULL OR v.sale_item_id IS NOT NULL;
