WITH allocations AS (
 SELECT order_id,refund_id,line_id,shipping_id,quantity,net,tax,taxes_by_rate AS rates
 FROM commerce.order_refund_allocations
)
