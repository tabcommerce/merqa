package cart

import "strings"

// Order payment routes as Huma dispatches them (storefront-api "Order payment"). Huma reads an
// {id} with strconv.ParseInt, which also takes "+5" and "05"; this package answers 404 for an id
// that is not CanonicalOrderID, so the checks below, the proof-of-work challenge, the preview
// host's read-only rule and the edge guard classify every path the way dispatch does.

const apiPrefix = "/api/storefront/v1/"

// CanonicalOrderID reports whether s is how the API spells an order id: digits, no sign, no
// leading zero, within int64.
func CanonicalOrderID(s string) bool {
	if s == "" || len(s) > 19 || s[0] < '1' || s[0] > '9' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) < 19 || s <= "9223372036854775807"
}

// payTail returns what follows "pay" in an order pay path ("", "/complete", "/status"), by key
// (orders/pay…) or by a canonical id (orders/{id}/pay…).
func payTail(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, apiPrefix+"orders/")
	if !ok {
		return "", false
	}
	if id, after, found := strings.Cut(rest, "/"); found && id != "pay" {
		if !CanonicalOrderID(id) {
			return "", false
		}
		rest = after
	}
	tail, ok := strings.CutPrefix(rest, "pay")
	return tail, ok && (tail == "" || tail[0] == '/')
}

const purchasesPath = apiPrefix + "account/purchase-contracts"

func purchasePayment(path string) bool {
	if path == purchasesPath+"/checkout" {
		return true
	}
	rest, ok := strings.CutPrefix(path, purchasesPath+"/")
	id, action, found := strings.Cut(rest, "/")
	return ok && found && id != "" && (action == "card" || action == "payment" || action == "retry")
}

// PaymentStart reports whether a POST to path starts a payment: the checkout submit or paying an
// order. Completion and status reads are not payments.
func PaymentStart(path string) bool {
	path = strings.TrimSuffix(path, "/")
	if purchasePayment(path) || path == apiPrefix+"checkout" || path == apiPrefix+"checkout/payment/resume" {
		return true
	}
	tail, ok := payTail(path)
	return ok && tail == ""
}

// OrderCall reports whether a POST to path places, pays or settles an order: theme preview hosts
// refuse these (checkout-takeover.md).
func OrderCall(path string) bool {
	path = strings.TrimSuffix(path, "/")
	if purchasePayment(path) {
		return true
	}
	switch path {
	case apiPrefix + "cart/recover", apiPrefix + "checkout", apiPrefix + "checkout/payment", apiPrefix + "checkout/payment/resume":
		return true
	}
	tail, ok := payTail(path)
	return ok && (tail == "" || tail == "/complete")
}

// PreparationPath covers the cart and checkout resources that lead to order submission.
func PreparationPath(path string) bool {
	for _, root := range []string{apiPrefix + "cart", apiPrefix + "checkout", purchasesPath} {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}
