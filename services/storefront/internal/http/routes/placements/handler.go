// Package placements exposes only plain-text notices on live hosted checkout.
package placements

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"tabcommerce.io/domain/placements"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/modules/sites"
)

func Register(router chi.Router, svc *placements.Service, hosts *sites.Service) {
	router.Get("/api/storefront/v1/checkout/notices", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		site, err := hosts.Host(r.Context(), strings.ToLower(host))
		if _, preview := sites.CurrentPreview(r.Context()); preview || errors.Is(err, sites.ErrUnknownHost) || site.Redirect != "" {
			platformhttp.WriteError(w, 404, "not_found", "Store not found.")
			return
		}
		if err != nil {
			platformhttp.WriteError(w, 503, "storefront_unavailable", "Store unavailable.")
			return
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(query) != 1 || len(query["target"]) != 1 {
			platformhttp.WriteError(w, 400, "invalid_request", "Expected one checkout target.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 150*time.Millisecond)
		defer cancel()
		notices, err := svc.Checkout(ctx, query.Get("target"))
		if errors.Is(err, placements.ErrInvalid) {
			platformhttp.WriteError(w, 400, "invalid_request", "Unknown checkout target.")
			return
		}
		if err != nil {
			notices = []string{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(platformhttp.Data(notices))
	})
}
