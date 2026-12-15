-- Move only positive balances whose physical location is unambiguous. Record
-- both sides of the transfer so historical stock movements still reconcile.
WITH destination AS (
    SELECT min(location_id) AS id FROM commerce.stock_locations
    WHERE location_id > 0 HAVING count(*) = 1
), moved AS (
    DELETE FROM commerce.stock_balances b USING destination d
    WHERE b.location_id = 0 AND b.quantity > 0
    RETURNING b.owner_id, d.id, b.quantity
), revised AS (
    UPDATE commerce.stock_owners o SET version=gen_random_uuid()
    FROM moved m WHERE o.owner_id=m.owner_id
), credited AS (
    INSERT INTO commerce.stock_balances AS b(owner_id, location_id, quantity)
    SELECT owner_id, id, quantity FROM moved
    ON CONFLICT (owner_id, location_id) DO UPDATE SET quantity = b.quantity + excluded.quantity
    RETURNING owner_id, location_id, quantity
)
INSERT INTO commerce.stock_movements(owner_id, location_id, before_balance, after_balance, owner_total, delta, reason, reference_kind)
SELECT m.owner_id, entry.loc, entry.before_qty, entry.after_qty, c.quantity, entry.after_qty-entry.before_qty, 'allocation', 'migration'
FROM moved m JOIN credited c USING (owner_id)
CROSS JOIN LATERAL (VALUES (0::bigint,m.quantity,0::bigint),(m.id,c.quantity-m.quantity,c.quantity)) entry(loc,before_qty,after_qty);
