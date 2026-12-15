// Package wooerr turns errors from calls into a store's Woo into API errors,
// for every route family that goes through Bridge.
package wooerr

import (
	"errors"
	"html"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"tabcommerce.io/api/internal/adminerr"
	platformhttp "tabcommerce.io/platform/http"
)

// Map returns err as a Huma error when it is one of Woo's; other errors pass
// through (a 500 that is logged, not shown).
func Map(err error) error {
	var conflict *adminerr.ConflictError
	var changed *adminerr.InventoryChangedError
	var we *adminerr.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, adminerr.ErrUnreachable):
		// For writes the outcome is unknown; the client must not retry blindly.
		return platformhttp.NewHumaError(http.StatusGatewayTimeout, "woo_unreachable",
			"The store did not answer. If you were saving, reload to see whether it went through.")
	case errors.As(err, &conflict):
		detail := platformhttp.ErrorDetail{Field: "body.expected_version", Message: "stale"}
		if conflict.CurrentVersion != "" {
			detail.Details = map[string]any{"current_version": conflict.CurrentVersion}
		}
		return platformhttp.NewHumaError(http.StatusConflict, "edit_conflict",
			"This was changed elsewhere since you opened it. Reload to see the latest version, then make your change again.",
			detail)
	case errors.As(err, &changed):
		return platformhttp.NewHumaError(http.StatusConflict, "inventory_changed",
			"The quantity changed since you opened it, for example by a sale. Check the current quantity and enter yours again.",
			platformhttp.ErrorDetail{Field: "body.expected_quantity", Message: "stale", Details: map[string]any{"current_quantity": changed.Current}})
	case errors.As(err, &we):
		if we.Status == 409 && (we.Code == "merqa_v2_stock_conflict" || we.Code == "merqa_v2_stock_unavailable" || we.Code == "merqa_v2_stock_disabled") {
			return platformhttp.NewHumaError(http.StatusConflict, "inventory_conflict", "Inventory could not be changed. Reload the stock owner and check its reservations and settings.")
		}
		if we.Code == "merqa_inventory_locked" {
			return platformhttp.NewHumaError(http.StatusConflict, "inventory_locked", we.Message)
		}
		field, _ := we.Data["field"].(string)
		field = bodyField(field)
		detail := platformhttp.ErrorDetail{Field: field, Message: we.Message, Details: map[string]any{"woo_code": we.Code}}
		if we.Status == 429 {
			if n, ok := we.Data["retry_after"].(float64); ok && n > 0 {
				detail.Details["retry_after"] = int(n)
			}
			return platformhttp.NewHumaError(429, "rate_limited", "Wait before trying again.", detail)
		}
		if we.Status >= 400 && we.Status < 500 {
			switch we.Code {
			case "support_forbidden":
				return platformhttp.NewHumaError(http.StatusForbidden, we.Code, we.Message)
			case "merqa_v2_command_completed":
				return platformhttp.NewHumaError(409, "command_receipt_unavailable", "This command already completed. Read the native result; do not send another write.")
			case "merqa_v2_admin_forbidden":
				return platformhttp.NewHumaError(403, "woo_forbidden", "This operation or field is not permitted for this resource.")
			case "command_key_required", "stock_cas_required":
				return platformhttp.NewHumaError(422, we.Code, we.Message)
			case "woocommerce_rest_product_invalid_sku", "woocommerce_rest_product_variation_invalid_sku", "product_invalid_sku":
				if field == "" {
					detail.Field = "body.sku"
				}
				return platformhttp.NewHumaError(422, "sku_taken", "Choose a different SKU.", detail)
			case "slug_taken":
				return platformhttp.NewHumaError(422, "slug_taken", we.Message, detail)
			case "rest_invalid_param", "woocommerce_rest_invalid_param":
				params, _ := we.Data["params"].(map[string]any)
				names := make([]string, 0, len(params))
				for name := range params {
					names = append(names, name)
				}
				sort.Strings(names)
				details := make([]platformhttp.ErrorDetail, 0, len(names))
				for _, name := range names {
					d := detail
					if field != "" {
						d.Field = bodyField(strings.TrimPrefix(field, "body.") + "." + name)
					} else {
						d.Field = bodyField(name)
					}
					if msg, ok := params[name].(string); ok {
						d.Message = html.UnescapeString(msg)
					}
					details = append(details, d)
				}
				if len(details) == 0 {
					details = append(details, detail)
				}
				return platformhttp.NewHumaError(422, "unprocessable_entity", "Check the highlighted fields.", details...)
			case "merqa_bad_request", "merqa_invalid", "merqa_shipping", "merqa_checkout_fields":
				if we.Status != 404 {
					return platformhttp.NewHumaError(422, "invalid_request", "Check the submitted values.", detail)
				}
			case "below_holds":
				return platformhttp.NewHumaError(409, "below_holds", we.Message)
			case "merqa_conflict":
				return platformhttp.NewHumaError(409, "value_conflict", "This value conflicts with an existing record.", detail)
			case "merqa_idempotency_conflict", "merqa_v2_command_conflict":
				return platformhttp.NewHumaError(409, "idempotency_conflict", "This key belongs to a different request.", detail)
			}
		}
		status := we.Status
		if status == http.StatusNotFound {
			return platformhttp.NewHumaError(http.StatusNotFound, "not_found", we.Message)
		}
		if status == http.StatusConflict && we.Code == "merqa_in_progress" {
			return platformhttp.NewHumaError(http.StatusConflict, "in_progress", "This is still being processed. Reload in a moment.")
		}
		if status < 400 || status >= 500 {
			return platformhttp.NewHumaError(http.StatusBadGateway, "woo_rejected", "The store could not complete the request.")
		}
		message := strings.TrimSpace(we.Message)
		if message == "" {
			message = "The store refused the request."
		}
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "woo_rejected", message, detail)
	}
	return err
}

// PageInfo describes page n of a Woo list with its total.
func PageInfo(page int, res adminerr.Result) platformhttp.PageInfo {
	total := res.Total
	info := platformhttp.PageInfo{
		HasNextPage: page < res.TotalPages, HasPreviousPage: page > 1,
		StartCursor: strconv.Itoa(page), TotalCount: &total,
	}
	if info.HasNextPage {
		info.EndCursor = strconv.Itoa(page + 1)
	}
	return info
}

var fieldPath = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\[[0-9]+\]|\.[A-Za-z_][A-Za-z0-9_]*)*$`)

func bodyField(path string) string {
	path = strings.TrimPrefix(path, "body.")
	if len(path) > 256 || !fieldPath.MatchString(path) {
		return ""
	}
	return "body." + path
}
