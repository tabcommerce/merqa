package schemaversion

// RecoveryVersion identifies the offline comparison contract in recovery.md.
const RecoveryVersion = 1

// RecoveryTables lists commerce facts that must survive a database replacement.
// Include both commands and their acknowledgements to prevent replay.
var RecoveryTables = [...]string{
	"orders", "payment_captures", "payment_refunds", "payment_grants",
	"checkout_attempts", "checkout_commands", "checkout_cart_commits",
	"payment_outbox", "payment_outbox_receipts", "payment_reconciliation_findings",
	"order_lines", "order_refunds", "order_refund_allocations", "order_operation_receipts",
	"order_returns", "order_return_lines", "order_fulfillments", "order_fulfillment_lines",
	"order_fulfillment_plans", "order_shipping_lines", "shipping_labels", "order_attachments",
	"download_grants", "download_events", "inventory_operation_receipts", "stock_movements",
	"stock_commands", "stock_balances", "stock_holds", "stock_restock_pending",
	"stock_documents", "stock_document_lines",
}
