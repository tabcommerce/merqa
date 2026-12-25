-- name: ReadStockDocuments :many
-- Both the list and detail return the original names, even for discontinued items.
SELECT d.id, (CASE WHEN d.kind='purchase_order' THEN 'purchase' ELSE d.kind END)::text AS kind,
       coalesce(d.status,'')::text AS state, coalesce(d.source_location_id,0)::bigint AS source_id,
       coalesce(d.destination_location_id,0)::bigint AS destination_id,
       coalesce(d.supplier_or_ref,'')::text AS supplier, coalesce(d.note,'')::text AS reference,
       coalesce(to_char(d.expected_date,'YYYY-MM-DD'),'')::text AS expected_date,
       d.version::text AS version, date_part('epoch',d.created_at)::bigint AS created_at,
       date_part('epoch',d.updated_at)::bigint AS updated_at,
       coalesce((SELECT jsonb_agg(jsonb_build_object(
           'product_id',l.owner_id, 'name',l.product_title, 'sku',l.sku,
           'quantity',l.ordered_qty, 'received',l.received_qty) ORDER BY l.owner_id)
         FROM commerce.stock_document_lines l WHERE l.document_id=d.id),'[]'::jsonb)::jsonb AS lines
FROM commerce.stock_documents d
WHERE (sqlc.arg(document_id)::bigint=0 OR d.id = sqlc.arg(document_id))
  AND (sqlc.arg(kind)::text='' OR d.kind = sqlc.arg(kind))
  AND (sqlc.arg(before_id)::bigint=0 OR d.id < sqlc.arg(before_id))
ORDER BY d.id DESC LIMIT sqlc.arg(page_size)::int;

-- name: CreateStockDocument :one
INSERT INTO commerce.stock_documents(kind,status,source_location_id,destination_location_id,supplier_or_ref,note,expected_date)
VALUES (sqlc.arg(kind)::text,'draft',nullif(sqlc.arg(source_id)::bigint,0),sqlc.arg(destination_id)::bigint,sqlc.arg(supplier)::text,sqlc.arg(reference)::text,nullif(sqlc.arg(expected_date)::text,'')::date)
RETURNING id;

-- name: EnsureStockDocumentOwners :exec
INSERT INTO commerce.stock_owners(owner_id)
SELECT tracked.id FROM (
    SELECT p.id FROM commerce.products p WHERE p.manage_stock AND p.id=ANY(sqlc.arg(ids)::bigint[])
    UNION ALL
    SELECT v.id FROM commerce.product_variants v WHERE v.manage_stock AND v.id=ANY(sqlc.arg(ids)::bigint[])
) tracked ORDER BY tracked.id
ON CONFLICT (owner_id) DO NOTHING;

-- name: LockStockDocumentOwners :many
-- Product and variant IDs share a sequence. Only independently tracked owners qualify.
SELECT o.owner_id, o.version, product.title::text AS title, product.sku::text AS sku,
       coalesce(product.backorders,'no')::text AS backorders
FROM commerce.stock_owners o
JOIN (
    SELECT p.id, p.title, coalesce(p.sku,'') AS sku, p.backorders
    FROM commerce.products p WHERE p.manage_stock AND p.id=ANY(sqlc.arg(ids)::bigint[])
    UNION ALL
    SELECT v.id, concat_ws(' - ',p.title,nullif(v.title,'')), coalesce(v.sku,''), v.backorders
    FROM commerce.product_variants v JOIN commerce.products p ON p.id=v.product_id
    WHERE v.manage_stock AND v.id=ANY(sqlc.arg(ids)::bigint[])
) product ON product.id=o.owner_id
ORDER BY o.owner_id FOR UPDATE OF o;

-- name: CreateStockDocumentLines :execrows
INSERT INTO commerce.stock_document_lines(document_id,owner_id,product_title,sku,ordered_qty,dispatched_qty,received_qty,returned_qty)
SELECT sqlc.arg(document_id)::bigint, unnest(sqlc.arg(owners)::bigint[]),
       unnest(sqlc.arg(titles)::text[]), unnest(sqlc.arg(skus)::text[]),
       unnest(sqlc.arg(quantities)::int[]), 0, 0, 0;

-- name: AdvanceStockDocument :execrows
UPDATE commerce.stock_documents SET status = sqlc.arg(state)::text,version=version+1,updated_at=now()
WHERE id = sqlc.arg(document_id) AND version::text = sqlc.arg(expected_version)::text;

-- name: LocationHasStockDocuments :one
SELECT EXISTS (SELECT FROM commerce.stock_documents
    WHERE (source_location_id = sqlc.arg(location_id)::bigint OR destination_location_id = sqlc.arg(location_id))
      AND status IN ('draft','ordered','in_transit','partially_received'))::boolean;

-- name: OpenStockDocumentBalances :exec
INSERT INTO commerce.stock_balances(owner_id,location_id,quantity)
SELECT unnest(sqlc.arg(ids)::bigint[]), sqlc.arg(location_id)::bigint, 0
ON CONFLICT (owner_id,location_id) DO NOTHING;

-- name: LockStockDocumentBalances :many
-- Include offline locations and Unassigned when calculating each owner's ledger total.
SELECT owner_id,location_id,quantity FROM commerce.stock_balances
WHERE owner_id=ANY(sqlc.arg(ids)::bigint[])
ORDER BY owner_id,location_id FOR UPDATE;

-- name: StockDocumentHolds :many
SELECT owner_id, sum(quantity)::bigint AS quantity FROM commerce.stock_holds
WHERE owner_id=ANY(sqlc.arg(ids)::bigint[]) AND location_id=sqlc.arg(location_id)::bigint
  AND (expires_at IS NULL OR expires_at>now())
GROUP BY owner_id;

-- name: ApplyStockDocumentMoves :execrows
-- All changes in one transition have the same location and reason. Only
-- accepted lines drive balance updates, commands and movement history.
WITH moves AS (
    SELECT (value->>'owner_id')::bigint AS owner_id, (value->>'delta')::int AS delta,
           (value->>'total')::bigint AS total, (value->>'command_id')::uuid AS command_id,
           (value->>'version')::uuid AS version, value->>'digest' AS digest
    FROM jsonb_array_elements(sqlc.arg(moves)::jsonb)
), changed AS (
    UPDATE commerce.stock_document_lines l
    SET dispatched_qty=CASE WHEN sqlc.arg(reason)::text='dispatch' THEN l.ordered_qty ELSE l.dispatched_qty END,
        received_qty=l.received_qty + CASE WHEN sqlc.arg(reason)::text IN ('purchase_receipt','transfer_receipt') THEN m.delta ELSE 0 END,
        returned_qty=l.returned_qty + CASE WHEN sqlc.arg(reason)::text='transfer_return' THEN m.delta ELSE 0 END
    FROM moves m
    WHERE l.document_id=sqlc.arg(document_id)::bigint AND l.owner_id=m.owner_id
      AND l.received_qty+l.returned_qty+abs(m.delta)<=l.ordered_qty
    RETURNING l.owner_id
), balances AS (
    UPDATE commerce.stock_balances b SET quantity=b.quantity+m.delta
    FROM moves m JOIN changed c ON c.owner_id=m.owner_id
    WHERE b.owner_id=m.owner_id AND b.location_id=sqlc.arg(location_id)::bigint
    RETURNING b.owner_id,b.quantity
), touched AS (
    UPDATE commerce.stock_owners o SET version=gen_random_uuid()
    FROM balances b WHERE b.owner_id=o.owner_id RETURNING o.owner_id
), commands AS (
    INSERT INTO commerce.stock_commands(command_id,owner_id,location_id,expected_version,expected_stock,delta,digest,state)
    SELECT m.command_id,m.owner_id,sqlc.arg(location_id)::bigint,m.version,m.total,m.delta,decode(m.digest,'hex'),'applied'
    FROM moves m JOIN touched t ON t.owner_id=m.owner_id RETURNING owner_id
)
INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id)
SELECT m.owner_id,sqlc.arg(location_id)::bigint,b.quantity-m.delta,b.quantity,m.total+m.delta,m.delta,
       sqlc.arg(reason)::text,'document',sqlc.arg(document_id)::bigint::text
FROM moves m JOIN balances b ON b.owner_id=m.owner_id JOIN commands c ON c.owner_id=m.owner_id;

-- name: RefreshStockDocumentCatalog :many
-- Only changed statuses can affect collections. Variants belong to their parent product.
WITH statuses AS (
    SELECT unnest(sqlc.arg(ids)::bigint[]) AS owner_id, unnest(sqlc.arg(statuses)::text[]) AS status
), products_changed AS (
    UPDATE commerce.products p SET stock_status=s.status, version=p.version+1, updated_at=now()
    FROM statuses s WHERE p.id=s.owner_id AND p.stock_status IS DISTINCT FROM s.status
    RETURNING p.id
), variants_changed AS (
    UPDATE commerce.product_variants v SET stock_status=s.status, version=v.version+1, updated_at=now()
    FROM statuses s WHERE v.id=s.owner_id AND v.stock_status IS DISTINCT FROM s.status
    RETURNING v.product_id
)
SELECT id FROM products_changed UNION SELECT product_id FROM variants_changed;
