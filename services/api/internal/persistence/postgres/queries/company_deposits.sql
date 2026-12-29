-- name: AdminRecordCompanyDeposit :execrows
-- The caller holds the order lock. Preserve all other purchase snapshot fields.
UPDATE commerce.orders
SET business_purchase = jsonb_set(business_purchase, '{deposit_received}', to_jsonb(@received::boolean)),
    updated_at = @at::timestamptz, version = version + 1
WHERE id = @id AND funds_state = 'unpaid' AND paid_at IS NULL
  AND order_state IN ('pending','on-hold','processing','completed')
  AND coalesce((business_purchase->>'deposit_received')::boolean,false) <> @received::boolean;

-- name: AdminApproveCompanyQuote :execrows
-- Preserve checkout amounts, discounts, line identities and currency snapshots.
UPDATE commerce.orders SET order_state = @new_state::text, stock_state = @stock_state::text,
    shipping_address = shipping_address || @shipping_patch::jsonb,
    customer_note = @customer_note::text, business_purchase = @purchase::jsonb,
    payment_method_title = CASE WHEN @new_state::text = 'pending' THEN @title::text ELSE payment_method_title END,
    updated_at = @at::timestamptz, version = version+1
WHERE id = @id AND version = @expected::bigint AND order_state = 'checkout-draft'
    AND source = 'storefront' AND funds_state = 'unpaid' AND paid_at IS NULL;

-- name: AdminReserveCompanyLines :execrows
UPDATE commerce.order_lines AS line SET deducted_qty = reserved.qty
FROM (SELECT unnest(@line_ids::bigint[]) AS line_id, unnest(@quantities::integer[]) AS qty) reserved
WHERE line.id = reserved.line_id AND line.order_id = @order_id::bigint
  AND COALESCE(line.deducted_qty,0) = 0;
