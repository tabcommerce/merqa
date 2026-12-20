package identity

import "github.com/go-chi/chi/v5"

// Match the method and the registered Chi template, never a path prefix.
// A newly registered route has no grant. The independent route walk also
// requires a decision for every denied route.
var supportRoutes = map[string]string{
	"GET /api/v1/checkout/content":                                  "view",
	"GET /api/v1/account":                                           "view",
	"POST /api/v1/account/sign-out":                                 "view",
	"GET /api/v1/activity":                                          "view",
	"GET /api/v1/analytics/commerce":                                "view",
	"GET /api/v1/analytics/consent":                                 "view",
	"GET /api/v1/blog":                                              "view",
	"PATCH /api/v1/blog":                                            "edit",
	"GET /api/v1/catalogs":                                          "view",
	"PUT /api/v1/catalogs":                                          "edit",
	"GET /api/v1/catalogs/{catalog_id}/prices":                      "view",
	"PUT /api/v1/catalogs/{catalog_id}/prices":                      "edit",
	"GET /api/v1/checkout-fields":                                   "view",
	"GET /api/v1/commerce/{group}":                                  "view",
	"PUT /api/v1/commerce/{group}":                                  "edit",
	"GET /api/v1/content/{kind}":                                    "view",
	"POST /api/v1/content/{kind}":                                   "edit",
	"DELETE /api/v1/content/{kind}/{content_id}":                    "edit",
	"GET /api/v1/content/{kind}/{content_id}":                       "view",
	"PATCH /api/v1/content/{kind}/{content_id}":                     "edit",
	"GET /api/v1/custom-data/types":                                 "view",
	"GET /api/v1/customers":                                         "view",
	"GET /api/v1/customers/by-review/{review_id}":                   "view",
	"GET /api/v1/customers/segments":                                "view",
	"GET /api/v1/customers/workspace":                               "view",
	"GET /api/v1/customers/{customer_id}":                           "view",
	"GET /api/v1/customers/{customer_id}/profile":                   "view",
	"GET /api/v1/discount-rules":                                    "view",
	"POST /api/v1/discount-rules":                                   "edit",
	"POST /api/v1/discount-rules/simulate":                          "view",
	"POST /api/v1/discount-rules/validate-expression":               "view",
	"GET /api/v1/discount-rules/{rule_id}":                          "view",
	"PUT /api/v1/discount-rules/{rule_id}":                          "edit",
	"POST /api/v1/discount-rules/{rule_id}/archive":                 "edit",
	"GET /api/v1/discount-rules/{rule_id}/code-batches":             "view",
	"GET /api/v1/discount-rules/{rule_id}/code-batches/{batch_id}":  "view",
	"GET /api/v1/discount-rules/{rule_id}/codes":                    "view",
	"POST /api/v1/discount-rules/{rule_id}/codes":                   "edit",
	"PUT /api/v1/discount-rules/{rule_id}/codes/{code_id}":          "edit",
	"POST /api/v1/discount-rules/{rule_id}/codes/{code_id}/archive": "edit",
	"GET /api/v1/discounts":                                         "view",
	"POST /api/v1/discounts":                                        "edit",
	"POST /api/v1/discounts/prior-price-impact":                     "view",
	"DELETE /api/v1/discounts/{discount_id}":                        "edit",
	"GET /api/v1/discounts/{discount_id}":                           "view",
	"PATCH /api/v1/discounts/{discount_id}":                         "edit",
	"GET /api/v1/external-apps":                                     "view",
	"GET /api/v1/files":                                             "view",
	"POST /api/v1/files":                                            "edit",
	"POST /api/v1/files/import":                                     "edit",
	"DELETE /api/v1/files/{file_id}":                                "edit",
	"GET /api/v1/files/{file_id}":                                   "view",
	"PATCH /api/v1/files/{file_id}":                                 "edit",
	"GET /api/v1/fonts":                                             "view",
	"POST /api/v1/fonts":                                            "edit",
	"POST /api/v1/fonts/lookup":                                     "view",
	"GET /api/v1/forms":                                             "view",
	"GET /api/v1/forms/{form_id}":                                   "view",
	"GET /api/v1/instance":                                          "view",
	"GET /api/v1/inventory":                                         "view",
	"POST /api/v1/inventory-operations/document.create/{target_id}/requests/{request_id}/apply":       "edit",
	"POST /api/v1/inventory-operations/document.create/{target_id}/requests/{request_id}/prepare":     "edit",
	"POST /api/v1/inventory-operations/document.transition/{target_id}/requests/{request_id}/apply":   "edit",
	"POST /api/v1/inventory-operations/document.transition/{target_id}/requests/{request_id}/prepare": "edit",
	"GET /api/v1/inventory-operations/documents":                                                      "view",
	"GET /api/v1/inventory-operations/documents/{id}":                                                 "view",
	"POST /api/v1/inventory-operations/location.save/{target_id}/requests/{request_id}/apply":         "edit",
	"POST /api/v1/inventory-operations/location.save/{target_id}/requests/{request_id}/prepare":       "edit",
	"GET /api/v1/inventory-operations/locations":                                                      "view",
	"POST /api/v1/inventory-operations/locations/rank":                                                "edit",
	"GET /api/v1/inventory-operations/requests/{request_id}":                                          "view",
	"POST /api/v1/inventory-operations/stock.allocate/{target_id}/requests/{request_id}/apply":        "edit",
	"POST /api/v1/inventory-operations/stock.allocate/{target_id}/requests/{request_id}/prepare":      "edit",
	"POST /api/v1/inventory-operations/stock.count/{target_id}/requests/{request_id}/apply":           "edit",
	"POST /api/v1/inventory-operations/stock.count/{target_id}/requests/{request_id}/prepare":         "edit",
	"GET /api/v1/inventory-operations/stock/{id}":                                                     "view",
	"GET /api/v1/markets":                                           "view",
	"PUT /api/v1/markets":                                           "edit",
	"GET /api/v1/markets/readiness":                                 "view",
	"GET /api/v1/markets/{market_id}/prices":                        "view",
	"PUT /api/v1/markets/{market_id}/prices":                        "edit",
	"POST /api/v1/media":                                            "edit",
	"GET /api/v1/menus":                                             "view",
	"POST /api/v1/menus":                                            "edit",
	"DELETE /api/v1/menus/{menu_id}":                                "edit",
	"GET /api/v1/menus/{menu_id}":                                   "view",
	"PATCH /api/v1/menus/{menu_id}":                                 "edit",
	"GET /api/v1/metafield-definitions":                             "view",
	"GET /api/v1/metafield-definitions/{id}":                        "view",
	"GET /api/v1/metaobject-definitions":                            "view",
	"GET /api/v1/metaobject-definitions/{id}":                       "view",
	"GET /api/v1/notifications/order-email-deliverability":          "view",
	"POST /api/v1/notifications/preview":                            "view",
	"GET /api/v1/notifications/templates":                           "view",
	"GET /api/v1/notifications/templates/{key}/languages":           "view",
	"GET /api/v1/orders":                                            "view",
	"GET /api/v1/orders/unmatched-withdrawals":                      "view",
	"GET /api/v1/orders/views":                                      "view",
	"GET /api/v1/orders/workspace":                                  "view",
	"GET /api/v1/orders/{order_id}":                                 "view",
	"GET /api/v1/orders/{order_id}/draft":                           "view",
	"POST /api/v1/orders/{order_id}/notes":                          "edit",
	"GET /api/v1/orders/{order_id}/operations":                      "view",
	"GET /api/v1/orders/{order_id}/shipping-labels":                 "view",
	"GET /api/v1/orders/{order_id}/workspace":                       "view",
	"PUT /api/v1/orders/{order_id}/workspace":                       "edit",
	"GET /api/v1/payment-enrollments":                               "view",
	"GET /api/v1/payment-receipts":                                  "view",
	"GET /api/v1/payment-receipts/by-order/{order_id}":              "view",
	"GET /api/v1/payment-receipts/{receipt_id}":                     "view",
	"PUT /api/v1/preview-sessions/{session_id}/overlay":             "edit",
	"GET /api/v1/product-tags":                                      "view",
	"GET /api/v1/products":                                          "view",
	"POST /api/v1/products":                                         "edit",
	"POST /api/v1/products/batch-edit":                              "edit",
	"POST /api/v1/products/batch-read":                              "view",
	"POST /api/v1/products/bulk-collection":                         "edit",
	"GET /api/v1/products/discovery":                                "view",
	"PUT /api/v1/products/discovery":                                "edit",
	"GET /api/v1/products/discovery/recommendations":                "view",
	"GET /api/v1/products/discovery/report":                         "view",
	"POST /api/v1/products/query":                                   "view",
	"GET /api/v1/products/{product_id}":                             "view",
	"PATCH /api/v1/products/{product_id}":                           "edit",
	"GET /api/v1/products/{product_id}/collections":                 "view",
	"PUT /api/v1/products/{product_id}/collections/{collection_id}": "edit",
	"POST /api/v1/products/{product_id}/inventory":                  "edit",
	"POST /api/v1/products/{product_id}/inventory/state":            "edit",
	"GET /api/v1/products/{product_id}/recommendations":             "view",
	"PUT /api/v1/products/{product_id}/recommendations":             "edit",
	"GET /api/v1/products/{product_id}/variations":                  "view",
	"PATCH /api/v1/products/{product_id}/variations":                "edit",
	"POST /api/v1/products/{product_id}/variations/generate":        "edit",
	"GET /api/v1/recoveries":                                        "view",
	"GET /api/v1/recoveries/{recovery_id}":                          "view",
	"GET /api/v1/resources":                                         "view",
	"POST /api/v1/resources/lookup":                                 "view",
	"GET /api/v1/reviews":                                           "view",
	"GET /api/v1/reviews/invitations":                               "view",
	"GET /api/v1/reviews/media/{media_id}":                          "view",
	"GET /api/v1/shipping":                                          "view",
	"GET /api/v1/shipping/providers":                                "view",
	"POST /api/v1/shipping/{action}":                                "edit",
	"GET /api/v1/store":                                             "view",
	"GET /api/v1/store/gateways":                                    "view",
	"GET /api/v1/store/shop":                                        "view",
	"GET /api/v1/storefront-urls":                                   "view",
	"GET /api/v1/stores":                                            "view",
	"GET /api/v1/team/access":                                       "view",
	"GET /api/v1/theme-catalog":                                     "view",
	"GET /api/v1/theme-catalog/{id}":                                "view",
	"GET /api/v1/theme-catalog/{id}/cover/{sha256}":                 "view",
	"GET /api/v1/themes":                                            "view",
	"GET /api/v1/themes/capabilities":                               "view",
	"GET /api/v1/themes/publications/{operation_id}":                "view",
	"GET /api/v1/themes/schedules":                                  "view",
	"GET /api/v1/themes/schedules/{operation_id}":                   "view",
	"GET /api/v1/themes/{theme_id}":                                 "view",
	"GET /api/v1/themes/{theme_id}/content":                         "view",
	"PUT /api/v1/themes/{theme_id}/content":                         "edit",
	"GET /api/v1/themes/{theme_id}/editor":                          "view",
	"PUT /api/v1/themes/{theme_id}/files":                           "edit",
	"POST /api/v1/themes/{theme_id}/preview-sessions":               "view",
	"GET /api/v1/themes/{theme_id}/snapshot":                        "view",
	"GET /api/v1/translations":                                      "view",
	"GET /api/v1/translations/{object_type}/{object_id}":            "view",
	"PUT /api/v1/translations/{object_type}/{object_id}":            "edit",
}

func supportAllowed(scope, method string, route *chi.Context) bool {
	key := method + " " + route.RoutePattern()
	grant := supportRoutes[key]
	if scope != "view" && scope != "edit" || grant != "view" && !(grant == "edit" && scope == "edit") {
		return false
	}
	switch key {
	case "GET /api/v1/commerce/{group}":
		switch route.URLParam("group") {
		case "general", "checkout", "taxes", "inventory", "privacy", "policies", "payments", "brand":
			return true
		}
		return false
	case "PUT /api/v1/commerce/{group}":
		return route.URLParam("group") == "taxes"
	case "POST /api/v1/shipping/{action}":
		switch route.URLParam("action") {
		case "save-option", "delete-option", "reorder-options", "set-policy":
			return true
		}
		return false
	}
	if kind := route.URLParam("kind"); kind != "" {
		switch kind {
		case "articles", "pages", "brands", "blogs", "tags", "collections":
			return true
		}
		return false
	}
	return true
}
