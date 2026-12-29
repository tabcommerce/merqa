package roletest

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestPaymentLedgerQueriesUnderPaymentRole(t *testing.T) {
	const grants = "../../../../../db/roles/payments.sql"
	p := Begin(t, pgtest.Pool(t), grants, "p4_payments_")
	queries := Queries(t, "../../../../../services/api/internal/modules/paymentledger/internal/ledgerdb/*.sql.go")
	p.RunsEveryQuery(queries)
}

func TestPaymentRoleAndCredentialIsolation(t *testing.T) {
	p := Begin(t, pgtest.Pool(t), "../../../../../db/roles/payments.sql", "p4_payments_")
	if err := p.Run("SELECT store_id FROM public.store_identity"); err != nil {
		t.Fatal(err)
	}
	p.Refuses("UPDATE public.store_identity SET store_id=gen_random_uuid()", "DELETE FROM public.store_identity", "INSERT INTO public.store_identity(store_id) VALUES(gen_random_uuid())")
	refused := map[string]string{"payment_capture_history": "archive projection", "payment_refund_history": "archive projection", "jobs_payment_refund_history": "Jobs refund projection", "checkout_marketing_facts": "jobs only", "checkout_recovery_entries": "admin private recovery", "checkout_recovery_suppressions": "recovery projection", "checkout_review_context": "merchant diagnostic", "payment_receipt_pairings": "merchant diagnostic", "payment_grant_status": "merchant receipt projection", "payment_outbox_receipts": "consumer-owned", "payment_refund_work": "Jobs reads confirmed projection work", "payment_hold_work": "Jobs projects original dispute holds"}
	// These commerce relations belong to other service roles.
	for _, relation := range []string{
		"support_conversations", "support_messages", "support_files", "support_wake", "support_origins", "support_records", "support_daily", "support_duty", "support_duty_tokens", "support_waiting", "support_duty_receipts", "support_capacity", "support_capacity_receipts", "support_usage", "support_settings_receipts",
		"disputed_orders", "order_attachments", "shared_attachments", "digital_files", "digital_assignments", "digital_delivery",
		"digital_product_offers", "digital_item_offers", "digital_product_files", "digital_item_files", "download_access", "download_events", "download_grants",
		"withdrawal_receipts", "shipping_labels", "forms", "form_submissions", "analytics_session_buckets", "analytics_pending_sessions", "analytics_conversions", "cdn_purge_outbox", "catalog_prices",
		"catalog_settings", "collection_publications", "conversion_receipts", "custom_data_commands",
		"custom_field_definitions", "custom_reference_edges", "custom_reference_targets", "custom_text_index",
		"discount_code_batches", "discounts", "discount_codes", "discount_usage", "discount_redemptions", "order_discount_allocations",
		"exit_archive_objects", "exit_archives",
		"extension_usage", "metaobject_definitions", "metaobject_entries", "native_field_definitions",
		"translation_search_texts",
		"native_metafield_documents", "price_intervals", "privacy_erasures", "product_feed_id_claims",
		"public_metaobject_edges", "option_swatches", "public_metaobject_fields", "public_metaobject_types", "public_metaobjects",
		"checkout_cart_commits", "recovery_generations", "recovery_sessions", "review_media_uploads", "review_moderation_receipts",
		"review_public_media", "review_public_records",
		"review_records", "stock_balances", "stock_commands", "stock_locations", "stock_owners",
		"migrator_receipts", "storefront_redirect_receipts", "storefront_redirect_versions", "storefront_redirects", "translation_fields",
	} {
		refused[relation] = "outside the payments role"
	}
	for _, relation := range nativeMasterTables {
		if relation != "orders" {
			refused[relation] = "native commerce master data"
		}
	}
	p.ClassifiesCommerceTables(refused)
	p.Refuses("SELECT * FROM commerce.order_line_fulfillment", "SELECT * FROM commerce.order_line_shipping")
	p.Refuses("SELECT billing_address FROM commerce.orders", "UPDATE commerce.orders SET version=version+1")
	p.Refuses("SELECT * FROM memberships", "DELETE FROM commerce.payment_refunds", "UPDATE commerce.payment_captures SET captured_minor=0", "UPDATE commerce.payment_captures SET original_lines='{}'", "UPDATE commerce.payment_refunds SET amount_minor=1", "SELECT actor_id FROM commerce.payment_refunds")
	p.Refuses("EXPLAIN INSERT INTO commerce.payment_grants(sealed) VALUES (NULL)")
}

var nativeMasterTables = []string{
	"store_settings",
	"tax_rates",
	"products",
	"product_options",
	"product_option_values",
	"variant_option_values",
	"metafield_filter_values",
	"product_media",
	"sale_items",
	"sale_inventory",
	"stock_identities",
	"catalog_exclusions",
	"catalog_price_tiers",
	"catalog_price_values",
	"catalog_markets",
	"catalog_products",
	"catalogs",
	"store_brand_media", "theme_media",
	"order_line_sales", "order_line_fulfillment", "order_line_shipping", "order_shipping_sales", "refund_review",
	"order_refund_allocations",
	"media_cleanup",
	"swatch_media",
	"metafield_media",
	"form_versions",
	"catalog_price_receipts",
	"product_variants",
	"product_brands",
	"product_brand_links",
	"product_tags",
	"product_tag_links",
	"collections",
	"collection_products",
	"content_entries",
	"menus",
	"media_files",
	"company_records",
	"company_catalog_assignments",
	"customers",
	"customer_addresses",
	"stock_holds",
	"stock_movements",
	"stock_documents",
	"stock_document_lines",
	"inventory_operation_receipts",
	"orders",
	"order_lines",
	"order_shipping_lines",
	"order_discounts",
	"order_fulfillment_plans",
	"stock_restock_pending",
	"order_fulfillments",
	"order_fulfillment_lines",
	"order_returns",
	"order_refunds",
	"order_notes",
	"order_operation_receipts",
	"order_return_lines",
}

func TestOnlyPaymentsCanAdmitCheckoutCharges(t *testing.T) {
	for _, role := range []string{"api", "jobs", "storefront", "payments"} {
		t.Run(role, func(t *testing.T) {
			p := Begin(t, pgtest.Pool(t), "../../../../../db/roles/"+role+".sql", "charge_"+role+"_")
			checks := []string{
				"SELECT sealed FROM commerce.payment_grants",
				"UPDATE commerce.payment_grants SET sealed=NULL",
				"EXPLAIN INSERT INTO commerce.checkout_commands(operation) VALUES ('charge')",
				"UPDATE commerce.checkout_commands SET admission_request=gen_random_uuid()",
				"UPDATE commerce.checkout_attempts SET funds='paid'",
			}
			if role != "payments" {
				p.Refuses(checks...)
				return
			}
			for _, sql := range checks {
				if err := p.Run(sql); err != nil {
					t.Errorf("%s: %v", sql, err)
				}
			}
		})
	}
}

func TestRecurringAuthorityIsNotAShopSetting(t *testing.T) {
	for _, role := range []string{"api", "jobs", "storefront", "payments"} {
		t.Run(role, func(t *testing.T) {
			p := Begin(t, pgtest.Pool(t), "../../../../../db/roles/"+role+".sql", "recur_"+role+"_")
			if err := p.Run("SELECT charging FROM commerce.purchase_settings"); err != nil {
				t.Fatal(err)
			}
			p.Refuses("UPDATE commerce.purchase_settings SET quarantined=false", "UPDATE commerce.recurring_authorizations SET total_cap=99999", "UPDATE commerce.purchase_plan_versions SET discount_bps=0")
			if role != "storefront" {
				p.Refuses("SELECT commerce.reauthorize_purchase(gen_random_uuid(),2)")
			} else if err := p.Run("SELECT commerce.reauthorize_purchase(gen_random_uuid(),2)"); err != nil {
				t.Fatal(err)
			}
			if role == "payments" {
				p.Refuses("SELECT email FROM commerce.customers", "SELECT address FROM public.email_suppressions")
				if err := p.Run("SELECT customer_ref,method_ref FROM commerce.recurring_bindings"); err != nil {
					t.Fatal(err)
				}
			} else {
				p.Refuses("SELECT method_ref FROM commerce.recurring_bindings", "EXPLAIN INSERT INTO commerce.purchase_attempts(attempt) VALUES(1)", "UPDATE commerce.purchase_cycles SET admitted_at=now()")
			}
		})
	}
}
