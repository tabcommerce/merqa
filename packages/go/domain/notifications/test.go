package notifications

import (
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// orderTemplates are the Woo emails about an order: a test of one can use a real order's context
// (notifications.md "Test emails").
var orderTemplates = map[string]bool{
	"customer_withdrawal": true, "merchant_withdrawal": true,
	"new_order": true, "cancelled_order": true, "failed_order": true, "customer_cancelled_order": true, "customer_failed_order": true,
	"customer_on_hold_order": true, "customer_processing_order": true, "customer_completed_order": true, "customer_refunded_order": true,
	"customer_invoice": true, "customer_note": true, "customer_pos_completed_order": true, "customer_pos_refunded_order": true,
	"customer_fulfillment_created": true, "customer_fulfillment_updated": true, "customer_fulfillment_deleted": true,
}

// StaffOrderEmail reports whether an order email goes to the store's team, which reads the store's main
// language whatever language the shopper ordered in.
func StaffOrderEmail(key string) bool {
	return key == "new_order" || key == "cancelled_order" || key == "failed_order" || key == "merchant_withdrawal"
}

// OrderTemplate says whether a template is an email about an order.
func OrderTemplate(key string) bool { return orderTemplates[key] }

// OrderTemplateKeys lists the same order templates used for preview and delivery diagnostics.
func OrderTemplateKeys() []string { return slices.Sorted(maps.Keys(orderTemplates)) }

// TestVariables is a test email's context: what the Bridge gave (the store, and the chosen order's
// own variables, see FormatLive), sample data in the store's market for everything else. Each live
// value replaces its sample whole, so a real order is never mixed with sample lines.
func TestVariables(live map[string]any, m Market) map[string]any {
	vars := SampleIn(m)
	for key, value := range live {
		vars[key] = value
	}
	return vars
}

// PreviewTransfer gives the on-hold email's preview and test send a bank transfer to show when the store takes Mollie
// bank transfers (`shop.mollie_bank_transfer`, from the Bridge) and the chosen order is not awaiting one: recognisable
// sample account values with the order's own total, so a merchant editing that template sees the transfer block.
// Delivery never calls it.
func PreviewTransfer(key string, vars map[string]any) {
	shop, _ := vars["shop"].(map[string]any)
	order, _ := vars["order"].(map[string]any)
	if key != "customer_on_hold_order" || shop == nil || order == nil || shop["mollie_bank_transfer"] != true {
		return
	}
	if existing, ok := order["bank_transfer"].(map[string]any); ok && existing["iban"] != nil && existing["iban"] != "" {
		return
	}
	amount, formatted, currency := order["total"], order["total_formatted"], order["currency"]
	// No order to show (the generic sample): the store's own currency, as the Bridge formats a sample amount.
	if _, real := order["id"]; !real && shop["sample_amount_formatted"] != nil && shop["sample_amount_formatted"] != "" {
		amount, formatted, currency = shop["sample_amount"], shop["sample_amount_formatted"], shop["currency"]
	}
	copied := maps.Clone(order)
	copied["bank_transfer_state"] = "awaiting"
	copied["bank_transfer"] = map[string]any{"reference": "RF00 SAMPLE 0000", "amount": amount, "amount_formatted": formatted, "currency": currency,
		"account_holder": "Stichting Mollie Payments", "iban": "NL00MOLL0000000000", "iban_formatted": "NL00 MOLL 0000 0000 00", "bic": "MOLLNL2A"}
	vars["order"] = copied
}

// TestSubject marks a test email's subject once.
func TestSubject(subject string) string {
	if strings.HasPrefix(subject, "[Test] ") {
		return subject
	}
	return "[Test] " + subject
}

// AdminLinks points staff links (the order, payment settings) at the Merqa admin when its origin is
// known; otherwise the Woo pages the Bridge supplied stay.
func AdminLinks(vars map[string]any, origin string, store uuid.UUID) {
	if origin == "" || vars == nil {
		return
	}
	base := strings.TrimRight(origin, "/")
	if order, ok := vars["order"].(map[string]any); ok {
		if id, ok := order["id"].(string); ok && id != "" {
			order["admin_url"] = base + "/orders/" + url.PathEscape(id)
		}
	}
	if _, ok := vars["gateway_settings_url"]; ok {
		vars["gateway_settings_url"] = base + "/settings/payments"
	}
}
