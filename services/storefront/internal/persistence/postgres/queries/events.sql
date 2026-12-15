-- name: InsertEventReceipt :execrows
INSERT INTO event_receipts(event_id,body_hash) VALUES($1,$2)
ON CONFLICT(event_id) DO NOTHING;

-- name: EventReceiptHash :one
SELECT body_hash FROM event_receipts WHERE event_id=$1;
